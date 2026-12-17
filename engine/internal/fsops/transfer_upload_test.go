package fsops_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/fstransfer"
	"platrium/internal/fstransfer/transfertest"
	"platrium/internal/infra/db/ent/driveitem"
)

func file(ref, parent, name string, chunks int) fstransfer.PlanEntry {
	return fstransfer.PlanEntry{Ref: ref, Kind: fstransfer.EntryFile, ParentID: parent, Name: name, Size: sizeFor(chunks), MimeType: "text/plain"}
}
func folder(ref, parent, name string) fstransfer.PlanEntry {
	return fstransfer.PlanEntry{Ref: ref, Kind: fstransfer.EntryFolder, ParentID: parent, Name: name}
}
func under(e fstransfer.PlanEntry, parentRef string) fstransfer.PlanEntry {
	e.ParentID, e.ParentRef = "", parentRef
	return e
}

func (e *env) plan(t *testing.T, p authz.Principal, entries ...fstransfer.PlanEntry) []*fstransfer.PlannedEntry {
	t.Helper()
	out, err := e.tr.PlanUploads(context.Background(), fstransfer.PlanParams{Actor: p, Entries: entries})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	return out
}

// commitAll commits every planned file that has an upload to do, each with
// the chunks its size calls for, offset by seed.
func (e *env) commitAll(t *testing.T, p authz.Principal, plan []*fstransfer.PlannedEntry, seed int) []*fstransfer.CommitResult {
	t.Helper()
	var commits []fstransfer.UploadCommit
	for i, pe := range plan {
		if pe.Claims == nil {
			continue
		}
		n := int((pe.Claims.Size + fsops.ChunkSize - 1) / fsops.ChunkSize)
		hs := make([]string, n)
		for k := range hs {
			hs[k] = hashN(seed + i*100 + k)
		}
		commits = append(commits, fstransfer.UploadCommit{Claims: *pe.Claims, HexHashes: hs})
	}
	res, err := e.tr.CommitUploads(context.Background(), p, commits)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	return res
}

