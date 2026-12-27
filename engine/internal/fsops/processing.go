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
	Hash  string
	Index int // in the file, from 0
}

func awaitedBy(v *ent.FileVersion) *Awaited {
	if v.WaitsFor == nil {
		return nil
	}
	return &Awaited{*v.WaitsFor, *v.WaitsForIndex}
}

// chunkLookup says which chunks are confirmed, and remembers those that are.
type chunkLookup struct {
	store     *ChunkStore
	confirmed map[string]bool
}

func (l *chunkLookup) load(ctx context.Context, hashes []string) error {
	hashes = slices.DeleteFunc(slices.Clone(hashes), func(h string) bool { return l.confirmed[h] })
	slices.Sort(hashes)
	for batch := range slices.Chunk(slices.Compact(hashes), MaxChunksPerCall) {
		known, err := l.store.GetChunks(ctx, batch)
		if err != nil {
			return err
		}
		for h, meta := range known {
			if meta.State == ChunkStateValidated {
				l.confirmed[h] = true
			}
		}
	}
	return nil
}

// last returns the last chunk before an index that isn't confirmed, or nil. chunks returns
// count of them from an index on.
func (l *chunkLookup) last(ctx context.Context, before int, chunks func(first, count int) ([]string, error)) (*Awaited, error) {
	for end := before; end > 0; end -= MaxChunksPerCall {
		first := max(0, end-MaxChunksPerCall)
		hashes, err := chunks(first, end-first)
		if err != nil {
			return nil, err
		}
		if err := l.load(ctx, hashes); err != nil {
			return nil, err
		}
		for i, h := range slices.Backward(hashes) {
			if !l.confirmed[h] {
				return &Awaited{h, first + i}, nil
			}
		}
	}
	return nil, nil
}

// WaitsFor returns what Content.WaitsFor is for files with these chunks.
func (f *FSOps) WaitsFor(ctx context.Context, files [][]string) ([]*Awaited, error) {
	out := make([]*Awaited, len(files))
	if f.ChunkStore == nil {
		return out, nil
	}
	l := &chunkLookup{f.ChunkStore, map[string]bool{}}
	// The ends of all files at once, which is all there is of small ones.
	var ends []string
	for _, hashes := range files {
		ends = append(ends, hashes[max(0, len(hashes)-MaxChunksPerCall):]...)
	}
	if err := l.load(ctx, ends); err != nil {
		return nil, err
	}
	for i, hashes := range files {
		var err error
		out[i], err = l.last(ctx, len(hashes), func(first, count int) ([]string, error) { return hashes[first : first+count], nil })
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ChunksArrived moves on the files that wait for one of these chunks. Call it after they
// are confirmed. It may be called any number of times.
func (f *FSOps) ChunksArrived(ctx context.Context, hashes []string) error {
	for len(hashes) > 0 {
		waiting, err := f.db.FileVersion.Query().Where(fileversion.WaitsForIn(hashes...)).All(ctx)
		if err != nil {
			return fmt.Errorf("failed to look for files that wait for chunks: %w", err)
		}
		// The next one may arrive before anybody knows that it is waited for.
		hashes = nil
		l := &chunkLookup{f.ChunkStore, map[string]bool{}}
		for _, v := range waiting {
			ref, err := ParseManifestRef(v.Manifest)
			if err != nil {
				return fmt.Errorf("version %s: %w", v.ID, err)
			}
			was := awaitedBy(v)
			next, err := l.last(ctx, was.Index+1, func(first, count int) ([]string, error) {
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
				hashes = append(hashes, next.Hash)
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
			u.SetWaitsFor(next.Hash).SetWaitsForIndex(next.Index)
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
	}
	return err
}

// CheckArrived is ChunksArrived for versions that were just saved: what they wait for may
// have arrived while they were. Call it after the commit.
func (f *FSOps) CheckArrived(ctx context.Context, waitsFor ...*Awaited) {
	var hashes []string
	for _, a := range waitsFor {
		if a != nil {
			hashes = append(hashes, a.Hash)
		}
	}
	// The files are saved, whether or not the caller is still there.
	if err := f.ChunksArrived(context.WithoutCancel(ctx), hashes); err != nil {
		log.Printf("fsops: could not check whether the chunks of new files arrived: %v", err)
	}
}
