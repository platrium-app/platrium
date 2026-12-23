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
	"platrium/internal/fstransfer"
	"platrium/internal/infra/db/ent/driveitem"
)

func (e *env) trash(t *testing.T, p authz.Principal, id string) {
	t.Helper()
	if _, err := e.fs.TrashItem(context.Background(), p, id); err != nil {
		t.Fatalf("trash: %v", err)
	}
}

// trashIDs lists a drive's trash one item at a time, so paging is covered too.
func (e *env) trashIDs(t *testing.T, p authz.Principal, driveID string) []string {
	t.Helper()
	ids := []string{}
	for after := ""; ; {
		page, err := e.fs.ListTrash(context.Background(), p, driveID, 1, after)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			return ids
		}
		after = page[0].Item.ID
		ids = append(ids, after)
	}
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: want %v, got %v", what, want, err)
	}
}

func TestTrashAndRestoreAFolder(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	bob := e.member(t, w, "bob")
	docs := e.folder(t, w, w.drive.ID, "docs")
	sub := e.folder(t, w, docs.ID, "sub")
	file := e.file(t, w, sub.ID, "a.txt", hashA)
	other := e.folder(t, w, w.drive.ID, "other")
	e.share(t, w, sub.ID, bob, authz.RoleViewer)
	before := time.Now().Add(-time.Second)

	parent, err := e.fs.TrashItem(ctx, w.p, docs.ID)
	if err != nil || parent != w.drive.ID {
		t.Fatalf("trash: %q, %v", parent, err)
	}

	// Nothing under it can be reached: not by the owner, not through a share further down.
	for _, id := range []string{docs.ID, sub.ID, file} {
		_, err := e.fs.GetItem(ctx, w.p, id)
		wantErr(t, "owner reads", err, fsops.ErrNotFound)
	}
	_, err = e.fs.GetItem(ctx, bob, file)
	wantErr(t, "bob reads", err, fsops.ErrNotFound)
	_, err = e.fs.GetFileForDownload(ctx, w.p, file, "")
	wantErr(t, "download", err, fsops.ErrNotFound)
	_, err = e.tr.ListForDownload(ctx, w.p, []fstransfer.DownloadSelection{{ID: docs.ID}}, "", 0)
	wantErr(t, "bulk download", err, fsops.ErrNotFound)
	_, err = e.fs.GetFolderContents(ctx, w.p, docs.ID, 10, "")
	wantErr(t, "list", err, fsops.ErrNotFound)
	_, err = e.fs.CreateFolder(ctx, w.p, sub.ID, "x")
	wantErr(t, "create inside", err, fsops.ErrNotFound)
	_, err = e.fs.RenameItem(ctx, w.p, docs.ID, "x")
	wantErr(t, "rename", err, fsops.ErrNotFound)
	_, err = e.fs.MoveItem(ctx, w.p, file, other.ID)
	wantErr(t, "move out", err, fsops.ErrNotFound)
	_, err = e.fs.MoveItem(ctx, w.p, other.ID, docs.ID)
	wantErr(t, "move in", err, fsops.ErrNotFound)
	_, err = e.fs.TrashItem(ctx, w.p, docs.ID)
	wantErr(t, "trash twice", err, fsops.ErrNotFound)

	// It is gone from its folder, and the count agrees with the list.
	items, err := e.fs.GetFolderContents(ctx, w.p, w.drive.ID, 10, "")
	if err != nil || len(items) != 1 || items[0].ID != other.ID {
		t.Fatalf("root: %+v, %v", items, err)
	}
	if n, err := e.fs.GetFolderContentsTotalCount(ctx, w.p, w.drive.ID); err != nil || n != 1 {
		t.Fatalf("count: %d, %v", n, err)
	}
	listing, err := e.tr.ListForDownload(ctx, w.p, []fstransfer.DownloadSelection{{ID: w.drive.ID}}, "", 0)
	if err != nil || listing.Skipped != 0 || len(listing.Entries) != 2 {
		t.Fatalf("downloading the drive: %+v, %v", listing, err)
	}

	// The trash shows what was deleted, not what was inside it.
	page, err := e.fs.ListTrash(ctx, w.p, w.drive.ID, 10, "")
	if err != nil || len(page) != 1 {
		t.Fatalf("trash: %+v, %v", page, err)
	}
	got := page[0]
	if got.Item.ID != docs.ID || got.TrashedBy != w.userID || got.PurgeAfter.Sub(got.TrashedAt) != fsops.DefaultTrashRetention {
		t.Errorf("trashed item: %+v", got)
	}
	if got.Item.Caps != authz.CapList|authz.CapView|authz.CapTrash|authz.CapDelete {
		t.Errorf("capabilities in the trash: %v", got.Item.Caps)
	}

	// Another device hears that it went away.
	changes, err := e.fs.GetFolderChanges(ctx, w.p, w.drive.ID, before)
	if err != nil {
		t.Fatal(err)
	}
	gone := slices.IndexFunc(changes, func(c fsops.FolderChange) bool { return c.ItemID == docs.ID })
	if gone < 0 || changes[gone].Item != nil {
		t.Errorf("changes: %+v", changes)
	}

	// Restoring brings back everything, the share included.
	restored, err := e.fs.RestoreItem(ctx, w.p, docs.ID)
	if err != nil || restored.ParentID == nil || *restored.ParentID != w.drive.ID {
		t.Fatalf("restore: %+v, %v", restored, err)
	}
	if _, err := e.fs.GetItem(ctx, bob, file); err != nil {
		t.Errorf("bob's share after restoring: %v", err)
	}
	if ids := e.trashIDs(t, w.p, w.drive.ID); len(ids) != 0 {
		t.Errorf("trash after restoring: %v", ids)
	}
	_, err = e.fs.RestoreItem(ctx, w.p, docs.ID)
	wantErr(t, "restore twice", err, fsops.ErrNotFound)
}

