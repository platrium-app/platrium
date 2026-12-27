package session

import (
	"context"
	"encoding/gob"
	"errors"
	"net/http"
	"time"

	"github.com/alexedwards/scs/v2"
	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/audit"
	"platrium/internal/auth/token"
)

func init() {
	gob.Register(&PlatriumSession{})
}

type contextKey string

const (
	sessionContextKey contextKey = "auth_session"
	// StoreKey is the key used to store the PlatriumSession struct in the SCS session backend.
	StoreKey = "platrium_session_info"
)

// PlatriumSession holds user session state.
type PlatriumSession struct {
	// ID names the session, in the audit log for example. Knowing it lets nobody in.
	ID       string `json:"id"`
	UserID   string `json:"user_id"`
	TenantID string `json:"tenant_id"`
	Email    string `json:"email"`
	// IssuedAt is when the user signed in (or, for a bearer token, when it was
	// created). A user's sessions_valid_after voids sessions issued before it.
	// Sessions saved before it existed read as zero and so predate any revocation.
	IssuedAt time.Time `json:"issued_at"`
}

// NewManager initializes a new SCS SessionManager with platrium_sid cookie settings.
func NewManager() *scs.SessionManager {
	sm := scs.New()
	sm.Lifetime = 72 * time.Hour
	sm.IdleTimeout = 36 * time.Hour // sliding expiration
	sm.Cookie.Name = "platrium_sid"
	sm.Cookie.HttpOnly = true
	sm.Cookie.SameSite = http.SameSiteLaxMode
	sm.Cookie.Secure = false
	return sm
}

// SignedIn returns an error if the session or token that a context was authenticated
// with has ended since, by signing out for example. It is for connections that stay
// open; a request has just been authenticated. That the user was disabled or signed out
// everywhere is for actor.Resolver to find out.
func SignedIn(sm *scs.SessionManager, tokens *token.Store) func(context.Context) error {
	return func(ctx context.Context) error {
		info, ok := AuthInfoFromContext(ctx)
		if !ok {
			return token.ErrInvalidToken
		}
		if info.TokenID != "" {
			return tokens.StillValid(ctx, info.TokenID)
		}
		_, found, err := sm.Store.Find(sm.Token(ctx))
		if err == nil && !found {
			err = errors.New("the session has ended")
		}
		return err
	}
}

// New returns a session that begins now.
func New(tenantID, userID, email string) *PlatriumSession {
	return &PlatriumSession{ID: nanoid.Must(), TenantID: tenantID, UserID: userID, Email: email, IssuedAt: time.Now().UTC()}
}

// Credential is what the audit log says about the session.
func (s *PlatriumSession) Credential() audit.Party { return audit.Party{Type: "session", ID: s.ID} }

// WithSession injects a PlatriumSession into the context.
func WithSession(ctx context.Context, sess *PlatriumSession) context.Context {
	ctx = audit.As(ctx, sess.TenantID, audit.User(sess.UserID, sess.Email), sess.Credential())
	return context.WithValue(ctx, sessionContextKey, sess)
}

// FromContext retrieves a PlatriumSession from the context.
func FromContext(ctx context.Context) (*PlatriumSession, bool) {
	sess, ok := ctx.Value(sessionContextKey).(*PlatriumSession)
	return sess, ok && sess != nil
}
