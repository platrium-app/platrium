package graphql

import (
	"testing"

	"github.com/99designs/gqlgen/client"

	"platrium/internal/search"
)

func TestSearchThroughGraphQL(t *testing.T) {
	h := newHarness(t)
	h.r.Searcher = search.New(h.db, h.r.FSOps, h.r.Authz)
	do := h.adminClient(t)
	const query = `query($text: String!, $filter: SearchFilter, $folder: ID, $typing: Boolean!, $after: String) {
		search(text: $text, filter: $filter, currentFolderId: $folder, typing: $typing, first: 1, after: $after) {
			narrowed
			pageInfo { hasNextPage endCursor }
			edges { node { matched snippet location { name } item { id name ... on File { size } } } }
		}
	}`
	run := func(userID, text string, typing bool, opts ...client.Option) map[string]any {
		t.Helper()
		out, err := do(userID, query, append(opts, client.Var("text", text), client.Var("typing", typing))...)
		if err != nil {
			t.Fatal(err)
		}
		return out["search"].(map[string]any)
	}

	res := run(h.alice, "a.txt", true, client.Var("folder", h.docs), client.Var("filter", map[string]any{"types": []string{"DOCUMENT"}, "place": "MY_DRIVE"}))
	edges := res["edges"].([]any)
	if len(edges) != 1 || res["narrowed"] != nil || res["pageInfo"].(map[string]any)["hasNextPage"] != false {
		t.Fatalf("search = %v", res)
	}
	hit := edges[0].(map[string]any)["node"].(map[string]any)
	if hit["item"].(map[string]any)["id"] != h.file || len(hit["location"].([]any)) != 2 || hit["matched"].([]any)[0] != "NAME" || hit["snippet"] != nil {
		t.Errorf("hit = %v", hit)
	}

	if res := run(h.bob, "a.txt", false); len(res["edges"].([]any)) != 0 {
		t.Errorf("bob = %v", res)
	}
	if res := run(h.alice, "do", true); res["narrowed"] != "NAME_START" || len(res["edges"].([]any)) != 1 {
		t.Errorf("typing = %v", res)
	}
	if res := run(h.alice, "oc", false); res["narrowed"] != "CURRENT_DRIVE" || len(res["edges"].([]any)) != 1 {
		t.Errorf("after Enter = %v", res)
	}
	_, err := do(h.alice, query, client.Var("text", "docs"), client.Var("typing", false), client.Var("after", "nonsense"))
	mustFail(t, "bad cursor", err, "BAD_REQUEST")
	_, err = do("", query, client.Var("text", "docs"), client.Var("typing", false))
	mustFail(t, "signed out", err, "UNAUTHENTICATED")
}
