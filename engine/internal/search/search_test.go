package search_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/authz"
	"platrium/internal/authz/sqlauthz"
	"platrium/internal/fsops"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/kvstore"
	"platrium/internal/search"
)

type env struct {
	t      *testing.T
	db     *db.DB
	az     *sqlauthz.Authorizer
	fs     *fsops.FSOps
	search *search.Search
	clock  time.Time
}

// user is somebody with their own drive.
type user struct {
	authz.Principal
	drive string
}

func newEnv(t *testing.T) *env {
	d := dbtest.New(t)
	kv, err := kvstore.NewInMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kv.Close() })
	az := sqlauthz.New(d)
	fs := fsops.NewFSOps(d, fsops.NewManifestStore(kv), az)
	return &env{t: t, db: d, az: az, fs: fs, search: search.New(d, fs, az), clock: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (e *env) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) tenant(alias string) (tenantID, idpID string) {
	ctx := e.t.Context()
	tn, err := e.db.Tenant.Create().SetAlias(alias).SetName(alias).Save(ctx)
	e.must(err)
	idp, err := e.db.IdpProvider.Create().SetTenantID(tn.ID).SetType("LOCAL").SetName("local").Save(ctx)
	e.must(err)
	return tn.ID, idp.ID
}

func (e *env) user(tenantID, idpID, name string) user {
	ctx := e.t.Context()
	u, err := e.db.User.Create().SetTenantID(tenantID).SetIdpID(idpID).SetExternalID(name).
		SetEmail(name + "@x.com").SetDisplayName(name).Save(ctx)
	e.must(err)
	return user{authz.Principal{TenantID: tenantID, UserID: u.ID}, e.drive(tenantID, u.ID, "My Drive")}
}

func (e *env) drive(tenantID, ownerID, name string) string {
	kind := fsops.DriveTypePrivate
	if ownerID == "" {
		kind = fsops.DriveTypeShared
	}
	d, err := e.fs.CreateDrive(e.t.Context(), fsops.CreateDriveParams{TenantID: tenantID, OwnerID: ownerID, Name: name, Type: kind})
	e.must(err)
	return d.ID
}

// add makes an item whose ID is its name. Each is a minute newer than the one before. A
// name that ends in "/" is a folder's.
func (e *env) add(tenantID, driveID, parentID, name string, mime ...string) string {
	e.t.Helper()
	e.clock = e.clock.Add(time.Minute)
	e.must(e.db.ChangeDrive(e.t.Context(), driveID, func(ctx context.Context, tx *ent.Tx) error {
		c := tx.DriveItem.Create().SetID(name).SetTenantID(tenantID).SetDriveID(driveID).SetParentID(parentID).SetUpdatedAt(e.clock)
		if folder, ok := strings.CutSuffix(name, "/"); ok {
			return c.SetKind("FOLDER").SetName(folder).Exec(ctx)
		}
		return c.SetKind("FILE").SetName(name).SetSize(1).SetMimeType(append(mime, "text/plain")[0]).SetCurrentVersionID("v").Exec(ctx)
	}))
	return name
}

func (e *env) grant(itemID string, who user, expires ...time.Time) {
	e.t.Helper()
	it, err := e.db.DriveItem.Get(e.t.Context(), itemID)
	e.must(err)
	e.must(e.db.ChangeDrive(e.t.Context(), it.DriveID, func(ctx context.Context, tx *ent.Tx) error {
		c := tx.Grant.Create().SetTenantID(it.TenantID).SetDriveID(it.DriveID).SetResourceID(itemID).
			SetSubjectType("USER").SetSubjectID(who.UserID).SetCaps(int64(authz.CapView | authz.CapList))
		if len(expires) > 0 {
			c.SetExpiresAt(expires[0].UTC())
		}
		return c.Exec(ctx)
	}))
}

// find goes through every page and returns the IDs of the hits.
func (e *env) find(who user, q search.Query, page int) []string {
	e.t.Helper()
	ids := []string{}
	q.Limit = page
	for {
		res, err := e.search.Search(e.t.Context(), who.Principal, q)
		e.must(err)
		for _, h := range res.Hits {
			ids = append(ids, h.Item.ID)
			q.After = h.Cursor
		}
		if !res.HasMore {
			return ids
		}
		if len(res.Hits) != page {
			e.t.Fatalf("a page of %d has %d hits", page, len(res.Hits))
		}
	}
}

