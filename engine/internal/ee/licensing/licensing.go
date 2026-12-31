// Package licensing says which features of the Enterprise Edition a server may use.
package licensing

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/ee/licensing/licensekey"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/user"
	"platrium/internal/secrets"
)

// Feature is something that only the Enterprise Edition has.
type Feature string

const (
	Tenants             Feature = "tenants"
	AuditLog            Feature = "audit_log"
	SharedDeduplication Feature = "shared_deduplication"
	StoragePools        Feature = "storage_pools"
	Provisioning        Feature = "provisioning"
	SAML                Feature = "saml"
)

// plans are the features of each plan. Nil means all of them, also later ones.
var plans = map[string][]Feature{"enterprise": nil}

// overLimitFor is how long there may be more users than the license allows.
const overLimitFor = 30 * 24 * time.Hour

// rowID is the ID of the only row.
const rowID = "license"

// State is what the license is good for.
type State string

const (
	None      State = "none"
	Active    State = "active"
	Ending    State = "ending"     // not paid any more, but it still works for some days
	Ended     State = "ended"      // nothing can be set up or changed
	OverLimit State = "over_limit" // the same, because there are too many users for too long
	Invalid   State = "invalid"    // the same, because it isn't for this server or was changed
)

// ErrRequired means that something takes a license that the server doesn't have.
var ErrRequired = fmt.Errorf("%w: this feature is part of Platrium Enterprise Edition", apperr.ErrForbidden)

// License is what the whole installation may use. Features ask it when an administrator sets
// something up or changes it, and before a provider adds new people. They never ask for what
// is already set up, nor to switch something off.
//
// It reads the database each time, so all servers of a cluster agree at once.
type License struct {
	db           *db.DB
	keys         *secrets.Keyring
	installation string
	now          func() time.Time
}

// New returns the license of an installation, which the ID of the cluster names.
func New(d *db.DB, keys *secrets.Keyring, installation string) *License {
	return &License{db: d, keys: keys, installation: installation, now: time.Now}
}

// Status is the license as administrators of the server see it.
type Status struct {
	State State
	// License is what it says, or nil if there is none that can be trusted.
	License *licensekey.License
	// Users is how many people can sign in.
	Users int
	// OverLimitSince is since when there are too many, and LocksAt when that has a consequence.
	OverLimitSince, LocksAt *time.Time
	// Problem says why it is invalid.
	Problem string
	// Installation is the ID that licenses are issued for.
	Installation string
}

// Allows says whether features can be set up.
func (s *Status) Allows() bool { return s.State == Active || s.State == Ending }

// Require returns nil if a feature may be set up, or says what is missing.
func (l *License) Require(ctx context.Context, f Feature) error {
	s, err := l.Status(ctx)
	if err != nil {
		return err
	}
	switch s.State {
	case None:
		return fmt.Errorf("%w, and this server has no license", ErrRequired)
	case Invalid:
		return fmt.Errorf("%w, and the license of this server can't be used", ErrRequired)
	case Ended:
		if s.License.Trial {
			return fmt.Errorf("%w, and the trial of this server has ended", ErrRequired)
		}
		return fmt.Errorf("%w, and the license of this server has ended", ErrRequired)
	case OverLimit:
		return fmt.Errorf("%w, and this server has more users than its license allows", ErrRequired)
	}
	if !includes(s.License.Plan, f) {
		return fmt.Errorf("%w, but not of the license of this server", ErrRequired)
	}
	return nil
}

func includes(plan string, f Feature) bool {
	features, known := plans[plan]
	if features == nil {
		return known
	}
	for _, have := range features {
		if have == f {
			return true
		}
	}
	return false
}

// Status reads the license and checks it.
func (l *License) Status(ctx context.Context) (*Status, error) {
	s := &Status{State: None, Installation: l.installation}
	var err error
	if s.Users, err = l.db.User.Query().Where(user.DisabledAtIsNil()).Count(ctx); err != nil {
		return nil, fmt.Errorf("failed to count users: %w", err)
	}
	row, err := l.db.License.Get(ctx, rowID)
	if ent.IsNotFound(err) || err == nil && row.Text == "" {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the license: %w", err)
	}
	content, err := l.read(row, row.Text)
	if err != nil {
		s.State, s.Problem = Invalid, err.Error()
		return s, nil
	}
	s.License = content
	now := l.now()
	switch {
	case !now.Before(content.EndsAt):
		s.State = Ended
	case !now.Before(content.PaidUntil):
		s.State = Ending
	default:
		s.State = Active
	}
	return s, l.limit(ctx, row, s)
}

