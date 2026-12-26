package fsops_test

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"
	"time"

	"platrium/internal/fsops"
	"platrium/internal/fstransfer"
	"platrium/internal/fstransfer/transfertest"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/fileversion"
)

// limit sets the limit of a drive.
func (e *env) limit(t *testing.T, driveID string, bytes int64) {
	t.Helper()
	e.db.Drive.UpdateOneID(driveID).SetStorageQuota(bytes).ExecX(context.Background())
}

// sized uploads a new file of this many bytes.
func (e *env) sized(w world, parentID string, size int64) (string, error) {
	return transfertest.CreateFile(context.Background(), e.tr, transfertest.FileParams{
		Actor: w.p, ParentID: parentID, Name: "f", Size: size, MimeType: "text/plain", HexHashes: hashesFor(size),
	})
}

// save uploads a new version of a file.
func (e *env) save(w world, fileID string, size int64) error {
	_, err := transfertest.CommitVersion(context.Background(), e.tr, transfertest.VersionParams{
		Actor: w.p, FileID: fileID, Force: true, Size: size, MimeType: "text/plain", HexHashes: hashesFor(size),
	})
	return err
}

func hashesFor(size int64) []string {
	hashes := make([]string, (size+fsops.ChunkSize-1)/fsops.ChunkSize)
	for i := range hashes {
		hashes[i] = hashN(rand.IntN(1 << 30))
	}
	return hashes
}

// wantStorage checks what a drive says it holds, and that the rows say the same.
func (e *env) wantStorage(t *testing.T, driveID string, used, versions int64) {
	t.Helper()
	d := e.db.Drive.GetX(context.Background(), driveID)
	if d.StorageUsed != used || d.VersionsUsed != versions {
		t.Fatalf("the drive holds %d and %d in old versions, want %d and %d", d.StorageUsed, d.VersionsUsed, used, versions)
	}
	e.checkStorage(t, driveID)
}

func (e *env) checkStorage(t *testing.T, driveID string) {
	t.Helper()
	ctx := context.Background()
	var used, versions int64
	for _, it := range e.db.DriveItem.Query().Where(driveitem.DriveID(driveID), driveitem.KindEQ(driveitem.KindFILE)).WithVersions().AllX(ctx) {
		for _, v := range it.Edges.Versions {
			if v.ID == *it.CurrentVersionID {
				used += v.Size
			} else {
				versions += v.Size
			}
		}
	}
	if d := e.db.Drive.GetX(ctx, driveID); d.StorageUsed != used || d.VersionsUsed != versions {
		t.Fatalf("the drive says %d and %d in old versions, its rows %d and %d", d.StorageUsed, d.VersionsUsed, used, versions)
	}
}

func TestStorageIsCounted(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	drive := w.drive.ID

	id, err := e.sized(w, drive, 100)
	if err != nil {
		t.Fatal(err)
	}
	e.wantStorage(t, drive, 100, 0)
	if err := e.save(w, id, 30); err != nil {
		t.Fatal(err)
	}
	e.wantStorage(t, drive, 30, 100)

	first := e.db.FileVersion.Query().Where(fileversion.FileID(id), fileversion.Size(100)).OnlyX(ctx)
	if _, err := e.fs.RestoreFileVersion(ctx, w.p, id, first.ID, ""); err != nil {
		t.Fatal(err)
	}
	e.wantStorage(t, drive, 100, 130)
	if err := e.fs.DeleteFileVersion(ctx, w.p, id, first.ID); err != nil {
		t.Fatal(err)
	}
	e.wantStorage(t, drive, 100, 30)
	if _, err := e.fs.CopyFile(ctx, w.p, id, "", drive, "copy"); err != nil {
		t.Fatal(err)
	}
	e.wantStorage(t, drive, 200, 30)

	// The trash counts until it is purged.
	e.trash(t, w.p, id)
	e.wantStorage(t, drive, 200, 30)
	told := false
	e.fs.DeletedForever = func(context.Context) { told = true }
	if err := e.deleteForever(w.p, id); err != nil {
		t.Fatal(err)
	}
	if !told {
		t.Fatal("nobody asked for the purge")
	}
	e.purge(t)
	e.wantStorage(t, drive, 100, 0)
}

