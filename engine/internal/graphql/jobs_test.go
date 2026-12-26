package graphql

import (
	"context"
	"fmt"
	"testing"

	"github.com/99designs/gqlgen/client"

	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/queue"
	"platrium/internal/secrets"
	"platrium/internal/worker"
)

type jobArgs struct {
	Name string  `json:"name" help:"A name."`
	Days int     `json:"days,omitempty" help:"Some days."`
	Rate float64 `json:"rate,omitempty" help:"A rate."`
	Dry  bool    `json:"dry,omitempty" help:"Change nothing."`
}

func (jobArgs) JobName() string { return "test" }

type job struct{}

func (job) Description() string { return "A test." }

func (job) Run(context.Context, jobArgs) (string, error) { return "", nil }

func newJobs(t *testing.T, d *db.DB) (*worker.JobController, error) {
	t.Helper()
	queues, err := queue.NewController(t.Context(), d, secrets.New("test"), "c1", queue.Config{Broker: "memory"}.Backends(false))
	if err != nil {
		t.Fatal(err)
	}
	return worker.NewJobController(d, queues, []worker.Group{{Name: "group", Limit: 1, Jobs: []worker.Handler{
		worker.Handle(job{}, worker.Every(3600e9, jobArgs{Name: "planned"})),
	}}})
}

// Jobs belong to the installation. However much somebody may do in their own
// organization, only the native tenant's super admin sees them and runs one.
func TestJobsAreForTheNativeTenant(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	var err error
	if h.r.Jobs, err = newJobs(t, h.db); err != nil {
		t.Fatal(err)
	}
	do := h.adminClient(t)
	const list = `query { backgroundJobs { id description intervalSeconds state waiting group startedAt } }`
	const request = `mutation { requestJob(id: "test", args: {name: "x"}) { id state waiting } }`

	refused := func(who, user string) {
		t.Helper()
		_, err := do(user, list)
		mustFail(t, who+" listing jobs", err, "FORBIDDEN")
		_, err = do(user, request)
		mustFail(t, who+" requesting a job", err, "FORBIDDEN")
		if n := h.db.ScheduledJob.Query().CountX(ctx); n != 0 {
			t.Errorf("%s: a refused request was saved", who)
		}
	}
	_, err = do("", request)
	mustFail(t, "no session", err, "UNAUTHENTICATED")
	refused("a member", h.bob)
	h.db.User.UpdateOneID(h.bob).SetRole(identity.RoleSuperAdmin).ExecX(ctx)
	refused("another tenant's super admin", h.bob)

	h.db.Tenant.UpdateOneID(h.tenant).SetNativeSlot(1).ExecX(ctx)
	refused("the native tenant's admin", h.admin)
	resp, err := do(h.bob, list)
	if err != nil {
		t.Fatal(err)
	}
	got := resp["backgroundJobs"].([]any)[0].(map[string]any)
	if got["id"] != "test" || got["description"] != "A test." || got["intervalSeconds"] != 3600.0 || got["state"] != "NEVER_RAN" || got["waiting"] != false || got["group"] != "group" {
		t.Errorf("job: %v", got)
	}
	resp, err = do(h.bob, request)
	if err != nil {
		t.Fatal(err)
	}
	if got := resp["requestJob"].(map[string]any); got["waiting"] != true {
		t.Errorf("waiting: %v", got)
	}
	_, err = do(h.bob, `mutation { requestJob(id: "other", args: {}) { id } }`)
	mustFail(t, "an unknown job", err, "NOT_FOUND")
}

func TestJobArgs(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	var err error
	if h.r.Jobs, err = newJobs(t, h.db); err != nil {
		t.Fatal(err)
	}
	h.db.Tenant.UpdateOneID(h.tenant).SetNativeSlot(1).ExecX(ctx)
	h.db.User.UpdateOneID(h.bob).SetRole(identity.RoleSuperAdmin).ExecX(ctx)
	do := h.adminClient(t)

	resp, err := do(h.bob, `query { backgroundJobs { args { name type required help } } }`)
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprint(resp["backgroundJobs"].([]any)[0].(map[string]any)["args"])
	want := "[map[help:A name. name:name required:true type:STRING] map[help:Some days. name:days required:false type:NUMBER] " +
		"map[help:A rate. name:rate required:false type:NUMBER] map[help:Change nothing. name:dry required:false type:BOOLEAN]]"
	if got != want {
		t.Errorf("args:\n%s, want\n%s", got, want)
	}

	const request = `mutation($args: Map) { requestJob(id: "test", args: $args) { waiting } }`
	for _, bad := range []map[string]any{nil, {}, {"name": nil}, {"name": 5}, {"name": "x", "days": 1.5}, {"name": "x", "days": "1"}, {"name": "x", "dry": "yes"}, {"name": "x", "other": 1}} {
		_, err := do(h.bob, request, client.Var("args", bad))
		mustFail(t, fmt.Sprint("args ", bad), err, "BAD_REQUEST")
	}
	if h.db.ScheduledJob.Query().CountX(ctx) != 0 {
		t.Error("a refused request was saved")
	}
	good := map[string]any{"name": "x", "days": 3, "rate": 0.5, "dry": true}
	if _, err := do(h.bob, request, client.Var("args", good)); err != nil {
		t.Fatal(err)
	}
	if raw := h.db.ScheduledJob.GetX(ctx, "test").WaitingArgs; raw == nil || string(*raw) != `{"name":"x","days":3,"rate":0.5,"dry":true}` {
		t.Errorf("saved args: %v", raw)
	}
	if _, err := do(h.bob, request, client.Var("args", map[string]any{"name": "y"})); err != nil {
		t.Fatal(err)
	}
	if raw := h.db.ScheduledJob.GetX(ctx, "test").WaitingArgs; raw == nil || string(*raw) != `{"name":"y"}` {
		t.Errorf("the later request didn't take the place of the first: %v", raw)
	}
}
