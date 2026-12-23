package jobs

import (
	"context"
	"fmt"

	"platrium/internal/fsops"
)

type PurgeExpiredTrashArgs struct{}

func (PurgeExpiredTrashArgs) JobName() string { return "purge_expired_trash" }

// PurgeExpiredTrash deletes for good what has been in the trash for too long, and
// what somebody chose to delete forever.
type PurgeExpiredTrash struct{ FSOps *fsops.FSOps }

func (*PurgeExpiredTrash) Description() string {
	return "Deletes files and folders for good once their time in the trash is up."
}

func (j *PurgeExpiredTrash) Run(ctx context.Context, _ PurgeExpiredTrashArgs) (string, error) {
	n, err := j.FSOps.PurgeTrash(ctx)
	return fmt.Sprintf("Items deleted from the trash, with everything in them: %d.", n), err
}
