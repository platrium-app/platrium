package fsops_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/fstransfer"
)

// buildTree uploads
//
//	Photos/a.jpg
//	Photos/Trip/b.jpg
//	Photos/Trip/Deep/c.jpg
//	Photos/Empty/
//	readme.txt
//
// into the drive and returns the IDs of Photos and readme.txt.
func (e *env) buildTree(t *testing.T, w world) (photos, readme string) {
	t.Helper()
	plan := e.plan(t, w.p,
		folder("photos", w.drive.ID, "Photos"),
		under(folder("trip", "", "Trip"), "photos"),
		under(folder("deep", "", "Deep"), "trip"),
		under(folder("empty", "", "Empty"), "photos"),
		under(file("a", "", "a.jpg", 1), "photos"),
		under(file("b", "", "b.jpg", 2), "trip"),
		under(file("c", "", "c.jpg", 1), "deep"),
		file("readme", w.drive.ID, "readme.txt", 1),
	)
	for _, r := range e.commitAll(t, w.p, plan, 3000) {
		if r.Err != nil {
			t.Fatalf("building the tree: %v", r.Err)
		}
	}
	return plan[0].ID, plan[7].ID
}

// listAll follows the cursor to the end.
func (e *env) listAll(t *testing.T, p authz.Principal, sel []fstransfer.DownloadSelection, limit int) (entries []fstransfer.DownloadEntry, skipped, pages int) {
	t.Helper()
	cursor := ""
	for {
		page, err := e.tr.ListForDownload(context.Background(), p, sel, cursor, limit)
		if err != nil {
			t.Fatalf("page %d: %v", pages+1, err)
		}
		pages++
		entries = append(entries, page.Entries...)
		skipped += page.Skipped
		if page.NextCursor == "" {
			return entries, skipped, pages
		}
		cursor = page.NextCursor
		if pages > 1000 {
			t.Fatal("the listing never ends")
		}
	}
}

func paths(entries []fstransfer.DownloadEntry, kind fstransfer.EntryKind) []string {
	var out []string
	for _, en := range entries {
		if en.Kind == kind {
			out = append(out, en.Path)
		}
	}
	slices.Sort(out)
	return out
}

func TestListingAFolderTree(t *testing.T) {
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	photos, readme := e.buildTree(t, w)

	entries, skipped, _ := e.listAll(t, w.p, []fstransfer.DownloadSelection{{ID: photos}, {ID: readme}}, 0)
	wantFiles := []string{"Photos/Trip/Deep/c.jpg", "Photos/Trip/b.jpg", "Photos/a.jpg", "readme.txt"}
	wantFolders := []string{"Photos", "Photos/Empty", "Photos/Trip", "Photos/Trip/Deep"}
	slices.Sort(wantFiles)
	if got := paths(entries, fstransfer.EntryFile); !slices.Equal(got, wantFiles) {
		t.Errorf("files: %v", got)
	}
	if got := paths(entries, fstransfer.EntryFolder); !slices.Equal(got, wantFolders) {
		t.Errorf("folders (empty ones included): %v", got)
	}
	if skipped != 0 {
		t.Errorf("skipped %d", skipped)
	}
	for _, en := range entries {
		if en.Kind == fstransfer.EntryFile && (en.File == nil || en.File.VersionID == "" || en.File.Manifest.Chunks() == 0 || en.File.Name == "") {
			t.Errorf("a file entry must carry what a ticket needs: %+v", en)
		}
	}
}

