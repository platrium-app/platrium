package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/bits-and-blooms/bloom/v3"

	"platrium/internal/fsops"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/db/ent/purgedversion"
	"platrium/internal/infra/storage"
)

const (
	// chunkGrace is how long a chunk counts as used after it last was. An upload has
	// 24 hours until its file exists, a download may go on after its file is gone,
	// and only the day of the last use is known.
	chunkGrace = 3 * 24 * time.Hour

	// Out of 1000 unused chunks, about one is taken for a used one and kept.
	chunkFilterError = 0.001
	// minFilterChunks makes that rarer still for a small installation, where the same
	// chunk could be kept run after run. It costs 18 KB.
	minFilterChunks = 10_000

	versionPage  = 500
	manifestStep = 16 * 1024 // chunks of a manifest, 512 KiB of hashes
)

type ChunkGCArgs struct {
	ReportOnly bool `json:"report_only,omitempty" help:"Only report what would be deleted."`
}

func (ChunkGCArgs) JobName() string { return "chunkgc" }

// ChunkGC deletes the chunks that no file uses.
//
// First it reads the manifests of all versions and puts their chunks in a Bloom
// filter, and those of versions that were just deleted in another. Then it goes
// through all chunks and deletes those that are in neither and weren't used lately.
// A filter may take an unused chunk for a used one, never the other way round, and
// needs about 2 bytes per chunk where a list would take 32.
//
// A chunk goes in three steps: its record is marked, its bytes are deleted, its
// record is removed. A run that stops in between leaves a marked chunk, which counts
// as missing, and the next run finishes it.
type ChunkGC struct {
	DB        *db.DB
	Manifests *fsops.ManifestStore
	Chunks    *fsops.ChunkStore
	Storage   *storage.Manager
}

// chunkReport is what a run of ChunkGC found and did.
type chunkReport struct {
	Chunks int        // all there were
	Unused chunkTotal // no file uses these, so they were deleted, or would be
	Recent chunkTotal // no file uses these either, but they were in use lately
	Failed int        // unused, but could not be deleted
}

type chunkTotal struct {
	Chunks int
	Bytes  int64 // what they take up in storage
}

func (t chunkTotal) String() string {
	return fmt.Sprintf("%d (%.1f MB)", t.Chunks, float64(t.Bytes)/1e6)
}

func (*ChunkGC) Description() string {
	return "Deletes stored data that no file has used for at least 3 days, and reports how much space that freed."
}

func (j *ChunkGC) Run(ctx context.Context, args ChunkGCArgs) (string, error) {
	r, err := j.collect(ctx, time.Now(), args.ReportOnly)
	return r.text(args.ReportOnly), err
}

func (r chunkReport) text(reportOnly bool) string {
	deleted := "Deleted"
	if reportOnly {
		deleted = "Nothing was deleted. Would be deleted"
	}
	out := fmt.Sprintf("%s: %s. Unused but recent, so kept for now: %s. Chunks looked at: %d.", deleted, r.Unused, r.Recent, r.Chunks)
	if r.Failed > 0 {
		out += fmt.Sprintf(" Could not be deleted: %d.", r.Failed)
	}
	return out
}

// collect does the work. After an error, the report says how far it came.
func (j *ChunkGC) collect(ctx context.Context, now time.Time, reportOnly bool) (r chunkReport, err error) {
	since := now.Add(-chunkGrace).UTC()
	// Any manifest that can't be read ends the run before anything is deleted: its
	// chunks would look unused.
	used, purged, err := j.usedChunks(ctx, since)
	if err != nil {
		return r, err
	}

	var firstFailure error
	for cursor := ""; ; {
		page, next, err := j.Chunks.ListChunks(ctx, cursor, fsops.MaxChunksPerCall)
		if err != nil {
			return r, fmt.Errorf("failed to list the chunks: %w", err)
		}
		r.Chunks += len(page)
		unused, recent := map[string]*fsops.ChunkMetadata{}, map[string]*fsops.ChunkMetadata{}
		for hash, meta := range page {
			key, err := chunkHash(hash)
			if err != nil {
				return r, err
			}
			// The day of the last use counts to its end.
			lastUsed := time.Unix(meta.LastReferencedDay, 0).Add(24 * time.Hour)
			switch {
			case used.Test(key):
			case !lastUsed.Before(since) || purged.Test(key):
				recent[hash] = meta
			default:
				unused[hash] = meta
			}
		}
		if err := j.add(ctx, &r.Recent, copiesOf(recent)); err != nil {
			return r, err
		}
		if reportOnly {
			err = j.add(ctx, &r.Unused, copiesOf(unused))
		} else {
			err = j.delete(ctx, &r.Unused, unused)
		}
		if ctx.Err() != nil {
			return r, ctx.Err()
		}
		if err != nil {
			// The rest can still go. The next run tries these again.
			r.Failed += len(unused)
			if firstFailure == nil {
				firstFailure = err
			}
		}
		if next == "" {
			return r, firstFailure
		}
		cursor = next
	}
}

// delete deletes chunks that are unused, except those that somebody started to use
// since they were listed. The records go last, and only if all bytes are gone.
func (j *ChunkGC) delete(ctx context.Context, deleted *chunkTotal, unused map[string]*fsops.ChunkMetadata) error {
	marked, err := j.Chunks.MarkUnusedChunks(ctx, unused)
	if err != nil {
		return fmt.Errorf("failed to mark chunks: %w", err)
	}
	var total chunkTotal
	if err := j.add(ctx, &total, marked); err != nil { // sizes can't be looked up later
		return err
	}
	if err := j.Storage.DeleteChunks(ctx, marked); err != nil {
		return fmt.Errorf("failed to delete chunks: %w", err)
	}
	deleted.Chunks += total.Chunks
	deleted.Bytes += total.Bytes
	if err := j.Chunks.RemoveMarkedChunks(ctx, marked); err != nil {
		return fmt.Errorf("failed to remove the records of deleted chunks: %w", err)
	}
	return nil
}

