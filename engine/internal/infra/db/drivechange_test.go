package db

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/db/ent/grant"
)

// An operation that goes around the change feed fails, whoever wrote it.
func TestWritesThatForgetTheFeed(t *testing.T) {
	ctx := t.Context()
	d := newTestDB(t)
	f := seed(t, d, "acme")
	root, driveID := f.root.ID, f.drive.ID
	newItem := func(c *ent.DriveItemClient) *ent.DriveItemCreate {
		return c.Create().SetTenantID(f.tenant.ID).SetDriveID(driveID).SetParentID(root).SetKind("FOLDER").SetName("x")
	}
	newGrant := func(c *ent.GrantClient) *ent.GrantCreate {
		return c.Create().SetTenantID(f.tenant.ID).SetDriveID(driveID).SetResourceID(root).
			SetSubjectType("USER").SetSubjectID(f.user.ID).SetRole("VIEWER").SetCaps(1)
	}

	outside := map[string]error{
		"create":  newItem(d.DriveItem).Exec(ctx),
		"bulk":    d.DriveItem.CreateBulk(newItem(d.DriveItem)).Exec(ctx),
		"update":  d.DriveItem.Update().SetName("x").Exec(ctx),
		"by id":   d.DriveItem.UpdateOneID(root).SetName("x").Exec(ctx),
		"delete":  d.DriveItem.DeleteOneID(root).Exec(ctx),
		"grant":   newGrant(d.Grant).Exec(ctx),
		"version": d.FileVersion.DeleteOneID("v").Exec(ctx),
		"in a transaction": d.WithTx(ctx, func(tx *ent.Tx) error {
			return tx.DriveItem.UpdateOneID(root).SetName("x").Exec(ctx)
		}),
	}
	for what, err := range outside {
		if err == nil || !strings.Contains(err.Error(), "outside db.ChangeDrive") {
			t.Errorf("%s outside ChangeDrive: %v", what, err)
		}
	}

	for what, c := range map[string]struct {
		want string
		do   func(ctx context.Context, tx *ent.Tx) error
	}{
		"setting it by hand": {"not the caller", func(ctx context.Context, tx *ent.Tx) error {
			return tx.DriveItem.UpdateOneID(root).SetName("x").SetGeneration(7).Exec(ctx)
		}},
		"raising the drive by hand": {"only db.ChangeDrive", func(ctx context.Context, tx *ent.Tx) error {
			return tx.Drive.UpdateOneID(driveID).AddGeneration(1).Exec(ctx)
		}},
		"the wrong context": {"outside db.ChangeDrive", func(_ context.Context, tx *ent.Tx) error {
			return tx.DriveItem.UpdateOneID(root).SetName("x").Exec(t.Context())
		}},
	} {
		if err := d.ChangeDrive(ctx, driveID, c.do); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if err := d.Drive.UpdateOneID(driveID).AddGeneration(1).Exec(ctx); err == nil {
		t.Error("the drive was raised outside ChangeDrive")
	}

	// A lock doesn't raise the generation, so nothing may be changed under it.
	for what, do := range map[string]func(ctx context.Context, tx *ent.Tx) error{
		"update": func(ctx context.Context, tx *ent.Tx) error {
			return tx.DriveItem.UpdateOneID(root).SetName("x").Exec(ctx)
		},
		"create": func(ctx context.Context, tx *ent.Tx) error { return newItem(tx.DriveItem).Exec(ctx) },
		"grant":  func(ctx context.Context, tx *ent.Tx) error { return newGrant(tx.Grant).Exec(ctx) },
	} {
		if err := d.LockDrive(ctx, driveID, do); err == nil || !strings.Contains(err.Error(), "wasn't raised") {
			t.Errorf("%s under a lock: %v", what, err)
		}
	}

	// Nor in another drive than the one that is locked.
	other := seed(t, d, "other")
	if err := d.ChangeDrive(ctx, other.drive.ID, func(ctx context.Context, tx *ent.Tx) error {
		return tx.DriveItem.UpdateOneID(root).SetName("x").Exec(ctx)
	}); !ent.IsNotFound(err) {
		t.Errorf("update in another drive: %v", err)
	}
	if err := d.ChangeDrive(ctx, other.drive.ID, func(ctx context.Context, tx *ent.Tx) error {
		return newItem(tx.DriveItem).Exec(ctx)
	}); err == nil {
		t.Error("created an item in another drive")
	}
	both := []string{driveID, other.drive.ID}
	if err := d.ChangeDrives(ctx, both, func(ctx context.Context, tx *ent.Tx) error {
		return tx.DriveItem.UpdateOneID(root).SetName("x").Exec(ctx)
	}); !errors.Is(err, errWhichDrive) {
		t.Errorf("two drives: %v", err)
	}
	if err := d.ChangeDrives(ctx, both, func(ctx context.Context, tx *ent.Tx) error {
		return tx.DriveItem.UpdateOneID(root).SetName("x").Exec(InDrive(ctx, driveID))
	}); err != nil {
		t.Errorf("two drives, one said: %v", err)
	}
	if got := d.Drive.GetX(ctx, driveID).Generation; got != 2 {
		t.Errorf("generation %d after one change that worked", got)
	}
}

// Operations never mention generations, and still every write is marked.
func TestEveryWriteIsMarked(t *testing.T) {
	ctx := t.Context()
	d := newTestDB(t)
	f := seed(t, d, "acme")
	var folder, file, grantID string
	var generation int64
	// change runs fn and returns the generations that the folder and the file have
	// then, as differences to the drive's: 0 is just now.
	type marks struct{ folder, folderTree, file, fileTree bool }
	change := func(what string, want marks, fn func(ctx context.Context, tx *ent.Tx) error) {
		t.Helper()
		var before []*ent.DriveItem
		if folder != "" {
			before = []*ent.DriveItem{d.DriveItem.GetX(ctx, folder), d.DriveItem.GetX(ctx, file)}
		}
		if err := d.ChangeDrive(ctx, f.drive.ID, fn); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		generation = d.Drive.GetX(ctx, f.drive.ID).Generation
		a, b := d.DriveItem.GetX(ctx, folder), d.DriveItem.GetX(ctx, file)
		got := marks{a.Generation == generation, a.TreeGeneration == generation, b.Generation == generation, b.TreeGeneration == generation}
		if got != want {
			t.Errorf("%s: marked %+v, want %+v", what, got, want)
		}
		if what == "grant" || what == "regrant" || what == "revoke" || strings.HasPrefix(what, "old version") {
			if !a.UpdatedAt.Equal(before[0].UpdatedAt) || !b.UpdatedAt.Equal(before[1].UpdatedAt) {
				t.Errorf("%s: looks newer than its content", what)
			}
		}
	}
	version := func(tx *ent.Tx, id string) *ent.FileVersionCreate {
		return tx.FileVersion.Create().SetID(id).SetTenantID(f.tenant.ID).SetFileID(file).
			SetSize(0).SetMimeType("text/plain").SetChunkCount(0).SetManifest([]byte{1})
	}
	change("create", marks{folder: true, file: true}, func(ctx context.Context, tx *ent.Tx) error {
		create := func(kind driveitem.Kind) *ent.DriveItemCreate {
			return tx.DriveItem.Create().SetTenantID(f.tenant.ID).SetDriveID(f.drive.ID).SetParentID(f.root.ID).SetKind(kind).SetName("x")
		}
		a, err := create(driveitem.KindFOLDER).Save(ctx)
		if err != nil {
			return err
		}
		b, err := create(driveitem.KindFILE).SetSize(0).SetMimeType("text/plain").SetCurrentVersionID("v1").Save(ctx)
		if err != nil {
			return err
		}
		folder, file = a.ID, b.ID
		return version(tx, "v1").Exec(ctx)
	})
	change("rename", marks{folder: true}, func(ctx context.Context, tx *ent.Tx) error {
		return tx.DriveItem.UpdateOneID(folder).SetName("y").Exec(ctx)
	})
	change("move", marks{file: true, fileTree: true}, func(ctx context.Context, tx *ent.Tx) error {
		return tx.DriveItem.Update().Where(driveitem.ID(file)).SetParentID(folder).Exec(ctx)
	})
	change("trash", marks{folder: true, folderTree: true}, func(ctx context.Context, tx *ent.Tx) error {
		return tx.DriveItem.UpdateOneID(folder).SetTrashedAt(time.Now().UTC()).Exec(ctx)
	})
	change("restore", marks{folder: true, folderTree: true}, func(ctx context.Context, tx *ent.Tx) error {
		return tx.DriveItem.UpdateOneID(folder).ClearTrashedAt().Exec(ctx)
	})
	change("restrict", marks{folder: true, folderTree: true}, func(ctx context.Context, tx *ent.Tx) error {
		return tx.DriveItem.UpdateOneID(folder).SetInheritPerms(false).Exec(ctx)
	})
	// These don't write the item at all.
	change("grant", marks{folder: true, folderTree: true}, func(ctx context.Context, tx *ent.Tx) error {
		g, err := tx.Grant.Create().SetTenantID(f.tenant.ID).SetDriveID(f.drive.ID).SetResourceID(folder).
			SetSubjectType("USER").SetSubjectID(f.user.ID).SetRole("VIEWER").SetCaps(1).Save(ctx)
		if err == nil {
			grantID = g.ID
		}
		return err
	})
	change("regrant", marks{folder: true, folderTree: true}, func(ctx context.Context, tx *ent.Tx) error {
		return tx.Grant.UpdateOneID(grantID).SetCaps(2).Exec(ctx)
	})
	change("revoke", marks{folder: true, folderTree: true}, func(ctx context.Context, tx *ent.Tx) error {
		_, err := tx.Grant.Delete().Where(grant.ResourceID(folder)).Exec(ctx)
		return err
	})
	change("new version", marks{file: true}, func(ctx context.Context, tx *ent.Tx) error {
		if err := tx.DriveItem.Update().Where(driveitem.ID(file)).SetCurrentVersionID("v2").Exec(ctx); err != nil {
			return err
		}
		return version(tx, "v2").Exec(ctx)
	})
	change("old version added", marks{file: true}, func(ctx context.Context, tx *ent.Tx) error {
		return version(tx, "v0").Exec(ctx)
	})
	change("old version named", marks{file: true}, func(ctx context.Context, tx *ent.Tx) error {
		return tx.FileVersion.UpdateOneID("v1").SetName("draft").Exec(ctx)
	})
	change("old version deleted", marks{file: true}, func(ctx context.Context, tx *ent.Tx) error {
		_, err := tx.FileVersion.Delete().Where(fileversion.ID("v1")).Exec(ctx)
		return err
	})

	// Deleting a row leaves its ID, with the new generation.
	if err := d.ChangeDrive(ctx, f.drive.ID, func(ctx context.Context, tx *ent.Tx) error {
		if _, err := tx.FileVersion.Delete().Where(fileversion.FileID(file)).Exec(ctx); err != nil {
			return err
		}
		return tx.DriveItem.DeleteOneID(file).Exec(ctx)
	}); err != nil {
		t.Fatal(err)
	}
	if row := d.DeletedItem.GetX(ctx, file); row.Generation != generation+1 {
		t.Errorf("deleted in %d, recorded with %d", generation+1, row.Generation)
	}
}

// Hooks don't see raw SQL, so nothing may write these tables with it. And only tests
// may switch the hooks off.
func TestNothingGoesAroundTheHooks(t *testing.T) {
	write := regexp.MustCompile("(?i)(insert\\s+(ignore\\s+)?into|replace\\s+into|merge\\s+into|update|delete\\s+from|truncate(\\s+table)?)\\s+[`\"\\\\]*(drives|drive_items|file_versions|grants)\\b")
	for _, sample := range []string{"UPDATE drive_items SET name = ?", "insert into\n\t`grants` (id)", `DELETE FROM "file_versions"`} {
		if !write.MatchString(sample) {
			t.Errorf("the pattern misses %q", sample)
		}
	}
	files := 0
	err := filepath.WalkDir("../../..", func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			if e.Name() == "ent" || e.Name() == "node_modules" || e.Name() == "data" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files++
		if m := write.Find(src); m != nil {
			t.Errorf("%s writes with raw SQL: %q", path, m)
		}
		if strings.Contains(string(src), "Unguarded(") && filepath.Base(path) != "drivechange.go" {
			t.Errorf("%s switches the hooks off", path)
		}
		return nil
	})
	if err != nil || files < 100 {
		t.Fatalf("read %d files: %v", files, err)
	}
}