func (e *env) expect(who user, q search.Query, want ...string) {
	e.t.Helper()
	for _, page := range []int{1, 2, 50} {
		if got := e.find(who, q, page); !slices.Equal(got, want) {
			e.t.Errorf("%+v, %d at a time:\n got %q\nwant %q", q, page, got, want)
		}
	}
}

func TestMatchingNames(t *testing.T) {
	e := newEnv(t)
	tn, idp := e.tenant("acme")
	a := e.user(tn, idp, "alice")
	for _, name := range []string{"Résumé.pdf", "Budget_2025.xlsx", "budget 2024 final.xlsx", "100% sure.txt", "1000 sure.txt",
		"Straße.png", "한국어 문서.txt", "a!b_c.txt", "aXbXc.txt", `say "hello" now.txt`, "it's data.txt", "ビル.txt", "report-final-v2.doc"} {
		e.add(tn, a.drive, a.drive, name)
	}
	for text, want := range map[string][]string{
		"resume":            {"Résumé.pdf"},
		"RÉSUMÉ":            {"Résumé.pdf"},
		"sum":               {"Résumé.pdf"},
		"budget":            {"budget 2024 final.xlsx", "Budget_2025.xlsx"},
		"2025 budget":       {"Budget_2025.xlsx"},
		"bud 20 24":         {"budget 2024 final.xlsx"},
		"budget 2026":       {},
		"100%":              {"100% sure.txt"},
		"b_c":               {"a!b_c.txt"},
		"!b_":               {"a!b_c.txt"},
		"strasse":           {"Straße.png"},
		"한국어":               {"한국어 문서.txt"},
		`"hello"`:           {`say "hello" now.txt`},
		`"hello" say`:       {`say "hello" now.txt`},
		"data":              {"it's data.txt"},
		"it's":              {"it's data.txt"},
		"-final-":           {"report-final-v2.doc"},
		"-v2":               {"report-final-v2.doc"},
		"...":               {},
		"  \x00 budget 25 ": {"Budget_2025.xlsx"},
		"My Drive":          {},
		"' OR 1=1 --":       {},
		"":                  {},
	} {
		e.expect(a, search.Query{Text: text}, want...)
	}
}

func TestRenamedAndDeleted(t *testing.T) {
	e := newEnv(t)
	tn, idp := e.tenant("acme")
	a := e.user(tn, idp, "alice")
	e.add(tn, a.drive, a.drive, "draft.txt")
	if _, err := e.fs.RenameItem(t.Context(), a.Principal, "draft.txt", "Übersicht.txt"); err != nil {
		t.Fatal(err)
	}
	e.expect(a, search.Query{Text: "draft"})
	e.expect(a, search.Query{Text: "ubersicht"}, "draft.txt")
	e.must(e.db.ChangeDrive(t.Context(), a.drive, func(ctx context.Context, tx *ent.Tx) error {
		return tx.DriveItem.DeleteOneID("draft.txt").Exec(ctx)
	}))
	e.expect(a, search.Query{Text: "ubersicht"})
}

