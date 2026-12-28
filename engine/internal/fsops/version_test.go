package fsops_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/fstransfer/transfertest"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
)

// commit adds a version holding n distinct chunks (offset by seed) to a file.
func (e *env) commit(t *testing.T, w world, fileID, base, name string, seed, n int) *fsops.FileVersion {
	t.Helper()
	hs := make([]string, n)
	for i := range hs {
		hs[i] = hashN(seed + i)
	}
	v, err := transfertest.CommitVersion(context.Background(), e.tr, transfertest.VersionParams{
		Actor: w.p, FileID: fileID, Size: sizeFor(n), MimeType: "text/plain",
		HexHashes: hs, VersionName: name, BaseVersionID: base,
	})
	if err != nil {
		t.Fatalf("commit v%d: %v", seed, err)
	}
	return v
}

func versionIDs(vs []*fsops.FileVersion) []string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = v.ID
	}
	return out
}

func TestFirstVersionIsCreatedWithTheFile(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")

	id, err := transfertest.CreateFile(ctx, e.tr, transfertest.FileParams{
		Actor: w.p, ParentID: w.drive.ID, Name: "a.txt", Size: sizeFor(1), MimeType: "text/plain",
		HexHashes: []string{hashA}, VersionName: "  Initial draft  ",
	})
	if err != nil {
		t.Fatal(err)
	}
	vs, err := e.fs.ListFileVersions(ctx, w.p, id)
	if err != nil || len(vs) != 1 {
		t.Fatalf("versions: %v, %v", vs, err)
	}
	v := vs[0]
	if v.Name != "Initial draft" || !v.IsCurrent || v.CreatedBy != w.userID || v.Manifest.Chunks() != 1 {
		t.Errorf("unexpected first version: %+v", v)
	}
	if f, _ := e.fs.GetFile(ctx, w.p, id); f.VersionID != v.ID {
		t.Errorf("file does not point at its first version: %+v", f)
	}
}

func TestCommitVersionAddsToHistory(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	id := e.file(t, w, w.drive.ID, "a.txt", hashA)
	v1, _ := e.fs.ListFileVersions(ctx, w.p, id)

	v2 := e.commit(t, w, id, v1[0].ID, "Reviewed", 10, 3)
	if v2.Name != "Reviewed" || !v2.IsCurrent {
		t.Fatalf("unexpected v2: %+v", v2)
	}
	v3 := e.commit(t, w, id, v2.ID, "", 20, 6) // 6 chunks: a paged manifest

	f, err := e.fs.GetFile(ctx, w.p, id)
	if err != nil {
		t.Fatal(err)
	}
	if f.VersionID != v3.ID || f.Size != sizeFor(6) || f.Manifest.Chunks() != 6 {
		t.Errorf("the file must show its newest version: %+v", f)
	}
	if item, _ := e.fs.GetItem(ctx, w.p, id); item.Size == nil || *item.Size != sizeFor(6) {
		t.Errorf("listing size not updated: %+v", item)
	}

	vs, _ := e.fs.ListFileVersions(ctx, w.p, id)
	if !slices.Equal(versionIDs(vs), []string{v3.ID, v2.ID, v1[0].ID}) {
		t.Errorf("versions must list newest first: %v", versionIDs(vs))
	}
	for _, v := range vs {
		if v.IsCurrent != (v.ID == v3.ID) {
			t.Errorf("version %s current=%v", v.ID, v.IsCurrent)
		}
	}

	// Older versions stay downloadable and keep their own content.
	old, err := e.fs.GetFileForDownload(ctx, w.p, id, v1[0].ID)
	if err != nil || old.VersionID != v1[0].ID || old.Size != sizeFor(1) || old.Manifest.Chunks() != 1 {
		t.Errorf("v1 download target: %+v, %v", old, err)
	}
	cs, err := e.fs.Chunks(ctx, f.Manifest, 0, 100)
	if err != nil || len(cs) != 6 || cs[0].Hash != hashN(20) {
		t.Errorf("v3 chunks: %v, %v", cs, err)
	}
}

