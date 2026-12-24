package fsops_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/fstransfer/transfertest"
)

func (e *env) recent(t *testing.T, p authz.Principal, page int) []string {
	t.Helper()
	var out []string
	for after := ""; ; {
		files, err := e.fs.RecentFiles(t.Context(), p, page, after)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			what := "opened "
			if f.Edited {
				what = "edited "
			}
			out = append(out, what+f.Item.Name)
			after = f.Cursor
		}
		if len(files) < page {
			return out
		}
	}
}

func TestRecentFiles(t *testing.T) {
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	folder := e.folder(t, w, w.drive.ID, "docs")
	bob := e.member(t, w, "bob")
	e.share(t, w, folder.ID, bob, authz.RoleFullEditor)
	files := map[string]string{}
	for _, name := range []string{"a", "b", "c"} {
		files[name] = e.file(t, w, folder.ID, name, hashA)
	}
	expect := func(who authz.Principal, want ...string) {
		t.Helper()
		for _, page := range []int{1, 2, 50} {
			if got := e.recent(t, who, page); !slices.Equal(got, want) {
				t.Errorf("pages of %d: %q, want %q", page, got, want)
			}
		}
	}
	open := func(who authz.Principal, id string) error { return e.fs.NoteOpened(t.Context(), who, id) }
	expect(w.p) // adding files isn't editing them

	for _, name := range []string{"a", "b", "c", "a"} {
		if err := open(w.p, files[name]); err != nil {
			t.Fatal(err)
		}
	}
	expect(w.p, "opened a", "opened c", "opened b")
	expect(bob) // it is nobody else's business

	if _, err := transfertest.CommitVersion(t.Context(), e.tr, transfertest.VersionParams{
		Actor: bob, FileID: files["b"], Size: sizeFor(1), MimeType: "text/plain", HexHashes: []string{hashB}, Force: true,
	}); err != nil {
		t.Fatal(err)
	}
	expect(bob, "edited b")
	expect(w.p, "opened a", "opened c", "opened b")

	carol := e.member(t, w, "carol")
	if err := open(carol, files["a"]); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("opened without access: %v", err)
	}
	if err := open(w.p, folder.ID); !errors.Is(err, fsops.ErrInvalid) {
		t.Errorf("opened a folder: %v", err)
	}

	// What is in the trash or not shared any more is left out.
	if _, err := e.fs.TrashItem(t.Context(), w.p, files["c"]); err != nil {
		t.Fatal(err)
	}
	expect(w.p, "opened a", "opened b")
	if _, err := e.fs.TrashItem(t.Context(), w.p, folder.ID); err != nil {
		t.Fatal(err)
	}
	expect(bob)
	if _, err := e.fs.RecentFiles(t.Context(), w.p, 1, "x"); !errors.Is(err, fsops.ErrInvalid) {
		t.Errorf("bad cursor: %v", err)
	}
}

func TestRecentFilesAreForgotten(t *testing.T) {
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	for i := range 502 {
		if err := e.fs.NoteOpened(t.Context(), w.p, e.file(t, w, w.drive.ID, fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
	}
	got := e.recent(t, w.p, 100)
	if len(got) != 500 || got[0] != "opened 501" || got[499] != "opened 2" {
		t.Errorf("%d files, from %q to %q", len(got), got[0], got[len(got)-1])
	}
}
