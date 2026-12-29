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
	Backends  *storage.Backends
	Devices   *notifications.Devices
	Push      devicepush.Sender // nil if this server doesn't push
}

// eventBatch is how many storage events are handled together.
const eventBatch = fsops.MaxChunksPerCall

// All returns every job, in groups named after what they are for. A job may move to
// another group, and a group may be renamed or removed: see worker.Group.
func All(d Deps) []worker.Group {
	events := &StorageEvents{Chunks: d.Chunks, FSOps: d.FSOps, Storage: d.Storage}
	return []worker.Group{
		{Name: "notifications", Limit: 1, Jobs: []worker.Handler{
			worker.Handle(&PushNotifications{Devices: d.Devices, Sender: d.Push}, worker.Batch(pushBatch)),
		}},
		// More than one at once, because chunkgc can take hours, and "Delete forever"
		// wants its purge right away.
		{Name: "maintenance", Limit: 3, Jobs: []worker.Handler{
			worker.Handle(&PurgeExpiredTrash{FSOps: d.FSOps}, worker.Every(time.Hour, PurgeExpiredTrashArgs{})),
			worker.Handle(&FindLostChunks{DB: d.DB, Storage: d.Storage, Events: events}, worker.Every(time.Hour, FindLostChunksArgs{})),
			worker.Handle(&TrimChangeFeed{FSOps: d.FSOps}, worker.Every(24*time.Hour, TrimChangeFeedArgs{})),
			worker.Handle(&DeleteEndedFileTokens{Tokens: token.NewFileStore(d.DB)}, worker.Every(24*time.Hour, DeleteEndedFileTokensArgs{})),
			worker.Handle(&DeleteEndedFileLocks{FSOps: d.FSOps}, worker.Every(24*time.Hour, DeleteEndedFileLocksArgs{})),
			worker.Handle(&ChunkGC{DB: d.DB, Manifests: d.Manifests, Chunks: d.Chunks, Storage: d.Storage}, worker.Every(24*time.Hour, ChunkGCArgs{})),
			worker.Handle(&FindMissingThumbnails{FSOps: d.FSOps}, worker.Every(time.Hour, FindMissingThumbnailsArgs{})),
			worker.Handle(&ThinVersions{FSOps: d.FSOps}, worker.Batch(thinBatch)),
		}},
		// What is done with the contents of files after they were uploaded. More than one at
		// once, because reading a file from storage takes longer than anything else.
		{Name: "file_processing", Limit: 2, Jobs: []worker.Handler{
			worker.Handle(&MakeThumbnail{FSOps: d.FSOps, Storage: d.Storage}),
		}},
		// More than one at once, because a step can take minutes.
		{Name: "provisioning", Limit: 3, Jobs: []worker.Handler{
			worker.Handle(&ProvisionStorage{Backends: d.Backends}),
			worker.Handle(&MoveStorage{Backends: d.Backends}),
		}},
		// Every storage backend has a queue of its own for this one.
		{Name: storage.EventsGroup, Limit: 1, Jobs: []worker.Handler{
			worker.Handle(events, worker.Batch(eventBatch), worker.From(d.Storage.ReadStorageEvent)),
		}},
	}
}
