package restapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"platrium/internal/auth/session"
	"platrium/internal/auth/token"
	"platrium/internal/authz"
	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/db/ent/grant"
	"platrium/internal/restapi"
)

// tokenEnv serves the REST API the way the engine does, with a drive to work on.
type tokenEnv struct {
	*filesEnv
	http   *env
	router chi.Router
	user   *client // the owner's own token
	userID string
	tenant string
	file   restapi.FilesUploadCommitResult
	other  restapi.FilesUploadCommitResult
}

func newTokenEnv(t *testing.T) *tokenEnv {
	t.Helper()
	f := newFilesEnv(t)
	tokens := token.NewStore(f.db, identity.NewEntDeviceStore(f.db), 0)
	f.api.TokenStore = tokens
	f.api.FileTokens = token.NewFileStore(f.db)
	sess, _ := session.FromContext(f.ctx)

	r := chi.NewRouter()
	r.Route("/api", func(r chi.Router) {
		r.Use(f.api.AcceptFileTokens("/api"))
		r.Use(f.api.SessionManager.LoadAndSave)
		r.Use(session.Middleware(f.api.SessionManager))
		r.Use(session.Bearer(tokens))
		r.Use(f.api.Actors.Middleware)
		// Routes that know nothing of file tokens, as one that is added later.
		reached := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }
		r.Get("/health", reached)
		r.Put("/attachedfs/{backendId}/{stagingId}", reached)
		r.Get("/attachedfs/{backendId}/{owner}/{name}", reached)
		r.Post("/files/added-later", reached)
		restapi.HandlerFromMux(restapi.NewStrictHandler(f.api, nil), r)
	})
	e := &tokenEnv{filesEnv: f, router: r, userID: sess.UserID, tenant: sess.TenantID}
	e.http = &env{t: t, srv: httptest.NewServer(r), db: f.db, tokens: tokens, api: f.api}
	t.Cleanup(e.http.srv.Close)

	issued, err := tokens.Issue(context.Background(), token.IssueReq{TenantID: sess.TenantID, UserID: sess.UserID, Name: "app"})
	if err != nil {
		t.Fatal(err)
	}
	e.user = e.as(issued.Secret)
	e.file = f.putOne(t, f.drive, "report.pdf", 100, 2)
	e.other = f.putOne(t, f.drive, "other.pdf", 200, 1)
	return e
}

func (e *tokenEnv) as(bearer string) *client { return &client{e: e.http, bearer: bearer} }

func (e *tokenEnv) fileToken(t *testing.T, by *client, body map[string]any) *client {
	t.Helper()
	status, out := by.do("POST", "/files/token", body)
	if status != 200 || !strings.HasPrefix(out["token"].(string), "plf_") {
		t.Fatalf("create: %d %v", status, out)
	}
	return e.as(out["token"].(string))
}

func (e *tokenEnv) reader(t *testing.T) *client {
	return e.fileToken(t, e.user, map[string]any{"file_id": *e.file.FileId})
}

func (e *tokenEnv) writer(t *testing.T) *client {
	return e.fileToken(t, e.user, map[string]any{"file_id": *e.file.FileId, "may_write": true})
}

func download(id string) map[string]any {
	return map[string]any{"items": []any{map[string]any{"id": id}}}
}

func newVersion(id string) map[string]any {
	return map[string]any{"ref": "0", "kind": "file", "file_id": id, "force": true, "file_size": 5}
}

func upload(entries ...map[string]any) map[string]any {
	return map[string]any{"entries": entries}
}

func first(out map[string]any, list string) map[string]any {
	items, _ := out[list].([]any)
	if len(items) == 0 {
		return nil
	}
	item, _ := items[0].(map[string]any)
	return item
}

