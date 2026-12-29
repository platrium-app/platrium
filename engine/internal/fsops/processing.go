package fsops

import (
	"context"
	"fmt"
	"log"
	"slices"

	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/telemetry"
)

// Storage that clients upload to directly says what arrived a moment later. A file may be
// committed before that, and can't be downloaded in full until then: it is processing.
//
// Its version waits for one chunk, the last one that storage hasn't confirmed. Once that
// arrives, the version waits for the one that is the last by then, until there is none.
// So a confirmed chunk leads to its files without a list of the chunks of every file.

// Awaited is the chunk that a version waits for. All chunks after it are confirmed.
type Awaited struct {
	Chunk ChunkID
	Index int // in the file, from 0
}

func awaitedBy(v *ent.FileVersion, ref ManifestRef) *Awaited {
	if v.WaitsFor == nil {
		return nil
	}
	return &Awaited{ChunkID{*v.WaitsFor, ref.Owner()}, *v.WaitsForIndex}
}

// chunkLookup says which chunks are confirmed, and remembers those that are.
type chunkLookup struct {
	store     *ChunkStore
	confirmed map[ChunkID]bool
}

func (l *chunkLookup) load(ctx context.Context, ids []ChunkID) error {
	ids = slices.DeleteFunc(slices.Clone(ids), func(id ChunkID) bool { return l.confirmed[id] })
	slices.SortFunc(ids, compareChunks)
	for batch := range slices.Chunk(slices.Compact(ids), MaxChunksPerCall) {
		known, err := l.store.GetChunks(ctx, batch)
		if err != nil {
			return err
		}
		for id, meta := range known {
			if meta.State == ChunkStateValidated {
				l.confirmed[id] = true
			}
		}
	}
	return nil
}

// last returns the last chunk before an index that isn't confirmed, or nil. chunks returns
// count of them from an index on.
func (l *chunkLookup) last(ctx context.Context, before int, chunks func(first, count int) ([]ChunkID, error)) (*Awaited, error) {
	for end := before; end > 0; end -= MaxChunksPerCall {
		first := max(0, end-MaxChunksPerCall)
		ids, err := chunks(first, end-first)
		if err != nil {
			return nil, err
		}
		if err := l.load(ctx, ids); err != nil {
			return nil, err
		}
		for i, id := range slices.Backward(ids) {
			if !l.confirmed[id] {
				return &Awaited{id, first + i}, nil
			}
		}
	}
	return nil, nil
}

// WaitsFor returns what Content.WaitsFor is for files with these chunks.
func (f *FSOps) WaitsFor(ctx context.Context, files [][]ChunkID) ([]*Awaited, error) {
	out := make([]*Awaited, len(files))
	if f.ChunkStore == nil {
		return out, nil
	}
	l := &chunkLookup{f.ChunkStore, map[ChunkID]bool{}}
	// The ends of all files at once, which is all there is of small ones.
	var ends []ChunkID
	for _, ids := range files {
		ends = append(ends, ids[max(0, len(ids)-MaxChunksPerCall):]...)
	}
	if err := l.load(ctx, ends); err != nil {
		return nil, err
	}
	for i, ids := range files {
		var err error
		out[i], err = l.last(ctx, len(ids), func(first, count int) ([]ChunkID, error) { return ids[first : first+count], nil })
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ChunksArrived moves on the files that wait for one of these chunks. Call it after they
// are confirmed. It may be called any number of times.
func (f *FSOps) ChunksArrived(ctx context.Context, ids []ChunkID) error {
	for len(ids) > 0 {
		arrived := map[ChunkID]bool{}
		var hashes []string
		for _, id := range ids {
			arrived[id] = true
			hashes = append(hashes, id.Hash)
		}
		waiting, err := f.db.FileVersion.Query().Where(fileversion.WaitsForIn(hashes...)).All(ctx)
		if err != nil {
			return fmt.Errorf("failed to look for files that wait for chunks: %w", err)
		}
		// The next one may arrive before anybody knows that it is waited for.
		ids = nil
		l := &chunkLookup{f.ChunkStore, map[ChunkID]bool{}}
		for _, v := range waiting {
			ref, err := ParseManifestRef(v.Manifest)
			if err != nil {
				return fmt.Errorf("version %s: %w", v.ID, err)
			}
			was := awaitedBy(v, ref)
			if !arrived[was.Chunk] {
				continue // it waits for the same bytes, but of another owner
			}
			next, err := l.last(ctx, was.Index+1, func(first, count int) ([]ChunkID, error) {
				return f.manifests.Chunks(ctx, ref, first, count)
			})
			if err != nil {
				return err
			}
			if next != nil && *next == *was {
				continue
			}
			if err := f.nowWaitsFor(ctx, v, next); err != nil {
				return err
			}
			if next != nil {
				ids = append(ids, next.Chunk)
			}
		}
	}
	return nil
}

func (f *FSOps) nowWaitsFor(ctx context.Context, v *ent.FileVersion, next *Awaited) error {
	item, err := f.db.DriveItem.Query().Where(driveitem.ID(v.FileID)).Select(driveitem.FieldDriveID).Only(ctx)
	if ent.IsNotFound(err) {
		return nil // deleted meanwhile
	}
	if err != nil {
		return err
	}
	arrived := false
	err = f.db.ChangeDrive(ctx, item.DriveID, func(ctx context.Context, tx *ent.Tx) error {
		arrived = false // it may run again
		u := tx.FileVersion.Update().Where(fileversion.ID(v.ID), fileversion.WaitsFor(*v.WaitsFor), fileversion.WaitsForIndex(*v.WaitsForIndex))
		if next != nil {
			u.SetWaitsFor(next.Chunk.Hash).SetWaitsForIndex(next.Index)
		} else {
			u.ClearWaitsFor().ClearWaitsForIndex()
		}
		if n, err := u.Save(ctx); err != nil || n == 0 {
			if err == nil {
				err = db.ErrNothingChanged // somebody else did it, or the version is gone
			}
			return err
		}
		if next != nil {
			return nil
		}
		arrived = true
		item, err := tx.DriveItem.Get(ctx, v.FileID)
		if err != nil || item.CurrentVersionID == nil || *item.CurrentVersionID != v.ID {
			return err
		}
		return tx.DriveItem.UpdateOne(item).SetProcessing(false).
			SetUpdatedAt(item.UpdatedAt). // its content is as old as before
			Exec(ctx)
	})
	if err == nil && arrived {
		telemetry.ProcessingTime.Since(ctx, v.CreatedAt)
		f.WantThumbnails(ctx, map[string]Content{v.ID: {Size: v.Size, MimeType: v.MimeType, Thumbnail: deref(v.Thumbnail)}})
	}
	return err
}

// CheckArrived is ChunksArrived for versions that were just saved: what they wait for may
// have arrived while they were. Call it after the commit.
func (f *FSOps) CheckArrived(ctx context.Context, waitsFor ...*Awaited) {
	var ids []ChunkID
	for _, a := range waitsFor {
		if a != nil {
			ids = append(ids, a.Chunk)
		}
	}
	// The files are saved, whether or not the caller is still there.
	if err := f.ChunksArrived(context.WithoutCancel(ctx), ids); err != nil {
		log.Printf("fsops: could not check whether the chunks of new files arrived: %v", err)
	}
}
