//go:build ee

package eesaml

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/attrname"
	"github.com/go-chi/chi/v5"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/audit/audittest"
	"platrium/internal/auth"
	"platrium/internal/auth/protocol/redirect"
	"platrium/internal/authz"
	"platrium/internal/ee/licensing"
	"platrium/internal/ee/licensing/licensingtest"
	"platrium/internal/ee/saml/samltest"
	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/kvstore"
	"platrium/internal/safehttp"
	"platrium/internal/secrets"
)

const app = "https://files.example.com"

// env is an organization with an identity provider that speaks SAML.
type env struct {
	t      *testing.T
	db     *db.DB
	idp    *samltest.Provider
	admin  *Admin
	store  *Store
	router *chi.Mux
	events *audittest.Recorder

	tenant, id string
	boss       authz.Principal

	got []auth.IdpAuthHandoff
	err error
}

func (e *env) HandleFederatedLogin(_ context.Context, h auth.IdpAuthHandoff) error {
	e.got = append(e.got, h)
	return e.err
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx, d := t.Context(), dbtest.New(t)
	users, idps := identity.NewUserStore(d), auth.NewIdpStore(d)
	kv, err := kvstore.Open(ctx, kvstore.Config{Backend: "badger", Badger: kvstore.BadgerConfig{Path: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	keys := secrets.New("test-key")
	e := &env{t: t, db: d, idp: samltest.New(t), events: &audittest.Recorder{}, router: chi.NewRouter()}
	e.store = NewStore(d, idps, keys, safehttp.Config{PrivateNetworks: []string{"127.0.0.1", "::1"}}, app+"/")
	license := licensingtest.Licensed(t, d)
	e.admin = NewAdmin(e.store, users, license)

	e.tenant = d.Tenant.Create().SetAlias("acme").SetName("Acme").SaveX(ctx).ID
	local := d.IdpProvider.Create().SetTenantID(e.tenant).SetType("LOCAL").SetName("Platrium").SaveX(ctx).ID
	boss := d.User.Create().SetTenantID(e.tenant).SetIdpID(local).SetExternalID("boss").SetEmail("boss@acme.com").SetDisplayName("Boss").SetRole(authz.TenantRoleSuperAdmin).SaveX(ctx).ID
	e.boss = authz.Principal{TenantID: e.tenant, UserID: boss}

	signIns := NewSignIns(e.store, keys.Sealer(secrets.PurposeAuthFlow), kv, e, license)
	e.router.Use(audittest.Middleware(e.events))
	e.router.Route("/api", func(r chi.Router) {
		signIns.Routes(r)
		r.Get("/auth/login", func(w http.ResponseWriter, r *http.Request) {
			to, err := signIns.Begin(w, r, r.URL.Query().Get("idp"), r.URL.Query().Get("return_to"))
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			http.Redirect(w, r, to, http.StatusFound)
		})
	})
	e.id = e.add(Source{URL: e.idp.URL()})
	return e
}

func (e *env) add(from Source) string {
	e.t.Helper()
	id, err := e.admin.NewID(e.t.Context(), e.boss)
	if err == nil {
		err = e.admin.Create(e.t.Context(), e.boss, id, "Okta", auth.ProvisioningPolicy{DefaultRole: authz.TenantRoleMember}, from, Mapping{})
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) set(m Mapping, from *Source) error {
	_, err := e.admin.Update(e.t.Context(), e.boss, e.id, from, m)
	return err
}

// browser keeps cookies as one does over https.
type browser struct {
	e       *env
	cookies map[string]*http.Cookie
}

func (e *env) browser() *browser { return &browser{e, map[string]*http.Cookie{}} }

func (b *browser) do(method, to string, form url.Values) *http.Response {
	b.e.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r := httptest.NewRequest(method, strings.TrimPrefix(to, app), body)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, c := range b.cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	b.e.router.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c
		}
	}
	return w.Result()
}

// start leaves for the provider and returns where to.
func (b *browser) start(returnTo string) string {
	b.e.t.Helper()
	res := b.do(http.MethodGet, "/api/auth/login?idp="+b.e.id+"&return_to="+url.QueryEscape(returnTo), nil)
	if res.StatusCode != http.StatusFound {
		text, _ := io.ReadAll(res.Body)
		b.e.t.Fatalf("a sign-in didn't start: %d %s", res.StatusCode, text)
	}
	return res.Header.Get("Location")
}

// signIn does all of it and returns where the browser ends up.
func (b *browser) signIn() string {
	b.e.t.Helper()
	to, form := b.e.idp.SignIn(b.start("/drives/1"))
	return b.do(http.MethodPost, to, form).Header.Get("Location")
}

func (e *env) refused(what, location, code string) {
	e.t.Helper()
	if location != "/login?error="+code || len(e.got) != 0 {
		e.t.Errorf("%s: it leads to %s, and %d signed in", what, location, len(e.got))
	}
	e.got = nil
}

func TestSignIn(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	if to := b.signIn(); to != "/drives/1" {
		t.Fatalf("it leads to %q", to)
	}
	if len(e.got) != 1 {
		t.Fatalf("signed in %+v", e.got)
	}
	got := e.got[0]
	mayCreate := got.MayCreate
	got.MayCreate = nil
	if want := (auth.IdpAuthHandoff{IdpProviderID: e.id, SubjectID: "ada", Email: "ada@acme.com", EmailVerified: true, DisplayName: "Ada"}); !reflect.DeepEqual(got, want) {
		t.Errorf("signed in %+v", got)
	}
	// Without a license, only those who have an account sign in.
	if err := mayCreate(t.Context()); err != nil {
		t.Errorf("with a license, nobody new gets an account: %v", err)
	}
	e.db.License.Update().SetText("").ExecX(t.Context())
	if err := mayCreate(t.Context()); !errors.Is(err, licensing.ErrRequired) {
		t.Errorf("without a license: %v", err)
	}
	if len(b.cookies) != 0 {
		t.Error("the cookie is still there")
	}
	e.err = auth.ErrNotProvisioned
	if to := b.signIn(); to != "/login?error=sso_no_account" {
		t.Errorf("without an account it leads to %q", to)
	}
}

func TestTheCookieOfASignIn(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	b.start("/")
	for _, c := range b.cookies {
		if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteNoneMode || c.Path != "/api/auth/saml/" || c.MaxAge != int(redirect.TTL.Seconds()) || !strings.HasPrefix(c.Value, "enc:v1:") {
			t.Errorf("the cookie is %+v", c)
		}
	}
	if len(b.cookies) != 1 {
		t.Errorf("there are %d cookies", len(b.cookies))
	}
}

func TestOnlyWhoStartedCanFinish(t *testing.T) {
	e := newEnv(t)
	ada, eve := e.browser(), e.browser()
	to, form := e.idp.SignIn(eve.start("/"))
	ada.start("/")
	e.refused("somebody else's sign-in", ada.do(http.MethodPost, to, form).Header.Get("Location"), "sso_expired")

	// The answer belongs to one of two sign-ins of the same browser.
	toOne, one := e.idp.SignIn(ada.start("/"))
	_, two := e.idp.SignIn(ada.start("/"))
	one.Set("RelayState", two.Get("RelayState"))
	e.refused("the answer to another request", ada.do(http.MethodPost, toOne, one).Header.Get("Location"), "sso_failed")

	other := e.add(Source{XML: string(e.idp.Metadata())})
	to, form = e.idp.SignIn(ada.start("/"))
	e.refused("at the address of another provider", ada.do(http.MethodPost, strings.Replace(to, e.id, other, 1), form).Header.Get("Location"), "sso_expired")
}

func TestAnAnswerWorksOnce(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	to, form := e.idp.SignIn(b.start("/"))
	kept := map[string]*http.Cookie{}
	for k, v := range b.cookies {
		kept[k] = v
	}
	if at := b.do(http.MethodPost, to, form).Header.Get("Location"); at != "/" {
		t.Fatalf("it leads to %q", at)
	}
	e.got = nil
	e.refused("again", b.do(http.MethodPost, to, form).Header.Get("Location"), "sso_expired")
	b.cookies = kept
	e.refused("again, with the old cookie", b.do(http.MethodPost, to, form).Header.Get("Location"), "sso_failed")
}

func TestForgeries(t *testing.T) {
	e := newEnv(t)
	real := *e.idp
	change := func(do func(string) string) func(url.Values) {
		return func(form url.Values) {
			text, _ := base64.StdEncoding.DecodeString(form.Get("SAMLResponse"))
			changed := do(string(text))
			if changed == string(text) {
				t.Error("nothing changed")
			}
			form.Set("SAMLResponse", base64.StdEncoding.EncodeToString([]byte(changed)))
		}
	}
	for what, c := range map[string]struct {
		before func(*samltest.Provider)
		after  func(url.Values)
	}{
		"another key":    {before: func(p *samltest.Provider) { p.NewKey() }},
		"another person": {after: change(func(s string) string { return strings.ReplaceAll(s, "ada@acme.com", "boss@acme.com") })},
		"no signature": {after: change(func(s string) string {
			from, to := strings.Index(s, "<ds:Signature"), strings.LastIndex(s, "</ds:Signature>")
			return s[:from] + s[to+len("</ds:Signature>"):]
		})},
		"a comment in the name": {after: change(func(s string) string { return strings.Replace(s, ">ada<", ">boss<!---->ada<", 1) })},
		"for somebody else": {before: func(p *samltest.Provider) {
			p.Change = func(a *saml.Assertion) error {
				a.Conditions.AudienceRestrictions[0].Audience.Value = "https://elsewhere.example.com"
				return nil
			}
		}},
		"too old": {before: func(p *samltest.Provider) {
			p.Change = func(a *saml.Assertion) error {
				a.Conditions.NotOnOrAfter = time.Now().Add(-time.Hour)
				return nil
			}
		}},
		"of another provider": {before: func(p *samltest.Provider) {
			p.Change = func(a *saml.Assertion) error { a.Issuer.Value = "https://elsewhere.example.com"; return nil }
		}},
		"nothing": {after: func(form url.Values) { form.Del("SAMLResponse") }},
	} {
		t.Run(what, func(t *testing.T) {
			*e.idp = real
			b := e.browser()
			location := b.start("/")
			if c.before != nil {
				c.before(e.idp)
			}
			to, form := e.idp.SignIn(location)
			if c.after != nil {
				c.after(form)
			}
			e.refused(what, b.do(http.MethodPost, to, form).Header.Get("Location"), "sso_failed")
		})
	}
}

func TestTheProviderRefuses(t *testing.T) {
	e := newEnv(t)
	e.events.Take()
	e.idp.Refuses = true
	e.refused("refused", e.browser().signIn(), "sso_denied")
	if events := e.events.Take(); len(events) != 1 || events[0].Action != audit.SignIn || events[0].Outcome == audit.OK {
		t.Errorf("recorded %+v", events)
	}
}

// Who chooses Platrium at the provider is only sent through a sign-in of their own.
func TestStartedAtTheProvider(t *testing.T) {
	e := newEnv(t)
	for relayState, want := range map[string]string{"": "/", "/drives/1": "/drives/1", "https://evil.example.com": "/"} {
		b := e.browser()
		to, form := e.idp.Unasked(e.store.EntityID(e.id), relayState)
		next := b.do(http.MethodPost, to, form).Header.Get("Location")
		if u, _ := url.Parse(next); u.Path != "/api/auth/login" || u.Query().Get("idp") != e.id || u.Query().Get("return_to") != want || len(e.got) != 0 {
			t.Fatalf("with %q it leads to %s", relayState, next)
		}
		to, form = e.idp.SignIn(b.do(http.MethodGet, next, nil).Header.Get("Location"))
		if at := b.do(http.MethodPost, to, form).Header.Get("Location"); at != want || len(e.got) != 1 {
			t.Errorf("with %q it ends at %s", relayState, at)
		}
		e.got = nil
	}
}

func TestWhoSomebodyIs(t *testing.T) {
	e := newEnv(t)
	entra := samltest.Attributes(attrname.EntraObjectID, "0a21", attrname.ClaimEmailAddress, "bo@acme.com", attrname.ClaimName, "bo_upn", attrname.ClaimGivenName, "Bo", attrname.ClaimSurname, "Li")
	for what, c := range map[string]struct {
		nameID     string
		format     saml.NameIDFormat
		attributes []string
		m          Mapping
		want       string // subject, email address and name, or nothing if refused
	}{
		"only an address":      {nameID: "bo@acme.com", format: saml.EmailAddressNameIDFormat, want: "bo@acme.com|bo@acme.com|"},
		"Okta":                 {nameID: "00u1", attributes: []string{"Email", "bo@acme.com", "firstName", "Bo", "lastName", "Li"}, want: "00u1|bo@acme.com|Bo Li"},
		"Microsoft Entra":      {nameID: "x", want: "x|bo@acme.com|Bo Li"},
		"chosen attributes":    {nameID: "x", attributes: []string{"id", "7", "work", "w@acme.com", "email", "h@acme.com", "nick", "B"}, m: Mapping{"id", "work", "nick"}, want: "7|w@acme.com|B"},
		"no address":           {nameID: "bo", attributes: []string{"name", "Bo"}},
		"no chosen address":    {nameID: "bo@acme.com", m: Mapping{Email: "work"}},
		"no chosen subject":    {nameID: "bo@acme.com", m: Mapping{Subject: "id"}},
		"another one each day": {nameID: "bo@acme.com", format: saml.TransientNameIDFormat},
		"but also a fixed one": {nameID: "r4nd0m", format: saml.TransientNameIDFormat, attributes: []string{"id", "7", "mail", "bo@acme.com"}, m: Mapping{Subject: "id"}, want: "7|bo@acme.com|"},
	} {
		t.Run(what, func(t *testing.T) {
			if err := e.set(c.m, nil); err != nil {
				t.Fatal(err)
			}
			e.idp.Person.NameID, e.idp.Person.NameIDFormat, e.idp.Person.Attributes = c.nameID, c.format, samltest.Attributes(c.attributes...)
			if what == "Microsoft Entra" {
				e.idp.Person.Attributes = entra
			}
			at := e.browser().signIn()
			if c.want == "" {
				e.refused(what, at, "sso_failed")
				return
			}
			if len(e.got) != 1 {
				t.Fatalf("it leads to %s", at)
			}
			if got := e.got[0].SubjectID + "|" + e.got[0].Email + "|" + e.got[0].DisplayName; got != c.want {
				t.Errorf("signed in %s, not %s", got, c.want)
			}
			e.got = nil
		})
	}
}

// A provider that has Platrium's metadata checks its signatures and encrypts for it.
func TestSignedAndEncrypted(t *testing.T) {
	e := newEnv(t)
	res := e.browser().do(http.MethodGet, e.store.EntityID(e.id), nil)
	e.idp.Platrium, _ = io.ReadAll(res.Body)
	if text := string(e.idp.Platrium); res.StatusCode != http.StatusOK || !strings.Contains(text, e.store.ACSURL(e.id)) || strings.Contains(text, "PRIVATE") {
		t.Fatalf("the metadata is %d %s", res.StatusCode, text)
	}
	e.idp.WantsSigned = true
	if err := e.set(Mapping{}, &Source{URL: e.idp.URL()}); err != nil {
		t.Fatal(err)
	}
	b := e.browser()
	location := b.start("/")
	if !strings.Contains(location, "Signature=") {
		t.Error("the request isn't signed")
	}
	to, form := e.idp.SignIn(location)
	if text, _ := base64.StdEncoding.DecodeString(form.Get("SAMLResponse")); !strings.Contains(string(text), "EncryptedAssertion") || strings.Contains(string(text), "ada@acme.com") {
		t.Error("the answer isn't encrypted")
	}
	if at := b.do(http.MethodPost, to, form).Header.Get("Location"); at != "/" || len(e.got) != 1 {
		t.Errorf("it leads to %s", at)
	}
	if res := e.browser().do(http.MethodGet, e.store.EntityID("nobody"), nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("the metadata for nobody: %d", res.StatusCode)
	}
}

// New certificates arrive by themselves, but only those of the same provider.
func TestMetadataIsReadAgain(t *testing.T) {
	e := newEnv(t)
	old := func() {
		e.db.IdpSAMLConfig.Update().SetMetadataReadAt(time.Now().UTC().Add(-2 * readAgain)).ExecX(t.Context())
		e.events.Take()
	}
	e.idp.NewKey()
	e.refused("a new key right away", e.browser().signIn(), "sso_failed")
	old()
	if at := e.browser().signIn(); at != "/drives/1" {
		t.Errorf("with the new key it leads to %s", at)
	}
	events := e.events.Take()
	if len(events) != 1 || events[0].Action != audit.IdpChanged || events[0].Actor != audit.System || events[0].Details["certificates"] != "changed" {
		t.Errorf("recorded %+v", events)
	}

	// Its address now belongs to somebody else, or to nobody.
	other := samltest.New(t)
	e.db.IdpSAMLConfig.Update().SetMetadataURL(other.URL()).ExecX(t.Context())
	for range 2 {
		old()
		e.got = nil
		if at := e.browser().signIn(); at != "/drives/1" || len(e.events.Take()) != 0 {
			t.Errorf("with the old metadata it leads to %s", at)
		}
		e.db.IdpSAMLConfig.Update().SetMetadataURL("http://127.0.0.1:1/").ExecX(t.Context())
	}
}

func TestMetadata(t *testing.T) {
	e := newEnv(t)
	good := string(e.idp.Metadata())
	page := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(page.Close)
	for what, c := range map[string]struct {
		from Source
		want string
	}{
		"nothing":              {Source{}, "required"},
		"not metadata":         {Source{XML: "<html></html>"}, "not the metadata"},
		"plain http":           {Source{URL: "http://idp.example.com/metadata"}, "https"},
		"no address":           {Source{URL: "okta"}, "not a web address"},
		"no page":              {Source{URL: page.URL}, "could not read"},
		"of a service":         {Source{XML: strings.ReplaceAll(good, "IDPSSODescriptor", "SPSSODescriptor")}, "not the metadata"},
		"no certificate":       {Source{XML: strings.ReplaceAll(good, `use="signing"`, `use="encryption"`)}, "certificate"},
		"only HTTP-POST":       {Source{XML: strings.ReplaceAll(good, saml.HTTPRedirectBinding, saml.HTTPPostBinding)}, "HTTP-Redirect"},
		"sign-in without TLS":  {Source{XML: strings.ReplaceAll(good, "http://127.0.0.1", "http://idp.example.com")}, "https"},
		"larger than expected": {Source{XML: good + strings.Repeat(" ", maxMetadata) + "<!-- -->"}, "larger"},
	} {
		if _, err := e.admin.Check(t.Context(), e.boss, c.from); !errors.Is(err, apperr.ErrInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", what, err)
		}
	}
	p, err := e.admin.Check(t.Context(), e.boss, Source{XML: good})
	if fetched, err := e.admin.Check(t.Context(), e.boss, Source{URL: e.idp.URL()}); err != nil || fetched.ExpiresAt.Sub(e.idp.Expires()) != 0 {
		t.Errorf("fetched metadata: %+v, %v", fetched, err)
	}
	if err != nil || p.EntityID != e.idp.URL() || p.SignInURL == "" || !p.ExpiresAt.Before(e.idp.Expires()) {
		t.Errorf("good metadata: %+v, %v", p, err)
	}
}

func TestAdministration(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	if err := e.set(Mapping{Subject: " id "}, nil); err != nil {
		t.Fatal(err)
	}
	if c, err := e.admin.Get(ctx, e.boss, e.id); err != nil || c.Mapping != (Mapping{Subject: "id"}) || c.MetadataURL != e.idp.URL() || c.Provider == nil {
		t.Errorf("it is %+v, %v", c, err)
	}
	if err := e.set(Mapping{}, &Source{XML: string(samltest.New(t).Metadata())}); err == nil || !strings.Contains(err.Error(), "another provider") {
		t.Errorf("metadata of another provider: %v", err)
	}
	row := e.db.IdpSAMLConfig.Query().OnlyX(ctx)
	if !strings.HasPrefix(row.PrivateKey, "enc:v1:") {
		t.Error("the key isn't sealed")
	}

	member := e.db.User.Create().SetTenantID(e.tenant).SetIdpID(e.id).SetExternalID("m").SetEmail("m@acme.com").SetDisplayName("M").SetRole(authz.TenantRoleMember).SaveX(ctx).ID
	elsewhere := e.db.Tenant.Create().SetAlias("other").SetName("Other").SaveX(ctx).ID
	idp := e.db.IdpProvider.Create().SetTenantID(elsewhere).SetType("LOCAL").SetName("Platrium").SaveX(ctx).ID
	stranger := e.db.User.Create().SetTenantID(elsewhere).SetIdpID(idp).SetExternalID("s").SetEmail("s@other.com").SetDisplayName("S").SetRole(authz.TenantRoleSuperAdmin).SaveX(ctx).ID
	for who, c := range map[string]struct {
		p    authz.Principal
		want error
	}{
		"a member":                           {authz.Principal{TenantID: e.tenant, UserID: member}, authz.ErrForbidden},
		"an administrator of somewhere else": {authz.Principal{TenantID: elsewhere, UserID: stranger}, apperr.ErrNotFound},
	} {
		if _, err := e.admin.Get(ctx, c.p, e.id); !errors.Is(err, c.want) {
			t.Errorf("%s reads it: %v", who, err)
		}
		if _, err := e.admin.Update(ctx, c.p, e.id, nil, Mapping{}); !errors.Is(err, c.want) {
			t.Errorf("%s changes it: %v", who, err)
		}
	}
	policy := auth.ProvisioningPolicy{DefaultRole: authz.TenantRoleMember}
	for _, id := range []string{"", "short", "../../../../metadata/x"} {
		if err := e.admin.Create(ctx, e.boss, id, "X", policy, Source{URL: e.idp.URL()}, Mapping{}); !errors.Is(err, apperr.ErrInvalid) {
			t.Errorf("the ID %q: %v", id, err)
		}
	}
	e.store.base = "http://files.example.com"
	if err := e.admin.Create(ctx, e.boss, NewID(), "X", policy, Source{URL: e.idp.URL()}, Mapping{}); !errors.Is(err, apperr.ErrInvalid) {
		t.Errorf("without https: %v", err)
	}
}
