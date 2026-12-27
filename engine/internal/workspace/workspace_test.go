package workspace

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/auth/token"
	"platrium/internal/authz"
	"platrium/internal/authz/sqlauthz"
	"platrium/internal/fsops"
	"platrium/internal/fstransfer"
	"platrium/internal/fstransfer/transfertest"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/kvstore"
	"platrium/internal/safehttp"
)

// wopiServer is a fake one. %s in what it answers is its own address.
type wopiServer struct {
	*httptest.Server
	answer string
	reads  int
}

const discoveryAnswer = `<?xml version="1.0" encoding="utf-8"?>
<wopi-discovery>
  <net-zone name="internal-http"><app name="Word"><action name="edit" ext="docx" urlsrc="http://inside/edit"/></app></net-zone>
  <net-zone name="external-http">
    <app name="Word">
      <action name="view" ext="docx" urlsrc="%[1]s/view?&lt;ui=UI_LLCC&amp;&gt;"/>
      <action name="edit" ext="DOCX" requires="locks,update" urlsrc="%[1]s/edit?&lt;ui=UI_LLCC&amp;&gt;&lt;rs=DC_LLCC&amp;&gt;"/>
      <action name="edit" ext="doc" requires="locks,cobalt" urlsrc="%[1]s/edit?"/>
      <action name="view" ext="doc" urlsrc="%[1]s/view"/>
      <action name="editnew" ext="docx" urlsrc="%[1]s/new"/>
      <action name="edit" ext="odt" urlsrc="%[1]s/edit"/>
      <action name="edit" ext="" urlsrc="%[1]s/edit"/>
      <action name="edit" ext="bad" urlsrc="javascript:alert(1)"/>
    </app>
  </net-zone>
</wopi-discovery>`

func newWOPIServer(t *testing.T) *wopiServer {
	t.Helper()
	o := &wopiServer{answer: discoveryAnswer}
	o.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != discoveryPath {
			http.NotFound(w, r)
			return
		}
		o.reads++
		if o.answer == "" {
			http.Error(w, "secret-of-the-inside", http.StatusInternalServerError)
			return
		}
		fmt.Fprint(w, strings.ReplaceAll(o.answer, "%[1]s", o.URL))
	}))
	t.Cleanup(o.Close)
	return o
}

type env struct {
	*Workspace
	db     *db.DB
	az     *sqlauthz.Authorizer
	tr     *fstransfer.Transfers
	tokens *token.FileStore
}

func newEnv(t *testing.T) *env {
	t.Helper()
	d := dbtest.New(t)
	az := sqlauthz.New(d)
	kv, err := kvstore.NewInMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kv.Close() })
	ms := fsops.NewManifestStore(kv)
	files := fsops.NewFSOps(d, ms, az)
	tokens := token.NewFileStore(d)
	return &env{
		Workspace: New(Config{ConduitURL: "http://conduit:3100/"}, safehttp.Config{PrivateNetworks: []string{"127.0.0.1"}}, d, files, tokens),
		db:        d, az: az, tr: fstransfer.New(d, ms, az, files), tokens: tokens,
	}
}