func TestOrder(t *testing.T) {
	e := newEnv(t)
	tn, idp := e.tenant("acme")
	a := e.user(tn, idp, "alice")
	team := e.drive(tn, "", "Team")
	e.grant(team, a)

	plans := e.add(tn, a.drive, a.drive, "plans/")
	deep := e.add(tn, a.drive, plans, "2025/")
	e.add(tn, a.drive, a.drive, "budgets old.txt")
	e.add(tn, a.drive, a.drive, "my budget.txt")
	e.add(tn, a.drive, a.drive, "lowbudget.txt")
	e.add(tn, a.drive, a.drive, "budget new.txt")
	e.add(tn, a.drive, deep, "deep budget.txt")
	e.add(tn, a.drive, plans, "nobudget.txt")
	e.add(tn, a.drive, plans, "budget plan.txt")
	e.add(tn, team, team, "Budget.xlsx")
	e.add(tn, team, team, "budget.old.xlsx")
	e.add(tn, team, team, "team budget.xlsx")

	exact := "Budget.xlsx"
	inPlans := []string{"budget plan.txt", "deep budget.txt", "nobudget.txt"}
	inAlice := []string{"budget new.txt", "budgets old.txt", "my budget.txt", "lowbudget.txt"}
	inTeam := []string{"budget.old.xlsx", "team budget.xlsx"}

	e.expect(a, search.Query{Text: "budget", FolderID: plans}, slices.Concat([]string{exact}, inPlans, inAlice, inTeam)...)
	e.expect(a, search.Query{Text: "budget", FolderID: deep}, slices.Concat([]string{exact, "deep budget.txt"},
		[]string{"budget plan.txt", "budget new.txt", "budgets old.txt", "my budget.txt", "nobudget.txt", "lowbudget.txt"}, inTeam)...)
	e.expect(a, search.Query{Text: "budget", FolderID: a.drive}, slices.Concat([]string{exact},
		[]string{"budget plan.txt", "budget new.txt", "budgets old.txt", "deep budget.txt", "my budget.txt", "nobudget.txt", "lowbudget.txt"}, inTeam)...)
	e.expect(a, search.Query{Text: "budget", FolderID: team}, slices.Concat([]string{exact}, inTeam,
		[]string{"budget plan.txt", "budget new.txt", "budgets old.txt", "deep budget.txt", "my budget.txt", "nobudget.txt", "lowbudget.txt"})...)
	// Without a current folder, or one that isn't there, the rest is one group.
	everything := []string{exact, "budget.old.xlsx", "budget plan.txt", "budget new.txt", "budgets old.txt",
		"team budget.xlsx", "deep budget.txt", "my budget.txt", "nobudget.txt", "lowbudget.txt"}
	e.expect(a, search.Query{Text: "budget"}, everything...)
	e.expect(a, search.Query{Text: "budget", FolderID: "gone"}, everything...)

	// Where they are.
	res, err := e.search.Search(t.Context(), a.Principal, search.Query{Text: "deep budget", Limit: 5})
	e.must(err)
	if h := res.Hits[0]; len(h.Location) != 3 || h.Location[0].ID != a.drive || h.Location[1].ID != plans || h.Location[2].ID != deep || !slices.Equal(h.Matched, []search.Match{search.InName}) {
		t.Errorf("hit = %+v", h)
	}
}

// More matches in the drive than are sorted into folders.
func TestManyMatches(t *testing.T) {
	e := newEnv(t)
	tn, idp := e.tenant("acme")
	a := e.user(tn, idp, "alice")
	folder := e.add(tn, a.drive, a.drive, "folder/")
	sub := e.add(tn, a.drive, folder, "sub/")
	want := map[string]bool{}
	e.must(e.db.ChangeDrive(t.Context(), a.drive, func(ctx context.Context, tx *ent.Tx) error {
		for i := range 1400 {
			id := fmt.Sprintf("note %04d", i)
			want[id] = true
			err := tx.DriveItem.Create().SetID(id).SetTenantID(tn).SetDriveID(a.drive).SetParentID([]string{a.drive, folder, sub}[i%3]).
				SetKind("FOLDER").SetName(id).SetUpdatedAt(e.clock.Add(-time.Duration(i/2) * time.Second)).Exec(ctx)
			if err != nil {
				return err
			}
		}
		return nil
	}))
	for _, from := range []string{"", folder, a.drive} {
		got := e.find(a, search.Query{Text: "note", FolderID: from}, 73)
		seen := map[string]bool{}
		for i, id := range got {
			if seen[id] || !want[id] {
				t.Fatalf("%q at %d is wrong", id, i)
			}
			seen[id] = true
			var n int
			fmt.Sscanf(id, "note %d", &n)
			if from == folder && i < 466 && n%3 == 0 {
				t.Fatalf("%q at %d isn't in the folder", id, i)
			}
		}
		if len(got) != len(want) {
			t.Errorf("from %q: %d of %d", from, len(got), len(want))
		}
	}
}

func TestWhoFindsWhat(t *testing.T) {
	t.Run("little is shared", testWhoFindsWhat)
	t.Run("much is shared", func(t *testing.T) {
		search.SetMaxWalk(t, 0)
		testWhoFindsWhat(t)
	})
	t.Run("both", func(t *testing.T) {
		search.SetMaxWalk(t, 3)
		testWhoFindsWhat(t)
	})
}

