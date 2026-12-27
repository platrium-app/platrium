//go:build ee

package auditlog

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	collector "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	logs "go.opentelemetry.io/proto/otlp/logs/v1"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/audit/audittest"
	"platrium/internal/authz"
	redisconn "platrium/internal/connectors/redis"
	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/db/ent"
	"platrium/internal/safehttp"
	"platrium/internal/secrets"
	"platrium/internal/worker"
)

// siem is a destination that takes OTLP.
type siem struct {
	*httptest.Server
	mu      sync.Mutex
	status  int
	refuse  string // an action that it refuses to take
	lose    int64
	records []*logs.LogRecord
	asked   int
	headers http.Header
}

func newSIEM(t *testing.T) *siem {
	s := &siem{status: http.StatusOK}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.asked++
		s.headers = r.Header
		var req collector.ExportLogsServiceRequest
		body, _ := io.ReadAll(r.Body)
		if err := proto.Unmarshal(body, &req); err != nil {
			t.Error(err)
		}
		records := req.ResourceLogs[0].ScopeLogs[0].LogRecords
		for _, record := range records {
			if record.EventName == s.refuse {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		if s.status != http.StatusOK {
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(s.status)
			return
		}
		s.records = append(s.records, records...)
		answer, _ := proto.Marshal(&collector.ExportLogsServiceResponse{PartialSuccess: &collector.ExportLogsPartialSuccess{RejectedLogRecords: s.lose}})
		w.Header().Set("Content-Type", "application/x-protobuf")
		_, _ = w.Write(answer)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *siem) set(change func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change()
}

// take returns the names of the events that arrived since the last call.
func (s *siem) take() (names []string) {
	s.set(func() {
		for _, r := range s.records {
			names = append(names, r.EventName)
		}
		s.records = nil
	})
	return names
}

// setup is a service whose queue is a list.
type setup struct {
	*Service
	*Admin
	t      *testing.T
	db     *db.DB
	siem   *siem
	ctx    context.Context
	p      authz.Principal
	queued []SendArgs
	clock  time.Time
}

func newSetup(t *testing.T) *setup {
	d := dbtest.New(t)
	s := &setup{t: t, db: d, siem: newSIEM(t), clock: time.Now()}
	tenant := d.Tenant.Create().SetAlias("home").SetName("Home").SetNativeSlot(1).SaveX(t.Context())
	idp := d.IdpProvider.Create().SetTenantID(tenant.ID).SetType("LOCAL").SetName("x").SaveX(t.Context())
	ada := d.User.Create().SetTenantID(tenant.ID).SetIdpID(idp.ID).SetExternalID("a").SetEmail("ada@example.com").SetDisplayName("Ada").
		SetRole(authz.TenantRoleSuperAdmin).SaveX(t.Context())
	s.p = authz.Principal{TenantID: tenant.ID, UserID: ada.ID}
	s.Service = newService(d, secrets.New("a key for tests that is long enough"), safehttp.Config{PrivateNetworks: []string{"127.0.0.1"}}.Client(time.Second))
	s.durable, s.changed = true, func() {}
	s.now = func() time.Time { return s.clock }
	s.request = func(_ context.Context, args SendArgs) error { s.queued = append(s.queued, args); return nil }
	s.Admin = NewAdmin(s.Service, identity.NewUserStore(d))
	if err := s.load(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.ctx = audit.As(audittest.Context(t, s.Service), tenant.ID, audit.User(ada.ID, ada.Email), audit.Party{Type: "session", ID: "s1"})
	return s
}

func (s *setup) settings() map[string]string {
	return map[string]string{"endpoint": s.siem.URL + "/v1/logs", "auth": "header", "header": "Authorization", "secret": "Bearer abc"}
}

func (s *setup) save() {
	s.t.Helper()
	if _, err := s.Save(s.ctx, s.p, "otlp", s.settings()); err != nil {
		s.t.Fatal(err)
	}
}

// work does what is in the queue, and returns how long the first message that stays there waits.
func (s *setup) work() time.Duration {
	s.t.Helper()
	args := s.queued
	s.queued = nil
	err := (&Send{s.Service}).RunBatch(s.ctx, args)
	var later *worker.Later
	if err == nil {
		return 0
	}
	if !errors.As(err, &later) {
		s.t.Fatal(err)
	}
	wait := time.Duration(0)
	for i, a := range args {
		if w, held := later.Which[i]; held {
			s.queued, wait = append(s.queued, a), w
		}
	}
	return wait
}

func (s *setup) row() *ent.AuditDestination { return s.db.AuditDestination.Query().OnlyX(s.ctx) }

func same(t *testing.T, got []string, want ...audit.Action) {
	t.Helper()
	names := make([]string, len(want))
	for i, a := range want {
		names[i] = string(a)
	}
	if strings.Join(got, " ") != strings.Join(names, " ") {
		t.Errorf("got %v, not %v", got, names)
	}
}

func TestEventsArrive(t *testing.T) {
	s := newSetup(t)
	audit.Note(s.ctx, audit.Event{Action: audit.JobRequested})
	if len(s.queued) != 0 {
		t.Fatal("an event without a destination is in the queue")
	}
	s.save()
	audit.Note(s.ctx,
		audit.Event{Action: audit.UserRoleChanged, Item: audit.User("u2", "bob@example.com"), Details: audit.Details{"role.new": "ADMIN"}},
		audit.Event{Action: audit.StorageAdded, TenantID: audit.Native, Outcome: audit.Failed})
	if s.work() != 0 {
		t.Fatal("something still waits")
	}
	attrs := map[string]string{}
	s.siem.set(func() {
		if got := s.siem.headers.Get("Authorization"); got != "Bearer abc" {
			t.Errorf("sent with %q", got)
		}
		if len(s.siem.records) == 4 {
			r := s.siem.records[2]
			if r.SeverityText != "INFO" || s.siem.records[3].SeverityText != "WARN" {
				t.Error("the severity is wrong")
			}
			for _, a := range r.Attributes {
				attrs[a.Key] = a.Value.GetStringValue()
			}
		}
	})
	same(t, s.siem.take(), audit.DestinationTested, audit.DestinationChanged, audit.UserRoleChanged, audit.StorageAdded)
	for name, want := range map[string]string{
		"client.address": audittest.Address, "user.email": "ada@example.com", "platrium.item.name": "bob@example.com", "platrium.credential.id": "s1",
		"platrium.details.role.new": "ADMIN", "platrium.organization.id": s.p.TenantID, "platrium.action": "user.role_changed",
	} {
		if attrs[name] != want {
			t.Errorf("%s is %q", name, attrs[name])
		}
	}
	if d, err := s.Get(s.ctx, s.p); err != nil || !d.Enabled || d.Settings["secret"] != "" || len(d.SecretsSet) != 1 || strings.Contains(s.row().Secrets, "abc") {
		t.Errorf("shown as %+v, %v", d, err)
	}
}

func TestADestinationThatIsDown(t *testing.T) {
	s := newSetup(t)
	s.save()
	s.work()
	s.siem.take()
	s.siem.set(func() { s.siem.status, s.siem.asked = http.StatusServiceUnavailable, 0 })
	for range 5 {
		audit.Note(s.ctx, audit.Event{Action: audit.JobRequested})
	}
	if wait := s.work(); wait != retryAfter || len(s.queued) != 5 {
		t.Errorf("%d messages wait for %v", len(s.queued), wait)
	}
	s.work()
	if s.siem.asked != 1 {
		t.Errorf("it was asked %d times", s.siem.asked)
	}
	if r := s.row(); r.FailingSince == nil || r.Problem != "It answered with 503 Service Unavailable." {
		t.Errorf("saved as %+v", r)
	}
	s.clock = s.clock.Add(retryAfter + time.Second)
	if wait := s.work(); wait != 2*retryAfter || s.siem.asked != 2 {
		t.Errorf("waits for %v after %d tries", wait, s.siem.asked)
	}
	// Three days later, what happened before is lost, and what is new isn't.
	s.clock = s.clock.Add(keepFor)
	e, _ := audit.Filled(s.ctx, audit.Event{Action: audit.SignIn})
	e.Time = s.clock
	if err := s.Record(s.ctx, e); err != nil {
		t.Fatal(err)
	}
	s.work()
	if r := s.row(); len(s.queued) != 1 || r.Dropped != 5 || r.DroppedFrom == nil || r.DroppedTo == nil {
		t.Errorf("%d messages wait, and %+v", len(s.queued), r)
	}
	s.siem.set(func() { s.siem.status = http.StatusOK })
	s.clock = s.clock.Add(retryAtMost)
	s.work() // which makes an event about that
	s.work()
	same(t, s.siem.take(), audit.SignIn, audit.DestinationWorks)
	if r := s.row(); r.FailingSince != nil || r.Problem != "" || r.Dropped != 5 {
		t.Errorf("saved as %+v", r)
	}
}

func TestEventsThatAreRefusedDontHoldUpOthers(t *testing.T) {
	s := newSetup(t)
	s.save()
	s.work()
	s.siem.take()
	s.siem.set(func() { s.siem.refuse = string(audit.TagDeleted) })
	for _, a := range []audit.Action{audit.TagCreated, audit.TagDeleted, audit.TagChanged} {
		audit.Note(s.ctx, audit.Event{Action: a})
	}
	if s.work(); len(s.queued) != 1 {
		t.Errorf("%d messages wait", len(s.queued))
	}
	same(t, s.siem.take(), audit.TagCreated, audit.TagChanged)
	if s.row().FailingSince != nil {
		t.Error("it counts as failing")
	}
	// It is only that one for some time, and then it seems that nothing is taken.
	s.clock = s.clock.Add(retryAtMost)
	s.db.AuditDestination.Update().SetLastSuccessAt(s.clock.Add(-time.Hour)).ExecX(s.ctx)
	if s.work(); s.row().FailingSince == nil {
		t.Error("it doesn't count as failing")
	}
	s.clock = s.clock.Add(keepFor)
	if s.work(); len(s.queued) != 0 || s.row().Dropped != 1 {
		t.Errorf("%d messages wait, and %d events are lost", len(s.queued), s.row().Dropped)
	}
}

func TestWhatADestinationThrowsAwayIsLost(t *testing.T) {
	s := newSetup(t)
	s.save()
	s.siem.set(func() { s.siem.lose = 1 })
	if s.work(); len(s.queued) != 0 || s.row().Dropped != 1 {
		t.Errorf("%d messages wait, and %d events are lost", len(s.queued), s.row().Dropped)
	}
	if err := s.Test(s.ctx, s.p); !errors.Is(err, apperr.ErrInvalid) {
		t.Error(err)
	}
}

func TestOnlyWhatWorksIsSaved(t *testing.T) {
	s := newSetup(t)
	for what, change := range map[string]func(map[string]string){
		"no address":      func(v map[string]string) { v["endpoint"] = "ftp://x/v1/logs" },
		"a password":      func(v map[string]string) { v["endpoint"] = strings.Replace(v["endpoint"], "://", "://a:b@", 1) },
		"private":         func(v map[string]string) { v["endpoint"] = "http://[::1]:1/v1/logs" },
		"no secret":       func(v map[string]string) { v["secret"] = "" },
		"two headers":     func(v map[string]string) { v["secret"] = "a\r\nHost: b" },
		"a taken header":  func(v map[string]string) { v["header"] = "content-type" },
		"an unknown kind": func(v map[string]string) { v["auth"] = "x" },
	} {
		v := s.settings()
		change(v)
		if _, err := s.Save(s.ctx, s.p, "otlp", v); !errors.Is(err, apperr.ErrInvalid) || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: %v", what, err)
		}
	}
	for _, status := range []int{http.StatusFound, http.StatusUnauthorized, http.StatusBadRequest} {
		s.siem.set(func() { s.siem.status = status })
		if _, err := s.Save(s.ctx, s.p, "otlp", s.settings()); !errors.Is(err, apperr.ErrInvalid) {
			t.Errorf("%d: %v", status, err)
		}
	}
	s.durable = false
	if _, err := s.Save(s.ctx, s.p, "otlp", s.settings()); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("with queues in memory: %v", err)
	}
	if d, err := s.Get(s.ctx, s.p); d != nil || err != nil {
		t.Errorf("saved as %+v, %v", d, err)
	}
	s.db.User.Update().SetRole(authz.TenantRoleAdmin).ExecX(s.ctx)
	if _, err := s.Get(s.ctx, s.p); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("without the permission: %v", err)
	}
}

