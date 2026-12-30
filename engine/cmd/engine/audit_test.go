package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	gqlgraphql "github.com/99designs/gqlgen/graphql"
	"github.com/go-chi/chi/v5"
	"github.com/vektah/gqlparser/v2/ast"

	"platrium/internal/app"
	"platrium/internal/audit"
	"platrium/internal/audit/audittest"
	"platrium/internal/auth/protocol/oidc/oidctest"
	"platrium/internal/authz"
	"platrium/internal/config"
	"platrium/internal/connectors/awscloud"
	"platrium/internal/connectors/awscloud/awstest"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/user"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
	"platrium/internal/worker"
)

// unrecorded says why something has no event. Everything else that the server offers has to be
// done in TestAuditLogIsComplete. A new mutation, route or job belongs in one of the two.
var unrecorded = map[string]string{
	"mutation noteOpened":        "it only orders a person's own list of recent files",
	"mutation testOidcDiscovery": "it only looks, and changes nothing",
	"mutation checkWorkspaceApp": "it only looks whether the app answers",

	"/graphql/":           "each mutation is on this list",
	"/graphql/playground": "a page",
	"/playground":         "a page",
	"/*":                  "the web app",

	"GET /api/health":       "it says nothing about anybody",
	"GET /api/health/ready": "it says nothing about anybody",
	"GET /api/setup":        "it says nothing about anybody",
	"POST /api/setup":       "it makes the first organization, which can't have an audit log yet",

	"GET /api/auth/login":                   "it leads to the identity provider, and the event is about what comes back",
	"POST /api/auth/authorize":              "the event is about the token that this leads to",
	"GET /api/auth/clients":                 "people see their own",
	"GET /api/auth/me":                      "people see themselves",
	"POST /api/auth/mfa/verify":             "it does nothing yet",
	"POST /api/auth/clients/{id}/test_push": "it only notifies a device of the same person",

	"GET /api/files/token":                    "the event is that the token was created",
	"GET /api/files/thumbnail":                "people see it when they browse",
	"GET /api/files/lock":                     "opening the file is the event",
	"POST /api/files/uploadsession/init":      "only the folders that it creates are an event yet",
	"POST /api/files/uploadsession/chunks":    "the event is about the file that they become",
	"POST /api/files/downloadsession/chunks":  "the event is that the file was opened",
	"POST /api/files/downloadsession/refresh": "the event is that the file was opened",
	"GET /api/sync/roots":                     "only names, as people see when they browse",
	"GET /api/sync/roots/{root_id}/changes":   "only names, as people see when they browse",

	"GET /api/attachedfs/{backendId}/{owner}/{name}": "a piece of a file, with a link that was made for it",
	"PUT /api/attachedfs/{backendId}/{stagingId}":    "a piece of a file, with a link that was made for it",
	"POST /api/storage-events/{backendId}":           "a storage backend reports its objects",

	"job make_thumbnail":           "the file stays as it is",
	"job find_missing_thumbnails":  "it only asks for thumbnails",
	"job push_notifications":       "it tells people what others did",
	"job storage_events":           "it notes what was uploaded",
	"job find_lost_chunks":         "it only finishes uploads",
	"job trim_change_feed":         "it forgets what programs know already",
	"job delete_ended_file_locks":  "they had no effect any more",
	"job delete_ended_file_tokens": "they had no effect any more",
	"job chunkgc":                  "it deletes data that no file has",
}

// server is a whole engine whose events a test can see.
type server struct {
	t *testing.T
	*app.App
	url    string
	router *chi.Mux
	schema gqlgraphql.ExecutableSchema
	http   *http.Client
	bearer string
	stop   func()

	events *audittest.Recorder
	// did has what was done, and seen the actions that were recorded.
	did  map[string]bool
	seen map[audit.Action]bool
	// system has the events of what the server did by itself, and all has every event.
	system, all []audit.Event
	// secrets must not be in any event.
	secrets []string
}

