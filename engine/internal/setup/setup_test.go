package setup_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"platrium/internal/apperr"
	"platrium/internal/auth"
	"platrium/internal/auth/protocol/local"
	"platrium/internal/authz/sqlauthz"
	"platrium/internal/cluster"
	"platrium/internal/fsops"
	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/kvstore"
	"platrium/internal/orchestrator"
	"platrium/internal/restapi"
	"platrium/internal/secrets"
	"platrium/internal/setup"

	"github.com/go-chi/chi/v5"
)

func newService(t *testing.T) (*setup.Service, *db.DB) {
	t.Helper()
	d := dbtest.New(t)
	kv, err := kvstore.NewInMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kv.Close() })
	c, err := cluster.Join(t.Context(), d, kv, cluster.Settings{DeploymentType: "standalone", KeyFingerprint: "k"})
	if err != nil {
		t.Fatal(err)
	}
	users := orchestrator.NewUserOrchestrator(identity.NewUserStore(d), fsops.NewFSOps(d, nil, sqlauthz.New(d)))
	return setup.NewService(c, orchestrator.NewTenantOrchestrator(identity.NewTenantStore(d), auth.NewIdpStore(d), local.NewLocalUserStore(d, users)),
		setup.System{DeploymentType: "standalone", Database: "postgres", KeyValueStore: "badger", FileStorage: "attachedfs"}), d
}

func params(name string) setup.Params {
	return setup.Params{OrganizationName: name, AdminName: "Ada Lovelace", AdminEmail: "admin@home.org", AdminPassword: "pw-12345678"}
}

