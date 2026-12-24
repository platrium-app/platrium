package db

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"platrium/internal/apperr"
	"platrium/internal/infra/db/ent"
)

// Whoever adds an operation that writes items and forgets the change feed gets an
// error from the first test that runs it. These are the ways to forget it.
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

	type change = func(ctx context.Context, tx *ent.Tx, gen int64) error
	for what, c := range map[string]struct {
		want string
		do   change
	}{
		"no generation": {"without its new generation", func(ctx context.Context, tx *ent.Tx, _ int64) error {
			return tx.DriveItem.UpdateOneID(root).SetName("x").Exec(ctx)
		}},
		"create without one": {"without its new generation", func(ctx context.Context, tx *ent.Tx, _ int64) error {
			return newItem(tx.DriveItem).Exec(ctx)
		}},
		"restrict": {"without its new tree_generation", func(ctx context.Context, tx *ent.Tx, gen int64) error {
			return tx.DriveItem.UpdateOneID(root).SetInheritPerms(false).SetGeneration(gen).Exec(ctx)
		}},
		"move": {"without its new tree_generation", func(ctx context.Context, tx *ent.Tx, gen int64) error {
			return tx.DriveItem.UpdateOneID(root).SetParentID(root).SetGeneration(gen).Exec(ctx)
		}},
		"restore": {"without its new tree_generation", func(ctx context.Context, tx *ent.Tx, gen int64) error {
			return tx.DriveItem.UpdateOneID(root).ClearTrashedAt().SetGeneration(gen).Exec(ctx)
		}},
		"grant": {"tree_generation didn't", func(ctx context.Context, tx *ent.Tx, _ int64) error {
			return newGrant(tx.Grant).Exec(ctx)
		}},
	} {
		if err := d.ChangeDrive(ctx, driveID, c.do); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if got := d.Drive.GetX(ctx, driveID).Generation; got != 0 {
		t.Errorf("refused changes raised the generation to %d", got)
	}
}

func TestChangeDrive(t *testing.T) {
	ctx := t.Context()
	d := newTestDB(t)
	f := seed(t, d, "acme")
	generation := func() int64 { return d.Drive.GetX(ctx, f.drive.ID).Generation }

	if err := d.ChangeDrive(ctx, f.drive.ID, func(context.Context, *ent.Tx, int64) error { return ErrNothingChanged }); err != nil || generation() != 0 {
		t.Errorf("nothing changed: %v, generation %d", err, generation())
	}
	if err := d.ChangeDrive(ctx, "missing", func(context.Context, *ent.Tx, int64) error { return nil }); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("a missing drive: %v", err)
	}

	const n = 20
	var mu sync.Mutex
	seen := map[int64]bool{}
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			err := d.ChangeDrive(ctx, f.drive.ID, func(ctx context.Context, tx *ent.Tx, gen int64) error {
				mu.Lock()
				seen[gen] = true
				mu.Unlock()
				return tx.DriveItem.UpdateOneID(f.root.ID).SetGeneration(gen).Exec(ctx)
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if len(seen) != n || generation() != n {
		t.Errorf("%d generations for %d changes, at %d", len(seen), n, generation())
	}
}
