package jobs

import (
	"context"
	"errors"
	"fmt"

	"platrium/internal/fsops"
)

// thinBatch is how many requests are taken at once. An app that saves all the time
// makes many for the same file, and one look at that file is enough for all of them.
const thinBatch = 100

type ThinVersionsArgs struct {
	FileID string `json:"file_id" help:"The file whose old versions to thin out."`
}

func (ThinVersionsArgs) JobName() string { return "thin_versions" }

// ThinVersions deletes old versions of a file that was just saved.
type ThinVersions struct{ FSOps *fsops.FSOps }

func (*ThinVersions) Description() string {
	return "Thins out the old versions of a file after it was saved."
}

func (j *ThinVersions) Run(ctx context.Context, args ThinVersionsArgs) (string, error) {
	n, err := j.FSOps.ThinVersions(ctx, args.FileID)
	return fmt.Sprintf("Versions deleted: %d.", n), err
}

func (j *ThinVersions) RunBatch(ctx context.Context, args []ThinVersionsArgs) error {
	seen := map[ThinVersionsArgs]bool{}
	var failed []error
	for _, a := range args {
		if seen[a] {
			continue
		}
		seen[a] = true
		if _, err := j.Run(ctx, a); err != nil {
			failed = append(failed, fmt.Errorf("file %s: %w", a.FileID, err))
		}
	}
	return errors.Join(failed...)
}