func TestCommitVersionDetectsConflicts(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	id := e.file(t, w, w.drive.ID, "a.txt", hashA)
	v1, _ := e.fs.ListFileVersions(ctx, w.p, id)
	base := v1[0].ID

	e.commit(t, w, id, base, "", 10, 1) // someone else got there first

	_, err := transfertest.CommitVersion(ctx, e.tr, transfertest.VersionParams{
		Actor: w.p, FileID: id, Size: sizeFor(1), MimeType: "text/plain",
		HexHashes: []string{hashN(30)}, BaseVersionID: base,
	})
	if !errors.Is(err, fsops.ErrConflict) {
		t.Fatalf("stale base: %v", err)
	}
	if vs, _ := e.fs.ListFileVersions(ctx, w.p, id); len(vs) != 2 {
		t.Errorf("a conflicting commit must leave no version behind: %v", versionIDs(vs))
	}

	// Forcing replaces whatever is current.
	forced, err := transfertest.CommitVersion(ctx, e.tr, transfertest.VersionParams{
		Actor: w.p, FileID: id, Size: sizeFor(1), MimeType: "text/plain",
		HexHashes: []string{hashN(30)}, Force: true,
	})
	if err != nil || !forced.IsCurrent {
		t.Errorf("forced commit: %+v, %v", forced, err)
	}

	// A base is mandatory unless forcing.
	_, err = transfertest.CommitVersion(ctx, e.tr, transfertest.VersionParams{
		Actor: w.p, FileID: id, Size: sizeFor(1), MimeType: "text/plain", HexHashes: []string{hashN(31)},
	})
	if !errors.Is(err, fsops.ErrInvalid) {
		t.Errorf("missing base: %v", err)
	}
}

// Many writers racing from the same base: exactly one wins, the rest conflict,
// and only the winner adds to the history.
func TestConcurrentCommitsHaveOneWinner(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	id := e.file(t, w, w.drive.ID, "a.txt", hashA)
	v1, _ := e.fs.ListFileVersions(ctx, w.p, id)

	const writers = 8
	var wg sync.WaitGroup
	errs := make([]error, writers)
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = transfertest.CommitVersion(ctx, e.tr, transfertest.VersionParams{
				Actor: w.p, FileID: id, Size: sizeFor(1), MimeType: "text/plain",
				HexHashes: []string{hashN(100 + i)}, BaseVersionID: v1[0].ID,
			})
		}()
	}
	wg.Wait()

	wins := 0
	for _, err := range errs {
		switch {
		case err == nil:
			wins++
		case !errors.Is(err, fsops.ErrConflict):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if wins != 1 {
		t.Errorf("%d writers won, want exactly 1", wins)
	}
	if vs, _ := e.fs.ListFileVersions(ctx, w.p, id); len(vs) != 2 || vs[1].ID != v1[0].ID {
		t.Errorf("version numbers: %v", versionIDs(vs))
	}
}

func TestNameAndRenameVersion(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	id := e.file(t, w, w.drive.ID, "a.txt", hashA)
	v1, _ := e.fs.ListFileVersions(ctx, w.p, id)

	named, err := e.fs.RenameFileVersion(ctx, w.p, id, v1[0].ID, " Final ")
	if err != nil || named.Name != "Final" || !named.IsCurrent {
		t.Fatalf("name: %+v, %v", named, err)
	}
	cleared, err := e.fs.RenameFileVersion(ctx, w.p, id, v1[0].ID, "   ")
	if err != nil || cleared.Name != "" {
		t.Errorf("blank name must clear the label: %+v, %v", cleared, err)
	}

	long := make([]rune, 256)
	for i := range long {
		long[i] = 'x'
	}
	if _, err := e.fs.RenameFileVersion(ctx, w.p, id, v1[0].ID, string(long)); !errors.Is(err, fsops.ErrInvalid) {
		t.Errorf("over-long name: %v", err)
	}
	if _, err := e.fs.RenameFileVersion(ctx, w.p, id, "nope", "x"); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("unknown version: %v", err)
	}
	other := e.file(t, w, w.drive.ID, "b.txt", hashB)
	if _, err := e.fs.RenameFileVersion(ctx, w.p, other, v1[0].ID, "x"); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("a version of another file: %v", err)
	}
}