func TestChangingADestination(t *testing.T) {
	s := newSetup(t)
	s.save()
	s.work()
	s.siem.take()

	v := s.settings()
	v["header"], v["secret"] = "X-Key", ""
	if _, err := s.Save(s.ctx, s.p, "otlp", v); err != nil {
		t.Fatal("the secret didn't stay:", err)
	}
	s.work()
	same(t, s.siem.take(), audit.DestinationTested, audit.DestinationChanged)
	if got := s.siem.headers.Get("X-Key"); got != "Bearer abc" {
		t.Errorf("sent with %q", got)
	}

	// A secret never goes to another address, and the old one hears of that.
	old := s.siem
	s.siem = newSIEM(t)
	v["endpoint"] = s.siem.URL
	if _, err := s.Save(s.ctx, s.p, "otlp", v); !errors.Is(err, apperr.ErrInvalid) || s.siem.asked != 0 {
		t.Error("without the secret:", err)
	}
	v["secret"] = "Bearer other"
	if _, err := s.Save(s.ctx, s.p, "otlp", v); err != nil {
		t.Fatal(err)
	}
	s.work()
	same(t, old.take(), audit.DestinationChanged)
	same(t, s.siem.take(), audit.DestinationTested, audit.DestinationChanged)

	if err := s.Delete(s.ctx, s.p); !errors.Is(err, apperr.ErrConflict) {
		t.Error("deleted while it is on:", err)
	}
	if _, err := s.SetEnabled(s.ctx, s.p, false); err != nil || s.Wants(s.p.TenantID) {
		t.Fatal(err)
	}
	s.work()
	if _, err := s.SetEnabled(s.ctx, s.p, true); err != nil || !s.Wants(audit.Native) {
		t.Fatal(err)
	}
	s.work()
	if _, err := s.SetEnabled(s.ctx, s.p, false); err != nil {
		t.Fatal(err)
	}
	s.work()
	if err := s.Delete(s.ctx, s.p); err != nil {
		t.Fatal(err)
	}
	same(t, s.siem.take(), audit.DestinationDisabled, audit.DestinationTested, audit.DestinationEnabled, audit.DestinationDisabled, audit.DestinationDeleted)
}

