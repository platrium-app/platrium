//go:build ee

package main

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	collector "go.opentelemetry.io/proto/otlp/collector/logs/v1"

	"platrium/internal/audit"
	"platrium/internal/audit/audittest"
	"platrium/internal/connectors/redis/redistest"
	"platrium/internal/ee/licensing/licensekey"
	"platrium/internal/ee/licensing/licensingtest"
	"platrium/internal/ee/saml/samltest"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/storage"
)

// unseen has the actions that TestAuditLogIsComplete doesn't record, and why.
var unseen = map[audit.Action]string{
	audit.ServerStopped:      "in TestTheServerStartsAndStops",
	audit.DestinationChanged: inItsOwnTest, audit.DestinationEnabled: inItsOwnTest, audit.DestinationDisabled: inItsOwnTest,
	audit.ProvisioningEnabled: inProvisioningTest, audit.ProvisioningTokenChanged: inProvisioningTest, audit.ProvisioningDisabled: inProvisioningTest,
	audit.DriveWithoutAdmin:  "in the tests of the scim package",
	audit.DestinationDeleted: inItsOwnTest, audit.DestinationTested: inItsOwnTest, audit.DestinationWorks: "in the tests of the auditlog package",
}

const (
	inItsOwnTest       = "in TestAuditLogAPI"
	inProvisioningTest = "in TestProvisioningAPI"
	inSAMLTest         = "in TestSAML"
)

func init() {
	maps.Copy(unrecorded, map[string]string{
		"mutation saveAuditDestination":       inItsOwnTest,
		"mutation setAuditLogEnabled":         inItsOwnTest,
		"mutation testAuditLog":               inItsOwnTest,
		"mutation deleteAuditDestination":     inItsOwnTest,
		"mutation createLicenseRequest":       "it says which server it is, and nothing changes",
		"mutation createProvisioningToken":    inProvisioningTest,
		"mutation disableProvisioning":        inProvisioningTest,
		"mutation createSamlProvider":         inSAMLTest,
		"mutation updateSamlConnection":       inSAMLTest,
		"mutation checkSamlMetadata":          "it only looks",
		"POST /api/auth/saml/{idpId}/acs":     inSAMLTest,
		"GET /api/auth/saml/{idpId}/metadata": "it is what every provider may know about Platrium",
		"/api/scim/v2/*":                      "in the tests of the scim package",
		"job send_audit_events":               "it sends the events of others",
	})
}

// licensed gives the server a license, as an administrator does. want is what that records.
func (s *server) licensed(want ...audit.Action) {
	s.t.Helper()
	request := s.mutate("createLicenseRequest")
	s.mutate(fmt.Sprintf(`installLicense(text: %q) { state }`, licensingtest.Issue(s.t, request, nil)), want...)
}

// edition does what only this edition offers.
func (s *server) edition() {
	s.licensed(audit.LicenseInstalled)
	id := s.mutate(fmt.Sprintf(`createTenant(input: {name: "Acme", alias: "acme", adminName: "Eve", adminEmail: "eve@example.com", adminPassword: %q}) { id }`,
		s.secret("the first of eve")), audit.TenantCreated)
	s.mutate(fmt.Sprintf(`updateTenant(id: %q, name: "Acme Inc", storageLimit: 1000000) { id }`, id), audit.TenantChanged, audit.TenantChanged) // for both organizations
	s.pools(id)
	s.mutate("setDeduplicationScope(scope: CLUSTER)", audit.DeduplicationChanged)
}