func testWhoFindsWhat(t *testing.T) {
	e := newEnv(t)
	tn, idp := e.tenant("acme")
	a, b, c := e.user(tn, idp, "alice"), e.user(tn, idp, "bob"), e.user(tn, idp, "carol")
	tn2, idp2 := e.tenant("other")
	stranger := e.user(tn2, idp2, "eve")
	e.add(tn2, stranger.drive, stranger.drive, "secret other.txt")

	top := e.add(tn, a.drive, a.drive, "secret top/")
	shared := e.add(tn, a.drive, top, "secret shared/")
	inner := e.add(tn, a.drive, shared, "secret inner/")
	e.add(tn, a.drive, inner, "secret file.txt")
	restricted := e.add(tn, a.drive, shared, "secret restricted/")
	e.add(tn, a.drive, restricted, "secret hidden.txt")
	trashed := e.add(tn, a.drive, shared, "secret trash/")
	e.add(tn, a.drive, trashed, "secret trashed.txt")
	e.add(tn, a.drive, top, "secret public.txt")
	e.must(e.db.ChangeDrive(t.Context(), a.drive, func(ctx context.Context, tx *ent.Tx) error {
		if err := tx.DriveItem.UpdateOneID(restricted).SetInheritPerms(false).SetUpdatedAt(e.clock).Exec(ctx); err != nil {
			return err
		}
		if err := tx.DriveItem.UpdateOneID(trashed).SetTrashedAt(e.clock).SetUpdatedAt(e.clock).Exec(ctx); err != nil {
			return err
		}
		return tx.Grant.Create().SetTenantID(tn).SetDriveID(a.drive).SetResourceID("secret public.txt").
			SetSubjectType("TENANT").SetSubjectID(tn).SetCaps(int64(authz.CapView | authz.CapList)).Exec(ctx)
	}))
	e.grant(shared, b)
	e.grant(inner, b) // twice, but found once
	e.grant(shared, c, time.Now().Add(-time.Hour))
	e.grant("secret hidden.txt", c)

	d := e.user(tn, idp, "dan")
	e.add(tn, d.drive, d.drive, "secret little.txt")
	e.grant("secret little.txt", b)

	q := search.Query{Text: "secret"}
	e.expect(a, q, "secret public.txt", "secret restricted/", "secret hidden.txt", "secret file.txt", "secret inner/", "secret shared/", "secret top/")
	e.expect(b, q, "secret little.txt", "secret file.txt", "secret inner/", "secret shared/")
	e.expect(c, q, "secret hidden.txt")
	e.expect(stranger, q, "secret other.txt")
	if _, err := e.search.Search(t.Context(), authz.Anonymous(), search.Query{Text: "secret", Limit: 5}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("nobody: %v", err)
	}

	// Bob isn't told about the folder above the one he was given.
	res, err := e.search.Search(t.Context(), b.Principal, search.Query{Text: "secret file", Limit: 5})
	e.must(err)
	if loc := res.Hits[0].Location; len(loc) != 2 || loc[0].ID != shared || loc[1].ID != inner {
		t.Errorf("location = %+v", loc)
	}
	// The current folder can be a shared one, or in the drive of somebody else.
	e.expect(b, search.Query{Text: "secret", FolderID: inner}, "secret file.txt", "secret inner/", "secret shared/", "secret little.txt")
	e.expect(b, search.Query{Text: "secret", FolderID: top}, "secret little.txt", "secret file.txt", "secret inner/", "secret shared/")
}

