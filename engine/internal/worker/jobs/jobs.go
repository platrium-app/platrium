// Package jobs holds what the worker does, one file per job, named after it.
//
// To add a job, write a file with its args and its Run, and list it in All, or in
// Streams if messages start it. The tests notice a file that isn't listed, and two
// jobs with the same name.
package jobs

import (
	"time"

	"platrium/internal/fsops"
	"platrium/internal/infra/db"
	"platrium/internal/infra/storage"
	"platrium/internal/worker"
)

// Deps is what the jobs work with.
type Deps struct {
	DB        *db.DB
	FSOps     *fsops.FSOps
	Manifests *fsops.ManifestStore
	Chunks    *fsops.ChunkStore
	Storage   *storage.Manager
}

// All returns every job that runs at set times or on request.
func All(d Deps) []worker.Schedule {
	return []worker.Schedule{
		worker.Every(time.Hour, &PurgeExpiredTrash{FSOps: d.FSOps}, PurgeExpiredTrashArgs{}),
		worker.Every(24*time.Hour, &ChunkGC{DB: d.DB, Manifests: d.Manifests, Chunks: d.Chunks, Storage: d.Storage}, ChunkGCArgs{}),
	}
}

// confirmBatch is how many events of a storage backend are recorded together.
const confirmBatch = fsops.MaxChunksPerCall

// Streams returns every job that messages start. events has the upload events of
// each storage backend, by backend ID.
func Streams(d Deps, events map[string]storage.UploadEvents) []worker.Stream {
	var out []worker.Stream
	for id, e := range events {
		out = append(out, worker.OnMessages(e.Source, confirmBatch, &ConfirmChunks{
			Chunks: d.Chunks, Storage: d.Storage, BackendID: id, Parse: e.Parse,
		}))
	}
	return out
}
