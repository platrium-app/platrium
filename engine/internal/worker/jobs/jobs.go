// Package jobs holds what the worker does, one file per job, named after it.
//
// To add a job, write a file with its args and its Run, and list it in All. The tests
// notice a file that isn't listed, and two jobs with the same name.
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

// confirmBatch is how many chunks are recorded together.
const confirmBatch = fsops.MaxChunksPerCall

// All returns every job.
func All(d Deps) []worker.Handler {
	return []worker.Handler{
		worker.Handle(&PurgeExpiredTrash{FSOps: d.FSOps}, worker.Every(time.Hour, PurgeExpiredTrashArgs{})),
		worker.Handle(&ChunkGC{DB: d.DB, Manifests: d.Manifests, Chunks: d.Chunks, Storage: d.Storage}, worker.Every(24*time.Hour, ChunkGCArgs{})),
		worker.Handle(&ConfirmChunks{Chunks: d.Chunks, Storage: d.Storage}, worker.Batch(confirmBatch), worker.From(storage.EventFormat, d.Storage.ReadUploadEvent)),
	}
}
