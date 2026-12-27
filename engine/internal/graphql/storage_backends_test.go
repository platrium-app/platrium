package graphql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"platrium/internal/authz"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/storage/storagetest"
	"platrium/internal/notifications"
	"platrium/internal/secrets"
)

type cloudSettings struct {
	Bucket string `json:"bucket" label:"Bucket" help:"h"`
	Key    string `json:"key" label:"Key" help:"h" kind:"secret"`
}

// cloud is a kind of storage that does nothing.
type cloud struct{}

func (cloud) About() storage.About { return storage.About{Name: "cloud", Title: "Cloud"} }

func (cloud) Setup() []storage.StepOf[cloudSettings] {
	return []storage.StepOf[cloudSettings]{{
		Step: storage.Step{ID: "check", Title: "Check"},
		Do:   func(context.Context, *storage.Work[cloudSettings]) error { return nil },
	}}
}

func (cloud) Teardown() storage.Teardown[cloudSettings] {
	return storage.NothingToUndo[cloudSettings]()
}

func (cloud) Open(context.Context, storage.On[cloudSettings]) (storage.Backend, error) {
	return nil, nil
}
func (cloud) Check(context.Context, storage.On[cloudSettings]) error { return nil }

func TestStorageBackends(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	h.r.Backends = storage.NewBackends(h.db, storage.NewManager(nil, storagetest.NewQueues()), secrets.New("k"), storage.Describe[cloudSettings](cloud{}))
	h.r.Backends.Changed = func() { h.r.Broker.Publish(notifications.StorageChanged{}) }
	do := h.adminClient(t)
	if err := h.db.User.UpdateOneID(h.admin).SetRole("SUPER_ADMIN").Exec(ctx); err != nil {
		t.Fatal(err)
	}

	const add = `mutation { addStorageBackend(input: {name: "Files", type: "cloud", byHand: false, settings: [
		{name: "bucket", value: "photos"}, {name: "key", value: "s3cret"}]}) { id state settings { name value } secretsSet steps { key state } } }`
	const list = `query { storageBackends { id name state settings { name value } secretsSet } storageBackendTypes { id fields { name kind } } }`

	const move = `mutation { moveStorageBackendFiles(id: "a", to: "b") { id } }`
	moving := []string{move}
	for _, change := range []string{"pauseStorageMove", "resumeStorageMove", "stopStorageMove"} {
		moving = append(moving, "mutation { "+change+`(id: "a") { id } }`)
	}

	// A super admin of an organization is nobody here. Only the native tenant's are.
	for _, query := range append([]string{add, list}, moving...) {
		_, err := do(h.admin, query)
		mustFail(t, "a super admin of another tenant", err, "FORBIDDEN")
	}
	if err := h.db.Tenant.UpdateOneID(h.tenant).SetNativeSlot(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	_, err := do(h.bob, list)
	mustFail(t, "a member", err, "FORBIDDEN")

	watching, stop := context.WithCancel(ctx)
	defer stop()
	changes := h.r.Follow(watching, notifications.StorageTopic, authz.PermStorageBackendsManage)
	<-changes // right away

	added, err := do(h.admin, add)
	if err != nil {
		t.Fatal(err)
	}
	all, err := do(h.admin, list)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal([]any{added, all})
	if s := string(raw); strings.Contains(s, "s3cret") || !strings.Contains(s, `"secretsSet":["key"]`) || !strings.Contains(s, "photos") {
		t.Errorf("answered %s", s)
	}
	_, err = do(h.admin, strings.Replace(add, "photos", "", 1))
	mustFail(t, "a missing setting", err, "BAD_REQUEST")
	for _, query := range moving {
		_, err = do(h.admin, query)
		mustFail(t, "moving the files of storage that isn't there", err, "NOT_FOUND")
	}

	// The page is told, but not somebody who may not see it: nobody is signed in here.
	select {
	case _, open := <-changes:
		if open {
			t.Error("a connection without an administrator is still told")
		}
	case <-time.After(10 * time.Second):
		t.Error("the connection neither heard of the change nor ended")
	}
}