func TestShortWords(t *testing.T) {
	e := newEnv(t)
	tn, idp := e.tenant("acme")
	a := e.user(tn, idp, "alice")
	team := e.drive(tn, "", "Team")
	e.grant(team, a)
	e.add(tn, a.drive, a.drive, "cv.pdf")
	e.add(tn, a.drive, a.drive, "my cv.pdf")
	e.add(tn, team, team, "cvs.pdf")
	e.add(tn, team, team, "old cv.pdf")

	narrowed := func(q search.Query, want search.Narrowing) {
		t.Helper()
		q.Limit = 5
		if res, err := e.search.Search(t.Context(), a.Principal, q); err != nil || res.Narrowed != want {
			t.Errorf("%+v: %+v, %v", q, res, err)
		}
	}
	typing := search.Query{Text: "cv", Typing: true}
	e.expect(a, typing, "cv.pdf", "cvs.pdf")
	narrowed(typing, search.NameStart)

	entered := search.Query{Text: "CV"}
	e.expect(a, entered, "cv.pdf", "my cv.pdf")
	narrowed(entered, search.CurrentDrive)
	entered.FolderID = team
	e.expect(a, entered, "cvs.pdf", "old cv.pdf")
	entered.Filter.DriveID = a.drive
	e.expect(a, entered, "cv.pdf", "my cv.pdf")
	narrowed(entered, search.NotNarrowed)

	// One long word is enough to look everywhere.
	e.expect(a, search.Query{Text: "cv pdf", Typing: true}, "old cv.pdf", "cvs.pdf", "my cv.pdf", "cv.pdf")
}

func TestFilters(t *testing.T) {
	e := newEnv(t)
	tn, idp := e.tenant("acme")
	a, b := e.user(tn, idp, "alice"), e.user(tn, idp, "bob")
	team := e.drive(tn, "", "Team")
	e.grant(team, a)
	e.add(tn, a.drive, a.drive, "x photos/")
	e.add(tn, a.drive, a.drive, "x cat.bin", "image/png")
	e.add(tn, a.drive, a.drive, "x dog.JPG", "application/octet-stream")
	from := e.clock
	e.add(tn, a.drive, a.drive, "x fake.jpg", "application/zip")
	e.add(tn, team, team, "x plan.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document")
	before := e.clock
	e.add(tn, b.drive, b.drive, "x sheet.csv", "text/csv; charset=utf-8")
	e.grant("x sheet.csv", a)

	f := func(f search.Filter) search.Query { return search.Query{Filter: f} }
	e.expect(a, f(search.Filter{Types: []search.Type{search.Image}}), "x dog.JPG", "x cat.bin")
	e.expect(a, f(search.Filter{Types: []search.Type{search.Folder, search.Document}}), "x plan.docx", "x photos/")
	e.expect(a, f(search.Filter{Types: []search.Type{search.Spreadsheet}}), "x sheet.csv")
	for _, typ := range []search.Type{search.Presentation, search.PDF, search.Video, search.Audio} {
		e.expect(a, f(search.Filter{Types: []search.Type{typ}}))
	}
	e.expect(a, f(search.Filter{ModifiedFrom: from, ModifiedBefore: before}), "x fake.jpg", "x dog.JPG")
	e.expect(a, f(search.Filter{Place: search.MyDrive}), "x fake.jpg", "x dog.JPG", "x cat.bin", "x photos/")
	e.expect(a, f(search.Filter{Place: search.SharedWithMe}), "x sheet.csv")
	e.expect(a, f(search.Filter{DriveID: team}), "x plan.docx")
	e.expect(b, f(search.Filter{DriveID: team}))
	e.expect(a, f(search.Filter{OwnerID: b.UserID}), "x sheet.csv")
	e.expect(a, f(search.Filter{OwnerID: a.UserID, Types: []search.Type{search.Folder}}), "x photos/")
	e.expect(a, search.Query{Text: "cat", Filter: search.Filter{Types: []search.Type{search.Image}}}, "x cat.bin")
	e.expect(a, search.Query{Text: "dog", Filter: search.Filter{Types: []search.Type{search.Folder}}})
	e.expect(a, search.Query{Filter: search.Filter{Types: []search.Type{search.Image}}, FolderID: a.drive}, "x dog.JPG", "x cat.bin")

	res, err := e.search.Search(t.Context(), a.Principal, search.Query{Filter: search.Filter{DriveID: team}, Limit: 1})
	if err != nil || len(res.Hits[0].Matched) != 0 {
		t.Errorf("nothing was matched without words: %+v, %v", res, err)
	}
	if _, err := e.search.Search(t.Context(), a.Principal, search.Query{Text: "cat", After: "x", Limit: 1}); !errors.Is(err, apperr.ErrInvalid) {
		t.Errorf("bad cursor: %v", err)
	}
}