func TestRestoreVersionAddsANewVersionWithOldContent(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	id := e.file(t, w, w.drive.ID, "a.txt", hashA, hashB)
	v1, _ := e.fs.ListFileVersions(ctx, w.p, id)
	e.commit(t, w, id, v1[0].ID, "", 10, 1)

	restored, err := e.fs.RestoreFileVersion(ctx, w.p, id, v1[0].ID, "Back to the original")
	if err != nil {
		t.Fatal(err)
	}
	if !restored.IsCurrent || restored.Name != "Back to the original" {
		t.Errorf("restore: %+v", restored)
	}
	f, _ := e.fs.GetFile(ctx, w.p, id)
	cs, _ := e.fs.Chunks(ctx, f.Manifest, 0, 10)
	if f.VersionID != restored.ID || f.Size != sizeFor(2) || !slices.Equal(cs, fsops.ChunkIDs(w.p.TenantID, []string{hashA, hashB})) {
		t.Errorf("file did not take the old content back: %+v %v", f, cs)
	}
	if vs, _ := e.fs.ListFileVersions(ctx, w.p, id); len(vs) != 3 {
		t.Errorf("history must be kept: %v", versionIDs(vs))
	}
	if _, err := e.fs.RestoreFileVersion(ctx, w.p, id, "nope", ""); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("unknown version: %v", err)
	}
}

func TestCopyFileFromAVersion(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	dest := e.folder(t, w, w.drive.ID, "dest")
	id := e.file(t, w, w.drive.ID, "a.txt", hashA)
	v1, _ := e.fs.ListFileVersions(ctx, w.p, id)
	e.commit(t, w, id, v1[0].ID, "v2", 10, 7) // current is a paged manifest

	// Default: the current version.
	cur, err := e.fs.CopyFile(ctx, w.p, id, "", dest.ID, "latest.txt")
	if err != nil {
		t.Fatal(err)
	}
	if cur.Size != sizeFor(7) || cur.Manifest.Chunks() != 7 {
		t.Errorf("copy of current: %+v", cur)
	}
	if vs, _ := e.fs.ListFileVersions(ctx, w.p, cur.ID); len(vs) != 1 || vs[0].Name != "" {
		t.Errorf("a copy starts a fresh history: %+v", vs)
	}
	if cs, err := e.fs.Chunks(ctx, cur.Manifest, 0, 100); err != nil || len(cs) != 7 || cs[0].Hash != hashN(10) {
		t.Errorf("copy must read the shared manifest: %v, %v", cs, err)
	}

	// A chosen older version.
	old, err := e.fs.CopyFile(ctx, w.p, id, v1[0].ID, dest.ID, "original.txt")
	if err != nil {
		t.Fatal(err)
	}
	if old.Size != sizeFor(1) || old.Manifest.Chunks() != 1 {
		t.Errorf("copy of v1: %+v", old)
	}

	if _, err := e.fs.CopyFile(ctx, w.p, id, "nope", dest.ID, ""); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("unknown version: %v", err)
	}
	other := e.file(t, w, w.drive.ID, "b.txt", hashB)
	ov, _ := e.fs.ListFileVersions(ctx, w.p, other)
	if _, err := e.fs.CopyFile(ctx, w.p, id, ov[0].ID, dest.ID, ""); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("another file's version: %v", err)
	}
}

func TestDeleteVersion(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	id := e.file(t, w, w.drive.ID, "a.txt", hashA)
	v1, _ := e.fs.ListFileVersions(ctx, w.p, id)
	v2 := e.commit(t, w, id, v1[0].ID, "", 10, 1)

	if err := e.fs.DeleteFileVersion(ctx, w.p, id, v2.ID); !errors.Is(err, fsops.ErrInvalid) {
		t.Errorf("deleting the current version: %v", err)
	}
	if err := e.fs.DeleteFileVersion(ctx, w.p, id, v1[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := e.fs.DeleteFileVersion(ctx, w.p, id, v1[0].ID); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("deleting twice: %v", err)
	}
	if _, err := e.fs.GetFileForDownload(ctx, w.p, id, v1[0].ID); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("a deleted version cannot be downloaded: %v", err)
	}
	// The file carries on from its current version.
	e.commit(t, w, id, v2.ID, "", 20, 1)
}

