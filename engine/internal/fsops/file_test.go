package fsops_test

import (
	"context"
	"errors"
	"testing"

	"platrium/internal/fsops"
	"platrium/internal/fstransfer/transfertest"
)

func TestCreateAndGetFile(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")

	id := e.file(t, w, w.drive.ID, "a.txt", hashA, hashB)
	got, err := e.fs.GetFile(ctx, w.p, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "a.txt" || got.Size != sizeFor(2) || got.MimeType != "text/plain" || got.Manifest.Chunks() != 2 || got.Version != 1 {
		t.Fatalf("unexpected file: %+v", got)
	}

	empty := e.file(t, w, w.drive.ID, "empty")
	if got, _ := e.fs.GetFile(ctx, w.p, empty); got == nil || got.Manifest.Chunks() != 0 || got.Size != 0 {
		t.Fatalf("empty file is an empty manifest: %+v", got)
	}

	if _, err := e.fs.GetFile(ctx, w.p, w.drive.ID); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("a folder is not a file: %v", err)
	}
	if _, err := transfertest.CreateFile(ctx, e.tr, transfertest.FileParams{Actor: w.p, ParentID: id, Name: "x"}); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("a file cannot be a parent: %v", err)
	}
	if _, err := transfertest.CreateFile(ctx, e.tr, transfertest.FileParams{Actor: w.p, ParentID: w.drive.ID, Name: "x", HexHashes: []string{"zz"}}); !errors.Is(err, fsops.ErrInvalid) {
		t.Errorf("invalid hex hash: %v", err)
	}
}

func TestFileTenantIsolation(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	a := e.newWorld(t, "acme")
	b := e.newWorld(t, "other")
	id := e.file(t, a, a.drive.ID, "secret.txt", hashA)

	if _, err := e.fs.GetFile(ctx, b.p, id); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("GetFile across tenants: %v", err)
	}
	if _, err := transfertest.CreateFile(ctx, e.tr, transfertest.FileParams{Actor: b.p, ParentID: a.drive.ID, Name: "x"}); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("CreateFile under another tenant's folder: %v", err)
	}
	if _, err := e.fs.CopyFile(ctx, b.p, id, "", b.drive.ID, "stolen"); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("copying another tenant's file: %v", err)
	}
	if _, err := e.fs.CopyFile(ctx, a.p, id, "", b.drive.ID, "leaked"); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("copying into another tenant's folder: %v", err)
	}
}

func TestCopyFile(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	dest := e.folder(t, w, w.drive.ID, "dest")
	id := e.file(t, w, w.drive.ID, "a.txt", hashA)

	cp, err := e.fs.CopyFile(ctx, w.p, id, "", dest.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if cp.ID == id || cp.Name != "a.txt" || cp.Size != sizeFor(1) || cp.Manifest.Chunks() != 1 || cp.Version != 1 {
		t.Fatalf("unexpected copy: %+v", cp)
	}
	if item, _ := e.fs.GetItem(ctx, w.p, cp.ID); item == nil || item.ParentID == nil || *item.ParentID != dest.ID {
		t.Fatalf("copy not under destination: %+v", item)
	}

	renamed, err := e.fs.CopyFile(ctx, w.p, id, "", dest.ID, "b.txt")
	if err != nil || renamed.Name != "b.txt" {
		t.Fatalf("copy with new name: %+v %v", renamed, err)
	}
	if _, err := e.fs.CopyFile(ctx, w.p, id, "", id, ""); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("a file is not a valid destination: %v", err)
	}
}

func TestCreateFileRejectsWrongGeometry(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")

	for name, tc := range map[string]struct {
		size   int64
		hashes []string
	}{
		"too few chunks":  {size: fsops.ChunkSize + 1, hashes: []string{hashA}},
		"too many chunks": {size: 1, hashes: []string{hashA, hashB}},
		"empty but sized": {size: 1},
		"chunks no size":  {size: 0, hashes: []string{hashA}},
	} {
		_, err := transfertest.CreateFile(ctx, e.tr, transfertest.FileParams{Actor: w.p, ParentID: w.drive.ID, Name: name, Size: tc.size, HexHashes: tc.hashes})
		if !errors.Is(err, fsops.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if items, _ := e.fs.GetFolderContents(ctx, w.p, w.drive.ID, 10, ""); len(items) != 0 {
		t.Errorf("a rejected file left %d rows behind", len(items))
	}
}