// person makes a tenant with one user, who owns a drive.
func (e *env) person(t *testing.T, tenant string) (p authz.Principal, driveID string) {
	t.Helper()
	ctx := t.Context()
	var tenantID, userID string
	err := e.db.WithTx(ctx, func(tx *ent.Tx) error {
		tn, err := tx.Tenant.Create().SetAlias(tenant).SetName(tenant).Save(ctx)
		if err != nil {
			return err
		}
		tenantID = tn.ID
		idp, err := tx.IdpProvider.Create().SetTenantID(tn.ID).SetType("LOCAL").SetName("local").Save(ctx)
		if err != nil {
			return err
		}
		u, err := tx.User.Create().SetTenantID(tn.ID).SetIdpID(idp.ID).SetExternalID("u").
			SetEmail("u@" + tenant + ".com").SetDisplayName("u").SetRole(authz.TenantRoleMember).Save(ctx)
		if err != nil {
			return err
		}
		userID = u.ID
		dr, err := e.files.CreateDriveTx(ctx, tx, fsops.CreateDriveParams{TenantID: tn.ID, OwnerID: u.ID, Name: "Drive", Type: fsops.DriveTypePrivate})
		if err == nil {
			driveID = dr.ID
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if p, err = e.az.Principal(ctx, tenantID, userID); err != nil {
		t.Fatal(err)
	}
	return p, driveID
}

func (e *env) file(t *testing.T, p authz.Principal, driveID, name string) string {
	t.Helper()
	id, err := transfertest.CreateFile(t.Context(), e.tr, transfertest.FileParams{Actor: p, ParentID: driveID, Name: name, Size: 3, MimeType: "text/plain", HexHashes: []string{strings.Repeat("aa", 32)}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

const (
	reader = authz.CapView | authz.CapDownload
	writer = reader | authz.CapEdit
)

func TestAnAppOpensWhatItSaysItDoes(t *testing.T) {
	e, o := newEnv(t), newWOPIServer(t)
	p, _ := e.person(t, "acme")
	app, err := e.CreateApp(t.Context(), p.TenantID, AppInput{Protocol: WOPI, Name: " WorkDocs ", URL: o.URL + "/"})
	if err != nil {
		t.Fatal(err)
	}
	if app.Name != "WorkDocs" || app.URL != o.URL || !app.Enabled || len(app.FileTypes) != 4 {
		t.Errorf("app: %+v", app)
	}
	for _, c := range []struct {
		name string
		caps authz.Capability
		want string // the start of the link, empty for no app
		edit bool
	}{
		{"Plan.DOCX", writer, "/edit?", true},
		{"plan.docx", reader, "/view?", false},
		{"plan.docx", authz.CapView, "", false}, // a view-only share can't leave Platrium
		{"old.doc", writer, "/view", false},     // editing it needs more than Conduit can do
		{"free.odt", writer, "/edit", true},
		{"free.odt", reader, "/edit", false}, // the editor is told that it is read-only
		{"docx", writer, "", false},
		{"a.txt", writer, "", false},
		{"x.bad", writer, "", false},
	} {
		got, err := e.Choose(t.Context(), p.TenantID, c.name, c.caps)
		if err != nil {
			t.Fatal(err)
		}
		if (got == nil) != (c.want == "") {
			t.Errorf("%s with %s: %+v", c.name, c.caps, got)
		} else if got != nil && (!strings.HasPrefix(got.link, o.URL+c.want) || got.Edit != c.edit) {
			t.Errorf("%s with %s: %s, edit %v", c.name, c.caps, got.link, got.Edit)
		}
	}
}

func TestOpenGivesATokenForWhatTheUserMayDo(t *testing.T) {
	e, o := newEnv(t), newWOPIServer(t)
	ctx := t.Context()
	p, drive := e.person(t, "acme")
	docx, doc, txt := e.file(t, p, drive, "a.docx"), e.file(t, p, drive, "a.doc"), e.file(t, p, drive, "a.txt")
	if _, err := e.CreateApp(ctx, p.TenantID, AppInput{Protocol: WOPI, Name: "WorkDocs", URL: o.URL}); err != nil {
		t.Fatal(err)
	}

	got, err := e.Open(ctx, p, docx, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := o.URL + "/edit?WOPISrc=http%3A%2F%2Fconduit%3A3100%2Fwopi%2Ffiles%2F" + docx; got.Link != want {
		t.Errorf("link: %s, want %s", got.Link, want)
	}
	if strings.Contains(got.Link, got.Token) {
		t.Error("the token is in the link")
	}
	grant, err := e.tokens.Validate(ctx, got.Token)
	if err != nil || grant.FileID != docx || grant.UserID != p.UserID || grant.TenantID != p.TenantID || !grant.MayWrite || !grant.EndsAt.Equal(got.EndsAt) {
		t.Errorf("token: %+v, %v", grant, err)
	}

	// The app only views this one, so its token can't write, though the user could.
	if got, err = e.Open(ctx, p, doc, ""); err != nil {
		t.Fatal(err)
	}
	if grant, err := e.tokens.Validate(ctx, got.Token); err != nil || grant.MayWrite || got.Edit {
		t.Errorf("token for viewing: %+v, %v", grant, err)
	}
	if _, err = e.Open(ctx, p, txt, ""); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("a file that no app opens: %v", err)
	}
	if _, err = e.Open(ctx, authz.Principal{}, docx, ""); err == nil {
		t.Error("a visitor opened a file")
	}
}

func TestTenantsNeverMeet(t *testing.T) {
	e, o := newEnv(t), newWOPIServer(t)
	ctx := t.Context()
	acme, acmeDrive := e.person(t, "acme")
	other, otherDrive := e.person(t, "other")
	app, err := e.CreateApp(ctx, acme.TenantID, AppInput{Protocol: WOPI, Name: "WorkDocs", URL: o.URL})
	if err != nil {
		t.Fatal(err)
	}
	reads := o.reads

	if apps, err := e.Apps(ctx, other.TenantID); err != nil || len(apps) != 0 {
		t.Errorf("another tenant's list: %v, %v", apps, err)
	}
	if c, err := e.Choose(ctx, other.TenantID, "a.docx", writer); err != nil || c != nil {
		t.Errorf("another tenant's file opens in %+v, %v", c, err)
	}
	if _, err := e.Open(ctx, other, e.file(t, other, otherDrive, "a.docx"), ""); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("another tenant used the app: %v", err)
	}
	if _, err := e.Open(ctx, other, e.file(t, acme, acmeDrive, "a.docx"), ""); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("another tenant opened the file: %v", err)
	}
	_, updated := e.UpdateApp(ctx, other.TenantID, app.ID, AppInput{Protocol: WOPI, Name: "Mine", URL: o.URL})
	_, disabled := e.SetAppEnabled(ctx, other.TenantID, app.ID, false)
	_, checked := e.CheckApp(ctx, other.TenantID, app.ID)
	for what, err := range map[string]error{
		"update": updated, "turn off": disabled, "check": checked, "delete": e.DeleteApp(ctx, other.TenantID, app.ID),
	} {
		if !errors.Is(err, apperr.ErrNotFound) {
			t.Errorf("%s: %v", what, err)
		}
	}
	apps, err := e.Apps(ctx, acme.TenantID)
	if err != nil || len(apps) != 1 || apps[0].Name != "WorkDocs" || !apps[0].Enabled {
		t.Errorf("the app changed: %+v, %v", apps, err)
	}
	if o.reads != reads {
		t.Error("another tenant made the server read the app's address")
	}
}

func TestOldFileTypesAreReadAgainOnOpening(t *testing.T) {
	e, o := newEnv(t), newWOPIServer(t)
	ctx := t.Context()
	p, drive := e.person(t, "acme")
	file := e.file(t, p, drive, "a.docx")
	if _, err := e.CreateApp(ctx, p.TenantID, AppInput{Protocol: WOPI, Name: "WorkDocs", URL: o.URL}); err != nil {
		t.Fatal(err)
	}
	open := func(reads int) *Opened {
		t.Helper()
		got, err := e.Open(ctx, p, file, "")
		if err != nil {
			t.Fatal(err)
		}
		if o.reads != reads {
			t.Errorf("read %d times, want %d", o.reads, reads)
		}
		return got
	}
	open(1)
	// Tokens end by the real clock, so the list gets older instead of the day going by.
	old := time.Now().UTC().Add(-25 * time.Hour)
	age := func() { e.db.WorkspaceApp.Update().SetFileTypesReadAt(old).ExecX(ctx) }

	age()
	o.answer = ""
	open(2) // the server is broken, so the old list is used
	o.answer = strings.ReplaceAll(discoveryAnswer, "/edit?", "/edit-new?")
	if got := open(3); !strings.Contains(got.Link, "/edit-new?") {
		t.Errorf("link: %s", got.Link)
	}
	open(3)
}

func TestTheOldestAppThatEditsOpensAFile(t *testing.T) {
	e, o := newEnv(t), newWOPIServer(t)
	ctx := t.Context()
	p, _ := e.person(t, "acme")
	viewer := newWOPIServer(t)
	viewer.answer = strings.ReplaceAll(discoveryAnswer, `name="edit"`, `name="other"`)
	var ids []string
	for i, url := range []string{viewer.URL, o.URL, o.URL} {
		a, err := e.CreateApp(ctx, p.TenantID, AppInput{Protocol: WOPI, Name: fmt.Sprint(i), URL: url})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.ID)
	}
	expect := func(caps authz.Capability, want string) {
		t.Helper()
		if c, err := e.Choose(ctx, p.TenantID, "a.docx", caps); err != nil || c == nil || c.App.Name != want {
			t.Errorf("got %+v, %v, want app %s", c, err, want)
		}
	}
	expect(writer, "1")
	expect(reader, "0")
	if _, err := e.SetAppEnabled(ctx, p.TenantID, ids[1], false); err != nil {
		t.Fatal(err)
	}
	expect(writer, "2")
	if err := e.DeleteApp(ctx, p.TenantID, ids[2]); err != nil {
		t.Fatal(err)
	}
	expect(writer, "0")
}

func TestWhatIsNoWOPIServerIsRefused(t *testing.T) {
	e, o := newEnv(t), newWOPIServer(t)
	p, _ := e.person(t, "acme")
	loops := 0
	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loops++
		http.Redirect(w, r, r.URL.Path, http.StatusFound)
	}))
	defer loop.Close()
	gone := httptest.NewServer(nil)
	gone.Close()
	refused := func(what, url string) {
		t.Helper()
		_, err := e.CreateApp(context.Background(), p.TenantID, AppInput{Protocol: WOPI, Name: "X", URL: url})
		if !errors.Is(err, apperr.ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		} else if s := err.Error(); strings.Contains(s, "secret") || strings.Contains(s, "500") || strings.Contains(s, "127.0.0.1") {
			t.Errorf("%s: the error tells too much: %s", what, s)
		}
	}
	for _, url := range []string{"", "workdocs.platrium.org", "file:///etc/passwd", "ftp://workdocs", "http://", "http://u:p@workdocs", o.URL + "?a=b", o.URL + "#a"} {
		refused(url, url)
	}
	refused("nobody there", gone.URL)
	refused("redirects forever", loop.URL)
	if loops > 5 {
		t.Errorf("followed %d redirects", loops)
	}
	for what, answer := range map[string]string{
		"an error":    "",
		"a page":      "<html><body>secret-of-the-inside</body></html>",
		"no files":    "<wopi-discovery></wopi-discovery>",
		"too much":    discoveryAnswer[:len(discoveryAnswer)-20] + strings.Repeat(" ", maxDiscovery),
		"no document": "secret-of-the-inside",
	} {
		o.answer = answer
		refused(what, o.URL)
	}
	if apps, _ := e.Apps(context.Background(), p.TenantID); len(apps) != 0 {
		t.Errorf("kept %d apps", len(apps))
	}
}