func TestManyEventsAreSeveralMessages(t *testing.T) {
	s := newSetup(t)
	s.save()
	s.work()
	s.siem.take()
	events := make([]audit.Event, 1000)
	for i := range events {
		events[i] = audit.Event{Action: audit.JobRequested, Details: audit.Details{"text": strings.Repeat("x", 900)}}
	}
	audit.Note(s.ctx, events...)
	for _, m := range s.queued {
		if raw, _ := json.Marshal(m); len(raw) > 250<<10 {
			t.Errorf("a message has %d bytes", len(raw))
		}
	}
	if s.work(); len(s.siem.take()) != 1000 {
		t.Error("some are missing")
	}
}

func TestNobodyFillsTheMemory(t *testing.T) {
	url := os.Getenv("PLATRIUM_TEST_REDIS_URL")
	if url == "" {
		t.Skip("PLATRIUM_TEST_REDIS_URL is not set")
	}
	client, err := redisconn.Open(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	s := newSetup(t)
	s.waiting = waiting{redis: client, prefix: "test:" + t.Name() + ":" + s.p.TenantID + ":"}
	key := s.waiting.prefix + s.p.TenantID
	defer client.Del(context.Background(), key)
	s.save()
	audit.Note(s.ctx, audit.Event{Action: audit.JobRequested})
	if n, _ := client.Get(s.ctx, key).Int(); n != 2 {
		t.Errorf("%d events wait", n)
	}
	s.siem.set(func() { s.siem.status = http.StatusServiceUnavailable })
	if s.work(); len(s.queued) != 2 {
		t.Errorf("%d messages wait", len(s.queued))
	}
	client.IncrBy(s.ctx, key, maxWaiting)
	if s.work(); len(s.queued) != 0 || s.row().Dropped != 2 {
		t.Errorf("%d messages wait, and %d events are lost", len(s.queued), s.row().Dropped)
	}
	if n, _ := client.Get(s.ctx, key).Int(); n != maxWaiting {
		t.Errorf("%d events wait", n)
	}
}
