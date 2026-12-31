//go:build ee

package auditlog

import (
	"context"
	"fmt"
	"log"
	"maps"
	"slices"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/ee/licensing"
	"platrium/internal/framework/form"
	"platrium/internal/identity"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/auditdestination"
	"platrium/internal/orchestrator"
)

// Admin is how the administrators of an organization choose where its audit log goes. It
// checks the permission itself.
type Admin struct {
	service *Service
	users   *identity.UserStore
	license *licensing.License
}

func NewAdmin(s *Service, us *identity.UserStore, l *licensing.License) *Admin {
	return &Admin{s, us, l}
}

// Destination is where the audit log of an organization goes, as administrators see it.
type Destination struct {
	Type     string
	Settings map[string]string
	// SecretsSet names the secrets that are there.
	SecretsSet    []string
	Enabled       bool
	LastSuccessAt *time.Time
	// FailingSince is since when nothing gets through, and Problem why.
	FailingSince *time.Time
	Problem      string
	// Dropped is how many events were lost since it last began to fail, from when to when.
	Dropped                int
	DroppedFrom, DroppedTo *time.Time
}

// Possible says whether this server can have audit logs.
func (a *Admin) Possible() bool { return a.service.durable }

func (a *Admin) require(ctx context.Context, p authz.Principal) error {
	return orchestrator.Require(ctx, a.users, p, authz.PermAuditManage)
}