// Whatever happens in a drive, its numbers are the sums over its rows.
func TestStorageMatchesTheRows(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	drive := w.drive.ID
	e.limit(t, drive, 60*fsops.ChunkSize) // now and then, something doesn't fit
	folders := []string{drive, e.folder(t, w, drive, "a").ID, e.folder(t, w, drive, "b").ID}

	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))
	size := func() int64 { return r.Int64N(4 * fsops.ChunkSize) }
	file := func(trashed bool) *ent.DriveItem {
		q := e.db.DriveItem.Query().Where(driveitem.DriveID(drive), driveitem.KindEQ(driveitem.KindFILE), driveitem.DeleteInitiatedAtIsNil())
		if trashed {
			q = q.Where(driveitem.TrashedAtNotNil())
		} else {
			q = q.Where(driveitem.TrashedAtIsNil())
		}
		rows := q.AllX(ctx)
		if len(rows) == 0 {
			return nil
		}
		return rows[r.IntN(len(rows))]
	}
	full := 0
	for step := range 300 {
		live, trashed := file(false), file(true)
		folder := folders[r.IntN(len(folders))]
		var err error
		switch op := r.IntN(10); {
		case op < 2 || live == nil:
			// Several at once, with new versions among them.
			var entries []fstransfer.PlanEntry
			for i := range 1 + r.IntN(4) {
				en := fstransfer.PlanEntry{Ref: string(rune('a' + i)), Kind: fstransfer.EntryFile, ParentID: folder, Name: "f", Size: size()}
				if i == 1 && live != nil {
					en = fstransfer.PlanEntry{Ref: en.Ref, Kind: en.Kind, FileID: live.ID, Force: true, Size: size()}
				}
				entries = append(entries, en)
			}
			for _, pe := range e.plan(t, w.p, entries...) {
				if pe.Err != nil {
					err = pe.Err
				}
			}
			if plan := e.plan(t, w.p, entries...); err == nil {
				for _, res := range e.commitAll(t, w.p, plan, step*1000) {
					if res.Err != nil {
						err = res.Err
					}
				}
			}
		case op < 5:
			err = e.save(w, live.ID, size())
		case op == 5:
			_, err = e.fs.CopyFile(ctx, w.p, live.ID, "", folder, "copy")
		case op == 6:
			versions := e.db.FileVersion.Query().Where(fileversion.FileID(live.ID), fileversion.IDNEQ(*live.CurrentVersionID)).AllX(ctx)
			if len(versions) == 0 {
				continue
			}
			if v := versions[r.IntN(len(versions))]; r.IntN(2) == 0 {
				_, err = e.fs.RestoreFileVersion(ctx, w.p, live.ID, v.ID, "")
			} else {
				err = e.fs.DeleteFileVersion(ctx, w.p, live.ID, v.ID)
			}
		case op == 7:
			if _, err := e.db.ExecContext(ctx, e.db.Rebind("UPDATE file_versions SET created_at = ? WHERE file_id = ?"), time.Now().UTC().Add(-5*time.Hour), live.ID); err != nil {
				t.Fatal(err)
			}
			_, err = e.fs.ThinVersions(ctx, live.ID)
		case op == 8 || trashed == nil:
			_, err = e.fs.TrashItem(ctx, w.p, live.ID)
		default:
			if err = e.deleteForever(w.p, trashed.ID); err == nil && r.IntN(2) == 0 {
				e.purge(t)
			}
		}
		if errors.Is(err, fsops.ErrStorageFull) {
			full++
		} else if err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
		e.checkStorage(t, drive)
	}
	if full == 0 {
		t.Fatal("everything fit, so the limit was not tested")
	}
	for _, f := range folders[1:] {
		e.trash(t, w.p, f)
		if err := e.deleteForever(w.p, f); err != nil {
			t.Fatal(err)
		}
	}
	e.purge(t)
	e.checkStorage(t, drive)
}

func TestDriveLimits(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	drive := w.drive.ID
	e.limit(t, drive, 1000)

	id, err := e.sized(w, drive, 900)
	if err != nil {
		t.Fatal(err)
	}
	// Before anything is sent, one by one, and only as much as fits.
	plan := e.plan(t, w.p,
		fstransfer.PlanEntry{Ref: "big", Kind: fstransfer.EntryFile, ParentID: drive, Name: "big", Size: 101},
		fstransfer.PlanEntry{Ref: "fits", Kind: fstransfer.EntryFile, ParentID: drive, Name: "fits", Size: 60},
		fstransfer.PlanEntry{Ref: "no more", Kind: fstransfer.EntryFile, ParentID: drive, Name: "no more", Size: 60},
		fstransfer.PlanEntry{Ref: "empty", Kind: fstransfer.EntryFile, ParentID: drive, Name: "empty"},
	)
	wantErr(t, "too big", plan[0].Err, fsops.ErrStorageFull)
	wantErr(t, "one too many", plan[2].Err, fsops.ErrStorageFull)
	if plan[1].Err != nil || plan[3].Err != nil {
		t.Fatalf("what fits must go through: %v %v", plan[1].Err, plan[3].Err)
	}
	// Somebody else was faster.
	if _, err := e.sized(w, drive, 50); err != nil {
		t.Fatal(err)
	}
	res := e.commitAll(t, w.p, plan, 1)
	wantErr(t, "no room any more", res[0].Err, fsops.ErrStorageFull)
	if res[1].Err != nil {
		t.Fatalf("an empty file always fits: %v", res[1].Err)
	}
	e.wantStorage(t, drive, 950, 0)

	_, err = e.fs.CopyFile(ctx, w.p, id, "", drive, "copy")
	wantErr(t, "a copy", err, fsops.ErrStorageFull)

	// A save may go past the limit by a twentieth, and one that doesn't grow always works.
	if err := e.save(w, id, 1000); err != nil {
		t.Fatalf("a save slightly past the limit: %v", err)
	}
	wantErr(t, "a save far past it", e.save(w, id, 1001), fsops.ErrStorageFull)
	e.limit(t, drive, 10)
	if err := e.save(w, id, 999); err != nil {
		t.Fatalf("a smaller save: %v", err)
	}
	wantErr(t, "a bigger save", e.save(w, id, 1000), fsops.ErrStorageFull)
	old := e.db.FileVersion.Query().Where(fileversion.FileID(id), fileversion.Size(1000)).OnlyX(ctx)
	_, err = e.fs.RestoreFileVersion(ctx, w.p, id, old.ID, "")
	wantErr(t, "a bigger version", err, fsops.ErrStorageFull)

	// All else works in a full drive.
	folder := e.folder(t, w, drive, "folder").ID
	if _, err := e.fs.MoveItem(ctx, w.p, id, folder); err != nil {
		t.Fatal(err)
	}
	e.trash(t, w.p, id)
	if err := e.deleteForever(w.p, id); err != nil {
		t.Fatal(err)
	}
	e.purge(t)
	e.wantStorage(t, drive, 50, 0)
}

