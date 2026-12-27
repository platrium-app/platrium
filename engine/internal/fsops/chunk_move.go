package fsops

import (
	"context"
	"strings"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/infra/kvstore"
)

// This file is about chunks that move from one storage backend to another, and about which
// chunks a backend has. A chunk moves in these steps, and stays readable in all of them:
//
//  1. StartCopies notes the copy that is about to be written.
//  2. SwitchCopies makes it the one that counts, once storage has it.
//  3. ForgetSecondCopies forgets the old one, once storage has deleted it.

const hexDigits = "0123456789abcdef"

// indexKey is where the index notes that a backend has a chunk. It starts like the hash, so
// that DynamoDB spreads the entries of one backend.
func indexKey(backendID, hash string) kvstore.Key {
	return kvstore.Key{Namespace: kvstore.NSChunksByBackend, ID: indexPrefix(hash[:1], backendID) + hash}
}

func indexPrefix(digit, backendID string) string { return digit + backendID + ":" }

// ListIn returns the chunks that have a copy in a backend, in the order of their hashes, up
// to limit at a time, starting after the hash in cursor (empty for the first page). next is
// empty on the last page.
func (r *ChunkStore) ListIn(ctx context.Context, backendID, cursor string, limit int) (hashes []string, next string, err error) {
	for _, digit := range strings.Split(hexDigits, "") {
		if cursor != "" && digit < cursor[:1] {
			continue
		}
		prefix := indexPrefix(digit, backendID)
		after := prefix
		if strings.HasPrefix(cursor, digit) {
			after += cursor
		}
		for after != "" {
			entries, more, err := r.store.Scan(ctx, kvstore.NSChunksByBackend, after, limit-len(hashes))
			if err != nil {
				return nil, "", err
			}
			after = more
			for _, e := range entries {
				hash, ours := strings.CutPrefix(e.ID, prefix)
				if !ours {
					after = "" // the next backend begins
					break
				}
				hashes = append(hashes, hash)
			}
			if len(hashes) == limit {
				return hashes, hashes[limit-1], nil
			}
		}
	}
	return hashes, "", nil
}

// AnyIn says whether a storage backend still has chunks, also old copies of those that
// moved away.
func (r *ChunkStore) AnyIn(ctx context.Context, backendID string) (bool, error) {
	hashes, _, err := r.ListIn(ctx, backendID, "", 1)
	return len(hashes) > 0, err
}

// StartCopies notes that chunks are about to be copied to another backend, and returns the
// copies to write. Chunks that can't be used, or have a second copy elsewhere, are left out.
// If the copying was interrupted before, the copy is the same as then.
func (r *ChunkStore) StartCopies(ctx context.Context, from []ChunkCopy, to string) ([]ChunkCopy, error) {
	source, hashes := setOf(from)
	return r.updateChunks(ctx, hashes, func(_ []string, known map[string]*ChunkMetadata) (started []ChunkCopy) {
		for hash, meta := range known {
			if meta.State != ChunkStateValidated || !source[meta.Copy(hash)] {
				continue
			}
			if meta.Second == (SecondCopy{}) {
				meta.Second = SecondCopy{WriteID: nanoid.Must(), StorageBackend: to}
			}
			if meta.Second.StorageBackend == to && !meta.Second.Old {
				started = append(started, meta.Second.Copy(hash))
			}
		}
		return started
	})
}

// SwitchCopies makes copies from StartCopies the ones that count, now that storage has them.
// The old ones become the second copies, and can be deleted. It returns those that it
// switched, without chunks that were deleted meanwhile.
func (r *ChunkStore) SwitchCopies(ctx context.Context, written []ChunkCopy) ([]ChunkCopy, error) {
	there, hashes := setOf(written)
	return r.updateChunks(ctx, hashes, func(_ []string, known map[string]*ChunkMetadata) (switched []ChunkCopy) {
		for hash, meta := range known {
			next := meta.Second
			if meta.State != ChunkStateValidated || next.Old || !there[next.Copy(hash)] {
				continue
			}
			meta.Second = SecondCopy{WriteID: meta.WriteID, StorageBackend: meta.StorageBackend, Old: true}
			meta.WriteID, meta.StorageBackend = next.WriteID, next.StorageBackend
			switched = append(switched, next.Copy(hash))
		}
		return switched
	})
}

// StopCopies gives up copies that are on their way, so that SwitchCopies ignores them, and
// returns those that can be deleted now.
func (r *ChunkStore) StopCopies(ctx context.Context, copies []ChunkCopy) ([]ChunkCopy, error) {
	stop, hashes := setOf(copies)
	return r.updateChunks(ctx, hashes, func(_ []string, known map[string]*ChunkMetadata) (stopped []ChunkCopy) {
		for hash, meta := range known {
			if c := meta.Second.Copy(hash); meta.State == ChunkStateValidated && !meta.Second.Old && stop[c] {
				meta.Second.Old = true
				stopped = append(stopped, c)
			}
		}
		return stopped
	})
}

// ForgetSecondCopies forgets old or given up copies, once storage has deleted them.
func (r *ChunkStore) ForgetSecondCopies(ctx context.Context, deleted []ChunkCopy) error {
	gone, hashes := setOf(deleted)
	_, err := r.updateChunks(ctx, hashes, func(_ []string, known map[string]*ChunkMetadata) []ChunkCopy {
		for hash, meta := range known {
			if meta.Second.Old && gone[meta.Second.Copy(hash)] {
				meta.Second = SecondCopy{}
			}
		}
		return nil
	})
	return err
}
