// Package jobs holds what the worker does, one file per job, named after it.
//
// To add a job, write a file with its args and its Run, and list it in All. The tests
// notice a file that isn't listed, and two jobs with the same name.
package jobs

import (
	"time"

	"platrium/internal/auth/token"
	"platrium/internal/fsops"
	"platrium/internal/infra/db"
	"platrium/internal/infra/devicepush"
	"platrium/internal/infra/storage"
	"platrium/internal/notifications"
	"platrium/internal/worker"
)

// Deps is what the jobs work with.
type Deps struct {
	DB        *db.DB
	FSOps     *fsops.FSOps
	Manifests *fsops.ManifestStore
	Chunks    *fsops.ChunkStore
	Storage   *storage.Manager
	Devices   *notifications.Devices
	Push      devicepush.Sender // nil if this server doesn't push
}

// eventBatch is how many storage events are handled together.
const eventBatch = fsops.MaxChunksPerCall

// All returns every job.
func All(d Deps) []worker.Handler {
	return []worker.Handler{
		worker.Handle(&PurgeExpiredTrash{FSOps: d.FSOps}, worker.Every(time.Hour, PurgeExpiredTrashArgs{})),
		worker.Handle(&TrimChangeFeed{FSOps: d.FSOps}, worker.Every(24*time.Hour, TrimChangeFeedArgs{})),
		worker.Handle(&DeleteEndedFileTokens{Tokens: token.NewFileStore(d.DB)}, worker.Every(24*time.Hour, DeleteEndedFileTokensArgs{})),
		worker.Handle(&DeleteEndedFileLocks{FSOps: d.FSOps}, worker.Every(24*time.Hour, DeleteEndedFileLocksArgs{})),
		worker.Handle(&ChunkGC{DB: d.DB, Manifests: d.Manifests, Chunks: d.Chunks, Storage: d.Storage}, worker.Every(24*time.Hour, ChunkGCArgs{})),
		worker.Handle(&ThinVersions{FSOps: d.FSOps}, worker.Batch(thinBatch)),
		worker.Handle(&PushNotifications{Devices: d.Devices, Sender: d.Push}, worker.Batch(pushBatch)),
		worker.Handle(&StorageEvents{Chunks: d.Chunks, Storage: d.Storage}, worker.Batch(eventBatch), worker.From(d.Storage.ReadStorageEvent)),
	}
}