// newServer starts an engine that keeps everything in a folder of the test. Its events go to
// s.events, or with real to wherever the edition sends them.
func newServer(t *testing.T, real bool, env ...string) *server {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	jar, _ := cookiejar.New(nil)
	s := &server{
		t: t, url: "http://" + srv.Listener.Addr().String(), http: &http.Client{Jar: jar, Timeout: time.Minute},
		events: &audittest.Recorder{}, did: map[string]bool{}, seen: map[audit.Action]bool{},
	}
	// Sign-ins lead to other addresses, which the test looks at.
	s.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	folder := t.TempDir()
	for _, v := range append([]string{
		"APP_URL=" + s.url, "PLATRIUM_SECRET_KEY=a key for tests that is long enough", "OUTBOUND_PRIVATE_NETWORKS=127.0.0.1,::1",
		"DB_DRIVER=sqlite", "DB_DSN=file:" + filepath.Join(folder, "db"), "KV_BADGER_PATH=" + filepath.Join(folder, "kv"),
		"STORAGE_ATTACHEDFS_PATH=" + t.TempDir(),
	}, env...) {
		name, value, _ := strings.Cut(v, "=")
		t.Setenv(name, value)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	var edition edition
	s.App, err = app.Start(t.Context(), cfg, "platrium-engine", func(a *app.App) app.Extension {
		extension := edition.extend(a)
		if !real {
			extension.Recorder = s.events
		}
		return extension
	})
	if err != nil {
		t.Fatal(err)
	}

	// A queue of SQS leads to a stand-in. Opening the queues forgets those in memory, so the
	// one of the disk is registered again, where the disk and the worker look.
	first, backends := s.Queues, cfg.Queue.Backends(false)
	backends.Drivers[queue.SQS] = queue.SQSDriver{Account: awscloud.Account{Endpoint: cloudURL}}
	if s.Queues, err = queue.NewController(t.Context(), s.DB, s.Keys, s.Installation.ID, backends); err != nil {
		t.Fatal(err)
	}
	if err := first.Register(t.Context(), storage.EventQueue(storage.AttachedFSType, s.DB.StorageBackend.Query().OnlyIDX(t.Context()))); err != nil {
		t.Fatal(err)
	}
	if s.router, s.schema, err = newRouter(s.App, &edition); err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = s.router
	srv.Start()

	working, stop := context.WithCancel(context.Background())
	worked := make(chan struct{})
	go func() { defer close(worked); worker.New(s.Jobs).Run(s.Audit.Background(working)) }()
	s.stop = sync.OnceFunc(func() { stop(); <-worked; srv.Close(); s.Close() })
	t.Cleanup(s.stop)
	return s
}

// cloudURL is where SQS is in these tests.
var cloudURL string

// record compares the events since the last call with what something should have recorded.
func (s *server) record(what string, want ...audit.Action) {
	s.t.Helper()
	s.did[what] = s.did[what] || len(want) > 0
	var got []audit.Action
	for _, e := range s.take() {
		if e.Actor == audit.System {
			s.system = append(s.system, e)
			continue
		}
		if e.Action == audit.AdminViewed {
			continue
		}
		got = append(got, e.Action)
		if e.Address != "127.0.0.1" || e.Client != "a test" || e.ID == "" || e.TenantID == "" || strings.Contains(e.Line(), "“”") || strings.Contains(e.Line(), "  ") ||
			e.Outcome == audit.OK && (e.Item.Type == "" || e.Actor.Type != "visitor" && (e.Actor.Type != "user" || e.Actor.ID == "")) {
			s.t.Errorf("%s recorded %+v", what, e)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		s.t.Errorf("%s recorded %v, not %v", what, got, want)
	}
}

func (s *server) take() []audit.Event {
	events := s.events.Take()
	for _, e := range events {
		s.seen[e.Action] = true
	}
	s.all = append(s.all, events...)
	return events
}

// request calls the API, and returns the answer if its status is the one that is expected.
func (s *server) request(method, path string, body any, status int) (*http.Response, []byte) {
	s.t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(s.t.Context(), method, s.url+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "a test")
	if s.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+s.bearer)
	}
	res, err := s.http.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	answer, _ := io.ReadAll(res.Body)
	if res.StatusCode != status {
		s.t.Fatalf("%s %s: %s %s", method, path, res.Status, answer)
	}
	return res, answer
}

