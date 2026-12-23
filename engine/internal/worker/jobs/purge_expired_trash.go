package jobs

import (
	"context"
	"fmt"
	"time"

	"platrium/internal/fsops"
)

// purgeDelay is how long after its time an item is purged. An engine whose clock
// is that much slow could still be restoring it.
const purgeDelay = 5 * time.Minute

type PurgeExpiredTrashArgs struct{}

func (PurgeExpiredTrashArgs) JobName() string { return "purge_expired_trash" }

// PurgeExpiredTrash deletes for good what has been in the trash for too long, and
// what somebody chose to delete forever.
type PurgeExpiredTrash struct{ FSOps *fsops.FSOps }

func (*PurgeExpiredTrash) Description() string {
	return "Deletes files and folders for good once their time in the trash is up."
}

func (j *PurgeExpiredTrash) Run(ctx context.Context, _ PurgeExpiredTrashArgs) (string, error) {
	n, err := j.FSOps.PurgeTrash(ctx, time.Now().Add(-purgeDelay))
	return fmt.Sprintf("Items deleted from the trash, with everything in them: %d.", n), err
}
