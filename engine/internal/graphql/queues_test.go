package graphql

import (
	"context"
	"reflect"
	"testing"

	"platrium/internal/identity"
	"platrium/internal/infra/queue"
)

// service is a queue service that others use too.
type service struct{ queue.Broker }

func (service) Shareable() bool                                { return true }
func (service) Check() []string                                { return nil }
func (s service) Open(context.Context) (queue.Broker, error)   { return s, nil }
func (service) External(queue.Attributes) (queue.Queue, error) { return nil, nil }

// Queues belong to the installation, like jobs. Only the native tenant's super
// admin sees them.
func TestQueuesAreForTheNativeTenant(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	backends := queue.Config{Broker: "memory"}.Backends(false)
	backends.Drivers["service"] = service{}
	var err error
	if h.r.Queues, err = queue.NewController(ctx, h.db, "c1", backends); err != nil {
		t.Fatal(err)
	}
	for _, r := range []queue.Registration{
		{Owner: queue.Owner{Kind: "job_group", ID: "a_group"}, Purpose: "runs", JobGroup: "a_group"},
		{Owner: queue.Owner{Kind: "s3", ID: "b1"}, Purpose: "events", JobGroup: "a_group", External: true, Driver: "service", Attributes: queue.Attributes{"url": "https://queues.test/1", "region": "here"}},
		{Owner: queue.Owner{Kind: "x", ID: "y"}, Purpose: "unread"},
	} {
		if err := h.r.Queues.Register(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	do := h.adminClient(t)
	const list = `query { workerQueues { id name ownerKind ownerId backend external attributes { name value } jobGroup createdAt } }`

	refused := func(who, user, code string) {
		t.Helper()
		_, err := do(user, list)
		mustFail(t, who, err, code)
	}
	refused("no session", "", "UNAUTHENTICATED")
	refused("a member", h.bob, "FORBIDDEN")
	h.db.User.UpdateOneID(h.bob).SetRole(identity.RoleSuperAdmin).ExecX(ctx)
	refused("another tenant's super admin", h.bob, "FORBIDDEN")
	h.db.Tenant.UpdateOneID(h.tenant).SetNativeSlot(1).ExecX(ctx)
	refused("the native tenant's admin", h.admin, "FORBIDDEN")

	resp, err := do(h.bob, list)
	if err != nil {
		t.Fatal(err)
	}
	got := resp["workerQueues"].([]any)
	want := []map[string]any{
		{"name": "job_group_a_group_runs", "ownerKind": "job_group", "ownerId": "a_group", "backend": "memory", "external": false, "jobGroup": "a_group", "attributes": []any{}},
		{"name": "s3_b1_events", "ownerKind": "s3", "ownerId": "b1", "backend": "service", "external": true, "jobGroup": "a_group", "attributes": []any{
			map[string]any{"name": "region", "value": "here"}, map[string]any{"name": "url", "value": "https://queues.test/1"},
		}},
		{"name": "x_y_unread", "ownerKind": "x", "ownerId": "y", "backend": "memory", "external": false, "jobGroup": nil, "attributes": []any{}},
	}
	if len(got) != len(want) {
		t.Fatalf("queues: %v", got)
	}
	for i, w := range want {
		q := got[i].(map[string]any)
		for k, v := range w {
			if !reflect.DeepEqual(q[k], v) {
				t.Errorf("%s: %s is %v, want %v", w["name"], k, q[k], v)
			}
		}
		if q["id"] == "" || q["createdAt"] == "" {
			t.Errorf("%s: %v", w["name"], q)
		}
	}
}
