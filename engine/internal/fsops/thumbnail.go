package fsops

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"platrium/internal/authz"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/fileversion"
)

// A thumbnail is a chunk like those of the file, with the same owner. So it is stored, moved
// and deleted like any other. The version has its hash, and copies of the version share it.

// thumbnailSizes says which types of files can have a thumbnail, and how big such a file may be.
var thumbnailSizes = map[string]int64{
	"image/jpeg": maxImage, "image/png": maxImage, "image/gif": maxImage, "image/webp": maxImage,
	"application/pdf": 100 << 20,
}

const maxImage = 50 << 20

func canHaveThumbnail(mimeType string, size int64) bool {
	return size > 0 && size <= thumbnailSizes[mimeType]
}

// WantThumbnails asks for the thumbnails of versions that were just saved, by their IDs. Those
// that still wait for chunks are asked for once these arrive. Call it after the commit.
func (f *FSOps) WantThumbnails(ctx context.Context, saved map[string]Content) {
	maps.DeleteFunc(saved, func(_ string, c Content) bool {
		return c.WaitsFor != nil || c.Thumbnail != "" || !canHaveThumbnail(c.MimeType, c.Size)
	})
	if len(saved) > 0 && f.ThumbnailsWanted != nil {
		f.ThumbnailsWanted(ctx, slices.Collect(maps.Keys(saved)))
	}
}

// MissingThumbnails returns up to limit versions that were saved before a time and that nobody
// has tried to make a thumbnail of.
func (f *FSOps) MissingThumbnails(ctx context.Context, before time.Time, limit int) ([]string, error) {
	var out []string
	for last := ""; ; {
		rows, err := f.db.FileVersion.Query().
			Where(fileversion.ThumbnailIsNil(), fileversion.WaitsForIsNil(), fileversion.CreatedAtLT(before), fileversion.IDGT(last)).
			Order(fileversion.ByID()).Limit(limit).
			Select(fileversion.FieldID, fileversion.FieldMimeType, fileversion.FieldSize).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to look for missing thumbnails: %w", err)
		}
		var never []string
		for _, v := range rows {
			if canHaveThumbnail(v.MimeType, v.Size) {
				out = append(out, v.ID)
			} else {
				never = append(never, v.ID)
			}
		}
		if len(never) > 0 {
			if err := f.db.FileVersion.Update().Where(fileversion.IDIn(never...)).SetThumbnail("").Exec(ctx); err != nil {
				return nil, fmt.Errorf("failed to note which files can't have a thumbnail: %w", err)
			}
		}
		if len(rows) < limit || len(out) >= limit {
			return out[:min(len(out), limit)], nil
		}
		last = rows[len(rows)-1].ID
	}
}

// StartThumbnail returns a version to make a thumbnail of, or nil if there is nothing to do.
// Until SetThumbnail it counts as one without a thumbnail, so a file that brings the process
// down is not tried again and again.
func (f *FSOps) StartThumbnail(ctx context.Context, versionID string) (*ent.FileVersion, error) {
	v, err := f.db.FileVersion.Get(ctx, versionID)
	if ent.IsNotFound(err) || err == nil && v.WaitsFor != nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	n, err := f.db.FileVersion.Update().Where(fileversion.ID(versionID), fileversion.ThumbnailIsNil()).SetThumbnail("").Save(ctx)
	if err != nil || n == 0 {
		return nil, err
	}
	return v, nil
}

// RetryThumbnail undoes StartThumbnail.
func (f *FSOps) RetryThumbnail(ctx context.Context, versionID string) error {
	return f.db.FileVersion.Update().Where(fileversion.ID(versionID), fileversion.Thumbnail("")).ClearThumbnail().Exec(ctx)
}

// SetThumbnail gives a version its thumbnail, which has to be stored for the owner of its
// chunks.
func (f *FSOps) SetThumbnail(ctx context.Context, v *ent.FileVersion, hash string) error {
	item, err := f.db.DriveItem.Query().Where(driveitem.ID(v.FileID)).Select(driveitem.FieldDriveID).Only(ctx)
	if ent.IsNotFound(err) {
		return nil // deleted meanwhile
	}
	if err != nil {
		return err
	}
	return f.db.ChangeDrive(ctx, item.DriveID, func(ctx context.Context, tx *ent.Tx) error {
		n, err := tx.FileVersion.Update().Where(fileversion.ID(v.ID), fileversion.Manifest(v.Manifest)).SetThumbnail(hash).Save(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			there, err := tx.FileVersion.Query().Where(fileversion.ID(v.ID)).Exist(ctx)
			if err != nil {
				return err
			}
			if !there {
				return db.ErrNothingChanged
			}
			return fmt.Errorf("%w: the chunks of version %s have another owner now", ErrConflict, v.ID)
		}
		item, err := tx.DriveItem.Get(ctx, v.FileID)
		if err != nil || item.CurrentVersionID == nil || *item.CurrentVersionID != v.ID {
			return err
		}
		return tx.DriveItem.UpdateOne(item).SetHasThumbnail(true).
			SetUpdatedAt(item.UpdatedAt). // its content is as old as before
			Exec(ctx)
	})
}

// HasThumbnail says whether there is one that the caller may see.
func (f *File) HasThumbnail() bool {
	return f.Thumbnail.Hash != "" && f.Caps.Has(authz.CapDownload)
}

// GetThumbnail returns the chunk that is a file's thumbnail. It takes the same access as the
// file itself. An empty versionID means the current version, which is the only one that
// anonymous callers get.
func (f *FSOps) GetThumbnail(ctx context.Context, p authz.Principal, fileID, versionID string) (ChunkID, error) {
	of := versionID
	if p.IsAnonymous() {
		of = ""
	}
	file, err := f.GetFileForDownload(ctx, p, fileID, of)
	if err != nil {
		return ChunkID{}, err
	}
	if file.Thumbnail.Hash == "" || versionID != "" && versionID != file.VersionID {
		return ChunkID{}, fmt.Errorf("%w: the file has no thumbnail", ErrNotFound)
	}
	return file.Thumbnail, nil
}