// pools moves a tenant to a pool of its own and back.
func (s *server) pools(tenant string) {
	pool := s.mutate(`addStoragePool(name: "Acme") { id }`, audit.StoragePoolAdded)
	s.mutate(fmt.Sprintf(`renameStoragePool(id: %q, name: "Acme disks") { id }`, pool), audit.StoragePoolRenamed)
	disk := s.mutate(fmt.Sprintf(`addStorageBackend(input: {name: "Second", type: %q, settings: %s, byHand: false}) { id }`,
		storage.AttachedFSType, values(map[string]string{"mount_path": s.t.TempDir()})), audit.StorageAdded)
	s.until(disk, in(storage.StateConnected))
	s.mutate(fmt.Sprintf(`setStorageBackendEnabled(id: %q, enabled: false) { id }`, disk), audit.StorageDisabled)
	s.mutate(fmt.Sprintf(`setStorageBackendPool(id: %q, pool: %q) { id }`, disk, pool), audit.StoragePoolSet)
	s.mutate(fmt.Sprintf(`setStorageBackendEnabled(id: %q, enabled: true) { id }`, disk), audit.StorageEnabled)

	for i, to := range []string{pool, storage.DefaultPool} {
		s.mutate(fmt.Sprintf(`setTenantStoragePool(tenantId: %q, pool: %q) { tenantId }`, tenant, to), audit.TenantPoolSet)
		for deadline := time.Now().Add(20 * time.Second); s.DB.TenantStorage.Query().OnlyX(s.t.Context()).Move.State != string(storage.MoveDone); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				s.t.Fatal("the files of the tenant still move")
			}
		}
		if i > 0 {
			break
		}
		// It ended already, so this does as if it hadn't.
		row := s.DB.TenantStorage.Query().OnlyX(s.t.Context())
		row.Move.State, row.Move.EndedAt = string(storage.MoveRunning), nil
		row.Move.Next = time.Now().Add(time.Hour)
		row.Update().SetMove(row.Move).AddVersion(1).ExecX(s.t.Context())
		s.mutate(fmt.Sprintf(`pauseTenantStorageMove(tenantId: %q) { tenantId }`, tenant), audit.MovePaused)
		row = s.DB.TenantStorage.Query().OnlyX(s.t.Context())
		row.Move.Next = time.Now().Add(-time.Second)
		row.Update().SetMove(row.Move).AddVersion(1).ExecX(s.t.Context())
		s.mutate(fmt.Sprintf(`resumeTenantStorageMove(tenantId: %q) { tenantId }`, tenant), audit.MoveResumed)
	}
	s.mutate(fmt.Sprintf(`setStorageBackendEnabled(id: %q, enabled: false) { id }`, disk), audit.StorageDisabled)
	s.mutate(fmt.Sprintf(`removeStorageBackend(id: %q)`, disk), audit.StorageRemovalStarted)
	s.until(disk, func(b *ent.StorageBackend) bool { return b == nil })
	s.mutate(fmt.Sprintf(`removeStoragePool(id: %q)`, pool), audit.StoragePoolRemoved)
}

// siem is a destination that takes OTLP. It knows who sends by a header.
type siem struct {
	*httptest.Server
	mu     sync.Mutex
	events []string
}

const siemToken = "Bearer of-the-siem"

func newSIEM(t *testing.T) *siem {
	s := &siem{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Token") != siemToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req collector.ExportLogsServiceRequest
		body, _ := io.ReadAll(r.Body)
		if err := proto.Unmarshal(body, &req); err != nil {
			t.Error(err)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, record := range req.ResourceLogs[0].ScopeLogs[0].LogRecords {
			s.events = append(s.events, record.EventName)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *siem) has(want audit.Action) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.events, string(want))
}

// waitFor returns once the event arrived.
func (s *siem) waitFor(t *testing.T, want audit.Action) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !s.has(want); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s never arrived", want)
		}
	}
}

// An administrator sets up the audit log, and from then on events arrive until it is off.
func TestAuditLogAPI(t *testing.T) {
	s, to := newServer(t, true, "QUEUE_BACKEND=redis", "REDIS_URL="+redistest.URL(t)), newSIEM(t)
	const read = `auditLog { possible types { id fields { name kind } } destination { type settings { name value } secretsSet enabled lastSuccessAt failingSince problem dropped } }`
	look := func() string {
		data, errors := s.ask("{ " + read + " }")
		return fmt.Sprint(data, errors)
	}
	save := func(token string) string {
		settings := map[string]string{"endpoint": to.URL + "/v1/logs", "auth": "header", "header": "X-Token", "secret": token}
		return fmt.Sprintf(`mutation { saveAuditDestination(type: "otlp", settings: %s) { enabled secretsSet } }`, values(settings))
	}
	refused := func(document, want string) {
		t.Helper()
		if _, errors := s.ask(document); !strings.Contains(errors, want) {
			t.Errorf("%s: %s, not %s", document, errors, want)
		}
	}
	do := func(document string) {
		t.Helper()
		if _, errors := s.ask(document); errors != "" {
			t.Fatalf("%s: %s", document, errors)
		}
	}

	s.request(http.MethodPost, "/api/setup", map[string]string{"organization_name": "Home", "display_name": "Ada", "email": email, "password": "correct horse battery"}, http.StatusNoContent)
	for _, document := range []string{"{ " + read + " }", save(siemToken), "mutation { setAuditLogEnabled(enabled: true) { enabled } }", "mutation { testAuditLog }", "mutation { deleteAuditDestination }"} {
		refused(document, "UNAUTHENTICATED")
	}
	s.request(http.MethodPost, "/api/auth/login", map[string]string{"idp_id": s.DB.IdpProvider.Query().OnlyIDX(t.Context()), "email": email, "password": "correct horse battery"}, http.StatusOK)

	if got := look(); !strings.Contains(got, "possible:true") || !strings.Contains(got, "destination:<nil>") || !strings.Contains(got, "kind:SECRET name:secret") {
		t.Errorf("before anything is set up: %s", got)
	}
	refused("mutation { testAuditLog }", "NOT_FOUND")
	refused(save(siemToken), "no license")
	s.licensed() // nothing is recorded before there is a destination
	refused(save("Bearer wrong"), "BAD_REQUEST")
	do(save(siemToken))
	if got := look(); !strings.Contains(got, "enabled:true") || !strings.Contains(got, "secretsSet:[secret]") || strings.Contains(got, siemToken) {
		t.Errorf("once it is set up: %s", got)
	}
	to.waitFor(t, audit.DestinationChanged)
	do("mutation { testAuditLog }")
	if !to.has(audit.DestinationTested) {
		t.Error("the test event didn't arrive")
	}
	do(`mutation { createConfidentialityTag(input: {name: "Internal", color: BLUE}) { id } }`)
	to.waitFor(t, audit.TagCreated)
	refused("mutation { deleteAuditDestination }", "CONFLICT")

	do("mutation { setAuditLogEnabled(enabled: false) { enabled } }")
	to.waitFor(t, audit.DestinationDisabled)
	do(`mutation { updateStorageSettings(input: {privateDriveQuota: 1000000, countVersions: true}) { countVersions } }`)
	do("mutation { setAuditLogEnabled(enabled: true) { enabled } }")
	to.waitFor(t, audit.DestinationEnabled)
	if to.has(audit.StorageLimitsChanged) {
		t.Error("something was recorded while it was off")
	}
	do("mutation { setAuditLogEnabled(enabled: false) { enabled } }")
	do("mutation { deleteAuditDestination }")
	to.waitFor(t, audit.DestinationDeleted)
	if got := look(); !strings.Contains(got, "destination:<nil>") {
		t.Errorf("after it was deleted: %s", got)
	}
}

