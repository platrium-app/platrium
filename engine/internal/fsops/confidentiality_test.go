package fsops_test

import (
	"errors"
	"fmt"
	"testing"

	"platrium/internal/authz"
	"platrium/internal/fsops"
)

func (e *env) tag(t *testing.T, w world, name string) *fsops.Tag {
	t.Helper()
	tag, err := e.fs.CreateTag(t.Context(), w.tenantID, fsops.TagInput{Name: name, Color: fsops.Red})
	if err != nil {
		t.Fatal(err)
	}
	return tag
}

func (e *env) setTag(t *testing.T, p authz.Principal, itemID string, tag *fsops.Tag) {
	t.Helper()
	id := ""
	if tag != nil {
		id = tag.ID
	}
	if _, err := e.fs.SetConfidentiality(t.Context(), p, itemID, id); err != nil {
		t.Fatal(err)
	}
}

func labels(l fsops.Labels) string {
	name := func(t *fsops.Tag) string {
		if t == nil {
			return "none"
		}
		return t.Name
	}
	return name(l.Tag) + ", own " + name(l.Own)
}

// expectLabels asks for an item in every way there is.
func (e *env) expectLabels(t *testing.T, p authz.Principal, itemID, want string) {
	t.Helper()
	item, err := e.fs.GetItem(t.Context(), p, itemID)
	if err != nil {
		t.Fatal(err)
	}
	if got := labels(item.Labels); got != want {
		t.Errorf("item %s: %s, want %s", item.Name, got, want)
	}
	items, err := e.fs.GetItems(t.Context(), p, []string{itemID})
	if err != nil || len(items) != 1 || labels(items[0].Labels) != want {
		t.Errorf("items %s: %v, %v, want %s", item.Name, items, err, want)
	}
	if item.ParentID == nil {
		return
	}
	listed, err := e.fs.GetFolderContents(t.Context(), p, *item.ParentID, fsops.Listing{Limit: 100})
	if errors.Is(err, fsops.ErrNotFound) {
		return // the folder isn't shared
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range listed {
		if it.ID == itemID && labels(it.Labels) != want {
			t.Errorf("listed %s: %s, want %s", it.Name, labels(it.Labels), want)
		}
	}
}

func TestFoldersPassTheirTagOn(t *testing.T) {
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	outer := e.folder(t, w, w.drive.ID, "outer")
	inner := e.folder(t, w, outer.ID, "inner")
	file := e.file(t, w, inner.ID, "a.txt")
	e.expectLabels(t, w.p, file, "none, own none")
	internal, secret := e.tag(t, w, "Internal"), e.tag(t, w, "Secret")
	e.expectLabels(t, w.p, file, "none, own none")

	e.setTag(t, w.p, outer.ID, internal)
	e.expectLabels(t, w.p, outer.ID, "Internal, own Internal")
	e.expectLabels(t, w.p, file, "Internal, own none")

	e.setTag(t, w.p, inner.ID, secret)
	e.expectLabels(t, w.p, file, "Secret, own none")
	// What the item says itself can't make it less than its folder.
	e.setTag(t, w.p, file, internal)
	e.expectLabels(t, w.p, file, "Secret, own Internal")

	// Somebody who only sees the file learns how confidential it is too.
	bob := e.member(t, w, "bob")
	e.share(t, w, file, bob, authz.RoleViewer)
	e.expectLabels(t, bob, file, "Secret, own Internal")

	e.setTag(t, w.p, inner.ID, nil)
	e.expectLabels(t, w.p, file, "Internal, own Internal")

	// What is new says it right away.
	if f := e.folder(t, w, inner.ID, "new"); labels(f.Labels) != "Internal, own none" {
		t.Errorf("new folder: %s", labels(f.Labels))
	}
	path, err := e.fs.GetItemPath(t.Context(), w.p, file)
	if err != nil || len(path) != 3 || labels(path[0].Labels) != "none, own none" || labels(path[2].Labels) != "Internal, own none" {
		t.Errorf("path: %v, %v", path, err)
	}

	// A whole drive can have one.
	e.setTag(t, w.p, w.drive.ID, secret)
	e.expectLabels(t, w.p, file, "Secret, own Internal")
	drives, err := e.fs.GetUserDrives(t.Context(), w.p)
	if err != nil || labels(drives[0].Labels) != "Secret, own Secret" {
		t.Errorf("drive: %v, %v", drives, err)
	}

	// The order says which is more confidential.
	if _, err := e.fs.OrderTags(t.Context(), w.tenantID, []string{secret.ID, internal.ID}); err != nil {
		t.Fatal(err)
	}
	e.expectLabels(t, w.p, file, "Internal, own Internal")
	if err := e.fs.DeleteTag(t.Context(), w.tenantID, internal.ID); err != nil {
		t.Fatal(err)
	}
	e.expectLabels(t, w.p, file, "Secret, own none")
}

func TestWhoMayLowerATag(t *testing.T) {
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	other := e.newWorld(t, "other")
	file := e.file(t, w, w.drive.ID, "a.txt")
	viewer, editor := e.member(t, w, "viewer"), e.member(t, w, "editor")
	e.share(t, w, file, viewer, authz.RoleViewer)
	e.share(t, w, file, editor, authz.RoleFullEditor)
	low, high, foreign := e.tag(t, w, "low"), e.tag(t, w, "high"), e.tag(t, other, "low")

	try := func(p authz.Principal, id string, want error) {
		t.Helper()
		if _, err := e.fs.SetConfidentiality(t.Context(), p, file, id); !errors.Is(err, want) {
			t.Errorf("got %v, want %v", err, want)
		}
	}
	try(viewer, low.ID, fsops.ErrForbidden)
	try(other.p, foreign.ID, fsops.ErrNotFound)
	try(editor, foreign.ID, fsops.ErrNotFound)
	try(editor, low.ID, nil)
	try(editor, high.ID, nil)
	try(editor, high.ID, nil)
	try(editor, low.ID, fsops.ErrForbidden)
	try(editor, "", fsops.ErrForbidden)
	e.expectLabels(t, w.p, file, "high, own high")
	try(w.p, low.ID, nil)
	try(w.p, "", nil)
	e.expectLabels(t, w.p, file, "none, own none")
}

// Moving something out of a confidential folder isn't a way around who may lower a tag.
func TestTagsStayWhenItemsMove(t *testing.T) {
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	open := e.folder(t, w, w.drive.ID, "open")
	secrets := e.folder(t, w, w.drive.ID, "secrets")
	sub := e.folder(t, w, secrets.ID, "sub")
	file := e.file(t, w, sub.ID, "a.txt")
	low, high := e.tag(t, w, "low"), e.tag(t, w, "high")
	e.setTag(t, w.p, open.ID, low)
	e.setTag(t, w.p, secrets.ID, high)

	copied, err := e.fs.CopyFile(t.Context(), w.p, file, "", open.ID, "")
	if err != nil || labels(copied.Labels) != "high, own high" {
		t.Fatalf("copy: %+v, %v", copied, err)
	}
	e.expectLabels(t, w.p, copied.ID, "high, own high")
	if copied, err = e.fs.CopyFile(t.Context(), w.p, file, "", secrets.ID, ""); err != nil || labels(copied.Labels) != "high, own none" {
		t.Errorf("copy to as confidential a folder: %+v, %v", copied, err)
	}

	move := func(id, to, want string) {
		t.Helper()
		moved, err := e.fs.MoveItem(t.Context(), w.p, id, to)
		if err != nil {
			t.Fatal(err)
		}
		if got := labels(moved.Labels); got != want {
			t.Errorf("moved: %s, want %s", got, want)
		}
	}
	move(file, secrets.ID, "high, own none")
	move(file, open.ID, "high, own high")
	plain := e.file(t, w, w.drive.ID, "plain.txt")
	move(plain, open.ID, "low, own none")
	move(plain, w.drive.ID, "low, own low")

	// Its folder is in the trash, so it goes to one that says nothing.
	lost := e.file(t, w, sub.ID, "lost.txt")
	for _, id := range []string{lost, secrets.ID} {
		if _, err := e.fs.TrashItem(t.Context(), w.p, id); err != nil {
			t.Fatal(err)
		}
	}
	trash, err := e.fs.ListTrash(t.Context(), w.p, w.drive.ID, 10, "")
	if err != nil || len(trash) != 2 {
		t.Fatalf("trash: %v, %v", trash, err)
	}
	for _, it := range trash {
		if it.Item.Labels.Tag == nil || it.Item.Labels.Tag.Name != "high" {
			t.Errorf("%s in the trash: %s", it.Item.Name, labels(it.Item.Labels))
		}
	}
	back, err := e.fs.RestoreItem(t.Context(), w.p, lost)
	if err != nil || labels(back.Labels) != "high, own high" {
		t.Errorf("restored: %+v, %v", back, err)
	}
}

func TestManagingTags(t *testing.T) {
	e := newEnv(t)
	w, other := e.newWorld(t, "acme"), e.newWorld(t, "other")
	ctx := t.Context()
	a, b := e.tag(t, w, " Internal "), e.tag(t, w, "Secret")
	if a.Name != "Internal" {
		t.Errorf("name: %q", a.Name)
	}
	e.tag(t, other, "internal") // tenants don't share names

	for _, in := range []fsops.TagInput{{Name: " ", Color: fsops.Red}, {Name: "x"}, {Name: "x", Color: "BEIGE"}} {
		if _, err := e.fs.CreateTag(ctx, w.tenantID, in); !errors.Is(err, fsops.ErrInvalid) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	if _, err := e.fs.CreateTag(ctx, w.tenantID, fsops.TagInput{Name: "INTERNAL", Color: fsops.Red}); !errors.Is(err, fsops.ErrConflict) {
		t.Errorf("same name: %v", err)
	}
	if _, err := e.fs.UpdateTag(ctx, w.tenantID, a.ID, fsops.TagInput{Name: "secret", Color: fsops.Red}); !errors.Is(err, fsops.ErrConflict) {
		t.Errorf("renamed to the same name: %v", err)
	}
	if got, err := e.fs.UpdateTag(ctx, w.tenantID, a.ID, fsops.TagInput{Name: "internal", Description: "Us", Color: fsops.Blue}); err != nil || got.Color != fsops.Blue || got.Description != "Us" {
		t.Errorf("update: %+v, %v", got, err)
	}
	if _, err := e.fs.UpdateTag(ctx, other.tenantID, a.ID, fsops.TagInput{Name: "mine", Color: fsops.Red}); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("another tenant's: %v", err)
	}
	if err := e.fs.DeleteTag(ctx, other.tenantID, a.ID); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("deleting another tenant's: %v", err)
	}
	for _, ids := range [][]string{{a.ID}, {a.ID, a.ID}, {a.ID, b.ID, "x"}} {
		if _, err := e.fs.OrderTags(ctx, w.tenantID, ids); !errors.Is(err, fsops.ErrConflict) {
			t.Errorf("order %v: %v", ids, err)
		}
	}
	if got, err := e.fs.OrderTags(ctx, w.tenantID, []string{b.ID, a.ID}); err != nil || len(got) != 2 || got[0].ID != b.ID {
		t.Errorf("order: %v, %v", got, err)
	}
	for i := range 48 {
		e.tag(t, w, fmt.Sprint(i))
	}
	if _, err := e.fs.CreateTag(ctx, w.tenantID, fsops.TagInput{Name: "too many", Color: fsops.Red}); !errors.Is(err, fsops.ErrInvalid) {
		t.Errorf("too many: %v", err)
	}
}

