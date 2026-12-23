package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"slices"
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

	// Out of 1000 unused chunks, about one is taken for a used one.
	chunkFilterError = 0.001

	versionPage  = 500
	chunkPage    = 1000
	manifestStep = 16 * 1024 // chunks of a manifest, 512 KiB of hashes
)

type ChunkGCArgs struct{}

func (ChunkGCArgs) JobName() string { return "chunkgc" }

// ChunkGC looks for chunks that no file uses, and logs how many there are and how
// much space they take. It changes nothing.
//
// First it reads the manifests of all versions and puts their chunks in a Bloom
// filter. Then it goes through all chunks and counts those that aren't in it. The
// filter may take an unused chunk for a used one, never the other way round, and
// needs about 2 bytes per chunk where a list would take 32.
type ChunkGC struct {
	DB        *db.DB
	Manifests *fsops.ManifestStore
	Chunks    *fsops.ChunkStore
	Storage   *storage.Manager
}

// chunkReport is what ChunkGC finds out.
type chunkReport struct {
	Chunks int   // all there are
	Unused int   // those that no file uses
	Bytes  int64 // what the unused ones take up in storage
}

func (j *ChunkGC) Run(ctx context.Context, _ ChunkGCArgs) error {
	r, err := j.report(ctx, time.Now())
	if err != nil {
		return err
	}
	log.Printf("chunkgc: %d of %d stored chunks are not used by any file and take up %.1f MB. Nothing was deleted",
		r.Unused, r.Chunks, float64(r.Bytes)/1e6)
	return nil
}

func (j *ChunkGC) report(ctx context.Context, now time.Time) (chunkReport, error) {
	since := now.Add(-chunkGrace).UTC()
	// Any manifest that can't be read ends the run: its chunks would look unused.
	used, err := j.usedChunks(ctx, since)
	if err != nil {
		return chunkReport{}, err
	}

	var r chunkReport
	for cursor := ""; ; {
		page, next, err := j.Chunks.ListChunks(ctx, cursor, chunkPage)
		if err != nil {
			return chunkReport{}, fmt.Errorf("failed to list the chunks: %w", err)
		}
		var unused []fsops.ChunkCopy
		for hash, meta := range page {
			key, err := chunkHash(hash)
			if err != nil {
				return chunkReport{}, err
			}
			// The day of the last use counts to its end.
			lastUsed := time.Unix(meta.LastReferencedDay, 0).Add(24 * time.Hour)
			if lastUsed.Before(since) && !used.Test(key) {
				unused = append(unused, meta.Copy(hash))
			}
		}
		sizes, err := j.Storage.ChunkSizes(ctx, unused)
		if err != nil {
			return chunkReport{}, fmt.Errorf("failed to look up the size of chunks: %w", err)
		}
		r.Chunks += len(page)
		r.Unused += len(unused)
		for _, size := range sizes {
			r.Bytes += size
		}
		if next == "" {
			return r, nil
		}
		cursor = next
	}
}

// usedChunks returns a filter with the chunks of every version, and of those that
// were deleted after since.
func (j *ChunkGC) usedChunks(ctx context.Context, since time.Time) (*bloom.BloomFilter, error) {
	var current, deleted []int
	err := j.DB.FileVersion.Query().Aggregate(sum(fileversion.FieldChunkCount)).Scan(ctx, &current)
	if err == nil {
		err = j.DB.PurgedVersion.Query().Where(purgedversion.PurgedAtGTE(since)).
			Aggregate(sum(purgedversion.FieldChunkCount)).Scan(ctx, &deleted)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to count the chunks of versions: %w", err)
	}
	total := 0
	for _, n := range slices.Concat(current, deleted) {
		total += n
	}
	// The library divides by the number of hashes, so it must not be 0.
	used := bloom.NewWithEstimates(uint(max(total, 1)), chunkFilterError)

	// Deleted versions come second. One that is deleted meanwhile is then found in
	// at least one of the two tables.
	for last := ""; ; {
		rows, err := j.DB.FileVersion.Query().Where(fileversion.IDGT(last)).
			Order(fileversion.ByID()).Limit(versionPage).
			Select(fileversion.FieldID, fileversion.FieldManifest).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list versions: %w", err)
		}
		for _, v := range rows {
			if err := j.addManifest(ctx, used, v.ID, v.Manifest); err != nil {
				return nil, err
			}
		}
		if len(rows) < versionPage {
			break
		}
		last = rows[len(rows)-1].ID
	}
	for last := ""; ; {
		rows, err := j.DB.PurgedVersion.Query().
			Where(purgedversion.IDGT(last), purgedversion.PurgedAtGTE(since)).
			Order(purgedversion.ByID()).Limit(versionPage).
			Select(purgedversion.FieldID, purgedversion.FieldManifest).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list deleted versions: %w", err)
		}
		for _, v := range rows {
			if err := j.addManifest(ctx, used, v.ID, v.Manifest); err != nil {
				return nil, err
			}
		}
		if len(rows) < versionPage {
			return used, nil
		}
		last = rows[len(rows)-1].ID
	}
}

// addManifest puts the chunks of a version in the filter.
func (j *ChunkGC) addManifest(ctx context.Context, used *bloom.BloomFilter, versionID string, manifest []byte) error {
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
			used.Add(key)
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