// An administrator lets an identity provider manage its users, which the whole server then
// takes from it, without a session and only with the token.
func TestProvisioningAPI(t *testing.T) {
	s := newServer(t, false)
	s.signIn()
	s.take()
	s.licensed(audit.LicenseInstalled)
	idp := s.DB.IdpProvider.Create().SetTenantID(s.DB.Tenant.Query().OnlyIDX(t.Context())).SetType("OIDC").SetName("Okta").SaveX(t.Context()).ID
	token := func(want audit.Action) string {
		t.Helper()
		data, errors := s.ask(fmt.Sprintf(`mutation { createProvisioningToken(providerId: %q) { token provider { enabled tokenPrefix } } }`, idp))
		if errors != "" {
			t.Fatal(errors)
		}
		s.record("mutation createProvisioningToken", want)
		return s.secret(data["createProvisioningToken"].(map[string]any)["token"].(string))
	}
	old, secret := token(audit.ProvisioningEnabled), token(audit.ProvisioningTokenChanged)

	const path = "/api/scim/v2/Users"
	person := map[string]any{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:User"}, "userName": "bo@example.com", "externalId": "00u1", "active": true}
	s.request(http.MethodPost, path, person, http.StatusUnauthorized) // with the session of an administrator
	s.bearer = old
	s.request(http.MethodPost, path, person, http.StatusUnauthorized)
	s.bearer = secret
	s.request(http.MethodPost, path, person, http.StatusCreated)
	events := s.take()
	if len(events) != 1 || events[0].Action != audit.UserCreated || events[0].Actor.Name != "Okta" || events[0].Address != "127.0.0.1" {
		t.Errorf("recorded %+v", events)
	}
	s.request(http.MethodGet, "/api/auth/me", nil, http.StatusUnauthorized) // the token is good for nothing else
	s.bearer = ""

	data, errors := s.ask("{ provisioning { url providers { id name enabled userCount groupCount lastUsedAt } } }")
	if got := fmt.Sprint(data, errors); !strings.Contains(got, "url:"+s.url+"/api/scim/v2") || !strings.Contains(got, "userCount:1") || strings.Contains(got, "lastUsedAt:<nil>") {
		t.Errorf("it says %s", got)
	}
	s.take()
	s.mutate(fmt.Sprintf(`disableProvisioning(providerId: %q) { id }`, idp), audit.ProvisioningDisabled)
	s.bearer = secret
	s.request(http.MethodGet, path, nil, http.StatusUnauthorized)
	if text := audittest.JSON(s.all); strings.Contains(text, secret) {
		t.Error("the token is in the audit log")
	}
}

// An administrator adds a provider that speaks SAML, and somebody signs in with it.
func TestSAML(t *testing.T) {
	s := newServer(t, false)
	s.signIn()
	s.take()
	s.licensed(audit.LicenseInstalled)
	idp := samltest.New(t)
	data, errors := s.ask("{ newSamlProvider { id entityId acsUrl } }")
	if errors != "" {
		t.Fatal(errors)
	}
	addresses := data["newSamlProvider"].(map[string]any)
	id := addresses["id"].(string)
	metadata := fmt.Sprintf(`metadata: {url: %q}`, idp.URL())
	s.take()
	s.mutate(`checkSamlMetadata(` + metadata + `) { entityId signInUrl expiresAt }`)
	if got := s.mutate(fmt.Sprintf(`createSamlProvider(input: {id: %q, name: "Okta", jitUsers: true, defaultRole: "MEMBER", %s, attributes: {}})`, id, metadata), audit.IdpCreated); got != id {
		t.Errorf("its ID is %s, not %s", got, id)
	}
	s.mutate(fmt.Sprintf(`updateSamlConnection(providerId: %q, attributes: {email: "mail"}) { metadataUrl }`, id), audit.IdpChanged)
	s.mutate(fmt.Sprintf(`updateSamlConnection(providerId: %q, attributes: {}) { metadataUrl }`, id), audit.IdpChanged)
	data, errors = s.ask(fmt.Sprintf(`{ samlConnection(providerId: %q) { serviceProvider { acsUrl } metadataUrl metadata { entityId } attributes { email } } identityProviders { id type config { __typename } } }`, id))
	if got := fmt.Sprint(data, errors); !strings.Contains(got, addresses["acsUrl"].(string)) || strings.Count(got, idp.URL()) != 2 || !strings.Contains(got, "type:SAML") {
		t.Errorf("it says %s", got)
	}
	s.take()

	// The cookie is only for https, so this browser has none for it.
	browser := &http.Client{CheckRedirect: s.http.CheckRedirect}
	res, err := browser.Get(s.url + "/api/auth/login?idp=" + id + "&return_to=/drives")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	to, form := idp.SignIn(res.Header.Get("Location"))
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, to, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "null") // as from the page of the provider
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("User-Agent", "a test")
	for _, c := range res.Cookies() {
		req.AddCookie(c)
	}
	if res, err = browser.Do(req); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/drives" {
		t.Fatalf("it leads to %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	s.record("POST /api/auth/saml/{idpId}/acs", audit.SignIn)
	me, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, s.url+"/api/auth/me", nil)
	for _, c := range res.Cookies() {
		me.AddCookie(c)
	}
	if res, err = browser.Do(me); err != nil {
		t.Fatal(err)
	}
	who, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(who), "ada@acme.com") {
		t.Errorf("signed in as %s", who)
	}
	text := audittest.JSON(s.all)
	for _, secret := range []string{form.Get("SAMLResponse"), url.QueryEscape(form.Get("RelayState"))} {
		if strings.Contains(text, secret) {
			t.Error("the answer of the provider is in the audit log")
		}
	}
}

