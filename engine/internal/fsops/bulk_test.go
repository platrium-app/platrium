package fsops_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"platrium/internal/authz"
	"platrium/internal/fsops"
)

func TestTrashAndRestoreSeveralItems(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	docs := e.folder(t, w, w.drive.ID, "docs")
	inside := e.file(t, w, docs.ID, "a.txt", hashA)
	other := e.file(t, w, w.drive.ID, "b.txt", hashA)
	stranger := e.newWorld(t, "other")
	theirs := e.file(t, stranger, stranger.drive.ID, "c.txt", hashA)

	// Those that can't be deleted don't hold up the others.
	parents, failed, err := e.fs.TrashItems(ctx, w.p, []string{w.drive.ID, theirs, inside, other, other, "nope"})
	if err != nil || len(failed) != 3 || parents[inside] != docs.ID || parents[other] != w.drive.ID {
		t.Fatalf("trash: %v, %v, %v", parents, failed, err)
	}
	wantErr(t, "the drive", failed[w.drive.ID], fsops.ErrInvalid)
	wantErr(t, "another organization's", failed[theirs], fsops.ErrNotFound)
	wantErr(t, "unknown", failed["nope"], fsops.ErrNotFound)
	if _, err := e.fs.GetItem(ctx, stranger.p, theirs); err != nil {
		t.Errorf("the other organization's file: %v", err)
	}
	e.trash(t, w.p, docs.ID)

	// A file goes back into its folder when both are restored, whichever comes first.
	failed, err = e.fs.RestoreItems(ctx, w.p, []string{inside, theirs, docs.ID, inside, other})
	if err != nil || len(failed) != 1 {
		t.Fatalf("restore: %v, %v", failed, err)
	}
	wantErr(t, "restoring another organization's", failed[theirs], fsops.ErrNotFound)
	if got, err := e.fs.GetItem(ctx, w.p, inside); err != nil || *got.ParentID != docs.ID {
		t.Errorf("the file inside: %+v, %v", got, err)
	}
	if ids := e.trashIDs(t, w.p, w.drive.ID); len(ids) != 0 {
		t.Errorf("trash after restoring: %v", ids)
	}
}

func TestBulkLimits(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	ids := make([]string, fsops.MaxBulk+1)
	for i := range ids {
		ids[i] = fmt.Sprint("x", i)
	}
	_, _, err := e.fs.TrashItems(ctx, w.p, ids)
	wantErr(t, "too many", err, fsops.ErrInvalid)
	_, err = e.fs.RestoreItems(ctx, w.p, ids)
	wantErr(t, "restoring too many", err, fsops.ErrInvalid)
	_, _, err = e.fs.TrashItems(ctx, authz.Principal{}, ids[:1])
	wantErr(t, "signed out", err, fsops.ErrForbidden)
	if _, failed, err := e.fs.TrashItems(ctx, w.p, nil); err != nil || len(failed) != 0 {
		t.Errorf("nothing: %v, %v", failed, err)
	}

	full := make([]string, fsops.MaxBulk)
	for i := range full {
		full[i] = e.folder(t, w, w.drive.ID, fmt.Sprint("f", i)).ID
	}
	if _, failed, err := e.fs.TrashItems(ctx, w.p, full); err != nil || len(failed) != 0 {
		t.Fatalf("a full call: %v, %v", failed, err)
	}
	if got := e.trashIDs(t, w.p, w.drive.ID); len(got) != len(full) || !slices.Contains(got, full[0]) {
		t.Errorf("trash: %d items", len(got))
	}
}

func TestDeleteSeveralItemsForever(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	a := e.file(t, w, w.drive.ID, "a.txt", hashA)
	b := e.folder(t, w, w.drive.ID, "b").ID
	kept := e.file(t, w, w.drive.ID, "kept.txt", hashA)
	e.trash(t, w.p, a)
	e.trash(t, w.p, b)

	failed, err := e.fs.DeleteForever(ctx, w.p, []string{a, kept, b, a})
	if err != nil || len(failed) != 1 {
		t.Fatalf("delete forever: %v, %v", failed, err)
	}
	wantErr(t, "not in the trash", failed[kept], fsops.ErrNotFound)
	if ids := e.trashIDs(t, w.p, w.drive.ID); len(ids) != 0 {
		t.Errorf("trash: %v", ids)
	}
	if _, err := e.fs.GetItem(ctx, w.p, kept); err != nil {
		t.Errorf("what wasn't in the trash: %v", err)
	}
}
