package fsops_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/fileversion"
)

// purge purges what is to go now, and returns how many items that was.
func (e *env) purge(t *testing.T) int {
	t.Helper()
	n, err := e.fs.PurgeTrash(context.Background())
	if err != nil {
		t.Fatalf("purge: %v", err)
	}
	return n
}

func (e *env) deleteForever(p authz.Principal, id string) error {
	failed, err := e.fs.DeleteForever(context.Background(), p, []string{id})
	return cmp.Or(err, failed[id])
}

func TestDeleteForever(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	bob := e.member(t, w, "bob")
	docs := e.folder(t, w, w.drive.ID, "docs")
	sub := e.folder(t, w, docs.ID, "sub")
	inTrash := e.folder(t, w, docs.ID, "deleted earlier")
	files := []string{e.file(t, w, docs.ID, "a", hashA), e.file(t, w, sub.ID, "b", hashB), e.file(t, w, inTrash.ID, "c", hashA)}
	kept := e.file(t, w, w.drive.ID, "kept", hashA)
	e.share(t, w, sub.ID, bob, authz.RoleViewer)
	versions := e.db.FileVersion.Query().Where(fileversion.FileIDIn(files...)).AllX(ctx)

	wantErr(t, "not in the trash", e.deleteForever(w.p, docs.ID), fsops.ErrNotFound)
	e.trash(t, w.p, inTrash.ID)
	e.trash(t, w.p, docs.ID)
	wantErr(t, "a file inside it", e.deleteForever(w.p, files[0]), fsops.ErrNotFound)
	if n := e.purge(t); n != 0 {
		t.Fatalf("purged %d items that can still be restored", n)
	}

	if err := e.deleteForever(w.p, docs.ID); err != nil {
		t.Fatal(err)
	}
	wantErr(t, "twice", e.deleteForever(w.p, docs.ID), fsops.ErrNotFound)
	if slices.Contains(e.trashIDs(t, w.p, w.drive.ID), docs.ID) {
		t.Error("still in the trash")
	}
	_, err := e.fs.RestoreItem(ctx, w.p, docs.ID)
	wantErr(t, "restore", err, fsops.ErrNotFound)
	// The purge may already be at work in there, so nothing comes out half-emptied.
	_, err = e.fs.RestoreItem(ctx, w.p, inTrash.ID)
	wantErr(t, "restore from inside", err, fsops.ErrConflict)

	if n := e.purge(t); n != 1 {
		t.Errorf("purged %d items, want 1", n)
	}
	left := e.db.DriveItem.Query().Order(driveitem.ByID()).IDsX(ctx)
	if want := []string{w.drive.ID, kept}; !sameSet(left, want) {
		t.Errorf("left %v, want %v", left, want)
	}
	if n := e.db.Grant.Query().CountX(ctx); n != 0 {
		t.Errorf("%d grants left", n)
	}
	if n := e.db.FileVersion.Query().CountX(ctx); n != 1 {
		t.Errorf("%d versions left, want the kept file's", n)
	}
	for _, v := range versions {
		r, err := e.db.PurgedVersion.Get(ctx, v.ID)
		if err != nil {
			t.Fatalf("version %s left no record: %v", v.ID, err)
		}
		if r.TenantID != w.tenantID || string(r.Manifest) != string(v.Manifest) || r.ChunkCount != v.ChunkCount {
			t.Errorf("record %+v of version %+v", r, v)
		}
	}
	if n := e.purge(t); n != 0 {
		t.Errorf("a second purge found %d items", n)
	}
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func TestWhoMayDeleteForever(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	editor := e.member(t, w, "editor")
	stranger := e.member(t, w, "stranger")
	docs := e.folder(t, w, w.drive.ID, "docs")
	e.share(t, w, docs.ID, editor, authz.RoleFullEditor)

	// An editor's own upload is still in the owner's drive.
	theirs, err := e.fs.CreateFolder(ctx, editor, docs.ID, "theirs")
	if err != nil {
		t.Fatal(err)
	}
	e.trash(t, editor, theirs.ID)
	wantErr(t, "editor", e.deleteForever(editor, theirs.ID), fsops.ErrForbidden)
	wantErr(t, "stranger", e.deleteForever(stranger, theirs.ID), fsops.ErrNotFound)
	if err := e.deleteForever(w.p, theirs.ID); err != nil {
		t.Errorf("the drive's owner: %v", err)
	}
	wantErr(t, "the drive itself", e.deleteForever(w.p, w.drive.ID), fsops.ErrNotFound)
}

// More files in a folder, and more versions of a file, than one transaction takes.
func TestPurgeWorksInBatches(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	docs := e.folder(t, w, w.drive.ID, "docs")
	file := e.file(t, w, docs.ID, "many versions", hashA)
	v := e.db.FileVersion.Query().Where(fileversion.FileID(file)).OnlyX(ctx)
	const n = 450
	for i := range n {
		e.db.DriveItem.Create().SetTenantID(w.tenantID).SetDriveID(w.drive.ID).SetParentID(docs.ID).
			SetKind(driveitem.KindFILE).SetName(fmt.Sprint(i)).SetSize(0).SetMimeType("text/plain").SaveX(db.Unguarded(ctx))
		e.db.FileVersion.Create().SetTenantID(w.tenantID).SetFileID(file).SetSize(v.Size).
			SetMimeType(v.MimeType).SetChunkCount(v.ChunkCount).SetManifest(v.Manifest).SaveX(db.Unguarded(ctx))
	}
	e.db.Drive.UpdateOneID(w.drive.ID).AddVersionsUsed(n * v.Size).ExecX(ctx)
	e.trash(t, w.p, docs.ID)
	if err := e.deleteForever(w.p, docs.ID); err != nil {
		t.Fatal(err)
	}
	e.purge(t)
	e.wantStorage(t, w.drive.ID, 0, 0)
	if left := e.db.DriveItem.Query().CountX(ctx); left != 1 {
		t.Errorf("%d items left, want the drive's root", left)
	}
	if got := e.db.PurgedVersion.Query().CountX(ctx); got != n+1 {
		t.Errorf("%d versions recorded, want %d", got, n+1)
	}
}

func TestDeletingAVersionRecordsIt(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	file := e.file(t, w, w.drive.ID, "f", hashA)
	old := e.db.FileVersion.Query().OnlyX(ctx)
	if _, err := e.fs.RestoreFileVersion(ctx, w.p, file, old.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.fs.DeleteFileVersion(ctx, w.p, file, old.ID); err != nil {
		t.Fatal(err)
	}
	if r := e.db.PurgedVersion.Query().OnlyX(ctx); r.ID != old.ID {
		t.Errorf("recorded %s, want %s", r.ID, old.ID)
	}
}

// More items than one page holds, most of them due at the same moment. None may be
// passed over, and those that fail are tried once and then left for the next run.
func TestPurgePagesThroughWhatIsDue(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	const n = 450
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	for i := range n {
		due := at
		if i%10 == 0 {
			due = at.Add(-time.Duration(i) * time.Second)
		}
		e.db.DriveItem.Create().SetTenantID(w.tenantID).SetDriveID(w.drive.ID).SetParentID(w.drive.ID).
			SetKind(driveitem.KindFILE).SetName(fmt.Sprint(i)).SetSize(0).SetMimeType("text/plain").
			SetTrashedAt(at.Add(-time.Hour)).SetTrashedBy(w.userID).SetDeleteInitiatedAt(due).SaveX(db.Unguarded(ctx))
	}

	broken, tries := true, 0
	e.db.DriveItem.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			if broken && m.Op().Is(ent.OpDelete) {
				tries++
				return nil, errors.New("broken")
			}
			return next.Mutate(ctx, m)
		})
	})
	if got, err := e.fs.PurgeTrash(ctx); err == nil || got != 0 || tries != n {
		t.Fatalf("while deleting fails: %d purged, %d tries, error %v", got, tries, err != nil)
	}
	broken = false
	if got := e.purge(t); got != n {
		t.Errorf("purged %d, want %d", got, n)
	}
}