func TestWithoutConduitNothingOpens(t *testing.T) {
	e, o := newEnv(t), newWOPIServer(t)
	ctx := t.Context()
	p, drive := e.person(t, "acme")
	file := e.file(t, p, drive, "a.docx")
	if _, err := e.CreateApp(ctx, p.TenantID, AppInput{Protocol: WOPI, Name: "WorkDocs", URL: o.URL}); err != nil {
		t.Fatal(err)
	}
	w := New(Config{}, safehttp.Config{PrivateNetworks: []string{"127.0.0.1"}}, e.db, e.files, e.tokens)
	if c, err := w.Choose(ctx, p.TenantID, "a.docx", writer); w.Ready() || c != nil || err != nil {
		t.Errorf("chose %+v, %v", c, err)
	}
	if _, err := w.Open(ctx, p, file, ""); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("opened: %v", err)
	}
}

func TestLinkFor(t *testing.T) {
	e := newEnv(t)
	const source = "WOPISrc=http%3A%2F%2Fconduit%3A3100%2Fwopi%2Ffiles%2Ff_1"
	for link, want := range map[string]string{
		"https://o/e":                          "https://o/e?" + source,
		"https://o/e?":                         "https://o/e?" + source,
		"https://o/e?a=b":                      "https://o/e?a=b&" + source,
		"https://o/e?a=b&<ui=UI_LLCC&><x=NEW>": "https://o/e?a=b&" + source,
		"https://o/e?<wopisrc=WOPI_SOURCE&>":   "https://o/e?wopisrc=" + strings.TrimPrefix(source, "WOPISrc=") + "&",
	} {
		if got := e.linkFor(link, "f_1"); got != want {
			t.Errorf("%s\n got %s\nwant %s", link, got, want)
		}
	}
}
