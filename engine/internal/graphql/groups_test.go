package graphql

import (
	"fmt"
	"testing"

	"platrium/internal/auth"
	"platrium/internal/identity"
	"platrium/internal/orchestrator"
)

func TestAdminGroups(t *testing.T) {
	h := newHarness(t)
	do := h.adminClient(t)
	h.r.GroupAdmin = orchestrator.NewGroupAdmin(h.db, identity.NewGroupStore(h.db), h.r.UserStore, auth.NewIdpStore(h.db), h.r.Authz)
	ok := func(query string) map[string]any {
		t.Helper()
		resp, err := do(h.admin, query)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	create := func(name string) string {
		t.Helper()
		g := ok(fmt.Sprintf(`mutation { createGroup(name: %q) { id name editable userCount source { isLocal } } }`, name))["createGroup"].(map[string]any)
		if g["editable"] != true || g["userCount"].(float64) != 0 {
			t.Errorf("a new group: %v", g)
		}
		return g["id"].(string)
	}
	names := func(list any, field string) (out []string) {
		for _, e := range list.(map[string]any)["edges"].([]any) {
			out = append(out, e.(map[string]any)["node"].(map[string]any)[field].(string))
		}
		return out
	}

	_, err := do(h.bob, `query { adminGroups { totalCount } }`)
	mustFail(t, "a member listing groups", err, "FORBIDDEN")
	_, err = do(h.bob, `mutation { createGroup(name: "Mine") { id } }`)
	mustFail(t, "a member creating a group", err, "FORBIDDEN")

	sales, everyone := create(" Sales "), create("Everyone")
	_, err = do(h.admin, `mutation { createGroup(name: "sales") { id } }`)
	mustFail(t, "a second one with the same name", err, "CONFLICT")
	_, err = do(h.admin, `mutation { createGroup(name: " ") { id } }`)
	mustFail(t, "no name", err, "BAD_REQUEST")
	ok(`mutation { renameGroup(id: "` + sales + `", name: "SALES") { id } }`)
	_, err = do(h.admin, `mutation { renameGroup(id: "`+sales+`", name: "everyone") { id } }`)
	mustFail(t, "the name of another", err, "CONFLICT")

	ok(`mutation { addGroupMembers(id: "` + sales + `", members: {userIds: ["` + h.bob + `", "` + h.carol + `"]}) { id } }`)
	g := ok(`mutation { addGroupMembers(id: "` + everyone + `", members: {userIds: ["` + h.alice + `"], groupIds: ["` + sales + `"]}) { userCount } }`)["addGroupMembers"]
	if g.(map[string]any)["userCount"].(float64) != 3 {
		t.Errorf("people in the group in it count too: %v", g)
	}
	_, err = do(h.admin, `mutation { addGroupMembers(id: "`+sales+`", members: {groupIds: ["`+everyone+`"]}) { id } }`)
	mustFail(t, "a group in itself", err, "BAD_REQUEST")
	_, err = do(h.admin, `mutation { addGroupMembers(id: "`+sales+`", members: {}) { id } }`)
	mustFail(t, "nobody", err, "BAD_REQUEST")

	resp := ok(`query { adminUsers(groupId: "` + everyone + `") { totalCount edges { node { displayName } } } adminGroups(groupId: "` + everyone + `") { totalCount edges { node { name } } } }`)
	if got := fmt.Sprint(names(resp["adminUsers"], "displayName"), names(resp["adminGroups"], "name")); got != "[alice] [SALES]" {
		t.Errorf("who is directly in it: %s", got)
	}
	resp = ok(`query { adminGroups(first: 1) { totalCount pageInfo { hasNextPage endCursor } edges { node { name } } } }`)
	page := resp["adminGroups"].(map[string]any)["pageInfo"].(map[string]any)
	if page["hasNextPage"] != true {
		t.Fatalf("there are two: %v", resp)
	}
	resp = ok(fmt.Sprintf(`query { adminGroups(first: 1, after: %q) { pageInfo { hasNextPage } edges { node { name } } } }`, page["endCursor"]))
	if got := names(resp["adminGroups"], "name"); len(got) != 1 || got[0] != "SALES" {
		t.Errorf("the second page: %v", got)
	}

	// The provider of any other group would overwrite what is changed here.
	idp := h.db.IdpProvider.Create().SetTenantID(h.tenant).SetType("OIDC").SetName("Okta").SaveX(t.Context())
	mirrored := h.db.Group.Create().SetTenantID(h.tenant).SetIdpID(idp.ID).SetExternalID("x").SetName("Mirrored").SaveX(t.Context())
	for _, change := range []string{`renameGroup(id: %q, name: "X") { id }`, `deleteGroup(id: %q)`, `addGroupMembers(id: %q, members: {userIds: ["` + h.bob + `"]}) { id }`} {
		_, err = do(h.admin, `mutation { `+fmt.Sprintf(change, mirrored.ID)+` }`)
		mustFail(t, change, err, "BAD_REQUEST")
	}

	ok(`mutation { removeGroupMembers(id: "` + everyone + `", members: {userIds: ["` + h.alice + `"]}) { id } }`)
	ok(`mutation { deleteGroup(id: "` + sales + `") }`)
	resp = ok(`query { adminGroups(search: "every") { edges { node { name userCount } } } }`)
	if got := fmt.Sprint(resp["adminGroups"]); got != "map[edges:[map[node:map[name:Everyone userCount:0]]]]" {
		t.Errorf("nobody is left: %s", got)
	}
}
