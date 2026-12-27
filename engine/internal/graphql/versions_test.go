package graphql

import (
	"strings"
	"testing"

	"platrium/internal/fstransfer/transfertest"
)

func TestFileVersionsThroughGraphQL(t *testing.T) {
	h := newHarness(t)
	ctx := h.as(h.alice)
	alice, err := h.r.Actors.Principal(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// The file starts at version 1, and a listing already knows it.
	items, err := h.q().FolderContents(ctx, h.docs, nil, nil, nil, nil)
	if err != nil || len(items.Edges) != 1 {
		t.Fatalf("listing: %+v, %v", items, err)
	}
	listed := items.Edges[0].Node.(*File)
	if listed.VersionID == "" {
		t.Fatalf("listed file has no version: %+v", listed)
	}

	// Upload a second version through the domain layer, as the REST commit does.
	v2, err := transfertest.CommitVersion(ctx, h.tr, transfertest.VersionParams{
		Actor: alice, FileID: h.file, Size: 1, MimeType: "text/plain",
		HexHashes: []string{strings.Repeat("bb", 32)}, BaseVersionID: listed.VersionID, VersionName: "Draft 2",
	})
	if err != nil {
		t.Fatal(err)
	}

	f := &fileResolver{h.r}
	versions, err := f.Versions(ctx, &File{ID: h.file})
	if err != nil || len(versions) != 2 {
		t.Fatalf("versions: %+v, %v", versions, err)
	}
	if got := versions[0]; got.ID != v2.ID || got.Name == nil || *got.Name != "Draft 2" || !got.IsCurrent || got.CreatedBy == nil {
		t.Errorf("newest version: %+v", got)
	}
	if got := versions[1]; got.ID != listed.VersionID || got.Name != nil || got.IsCurrent {
		t.Errorf("oldest version: %+v", got)
	}

	if versions[0].ReplacedUnseen || versions[1].ReplacedUnseen {
		t.Error("a version is marked although each save was based on the one before")
	}

	// Name and unname a version.
	named, err := h.m().RenameFileVersion(ctx, h.file, listed.VersionID, ptr("Original"))
	if err != nil || named.Name == nil || *named.Name != "Original" {
		t.Fatalf("rename: %+v, %v", named, err)
	}
	cleared, err := h.m().RenameFileVersion(ctx, h.file, listed.VersionID, nil)
	if err != nil || cleared.Name != nil {
		t.Fatalf("clear: %+v, %v", cleared, err)
	}

	// Copy from the old version, then from the default (current) one.
	fromOld, err := h.m().CopyFile(ctx, h.file, h.drive, "old.txt", ptr(listed.VersionID))
	if err != nil || fromOld.ParentID != h.drive {
		t.Fatalf("copy of v1: %+v, %v", fromOld, err)
	}
	fromCurrent, err := h.m().CopyFile(ctx, h.file, h.drive, "new.txt", nil)
	if err != nil {
		t.Fatalf("copy of current: %+v, %v", fromCurrent, err)
	}

	// Restore makes a third version; deleting is refused for the current one.
	restored, err := h.m().RestoreFileVersion(ctx, h.file, listed.VersionID, ptr("Back"))
	if err != nil || !restored.IsCurrent {
		t.Fatalf("restore: %+v, %v", restored, err)
	}
	if _, err := h.m().DeleteFileVersion(ctx, h.file, restored.ID); code(err) == "" {
		t.Errorf("deleting the current version must fail with a code: %v", err)
	}
	if ok, err := h.m().DeleteFileVersion(ctx, h.file, v2.ID); err != nil || !ok {
		t.Errorf("delete: %v, %v", ok, err)
	}

	// Bob cannot see any of it.
	if _, err := f.Versions(h.as(h.bob), &File{ID: h.file}); err == nil {
		t.Error("a user without access listed versions")
	}
	// A public visitor gets no history, not an error.
	if vs, err := f.Versions(anonymous(), &File{ID: h.file}); err != nil || len(vs) != 0 {
		t.Errorf("anonymous: %v, %v", vs, err)
	}
}
