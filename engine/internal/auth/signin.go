package auth

import (
	"context"
	"errors"
	"net/mail"

	"platrium/internal/audit"
	"platrium/internal/auth/session"
)

// ErrWrongPassword means that the email address or the password isn't right.
var ErrWrongPassword = errors.New("wrong email address or password")

// refusals are the reasons that an audit log gives for refusing a sign-in.
var refusals = []error{ErrWrongPassword, ErrProviderDisabled, ErrUserDisabled, ErrEmailNotAllowed, ErrNotProvisioned}

// Party is what the audit log says about the provider.
func (i *IdpProvider) Party() audit.Party {
	return audit.Party{Type: "identity_provider", ID: i.ID, Name: i.Name}
}

// NoteSignIn records that somebody signed in, or err if they could not. A user without an ID
// is only what somebody typed.
func (i *IdpProvider) NoteSignIn(ctx context.Context, who audit.Party, sess *session.PlatriumSession, err error) {
	e := audit.Event{Action: audit.SignIn, TenantID: i.TenantID, Actor: who, Item: i.Party()}
	if _, bad := mail.ParseAddress(who.Name); bad != nil && who.ID == "" {
		e.Actor.Name = "" // it may be a password in the wrong field
	}
	if sess != nil {
		e.Credential = sess.Credential()
	}
	if err != nil {
		e.Outcome, e.Reason = audit.Failed, "it did not work"
		for _, r := range refusals {
			if errors.Is(err, r) {
				e.Outcome, e.Reason = audit.Refused, r.Error()
			}
		}
	}
	audit.Note(ctx, e)
}
