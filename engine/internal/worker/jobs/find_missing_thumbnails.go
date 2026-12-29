package jobs

import (
	"context"
	"fmt"
	"time"

	"platrium/internal/fsops"
)

const (
	// thumbnailsTake is how long a new version may wait for its thumbnail.
	thumbnailsTake = time.Hour
	// missingAtOnce is how many a run asks for, so that new files don't wait behind all others.
	missingAtOnce = 500
)

type FindMissingThumbnailsArgs struct{}

func (FindMissingThumbnailsArgs) JobName() string { return "find_missing_thumbnails" }

// FindMissingThumbnails asks for the thumbnails of versions whose request got lost, or that are
// from before there were any.
type FindMissingThumbnails struct{ FSOps *fsops.FSOps }

func (*FindMissingThumbnails) Description() string {
	return "Looks for files that should have a thumbnail and don't, and has up to 500 of them made."
}

func (j *FindMissingThumbnails) Run(ctx context.Context, _ FindMissingThumbnailsArgs) (string, error) {
	ids, err := j.FSOps.MissingThumbnails(ctx, time.Now().UTC().Add(-thumbnailsTake), missingAtOnce)
	if err != nil {
		return "", err
	}
	if len(ids) > 0 && j.FSOps.ThumbnailsWanted != nil {
		j.FSOps.ThumbnailsWanted(ctx, ids)
	}
	return fmt.Sprintf("Thumbnails asked for: %d.", len(ids)), nil
}
