package graphql

import (
	"testing"
)

func TestConfidentialityThroughGraphQL(t *testing.T) {
	h := newHarness(t)
	do := h.adminClient(t)
	const create = `mutation { createConfidentialityTag(input: {name: "Secret", color: RED}) { id name description color } }`
	_, err := do(h.bob, create)
	mustFail(t, "a member", err, "FORBIDDEN")
	_, err = do("", `query { confidentialityTags { id } }`)
	mustFail(t, "no session", err, "UNAUTHENTICATED")
	resp, err := do(h.admin, create)
	if err != nil {
		t.Fatal(err)
	}
	tag := resp["createConfidentialityTag"].(map[string]any)
	if tag["name"] != "Secret" || tag["color"] != "RED" || tag["description"] != "" {
		t.Errorf("created %v", tag)
	}
	if resp, err = do(h.bob, `query { confidentialityTags { id } }`); err != nil || len(resp["confidentialityTags"].([]any)) != 1 {
		t.Errorf("everybody can see the tags: %v, %v", resp, err)
	}

	id := tag["id"].(string)
	resp, err = do(h.alice, `mutation { setConfidentiality(itemId: "`+h.docs+`", tagId: "`+id+`") { confidentiality { name } ownConfidentiality { name } }
		setFolderColor(id: "`+h.docs+`", color: TEAL) { color confidentiality { name } } }`)
	if err != nil {
		t.Fatal(err)
	}
	if f := resp["setFolderColor"].(map[string]any); f["color"] != "TEAL" || f["confidentiality"] == nil {
		t.Errorf("folder: %v", f)
	}
	if resp, err = do(h.alice, `mutation { noteOpened(fileId: "`+h.file+`") }`); err != nil {
		t.Fatal(err)
	}
	resp, err = do(h.alice, `query { recentFiles { edges { node { edited at file { id confidentiality { name } ownConfidentiality { name } } } } pageInfo { hasNextPage } } }`)
	if err != nil {
		t.Fatal(err)
	}
	edges := resp["recentFiles"].(map[string]any)["edges"].([]any)
	if len(edges) != 1 {
		t.Fatalf("recent: %v", resp)
	}
	file := edges[0].(map[string]any)["node"].(map[string]any)["file"].(map[string]any)
	if file["id"] != h.file || file["confidentiality"] == nil || file["ownConfidentiality"] != nil {
		t.Errorf("recent file: %v", file)
	}
	if resp, err = do(h.bob, `query { recentlyShared { sharedAt item { id } } }`); err != nil || len(resp["recentlyShared"].([]any)) != 0 {
		t.Errorf("recently shared: %v, %v", resp, err)
	}
}