func TestWhoMayTrashAndRestore(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	stranger := e.newWorld(t, "other")
	docs := e.folder(t, w, w.drive.ID, "docs")
	viewer, editor := e.member(t, w, "vic"), e.member(t, w, "eve")
	e.share(t, w, docs.ID, viewer, authz.RoleViewer)
	e.share(t, w, docs.ID, editor, authz.RoleFullEditor)
	file := e.file(t, w, docs.ID, "a.txt", hashA)

	_, err := e.fs.TrashItem(ctx, w.p, w.drive.ID)
	wantErr(t, "a drive", err, fsops.ErrInvalid)
	_, err = e.fs.TrashItem(ctx, viewer, file)
	wantErr(t, "a viewer", err, fsops.ErrForbidden)
	_, err = e.fs.TrashItem(ctx, stranger.p, file)
	wantErr(t, "another tenant", err, fsops.ErrNotFound)
	_, err = e.fs.TrashItem(ctx, authz.Principal{}, file)
	wantErr(t, "signed out", err, fsops.ErrForbidden)

	e.trash(t, editor, file)
	// The editor and the owner see it in the trash; the others learn nothing.
	for name, p := range map[string]authz.Principal{"owner": w.p, "editor": editor} {
		if ids := e.trashIDs(t, p, w.drive.ID); !slices.Equal(ids, []string{file}) {
			t.Errorf("%s's trash: %v", name, ids)
		}
	}
	for name, p := range map[string]authz.Principal{"viewer": viewer, "stranger": stranger.p} {
		if ids := e.trashIDs(t, p, w.drive.ID); len(ids) != 0 {
			t.Errorf("%s's trash: %v", name, ids)
		}
		_, err := e.fs.RestoreItem(ctx, p, file)
		wantErr(t, name+" restores", err, fsops.ErrNotFound)
	}
	// An editor may bring it back, but not delete it for good.
	page, err := e.fs.ListTrash(ctx, editor, w.drive.ID, 1, "")
	if err != nil || page[0].Item.Caps.Has(authz.CapDelete) {
		t.Errorf("editor: %+v, %v", page, err)
	}
	if _, err := e.fs.RestoreItem(ctx, editor, file); err != nil {
		t.Errorf("editor restores: %v", err)
	}
}

func TestRestoreWhenTheFolderIsInTheTrash(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	a := e.folder(t, w, w.drive.ID, "a")
	b := e.folder(t, w, a.ID, "b")
	c := e.folder(t, w, b.ID, "c")
	file := e.file(t, w, c.ID, "f.txt", hashA)
	editor := e.member(t, w, "eve")
	e.share(t, w, c.ID, editor, authz.RoleFullEditor)

	e.trash(t, w.p, file)
	e.trash(t, w.p, b.ID)
	if ids := e.trashIDs(t, w.p, w.drive.ID); len(ids) != 2 {
		t.Fatalf("both are listed: %v", ids)
	}

	// The editor may restore it, but may not add things to the folder it would land in.
	_, err := e.fs.RestoreItem(ctx, editor, file)
	wantErr(t, "nowhere to put it", err, fsops.ErrConflict)

	// c is out of reach inside b, so the file goes to the nearest live folder, a.
	got, err := e.fs.RestoreItem(ctx, w.p, file)
	if err != nil || *got.ParentID != a.ID {
		t.Fatalf("restore: %+v, %v", got, err)
	}
	if _, err := e.fs.RestoreItem(ctx, w.p, b.ID); err != nil {
		t.Fatal(err)
	}
	if items, _ := e.fs.GetFolderContents(ctx, w.p, c.ID, 10, ""); len(items) != 0 {
		t.Errorf("the file moved, it is not in both: %+v", items)
	}
}

