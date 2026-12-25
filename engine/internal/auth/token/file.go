package token

import (
	"context"
	"fmt"
	"strings"
	"time"

	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/filetoken"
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
	TenantID string
	UserID   string
	FileID   string
	MayWrite bool
	// IssuedAt is when the token was made. A user's sessions_valid_after voids those from before.
	IssuedAt time.Time
	EndsAt   time.Time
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
	secret, err := newSecret(FilePrefix)
	if err != nil {
		return "", fmt.Errorf("failed to generate token: %w", err)
	}
	create := s.db.FileToken.Create().
		SetTenantID(g.TenantID).SetUserID(g.UserID).SetFileID(g.FileID).
		SetMayWrite(g.MayWrite).SetEndsAt(g.EndsAt).SetTokenHash(Hash(secret))
	if madeWith != "" {
		create.SetAuthTokenID(madeWith)
	}
	if err := create.Exec(ctx); err != nil {
		return "", fmt.Errorf("failed to create token: %w", err)
	}
	return secret, nil
}

// Validate returns what a secret allows. Whether the user is still welcome, and may still open
// the file, is for the caller to check.
func (s *FileStore) Validate(ctx context.Context, secret string) (*FileGrant, error) {
	if !LooksLikeFileToken(secret) {
		return nil, ErrInvalidToken
	}
	row, err := s.db.FileToken.Query().Where(filetoken.TokenHash(Hash(secret)), filetoken.EndsAtGT(s.now())).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, fmt.Errorf("failed to look up token: %w", err)
	}
	return &FileGrant{
		TenantID: row.TenantID, UserID: row.UserID, FileID: row.FileID, MayWrite: row.MayWrite,
		IssuedAt: row.CreatedAt, EndsAt: row.EndsAt,
	}, nil
}

// DeleteEnded removes the tokens that no longer work because of their age.
func (s *FileStore) DeleteEnded(ctx context.Context) (int, error) {
	n, err := s.db.FileToken.Delete().Where(filetoken.EndsAtLTE(s.now())).Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to delete the ended file tokens: %w", err)
	}
	return n, nil
}
