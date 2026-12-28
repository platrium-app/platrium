package token

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"platrium/internal/audit"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/filetoken"
	"platrium/internal/secrets"
)

// FilePrefix marks file tokens. It differs from Prefix, so whatever takes a user's tokens
// refuses these.
const FilePrefix = "plf_"

// MaxFileLifetime is how long a file token can work. Twelve hours is a long working day in an
// editor.
const MaxFileLifetime = 12 * time.Hour

// LooksLikeFileToken reports whether a bearer value has the shape of a file token.
func LooksLikeFileToken(v string) bool { return strings.HasPrefix(v, FilePrefix) }

// FileGrant is what a file token allows: to act as a user, on one file.
type FileGrant struct {
	ID string // empty until it is issued
	// App is the WorkSpace app that it is for, or empty.
	App string
	// Email is that of the user, if the audit log needs to know.
	Email    string
	TenantID string
	UserID   string
	FileID   string
	MayWrite bool
	// IssuedAt is when the token was made. A user's sessions_valid_after voids those from before.
	IssuedAt time.Time
	EndsAt   time.Time

	name string
}

func (g *FileGrant) parties() (user, credential audit.Party) {
	return audit.User(g.UserID, g.Email), audit.Party{Type: "file_token", ID: g.ID, Name: g.name}
}

// As says in the context that what comes is done with the token.
func (g *FileGrant) As(ctx context.Context) context.Context {
	user, credential := g.parties()
	return audit.As(ctx, g.TenantID, user, credential)
}

// Refused tells the audit log that the token was used, but doesn't work.
func (g *FileGrant) Refused(ctx context.Context, why string) {
	user, credential := g.parties()
	audit.RefuseToken(ctx, g.TenantID, user, credential, why)
}

// FileStore persists file tokens.
type FileStore struct {
	db  *db.DB
	now func() time.Time
}

func NewFileStore(d *db.DB) *FileStore {
	return &FileStore{db: d, now: func() time.Time { return time.Now().UTC() }}
}

// Issue creates a token for a file and returns its secret. madeWith is the ID of the token the
// user made it with, or empty for a browser. The caller has checked the user's access.
func (s *FileStore) Issue(ctx context.Context, g FileGrant, madeWith string) (string, error) {
	secret := secrets.NewToken(FilePrefix)
	err := s.db.WithTx(ctx, func(tx *ent.Tx) error {
		name, action := g.App, audit.FileOpenedInApp
		if name == "" {
			name, action = "a browser", audit.FileTokenMade
		}
		create := tx.FileToken.Create().
			SetTenantID(g.TenantID).SetUserID(g.UserID).SetFileID(g.FileID).
			SetMayWrite(g.MayWrite).SetEndsAt(g.EndsAt).SetTokenHash(secrets.HashToken(secret))
		if madeWith != "" {
			with, err := tx.AuthToken.Get(ctx, madeWith)
			if err != nil {
				return err
			}
			if create.SetAuthTokenID(madeWith); g.App == "" {
				name = with.Name
			}
		}
		made, err := create.SetName(name).Save(ctx)
		if err != nil {
			return err
		}
		file, err := tx.DriveItem.Get(ctx, g.FileID)
		if err != nil {
			return err
		}
		return audit.Items(ctx, tx, action, audit.Details{
			"token.id": made.ID, "token.may_write": strconv.FormatBool(g.MayWrite), "token.ends_at": g.EndsAt.Format(time.RFC3339), "app": g.App,
		}, file)
	})
	if err != nil {
		return "", fmt.Errorf("failed to create token: %w", err)
	}
	return secret, nil
}

// Validate returns what a secret allows. Whether the user is still welcome, and may still open
// the file, is for the caller to check.
func (s *FileStore) Validate(ctx context.Context, secret string) (*FileGrant, error) {
	if !LooksLikeFileToken(secret) {
		return nil, unknown(ctx)
	}
	row, err := s.db.FileToken.Query().Where(filetoken.TokenHash(secrets.HashToken(secret))).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, unknown(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to look up token: %w", err)
	}
	g := &FileGrant{
		ID: row.ID, TenantID: row.TenantID, UserID: row.UserID, FileID: row.FileID, MayWrite: row.MayWrite,
		IssuedAt: row.CreatedAt, EndsAt: row.EndsAt,
	}
	if audit.Wanted(ctx, g.TenantID) {
		if u, err := row.QueryUser().Only(ctx); err == nil {
			g.Email = u.Email
		}
	}
	g.name = row.Name
	if !row.EndsAt.After(s.now()) {
		g.Refused(ctx, "it ended")
		return nil, ErrInvalidToken
	}
	return g, nil
}

// DeleteEnded removes the tokens that no longer work because of their age.
func (s *FileStore) DeleteEnded(ctx context.Context) (int, error) {
	n, err := s.db.FileToken.Delete().Where(filetoken.EndsAtLTE(s.now())).Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to delete the ended file tokens: %w", err)
	}
	return n, nil
}
