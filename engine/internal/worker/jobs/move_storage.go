package jobs

import (
	"context"

	"platrium/internal/infra/storage"
)

// MoveStorage moves the files of a storage backend to another one, or those of a tenant to its
// pool, a part at a time.
type MoveStorage struct{ Backends *storage.Backends }

func (*MoveStorage) Description() string {
	return "Moves files from one storage backend to another, or those of a tenant to its storage pool."
}

func (j *MoveStorage) Run(ctx context.Context, args storage.MoveArgs) (string, error) {
	return "", j.Backends.MoveFiles(ctx, args)
}
