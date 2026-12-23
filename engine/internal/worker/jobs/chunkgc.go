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
	"platrium/internal/infra/db/ent/predicate"
	"platrium/internal/infra/db/ent/purgedversion"
	"platrium/internal/infra/storage"
)

const (
	// chunkGrace is how long a chunk counts as used after it last was. An upload has
	// 24 hours until its file exists, a download may go on after its file is gone,
	// and only the day of the last use is known.
	chunkGrace = 3 * 24 * time.Hour

	// Out of 1000 unused chunks, about one is taken for a used one.
	chunkFilterError = 0.001

	versionPage  = 500
	chunkPage    = 1000
	manifestStep = 16 * 1024 // chunks of a manifest, 512 KiB of hashes
)

type ChunkGCArgs struct{}

func (ChunkGCArgs) JobName() string { return "chunkgc" }

// ChunkGC looks for chunks that no file uses, and reports how many there are and
// how much space they take. It changes nothing.
//
// First it reads the manifests of all versions and puts their chunks in a Bloom
// filter, and those of versions that were just deleted in another. Then it goes
// through all chunks and counts those that aren't in the first. A filter may take an unused chunk for a used one, never the other way round, and
// needs about 2 bytes per chunk where a list would take 32.
type ChunkGC struct {
	DB        *db.DB
	Manifests *fsops.ManifestStore
	Chunks    *fsops.ChunkStore
	Storage   *storage.Manager
}

// chunkReport is what ChunkGC finds out.
type chunkReport struct {
	Chunks int        // all there are
	Unused chunkTotal // those that no file uses
	Recent chunkTotal // those that no file uses either, but that were in use lately
}

type chunkTotal struct {
	Chunks int
	Bytes  int64 // what they take up in storage
}

func (t chunkTotal) String() string {
	return fmt.Sprintf("%d (%.1f MB)", t.Chunks, float64(t.Bytes)/1e6)
}

func (*ChunkGC) Description() string {
	return "Reports how much of the stored data no file uses any more. Deletes nothing."
}

func (j *ChunkGC) Run(ctx context.Context, _ ChunkGCArgs) (string, error) {
	r, err := j.report(ctx, time.Now())
	if err != nil {
		return "", err
	}
	return r.String(), nil
}

func (r chunkReport) String() string {
	return fmt.Sprintf("Stored chunks: %d. Not used by any file: %s. Unused but recent: %s, which would be deleted "+
		"if still unused after %d days. Nothing was deleted.", r.Chunks, r.Unused, r.Recent, chunkGrace/(24*time.Hour))
}

func (j *ChunkGC) report(ctx context.Context, now time.Time) (chunkReport, error) {
	since := now.Add(-chunkGrace).UTC()
	// Any manifest that can't be read ends the run: its chunks would look unused.
	used, purged, err := j.usedChunks(ctx, since)
	if err != nil {
		return chunkReport{}, err
	}

	var r chunkReport
	for cursor := ""; ; {
		page, next, err := j.Chunks.ListChunks(ctx, cursor, chunkPage)
		if err != nil {
			return chunkReport{}, fmt.Errorf("failed to list the chunks: %w", err)
		}
		var unused, recent []fsops.ChunkCopy
		for hash, meta := range page {
			key, err := chunkHash(hash)
			if err != nil {
				return chunkReport{}, err
			}
			// The day of the last use counts to its end.
			lastUsed := time.Unix(meta.LastReferencedDay, 0).Add(24 * time.Hour)
			switch {
			case used.Test(key):
			case !lastUsed.Before(since) || purged.Test(key):
				recent = append(recent, meta.Copy(hash))
			default:
				unused = append(unused, meta.Copy(hash))
			}
		}
		r.Chunks += len(page)
		if err := j.add(ctx, &r.Unused, unused); err != nil {
			return chunkReport{}, err
		}
		if err := j.add(ctx, &r.Recent, recent); err != nil {
			return chunkReport{}, err
		}
		if next == "" {
			return r, nil
		}
		cursor = next
	}
}

// add counts chunks and looks up their size.
func (j *ChunkGC) add(ctx context.Context, t *chunkTotal, chunks []fsops.ChunkCopy) error {
	sizes, err := j.Storage.ChunkSizes(ctx, chunks)
	if err != nil {
		return fmt.Errorf("failed to look up the size of chunks: %w", err)
	}
	t.Chunks += len(chunks)
	for _, size := range sizes {
		t.Bytes += size
	}
	return nil
}

// usedChunks returns two filters: one with the chunks of every version, and one
// with those of versions that were deleted after since.
func (j *ChunkGC) usedChunks(ctx context.Context, since time.Time) (used, purged *bloom.BloomFilter, err error) {
	started := time.Now().UTC()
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

	// Versions are read in the order of their random IDs, so the first pass misses
	// some that are added while it runs. Their chunks would be reported as unused but
	// recent. The minutes allow for engines whose clocks differ.
	if err := j.addVersions(ctx, used, fileversion.CreatedAtGTE(started.Add(-5*time.Minute))); err != nil {
		return nil, nil, err
	}
	return used, purged, nil
}

// addVersions puts the chunks of the versions that match in the filter.
func (j *ChunkGC) addVersions(ctx context.Context, filter *bloom.BloomFilter, match ...predicate.FileVersion) error {
	for last := ""; ; {
		rows, err := j.DB.FileVersion.Query().Where(match...).Where(fileversion.IDGT(last)).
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
	n := 1 // the library divides by it, so it must not be 0
	for _, s := range sums {
		n += s
	}
	return bloom.NewWithEstimates(uint(n), chunkFilterError)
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
