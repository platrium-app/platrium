// Package jobs holds what the worker does, one file per job, named after it.
//
// To add a job, write a file with its args and its Run, and list it in All. The
// tests notice a file that isn't listed, and two jobs with the same name.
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

// All returns every job there is.
func All(d Deps) []worker.Schedule {
	return []worker.Schedule{
		worker.Every(time.Hour, &PurgeExpiredTrash{FSOps: d.FSOps}, PurgeExpiredTrashArgs{}),
		worker.Every(24*time.Hour, &ChunkGC{DB: d.DB, Manifests: d.Manifests, Chunks: d.Chunks, Storage: d.Storage}, ChunkGCArgs{}),
	}
}
