//go:build ee

package eesaml

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/attrname"
	"github.com/crewjam/saml/x/samlsp"
	"github.com/go-chi/chi/v5"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/auth"
	"platrium/internal/auth/protocol/redirect"
	"platrium/internal/ee/licensing"
	"platrium/internal/infra/kvstore"
	"platrium/internal/infra/telemetry"
	"platrium/internal/secrets"
)

// maxResponse is how large the form with the answer of a provider can be.
const maxResponse = 1 << 20

// SignIns is SAML as one of the protocols that people sign in with.
type SignIns struct {
	store   *Store
	sealer  *secrets.Sealer
	used    used
	manager auth.AuthManager
	license *licensing.License
}

var _ auth.Protocol = (*SignIns)(nil)

func NewSignIns(s *Store, sealer *secrets.Sealer, kv kvstore.KVStore, m auth.AuthManager, l *licensing.License) *SignIns {
	return &SignIns{store: s, sealer: sealer, used: used{kv}, manager: m, license: l}
}

// flow is a sign-in in progress.
type flow struct {
	IdpID, RequestID, ReturnTo string
	StartedAt                  time.Time
}

// cookie comes back with a form that the provider's page sends, which browsers only allow
// with SameSite=None, and that only with Secure. They take localhost as secure.
var cookie = redirect.Cookie{Path: path, Secure: true, SameSite: http.SameSiteNoneMode}

func (s *SignIns) Routes(r chi.Router) {
	r.Post("/auth/saml/{idpId}/acs", s.answer)
	r.Get("/auth/saml/{idpId}/metadata", s.metadata)
}

// config is Platrium as the service provider that this identity provider knows.
func (s *SignIns) config(c *Connection) (*samlsp.Config, error) {
	key, certificate, err := s.store.key(c.row)
	if err != nil {
		return nil, err
	}
	options := []samlsp.Option{
		samlsp.WithSigningKey(key, certificate), samlsp.WithEncryptionKey(key, certificate),
		samlsp.WithNameIDFormat(saml.UnspecifiedNameIDFormat), samlsp.WithReplayState(s.used),
	}
	provider := samlsp.MetadataFunc(func(context.Context) (*saml.EntityDescriptor, error) {
		return nil, errors.New("the metadata of the provider can't be used any more")
	})
	if c.Provider != nil {
		provider = samlsp.StaticMetadata(c.Provider.metadata)
		if c.Provider.wantsSigned {
			options = append(options, samlsp.SignAuthnRequests)
		}
	}
	return samlsp.New(s.store.EntityID(c.ID), provider, options...)
}

func (s *SignIns) Begin(w http.ResponseWriter, r *http.Request, idpID, returnTo string) (string, error) {
	c, err := s.store.Get(r.Context(), idpID)
	if err != nil {
		return "", err
	}
	s.store.refresh(r.Context(), c)
	config, err := s.config(c)
	if err != nil {
		return "", err
	}
	state, err := redirect.NewState()
	if err != nil {
		return "", err
	}
	request, err := config.AuthnRequest(r.Context(), state, samlsp.WithBinding(saml.HTTPRedirectBinding))
	if err != nil {
		return "", fmt.Errorf("failed to ask SAML provider %s: %w", idpID, err)
	}
	raw, err := json.Marshal(flow{IdpID: idpID, RequestID: request.ID, ReturnTo: redirect.SafeReturnTo(returnTo), StartedAt: time.Now()})
	if err != nil {
		return "", err
	}
	sealed, err := s.sealer.Seal(string(raw), state)
	if err != nil {
		return "", err
	}
	cookie.Set(w, state, sealed)
	return request.RedirectURL().String(), nil
}

// metadata is what a provider can read about Platrium.
func (s *SignIns) metadata(w http.ResponseWriter, r *http.Request) {
	c, err := s.store.Get(r.Context(), chi.URLParam(r, "idpId"))
	if errors.Is(err, apperr.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	var config *samlsp.Config
	if err == nil {
		config, err = s.config(c)
	}
	if err != nil {
		log.Printf("saml metadata: %v", err)
		http.Error(w, "Something went wrong.", http.StatusInternalServerError)
		return
	}
	config.ServeMetadata(w, r)
}

// errNotStarted means that the answer isn't for a sign-in that this browser started just now.
var errNotStarted = errors.New("the sign-in is over, or was started somewhere else")

// answer is what the provider has the browser send after somebody signed in there.
func (s *SignIns) answer(w http.ResponseWriter, r *http.Request) {
	ctx, idpID, result := r.Context(), chi.URLParam(r, "idpId"), "refused"
	defer func() { telemetry.SignIns.Add(ctx, 1, "saml", result) }()
	r.Body = http.MaxBytesReader(w, r.Body, maxResponse)
	if err := r.ParseForm(); err != nil {
		redirect.Refuse(w, r, redirect.Failed)
		return
	}

	state := r.PostForm.Get("RelayState")
	sealed := cookie.Take(w, r, state)
	if sealed == "" && unsolicited(r.PostForm.Get("SAMLResponse")) {
		// Somebody chose Platrium at the provider. Nothing says that it was the person whose
		// browser this is, so it only starts a sign-in, which the provider answers at once.
		result = "ok"
		http.Redirect(w, r, "/api/auth/login?"+url.Values{"idp": {idpID}, "return_to": {redirect.SafeReturnTo(state)}}.Encode(), http.StatusSeeOther)
		return
	}

	c, handoff, returnTo, err := s.verify(r, idpID, state, sealed)
	if err == nil {
		handoff.MayCreate = func(ctx context.Context) error { return s.license.Require(ctx, licensing.SAML) }
		result = redirect.SignIn(w, r, s.manager, *handoff, returnTo)
		return
	}
	log.Printf("saml answer: idp %s: %v", idpID, reason(err))
	var status saml.ErrBadStatus
	switch {
	case errors.Is(err, errNotStarted): // anybody can send these, so the audit log has none
		redirect.Refuse(w, r, redirect.Expired)
	case errors.As(err, &status):
		c.NoteSignIn(ctx, audit.User("", ""), nil, err)
		redirect.Refuse(w, r, redirect.Denied)
	default:
		result = "error"
		if c != nil {
			c.NoteSignIn(ctx, audit.User("", ""), nil, err)
		}
		redirect.Refuse(w, r, redirect.Failed)
	}
}

// reason is what the library found, which its errors only tell if they are asked.
func reason(err error) error {
	var invalid *saml.InvalidResponseError
	if errors.As(err, &invalid) {
		return invalid.PrivateErr
	}
	return err
}

// unsolicited says whether nobody asked for this answer. It is only good for choosing what
// to do next, because nobody checked who sent it.
func unsolicited(encoded string) bool {
	text, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return false
	}
	for d := xml.NewDecoder(bytes.NewReader(text)); ; {
		token, err := d.Token()
		if err != nil {
			return false
		}
		if start, ok := token.(xml.StartElement); ok {
			for _, a := range start.Attr {
				if a.Name.Local == "InResponseTo" {
					return false
				}
			}
			return start.Name.Local == "Response"
		}
	}
}

