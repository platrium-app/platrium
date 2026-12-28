package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"sync/atomic"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/apperr"
	"platrium/internal/fsops"
	"platrium/internal/infra/telemetry"
	"platrium/pkg/syncx"
)

// Manager has the backends that are open in this process, and says which one a chunk
// is in or goes to. Which backends there are is up to Backends.
type Manager struct {
	activeBackends *syncx.Map[string, running]
	uploads        atomic.Pointer[map[string][]string] // the IDs of the backends that new files go to, by pool
	chunkStore     *fsops.ChunkStore
	queues         Queues

	// Look opens backends that this process doesn't know yet. It is called when it
	// meets one, and may be nil.
	Look func(context.Context) error
	// TestArrived is told about the test objects that a backend reported.
	TestArrived func(ctx context.Context, backendID, path string) error
	// PoolOf says which pool the chunks of an owner go to. Empty is the default pool, which is
	// also for all of them if it is nil.
	PoolOf func(ctx context.Context, owner string) (string, error)
	// Uploading is told before upload URLs of a backend are given out. It may be nil.
	Uploading func(ctx context.Context, backendID string) error
	// Full is told when a chunk had no room in a backend.
	Full func(ctx context.Context, backendID string)
}

// NewManager returns a Manager without backends. What arrives in one is reported in a
// queue, which is registered in queues.
func NewManager(chunkStore *fsops.ChunkStore, queues Queues) *Manager {
	return &Manager{activeBackends: syncx.NewMap[string, running](), chunkStore: chunkStore, queues: queues}
}

// StartBackend makes a backend usable, in place of one with the same ID.
func (m *Manager) StartBackend(ctx context.Context, backendType, backendID string, backend Backend) error {
	before, had := m.activeBackends.Load(backendID)
	// Before its queue, because a worker reads that right away.
	m.activeBackends.Store(backendID, running{backend, backendType})
	if err := m.registerEvents(ctx, backendType, backendID, backend.UploadEvents()); err != nil {
		if had {
			m.activeBackends.Store(backendID, before)
		} else {
			m.activeBackends.Delete(backendID)
		}
		return fmt.Errorf("failed to follow the uploads of storage backend %q: %w", backendID, err)
	}
	// Another process may have set the backend up, and its queue with it.
	m.queues.LookAgain()
	return nil
}

// StopBackend forgets a backend that was removed.
func (m *Manager) StopBackend(backendID string) { m.activeBackends.Delete(backendID) }

// UploadTo says which backends share the new files in each pool. The default pool is the empty
// one.
func (m *Manager) UploadTo(byPool map[string][]string) { m.uploads.Store(&byPool) }

// backend returns an open backend. If there is none, another process may have added it.
func (m *Manager) backend(ctx context.Context, id string) (running, error) {
	if b, ok := m.activeBackends.Load(id); ok {
		return b, nil
	}
	if m.Look != nil {
		if err := m.Look(ctx); err != nil {
			return running{}, err
		}
		if b, ok := m.activeBackends.Load(id); ok {
			return b, nil
		}
	}
	return running{}, fmt.Errorf("storage backend %q is not active", id)
}

// ErrNoStorage says that there is nowhere to put new files.
var ErrNoStorage = fmt.Errorf("%w: this server has no storage for new files. An administrator has to add one", apperr.ErrInvalid)

// Pool returns the pool that the chunks of an owner go to, or empty for the default one. It is
// never remembered, so that no process gives out links to a pool that a tenant has left.
func (m *Manager) Pool(ctx context.Context, owner string) (string, error) {
	if m.PoolOf == nil || owner == fsops.SharedChunks {
		return "", nil
	}
	return m.PoolOf(ctx, owner)
}

// TakesUploads returns ErrNoStorage if new files of an owner can't go anywhere.
func (m *Manager) TakesUploads(ctx context.Context, owner string) error {
	_, err := m.takes(ctx, owner)
	return err
}

