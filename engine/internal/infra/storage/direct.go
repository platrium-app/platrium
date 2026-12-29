package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/fsops"
)

// ReadChunk reads a chunk into memory, for the server itself.
func (m *Manager) ReadChunk(ctx context.Context, id fsops.ChunkID) ([]byte, error) {
	known, err := m.chunkStore.GetChunks(ctx, []fsops.ChunkID{id})
	if err != nil {
		return nil, err
	}
	meta := known[id]
	if meta == nil || meta.State != fsops.ChunkStateValidated {
		return nil, fmt.Errorf("%w: the chunk %s isn't known", ErrUnreadable, id)
	}
	b, err := m.backend(ctx, meta.StorageBackend)
	if err != nil {
		return nil, err
	}
	c := meta.Copy(id)
	urls, err := b.GenerateChunkDownloadURLs(ctx, []fsops.ChunkCopy{c})
	if err != nil {
		return nil, err
	}
	data, err := b.fetch(ctx, c, urls[id].URL)
	if errors.Is(err, ErrUnreadable) {
		// It may have moved to another backend just now.
		if now, lookErr := m.chunkStore.GetChunks(ctx, []fsops.ChunkID{id}); lookErr == nil && now[id] != nil && now[id].Copy(id) != c {
			return nil, fmt.Errorf("the chunk %s was moved while it was read", id)
		}
	}
	return data, err
}

// StoreChunk stores bytes that the server made itself as one chunk of an owner, and returns its
// hash. They can't be more than a chunk may have.
func (m *Manager) StoreChunk(ctx context.Context, owner string, data []byte) (hash string, err error) {
	if len(data) == 0 || int64(len(data)) > fsops.ChunkSize {
		return "", fmt.Errorf("%d bytes don't fit in one chunk", len(data))
	}
	sum := sha256.Sum256(data)
	id := fsops.ChunkID{Hash: hex.EncodeToString(sum[:]), Owner: owner}
	known, err := m.chunkStore.ReferenceExistingChunks(ctx, []fsops.ChunkID{id})
	if err != nil {
		return "", err
	}
	if meta := known[id]; meta != nil && meta.State == fsops.ChunkStateValidated {
		return id.Hash, nil
	}
	backends, err := m.takes(ctx, owner)
	if err != nil {
		return "", err
	}
	c := fsops.ChunkCopy{ChunkID: id, WriteID: nanoid.Must(), BackendID: backends[rand.IntN(len(backends))]}
	b, err := m.uploadBackend(ctx, c.BackendID)
	if err != nil {
		return "", err
	}
	if err := b.store(ctx, c, data); err != nil {
		if errors.Is(err, ErrFull) && m.Full != nil {
			m.Full(ctx, c.BackendID)
		}
		return "", err
	}
	// Some storage reports it only later.
	unused, err := m.chunkStore.AddValidatedChunks(ctx, []fsops.ChunkCopy{c})
	return id.Hash, errors.Join(err, m.DeleteChunks(ctx, unused))
}
