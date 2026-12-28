//go:build ee

package main

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	collector "go.opentelemetry.io/proto/otlp/collector/logs/v1"

	"platrium/internal/audit"
	"platrium/internal/connectors/redis/redistest"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/storage"
)

// unseen has the actions that TestAuditLogIsComplete doesn't record, and why.
var unseen = map[audit.Action]string{
	audit.ServerStopped:      "in TestTheServerStartsAndStops",
	audit.DestinationChanged: inItsOwnTest, audit.DestinationEnabled: inItsOwnTest, audit.DestinationDisabled: inItsOwnTest,
	audit.DestinationDeleted: inItsOwnTest, audit.DestinationTested: inItsOwnTest, audit.DestinationWorks: "in the tests of the auditlog package",
}

const inItsOwnTest = "in TestAuditLogAPI"

func init() {
	maps.Copy(unrecorded, map[string]string{
		"mutation saveAuditDestination":   inItsOwnTest,
		"mutation setAuditLogEnabled":     inItsOwnTest,
		"mutation testAuditLog":           inItsOwnTest,
		"mutation deleteAuditDestination": inItsOwnTest,
		"job send_audit_events":           "it sends the events of others",
	})
}

// edition does what only this edition offers.
func (s *server) edition() {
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