// takes returns the IDs of the backends for new files of an owner. If its pool has none, no
// other pool takes them.
func (m *Manager) takes(ctx context.Context, owner string) ([]string, error) {
	pool, err := m.Pool(ctx, owner)
	if err != nil {
		return nil, err
	}
	in := func() []string {
		if ids := m.uploads.Load(); ids != nil {
			return (*ids)[pool]
		}
		return nil
	}
	if len(in()) == 0 && m.Look != nil {
		if err := m.Look(ctx); err != nil { // another process may have added some
			return nil, err
		}
	}
	if ids := in(); len(ids) > 0 {
		return ids, nil
	}
	return nil, ErrNoStorage
}

// uploadBackend opens a backend for uploads.
func (m *Manager) uploadBackend(ctx context.Context, id string) (running, error) {
	b, err := m.backend(ctx, id)
	if err == nil && m.Uploading != nil {
		err = m.Uploading(ctx, id)
	}
	return b, err
}

// GetActiveBackend retrieves an active StorageBackend instance by its unique backend ID.
// Primarily used by AttachedFS to fetch the backend instance for commit operations.
func (m *Manager) GetActiveBackend(backendId string) (Backend, bool) {
	r, ok := m.activeBackends.Load(backendId)
	return r.Backend, ok
}

// GenerateChunkUploadURLs routes missing chunks to the backends for new files of their owners and returns presigned write targets.
// sizes has the exact number of bytes of each chunk.
func (m *Manager) GenerateChunkUploadURLs(ctx context.Context, sizes map[fsops.ChunkID]int64) (map[fsops.ChunkID]Upload, error) {
	byOwner := map[string]map[fsops.ChunkID]int64{}
	for id, size := range sizes {
		if byOwner[id.Owner] == nil {
			byOwner[id.Owner] = map[fsops.ChunkID]int64{}
		}
		byOwner[id.Owner][id] = size
	}
	out := make(map[fsops.ChunkID]Upload, len(sizes))
	for owner, sizes := range byOwner {
		ids, err := m.takes(ctx, owner)
		if err != nil {
			return nil, err
		}
		for backendID, sizes := range spread(sizes, ids) {
			urls, err := m.uploadURLs(ctx, backendID, sizes)
			if err != nil {
				return nil, err
			}
			maps.Copy(out, urls)
		}
	}
	return out, nil
}

// spread gives chunks to backends in turn. The first turn is random, because no process knows
// where the others are.
func spread(sizes map[fsops.ChunkID]int64, backendIDs []string) map[string]map[fsops.ChunkID]int64 {
	out := map[string]map[fsops.ChunkID]int64{}
	turn := rand.IntN(len(backendIDs))
	for chunk, size := range sizes {
		id := backendIDs[turn%len(backendIDs)]
		turn++
		if out[id] == nil {
			out[id] = map[fsops.ChunkID]int64{}
		}
		out[id][chunk] = size
	}
	return out
}

func (m *Manager) uploadURLs(ctx context.Context, backendID string, sizes map[fsops.ChunkID]int64) (map[fsops.ChunkID]Upload, error) {
	chosenBackend, err := m.uploadBackend(ctx, backendID)
	if err != nil {
		return nil, err
	}

	chunks := make(map[fsops.ChunkID]ChunkUploadInfo, len(sizes))
	for id, size := range sizes {
		// Made here and not by the backend, so that every kind of storage gets one.
		c := fsops.ChunkCopy{ChunkID: id, WriteID: nanoid.Must()}
		chunks[id] = ChunkUploadInfo{
			WriteID: c.WriteID,
			Path:    ChunkPath(c),
			Size:    size,
		}
	}

	urls, err := chosenBackend.GenerateChunkUploadURLs(ctx, chunks)
	if err != nil {
		return nil, err
	}
	telemetry.UploadChunks.Add(ctx, len(urls), chosenBackend.kind, telemetry.LinkGiven)
	for id := range urls {
		telemetry.UploadBytes.Add(ctx, int(sizes[id]))
	}
	return urls, nil
}