// row returns the destination of an organization, or nil if it has none.
func (a *Admin) row(ctx context.Context, tenantID string) (*ent.AuditDestination, error) {
	row, err := a.service.db.AuditDestination.Query().Where(auditdestination.TenantID(tenantID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read where the audit log goes: %w", err)
	}
	return row, nil
}

// existing is row, but returns apperr.ErrNotFound if there is none.
func (a *Admin) existing(ctx context.Context, p authz.Principal) (*ent.AuditDestination, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	row, err := a.row(ctx, p.TenantID)
	if err == nil && row == nil {
		err = fmt.Errorf("%w: the audit log goes nowhere yet", apperr.ErrNotFound)
	}
	return row, err
}

// Get returns the destination of the caller's organization, or nil if it has none.
func (a *Admin) Get(ctx context.Context, p authz.Principal) (*Destination, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	return a.view(ctx, p.TenantID)
}

func (a *Admin) view(ctx context.Context, tenantID string) (*Destination, error) {
	row, err := a.row(ctx, tenantID)
	if row == nil || err != nil {
		return nil, err
	}
	d := &Destination{
		Type: row.Type, Settings: row.Settings, SecretsSet: []string{}, Enabled: row.Enabled, LastSuccessAt: row.LastSuccessAt,
		FailingSince: row.FailingSince, Problem: row.Problem, Dropped: int(row.Dropped), DroppedFrom: row.DroppedFrom, DroppedTo: row.DroppedTo,
	}
	secret, err := a.service.keys.OpenValues(row.Secrets, boundTo(tenantID))
	if err != nil {
		log.Printf("audit: the secrets of the organization %s can't be read: %v", tenantID, err)
	}
	d.SecretsSet = slices.AppendSeq(d.SecretsSet, maps.Keys(secret))
	slices.Sort(d.SecretsSet)
	return d, nil
}

// possible says why no audit log can be switched on, or nil.
func (a *Admin) possible(ctx context.Context) error {
	if err := a.license.Require(ctx, licensing.AuditLog); err != nil {
		return err
	}
	if !a.Possible() {
		return fmt.Errorf("%w: an audit log needs queues that a crash can't empty, so this server needs QUEUE_BACKEND set to redis or sqs", apperr.ErrConflict)
	}
	return nil
}

// Save sets where the audit log goes, if a test event gets there. A new destination is on
// right away. A secret that is left empty stays what it was, unless the address is another one.
func (a *Admin) Save(ctx context.Context, p authz.Principal, kind string, typed map[string]string) (*Destination, error) {
	if err := a.require(ctx, p); err != nil {
		return nil, err
	}
	if err := a.possible(ctx); err != nil {
		return nil, err
	}
	t, err := typeOf(kind)
	if err != nil {
		return nil, err
	}
	before, err := a.row(ctx, p.TenantID)
	if err != nil {
		return nil, err
	}
	var old map[string]string
	moved := false
	if before != nil {
		kept := map[string]string{}
		if moved = elsewhere(t, before, typed); !moved {
			if kept, err = a.service.keys.OpenValues(before.Secrets, boundTo(p.TenantID)); err != nil {
				return nil, fmt.Errorf("%w: the old secret can't be read, so type it again", apperr.ErrInvalid)
			}
		}
		typed, old = form.Keep(t.Fields, typed, kept), before.Settings
	}
	if err := form.Check(t.Fields, typed); err != nil {
		if moved {
			err = fmt.Errorf("%w. With another address, secrets have to be typed again", err)
		}
		return nil, err
	}
	to, err := t.open(a.service.client, typed)
	if err != nil {
		return nil, err
	}
	shown, secret := form.Split(t.Fields, typed)
	details := audit.Details{"type": kind}
	for _, f := range t.Fields {
		if f.Kind != form.Secret {
			details.Change(f.Name, old[f.Name], shown[f.Name])
		} else if secret[f.Name] != "" {
			details[f.Name] = "set"
		}
	}
	if err := a.test(ctx, to, audit.Party{Type: "audit_destination", Name: shown["endpoint"]}); err != nil {
		return nil, err
	}

	sealed, err := a.service.keys.SealValues(secret, boundTo(p.TenantID))
	if err != nil {
		return nil, err
	}
	now := a.service.now().UTC()
	err = a.service.db.WithTx(ctx, func(tx *ent.Tx) error {
		var row *ent.AuditDestination
		var err error
		if before == nil {
			row, err = tx.AuditDestination.Create().SetTenantID(p.TenantID).SetType(kind).SetSettings(shown).SetSecrets(sealed).SetLastSuccessAt(now).Save(ctx)
			if ent.IsConstraintError(err) {
				return fmt.Errorf("%w: another administrator was faster", apperr.ErrConflict)
			}
		} else {
			row, err = tx.AuditDestination.UpdateOneID(before.ID).SetType(kind).SetSettings(shown).SetSecrets(sealed).
				SetLastSuccessAt(now).ClearFailingSince().SetProblem("").Save(ctx)
		}
		if err != nil {
			return fmt.Errorf("failed to save where the audit log goes: %w", err)
		}
		audit.InTx(ctx, tx, audit.Event{Action: audit.DestinationChanged, Item: party(row), Details: details, Always: true})
		return nil
	})
	if err != nil {
		return nil, err
	}
	a.service.turns.works(p.TenantID)
	if moved {
		// Whoever watches the old one has to hear of it there.
		a.tell(ctx, before, audit.Event{Action: audit.DestinationChanged, Details: details})
	}
	return a.after(ctx, p.TenantID)
}

// elsewhere says whether the settings lead to another place than those that are saved.
func elsewhere(t Type, before *ent.AuditDestination, typed map[string]string) bool {
	return t.Name != before.Type || slices.ContainsFunc(t.Fields, func(f form.Field) bool {
		return f.Place && typed[f.Name] != before.Settings[f.Name]
	})
}

// after tells everybody about a change, and returns what is there now.
func (a *Admin) after(ctx context.Context, tenantID string) (*Destination, error) {
	if err := a.service.load(ctx); err != nil {
		log.Printf("audit: %v", err)
	}
	a.service.changed()
	return a.view(ctx, tenantID)
}

// SetEnabled switches the audit log on, if a test event gets there, or off. What happened before
// that is still sent.
func (a *Admin) SetEnabled(ctx context.Context, p authz.Principal, enabled bool) (*Destination, error) {
	row, err := a.existing(ctx, p)
	if err != nil {
		return nil, err
	}
	action := audit.DestinationDisabled
	if enabled {
		action = audit.DestinationEnabled
		if err := a.possible(ctx); err != nil {
			return nil, err
		}
		if err := a.testSaved(ctx, row); err != nil {
			return nil, err
		}
	}
	err = a.service.db.WithTx(ctx, func(tx *ent.Tx) error {
		audit.InTx(ctx, tx, audit.Event{Action: action, Item: party(row), Always: true})
		return tx.AuditDestination.UpdateOneID(row.ID).SetEnabled(enabled).Exec(ctx)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to switch the audit log on or off: %w", err)
	}
	return a.after(ctx, p.TenantID)
}

// Test sends a test event to the destination that is saved.
func (a *Admin) Test(ctx context.Context, p authz.Principal) error {
	row, err := a.existing(ctx, p)
	if err != nil {
		return err
	}
	return a.testSaved(ctx, row)
}

// Delete removes a destination that is off. What still waits for it is lost.
func (a *Admin) Delete(ctx context.Context, p authz.Principal) error {
	row, err := a.existing(ctx, p)
	if err != nil {
		return err
	}
	n, err := a.service.db.AuditDestination.Delete().Where(auditdestination.ID(row.ID), auditdestination.Enabled(false)).Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete where the audit log goes: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: switch the audit log off first", apperr.ErrConflict)
	}
	a.tell(ctx, row, audit.Event{Action: audit.DestinationDeleted})
	_, err = a.after(ctx, p.TenantID)
	return err
}

func (a *Admin) testSaved(ctx context.Context, row *ent.AuditDestination) error {
	to, err := a.service.open(row)
	if err != nil {
		return err
	}
	return a.test(ctx, to, party(row))
}

// test sends one event right away, and returns apperr.ErrInvalid with what is wrong.
func (a *Admin) test(ctx context.Context, to destination, item audit.Party) error {
	e, _ := audit.Filled(ctx, audit.Event{Action: audit.DestinationTested, Item: item})
	lost, err := to.send(ctx, []audit.Event{e})
	if err != nil {
		log.Printf("audit: a test event of the organization %s did not arrive: %v", e.TenantID, err)
		return fmt.Errorf("%w: the test event didn't arrive. %s", apperr.ErrInvalid, shown(err))
	}
	if lost > 0 {
		return fmt.Errorf("%w: it took the test event, but didn't keep it", apperr.ErrInvalid)
	}
	return nil
}

// tell sends an event to a destination that isn't the organization's any more.
func (a *Admin) tell(ctx context.Context, old *ent.AuditDestination, e audit.Event) {
	to, err := a.service.open(old)
	if err == nil {
		e.Item = party(old)
		e, _ = audit.Filled(ctx, e)
		_, err = to.send(ctx, []audit.Event{e})
	}
	if err != nil {
		log.Printf("audit: the old destination of the organization %s could not be told: %v", old.TenantID, err)
	}
}
