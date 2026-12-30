// Package redirect has what the protocols share that send people to their identity provider
// and get them back: the cookie of a sign-in in progress, and how it ends.
package redirect

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"platrium/internal/auth"
)

// TTL is how long a sign-in may take between leaving for the provider and coming back.
const TTL = 10 * time.Minute

// NewState returns an unpredictable name for a sign-in.
func NewState() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// CookiePrefix starts the name of the cookie carrying one sign-in in progress; the rest is a
// short hash of the sign-in's state, so every sign-in has a cookie of its own and tabs never
// overwrite each other.
const CookiePrefix = "platrium_authverify_"

// Cookie is where a browser keeps a sign-in in progress.
type Cookie struct {
	// Path is where the provider sends people back to. Nothing else needs the cookie.
	Path     string
	Secure   bool
	SameSite http.SameSite
}

func (c Cookie) cookie(state, value string, maxAge int) *http.Cookie {
	sum := sha256.Sum256([]byte(state))
	return &http.Cookie{
		Name: CookiePrefix + hex.EncodeToString(sum[:6]), Value: value, Path: c.Path, MaxAge: maxAge,
		HttpOnly: true, Secure: c.Secure, SameSite: c.SameSite,
	}
}

// Set hands the browser what it has to bring back. The caller seals it.
func (c Cookie) Set(w http.ResponseWriter, state, sealed string) {
	http.SetCookie(w, c.cookie(state, sealed, int(TTL.Seconds())))
}

// Take returns what the browser brought back, or "". It works once: the cookie is removed
// whatever comes of the sign-in.
func (c Cookie) Take(w http.ResponseWriter, r *http.Request, state string) string {
	if state == "" {
		return ""
	}
	gone := c.cookie(state, "", -1)
	http.SetCookie(w, gone)
	if k, err := r.Cookie(gone.Name); err == nil {
		return k.Value
	}
	return ""
}

// maxReturnTo bounds the post-login path, which travels in a cookie.
const maxReturnTo = 512

// SafeReturnTo reduces a requested post-login destination to a same-origin
// path, so a sign-in link can not bounce the user to another site.
func SafeReturnTo(raw string) string {
	if raw == "" || len(raw) > maxReturnTo || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") ||
		strings.ContainsAny(raw, "\\\r\n") {
		return "/"
	}
	return raw
}

// Sign-in failures send the user back to the login page with one of these
// codes. The detail goes to the log, never to the browser.
const (
	Denied    = "sso_denied"     // the user or the provider declined
	Expired   = "sso_expired"    // stale, replayed or foreign callback
	noAccount = "sso_no_account" // no account, and none may be created, or the email is not allowed
	disabled  = "sso_disabled"   // the account or the provider is disabled
	Failed    = "sso_failed"     // anything else
)

// Refuse sends the browser back to the login page. Seeing other makes it a GET, also after
// a provider had it POST something.
func Refuse(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/login?"+url.Values{"error": {code}}.Encode(), http.StatusSeeOther)
}

// SignIn signs in whom a protocol vouches for and sends the browser on. It returns the
// result for the metrics.
func SignIn(w http.ResponseWriter, r *http.Request, m auth.AuthManager, h auth.IdpAuthHandoff, returnTo string) string {
	err := m.HandleFederatedLogin(r.Context(), h)
	if err == nil {
		http.Redirect(w, r, returnTo, http.StatusSeeOther)
		return "ok"
	}
	log.Printf("sign-in through idp %s: %v", h.IdpProviderID, err)
	switch {
	case errors.Is(err, auth.ErrNotProvisioned), errors.Is(err, auth.ErrEmailNotAllowed):
		Refuse(w, r, noAccount)
	case errors.Is(err, auth.ErrUserDisabled), errors.Is(err, auth.ErrProviderDisabled):
		Refuse(w, r, disabled)
	default:
		Refuse(w, r, Failed)
		return "error"
	}
	return "refused"
}
