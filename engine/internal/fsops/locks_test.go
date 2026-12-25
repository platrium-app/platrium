package fsops_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/fstransfer"
	"platrium/internal/fstransfer/transfertest"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent/filelock"
	"platrium/internal/infra/db/ent/fileversion"
)

type lockEnv struct {
	*env
	w  world
	id string
}

func newLockEnv(t *testing.T) *lockEnv {
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	return &lockEnv{env: e, w: w, id: e.file(t, w, w.drive.ID, "a.txt", hashA)}
}

func (e *lockEnv) take(p authz.Principal, id, replaces string) (*fsops.FileLock, error) {
	return e.fs.TakeLock(context.Background(), p, fsops.LockRequest{FileID: e.id, LockID: id, Replaces: replaces, Holder: "Editor"})
}

func (e *lockEnv) mustTake(t *testing.T, id, replaces string) *fsops.FileLock {
	t.Helper()
	l, err := e.take(e.w.p, id, replaces)
	if err != nil {
		t.Fatalf("take %q: %v", id, err)
	}
	return l
}

// save saves new content, with a lock, from a base, or over whatever is there.
func (e *lockEnv) save(lock, base string, seed int) (string, error) {
	v, err := transfertest.CommitVersion(context.Background(), e.tr, transfertest.VersionParams{
		Actor: e.w.p, FileID: e.id, Size: sizeFor(1), HexHashes: []string{hashN(seed)}, LockID: lock, BaseVersionID: base, Force: lock == "" && base == "",
	})
	if err != nil {
		return "", err
	}
	return v.ID, nil
}

func (e *lockEnv) mustSave(t *testing.T, lock string, seed int) string {
	t.Helper()
	id, err := e.save(lock, "", seed)
	if err != nil {
		t.Fatalf("save with %q: %v", lock, err)
	}
	return id
}

