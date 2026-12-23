package graphql

import (
	"context"
	"testing"

	"platrium/internal/identity"
	"platrium/internal/worker"
)

type jobArgs struct{}

func (jobArgs) JobName() string { return "test" }

type job struct{}

func (job) Description() string { return "A test." }

func (job) Run(context.Context, jobArgs) (string, error) { return "", nil }

// Jobs belong to the installation. However much somebody may do in their own
// organization, only the native tenant's super admin sees them and runs one.
func TestJobsAreForTheNativeTenant(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	var err error
	if h.r.Jobs, err = worker.NewJobController(h.db, []worker.Schedule{worker.Every(3600e9, job{}, jobArgs{})}); err != nil {
		t.Fatal(err)
	}
	do := h.adminClient(t)
	const list = `query { backgroundJobs { id description intervalSeconds state requested startedAt } }`
	const request = `mutation { requestJob(id: "test") { id state requested } }`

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
	if got["id"] != "test" || got["description"] != "A test." || got["intervalSeconds"] != 3600.0 || got["state"] != "NEVER_RAN" || got["requested"] != false {
		t.Errorf("job: %v", got)
	}
	resp, err = do(h.bob, request)
	if err != nil {
		t.Fatal(err)
	}
	if got := resp["requestJob"].(map[string]any); got["requested"] != true {
		t.Errorf("requested: %v", got)
	}
	_, err = do(h.bob, `mutation { requestJob(id: "other") { id } }`)
	mustFail(t, "an unknown job", err, "NOT_FOUND")
}