// verify returns whom the provider vouches for, and where they wanted to go.
func (s *SignIns) verify(r *http.Request, idpID, state, sealed string) (*Connection, *auth.IdpAuthHandoff, string, error) {
	raw, err := s.sealer.Open(sealed, state)
	if err != nil {
		return nil, nil, "", errNotStarted
	}
	var f flow
	if err := json.Unmarshal([]byte(raw), &f); err != nil || f.IdpID != idpID || time.Since(f.StartedAt) > redirect.TTL {
		return nil, nil, "", errNotStarted
	}
	c, err := s.store.Get(r.Context(), idpID)
	if err != nil {
		return nil, nil, "", err
	}
	config, err := s.config(c)
	if err != nil {
		return c, nil, "", err
	}
	a, err := config.ParseResponse(r.Context(), r, samlsp.WithRequestID(f.RequestID), samlsp.WithExpectedIssuer(c.row.EntityID))
	if err != nil {
		return c, nil, "", err
	}
	h, err := c.handoff(a)
	return c, h, f.ReturnTo, err
}

// The usual names of attributes: those of Okta, Google and others where an administrator types
// them, then those of Microsoft, and of LDAP.
var (
	emails      = []string{"email", "mail", "emailAddress", attrname.ClaimEmailAddress, attrname.Mail, "urn:oid:1.2.840.113549.1.9.1"}
	names       = []string{"displayName", "name", attrname.EntraDisplayName, attrname.DisplayName, "cn", attrname.CommonName, attrname.ClaimCommonName}
	givenNames  = []string{"firstName", "givenName", attrname.ClaimGivenName, attrname.GivenName}
	familyNames = []string{"lastName", "surname", "sn", "familyName", attrname.ClaimSurname, attrname.Surname}
)

// handoff maps what the provider says about a person.
func (c *Connection) handoff(a *samlsp.Assertion) (*auth.IdpAuthHandoff, error) {
	first := func(chosen string, usual []string) string {
		if chosen != "" {
			usual = []string{chosen}
		}
		for _, name := range usual {
			for _, attribute := range a.Attributes {
				if strings.EqualFold(attribute.Name, name) {
					if v := strings.TrimSpace(a.Attributes.Get(attribute.Name)); v != "" {
						return v
					}
				}
			}
		}
		return ""
	}

	subject := strings.TrimSpace(a.Subject)
	if c.Mapping.Subject != "" {
		subject = first(c.Mapping.Subject, nil)
	} else if a.NameID.Format == string(saml.TransientNameIDFormat) {
		return nil, errors.New("the NameID is another one at every sign-in (transient)")
	}
	if subject == "" {
		return nil, fmt.Errorf("the provider sent no %s", cmp.Or(c.Mapping.Subject, "NameID"))
	}
	email := first(c.Mapping.Email, emails)
	if email == "" && c.Mapping.Email == "" && strings.Contains(a.Subject, "@") {
		email = strings.TrimSpace(a.Subject)
	}
	if email == "" {
		return nil, fmt.Errorf("the provider sent no email address (attribute %s)", cmp.Or(c.Mapping.Email, emails[0]))
	}
	name := first(c.Mapping.Name, names)
	if name == "" {
		name = strings.TrimSpace(first("", givenNames) + " " + first("", familyNames))
	}
	return &auth.IdpAuthHandoff{IdpProviderID: c.ID, SubjectID: subject, Email: email, EmailVerified: true, DisplayName: name}, nil
}

// used remembers which assertions somebody signed in with, for all servers of a cluster.
type used struct{ kv kvstore.KVStore }

func (u used) Consume(ctx context.Context, key []byte, until time.Time) error {
	return u.kv.WriteTx(ctx, func(tx kvstore.Tx) error {
		k := kvstore.Key{Namespace: kvstore.NSUsedAssertion, ID: hex.EncodeToString(key)}
		if _, err := tx.Get(k); err == nil {
			return saml.ErrAssertionReplayed
		} else if !errors.Is(err, kvstore.ErrNotFound) {
			return err
		}
		return tx.Set(k, []byte{1}, kvstore.WithTTL(max(time.Until(until), time.Second)+time.Second))
	})
}