func TestFolderColor(t *testing.T) {
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	folder := e.folder(t, w, w.drive.ID, "docs")
	file := e.file(t, w, folder.ID, "a.txt")
	viewer, editor := e.member(t, w, "viewer"), e.member(t, w, "editor")
	e.share(t, w, folder.ID, viewer, authz.RoleViewer)
	e.share(t, w, folder.ID, editor, authz.RoleFullEditor)

	for _, c := range []struct {
		p     authz.Principal
		id    string
		color fsops.Color
		want  error
	}{
		{viewer, folder.ID, fsops.Red, fsops.ErrForbidden},
		{w.p, file, fsops.Red, fsops.ErrInvalid},
		{w.p, w.drive.ID, fsops.Red, fsops.ErrInvalid},
		{w.p, folder.ID, "BEIGE", fsops.ErrInvalid},
		{editor, folder.ID, fsops.Red, nil},
	} {
		if _, err := e.fs.SetFolderColor(t.Context(), c.p, c.id, c.color); !errors.Is(err, c.want) {
			t.Errorf("%s on %s: %v, want %v", c.color, c.id, err, c.want)
		}
	}
	if got, err := e.fs.GetItem(t.Context(), viewer, folder.ID); err != nil || got.Color != fsops.Red {
		t.Errorf("others see %+v, %v", got, err)
	}
	if got, err := e.fs.SetFolderColor(t.Context(), w.p, folder.ID, ""); err != nil || got.Color != "" {
		t.Errorf("cleared: %+v, %v", got, err)
	}
}

// A tag changes how confidential everything in a folder is, so apps look at all of it again.
func TestFeedTellsOfTagsAndColors(t *testing.T) {
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	folder := e.folder(t, w, w.drive.ID, "docs")
	e.file(t, w, folder.ID, "a.txt")
	tag := e.tag(t, w, "Secret")
	roots, err := e.fs.FeedRoots(t.Context(), w.p)
	if err != nil {
		t.Fatal(err)
	}
	token := roots[0].Token
	expect := func(what string, relist bool) {
		t.Helper()
		page, err := e.fs.FeedChanges(t.Context(), w.p, w.drive.ID, token, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Entries) != 1 || page.Entries[0].ItemID != folder.ID || page.Entries[0].Relist != relist {
			t.Errorf("%s: %+v", what, page.Entries)
		}
		token = page.Next
	}
	if _, err := e.fs.SetFolderColor(t.Context(), w.p, folder.ID, fsops.Blue); err != nil {
		t.Fatal(err)
	}
	expect("a color", false)
	e.setTag(t, w.p, folder.ID, tag)
	expect("a tag", true)
	e.setTag(t, w.p, folder.ID, nil)
	expect("no tag", true)
}
