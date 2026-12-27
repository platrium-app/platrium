package fsops

import (
	"context"
	"slices"
	"strconv"
	"time"

	"platrium/internal/audit"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/fileversion"
)

// MaxVersions is how many versions a file keeps. Those that are never thinned out can
// make it more.
const MaxVersions = 200

// ThinVersions deletes versions of a file that are close to newer ones, and returns
// how many. It keeps all from the last hour, the last of each hour for a day, the
// last of each day for 30 days and the last of each week before that, but no more than
// MaxVersions. The current version stays, and so do those that have a name or were
// replaced without having been seen.
func (f *FSOps) ThinVersions(ctx context.Context, fileID string) (int, error) {
	item, err := f.db.DriveItem.Query().Where(driveitem.ID(fileID)).Only(ctx)
	if ent.IsNotFound(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	// Most saves leave nothing to delete, so look before locking the drive.
	if ids, err := thinnable(ctx, f.db.FileVersion, item); err != nil || len(ids) == 0 {
		return 0, err
	}
	deleted := 0
	for more := true; more; {
		n := 0
		err := f.db.LockDrive(ctx, item.DriveID, func(ctx context.Context, tx *ent.Tx) error {
			n, more = 0, false
			item, err := tx.DriveItem.Query().Where(driveitem.ID(fileID)).Only(ctx)
			if ent.IsNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			ids, err := thinnable(ctx, tx.FileVersion, item)
			if err != nil {
				return err
			}
			if more = len(ids) > purgeBatch; more {
				ids = ids[:purgeBatch]
			}
			versions, err := tx.FileVersion.Query().Where(fileversion.IDIn(ids...)).All(ctx)
			if err != nil {
				return err
			}
			n = len(versions)
			if err := audit.Items(ctx, tx, audit.VersionsThinned, audit.Details{"versions": strconv.Itoa(n)}, item); err != nil {
				return err
			}
			return purgeVersions(ctx, tx, versions)
		})
		if err != nil {
			return deleted, err
		}
		deleted += n
	}
	return deleted, nil
}

// thinnable returns the IDs of the versions that ThinVersions deletes.
func thinnable(ctx context.Context, versions *ent.FileVersionClient, item *ent.DriveItem) ([]string, error) {
	rows, err := versions.Query().Where(fileversion.FileID(item.ID)).
		Select(fileversion.FieldID, fileversion.FieldName, fileversion.FieldCreatedAt, fileversion.FieldReplacedUnseen).
		All(ctx)
	if err != nil {
		return nil, err
	}
	saved := make([]savedVersion, len(rows))
	for i, v := range rows {
		saved[i] = savedVersion{
			id: v.ID, at: v.CreatedAt,
			keep: v.Name != nil || v.ReplacedUnseen || item.CurrentVersionID != nil && *item.CurrentVersionID == v.ID,
		}
	}
	return thin(saved, time.Now()), nil
}

type savedVersion struct {
	id   string
	at   time.Time
	keep bool // whatever its age
}

// period is the stretch of time that keeps one version, for a version of this age. In
// the last hour each version has its own.
func period(age time.Duration) time.Duration {
	const day = 24 * time.Hour
	switch {
	case age < time.Hour:
		return 0
	case age < day:
		return time.Hour
	case age < 30*day:
		return day
	default:
		return 7 * day
	}
}

// thin returns the IDs of the versions to delete.
func thin(versions []savedVersion, now time.Time) []string {
	versions = slices.Clone(versions)
	slices.SortFunc(versions, func(a, b savedVersion) int { return a.at.Compare(b.at) })

	// Periods start at fixed times, in UTC, so that the same version is the last of
	// its period in every run.
	type bucket struct {
		length time.Duration
		start  time.Time
	}
	last := map[bucket]int{}
	for i, v := range versions {
		if length := period(now.Sub(v.at)); length > 0 {
			last[bucket{length, v.at.UTC().Truncate(length)}] = i
		}
	}
	var gone []string
	kept := versions[:0]
	for i, v := range versions {
		length := period(now.Sub(v.at))
		if v.keep || length == 0 || last[bucket{length, v.at.UTC().Truncate(length)}] == i {
			kept = append(kept, v)
		} else {
			gone = append(gone, v.id)
		}
	}

	// Still too many: again and again, the one that was replaced the soonest goes. If
	// the oldest went, an hour of autosaves would erase years of history.
	for len(kept) > MaxVersions {
		soonest := -1
		for i := range len(kept) - 1 {
			if !kept[i].keep && (soonest < 0 || kept[i+1].at.Sub(kept[i].at) < kept[soonest+1].at.Sub(kept[soonest].at)) {
				soonest = i
			}
		}
		if soonest < 0 {
			break
		}
		gone = append(gone, kept[soonest].id)
		kept = slices.Delete(kept, soonest, soonest+1)
	}
	return gone
}
