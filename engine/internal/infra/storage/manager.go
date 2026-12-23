package storage

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/fsops"
	"platrium/pkg/syncx"
)

type Manager struct {
	supportedBackendTypes map[string]BackendFactory   // Maps a supported backend type string (like "s3") to its initialization logic
	activeBackends        *syncx.Map[string, Backend] // Stores the Initialized Backends
	cancels               *syncx.Map[string, context.CancelFunc]
	chunkValidationCh     chan fsops.ChunkCopy
	chunkStore            *fsops.ChunkStore
}

func NewManager(chunkStore *fsops.ChunkStore) *Manager {
	return &Manager{
		supportedBackendTypes: make(map[string]BackendFactory),
		activeBackends:        syncx.NewMap[string, Backend](),
		cancels:               syncx.NewMap[string, context.CancelFunc](),
		chunkValidationCh:     make(chan fsops.ChunkCopy, 10000),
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

	// Init Backend to Subscribe to Upload Events from Cloud / Local / etc
	backendCtx, cancel := context.WithCancel(ctx)
	backend.SubscribeUploadEvents(backendCtx, m.chunkValidationCh)

	m.activeBackends.Store(backendId, backend)
	m.cancels.Store(backendId, cancel)
	return nil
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

const (
	validationBatch    = 100
	validationInterval = 250 * time.Millisecond
	validationRetry    = 2 * time.Second
)

// StartChunkValidationWorker records the chunks that storage reports, in batches
// of 100 or every 250ms.
//
// Chunks that could not be recorded stay in the batch and are tried again at the
// next tick. Losing one would leave a file that can't be downloaded. Meanwhile no
// more are taken from the channel, so uploads slow down instead of piling up.
func (m *Manager) StartChunkValidationWorker(ctx context.Context) {
	go func() {
		batch := make([]fsops.ChunkCopy, 0, validationBatch)
		ticker := time.NewTicker(validationInterval)
		defer ticker.Stop()

		flush := func(ctx context.Context) {
			if len(batch) == 0 {
				return
			}
			if err := m.recordChunks(ctx, batch); err != nil {
				log.Printf("storage: %d uploaded chunks could not be recorded yet: %v", len(batch), err)
				ticker.Reset(validationRetry)
				return
			}
			batch = batch[:0]
			ticker.Reset(validationInterval)
		}
		// The worker's own context may be over, and the last batch still has to be written.
		finish := func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			flush(ctx)
		}

		for {
			incoming := m.chunkValidationCh
			if len(batch) >= validationBatch {
				incoming = nil // still full after a failure: wait for the tick
			}
			select {
			case <-ctx.Done():
				finish()
				return
			case c, ok := <-incoming:
				if !ok {
					finish()
					return
				}
				if batch = append(batch, c); len(batch) >= validationBatch {
					flush(ctx)
				}
			case <-ticker.C:
				flush(ctx)
			}
		}
	}()
}

// recordChunks makes copies that arrived usable, and deletes those that turned out
// not to be needed because the chunk was already there.
func (m *Manager) recordChunks(ctx context.Context, copies []fsops.ChunkCopy) error {
	unused, err := m.chunkStore.AddValidatedChunks(ctx, copies)
	if err != nil {
		return err
	}
	if err := m.DeleteChunks(ctx, unused); err != nil {
		// Only wasted space: nothing points at these.
		log.Printf("storage: some duplicate chunks could not be deleted: %v", err)
	}
	return nil
}
