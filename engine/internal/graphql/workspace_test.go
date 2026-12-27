package graphql

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"platrium/internal/auth/token"
	"platrium/internal/safehttp"
	"platrium/internal/workspace"
)

func TestWorkspaceThroughGraphQL(t *testing.T) {
	h := newHarness(t)
	h.r.Workspace = workspace.New(workspace.Config{ConduitURL: "http://conduit:3100"}, safehttp.Config{PrivateNetworks: []string{"127.0.0.1"}}, h.db, h.r.FSOps, token.NewFileStore(h.db))
	do := h.adminClient(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<wopi-discovery><net-zone name="external-http"><app name="Text">
			<action name="edit" ext="txt" urlsrc="http://workdocs/edit?"/><action name="view" ext="txt" urlsrc="http://workdocs/view?"/>
		</app></net-zone></wopi-discovery>`)
	}))
	defer server.Close()

	create := `mutation { createWorkspaceApp(input: {protocol: WOPI, name: "WorkDocs", url: "` + server.URL + `"}) { id name url enabled fileTypes { extension canEdit } } }`
	for _, q := range []string{
		create, `query { workspaceApps { id } }`, `query { workspaceReady }`,
		`mutation { updateWorkspaceApp(id: "x", input: {protocol: WOPI, name: "X", url: "` + server.URL + `"}) { id } }`,
		`mutation { setWorkspaceAppEnabled(id: "x", enabled: false) { id } }`,
		`mutation { checkWorkspaceApp(id: "x") { id } }`, `mutation { deleteWorkspaceApp(id: "x") }`,
	} {
		_, err := do(h.alice, q)
		mustFail(t, "a member: "+q, err, "FORBIDDEN")
		_, err = do("", q)
		mustFail(t, "no session: "+q, err, "UNAUTHENTICATED")
	}

	resp, err := do(h.admin, create)
	if err != nil {
		t.Fatal(err)
	}
	app := resp["createWorkspaceApp"].(map[string]any)
	if got := fmt.Sprint(app["fileTypes"]); got != "[map[canEdit:true extension:txt]]" {
		t.Errorf("file types: %s", got)
	}

	which := `query { item(id: "` + h.file + `") { ... on File { workspaceApp { id name canEdit } } } }`
	resp, err = do(h.alice, which)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(resp["item"]); got != fmt.Sprintf("map[workspaceApp:map[canEdit:true id:%s name:WorkDocs]]", app["id"]) {
		t.Errorf("the owner's file: %s", got)
	}

	// A viewer gets the viewer, and then nothing once downloading is off.
	open := `mutation { openInWorkspaceApp(fileId: "` + h.file + `") { app { canEdit } link token endsAt } }`
	_, err = do(h.bob, open)
	mustFail(t, "someone without access", err, "NOT_FOUND")
	share := func(noDownload bool) {
		t.Helper()
		if _, err := do(h.alice, fmt.Sprintf(`mutation { shareItem(input: {itemId: "%s", subjectType: "USER", subjectId: "%s", role: "VIEWER", noDownload: %v}) { id } }`, h.file, h.bob, noDownload)); err != nil {
			t.Fatal(err)
		}
	}
	share(false)
	if resp, err = do(h.bob, open); err != nil {
		t.Fatal(err)
	}
	opened := resp["openInWorkspaceApp"].(map[string]any)
	link, _ := opened["link"].(string)
	if !strings.HasPrefix(link, "http://workdocs/view?WOPISrc=http%3A%2F%2Fconduit%3A3100%2F") || !token.LooksLikeFileToken(opened["token"].(string)) {
		t.Errorf("opened: %v", opened)
	}
	share(true)
	_, err = do(h.bob, open)
	mustFail(t, "a viewer who may not download", err, "FORBIDDEN")
	if resp, err = do(h.bob, which); err != nil || fmt.Sprint(resp["item"]) != "map[workspaceApp:<nil>]" {
		t.Errorf("the app for them: %v, %v", resp, err)
	}
}
