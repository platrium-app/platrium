package jobs

import (
	"context"
	"fmt"
	"log"

	"platrium/internal/fsops"
	"platrium/internal/infra/storage"
)

// ConfirmChunks makes chunks usable once storage has them. Until then nobody can
// download them, and an upload of the same bytes sends them again.
type ConfirmChunks struct {
	Chunks  *fsops.ChunkStore
	Storage *storage.Manager
}

func (*ConfirmChunks) Description() string { return "Records the chunks that storage has received." }

func (j *ConfirmChunks) Run(ctx context.Context, args storage.ConfirmChunksArgs) (string, error) {
	return "", j.RunBatch(ctx, []storage.ConfirmChunksArgs{args})
}

// RunBatch records all of them. It goes in one transaction for each
// fsops.MaxChunksPerCall chunks, which is what makes big uploads fast.
func (j *ConfirmChunks) RunBatch(ctx context.Context, args []storage.ConfirmChunksArgs) error {
	var copies []fsops.ChunkCopy
	for _, a := range args {
		c, ok := storage.ParseChunkPath(a.Backend, a.Path)
		if !ok {
			log.Printf("confirm_chunks: storage backend %s has an object that is no chunk: %q", a.Backend, a.Path)
			continue
		}
		copies = append(copies, c)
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
