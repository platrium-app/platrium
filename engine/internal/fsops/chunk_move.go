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
// that DynamoDB spreads the entries of one backend. The owner comes before the rest, so the
// chunks of one owner are next to each other.
func indexKey(backendID string, id ChunkID) kvstore.Key {
	return kvstore.Key{Namespace: kvstore.NSChunksByBackend, ID: indexPrefix(id.Hash[:1], backendID, id.Owner) + id.Hash}
}

// indexPrefix is what the entries of an owner in a backend start with, or those of all owners
// if it is empty.
func indexPrefix(digit, backendID, owner string) string {
	if owner == "" {
		return digit + backendID + ":"
	}
	return digit + backendID + ":" + owner + ":"
}

// ListIn returns the chunks that have a copy in a backend, or only those of one owner, up to
// limit at a time, starting after the cursor (empty for the first page). next is empty on the
// last page. They are in the order of the first digit of their hashes, then of their owners,
// then of the hashes.
func (r *ChunkStore) ListIn(ctx context.Context, backendID, owner, cursor string, limit int) (ids []ChunkID, next string, err error) {
	for _, digit := range strings.Split(hexDigits, "") {
		if cursor != "" && digit < cursor[:1] {
			continue
		}
		prefix, all := indexPrefix(digit, backendID, owner), indexPrefix(digit, backendID, "")
		after := prefix
		if strings.HasPrefix(cursor, prefix) {
			after = cursor
		}
		for after != "" {
			entries, more, err := r.store.Scan(ctx, kvstore.NSChunksByBackend, after, limit-len(ids))
			if err != nil {
				return nil, "", err
			}
			after = more
			for _, e := range entries {
				if !strings.HasPrefix(e.ID, prefix) {
					after = "" // the next backend or owner begins
					break
				}
				of, hash, _ := strings.Cut(strings.TrimPrefix(e.ID, all), ":")
				ids, next = append(ids, ChunkID{Hash: hash, Owner: of}), e.ID
			}
			if len(ids) == limit {
				return ids, next, nil
			}
		}
	}
	return ids, "", nil
}

// AnyIn says whether a storage backend still has chunks, or chunks of one owner, also old
// copies of those that moved away.
func (r *ChunkStore) AnyIn(ctx context.Context, backendID, owner string) (bool, error) {
	ids, _, err := r.ListIn(ctx, backendID, owner, "", 1)
	return len(ids) > 0, err
}

// StartCopies notes that chunks are about to be copied to another backend, and returns the
// copies to write. Chunks that can't be used, or have a second copy elsewhere, are left out.
// If the copying was interrupted before, the copy is the same as then.
func (r *ChunkStore) StartCopies(ctx context.Context, from []ChunkCopy, to string) ([]ChunkCopy, error) {
	source, ids := setOf(from)
	return r.updateChunks(ctx, ids, func(_ []ChunkID, known map[ChunkID]*ChunkMetadata) (started []ChunkCopy) {
		for id, meta := range known {
			if meta.State != ChunkStateValidated || !source[meta.Copy(id)] {
				continue
			}
			if meta.Second == (SecondCopy{}) {
				meta.Second = SecondCopy{WriteID: nanoid.Must(), StorageBackend: to}
			}
			if meta.Second.StorageBackend == to && !meta.Second.Old {
				started = append(started, meta.Second.Copy(id))
			}
		}
		return started
	})
}

// SwitchCopies makes copies from StartCopies the ones that count, now that storage has them.
// The old ones become the second copies, and can be deleted. It returns those that it
// switched, without chunks that were deleted meanwhile.
func (r *ChunkStore) SwitchCopies(ctx context.Context, written []ChunkCopy) ([]ChunkCopy, error) {
	there, ids := setOf(written)
	return r.updateChunks(ctx, ids, func(_ []ChunkID, known map[ChunkID]*ChunkMetadata) (switched []ChunkCopy) {
		for id, meta := range known {
			next := meta.Second
			if meta.State != ChunkStateValidated || next.Old || !there[next.Copy(id)] {
				continue
			}
			meta.Second = SecondCopy{WriteID: meta.WriteID, StorageBackend: meta.StorageBackend, Old: true}
			meta.WriteID, meta.StorageBackend = next.WriteID, next.StorageBackend
			switched = append(switched, next.Copy(id))
		}
		return switched
	})
}

// StopCopies gives up copies that are on their way, so that SwitchCopies ignores them, and
// returns those that can be deleted now.
func (r *ChunkStore) StopCopies(ctx context.Context, copies []ChunkCopy) ([]ChunkCopy, error) {
	stop, ids := setOf(copies)
	return r.updateChunks(ctx, ids, func(_ []ChunkID, known map[ChunkID]*ChunkMetadata) (stopped []ChunkCopy) {
		for id, meta := range known {
			if c := meta.Second.Copy(id); meta.State == ChunkStateValidated && !meta.Second.Old && stop[c] {
				meta.Second.Old = true
				stopped = append(stopped, c)
			}
		}
		return stopped
	})
}

// ForgetSecondCopies forgets old or given up copies, once storage has deleted them.
func (r *ChunkStore) ForgetSecondCopies(ctx context.Context, deleted []ChunkCopy) error {
	gone, ids := setOf(deleted)
	_, err := r.updateChunks(ctx, ids, func(_ []ChunkID, known map[ChunkID]*ChunkMetadata) []ChunkCopy {
		for id, meta := range known {
			if meta.Second.Old && gone[meta.Second.Copy(id)] {
				meta.Second = SecondCopy{}
			}
		}
		return nil
	})
	return err
}
