package fsops_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/fstransfer/transfertest"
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

func versionNumbers(vs []*fsops.FileVersion) []int {
	out := make([]int, len(vs))
	for i, v := range vs {
		out[i] = v.Number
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
	if v.Number != 1 || v.Name != "Initial draft" || !v.IsCurrent || v.CreatedBy != w.userID || v.Manifest.Chunks() != 1 {
		t.Errorf("unexpected first version: %+v", v)
	}
	if f, _ := e.fs.GetFile(ctx, w.p, id); f.VersionID != v.ID || f.Version != 1 {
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
	if v2.Number != 2 || v2.Name != "Reviewed" || !v2.IsCurrent {
		t.Fatalf("unexpected v2: %+v", v2)
	}
	v3 := e.commit(t, w, id, v2.ID, "", 20, 6) // 6 chunks: a paged manifest

	f, err := e.fs.GetFile(ctx, w.p, id)
	if err != nil {
		t.Fatal(err)
	}
	if f.Version != 3 || f.VersionID != v3.ID || f.Size != sizeFor(6) || f.Manifest.Chunks() != 6 {
		t.Errorf("the file must show its newest version: %+v", f)
	}
	if item, _ := e.fs.GetItem(ctx, w.p, id); item.Size == nil || *item.Size != sizeFor(6) {
		t.Errorf("listing size not updated: %+v", item)
	}

	vs, _ := e.fs.ListFileVersions(ctx, w.p, id)
	if !slices.Equal(versionNumbers(vs), []int{3, 2, 1}) {
		t.Errorf("versions must list newest first: %v", versionNumbers(vs))
	}
	for _, v := range vs {
		if v.IsCurrent != (v.Number == 3) {
			t.Errorf("version %d current=%v", v.Number, v.IsCurrent)
		}
	}

	// Older versions stay downloadable and keep their own content.
	old, err := e.fs.GetFileForDownload(ctx, w.p, id, v1[0].ID)
	if err != nil || old.Version != 1 || old.Size != sizeFor(1) || old.Manifest.Chunks() != 1 {
		t.Errorf("v1 download target: %+v, %v", old, err)
	}
	cs, err := e.fs.Chunks(ctx, f.Manifest, 0, 100)
	if err != nil || len(cs) != 6 || cs[0] != hashN(20) {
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
		t.Errorf("a conflicting commit must leave no version behind: %v", versionNumbers(vs))
	}

	// Forcing replaces whatever is current.
	forced, err := transfertest.CommitVersion(ctx, e.tr, transfertest.VersionParams{
		Actor: w.p, FileID: id, Size: sizeFor(1), MimeType: "text/plain",
		HexHashes: []string{hashN(30)}, Force: true,
	})
	if err != nil || forced.Number != 3 || !forced.IsCurrent {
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
// and version numbers stay dense.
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
	if vs, _ := e.fs.ListFileVersions(ctx, w.p, id); !slices.Equal(versionNumbers(vs), []int{2, 1}) {
		t.Errorf("version numbers: %v", versionNumbers(vs))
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
	if restored.Number != 3 || !restored.IsCurrent || restored.Name != "Back to the original" {
		t.Errorf("restore: %+v", restored)
	}
	f, _ := e.fs.GetFile(ctx, w.p, id)
	cs, _ := e.fs.Chunks(ctx, f.Manifest, 0, 10)
	if f.Version != 3 || f.Size != sizeFor(2) || !slices.Equal(cs, []string{hashA, hashB}) {
		t.Errorf("file did not take the old content back: %+v %v", f, cs)
	}
	if vs, _ := e.fs.ListFileVersions(ctx, w.p, id); len(vs) != 3 {
		t.Errorf("history must be kept: %v", versionNumbers(vs))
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
	if cur.Version != 1 || cur.Size != sizeFor(7) || cur.Manifest.Chunks() != 7 {
		t.Errorf("copy of current: %+v", cur)
	}
	if vs, _ := e.fs.ListFileVersions(ctx, w.p, cur.ID); len(vs) != 1 || vs[0].Name != "" {
		t.Errorf("a copy starts a fresh history: %+v", vs)
	}
	if cs, err := e.fs.Chunks(ctx, cur.Manifest, 0, 100); err != nil || len(cs) != 7 || cs[0] != hashN(10) {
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
	// Numbers are never reused.
	v3 := e.commit(t, w, id, v2.ID, "", 20, 1)
	if v3.Number != 3 {
		t.Errorf("number reused: %d", v3.Number)
	}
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