// route calls a route that records these actions, and returns the answer.
func (s *server) route(route, path string, body any, status int, want ...audit.Action) map[string]string {
	s.t.Helper()
	method, _, _ := strings.Cut(route, " ")
	_, raw := s.request(method, path, body, status)
	s.record(route, want...)
	var all map[string]any
	_ = json.Unmarshal(raw, &all)
	answer := map[string]string{}
	for name, value := range all {
		answer[name] = fmt.Sprint(value)
	}
	return answer
}

// ask does something with the GraphQL API, and returns the data or the errors.
func (s *server) ask(document string) (data map[string]any, errors string) {
	s.t.Helper()
	_, raw := s.request(http.MethodPost, "/graphql", map[string]string{"query": document}, http.StatusOK)
	var answer struct {
		Data   map[string]any
		Errors json.RawMessage
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		s.t.Fatalf("%s: %v", raw, err)
	}
	return answer.Data, string(answer.Errors)
}

var firstField = regexp.MustCompile(`^\w+`)

// mutate does a mutation that records these actions. It returns the ID in the answer, or the
// answer itself if that is a text.
func (s *server) mutate(mutation string, want ...audit.Action) string {
	s.t.Helper()
	name := firstField.FindString(mutation)
	data, errors := s.ask("mutation { " + mutation + " }")
	if errors != "" {
		s.t.Fatalf("%s: %s", mutation, errors)
	}
	s.record("mutation "+name, want...)
	switch answer := data[name].(type) {
	case map[string]any:
		id, _ := answer["id"].(string)
		return id
	case string:
		return answer
	}
	return ""
}

// The log says when a process started and stopped, and which settings are new.
func TestTheServerStartsAndStops(t *testing.T) {
	folder := t.TempDir()
	start := func(env ...string) []audit.Event {
		s := newServer(t, false, append(env, "DB_DSN=file:"+filepath.Join(folder, "db"), "KV_BADGER_PATH="+filepath.Join(folder, "kv"), "STORAGE_ATTACHEDFS_PATH="+folder)...)
		s.stop()
		return s.take()
	}
	start("TRASH_RETENTION_DAYS=30")
	events := start("TRASH_RETENTION_DAYS=31")
	var started, stopped audit.Event
	for _, e := range events {
		switch e.Action {
		case audit.ServerStarted:
			started = e
		case audit.ServerStopped:
			stopped = e
		}
	}
	if started.Line() != "Platrium started platrium-engine" || stopped.Line() != "Platrium stopped platrium-engine" || started.TenantID != audit.Native || started.Details["version"] == "" {
		t.Errorf("%+v, %+v", started, stopped)
	}
	if changed := started.Details["settings.changed"]; !strings.Contains(changed, "TRASH_RETENTION_DAYS") || strings.Contains(changed, "DB_DRIVER") || strings.Contains(audittest.JSON(events), "a key for tests") {
		t.Errorf("changed: %s", changed)
	}
}

// secret returns a text that must not be in any event.
func (s *server) secret(text string) string {
	s.secrets = append(s.secrets, text)
	return text
}

const email = "ada@example.com"

