package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/fsops"
	"platrium/pkg/syncx"
)

type Manager struct {
	supportedBackendTypes map[string]BackendFactory   // Maps a supported backend type string (like "s3") to its initialization logic
	activeBackends        *syncx.Map[string, Backend] // Stores the Initialized Backends
	chunkStore            *fsops.ChunkStore
}

func NewManager(chunkStore *fsops.ChunkStore) *Manager {
	return &Manager{
		supportedBackendTypes: make(map[string]BackendFactory),
		activeBackends:        syncx.NewMap[string, Backend](),
		chunkStore:            chunkStore,
	}
}

// RegisterBackendType cleanly adds a compile-time supported storage engine to the platform.
func (m *Manager) RegisterBackendType(typeName string, backendInitFn BackendFactory) {
	m.supportedBackendTypes[typeName] = backendInitFn
}

// StartBackend instantiates a live running driver using a database configuration.
func (m *Manager) StartBackend(ctx context.Context, backendId string, cfg BackendConfig) error {
	backendInitFn, supported := m.supportedBackendTypes[cfg.Type]
	if !supported {
		return fmt.Errorf("Backend type %q is not supported!", cfg.Type)
	}

	// The manager runs the function pointer blindly. The driver handles its own configuration parsing.
	backend, err := backendInitFn(ctx, backendId, cfg.Config)
	if err != nil {
		return fmt.Errorf("Failed to initialize backend with ID %s: %w", backendId, err)
	}

	m.activeBackends.Store(backendId, backend)
	return nil
}

// OpenUploadEvents connects to where the active backends say what arrived, and
// returns that by backend ID. Only the worker needs it.
func (m *Manager) OpenUploadEvents(ctx context.Context) (map[string]UploadEvents, error) {
	out := map[string]UploadEvents{}
	var failed error
	m.activeBackends.Range(func(id string, backend Backend) bool {
		events, err := backend.OpenUploadEvents(ctx)
		if err == nil && (events.Source == nil || events.Parse == nil) {
			err = errors.New("it doesn't say how to read them")
		}
		if err != nil {
			failed = fmt.Errorf("failed to open the upload events of storage backend %q: %w", id, err)
			return false
		}
		out[id] = events
		return true
	})
	if failed != nil {
		return nil, failed
	}
	return out, nil
}

// GetActiveBackend retrieves an active StorageBackend instance by its unique backend ID.
// Primarily used by AttachedFS to fetch the backend instance for commit operations.
func (m *Manager) GetActiveBackend(backendId string) (Backend, bool) {
	return m.activeBackends.Load(backendId)
}

// GenerateChunkUploadURLs routes a set of missing chunk hashes to an active backend and returns presigned write targets.
func (m *Manager) GenerateChunkUploadURLs(ctx context.Context, chunkHashes []string) (map[string]string, error) {
	if len(chunkHashes) == 0 {
		return make(map[string]string), nil
	}

	// Route to the first available active storage backend instance (Future: RoundRobin/Placement/Capacity logic)
	var chosenBackend Backend
	m.activeBackends.Range(func(id string, backend Backend) bool {
		chosenBackend = backend
		return false // stop range on first active instance
	})

	if chosenBackend == nil {
		return nil, fmt.Errorf("no active storage backends registered")
	}

	chunks := make(map[string]ChunkUploadInfo, len(chunkHashes))
	for _, hash := range chunkHashes {
		// Made here and not by the backend, so that every kind of storage gets one.
		c := fsops.ChunkCopy{Hash: hash, WriteID: nanoid.Must()}
		chunks[hash] = ChunkUploadInfo{
			WriteID: c.WriteID,
			Path:    GetShardedPath(ObjectTypeChunk, ChunkName(c)),
		}
	}

	return chosenBackend.GenerateChunkUploadURLs(ctx, chunks)
}

// GenerateChunkDownloadURLs routes a set of requested chunk hashes to their respective backends
// and returns presigned read targets. Chunks that aren't VALIDATED get none.
func (m *Manager) GenerateChunkDownloadURLs(ctx context.Context, chunkHashes []string) (map[string]DownloadURL, error) {
	if len(chunkHashes) == 0 {
		return make(map[string]DownloadURL), nil
	}

	// 1. Fetch metadata in a purely read-only optimized point lookup
	current, err := m.chunkStore.GetChunks(ctx, chunkHashes)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch chunk metadata: %w", err)
	}

	// 2. Group the copies by backend
	backendGroups := make(map[string][]fsops.ChunkCopy)
	for hash, meta := range current {
		if meta.State == fsops.ChunkStateValidated {
			backendGroups[meta.StorageBackend] = append(backendGroups[meta.StorageBackend], meta.Copy(hash))
		}
	}

	// 3. Request presigned URLs from each specific backend
	results := make(map[string]DownloadURL, len(chunkHashes))
	for backendId, copies := range backendGroups {
		backend, ok := m.activeBackends.Load(backendId)
		if !ok {
			return nil, fmt.Errorf("storage backend %q is not active", backendId)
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
		backend, ok := m.activeBackends.Load(backendId)
		if !ok {
			failed = append(failed, fmt.Errorf("storage backend %q is not active", backendId))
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
		backend, ok := m.activeBackends.Load(backendId)
		if !ok {
			return nil, fmt.Errorf("storage backend %q is not active", backendId)
		}
		sizes, err := backend.ChunkSizes(ctx, group)
		if err != nil {
			return nil, fmt.Errorf("storage backend %q: %w", backendId, err)
		}
		maps.Copy(out, sizes)
	}
	return out, nil
}

func byBackend(copies []fsops.ChunkCopy) map[string][]fsops.ChunkCopy {
	groups := make(map[string][]fsops.ChunkCopy)
	for _, c := range copies {
		groups[c.BackendID] = append(groups[c.BackendID], c)
	}
	return groups
}
