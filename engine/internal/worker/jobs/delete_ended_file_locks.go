package jobs

import (
	"context"
	"fmt"

	"platrium/internal/fsops"
)

type DeleteEndedFileLocksArgs struct{}

func (DeleteEndedFileLocksArgs) JobName() string { return "delete_ended_file_locks" }

// DeleteEndedFileLocks removes locks that ended and that nobody came back to.
type DeleteEndedFileLocks struct{ FSOps *fsops.FSOps }

func (*DeleteEndedFileLocks) Description() string {
	return "Deletes the locks of files that ended more than a day ago."
}

func (j *DeleteEndedFileLocks) Run(ctx context.Context, _ DeleteEndedFileLocksArgs) (string, error) {
	n, err := j.FSOps.DeleteEndedLocks(ctx)
	return fmt.Sprintf("Locks deleted: %d.", n), err
}