func TestVersionPermissions(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	s := newScene(t, e)
	v1, _ := e.fs.ListFileVersions(ctx, s.w.p, s.file)
	base := v1[0].ID
	commit := func(p authz.Principal) error {
		_, err := transfertest.CommitVersion(ctx, e.tr, transfertest.VersionParams{
			Actor: p, FileID: s.file, Size: sizeFor(1), MimeType: "text/plain",
			HexHashes: []string{hashN(50)}, Force: true,
		})
		return err
	}

	// No access at all: the file does not exist for them.
	if _, err := e.fs.ListFileVersions(ctx, s.bob, s.file); !isNotFound(err) {
		t.Errorf("list without access: %v", err)
	}
	if err := commit(s.bob); !isNotFound(err) {
		t.Errorf("commit without access: %v", err)
	}

	// A viewer reads history but changes nothing.
	e.share(t, s.w, s.docs, s.bob, authz.RoleViewer)
	if vs, err := e.fs.ListFileVersions(ctx, s.bob, s.file); err != nil || len(vs) != 1 {
		t.Errorf("viewer list: %v, %v", vs, err)
	}
	if _, err := e.fs.GetFileForDownload(ctx, s.bob, s.file, base); err != nil {
		t.Errorf("viewer download of a version: %v", err)
	}
	if err := commit(s.bob); !isForbidden(err) {
		t.Errorf("viewer commit: %v", err)
	}
	if _, err := e.fs.RenameFileVersion(ctx, s.bob, s.file, base, "x"); !isForbidden(err) {
		t.Errorf("viewer rename: %v", err)
	}
	if _, err := e.fs.RestoreFileVersion(ctx, s.bob, s.file, base, ""); !isForbidden(err) {
		t.Errorf("viewer restore: %v", err)
	}
	if err := e.fs.DeleteFileVersion(ctx, s.bob, s.file, base); !isForbidden(err) {
		t.Errorf("viewer delete: %v", err)
	}

	// An editor adds and labels versions, but permanently deleting needs more.
	e.share(t, s.w, s.docs, s.carol, authz.RoleRestrictedEditor)
	if err := commit(s.carol); err != nil {
		t.Errorf("editor commit: %v", err)
	}
	if _, err := e.fs.RenameFileVersion(ctx, s.carol, s.file, base, "x"); err != nil {
		t.Errorf("editor rename: %v", err)
	}
	if err := e.fs.DeleteFileVersion(ctx, s.carol, s.file, base); !isForbidden(err) {
		t.Errorf("editor delete: %v", err)
	}
}

func TestVersionTenantIsolation(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	a := e.newWorld(t, "acme")
	b := e.newWorld(t, "other")
	id := e.file(t, a, a.drive.ID, "secret.txt", hashA)
	v, _ := e.fs.ListFileVersions(ctx, a.p, id)

	if _, err := e.fs.ListFileVersions(ctx, b.p, id); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("list across tenants: %v", err)
	}
	if _, err := e.fs.GetFileForDownload(ctx, b.p, id, v[0].ID); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("download across tenants: %v", err)
	}
	if _, err := e.fs.RestoreFileVersion(ctx, b.p, id, v[0].ID, ""); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("restore across tenants: %v", err)
	}
}

func TestAnonymousSeesOnlyTheCurrentVersion(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	id := e.file(t, w, w.drive.ID, "a.txt", hashA)
	v, _ := e.fs.ListFileVersions(ctx, w.p, id)
	if _, err := e.fs.GetFileForDownload(ctx, authz.Anonymous(), id, v[0].ID); !isForbidden(err) {
		t.Errorf("anonymous asking for a specific version: %v", err)
	}
}

