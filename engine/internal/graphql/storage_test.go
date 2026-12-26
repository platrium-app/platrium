package graphql

import (
	"context"
	"fmt"
	"testing"

	"platrium/internal/identity"
	"platrium/internal/orchestrator"
)

func TestStorageAdministration(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.r.StorageAdmin = orchestrator.NewStorageAdmin(h.db, h.r.FSOps, identity.NewUserStore(h.db))
	do := h.adminClient(t)
	get := func(query string) map[string]any {
		t.Helper()
		resp, err := do(h.admin, query)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	limit := func(kind, bytes string) string {
		return fmt.Sprintf(`mutation { setDriveLimit(driveId: %q, kind: %s, bytes: %s) { limitKind metadata { storageQuota } } }`, h.drive, kind, bytes)
	}
	const settings = `mutation { updateStorageSettings(input: {privateDriveQuota: 5000, countVersions: true}) { privateDriveQuota sharedDriveQuota countVersions totalUsed totalQuota } }`

	for _, q := range []string{`{ storageSettings { totalUsed } }`, `{ adminDrives { totalCount } }`, limit("UNLIMITED", "null"), settings} {
		_, err := do(h.bob, q)
		mustFail(t, "a member", err, "FORBIDDEN")
	}

	h.db.Drive.UpdateOneID(h.drive).SetStorageUsed(700).SetVersionsUsed(300).ExecX(ctx)
	got := get(settings)["updateStorageSettings"]
	if want := "map[countVersions:true privateDriveQuota:5000 sharedDriveQuota:<nil> totalQuota:<nil> totalUsed:1000]"; fmt.Sprint(got) != want {
		t.Fatalf("got %v, want %s", got, want)
	}

	// The limit of a drive: the default, its own, none.
	own := func() string {
		return fmt.Sprint(get(`{ adminDrives(search: "ALICE") { edges { node { limitKind metadata { storageQuota versionsUsed countsVersions } } } } }`))
	}
	if want := "map[adminDrives:map[edges:[map[node:map[limitKind:DEFAULT metadata:map[countsVersions:true storageQuota:5000 versionsUsed:300]]]]]]"; own() != want {
		t.Fatalf("got %s, want %s", own(), want)
	}
	for _, c := range []struct{ kind, bytes, want string }{
		{"CUSTOM", "800", "map[limitKind:CUSTOM metadata:map[storageQuota:800]]"},
		{"UNLIMITED", "null", "map[limitKind:UNLIMITED metadata:map[storageQuota:<nil>]]"},
		{"DEFAULT", "null", "map[limitKind:DEFAULT metadata:map[storageQuota:5000]]"},
	} {
		if got := fmt.Sprint(get(limit(c.kind, c.bytes))["setDriveLimit"]); got != c.want {
			t.Errorf("%s: got %s, want %s", c.kind, got, c.want)
		}
	}
	for _, q := range []string{limit("CUSTOM", "null"), limit("CUSTOM", "0"), limit("CUSTOM", "-1"), limit("DEFAULT", "5"),
		`mutation { updateStorageSettings(input: {privateDriveQuota: 0, countVersions: false}) { totalUsed } }`} {
		_, err := do(h.admin, q)
		mustFail(t, q, err, "BAD_REQUEST")
	}

	// A drive of another organization isn't there.
	other := h.db.Tenant.Create().SetAlias("other").SetName("Other").SaveX(ctx)
	theirs := h.db.Drive.Create().SetTenantID(other.ID).SetName("Theirs").SetSharedNameKey("theirs").SetType("SHARED").SetStorageUsed(1).SaveX(ctx)
	_, err := do(h.admin, fmt.Sprintf(`mutation { setDriveLimit(driveId: %q, kind: UNLIMITED) { id } }`, theirs.ID))
	mustFail(t, "another organization's drive", err, "NOT_FOUND")

	// Page by page, those that hold the most first.
	for i, used := range []int64{5, 5, 2000, 5} {
		name := fmt.Sprintf("Team %d", i)
		h.db.Drive.Create().SetTenantID(h.tenant).SetName(name).SetSharedNameKey(name).SetType("SHARED").SetStorageUsed(used).ExecX(ctx)
	}
	total := h.db.Drive.Query().CountX(ctx) - 1
	var seen []string
	last, after := int64(1<<62), "null"
	for {
		page := get(fmt.Sprintf(`{ adminDrives(first: 2, after: %s) { totalCount pageInfo { hasNextPage endCursor } edges { node { id metadata { storageUsed versionsUsed } } } } }`, after))["adminDrives"].(map[string]any)
		if fmt.Sprint(page["totalCount"]) != fmt.Sprint(total) {
			t.Fatalf("total %v, want %d", page["totalCount"], total)
		}
		for _, e := range page["edges"].([]any) {
			n := e.(map[string]any)["node"].(map[string]any)
			seen = append(seen, n["id"].(string))
			d := h.db.Drive.GetX(ctx, n["id"].(string))
			if held := d.StorageUsed + d.VersionsUsed; held > last {
				t.Fatalf("%d comes after %d", held, last)
			} else {
				last = held
			}
		}
		info := page["pageInfo"].(map[string]any)
		if info["hasNextPage"] != true {
			break
		}
		after = fmt.Sprintf("%q", info["endCursor"])
	}
	unique := map[string]bool{}
	for _, id := range seen {
		unique[id] = true
	}
	if len(seen) != total || len(unique) != total || unique[theirs.ID] {
		t.Fatalf("listed %d drives (%d different), want %d", len(seen), len(unique), total)
	}
}