// The lock of a save that is refused stays on the version it was taken for.
func TestStorageFullLeavesTheLockAlone(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	id, err := e.sized(w, w.drive.ID, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.fs.TakeLock(ctx, w.p, fsops.LockRequest{FileID: id, LockID: "lock", Holder: "Editor"}); err != nil {
		t.Fatal(err)
	}
	before := e.db.FileLock.Query().OnlyX(ctx).BaseVersionID
	plan := e.plan(t, w.p, fstransfer.PlanEntry{Ref: "v", Kind: fstransfer.EntryFile, FileID: id, LockID: "lock", Size: 500})
	e.limit(t, w.drive.ID, 100)
	wantErr(t, "no room", e.commitAll(t, w.p, plan, 1)[0].Err, fsops.ErrStorageFull)
	if now := e.db.FileLock.Query().OnlyX(ctx).BaseVersionID; now != before {
		t.Fatalf("the lock moved to %s, which doesn't exist", now)
	}
	e.wantStorage(t, w.drive.ID, 100, 0)
}

func TestWhichLimitApplies(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	shared, err := e.fs.CreateDrive(ctx, fsops.CreateDriveParams{TenantID: w.tenantID, Name: "Team", Type: fsops.DriveTypeShared})
	if err != nil {
		t.Fatal(err)
	}
	room := func(driveID string, size int64) error {
		t.Helper()
		st, err := e.fs.Storage(ctx, e.db.Client, w.tenantID, driveID)
		if err != nil {
			t.Fatal(err)
		}
		return st.AddFile(driveID, size)
	}
	if err := room(shared.ID, 1<<50); err != nil {
		t.Fatalf("there is no limit to begin with: %v", err)
	}
	e.db.Tenant.UpdateOneID(w.tenantID).SetPrivateDriveQuota(100).SetSharedDriveQuota(200).ExecX(ctx)
	wantErr(t, "the default for private drives", room(w.drive.ID, 101), fsops.ErrStorageFull)
	wantErr(t, "the default for shared drives", room(shared.ID, 201), fsops.ErrStorageFull)
	if err := errors.Join(room(w.drive.ID, 100), room(shared.ID, 200)); err != nil {
		t.Fatal(err)
	}
	e.limit(t, shared.ID, 300)
	wantErr(t, "its own", room(shared.ID, 301), fsops.ErrStorageFull)
	e.db.Drive.UpdateOneID(shared.ID).ClearStorageQuota().SetStorageUnlimited(true).ExecX(ctx)
	if err := room(shared.ID, 1<<50); err != nil {
		t.Fatalf("unlimited: %v", err)
	}

	// Old versions count if the organization says so.
	id, err := e.sized(w, w.drive.ID, 60)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.save(w, id, 50); err != nil {
		t.Fatal(err)
	}
	if err := room(w.drive.ID, 50); err != nil {
		t.Fatal(err)
	}
	e.db.Tenant.UpdateOneID(w.tenantID).SetCountVersions(true).ExecX(ctx)
	wantErr(t, "with old versions", room(w.drive.ID, 1), fsops.ErrStorageFull)

	// The tenant's own limit is for all drives, old versions included.
	tenantLimit := int64(150)
	e.fs.TenantLimit = func(context.Context, *ent.Client, string) (*int64, error) { return &tenantLimit, nil }
	if err := room(shared.ID, 40); err != nil {
		t.Fatal(err)
	}
	wantErr(t, "all drives together", room(shared.ID, 41), fsops.ErrStorageFull)
}
