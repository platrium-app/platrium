package jobs

import (
	"context"
	"log"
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

func (j *PurgeExpiredTrash) Run(ctx context.Context, _ PurgeExpiredTrashArgs) error {
	n, err := j.FSOps.PurgeTrash(ctx, time.Now().Add(-purgeDelay))
	if n > 0 {
		log.Printf("purge_expired_trash: deleted %d items that were in the trash, with everything in them", n)
	}
	return err
}