func TestOnboardingWorksOnce(t *testing.T) {
	s, d := newService(t)
	for name, p := range map[string]setup.Params{
		"no name":        params("  "),
		"long name":      params(strings.Repeat("x", 256)),
		"not an email":   {OrganizationName: "Home", AdminName: "Ada Lovelace", AdminEmail: "admin", AdminPassword: "pw-12345678"},
		"no admin name":  {OrganizationName: "Home", AdminName: " ", AdminEmail: "admin@home.org", AdminPassword: "pw-12345678"},
		"short password": {OrganizationName: "Home", AdminName: "Ada Lovelace", AdminEmail: "admin@home.org", AdminPassword: "1234567"},
	} {
		if err := s.Complete(t.Context(), p); !errors.Is(err, apperr.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if ready, _ := s.Ready(t.Context()); ready {
		t.Fatal("a refused form must leave onboarding open")
	}

	if err := s.Complete(t.Context(), params(" Acme Corp. ")); err != nil {
		t.Fatal(err)
	}
	tn, err := d.Tenant.Query().Only(t.Context())
	if err != nil || tn.Name != "Acme Corp." || tn.Alias != "acme-corp" || tn.NativeSlot == nil {
		t.Fatalf("%+v %v", tn, err)
	}
	if u := d.User.Query().OnlyX(t.Context()); u.DisplayName != "Ada Lovelace" {
		t.Errorf("the administrator is called %q", u.DisplayName)
	}
	if err := s.Complete(t.Context(), params("Second")); !errors.Is(err, cluster.ErrReady) {
		t.Errorf("the second time: %v", err)
	}
}

func TestANameWithoutLettersForAnAlias(t *testing.T) {
	s, d := newService(t)
	if err := s.Complete(t.Context(), params("会社")); err != nil {
		t.Fatal(err)
	}
	if tn := d.Tenant.Query().OnlyX(t.Context()); tn.Alias != "main" || tn.Name != "会社" {
		t.Errorf("%+v", tn)
	}
}

func TestANameThatAnotherTenantUses(t *testing.T) {
	s, d := newService(t)
	d.Tenant.Create().SetAlias("home").SetName("Home").SaveX(t.Context())
	if err := s.Complete(t.Context(), params("Home")); !errors.Is(err, apperr.ErrInvalid) {
		t.Fatalf("got %v", err)
	}
	if err := s.Complete(t.Context(), params("Headquarters")); err != nil {
		t.Fatal(err)
	}
	if n := d.Tenant.Query().CountX(t.Context()); n != 2 {
		t.Errorf("%d tenants", n)
	}
}

func TestTheTestAccount(t *testing.T) {
	s, d := newService(t)
	for range 2 { // the first start, and the next one
		if err := s.CompleteWithTestAccount(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if tn := d.Tenant.Query().OnlyX(t.Context()); tn.Name != "Testing Tenant" || tn.NativeSlot == nil {
		t.Errorf("%+v", tn)
	}
	if u := d.User.Query().OnlyX(t.Context()); u.Email != "testing@platrium.org" {
		t.Errorf("%+v", u)
	}
}

func TestTheTestAccountStaysOffAServerInUse(t *testing.T) {
	s, d := newService(t)
	if err := s.Complete(t.Context(), params("Home")); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteWithTestAccount(t.Context()); err != nil {
		t.Fatal(err)
	}
	if u := d.User.Query().OnlyX(t.Context()); u.Email != "admin@home.org" {
		t.Errorf("%+v", u)
	}
}

func TestPeopleWhoSubmitAtOnce(t *testing.T) {
	s, d := newService(t)
	var wg sync.WaitGroup
	var won, late atomic.Int32
	for range 6 {
		wg.Go(func() {
			switch err := s.Complete(t.Context(), params("Home")); {
			case err == nil:
				won.Add(1)
			case errors.Is(err, cluster.ErrReady):
				late.Add(1)
			default:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	tenants, users := d.Tenant.Query().CountX(t.Context()), d.User.Query().CountX(t.Context())
	if won.Load() != 1 || late.Load() != 5 || tenants != 1 || users != 1 {
		t.Errorf("%d won, %d were late, %d tenants, %d users", won.Load(), late.Load(), tenants, users)
	}
}

func TestOverHTTP(t *testing.T) {
	s, _ := newService(t)
	api := restapi.NewRestAPI(restapi.AuthConfig{}, secrets.New("k"), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	api.Setup = s
	r := chi.NewRouter()
	r.Route("/api", func(r chi.Router) {
		r.Use(s.Gate("/api/setup"))
		r.Use(func(next http.Handler) http.Handler { return setup.RequireJSON(next) })
		r.Get("/anything", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
		restapi.HandlerFromMux(restapi.NewStrictHandler(api, nil), r)
	})
	call := func(method, path, contentType, body string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	const form = `{"organization_name":"Home","display_name":"Ada Lovelace","email":"admin@home.org","password":"pw-12345678"}`

	if code, body := call("GET", "/api/anything", "", ""); code != 503 || body["code"] != setup.RequiredCode {
		t.Errorf("before setup: %d %v", code, body)
	}
	if code, body := call("GET", "/api/setup", "", ""); code != 200 || body["ready"] != false || body["system"].(map[string]any)["database"] != "postgres" {
		t.Errorf("the state: %d %v", code, body)
	}
	// What a page of another site could send without asking first.
	if code, _ := call("POST", "/api/setup", "text/plain", form); code != http.StatusUnsupportedMediaType {
		t.Errorf("a form that isn't JSON: %d", code)
	}
	if code, body := call("POST", "/api/setup", "application/json", `{"organization_name":"Home","display_name":"Ada Lovelace","email":"admin@home.org","password":"1"}`); code != 400 || body["message"] != "a password must be 8 to 72 characters" {
		t.Errorf("a short password: %d %v", code, body)
	}
	if code, body := call("POST", "/api/setup", "application/json", form); code != 204 {
		t.Errorf("setup: %d %v", code, body)
	}
	if code, _ := call("POST", "/api/setup", "application/json", form); code != 409 {
		t.Errorf("setup again: %d", code)
	}
	if code, body := call("GET", "/api/setup", "", ""); code != 200 || body["ready"] != true || body["system"] != nil {
		t.Errorf("the state: %d %v", code, body)
	}
	if code, _ := call("GET", "/api/anything", "", ""); code != http.StatusTeapot {
		t.Errorf("after setup: %d", code)
	}
}