func copiesOf(chunks map[string]*fsops.ChunkMetadata) []fsops.ChunkCopy {
	out := make([]fsops.ChunkCopy, 0, len(chunks))
	for hash, meta := range chunks {
		out = append(out, meta.Copies(hash)...)
	}
	return out
}

// add counts chunks and looks up their size.
func (j *ChunkGC) add(ctx context.Context, t *chunkTotal, copies []fsops.ChunkCopy) error {
	sizes, err := j.Storage.ChunkSizes(ctx, copies)
	if err != nil {
		return fmt.Errorf("failed to look up the size of chunks: %w", err)
	}
	chunks := map[string]bool{} // one that moves to other storage has two copies
	for _, c := range copies {
		chunks[c.Hash] = true
	}
	t.Chunks += len(chunks)
	for _, size := range sizes {
		t.Bytes += size
	}
	return nil
}

// usedChunks returns two filters: one with the chunks of every version, and one
// with those of versions that were deleted after since.
//
// Versions are read in the order of their random IDs, so some that are added
// meanwhile are missed. Their chunks are safe all the same. An upload used them
// within the last 24 hours, or they belong to an older version that was copied, and
// that one is found here, deleted or not.
func (j *ChunkGC) usedChunks(ctx context.Context, since time.Time) (used, purged *bloom.BloomFilter, err error) {
	var sums []int
	if err := j.DB.FileVersion.Query().Aggregate(sum(fileversion.FieldChunkCount)).Scan(ctx, &sums); err != nil {
		return nil, nil, fmt.Errorf("failed to count the chunks of versions: %w", err)
	}
	used = newFilter(sums)
	sums = nil
	if err := j.DB.PurgedVersion.Query().Where(purgedversion.PurgedAtGTE(since)).
		Aggregate(sum(purgedversion.FieldChunkCount)).Scan(ctx, &sums); err != nil {
		return nil, nil, fmt.Errorf("failed to count the chunks of deleted versions: %w", err)
	}
	purged = newFilter(sums)

	// Deleted versions come second. One that is deleted meanwhile is then found in
	// at least one of the two tables.
	if err := j.addVersions(ctx, used); err != nil {
		return nil, nil, err
	}
	for last := ""; ; {
		rows, err := j.DB.PurgedVersion.Query().
			Where(purgedversion.IDGT(last), purgedversion.PurgedAtGTE(since)).
			Order(purgedversion.ByID()).Limit(versionPage).
			Select(purgedversion.FieldID, purgedversion.FieldManifest).All(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to list deleted versions: %w", err)
		}
		for _, v := range rows {
			if err := j.addManifest(ctx, purged, v.ID, v.Manifest); err != nil {
				return nil, nil, err
			}
		}
		if len(rows) < versionPage {
			break
		}
		last = rows[len(rows)-1].ID
	}
	return used, purged, nil
}

// addVersions puts the chunks of all versions in the filter.
func (j *ChunkGC) addVersions(ctx context.Context, filter *bloom.BloomFilter) error {
	for last := ""; ; {
		rows, err := j.DB.FileVersion.Query().Where(fileversion.IDGT(last)).
			Order(fileversion.ByID()).Limit(versionPage).
			Select(fileversion.FieldID, fileversion.FieldManifest).All(ctx)
		if err != nil {
			return fmt.Errorf("failed to list versions: %w", err)
		}
		for _, v := range rows {
			if err := j.addManifest(ctx, filter, v.ID, v.Manifest); err != nil {
				return err
			}
		}
		if len(rows) < versionPage {
			return nil
		}
		last = rows[len(rows)-1].ID
	}
}

// newFilter returns a filter for as many chunks as a query added up.
func newFilter(sums []int) *bloom.BloomFilter {
	n := 0
	for _, s := range sums {
		n += s
	}
	return bloom.NewWithEstimates(uint(max(n, minFilterChunks)), chunkFilterError)
}

// addManifest puts the chunks of a version in the filter.
func (j *ChunkGC) addManifest(ctx context.Context, filter *bloom.BloomFilter, versionID string, manifest []byte) error {
	ref, err := fsops.ParseManifestRef(manifest)
	if err != nil {
		return fmt.Errorf("version %s: %w", versionID, err)
	}
	for first := 0; first < ref.Chunks(); first += manifestStep {
		hashes, err := j.Manifests.Chunks(ctx, ref, first, manifestStep)
		if err != nil {
			return fmt.Errorf("version %s: %w", versionID, err)
		}
		for _, hash := range hashes {
			key, err := chunkHash(hash)
			if err != nil {
				return fmt.Errorf("version %s: %w", versionID, err)
			}
			filter.Add(key)
		}
	}
	return nil
}

// chunkHash turns the name of a chunk into the bytes of its hash.
func chunkHash(name string) ([]byte, error) {
	b, err := hex.DecodeString(name)
	if err != nil || len(b) != sha256.Size {
		return nil, fmt.Errorf("chunk %q is not named by a SHA-256 hash", name)
	}
	return b, nil
}

// sum adds up a column. Unlike ent.Sum, it is 0 and not NULL without any rows.
func sum(column string) ent.AggregateFunc {
	return func(s *sql.Selector) string { return "COALESCE(" + sql.Sum(s.C(column)) + ", 0)" }
}