// Every page boundary, from one entry per page up, must yield each entry exactly once.
func TestListingPagesCoverEverythingOnce(t *testing.T) {
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	photos, readme := e.buildTree(t, w)
	sel := []fstransfer.DownloadSelection{{ID: photos}, {ID: readme}}
	all, _, _ := e.listAll(t, w.p, sel, 0)

	for _, limit := range []int{1, 2, 3, 5, 7, 100} {
		got, _, pages := e.listAll(t, w.p, sel, limit)
		var a, b []string
		for _, en := range all {
			a = append(a, string(en.Kind)+" "+en.Path)
		}
		for _, en := range got {
			b = append(b, string(en.Kind)+" "+en.Path)
		}
		slices.Sort(a)
		slices.Sort(b)
		if !slices.Equal(a, b) {
			t.Errorf("limit %d (%d pages): got %v, want %v", limit, pages, b, a)
		}
		if limit == 1 && pages < len(all) {
			t.Errorf("limit 1 must take at least one page per entry: %d pages for %d entries", pages, len(all))
		}
	}
}

func TestListingRejectsBadInput(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	photos, _ := e.buildTree(t, w)

	for name, cursor := range map[string]string{"garbage": "%%%", "not json": "aGVsbG8", "empty stack": "eyJzIjpbXX0"} {
		if _, err := e.tr.ListForDownload(ctx, w.p, []fstransfer.DownloadSelection{{ID: photos}}, cursor, 10); !errors.Is(err, fsops.ErrInvalid) {
			t.Errorf("cursor %s: %v", name, err)
		}
	}
	if _, err := e.tr.ListForDownload(ctx, w.p, nil, "", 10); !errors.Is(err, fsops.ErrInvalid) {
		t.Errorf("no selection: %v", err)
	}
	if _, err := e.tr.ListForDownload(ctx, w.p, []fstransfer.DownloadSelection{{ID: "nope"}}, "", 10); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("a missing item: %v", err)
	}
	// The same item twice is listed once.
	got, _, _ := e.listAll(t, w.p, []fstransfer.DownloadSelection{{ID: photos}, {ID: photos}}, 0)
	if n := len(paths(got, fstransfer.EntryFolder)); n != 4 {
		t.Errorf("a duplicated selection listed %d folders", n)
	}
}

func TestListingPinsAVersionAndKeepsNames(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	a := e.folder(t, w, w.drive.ID, "A")
	b := e.folder(t, w, w.drive.ID, "B")
	one := e.file(t, w, a.ID, "same.txt", hashA)
	two := e.file(t, w, b.ID, "same.txt", hashB)
	v1, _ := e.fs.ListFileVersions(ctx, w.p, one)
	e.commit(t, w, one, v1[0].ID, "", 70, 3)

	// Names are reported as they are; whoever writes the files out makes them distinct.
	entries, _, _ := e.listAll(t, w.p, []fstransfer.DownloadSelection{{ID: one}, {ID: two}}, 0)
	if got := paths(entries, fstransfer.EntryFile); !slices.Equal(got, []string{"same.txt", "same.txt"}) {
		t.Errorf("names: %v", got)
	}
	// Without a version, the current one; with one, exactly that.
	if cur := entries[0].File; cur.Version != 2 || cur.Size != sizeFor(3) {
		t.Errorf("current version: %+v", cur)
	}
	old, _, _ := e.listAll(t, w.p, []fstransfer.DownloadSelection{{ID: one, VersionID: v1[0].ID}}, 0)
	if len(old) != 1 || old[0].File.Version != 1 || old[0].File.Size != sizeFor(1) {
		t.Errorf("pinned version: %+v", old)
	}
	// A version of some other file is refused rather than served.
	other, _, _ := e.listAll(t, w.p, []fstransfer.DownloadSelection{{ID: one}, {ID: two, VersionID: v1[0].ID}}, 0)
	if len(other) != 1 {
		t.Errorf("another file's version must be skipped: %+v", other)
	}
}