func (e *lockEnv) end(t *testing.T, ago time.Duration) {
	t.Helper()
	if err := e.db.FileLock.Update().SetEndsAt(time.Now().UTC().Add(-ago)).Exec(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (e *lockEnv) unseen(t *testing.T) []string {
	t.Helper()
	ids, err := e.db.FileVersion.Query().Where(fileversion.FileID(e.id), fileversion.ReplacedUnseen(true)).Order(fileversion.ByCreatedAt()).IDs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// inTheWay is the lock that an error names: "-" for another error, and "" for no lock.
func inTheWay(err error) string {
	var locked *fsops.LockedError
	if !errors.As(err, &locked) || !errors.Is(err, fsops.ErrConflict) {
		return "-"
	}
	if locked.Lock == nil {
		return ""
	}
	return locked.Lock.LockID
}

func TestTakingLocks(t *testing.T) {
	ctx := context.Background()
	e := newLockEnv(t)
	p := e.w.p

	if l, err := e.fs.GetLock(ctx, p, e.id); err != nil || l != nil {
		t.Fatalf("a new file is locked: %v %v", l, err)
	}
	if _, err := e.take(p, "one", "one"); inTheWay(err) != "" {
		t.Errorf("renewed a lock that isn't there: %v", err)
	}
	if err := e.fs.ReleaseLock(ctx, p, e.id, "one"); inTheWay(err) != "" {
		t.Errorf("released a lock that isn't there: %v", err)
	}
	l := e.mustTake(t, "one", "")
	if l.UserID != p.UserID || l.UserName != "acme" || l.Holder != "Editor" || time.Until(l.EndsAt) < 29*time.Minute || time.Until(l.EndsAt) > 30*time.Minute {
		t.Errorf("lock: %+v", l)
	}
	if got, err := e.fs.GetLock(ctx, p, e.id); err != nil || *got != *l {
		t.Errorf("read: %+v %v, want %+v", got, err, l)
	}

	if _, err := e.take(p, "two", ""); inTheWay(err) != "one" {
		t.Errorf("took a file that is locked: %v", err)
	}
	if _, err := e.take(p, "three", "two"); inTheWay(err) != "one" {
		t.Errorf("replaced a lock by the wrong name: %v", err)
	}
	if err := e.fs.ReleaseLock(ctx, p, e.id, "two"); inTheWay(err) != "one" {
		t.Errorf("released another lock: %v", err)
	}

	// Taking it again and renewing it both make it last longer.
	for _, replaces := range []string{"", "one"} {
		if err := e.db.FileLock.Update().SetEndsAt(time.Now().UTC().Add(time.Minute)).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if l := e.mustTake(t, "one", replaces); time.Until(l.EndsAt) < 29*time.Minute {
			t.Errorf("not renewed: %v", l.EndsAt)
		}
	}
	if l := e.mustTake(t, "two", "one"); l.LockID != "two" {
		t.Errorf("replaced: %+v", l)
	}
	if err := e.fs.ReleaseLock(ctx, p, e.id, "two"); err != nil {
		t.Error(err)
	}
	if l, _ := e.fs.GetLock(ctx, p, e.id); l != nil {
		t.Errorf("released, but there is %+v", l)
	}

	// One that has ended is no lock.
	e.mustTake(t, "one", "")
	e.end(t, time.Second)
	if l, _ := e.fs.GetLock(ctx, p, e.id); l != nil {
		t.Errorf("ended, but there is %+v", l)
	}
	if _, err := e.take(p, "one", "one"); inTheWay(err) != "" {
		t.Errorf("renewed a lock that has ended: %v", err)
	}
	if err := e.fs.ReleaseLock(ctx, p, e.id, "one"); inTheWay(err) != "" {
		t.Errorf("released a lock that has ended: %v", err)
	}
	e.mustTake(t, "two", "")

	for _, bad := range []string{"", strings.Repeat("x", 1025), "a\nb", "é"} {
		if _, err := e.take(p, bad, ""); !errors.Is(err, fsops.ErrInvalid) {
			t.Errorf("%.10q: %v", bad, err)
		}
	}
	e.mustTake(t, strings.Repeat("x", 1024), "two")
}

func TestLocksNeedAccess(t *testing.T) {
	ctx := context.Background()
	e := newLockEnv(t)
	viewer, editor, stranger := e.member(t, e.w, "viewer"), e.member(t, e.w, "editor"), e.member(t, e.w, "stranger")
	e.share(t, e.w, e.id, viewer, authz.RoleViewer)
	e.share(t, e.w, e.id, editor, authz.RoleRestrictedEditor)
	other := e.newWorld(t, "other").p
	e.mustTake(t, "one", "")

	for name, try := range map[string]struct {
		p           authz.Principal
		read, write error
	}{
		"viewer": {viewer, nil, fsops.ErrForbidden}, "editor": {editor, nil, nil},
		"stranger": {stranger, fsops.ErrNotFound, fsops.ErrNotFound}, "another tenant": {other, fsops.ErrNotFound, fsops.ErrNotFound},
		"visitor": {authz.Anonymous(), fsops.ErrForbidden, fsops.ErrForbidden},
	} {
		if _, err := e.fs.GetLock(ctx, try.p, e.id); !errors.Is(err, try.read) {
			t.Errorf("%s reads: %v", name, err)
		}
		if _, err := e.take(try.p, "one", "one"); !errors.Is(err, try.write) {
			t.Errorf("%s renews: %v", name, err)
		}
		if err := e.fs.ReleaseLock(ctx, try.p, e.id, "one"); !errors.Is(err, try.write) {
			t.Errorf("%s releases: %v", name, err)
		} else if err == nil {
			e.mustTake(t, "one", "")
		}
	}
	if _, err := e.fs.TakeLock(ctx, e.w.p, fsops.LockRequest{FileID: e.w.drive.ID, LockID: "one"}); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("locked a folder: %v", err)
	}
	if err := e.db.DriveItem.UpdateOneID(e.id).SetTrashedAt(time.Now()).Exec(db.Unguarded(ctx)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.take(e.w.p, "one", ""); !errors.Is(err, fsops.ErrNotFound) {
		t.Errorf("locked a file in the trash: %v", err)
	}
}

// A lock stops nobody from saving. Both saves stay, and what the holder hasn't seen is marked.
func TestSavingWithALock(t *testing.T) {
	ctx := context.Background()
	e := newLockEnv(t)
	base := func() string {
		t.Helper()
		l, err := e.fs.GetLock(ctx, e.w.p, e.id)
		if err != nil || l == nil {
			t.Fatalf("lock: %v %v", l, err)
		}
		return l.BaseVersionID
	}
	if _, err := e.save("one", "", 1); !errors.Is(err, fsops.ErrConflict) {
		t.Errorf("saved with a lock that isn't there: %v", err)
	}
	e.mustTake(t, "one", "")
	v2 := e.mustSave(t, "one", 2)
	if base() != v2 || len(e.unseen(t)) != 0 {
		t.Errorf("base %s after saving %s, marked %v", base(), v2, e.unseen(t))
	}
	if _, err := e.save("two", "", 3); !errors.Is(err, fsops.ErrConflict) {
		t.Errorf("saved with another lock: %v", err)
	}

	theirs := e.mustSave(t, "", 4) // somebody else, who knows of no lock
	if base() != v2 {
		t.Errorf("their save moved the lock to %s", base())
	}
	mine := e.mustSave(t, "one", 5)
	if got := e.unseen(t); len(got) != 1 || got[0] != theirs || base() != mine {
		t.Errorf("marked %v, want %s; base %s, want %s", got, theirs, base(), mine)
	}

	// The same work goes on under another ID, and after a while without a lock.
	second := e.mustSave(t, "", 6)
	e.mustTake(t, "two", "one")
	if base() != mine {
		t.Errorf("a replaced lock starts at %s, want %s", base(), mine)
	}
	e.end(t, time.Minute)
	if _, err := e.save("two", "", 7); !errors.Is(err, fsops.ErrConflict) {
		t.Errorf("planned a save with an ended lock: %v", err)
	}
	e.mustTake(t, "two", "")
	mine = e.mustSave(t, "two", 8)
	if got := e.unseen(t); len(got) != 2 || got[1] != second {
		t.Errorf("marked %v, want also %s", got, second)
	}

	// Somebody new starts from what is there.
	e.end(t, time.Minute)
	if l := e.mustTake(t, "three", ""); l.BaseVersionID != mine {
		t.Errorf("a new lock starts at %s, want %s", l.BaseVersionID, mine)
	}

	for name, entry := range map[string]fstransfer.PlanEntry{
		"with a base": {FileID: e.id, LockID: "three", BaseVersionID: mine},
		"with force":  {FileID: e.id, LockID: "three", Force: true},
		"a new file":  {ParentID: e.w.drive.ID, Name: "b.txt", LockID: "three"},
	} {
		entry.Ref, entry.Kind = "0", fstransfer.EntryFile
		if out, err := e.tr.PlanUploads(ctx, fstransfer.PlanParams{Actor: e.w.p, Entries: []fstransfer.PlanEntry{entry}}); err != nil || !errors.Is(out[0].Err, fsops.ErrInvalid) {
			t.Errorf("%s: %v %v", name, out[0].Err, err)
		}
	}
}

// What happens to a lock while the content is on its way.
func TestALockThatChangesDuringASave(t *testing.T) {
	ctx := context.Background()
	e := newLockEnv(t)
	seed := 10
	save := func(meanwhile func()) error {
		t.Helper()
		seed++
		entry := fstransfer.PlanEntry{Ref: "0", Kind: fstransfer.EntryFile, FileID: e.id, LockID: "one", Size: sizeFor(1)}
		planned, err := e.tr.PlanUploads(ctx, fstransfer.PlanParams{Actor: e.w.p, Entries: []fstransfer.PlanEntry{entry}})
		if err != nil || planned[0].Err != nil {
			t.Fatal(err, planned[0].Err)
		}
		meanwhile()
		out, err := e.tr.CommitUploads(ctx, e.w.p, []fstransfer.UploadCommit{{Claims: *planned[0].Claims, HexHashes: []string{hashN(seed)}}})
		if err != nil {
			t.Fatal(err)
		}
		return out[0].Err
	}
	e.mustTake(t, "one", "")
	if err := save(func() { e.end(t, time.Second) }); err != nil {
		t.Errorf("it ended, but nobody else came: %v", err)
	}
	e.mustTake(t, "one", "")
	if err := save(func() { e.end(t, time.Second); e.mustTake(t, "two", "") }); !errors.Is(err, fsops.ErrConflict) {
		t.Errorf("somebody else took the file: %v", err)
	}
	e.mustTake(t, "one", "two")
	if err := save(func() { _ = e.fs.ReleaseLock(ctx, e.w.p, e.id, "one") }); !errors.Is(err, fsops.ErrConflict) {
		t.Errorf("it was released: %v", err)
	}
}

func TestOnlyOneGetsTheLock(t *testing.T) {
	e := newLockEnv(t)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() { _, errs[i] = e.take(e.w.p, hashN(i), "") })
	}
	wg.Wait()
	got := 0
	for _, err := range errs {
		if err == nil {
			got++
		} else if inTheWay(err) == "-" {
			t.Error(err)
		}
	}
	if got != 1 {
		t.Errorf("%d got the lock", got)
	}
}

func TestEndedLocksAreDeleted(t *testing.T) {
	ctx := context.Background()
	e := newLockEnv(t)
	e.mustTake(t, "one", "")
	for _, try := range []struct {
		ago  time.Duration
		want int
	}{{-time.Minute, 0}, {23 * time.Hour, 0}, {25 * time.Hour, 1}} {
		e.end(t, try.ago)
		if n, err := e.fs.DeleteEndedLocks(ctx); err != nil || n != try.want {
			t.Errorf("ended %v ago: %d %v", try.ago, n, err)
		}
	}
	// A lock goes with its file.
	e.mustTake(t, "one", "")
	if _, err := e.fs.TrashItem(ctx, e.w.p, e.id); err != nil {
		t.Fatal(err)
	}
	if err := e.deleteForever(e.w.p, e.id); err != nil {
		t.Fatal(err)
	}
	e.purge(t)
	if n, err := e.db.FileLock.Query().Where(filelock.FileID(e.id)).Count(ctx); err != nil || n != 0 {
		t.Errorf("%d locks of a file that is gone: %v", n, err)
	}
}
