package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"platrium/internal/fsops"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/storage"
)

const (
	// eventsTake is how long the event about a chunk may take before it counts as lost.
	eventsTake = time.Hour
	// uploadsTake is after how long a chunk that isn't in storage won't come any more. The
	// upload URLs were made before the file was, and none works for longer.
	uploadsTake = 24 * time.Hour
)

type FindLostChunksArgs struct{}

func (FindLostChunksArgs) JobName() string { return "find_lost_chunks" }

// FindLostChunks helps files that are processing for too long. Storage may have a chunk
// whose event got lost, in a queue that crashed or on the way there. It is then recorded
// as if the event had come.
type FindLostChunks struct {
	DB      *db.DB
	Storage *storage.Manager
	Events  *StorageEvents
}

func (*FindLostChunks) Description() string {
	return "Looks in storage for the data of files that have been processing for over an hour."
}

func (j *FindLostChunks) Run(ctx context.Context, _ FindLostChunksArgs) (string, error) {
	return j.find(ctx, time.Now())
}

func (j *FindLostChunks) find(ctx context.Context, now time.Time) (string, error) {
	now = now.UTC()
	var done, incomplete int
	var failed error
	asked := map[fsops.ChunkID]bool{}
	for cursor := ""; ; {
		waiting := func() *ent.FileVersionQuery {
			return j.DB.FileVersion.Query().Where(fileversion.WaitsForNotNil())
		}
		versions, err := waiting().Where(fileversion.CreatedAtLT(now.Add(-eventsTake)), fileversion.IDGT(cursor)).
			Order(ent.Asc(fileversion.FieldID)).Limit(fsops.MaxChunksPerCall).All(ctx)
		if err != nil {
			return "", fmt.Errorf("failed to look for files that are processing: %w", err)
		}
		if len(versions) == 0 {
			break
		}
		ids := make([]string, len(versions))
		for i, v := range versions {
			ids[i] = v.ID
		}
		cursor = ids[len(ids)-1]

		// Each version waits for one chunk at a time, and for the next once that is there.
		for {
			var chunks []fsops.ChunkID
			for _, v := range versions {
				ref, err := fsops.ParseManifestRef(v.Manifest)
				if err != nil {
					return "", fmt.Errorf("version %s: %w", v.ID, err)
				}
				if id := (fsops.ChunkID{Hash: *v.WaitsFor, Owner: ref.Owner()}); !asked[id] {
					asked[id] = true
					chunks = append(chunks, id)
				}
			}
			if len(chunks) == 0 {
				break
			}
			copies, err := j.Storage.FindChunks(ctx, chunks)
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if err != nil && failed == nil {
				failed = err // another storage may have the chunks
			}
			events := make([]storage.StorageEventArgs, len(copies))
			for i, c := range copies {
				events[i] = storage.StorageEventArgs{Backend: c.BackendID, Path: storage.ChunkPath(c)}
			}
			if err := j.Events.RunBatch(ctx, events); err != nil {
				return "", err
			}
			if versions, err = waiting().Where(fileversion.IDIn(ids...)).All(ctx); err != nil {
				return "", err
			}
		}
		done += len(ids) - len(versions)
		for _, v := range versions {
			if v.CreatedAt.Before(now.Add(-uploadsTake)) {
				incomplete++
			}
		}
	}
	report := fmt.Sprintf("Versions of files that were completed: %d. Versions whose data never arrived: %d.", done, incomplete)
	if failed != nil {
		return report, errors.Join(errors.New("not every storage could be searched"), failed)
	}
	return report, nil
}