// signIn sets up the server and signs in its first administrator.
func (s *server) signIn() {
	s.t.Helper()
	password := s.secret("correct horse battery")
	s.request(http.MethodPost, "/api/setup", map[string]string{"organization_name": "Home", "display_name": "Ada", "email": email, "password": password}, http.StatusNoContent)
	s.take()
	login := map[string]string{"idp_id": s.DB.IdpProvider.Query().OnlyIDX(s.t.Context()), "email": email, "password": s.secret("a wrong password")}
	s.request(http.MethodPost, "/api/auth/login", login, http.StatusUnauthorized)
	if events := s.take(); s.Audit != nil && len(events) > 0 && events[0].Outcome != audit.Refused {
		s.t.Errorf("a wrong password recorded %+v", events)
	}
	login["password"] = password
	s.request(http.MethodPost, "/api/auth/login", login, http.StatusOK)
}

// Whatever the server offers either records what was done, or has a reason why it doesn't. No
// event has a secret in it.
func TestAuditLogIsComplete(t *testing.T) {
	cloud := awstest.New(t, "files")
	cloudURL = cloud.URL
	s := newServer(t, false, "PLATRIUM_CONDUIT_URL=http://127.0.0.1:1")
	s.signIn()
	s.record("POST /api/auth/login", audit.SignIn)

	s.people()
	s.organization()
	s.providers()
	s.apps()
	s.credentials()
	s.work()
	s.storage(cloud)
	s.files()

	s.edition()
	if _, errors := s.ask("{ backgroundJobs { id } }"); errors != "" {
		t.Error(errors)
	}
	if e := s.take(); len(e) != 1 || e[0].Action != audit.AdminViewed || e[0].Item.ID != "backgroundJobs" {
		t.Errorf("viewing recorded %+v", e)
	}
	s.route("POST /api/auth/logout", "/api/auth/logout", nil, http.StatusNoContent, audit.SignOut)

	// What the worker did.
	for _, e := range s.all {
		switch {
		case e.Actor != audit.System:
		case e.Action == audit.StorageConnected:
			s.did["job provision_storage"] = true
		case e.Action == audit.MoveEnded:
			s.did["job move_storage"] = true
		}
	}

	// What takes a permission has a name that people understand.
	for _, fields := range []ast.FieldList{s.schema.Schema().Query.Fields, s.schema.Schema().Subscription.Fields} {
		for _, f := range fields {
			if f.Directives.ForName("requires") == nil {
				continue
			}
			r := &audittest.Recorder{}
			if audit.Viewed(audit.As(audittest.Context(t, r), "t", audit.System, audit.Party{}), f.Name); r.Take()[0].Item.Name == "" {
				t.Errorf("%s has no name for the audit log", f.Name)
			}
		}
	}

	offered := map[string]bool{}
	for _, f := range s.schema.Schema().Mutation.Fields {
		offered["mutation "+f.Name] = true
	}
	if err := chi.Walk(s.router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if _, whole := unrecorded[route]; whole {
			offered[route] = true
		} else {
			offered[method+" "+route] = true
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range s.Jobs.Names() {
		offered["job "+name] = true
	}
	for what := range offered {
		if _, excused := unrecorded[what]; excused == s.did[what] {
			t.Errorf("%s: it has a reason to record nothing: %v, and it was seen to record something: %v. It needs one of them", what, excused, s.did[what])
		}
	}
	for what := range unrecorded {
		if !offered[what] {
			t.Errorf("there is no %s any more", what)
		}
	}
	for _, a := range audit.Actions() {
		if !s.seen[a] && unseen[a] == "" {
			t.Errorf("nothing recorded %s", a)
		}
	}

	text := audittest.JSON(s.all)
	for _, secret := range s.secrets {
		if secret == "" || strings.Contains(text, secret) {
			t.Errorf("the secret %q is in an event, or empty", secret)
		}
	}
}

func (s *server) people() {
	id := s.mutate(fmt.Sprintf(`createLocalUser(input: {email: "bob@example.com", displayName: "Bob", password: %q}) { id }`, s.secret("the first of bob")), audit.UserCreated)
	s.mutate(fmt.Sprintf(`updateUser(id: %q, input: {displayName: "Robert", role: %q}) { id }`, id, authz.TenantRoleAdmin), audit.UserRenamed, audit.UserRoleChanged)
	s.mutate(fmt.Sprintf(`updateUser(id: %q, input: {displayName: "Robert"}) { id }`, id)) // as it is already
	s.mutate(fmt.Sprintf(`resetLocalUserPassword(id: %q, password: %q)`, id, s.secret("the second of bob")), audit.UserPasswordReset)
	s.mutate(fmt.Sprintf(`setUserDisabled(id: %q, disabled: true) { id }`, id), audit.UserDisabled)
	s.mutate(fmt.Sprintf(`setUserDisabled(id: %q, disabled: false) { id }`, id), audit.UserEnabled)
}

func (s *server) organization() {
	ctx := s.t.Context()
	group := s.mutate(`createGroup(name: "Makers") { id }`, audit.GroupCreated)
	s.mutate(fmt.Sprintf(`renameGroup(id: %q, name: "Builders") { id }`, group), audit.GroupRenamed)
	bob := s.DB.User.Query().Where(user.Email("bob@example.com")).OnlyIDX(ctx)
	s.mutate(fmt.Sprintf(`addGroupMembers(id: %q, members: {userIds: [%q]}) { id }`, group, bob), audit.GroupMemberAdded)
	s.mutate(fmt.Sprintf(`addGroupMembers(id: %q, members: {userIds: [%q]}) { id }`, group, bob)) // is in it already
	s.mutate(fmt.Sprintf(`removeGroupMembers(id: %q, members: {userIds: [%q]}) { id }`, group, bob), audit.GroupMemberRemoved)
	s.mutate(fmt.Sprintf(`setSharedDriveCreators(groupIds: [%q]) { id }`, group), audit.DriveCreatorsChanged)
	s.mutate(fmt.Sprintf(`deleteGroup(id: %q)`, group), audit.GroupDeleted)
	s.mutate(`updateStorageSettings(input: {privateDriveQuota: 1000000, countVersions: true}) { countVersions }`, audit.StorageLimitsChanged)
	mine := s.DB.Drive.Query().Where(drive.HasOwnerWith(user.Email(email))).OnlyIDX(ctx)
	s.mutate(fmt.Sprintf(`setDriveLimit(driveId: %q, kind: CUSTOM, bytes: 5000000) { id }`, mine), audit.DriveLimitChanged)

	one := s.mutate(`createConfidentialityTag(input: {name: "Internal", color: BLUE}) { id }`, audit.TagCreated)
	two := s.mutate(`createConfidentialityTag(input: {name: "Secret", color: RED}) { id }`, audit.TagCreated)
	s.mutate(fmt.Sprintf(`updateConfidentialityTag(id: %q, input: {name: "Ours", color: BLUE}) { id }`, one), audit.TagChanged)
	s.mutate(fmt.Sprintf(`orderConfidentialityTags(ids: [%q, %q]) { id }`, two, one), audit.TagsReordered)
	s.mutate(fmt.Sprintf(`deleteConfidentialityTag(id: %q)`, two), audit.TagDeleted)
}

func (s *server) providers() {
	idp := oidctest.New(s.t)
	id := s.mutate(fmt.Sprintf(`createIdentityProvider(input: {name: "SSO", jitUsers: true, defaultRole: %q, config: {oidc: {issuer: %q, clientId: %q, clientSecret: %q}}}) { id }`,
		authz.TenantRoleMember, idp.Issuer(), idp.ClientID, s.secret(idp.ClientSecret)), audit.IdpCreated)
	s.mutate(fmt.Sprintf(`updateIdentityProvider(id: %q, input: {name: "Our SSO"}) { id }`, id), audit.IdpChanged)
	other := s.secret("another-client-secret")
	s.mutate(fmt.Sprintf(`updateOidcConfig(id: %q, input: {clientSecret: %q}) { id }`, id, other), audit.IdpChanged)
	idp.ClientSecret = other
	s.mutate(fmt.Sprintf(`setIdentityProviderEnabled(id: %q, enabled: false) { id }`, id), audit.IdpDisabled)
	s.mutate(fmt.Sprintf(`setIdentityProviderEnabled(id: %q, enabled: true) { id }`, id), audit.IdpEnabled)

	// Somebody else signs in with it for the first time.
	browser := *s.http
	browser.Jar, _ = cookiejar.New(nil)
	administrator := s.http
	s.http = &browser
	there, _ := s.request(http.MethodGet, "/api/auth/login?idp="+id, nil, http.StatusFound)
	code, state := idp.Authorize(there.Header.Get("Location"))
	back := url.Values{"code": {s.secret(code)}, "state": {s.secret(state)}}
	s.request(http.MethodGet, "/api/auth/oidc/"+id+"/callback?"+back.Encode(), nil, http.StatusSeeOther)
	s.record("GET /api/auth/oidc/{idpId}/callback", audit.SignIn)
	if !slices.ContainsFunc(s.system, func(e audit.Event) bool { return e.Action == audit.UserCreated }) {
		s.t.Error("nothing says that the server created the account")
	}
	s.http = administrator
	s.mutate(fmt.Sprintf(`deleteIdentityProvider(id: %q)`, s.mutate(fmt.Sprintf(
		`createIdentityProvider(input: {name: "Unused", jitUsers: false, defaultRole: %q, config: {oidc: {issuer: %q, clientId: "c", clientSecret: "s3cr3t-unused"}}}) { id }`,
		authz.TenantRoleMember, idp.Issuer()), audit.IdpCreated)), audit.IdpDeleted)
	s.secret("s3cr3t-unused")
}

const discovery = `<wopi-discovery><net-zone name="external-http"><app name="Word"><action name="edit" ext="docx" requires="locks,update" urlsrc="http://%s/edit"/></app></net-zone></wopi-discovery>`

func (s *server) apps() {
	office := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, discovery, r.Host)
	}))
	s.t.Cleanup(office.Close)
	id := s.mutate(fmt.Sprintf(`createWorkspaceApp(input: {name: "Office", protocol: WOPI, url: %q}) { id }`, office.URL), audit.AppCreated)
	s.mutate(fmt.Sprintf(`updateWorkspaceApp(id: %q, input: {name: "Our Office", protocol: WOPI, url: %q}) { id }`, id, office.URL), audit.AppChanged)
	s.mutate(fmt.Sprintf(`setWorkspaceAppEnabled(id: %q, enabled: false) { id }`, id), audit.AppDisabled)
	s.mutate(fmt.Sprintf(`setWorkspaceAppEnabled(id: %q, enabled: true) { id }`, id), audit.AppEnabled)
	s.mutate(fmt.Sprintf(`deleteWorkspaceApp(id: %q)`, id), audit.AppDeleted)
}