func TestChangeDrive(t *testing.T) {
	ctx := t.Context()
	d := newTestDB(t)
	f := seed(t, d, "acme")
	generation := func() int64 { return d.Drive.GetX(ctx, f.drive.ID).Generation }

	if err := d.ChangeDrive(ctx, f.drive.ID, func(context.Context, *ent.Tx) error { return ErrNothingChanged }); err != nil || generation() != 1 {
		t.Errorf("nothing changed: %v, generation %d", err, generation())
	}
	if err := d.ChangeDrive(ctx, "missing", func(context.Context, *ent.Tx) error { return nil }); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("a missing drive: %v", err)
	}

	const n = 20
	var mu sync.Mutex
	seen := map[int64]bool{}
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			err := d.ChangeDrive(ctx, f.drive.ID, func(ctx context.Context, tx *ent.Tx) error {
				item, err := tx.DriveItem.UpdateOneID(f.root.ID).SetName("x").Save(ctx)
				if err != nil {
					return err
				}
				mu.Lock()
				seen[item.Generation] = true
				mu.Unlock()
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if len(seen) != n || generation() != n+1 {
		t.Errorf("%d generations for %d changes, at %d", len(seen), n, generation())
	}
}

// Whoever is told about changes must be able to rely on them: only what was committed,
// and once for each drive.
func TestDriveChangedIsToldAfterTheCommit(t *testing.T) {
	ctx := t.Context()
	d := newTestDB(t)
	f := seed(t, d, "acme")
	type change struct {
		drive      string
		generation int64
	}
	var told []change
	d.DriveChanged = func(id string, generation int64) {
		row, err := d.Drive.Get(ctx, id) // fails or hangs if the transaction is still open
		if err != nil || row.Generation != generation {
			t.Errorf("generation %d was told, the drive has %v, %v", generation, row, err)
		}
		told = append(told, change{id, generation})
	}
	rename := func(ctx context.Context, tx *ent.Tx) error {
		return tx.DriveItem.UpdateOneID(f.root.ID).SetName("x").Exec(ctx)
	}
	before := d.Drive.GetX(ctx, f.drive.ID).Generation
	if err := d.ChangeDrive(ctx, f.drive.ID, rename); err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || told[0] != (change{f.drive.ID, before + 1}) {
		t.Fatalf("told %v", told)
	}
	_ = d.ChangeDrive(ctx, f.drive.ID, func(context.Context, *ent.Tx) error { return errors.New("no") })
	_ = d.ChangeDrive(ctx, f.drive.ID, func(context.Context, *ent.Tx) error { return ErrNothingChanged })
	_ = d.LockDrive(ctx, f.drive.ID, func(context.Context, *ent.Tx) error { return nil })
	if len(told) != 1 {
		t.Errorf("told of what didn't change: %v", told)
	}
}
