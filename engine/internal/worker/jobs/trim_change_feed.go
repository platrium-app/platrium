package jobs

import (
	"context"
	"fmt"

	"platrium/internal/fsops"
)

type TrimChangeFeedArgs struct{}

func (TrimChangeFeedArgs) JobName() string { return "trim_change_feed" }

// TrimChangeFeed forgets which items were deleted for good long ago.
type TrimChangeFeed struct{ FSOps *fsops.FSOps }

func (*TrimChangeFeed) Description() string {
	return "Forgets what was deleted long ago. Apps that haven't connected since then list everything again."
}

func (j *TrimChangeFeed) Run(ctx context.Context, _ TrimChangeFeedArgs) (string, error) {
	n, err := j.FSOps.TrimFeed(ctx)
	return fmt.Sprintf("Deleted items forgotten: %d.", n), err
}