// limit notes since when there are more users than allowed. That begins when somebody first
// sees it, so administrators always have the whole time.
func (l *License) limit(ctx context.Context, row *ent.License, s *Status) error {
	over := s.License.Users != nil && s.Users > *s.License.Users
	since := row.OverLimitSince
	if over == (since == nil) {
		change := row.Update().ClearOverLimitSince()
		since = nil
		if over {
			now := l.now().UTC().Truncate(time.Microsecond) // databases don't store more
			since = &now
			change = row.Update().SetOverLimitSince(now)
		}
		if err := change.Exec(ctx); err != nil {
			return fmt.Errorf("failed to note the number of users: %w", err)
		}
	}
	if over {
		locks := since.Add(overLimitFor)
		s.OverLimitSince, s.LocksAt = since, &locks
		if s.Allows() && !l.now().Before(locks) {
			s.State = OverLimit
		}
	}
	return nil
}

// read returns what a license says if it is genuine and for this installation.
func (l *License) read(row *ent.License, text string) (*licensekey.License, error) {
	content, err := licensekey.Read(text, Roots)
	if err != nil {
		return nil, err
	}
	key, err := l.key(row)
	if err != nil {
		return nil, err
	}
	if content.Installation != l.installation || !content.InstallationKey.Equal(key.Public()) {
		return nil, errors.New("this license is for another server")
	}
	return content, nil
}

func (l *License) key(row *ent.License) (ed25519.PrivateKey, error) {
	seed, err := l.keys.Open(row.InstallationKey, l.installation)
	if err != nil {
		return nil, fmt.Errorf("the key of this installation can't be read: %w", err)
	}
	raw, err := base64.StdEncoding.DecodeString(seed)
	if err != nil || len(raw) != ed25519.SeedSize {
		return nil, errors.New("the key of this installation can't be read")
	}
	return ed25519.NewKeyFromSeed(raw), nil
}

// Request returns the text that a license is issued for. The first one makes the key of the
// installation, and all others are the same.
func (l *License) Request(ctx context.Context) (string, error) {
	row, err := l.db.License.Get(ctx, rowID)
	if ent.IsNotFound(err) {
		seed := make([]byte, ed25519.SeedSize)
		rand.Read(seed) // it never fails
		var sealed string
		if sealed, err = l.keys.Seal(base64.StdEncoding.EncodeToString(seed), l.installation); err != nil {
			return "", err
		}
		row, err = l.db.License.Create().SetID(rowID).SetInstallationKey(sealed).Save(ctx)
		if ent.IsConstraintError(err) { // another server was faster
			row, err = l.db.License.Get(ctx, rowID)
		}
	}
	if err != nil {
		return "", fmt.Errorf("failed to prepare a license: %w", err)
	}
	key, err := l.key(row)
	if err != nil {
		return "", err
	}
	return licensekey.NewRequest(l.installation, key)
}

// Install replaces the license. One that doesn't work isn't saved.
func (l *License) Install(ctx context.Context, text string) error {
	text = strings.Join(strings.Fields(text), "")
	row, err := l.db.License.Get(ctx, rowID)
	if ent.IsNotFound(err) {
		return fmt.Errorf("%w: this license is for another server", apperr.ErrInvalid)
	}
	if err != nil {
		return fmt.Errorf("failed to read the license: %w", err)
	}
	content, err := l.read(row, text)
	if err != nil {
		return fmt.Errorf("%w: %w", apperr.ErrInvalid, err)
	}
	if !l.now().Before(content.EndsAt) {
		return fmt.Errorf("%w: this license ended on %s", apperr.ErrInvalid, content.EndsAt.Format(time.DateOnly))
	}
	return l.db.WithTx(ctx, func(tx *ent.Tx) error {
		if err := tx.License.UpdateOneID(rowID).SetText(text).Exec(ctx); err != nil {
			return fmt.Errorf("failed to save the license: %w", err)
		}
		audit.InTx(ctx, tx, audit.Event{
			Action: audit.LicenseInstalled, TenantID: audit.Native, Item: audit.Party{Type: "license", ID: content.ID, Name: content.Customer},
			Details: audit.Details{"ends_at": content.EndsAt.Format(time.DateOnly), "billing": string(content.Billing)},
		})
		return nil
	})
}