func TestListingRespectsPermissions(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	s := newScene(t, e)
	// docs holds a.txt and sub/. Bob may view and list, but not download, from docs.
	e.shareOpts(t, s.w, s.docs, s.bob, authz.RoleViewer, true)
	e.file(t, s.w, s.sub, "inner.txt", hashB)

	entries, skipped, _ := e.listAll(t, s.bob, []fstransfer.DownloadSelection{{ID: s.docs}}, 0)
	if got := paths(entries, fstransfer.EntryFile); len(got) != 0 {
		t.Errorf("a no-download viewer was offered files: %v", got)
	}
	if skipped != 2 { // a.txt and inner.txt are visible but not downloadable
		t.Errorf("skipped = %d, want 2", skipped)
	}
	if got := paths(entries, fstransfer.EntryFolder); !slices.Equal(got, []string{"docs", "docs/sub"}) {
		t.Errorf("folders: %v", got)
	}

	// A full viewer gets everything.
	e.share(t, s.w, s.docs, s.carol, authz.RoleViewer)
	all, skipped, _ := e.listAll(t, s.carol, []fstransfer.DownloadSelection{{ID: s.docs}}, 0)
	if got := paths(all, fstransfer.EntryFile); !slices.Equal(got, []string{"docs/a.txt", "docs/sub/inner.txt"}) || skipped != 0 {
		t.Errorf("viewer: %v skipped %d", got, skipped)
	}

	// Somebody with no access gets what an absent item gets.
	if _, err := e.tr.ListForDownload(ctx, s.bob, []fstransfer.DownloadSelection{{ID: s.prv}}, "", 10); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("a folder with no access: %v", err)
	}
	// Access removed between pages takes effect on the next page.
	page, err := e.tr.ListForDownload(ctx, s.carol, []fstransfer.DownloadSelection{{ID: s.docs}}, "", 1)
	if err != nil || page.NextCursor == "" {
		t.Fatalf("first page: %+v %v", page, err)
	}
	if _, err := e.db.Grant.Delete().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if next, err := e.tr.ListForDownload(ctx, s.carol, []fstransfer.DownloadSelection{{ID: s.docs}}, page.NextCursor, 100); err == nil && len(next.Entries) != 0 {
		t.Errorf("a cursor must not outlive access: %+v", next)
	}
}

func TestListingAnonymous(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	photos, readme := e.buildTree(t, w)
	anon := authz.Anonymous()

	if _, err := e.tr.ListForDownload(ctx, anon, []fstransfer.DownloadSelection{{ID: photos}}, "", 10); !errors.Is(err, fsops.ErrForbidden) && !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("an anonymous folder listing: %v", err)
	}
	if _, err := e.tr.ListForDownload(ctx, anon, []fstransfer.DownloadSelection{{ID: readme}, {ID: photos}}, "", 10); !errors.Is(err, fsops.ErrForbidden) {
		t.Errorf("more than one item: %v", err)
	}
	if _, err := e.tr.ListForDownload(ctx, anon, []fstransfer.DownloadSelection{{ID: readme}}, "", 10); !errors.Is(err, fsops.ErrNotFound) && !errors.Is(err, fsops.ErrForbidden) {
		t.Errorf("a private file: %v", err)
	}
}

// Listing must cost statements per page, not per file.
func TestListingStatementCount(t *testing.T) {
	e, count := newCountingEnv(t)
	w := e.newWorld(t, "acme")

	measure := func(n int) int {
		dir := e.folder(t, w, w.drive.ID, fmt.Sprintf("many%d", n))
		entries := make([]fstransfer.PlanEntry, n)
		for i := range entries {
			entries[i] = file(fmt.Sprintf("f%d", i), dir.ID, fmt.Sprintf("f%d.txt", i), 1)
		}
		e.commitAll(t, w.p, e.plan(t, w.p, entries...), n*10)
		count.Reset()
		page, err := e.tr.ListForDownload(context.Background(), w.p, []fstransfer.DownloadSelection{{ID: dir.ID}}, "", fstransfer.MaxListLimit)
		if err != nil || len(page.Entries) != n+1 {
			t.Fatalf("n=%d: %d entries, %v", n, len(page.Entries), err)
		}
		return count.Statements()
	}
	small, big := measure(5), measure(400)
	t.Logf("listing 5 files: %d statements; 400 files: %d", small, big)
	if big != small {
		t.Errorf("listing 400 files took %d statements, 5 took %d", big, small)
	}
}
