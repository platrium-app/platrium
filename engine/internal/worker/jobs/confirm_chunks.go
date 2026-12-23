package jobs

import (
	"context"
	"fmt"
	"log"

	"platrium/internal/fsops"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
)

// ConfirmChunks makes chunks usable once storage says that they arrived. Until
// then nobody can download them, and an upload of the same bytes sends them again.
type ConfirmChunks struct {
	Chunks  *fsops.ChunkStore
	Storage *storage.Manager
	// BackendID is the storage backend whose events these are, and Parse reads one.
	BackendID string
	Parse     func(message []byte) (paths []string, err error)
}

func (*ConfirmChunks) JobName() string { return "confirm_chunks" }

// Handle records everything that the messages report. It goes in one transaction for
// each fsops.MaxChunksPerCall chunks, which is what makes big uploads fast.
func (j *ConfirmChunks) Handle(ctx context.Context, msgs []queue.Message) error {
	var copies []fsops.ChunkCopy
	for _, m := range msgs {
		paths, err := j.Parse(m.Body)
		if err != nil {
			log.Printf("confirm_chunks: skipping an event of storage backend %s that can't be read: %v", j.BackendID, err)
			continue
		}
		for _, p := range paths {
			c, ok := storage.ParseChunkPath(j.BackendID, p)
			if !ok {
				log.Printf("confirm_chunks: storage backend %s has an object that is no chunk: %q", j.BackendID, p)
				continue
			}
			copies = append(copies, c)
		}
	}
	for len(copies) > 0 {
		n := min(len(copies), fsops.MaxChunksPerCall)
		unused, err := j.Chunks.AddValidatedChunks(ctx, copies[:n])
		if err != nil {
			return fmt.Errorf("failed to record %d chunks: %w", n, err)
		}
		if err := j.Storage.DeleteChunks(ctx, unused); err != nil {
			// Only wasted space: nothing points at these.
			log.Printf("confirm_chunks: some duplicate chunks could not be deleted: %v", err)
		}
		copies = copies[n:]
	}
	return nil
}