func (e *env) children(t *testing.T, w world, parentID string) map[string]string {
	t.Helper()
	items, err := e.db.DriveItem.Query().Where(driveitem.ParentID(parentID)).All(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, it := range items {
		out[it.Name] = string(it.Kind)
	}
	return out
}

func TestPlanThenCommitFiles(t *testing.T) {
	e := newEnv(t)
	w := e.newWorld(t, "acme")

	plan := e.plan(t, w.p, file("a", w.drive.ID, "a.txt", 1), file("b", w.drive.ID, "b.txt", 6), file("empty", w.drive.ID, "empty.txt", 0))
	for _, pe := range plan {
		if pe.Err != nil || pe.Claims == nil || pe.Claims.Action != fstransfer.ActionCreate || pe.Claims.VersionID == "" || pe.ID != pe.Claims.FileID {
			t.Fatalf("plan entry %s: %+v", pe.Ref, pe)
		}
	}
	// Planning writes nothing visible for files.
	if got := e.children(t, w, w.drive.ID); len(got) != 0 {
		t.Fatalf("planned files must not exist yet: %v", got)
	}

	res := e.commitAll(t, w.p, plan, 0)
	for i, r := range res {
		if r.Err != nil || r.Version != 1 || r.Replayed || r.FileID != plan[i].ID || r.ParentID != w.drive.ID {
			t.Fatalf("commit %s: %+v", r.Ref, r)
		}
	}
	got := e.children(t, w, w.drive.ID)
	if len(got) != 3 || got["a.txt"] != "FILE" || got["empty.txt"] != "FILE" {
		t.Fatalf("children: %v", got)
	}
	f, err := e.fs.GetFile(context.Background(), w.p, plan[1].ID)
	if err != nil || f.Size != sizeFor(6) || f.Manifest.Chunks() != 6 || f.Name != "b.txt" {
		t.Fatalf("big file: %+v, %v", f, err)
	}
	if empty, _ := e.fs.GetFile(context.Background(), w.p, plan[2].ID); empty.Size != 0 || empty.Manifest.Chunks() != 0 {
		t.Errorf("an empty file has no chunks: %+v", empty)
	}
}

func TestPlanBuildsAFolderTree(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")

	entries := []fstransfer.PlanEntry{
		folder("photos", w.drive.ID, "photos"),
		under(folder("trip", "", "trip"), "photos"),
		under(folder("empty", "", "empty"), "photos"),
		under(file("f1", "", "beach.jpg", 1), "trip"),
		under(file("f2", "", "cover.jpg", 1), "photos"),
	}
	plan := e.plan(t, w.p, entries...)
	for _, pe := range plan {
		if pe.Err != nil {
			t.Fatalf("%s: %v", pe.Ref, pe.Err)
		}
	}
	photos, trip, empty := plan[0], plan[1], plan[2]
	if trip.ID == "" || photos.ID == trip.ID {
		t.Fatalf("folder plan: %+v %+v", photos, trip)
	}
	if plan[3].Claims.ParentID != trip.ID || plan[4].Claims.ParentID != photos.ID {
		t.Errorf("files must land in the planned folders: %+v %+v", plan[3].Claims, plan[4].Claims)
	}

	// Folders exist as soon as they are planned, including empty ones, with the right nesting.
	if got := e.children(t, w, w.drive.ID); got["photos"] != "FOLDER" {
		t.Fatalf("root: %v", got)
	}
	if got := e.children(t, w, photos.ID); got["trip"] != "FOLDER" || got["empty"] != "FOLDER" {
		t.Errorf("photos: %v", got)
	}
	if got := e.children(t, w, empty.ID); len(got) != 0 {
		t.Errorf("empty: %v", got)
	}

	e.commitAll(t, w.p, plan, 0)
	if got := e.children(t, w, trip.ID); got["beach.jpg"] != "FILE" {
		t.Errorf("trip: %v", got)
	}
	_ = ctx
}

// Names are not unique: items are addressed by ID, so the same name can be
// planned, committed and listed any number of times.
func TestSameNameCanBeUploadedTwice(t *testing.T) {
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	plan := e.plan(t, w.p,
		folder("d1", w.drive.ID, "Project"), folder("d2", w.drive.ID, "Project"),
		file("1", w.drive.ID, "same.txt", 1), file("2", w.drive.ID, "same.txt", 1), file("3", w.drive.ID, "SAME.txt", 1),
	)
	for _, pe := range plan {
		if pe.Err != nil || pe.Name == "" {
			t.Fatalf("%s: %+v", pe.Ref, pe)
		}
	}
	if plan[0].ID == plan[1].ID {
		t.Error("two folders of the same name are two folders")
	}
	if plan[2].Name != "same.txt" || plan[3].Name != "same.txt" {
		t.Errorf("names are kept as given: %q %q", plan[2].Name, plan[3].Name)
	}
	for _, r := range e.commitAll(t, w.p, plan, 0) {
		if r.Err != nil {
			t.Fatalf("commit %s: %v", r.Ref, r.Err)
		}
	}
	items, _ := e.fs.GetFolderContents(context.Background(), w.p, w.drive.ID, 10, "")
	if len(items) != 5 {
		t.Errorf("all five must exist side by side: %d", len(items))
	}
}

func TestExplicitNewVersionEntry(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	id := e.file(t, w, w.drive.ID, "doc.txt", hashA)
	cur, _ := e.fs.GetFile(ctx, w.p, id)

	plan := e.plan(t, w.p, fstransfer.PlanEntry{Ref: "v", Kind: fstransfer.EntryFile, FileID: id, BaseVersionID: cur.VersionID, Name: "ignored", Size: sizeFor(2), MimeType: "text/plain", VersionName: "Second"})
	pe := plan[0]
	if pe.Err != nil || pe.Claims.Action != fstransfer.ActionNewVersion || pe.Name != "doc.txt" || pe.ID != id {
		t.Fatalf("%+v", pe)
	}
	res := e.commitAll(t, w.p, plan, 5)
	if res[0].Err != nil || res[0].Version != 2 || res[0].ParentID != w.drive.ID {
		t.Fatalf("%+v", res[0])
	}
	if f, _ := e.fs.GetFile(ctx, w.p, id); f.Version != 2 || f.Size != sizeFor(2) {
		t.Errorf("%+v", f)
	}
	if vs, _ := e.fs.ListFileVersions(ctx, w.p, id); vs[0].Name != "Second" {
		t.Errorf("version name: %+v", vs[0])
	}

	// Without a base the entry is refused at planning.
	bad := e.plan(t, w.p, fstransfer.PlanEntry{Ref: "v", Kind: fstransfer.EntryFile, FileID: id, Size: 1, MimeType: "x"})
	if !errors.Is(bad[0].Err, fsops.ErrInvalid) {
		t.Errorf("a version without a base: %+v", bad[0])
	}
}

func TestPlanValidationAndIsolatedEntryErrors(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")

	for name, params := range map[string]fstransfer.PlanParams{
		"empty":         {Actor: w.p},
		"duplicate ref": {Actor: w.p, Entries: []fstransfer.PlanEntry{file("a", w.drive.ID, "x", 1), file("a", w.drive.ID, "y", 1)}},
		"no ref":        {Actor: w.p, Entries: []fstransfer.PlanEntry{file("", w.drive.ID, "x", 1)}},
		"too many":      {Actor: w.p, Entries: make([]fstransfer.PlanEntry, fstransfer.MaxPlanEntries+1)},
	} {
		if _, err := e.tr.PlanUploads(ctx, params); !errors.Is(err, fsops.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.tr.PlanUploads(ctx, fstransfer.PlanParams{Actor: authz.Anonymous(), Entries: []fstransfer.PlanEntry{file("a", w.drive.ID, "x", 1)}}); !errors.Is(err, fsops.ErrForbidden) {
		t.Errorf("anonymous: %v", err)
	}

	// One bad entry does not stop the others.
	plan := e.plan(t, w.p,
		file("ok1", w.drive.ID, "ok1.txt", 1),
		file("badname", w.drive.ID, "a/b", 1),
		file("nofolder", "does-not-exist", "x.txt", 1),
		under(file("orphan", "", "y.txt", 1), "badname"),
		fstransfer.PlanEntry{Ref: "huge", Kind: fstransfer.EntryFile, ParentID: w.drive.ID, Name: "huge", Size: fstransfer.MaxFileSize + 1},
		fstransfer.PlanEntry{Ref: "forward", Kind: fstransfer.EntryFile, ParentRef: "ok2", Name: "z"},
		file("ok2", w.drive.ID, "ok2.txt", 1),
	)
	want := map[string]error{"ok1": nil, "badname": fsops.ErrInvalid, "nofolder": fsops.ErrNotFound, "orphan": fsops.ErrInvalid, "huge": fsops.ErrInvalid, "forward": fsops.ErrInvalid, "ok2": nil}
	for _, pe := range plan {
		w := want[pe.Ref]
		if (w == nil) != (pe.Err == nil) || (w != nil && !errors.Is(pe.Err, w)) {
			t.Errorf("%s: got %v, want %v", pe.Ref, pe.Err, w)
		}
	}
}

func TestPlanningRespectsPermissions(t *testing.T) {
	e := newEnv(t)
	s := newScene(t, e)
	e.share(t, s.w, s.docs, s.bob, authz.RoleViewer)
	e.share(t, s.w, s.sub, s.carol, authz.RoleRestrictedEditor)

	// A viewer may not plan anything, files or folders.
	for _, entry := range []fstransfer.PlanEntry{file("f", s.docs, "x.txt", 1), folder("d", s.docs, "newdir")} {
		if pe := e.plan(t, s.bob, entry)[0]; !errors.Is(pe.Err, fsops.ErrForbidden) {
			t.Errorf("viewer %s: %v", entry.Ref, pe.Err)
		}
	}
	// No access at all looks like a folder that is not there.
	if pe := e.plan(t, s.carol, file("f", s.prv, "x.txt", 1))[0]; !errors.Is(pe.Err, fsops.ErrNotFound) {
		t.Errorf("no access: %v", pe.Err)
	}
	// An editor of one folder can plan there, and into folders made under it.
	plan := e.plan(t, s.carol, folder("d", s.sub, "made"), under(file("f", "", "x.txt", 1), "d"))
	if plan[0].Err != nil || plan[1].Err != nil {
		t.Errorf("editor: %v %v", plan[0].Err, plan[1].Err)
	}
	// Nothing was created for the refused ones.
	if got := e.children(t, s.w, s.docs); got["newdir"] != "" {
		t.Errorf("a refused folder was created: %v", got)
	}

	// A new version of an existing file needs EDIT on that file, which a viewer lacks.
	cur, _ := e.fs.GetFile(context.Background(), s.w.p, s.file)
	pe := e.plan(t, s.bob, fstransfer.PlanEntry{Ref: "v", Kind: fstransfer.EntryFile, FileID: s.file, BaseVersionID: cur.VersionID, Size: 1, MimeType: "x"})[0]
	if !errors.Is(pe.Err, fsops.ErrForbidden) {
		t.Errorf("a viewer versioning a file: %v", pe.Err)
	}
}

func TestCommitIsIdempotent(t *testing.T) {
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	plan := e.plan(t, w.p, file("a", w.drive.ID, "a.txt", 2))
	first := e.commitAll(t, w.p, plan, 0)
	again := e.commitAll(t, w.p, plan, 0)
	if first[0].Err != nil || again[0].Err != nil || !again[0].Replayed || again[0].Version != 1 || again[0].FileID != first[0].FileID {
		t.Fatalf("first %+v again %+v", first[0], again[0])
	}
	if got := e.children(t, w, w.drive.ID); len(got) != 1 {
		t.Errorf("a replay must not create a second file: %v", got)
	}
}

func TestCommitFailuresAreIsolatedPerFile(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	existing := e.file(t, w, w.drive.ID, "shared.txt", hashA)
	cur, _ := e.fs.GetFile(ctx, w.p, existing)

	plan := e.plan(t, w.p,
		file("ok", w.drive.ID, "ok.txt", 1),
		fstransfer.PlanEntry{Ref: "ver", Kind: fstransfer.EntryFile, FileID: existing, BaseVersionID: cur.VersionID, Size: sizeFor(1), MimeType: "x"},
		file("ok2", w.drive.ID, "ok2.txt", 1),
	)
	// Between planning and committing, someone else versions the file.
	if _, err := transfertest.CommitVersion(ctx, e.tr, transfertest.VersionParams{Actor: w.p, FileID: existing, Size: sizeFor(1), MimeType: "x", HexHashes: []string{hashN(900)}, BaseVersionID: cur.VersionID}); err != nil {
		t.Fatal(err)
	}

	res := e.commitAll(t, w.p, plan, 40)
	byRef := map[string]*fstransfer.CommitResult{}
	for _, r := range res {
		byRef[r.Ref] = r
	}
	if byRef["ok"].Err != nil || byRef["ok2"].Err != nil {
		t.Errorf("unrelated files must commit: %v %v", byRef["ok"].Err, byRef["ok2"].Err)
	}
	if !errors.Is(byRef["ver"].Err, fsops.ErrConflict) {
		t.Errorf("a file changed since its base version: %v", byRef["ver"].Err)
	}
	got := e.children(t, w, w.drive.ID)
	if got["ok.txt"] == "" || got["ok2.txt"] == "" {
		t.Errorf("committed files are missing: %v", got)
	}
}

func TestCommitChecksTheTicketHolderAndGeometry(t *testing.T) {
	e := newEnv(t)
	s := newScene(t, e)
	plan := e.plan(t, s.w.p, file("a", s.open, "a.txt", 2))
	c := *plan[0].Claims

	commit := func(p authz.Principal, claims fstransfer.UploadClaims, hashes ...string) error {
		res, err := e.tr.CommitUploads(context.Background(), p, []fstransfer.UploadCommit{{Claims: claims, HexHashes: hashes}})
		if err != nil {
			return err
		}
		return res[0].Err
	}
	if err := commit(s.bob, c, hashA, hashB); !errors.Is(err, fsops.ErrForbidden) {
		t.Errorf("someone else's ticket: %v", err)
	}
	if err := commit(s.w.p, c, hashA); !errors.Is(err, fsops.ErrInvalid) {
		t.Errorf("too few chunks for the size: %v", err)
	}
	bad := c
	bad.Action = "explode"
	if err := commit(s.w.p, bad, hashA, hashB); !errors.Is(err, fsops.ErrInvalid) {
		t.Errorf("unknown action: %v", err)
	}
	// Access removed since planning is honored at commit.
	owner := s.w.p
	if err := commit(owner, c, hashA, hashB); err != nil {
		t.Fatalf("the owner's commit: %v", err)
	}
	other := e.plan(t, s.w.p, file("b", s.open, "b.txt", 1))
	e.share(t, s.w, s.open, s.bob, authz.RoleViewer)
	forBob := *other[0].Claims
	forBob.UserID = s.bob.UserID
	if err := commit(s.bob, forBob, hashA); !errors.Is(err, fsops.ErrForbidden) {
		t.Errorf("a ticket whose holder can no longer write: %v", err)
	}
}

func TestMalformedCommitRequests(t *testing.T) {
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	if _, err := e.tr.CommitUploads(context.Background(), w.p, nil); !errors.Is(err, fsops.ErrInvalid) {
		t.Errorf("empty: %v", err)
	}
	plan := e.plan(t, w.p, file("a", w.drive.ID, "a.txt", 1))
	c := fstransfer.UploadCommit{Claims: *plan[0].Claims, HexHashes: []string{hashA}}
	res, err := e.tr.CommitUploads(context.Background(), w.p, []fstransfer.UploadCommit{c, c})
	if err != nil || res[0].Err != nil || !errors.Is(res[1].Err, fsops.ErrInvalid) {
		t.Errorf("the same ticket twice in one call: %+v %v", res, err)
	}
	if got := e.children(t, w, w.drive.ID); len(got) != 1 {
		t.Errorf("one file expected: %v", got)
	}
}

// The point of bulk: the number of SQL statements must not grow with the number
// of files. These tests would fail loudly if a per-file query crept back in.
func TestStatementCountDoesNotGrowWithFileCount(t *testing.T) {
	e, count := newCountingEnv(t)
	w := e.newWorld(t, "acme")

	measure := func(n int) (plan, commit int) {
		dir := e.folder(t, w, w.drive.ID, fmt.Sprintf("batch%d", n))
		entries := make([]fstransfer.PlanEntry, n)
		for i := range entries {
			entries[i] = file(fmt.Sprintf("f%d", i), dir.ID, fmt.Sprintf("file%d.txt", i), 1)
		}
		count.Reset()
		planned := e.plan(t, w.p, entries...)
		plan = count.Statements()
		count.Reset()
		res := e.commitAll(t, w.p, planned, n*1000)
		commit = count.Statements()
		for _, r := range res {
			if r.Err != nil {
				t.Fatalf("n=%d: %v", n, r.Err)
			}
		}
		return plan, commit
	}
	smallPlan, smallCommit := measure(5)
	bigPlan, bigCommit := measure(400)
	t.Logf("plan: %d statements for 5 files, %d for 400; commit: %d for 5, %d for 400", smallPlan, bigPlan, smallCommit, bigCommit)
	if bigPlan != smallPlan {
		t.Errorf("planning 400 files took %d statements, planning 5 took %d", bigPlan, smallPlan)
	}
	if bigCommit != smallCommit {
		t.Errorf("committing 400 files took %d statements, committing 5 took %d", bigCommit, smallCommit)
	}
}

// A whole tree is settled in a number of statements set by its depth, not by how many folders or files it holds.
func TestStatementCountForFolderTrees(t *testing.T) {
	e, count := newCountingEnv(t)
	w := e.newWorld(t, "acme")

	measure := func(fanout int) int {
		root := fmt.Sprintf("tree%d", fanout)
		entries := []fstransfer.PlanEntry{folder("root", w.drive.ID, root)}
		for i := 0; i < fanout; i++ { // fanout folders, each holding fanout files
			d := fmt.Sprintf("d%d", i)
			entries = append(entries, under(folder(d, "", d), "root"))
			for j := 0; j < fanout; j++ {
				entries = append(entries, under(file(fmt.Sprintf("%s-%d", d, j), "", fmt.Sprintf("f%d.txt", j), 1), d))
			}
		}
		count.Reset()
		plan := e.plan(t, w.p, entries...)
		for _, pe := range plan {
			if pe.Err != nil {
				t.Fatalf("fanout %d: %s: %v", fanout, pe.Ref, pe.Err)
			}
		}
		return count.Statements()
	}
	small, big := measure(3), measure(20) // 12 entries vs 421
	t.Logf("a tree of 12 entries: %d statements; of 421 entries: %d", small, big)
	if big != small {
		t.Errorf("the large tree took %d statements, the small one %d", big, small)
	}
}