// A save that isn't based on the current version replaces it all the same, and marks
// it, so that nobody's work disappears without a trace.
func TestReplacedUnseen(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	id := e.file(t, w, w.drive.ID, "a.txt", hashA)
	list := func() []*fsops.FileVersion {
		t.Helper()
		vs, err := e.fs.ListFileVersions(ctx, w.p, id)
		if err != nil {
			t.Fatal(err)
		}
		return vs
	}
	save := func(base string, seed int) string {
		t.Helper()
		v, err := transfertest.CommitVersion(ctx, e.tr, transfertest.VersionParams{
			Actor: w.p, FileID: id, Size: sizeFor(1), MimeType: "text/plain",
			HexHashes: []string{hashN(seed)}, BaseVersionID: base, Force: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return v.ID
	}

	v1 := list()[0].ID
	v2 := save(v1, 10) // based on what was current
	v3 := save(v1, 11) // from the same base, so it hasn't seen v2
	v4 := save("", 12) // nobody knows what it was based on
	want := map[string]bool{v1: false, v2: true, v3: false, v4: false}
	vs := list()
	if len(vs) != 4 || vs[0].ID != v4 {
		t.Fatalf("versions: %v", versionIDs(vs))
	}
	for _, v := range vs {
		if v.ReplacedUnseen != want[v.ID] {
			t.Errorf("%s marked: %v", v.ID, v.ReplacedUnseen)
		}
	}

	// The same save again, as after a crash, adds and marks nothing.
	if again := save(v3, 12); again != v4 {
		t.Errorf("saving the same content made version %s", again)
	}
	if vs := list(); len(vs) != 4 || vs[0].ReplacedUnseen {
		t.Errorf("versions after saving the same content: %d", len(vs))
	}
	// Going back to older content is a change.
	if back := save(v4, 11); back == v3 || len(list()) != 5 {
		t.Errorf("going back gave version %s", back)
	}
	// So is the same content with a label.
	e.commit(t, w, id, list()[0].ID, "Final", 11, 1)
	if vs := list(); len(vs) != 6 || vs[0].Name != "Final" {
		t.Errorf("versions: %v", versionIDs(vs))
	}
}

// Large files keep their list of chunks elsewhere. A repeated save is still noticed.
func TestSavingALargeFileTwice(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	id := e.file(t, w, w.drive.ID, "a.txt", hashA)
	first := e.commit(t, w, id, e.current(t, w, id), "", 1000, 20_000)
	if again := e.commit(t, w, id, first.ID, "", 1000, 20_000); again.ID != first.ID {
		t.Error("the same content became another version")
	}
	if other := e.commit(t, w, id, first.ID, "", 1001, 20_000); other.ID == first.ID {
		t.Error("other content became no version")
	}
	if vs, _ := e.fs.ListFileVersions(ctx, w.p, id); len(vs) != 3 {
		t.Errorf("%d versions", len(vs))
	}
}

func (e *env) current(t *testing.T, w world, id string) string {
	t.Helper()
	f, err := e.fs.GetFile(context.Background(), w.p, id)
	if err != nil {
		t.Fatal(err)
	}
	return f.VersionID
}

func TestThinVersions(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	id := e.file(t, w, w.drive.ID, "a.txt", hashA)
	f, err := e.fs.GetFile(ctx, w.p, id)
	if err != nil {
		t.Fatal(err)
	}
	// 1500 versions, one a minute, all between one and three days old.
	rows := make([]*ent.FileVersionCreate, 0, 500)
	flush := func() {
		if err := e.db.FileVersion.CreateBulk(rows...).Exec(db.Unguarded(ctx)); err != nil {
			t.Fatal(err)
		}
		rows = rows[:0]
	}
	start := time.Now().UTC().Truncate(24 * time.Hour).Add(-48 * time.Hour)
	for i := range 1500 {
		c := e.db.FileVersion.Create().SetID(fmt.Sprintf("v%020d", i)).SetTenantID(w.p.TenantID).SetFileID(id).
			SetSize(1).SetMimeType("x").SetChunkCount(1).SetManifest(f.Manifest.Bytes()).SetCreatedAt(start.Add(time.Duration(i) * time.Minute))
		switch i {
		case 7:
			c.SetName("Sent to client")
		case 8:
			c.SetReplacedUnseen(true)
		}
		if rows = append(rows, c); len(rows) == 500 {
			flush()
		}
	}
	before, err := e.db.DriveItem.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	e.db.Drive.UpdateOneID(before.DriveID).AddVersionsUsed(1500).ExecX(ctx)
	n, err := e.fs.ThinVersions(ctx, id)
	e.checkStorage(t, before.DriveID)
	if err != nil {
		t.Fatal(err)
	}
	vs, err := e.fs.ListFileVersions(ctx, w.p, id)
	if err != nil {
		t.Fatal(err)
	}
	left := versionIDs(vs)
	if !slices.Contains(left, "v00000000000000000007") || !slices.Contains(left, "v00000000000000000008") || !slices.Contains(left, f.VersionID) {
		t.Errorf("a protected version is gone, left: %v", left)
	}
	if n+len(vs) != 1501 || len(vs) > 30 {
		t.Errorf("%d deleted, %d left", n, len(vs))
	}
	if purged := e.db.PurgedVersion.Query().CountX(ctx); purged != n {
		t.Errorf("%d deleted, but %d recorded for the garbage collection", n, purged)
	}
	// No device has to do anything about it.
	after, err := e.db.DriveItem.Get(ctx, id)
	if err != nil || after.Generation != before.Generation || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("the file counts as changed: %+v, %v", after, err)
	}
	if n, err := e.fs.ThinVersions(ctx, id); n != 0 || err != nil {
		t.Errorf("the second time: %d, %v", n, err)
	}
	if n, err := e.fs.ThinVersions(ctx, "gone"); n != 0 || err != nil {
		t.Errorf("a file that is gone: %d, %v", n, err)
	}
}