// What was in a restricted folder must not open up because it was restored somewhere else.
func TestRestoreOutOfARestrictedFolderStaysRestricted(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	team := e.folder(t, w, w.drive.ID, "team")
	secret := e.folder(t, w, team.ID, "secret")
	file := e.file(t, w, secret.ID, "f.txt", hashA)
	bob := e.member(t, w, "bob")
	e.share(t, w, team.ID, bob, authz.RoleFullEditor)
	if err := e.db.DriveItem.UpdateOneID(secret.ID).SetInheritPerms(false).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	e.trash(t, w.p, file)
	e.trash(t, w.p, secret.ID)
	if ids := e.trashIDs(t, bob, w.drive.ID); len(ids) != 0 {
		t.Errorf("bob sees restricted items in the trash: %v", ids)
	}
	got, err := e.fs.RestoreItem(ctx, w.p, file)
	if err != nil || *got.ParentID != team.ID {
		t.Fatalf("restore: %+v, %v", got, err)
	}
	_, err = e.fs.GetItem(ctx, bob, file)
	wantErr(t, "bob reads it", err, fsops.ErrNotFound)
}

// What decides is whether the deletion was initiated, not what time an engine
// thinks it is.
func TestNothingLeavesTheTrashOnceItsDeletionIsInitiated(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	saved, lost := e.file(t, w, w.drive.ID, "saved", hashA), e.folder(t, w, w.drive.ID, "lost").ID
	inside := e.file(t, w, lost, "inside", hashB)
	e.trash(t, w.p, saved)
	e.trash(t, w.p, inside)
	e.trash(t, w.p, lost)

	// Both expired. Until the purge takes them, they can still be saved.
	e.fs.TrashRetention = -time.Second
	if ids := e.trashIDs(t, w.p, w.drive.ID); len(ids) != 3 {
		t.Errorf("expired, not purged yet: %v", ids)
	}
	if _, err := e.fs.RestoreItem(ctx, w.p, saved); err != nil {
		t.Errorf("restoring what expired: %v", err)
	}

	// A purge that got no further than initiating it. This engine thinks there is
	// a lot of time left.
	e.db.DriveItem.UpdateOneID(lost).SetDeleteInitiatedAt(time.Now().UTC().Add(time.Hour)).ExecX(ctx)
	e.fs.TrashRetention = 24 * time.Hour
	if ids := e.trashIDs(t, w.p, w.drive.ID); !slices.Equal(ids, []string{inside}) {
		t.Errorf("trash: %v", ids)
	}
	_, err := e.fs.RestoreItem(ctx, w.p, lost)
	wantErr(t, "restore", err, fsops.ErrNotFound)
	_, err = e.fs.RestoreItem(ctx, w.p, inside)
	wantErr(t, "restore from inside", err, fsops.ErrConflict)

	if n := e.purge(t); n != 1 {
		t.Errorf("purged %d items, want the folder", n)
	}
	if _, err := e.fs.GetItem(ctx, w.p, saved); err != nil {
		t.Errorf("the restored file: %v", err)
	}
	if e.db.DriveItem.Query().Where(driveitem.IDIn(lost, inside)).ExistX(ctx) {
		t.Error("the folder is still there")
	}
}

// Restoring while the trash is purged gives back everything or nothing.
func TestRestoreRacesThePurge(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	e.fs.TrashRetention = -time.Second
	for i := range 10 {
		docs := e.folder(t, w, w.drive.ID, fmt.Sprint(i)).ID
		for j := range 5 {
			e.file(t, w, docs, fmt.Sprint(j), hashA)
		}
		e.trash(t, w.p, docs)
		var wg sync.WaitGroup
		var restored, purged error
		wg.Go(func() { _, purged = e.fs.PurgeTrash(ctx) })
		wg.Go(func() { _, restored = e.fs.RestoreItem(ctx, w.p, docs) })
		wg.Wait()
		if purged != nil {
			t.Fatalf("purge: %v", purged)
		}
		left := e.db.DriveItem.Query().Where(driveitem.Or(driveitem.ID(docs), driveitem.ParentID(docs))).CountX(ctx)
		want := 6
		if restored != nil {
			wantErr(t, "restore", restored, fsops.ErrNotFound)
			want = 0
		}
		if left != want {
			t.Fatalf("restore said %v, and %d of 6 rows are left", restored, left)
		}
	}
}
