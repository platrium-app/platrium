package jobs

import (
	"context"
	"fmt"
	"log"

	"platrium/internal/fsops"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/telemetry"
)

// StorageEvents makes chunks usable once storage reports that it has them. Until
// then nobody can download them, and an upload of the same bytes sends them again.
type StorageEvents struct {
	Chunks  *fsops.ChunkStore
	FSOps   *fsops.FSOps
	Storage *storage.Manager
}

func (*StorageEvents) Description() string { return "Records the chunks that storage has received." }

func (j *StorageEvents) Run(ctx context.Context, args storage.StorageEventArgs) (string, error) {
	return "", j.RunBatch(ctx, []storage.StorageEventArgs{args})
}

// RunBatch records all of them. It goes in one transaction for each
// fsops.MaxChunksPerCall chunks, which is what makes big uploads fast.
func (j *StorageEvents) RunBatch(ctx context.Context, args []storage.StorageEventArgs) error {
	var copies []fsops.ChunkCopy
	for _, a := range args {
		if test, err := j.Storage.ReportTest(ctx, a); err != nil {
			return err
		} else if test {
			continue
		}
		c, ok := storage.ParseChunkPath(a.Backend, a.Path)
		if !ok {
			log.Printf("storage_events: storage backend %s has an object that is no chunk: %q", a.Backend, a.Path)
			continue
		}
		copies = append(copies, c)
	}
	for len(copies) > 0 {
		n := min(len(copies), fsops.MaxChunksPerCall)
		unused, err := j.Chunks.AddValidatedChunks(ctx, copies[:n])
		if err := j.Storage.DeleteChunks(ctx, unused); err != nil {
			// Only wasted space: nothing points at these.
			log.Printf("storage_events: some duplicate chunks could not be deleted: %v", err)
		}
		if err != nil {
			return fmt.Errorf("failed to record %d chunks: %w", n, err)
		}
		for _, c := range copies[:n] {
			telemetry.UploadChunks.Add(ctx, 1, j.Storage.Kind(c.BackendID), telemetry.Confirmed)
		}
		// After a crash, this is reached again with the same chunks.
		ids := make([]fsops.ChunkID, n)
		for i, c := range copies[:n] {
			ids[i] = c.ChunkID
		}
		if err := j.FSOps.ChunksArrived(ctx, ids); err != nil {
			return err
		}
		copies = copies[n:]
	}
	return nil
}