func (s *server) credentials() {
	created := s.route("POST /api/auth/clients", "/api/auth/clients", map[string]any{"name": "Backup"}, http.StatusOK, audit.CredentialCreated)
	s.secret(created["token"])
	s.route("DELETE /api/auth/clients/{id}", "/api/auth/clients/"+created["id"], nil, http.StatusNoContent, audit.CredentialRevoked)

	verifier := s.secret(strings.Repeat("verifier-", 6))
	sum := sha256.Sum256([]byte(verifier))
	_, raw := s.request(http.MethodPost, "/api/auth/authorize", map[string]string{
		"name": "A phone", "platform": "IOS", "redirect_uri": "http://127.0.0.1:1/back", "code_challenge": base64.RawURLEncoding.EncodeToString(sum[:]),
	}, http.StatusOK)
	var answer struct {
		RedirectTo string `json:"redirect_to"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		s.t.Fatal(err)
	}
	to, _ := url.Parse(answer.RedirectTo)
	device := s.route("POST /api/auth/token", "/api/auth/token",
		map[string]string{"code": s.secret(to.Query().Get("code")), "code_verifier": verifier}, http.StatusOK, audit.CredentialCreated)
	s.bearer = s.secret(device["token"])
	push := map[string]string{"transport": "APNS", "purpose": "APP", "token": s.secret(strings.Repeat("ab", 32))}
	s.route("PUT /api/auth/device/push", "/api/auth/device/push", push, http.StatusNoContent, audit.PushChanged)
	s.route("DELETE /api/auth/device/push", "/api/auth/device/push", nil, http.StatusNoContent, audit.PushChanged)
	s.bearer = ""
}

func (s *server) work() {
	s.mutate(`requestJob(id: "trim_change_feed") { id }`, audit.JobRequested, audit.JobRequested) // that it starts, and that it did

	owner := queue.Owner{Kind: "s3", ID: "bucket"}
	keys := map[string]string{"access_key": awstest.Keys.ID, "secret_key": s.secret(awstest.Keys.Secret)}
	for _, r := range []queue.Registration{
		{Owner: owner, Driver: queue.SQS, Keys: keys, Attributes: queue.Attributes{queue.SQSRegion: awstest.Region}}, {Owner: owner},
	} {
		if err := s.Queues.Register(s.t.Context(), r); err != nil {
			s.t.Fatal(err)
		}
	}
	all, err := s.Queues.List(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	id := all[slices.IndexFunc(all, func(r queue.Registered) bool { return r.Driver == queue.SQS })].ID
	s.mutate(fmt.Sprintf(`changeWorkerQueueKeys(id: %q, keys: %s) { id }`, id, values(keys)), audit.QueueKeysChanged)
	s.mutate(fmt.Sprintf(`removeWorkerQueue(id: %q)`, id), audit.QueueRemoved, audit.QueueRemoved)
}

// values writes what somebody typed into a form.
func values(all map[string]string) string {
	var out []string
	for name, value := range all {
		out = append(out, fmt.Sprintf(`{name: %q, value: %q}`, name, value))
	}
	return "[" + strings.Join(out, ", ") + "]"
}

// until waits for something about a storage backend, or for it to be gone.
func (s *server) until(id string, ok func(*ent.StorageBackend) bool) {
	s.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		b, err := s.DB.StorageBackend.Get(s.t.Context(), id)
		if ent.IsNotFound(err) {
			b, err = nil, nil
		}
		if err == nil && ok(b) {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("the storage backend stays %+v, %v", b, err)
		}
	}
}

func in(state storage.State) func(*ent.StorageBackend) bool {
	return func(b *ent.StorageBackend) bool { return b != nil && b.State == string(state) }
}

func waitsAt(step string) func(*ent.StorageBackend) bool {
	return func(b *ent.StorageBackend) bool {
		for _, s := range b.Steps {
			if s.ID == step && s.State == string(storage.StepByHand) {
				return true
			}
		}
		return false
	}
}

func (s *server) storage(cloud *awstest.Cloud) {
	ctx := s.t.Context()
	keys := map[string]string{"access_key": awstest.Keys.ID, "secret_key": awstest.Keys.Secret}
	settings := func(bucket string) string {
		return values(map[string]string{"endpoint": cloud.URL, "bucket": bucket, "region": awstest.Region, "bucket_in": "path",
			"access_key": awstest.Keys.ID, "secret_key": awstest.Keys.Secret})
	}
	add := func(bucket string) string {
		return s.mutate(fmt.Sprintf(`addStorageBackend(input: {name: %q, type: %q, settings: %s, byHand: false}) { id }`, bucket, storage.GenericStoreType, settings(bucket)), audit.StorageAdded)
	}
	disk := s.DB.StorageBackend.Query().OnlyIDX(ctx)
	s.until(disk, in(storage.StateConnected))

	s.mutate(`setStoragePoolStrategy(id: "default", strategy: FILL) { id }`, audit.StoragePoolStrategy)

	// One that works.
	id := add("files")
	s.until(id, waitsAt("events"))
	token := s.secret(s.mutate(fmt.Sprintf(`createStorageWebhookToken(id: %q)`, id), audit.StorageTokenCreated))
	cloud.Webhook(func(event string) *http.Request {
		r, _ := http.NewRequest(http.MethodPost, s.url+storage.WebhookPath+id, strings.NewReader(event))
		r.Header.Set("Authorization", "Bearer "+token)
		return r
	})
	cloud.Configure("files", "cors", `<CORSConfiguration><CORSRule><AllowedOrigin>`+s.url+`</AllowedOrigin><AllowedMethod>GET</AllowedMethod><AllowedMethod>PUT</AllowedMethod>`+
		`<AllowedHeader>*</AllowedHeader></CORSRule></CORSConfiguration>`)
	s.mutate(fmt.Sprintf(`completeStorageStep(id: %q, step: "events", values: []) { id }`, id), audit.StorageStep)
	s.until(id, in(storage.StateConnected))
	s.mutate(fmt.Sprintf(`renameStorageBackend(id: %q, name: "Cloud") { id }`, id), audit.StorageRenamed)
	s.mutate(fmt.Sprintf(`changeStorageBackendKeys(id: %q, keys: %s) { id }`, id, values(keys)), audit.StorageKeysChanged)
	s.mutate(fmt.Sprintf(`setStorageBackendEnabled(id: %q, enabled: false) { id }`, id), audit.StorageDisabled)
	s.mutate(fmt.Sprintf(`setStorageBackendEnabled(id: %q, enabled: true) { id }`, id), audit.StorageEnabled)

	// One that doesn't.
	broken := add("missing")
	s.until(broken, in(storage.StateProvisioningFailed))
	s.mutate(fmt.Sprintf(`retryStorageBackend(id: %q) { id }`, broken), audit.StorageRetried)
	s.until(broken, in(storage.StateProvisioningFailed))
	s.mutate(fmt.Sprintf(`reconfigureStorageBackend(id: %q, settings: %s, byHand: false) { id }`, broken, settings("gone")), audit.StorageReconfigured)
	s.until(broken, in(storage.StateProvisioningFailed))
	s.DB.StorageBackend.UpdateOneID(broken).SetState(string(storage.StateDeprovisioningFailed)).ExecX(ctx)
	s.mutate(fmt.Sprintf(`removeStorageBackendAnyway(id: %q)`, broken), audit.StorageRemoved)

	// While uploads can still arrive, moving waits.
	s.DB.StorageBackend.UpdateOneID(id).SetUploadsUntil(time.Now().Add(time.Hour)).ExecX(ctx)
	s.mutate(fmt.Sprintf(`moveStorageBackendFiles(id: %q, to: %q) { id }`, id, disk), audit.MoveStarted)
	s.mutate(fmt.Sprintf(`pauseStorageMove(id: %q) { id }`, id), audit.MovePaused)
	s.mutate(fmt.Sprintf(`resumeStorageMove(id: %q) { id }`, id), audit.MoveResumed)
	s.mutate(fmt.Sprintf(`pauseStorageMove(id: %q) { id }`, id), audit.MovePaused) // or it may end before it is stopped
	s.DB.StorageBackend.UpdateOneID(id).SetUploadsUntil(time.Now().Add(-time.Hour)).ExecX(ctx)
	s.mutate(fmt.Sprintf(`stopStorageMove(id: %q) { id }`, id), audit.MoveStopped)
	s.until(id, func(b *ent.StorageBackend) bool { return b.Move == nil || b.Move.State != string(storage.MoveStopping) })
	s.mutate(fmt.Sprintf(`removeStorageBackend(id: %q)`, id), audit.StorageRemovalStarted)
	s.until(id, func(b *ent.StorageBackend) bool { return b == nil })
	s.record("nothing")
}