// An administrator installs a license, and administrators of all tenants see that it works.
func TestLicenseAPI(t *testing.T) {
	s := newServer(t, false)
	s.signIn()
	s.take()
	const read = "{ enterpriseAvailable license { state users locksAt problem installationId terms { customer trial billing maxUsers endsAt } } }"
	look := func(want ...string) {
		t.Helper()
		data, errors := s.ask(read)
		got := fmt.Sprint(data, errors)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("it says %s, without %s", got, w)
			}
		}
	}
	const tenant = `mutation { createTenant(input: {name: "Acme", alias: "acme", adminName: "Eve", adminEmail: "eve@example.com", adminPassword: "the first of eve"}) { id } }`
	look("enterpriseAvailable:false", "state:NONE", "terms:<nil>", "users:1", "installationId:"+s.Installation.ID)
	if _, errors := s.ask(tenant); !strings.Contains(errors, "FORBIDDEN") || !strings.Contains(errors, "no license") {
		t.Errorf("without a license: %s", errors)
	}
	s.take()
	request := s.mutate("createLicenseRequest")
	if again := s.mutate("createLicenseRequest"); again != request {
		t.Error("the request changed")
	}
	if _, errors := s.ask(`mutation { installLicense(text: "platrium_license_v1.a.b.c.d") { state } }`); !strings.Contains(errors, "BAD_REQUEST") {
		t.Errorf("a broken license: %s", errors)
	}
	five := 5
	s.mutate(fmt.Sprintf(`installLicense(text: %q) { state }`, licensingtest.Issue(t, request, func(l *licensekey.License) { l.Billing, l.Users = licensekey.Fixed, &five })), audit.LicenseInstalled)
	look("enterpriseAvailable:true", "state:ACTIVE", "customer:Example Inc.", "billing:FIXED", "maxUsers:5", "trial:false")
	if _, errors := s.ask(tenant); errors != "" {
		t.Errorf("with a license: %s", errors)
	}
	s.request(http.MethodPost, "/api/auth/logout", nil, http.StatusNoContent)
	if _, errors := s.ask("{ enterpriseAvailable }"); !strings.Contains(errors, "UNAUTHENTICATED") {
		t.Errorf("for visitors: %s", errors)
	}
}
