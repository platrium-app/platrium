package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/alexedwards/scs/v2"
	"github.com/go-chi/chi/v5"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/auth/session"
	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
)

// AuthManager is the core domain service that processes successful logins.
// It acts as the bridge between the protocol handlers and the database / Session layer.
type AuthManager interface {
	// HandleFederatedLogin takes the normalized claims of a sign-in an external
	// provider has already verified, ensures the user exists (creating them when
	// the provider allows it), and starts the browser session.
	HandleFederatedLogin(ctx context.Context, handoff IdpAuthHandoff) error
}

// Protocol is how people sign in at an external provider.
type Protocol interface {
	// Begin starts a sign-in for the browser behind w and r and returns the address to send
	// it to. returnTo is where the user lands afterwards.
	Begin(w http.ResponseWriter, r *http.Request, idpID, returnTo string) (string, error)
	// Routes adds where providers send people back to, below /api.
	Routes(r chi.Router)
}

// UserProvisioner creates the platform identity (user row and private drive)
// that every IdP's users have. The orchestrator implements it; it is an
// interface here only because the orchestrator imports this package.
type UserProvisioner interface {
	ProvisionUserTx(ctx context.Context, tx *ent.Tx, p identity.CreateUserParams) (*identity.User, error)
}

// Manager is the AuthManager.
type Manager struct {
	db          *db.DB
	idps        *IdpStore
	users       *identity.UserStore
	provisioner UserProvisioner
	sessions    *scs.SessionManager
}

var _ AuthManager = (*Manager)(nil)

func NewManager(d *db.DB, idps *IdpStore, users *identity.UserStore, p UserProvisioner, sessions *scs.SessionManager) *Manager {
	return &Manager{db: d, idps: idps, users: users, provisioner: p, sessions: sessions}
}

// HandleFederatedLogin signs in the user a provider vouched for. Identity is
// the pair (provider, subject): an account is never found or merged by email,
// so one provider can not sign in as a user of another.
func (m *Manager) HandleFederatedLogin(ctx context.Context, h IdpAuthHandoff) error {
	idp, err := m.idps.GetIdpById(ctx, h.IdpProviderID)
	if err != nil {
		return fmt.Errorf("%w: identity provider", apperr.ErrNotFound)
	}
	if idp.IsLocal() {
		return fmt.Errorf("%w: the built-in provider does not sign in through federation", apperr.ErrInvalid)
	}
	email := strings.TrimSpace(h.Email)
	if h.SubjectID == "" || email == "" {
		return fmt.Errorf("%w: a subject and an email address are required", apperr.ErrInvalid)
	}
	name := strings.TrimSpace(h.DisplayName)
	if name == "" {
		name = email
	}

	user, err := m.resolveUser(ctx, idp, h, email, name)
	if err != nil {
		who := audit.User("", email)
		if user != nil {
			who.ID = user.ID
		}
		idp.NoteSignIn(ctx, who, nil, err)
		return err
	}

	// A fresh session ID on privilege change defeats session fixation.
	sess := session.New(idp.TenantID, user.ID, user.Email)
	m.sessions.Put(ctx, session.StoreKey, sess)
	err = m.sessions.RenewToken(ctx)
	idp.NoteSignIn(ctx, audit.User(user.ID, user.Email), sess, err)
	return err
}

// resolveUser returns the user for (idp, subject), admitted and with their
// profile current. If they are not admitted, the user is returned with the error. It creates the user on a first sign-in when the provider
// allows it.
func (m *Manager) resolveUser(ctx context.Context, idp *IdpProvider, h IdpAuthHandoff, email, name string) (*identity.User, error) {
	user, _, err := m.users.GetUserByExternalId(ctx, idp.ID, h.SubjectID)
	if errors.Is(err, identity.ErrNotFound) {
		user, err = m.firstSignIn(ctx, idp, h, email, name)
		if errors.Is(err, identity.ErrConflict) {
			// Lost a race with this user's other first sign-in: theirs won.
			user, _, err = m.users.GetUserByExternalId(ctx, idp.ID, h.SubjectID)
		} else {
			return user, err
		}
	}
	if err != nil {
		return nil, err
	}

	if err := idp.Admit(email, user); err != nil {
		return user, err // the audit log names them
	}
	// The provider is the source of truth for who this person is.
	if user.Email != email || user.DisplayName != name {
		details := audit.Details{"source": idp.Name}
		details.Change("email", user.Email, email)
		details.Change("name", user.DisplayName, name)
		err := m.db.WithTx(ctx, func(tx *ent.Tx) error {
			audit.InTx(ctx, tx, audit.Event{
				Action: audit.UserRenamed, TenantID: idp.TenantID, Actor: audit.System, Item: audit.User(user.ID, email), Details: details,
			})
			return m.users.SyncProfileTx(ctx, tx, idp.TenantID, user.ID, email, name)
		})
		if err != nil {
			return nil, err
		}
		user.Email, user.DisplayName = email, name
	}
	return user, nil
}

func (m *Manager) firstSignIn(ctx context.Context, idp *IdpProvider, h IdpAuthHandoff, email, name string) (*identity.User, error) {
	if err := idp.Admit(email, nil); err != nil {
		return nil, err
	}
	if !idp.JITUsers {
		return nil, ErrNotProvisioned
	}
	if h.MayCreate != nil {
		if err := h.MayCreate(ctx); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrNotProvisioned, err)
		}
	}
	// The policy was checked when it was saved; the database is not trusted to
	// still hold a safe one.
	if err := ValidateJITRole(idp.DefaultRole); err != nil {
		return nil, err
	}

	var user *identity.User
	err := m.db.WithTx(ctx, func(tx *ent.Tx) error {
		var err error
		user, err = m.provisioner.ProvisionUserTx(ctx, tx, identity.CreateUserParams{
			TenantID:    idp.TenantID,
			IdpID:       idp.ID,
			ExternalID:  h.SubjectID,
			Email:       email,
			DisplayName: name,
			Role:        idp.DefaultRole,
		})
		if err != nil {
			return err
		}
		audit.InTx(ctx, tx, audit.Event{
			Action: audit.UserCreated, TenantID: idp.TenantID, Actor: audit.System, Item: audit.User(user.ID, email),
			Details: audit.Details{"role": idp.DefaultRole, "source": idp.Name},
		})
		return nil
	})
	return user, err
}