// GenerateChunkDownloadURLs routes a set of requested chunks to their respective backends
// and returns presigned read targets. Chunks that aren't VALIDATED get none.
func (m *Manager) GenerateChunkDownloadURLs(ctx context.Context, ids []fsops.ChunkID) (map[fsops.ChunkID]DownloadURL, error) {
	if len(ids) == 0 {
		return make(map[fsops.ChunkID]DownloadURL), nil
	}

	// 1. Fetch metadata in a purely read-only optimized point lookup
	current, err := m.chunkStore.GetChunks(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch chunk metadata: %w", err)
	}

	// 2. Group the copies by backend
	backendGroups := make(map[string][]fsops.ChunkCopy)
	for id, meta := range current {
		if meta.State == fsops.ChunkStateValidated {
			backendGroups[meta.StorageBackend] = append(backendGroups[meta.StorageBackend], meta.Copy(id))
		}
	}

	// 3. Request presigned URLs from each specific backend
	results := make(map[fsops.ChunkID]DownloadURL, len(ids))
	for backendId, copies := range backendGroups {
		backend, err := m.backend(ctx, backendId)
		if err != nil {
			return nil, err
		}

		urls, err := backend.GenerateChunkDownloadURLs(ctx, copies)
		if err != nil {
			return nil, fmt.Errorf("failed to generate download URLs for backend %q: %w", backendId, err)
		}

		maps.Copy(results, urls)
	}

	return results, nil
}

// DeleteChunks deletes copies of chunks from their backends. It goes on after a
// failure and returns all of them.
func (m *Manager) DeleteChunks(ctx context.Context, copies []fsops.ChunkCopy) error {
	var failed []error
	for backendId, group := range byBackend(copies) {
		backend, err := m.backend(ctx, backendId)
		if err != nil {
			failed = append(failed, err)
			continue
		}
		if err := backend.DeleteChunks(ctx, group); err != nil {
			failed = append(failed, fmt.Errorf("storage backend %q: %w", backendId, err))
		}
	}
	return errors.Join(failed...)
}

// ChunkSizes asks the backends how many bytes copies of chunks take up. Those that
// aren't there are left out.
func (m *Manager) ChunkSizes(ctx context.Context, copies []fsops.ChunkCopy) (map[fsops.ChunkCopy]int64, error) {
	out := make(map[fsops.ChunkCopy]int64, len(copies))
	for backendId, group := range byBackend(copies) {
		backend, err := m.backend(ctx, backendId)
		if err != nil {
			return nil, err
		}
		sizes, err := backend.ChunkSizes(ctx, group)
		if err != nil {
			return nil, fmt.Errorf("storage backend %q: %w", backendId, err)
		}
		maps.Copy(out, sizes)
	}
	return out, nil
}

// FindChunks looks in all backends for copies of chunks. After a failure it
// goes on, and returns what it found with the error.
func (m *Manager) FindChunks(ctx context.Context, ids []fsops.ChunkID) ([]fsops.ChunkCopy, error) {
	var out []fsops.ChunkCopy
	var failed []error
	if m.Look != nil {
		failed = append(failed, m.Look(ctx))
	}
	m.activeBackends.Range(func(id string, b running) bool {
		found, err := b.FindChunks(ctx, ids)
		if err != nil {
			failed = append(failed, fmt.Errorf("storage backend %q: %w", id, err))
		}
		out = append(out, found...)
		return true
	})
	return out, errors.Join(failed...)
}

func byBackend(copies []fsops.ChunkCopy) map[string][]fsops.ChunkCopy {
	groups := make(map[string][]fsops.ChunkCopy)
	for _, c := range copies {
		groups[c.BackendID] = append(groups[c.BackendID], c)
	}
	return groups
}