// Whatever the engine serves refuses a file token, but for a short list. A new route is
// covered without being named here.
func TestFileTokensAreRefusedByDefault(t *testing.T) {
	e := newTokenEnv(t)
	c := e.writer(t)
	accepted := map[string]bool{
		"GET /api/files/token":                 true,
		"POST /api/files/downloadsession/init": true, "POST /api/files/downloadsession/chunks": true, "POST /api/files/downloadsession/refresh": true,
		"GET /api/files/lock": true, "POST /api/files/lock": true, "DELETE /api/files/lock": true,
		"POST /api/files/uploadsession/init": true, "POST /api/files/uploadsession/chunks": true, "POST /api/files/uploadsession/commit": true,
	}
	seen := 0
	err := chi.Walk(e.router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		status, _ := c.do(method, strings.TrimPrefix(route, "/api"), map[string]any{})
		if accepted[method+" "+route] {
			seen++
			if status == 401 {
				t.Errorf("%s %s refused the token", method, route)
			}
		} else if status != 401 {
			t.Errorf("%s %s answered %d to a file token", method, route, status)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen != len(accepted) {
		t.Errorf("%d of the %d routes that take a file token exist", seen, len(accepted))
	}

	// What GraphQL uses to sign in, over HTTP and in a websocket.
	if _, err := session.WithBearer(context.Background(), e.http.tokens, c.bearer); err != token.ErrInvalidToken {
		t.Errorf("a file token signs in: %v", err)
	}
	// A cookie next to the token changes nothing.
	c.cookie = "platrium_sid=whatever"
	if status, _ := c.do("GET", "/auth/me", nil); status != 401 {
		t.Errorf("with a cookie: %d", status)
	}
}

func TestFileTokenOpensOneFile(t *testing.T) {
	e := newTokenEnv(t)
	r, w := e.reader(t), e.writer(t)
	mine, other := *e.file.FileId, *e.other.FileId

	status, info := r.do("GET", "/files/token", nil)
	if status != 200 || info["file_id"] != mine || info["name"] != "report.pdf" || info["version_id"] != *e.file.VersionId ||
		info["size"] != float64(size(2)) || info["may_write"] != false || info["user_id"] != e.userID || info["owner_id"] != e.userID {
		t.Fatalf("describe: %d %v", status, info)
	}
	if _, info := w.do("GET", "/files/token", nil); info["may_write"] != true {
		t.Errorf("describe a writer: %v", info)
	}
	if status, _ := e.user.do("GET", "/files/token", nil); status != 401 {
		t.Errorf("describe without a file token: %d", status)
	}

	// Reading.
	status, listing := r.do("POST", "/files/downloadsession/init", download(mine))
	if status != 200 {
		t.Fatalf("download: %d %v", status, listing)
	}
	ticket := first(listing, "entries")["ticket"]
	chunks := func(ticket any) map[string]any {
		return map[string]any{"items": []any{map[string]any{"ticket": ticket, "indices": []int{0}}}}
	}
	if status, _ := r.do("POST", "/files/downloadsession/chunks", chunks(ticket)); status != 200 {
		t.Errorf("chunks: %d", status)
	}
	if _, out := r.do("POST", "/files/downloadsession/refresh", map[string]any{"tickets": []any{ticket}}); first(out, "tickets")["ticket"] == nil {
		t.Errorf("refresh: %v", out)
	}
	both := map[string]any{"items": []any{map[string]any{"id": mine}, map[string]any{"id": other}}}
	old := map[string]any{"items": []any{map[string]any{"id": mine, "version_id": *e.file.VersionId}}}
	for name, body := range map[string]map[string]any{"another file": download(other), "two files": both, "the drive": download(e.drive), "a named version": old} {
		if status, out := r.do("POST", "/files/downloadsession/init", body); status != 404 {
			t.Errorf("%s: %d %v", name, status, out)
		}
	}

	// Not with the owner's tickets for another file either.
	_, listing = e.user.do("POST", "/files/downloadsession/init", download(other))
	foreign := first(listing, "entries")["ticket"]
	if status, _ := r.do("POST", "/files/downloadsession/chunks", chunks(foreign)); status != 401 {
		t.Errorf("a ticket for another file: %d", status)
	}
	if _, out := r.do("POST", "/files/downloadsession/refresh", map[string]any{"tickets": []any{foreign}}); first(out, "tickets")["ticket"] != nil {
		t.Errorf("renewed a ticket for another file: %v", out)
	}
}

func TestFileTokenWritesNewVersionsOfOneFile(t *testing.T) {
	e := newTokenEnv(t)
	r, w := e.reader(t), e.writer(t)
	mine, other := *e.file.FileId, *e.other.FileId
	create := map[string]any{"ref": "0", "kind": "file", "parent_id": e.drive, "name": "new", "file_size": 5}
	folder := map[string]any{"ref": "0", "kind": "folder", "parent_id": e.drive, "name": "new"}
	second := newVersion(mine)
	second["ref"] = "1"

	for name, try := range map[string]struct {
		as   *client
		body map[string]any
		code string
	}{
		"reading":       {r, upload(newVersion(mine)), "forbidden"},
		"another file":  {w, upload(newVersion(other)), "not_found"},
		"a new file":    {w, upload(create), "not_found"},
		"a folder":      {w, upload(folder), "not_found"},
		"twice at once": {w, upload(newVersion(mine), second), "not_found"},
	} {
		_, out := try.as.do("POST", "/files/uploadsession/init", try.body)
		if got := first(out, "entries"); got["error_code"] != try.code || got["ticket"] != nil {
			t.Errorf("%s: %v", name, out)
		}
	}

	save := func(as *client, ticket any) map[string]any {
		_, out := as.do("POST", "/files/uploadsession/commit", map[string]any{"files": []any{map[string]any{"ticket": ticket, "chunks": []any{}}}})
		return first(out, "results")
	}
	plan := func(as *client, id string) any {
		entry := newVersion(id)
		entry["file_size"] = 0
		_, out := as.do("POST", "/files/uploadsession/init", upload(entry))
		return first(out, "entries")["ticket"]
	}
	if got := save(w, plan(w, mine)); got["ok"] != true || got["file_id"] != mine {
		t.Errorf("save: %v", got)
	}
	if got := save(w, plan(e.user, other)); got["ok"] == true {
		t.Errorf("saved another file: %v", got)
	}
	if got := save(r, plan(w, mine)); got["ok"] == true {
		t.Errorf("saved with a token for reading: %v", got)
	}
	presign := map[string]any{"items": []any{map[string]any{"ticket": plan(e.user, other), "hashes": chunkHashes(1, 1)}}}
	if status, _ := w.do("POST", "/files/uploadsession/chunks", presign); status != 401 {
		t.Errorf("chunks of another file: %d", status)
	}
}

func TestWhoMakesFileTokens(t *testing.T) {
	e := newTokenEnv(t)
	mine := map[string]any{"file_id": *e.file.FileId}
	with := func(k string, v any) map[string]any { return map[string]any{"file_id": *e.file.FileId, k: v} }
	for name, try := range map[string]struct {
		as     *client
		body   map[string]any
		status int
	}{
		"a visitor":        {e.as(""), mine, 401},
		"a file token":     {e.writer(t), mine, 401},
		"no file":          {e.user, map[string]any{}, 400},
		"a folder":         {e.user, map[string]any{"file_id": e.drive}, 404},
		"an unknown file":  {e.user, map[string]any{"file_id": "nothing"}, 404},
		"too long":         {e.user, with("lifetime", 12*3600+1), 400},
		"too short":        {e.user, with("lifetime", 1), 400},
		"the longest time": {e.user, with("lifetime", 12*3600), 200},
	} {
		if status, out := try.as.do("POST", "/files/token", try.body); status != try.status {
			t.Errorf("%s: %d %v", name, status, out)
		}
	}
}

// share gives a user this role on the file and no other. Without a role it takes theirs away.
func (e *tokenEnv) share(t *testing.T, userID, role string) {
	t.Helper()
	ctx := db.Unguarded(context.Background())
	if _, err := e.db.Grant.Delete().Where(grant.SubjectID(userID)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if role == "" {
		return
	}
	caps, err := authz.GrantCaps(authz.Role(role), false)
	if err != nil {
		t.Fatal(err)
	}
	err = e.db.Grant.Create().SetTenantID(e.tenant).SetDriveID(e.drive).SetResourceID(*e.file.FileId).
		SetSubjectType("USER").SetSubjectID(userID).SetRole(role).SetCaps(int64(caps)).Exec(ctx)
	if err != nil {
		t.Fatal(err)
	}
}

// addUser gives someone else in the organization a token of their own and a role on the file.
func (e *tokenEnv) addUser(t *testing.T, role string) (id string, as *client) {
	t.Helper()
	ctx := context.Background()
	owner, err := e.db.User.Get(ctx, e.userID)
	if err != nil {
		t.Fatal(err)
	}
	u, err := e.db.User.Create().SetTenantID(e.tenant).SetIdpID(owner.IdpID).SetExternalID("b").SetEmail("b@x.com").SetDisplayName("b").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e.share(t, u.ID, role)
	issued, err := e.http.tokens.Issue(ctx, token.IssueReq{TenantID: e.tenant, UserID: u.ID, Name: "app"})
	if err != nil {
		t.Fatal(err)
	}
	return u.ID, e.as(issued.Secret)
}

// A file token never gives more than its user has at that moment.
func TestFileTokenFollowsItsUser(t *testing.T) {
	e := newTokenEnv(t)
	mine := *e.file.FileId
	id, b := e.addUser(t, "VIEWER")
	if status, _ := b.do("POST", "/files/token", map[string]any{"file_id": mine, "may_write": true}); status != 403 {
		t.Errorf("a viewer made a token for writing: %d", status)
	}
	e.share(t, id, "RESTRICTED_EDITOR")
	c := e.fileToken(t, b, map[string]any{"file_id": mine, "may_write": true})
	opens := func(c *client) bool {
		status, _ := c.do("POST", "/files/downloadsession/init", download(mine))
		return status == 200
	}
	writes := func(c *client) bool {
		_, out := c.do("POST", "/files/uploadsession/init", upload(newVersion(mine)))
		return first(out, "entries")["ticket"] != nil
	}
	if !opens(c) || !writes(c) {
		t.Fatal("an editor's token doesn't work")
	}

	e.share(t, id, "VIEWER")
	if _, info := c.do("GET", "/files/token", nil); !opens(c) || writes(c) || info["may_write"] != false {
		t.Errorf("after becoming a viewer: %v", info)
	}
	e.share(t, id, "")
	if status, _ := c.do("GET", "/files/token", nil); opens(c) || writes(c) || status != 404 {
		t.Errorf("after losing access: %d", status)
	}

	// The end of the user's own sign-in.
	users := identity.NewUserStore(e.db)
	ctx := context.Background()
	refused := func(what string, c *client) {
		t.Helper()
		if status, _ := c.do("POST", "/files/downloadsession/init", download(mine)); status != 401 {
			t.Errorf("%s: %d", what, status)
		}
	}
	c = e.reader(t)
	if _, err := users.SetDisabled(ctx, e.tenant, e.userID, true); err != nil {
		t.Fatal(err)
	}
	refused("a disabled user", c)
	if _, err := users.SetDisabled(ctx, e.tenant, e.userID, false); err != nil {
		t.Fatal(err)
	}
	if !opens(c) {
		t.Error("enabled again, the token should work")
	}
	time.Sleep(2 * time.Millisecond)
	if err := e.db.WithTx(ctx, func(tx *ent.Tx) error { return users.RevokeSessionsTx(ctx, tx, e.tenant, e.userID) }); err != nil {
		t.Fatal(err)
	}
	refused("a user signed out everywhere", c)
}

func TestFileTokensEnd(t *testing.T) {
	e := newTokenEnv(t)
	ctx := context.Background()
	store := e.api.FileTokens
	issue := func(ends time.Duration, madeWith string) *client {
		t.Helper()
		secret, err := store.Issue(ctx, token.FileGrant{TenantID: e.tenant, UserID: e.userID, FileID: *e.file.FileId, EndsAt: time.Now().UTC().Add(ends)}, madeWith)
		if err != nil {
			t.Fatal(err)
		}
		return e.as(secret)
	}
	works := func(c *client) bool {
		status, _ := c.do("GET", "/files/token", nil)
		return status == 200
	}
	ended, running := issue(-time.Second, ""), issue(time.Minute, "")
	if works(ended) || !works(running) {
		t.Error("a token must end when it says")
	}
	if n, err := store.DeleteEnded(ctx); err != nil || n != 1 || !works(running) {
		t.Errorf("deleted %d: %v", n, err)
	}

	// Revoking the device or app that made one ends it.
	clients, err := e.http.tokens.List(ctx, e.tenant, e.userID)
	if err != nil {
		t.Fatal(err)
	}
	made := e.reader(t)
	if err := e.http.tokens.Delete(ctx, e.tenant, e.userID, clients[0].ID); err != nil {
		t.Fatal(err)
	}
	if works(made) || !works(running) {
		t.Error("only the token made by the revoked app must end")
	}
	// And so does deleting the file for good.
	if _, err := e.db.FileVersion.Delete().Where(fileversion.FileID(*e.file.FileId)).Exec(db.Unguarded(ctx)); err != nil {
		t.Fatal(err)
	}
	if err := e.db.DriveItem.DeleteOneID(*e.file.FileId).Exec(db.Unguarded(ctx)); err != nil {
		t.Fatal(err)
	}
	if works(running) {
		t.Error("the file is gone")
	}
}
