package fsops

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"slices"
	"time"

	"platrium/internal/infra/kvstore"
)

type ChunkState byte

const (
	ChunkStateGCMarked  ChunkState = 'G'
	ChunkStateValidated ChunkState = 'V'
)

func (c ChunkState) String() string {
	switch c {
	case ChunkStateValidated:
		return "VALIDATED"
	case ChunkStateGCMarked:
		return "GC_MARKED"
	default:
		return "UNKNOWN"
	}
}

// ChunkMetadata is what the server knows about a chunk: whether it may be used,
// and which of its copies in storage is the one that counts.
//
// Packed binary format:
//
//	[0]      State
//	[1:9]    LastReferencedDay, big-endian int64
//	[9]      length of WriteID
//	[10:..]  WriteID, then StorageBackend
type ChunkMetadata struct {
	State             ChunkState
	WriteID           string
	StorageBackend    string
	LastReferencedDay int64
}

const chunkHeaderLen = 1 + 8 + 1

// ChunkCopy is one copy of a chunk in storage.
//
// Every upload of a chunk writes a new object, named by the chunk's hash and the
// WriteID of that upload, so no two uploads ever write the same object. A copy
// can be deleted without any risk of deleting one that was just uploaded.
type ChunkCopy struct {
	Hash      string
	WriteID   string
	BackendID string
}

// Copy returns the copy of the chunk that the record points at.
func (m *ChunkMetadata) Copy(hash string) ChunkCopy {
	return ChunkCopy{Hash: hash, WriteID: m.WriteID, BackendID: m.StorageBackend}
}

// Marshal packs the record.
func (m *ChunkMetadata) Marshal() ([]byte, error) {
	if m.WriteID == "" || len(m.WriteID) > math.MaxUint8 {
		return nil, fmt.Errorf("chunk write ID must be 1 to %d bytes, got %d", math.MaxUint8, len(m.WriteID))
	}
	b := make([]byte, chunkHeaderLen, chunkHeaderLen+len(m.WriteID)+len(m.StorageBackend))
	b[0] = byte(m.State)
	binary.BigEndian.PutUint64(b[1:9], uint64(m.LastReferencedDay))
	b[9] = byte(len(m.WriteID))
	b = append(b, m.WriteID...)
	return append(b, m.StorageBackend...), nil
}

// UnmarshalChunkMetadata unpacks a record.
func UnmarshalChunkMetadata(b []byte) (*ChunkMetadata, error) {
	if len(b) < chunkHeaderLen || b[9] == 0 || len(b) < chunkHeaderLen+int(b[9]) {
		return nil, errors.New("malformed chunk metadata payload")
	}
	id := b[chunkHeaderLen : chunkHeaderLen+int(b[9])]
	return &ChunkMetadata{
		State:             ChunkState(b[0]),
		LastReferencedDay: int64(binary.BigEndian.Uint64(b[1:9])),
		WriteID:           string(id),
		StorageBackend:    string(b[chunkHeaderLen+len(id):]),
	}, nil
}

type ChunkStore struct {
	store kvstore.KVStore
}

func NewChunkStore(store kvstore.KVStore) *ChunkStore {
	return &ChunkStore{store: store}
}

func todayTimestamp() int64 {
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	return today.Unix()
}

func chunkKeys(hashes []string) []kvstore.Key {
	keys := make([]kvstore.Key, len(hashes))
	for i, hash := range hashes {
		keys[i] = chunkKey(hash)
	}
	return keys
}

func chunkKey(hash string) kvstore.Key {
	return kvstore.Key{Namespace: kvstore.NSChunkMetadata, ID: hash}
}

// readChunks looks chunks up. Those that aren't known are left out, and so are
// records that can't be read: the chunk is then uploaded and recorded again.
func readChunks(tx kvstore.Tx, hashes []string) (map[string]*ChunkMetadata, error) {
	raw, err := tx.MultiGet(chunkKeys(hashes))
	if err != nil {
		return nil, err
	}
	out := make(map[string]*ChunkMetadata, len(raw))
	for hash, data := range raw {
		meta, err := UnmarshalChunkMetadata(data)
		if err != nil {
			log.Printf("chunk store: ignoring the record of chunk %s: %v", hash, err)
			continue
		}
		out[hash] = meta
	}
	return out, nil
}

func writeChunks(tx kvstore.Tx, chunks map[string]*ChunkMetadata) error {
	if len(chunks) == 0 {
		return nil
	}
	updates := make(map[kvstore.Key][]byte, len(chunks))
	for hash, meta := range chunks {
		b, err := meta.Marshal()
		if err != nil {
			return fmt.Errorf("chunk %s: %w", hash, err)
		}
		updates[chunkKey(hash)] = b
	}
	return tx.MultiSet(updates)
}

// GetChunks looks up what is known about chunks. Those that aren't known are left out.
func (r *ChunkStore) GetChunks(ctx context.Context, hashes []string) (map[string]*ChunkMetadata, error) {
	var out map[string]*ChunkMetadata
	err := r.store.ReadTx(ctx, func(tx kvstore.Tx) (err error) {
		out, err = readChunks(tx, hashes)
		return err
	})
	return out, err
}

// ListChunks goes through all chunks there are, up to limit at a time, starting
// after the hash in cursor (empty for the first page). next is empty on the last
// page. A page can hold fewer than limit, because records that can't be read are
// left out.
func (r *ChunkStore) ListChunks(ctx context.Context, cursor string, limit int) (chunks map[string]*ChunkMetadata, next string, err error) {
	chunks, _, next, err = r.listChunks(ctx, cursor, limit)
	return chunks, next, err
}

func (r *ChunkStore) listChunks(ctx context.Context, cursor string, limit int) (chunks map[string]*ChunkMetadata, unreadable int, next string, err error) {
	entries, next, err := r.store.Scan(ctx, kvstore.NSChunkMetadata, cursor, limit)
	if err != nil {
		return nil, 0, "", err
	}
	chunks = make(map[string]*ChunkMetadata, len(entries))
	for _, e := range entries {
		meta, err := UnmarshalChunkMetadata(e.Value)
		if err != nil {
			log.Printf("chunk store: ignoring the record of chunk %s: %v", e.ID, err)
			unreadable++
			continue
		}
		chunks[e.ID] = meta
	}
	return chunks, unreadable, next, nil
}

// AnyIn says whether a storage backend still has chunks. It may have to go through all
// there are. A record that can't be read may be about one there, so it is an error.
func (r *ChunkStore) AnyIn(ctx context.Context, backendID string) (bool, error) {
	const page = 1000
	for cursor := ""; ; {
		chunks, unreadable, next, err := r.listChunks(ctx, cursor, page)
		if err != nil {
			return false, err
		}
		for _, meta := range chunks {
			if meta.StorageBackend == backendID {
				return true, nil
			}
		}
		if unreadable > 0 {
			return false, fmt.Errorf("%d records of chunks can't be read, so nobody knows which storage they are about", unreadable)
		}
		if next == "" {
			return false, nil
		}
		cursor = next
	}
}

// ReferenceExistingChunks looks chunks up for somebody about to use them, and
// records that those that are VALIDATED were used today. Chunks that aren't known
// are left out, and nothing is written about them: that happens when storage
// reports that they arrived.
func (r *ChunkStore) ReferenceExistingChunks(ctx context.Context, hashes []string) (map[string]*ChunkMetadata, error) {
	today := todayTimestamp()
	out, err := r.GetChunks(ctx, hashes)
	if err != nil {
		return nil, err
	}
	var stale []string
	for hash, meta := range out {
		if meta.State == ChunkStateValidated && meta.LastReferencedDay < today {
			stale = append(stale, hash)
		}
	}
	if len(stale) == 0 {
		return out, nil
	}

	// Read them again in the transaction that writes them. A record that changed
	// since then must be neither overwritten nor reported as it was.
	for batch := range slices.Chunk(stale, MaxChunksPerCall) {
		var fresh map[string]*ChunkMetadata
		err := r.updateChunks(ctx, batch, func(tx kvstore.Tx, known map[string]*ChunkMetadata) error {
			fresh = known
			touched := make(map[string]*ChunkMetadata, len(known))
			for hash, meta := range known {
				if meta.State == ChunkStateValidated {
					meta.LastReferencedDay = max(meta.LastReferencedDay, today)
					touched[hash] = meta
				}
			}
			return writeChunks(tx, touched)
		})
		if err != nil {
			return nil, err
		}
		for _, hash := range batch {
			delete(out, hash)
		}
		maps.Copy(out, fresh)
	}
	return out, nil
}

// AddValidatedChunks records copies that storage confirmed. The first copy of a
// chunk is the one that counts, and stays so until the chunk is marked for
// deletion: then the new copy takes its place, and the chunk is VALIDATED again.
//
// It returns the copies that nothing points at, which the caller must delete from
// storage. Reporting the same copy twice is harmless. A late report of the very copy
// that is marked is ignored, because its bytes may be gone already.
func (r *ChunkStore) AddValidatedChunks(ctx context.Context, copies []ChunkCopy) (unused []ChunkCopy, err error) {
	if len(copies) == 0 {
		return nil, nil
	}
	today := todayTimestamp()
	hashes := make([]string, len(copies))
	for i, c := range copies {
		hashes[i] = c.Hash
	}
	err = r.store.WriteTx(ctx, func(tx kvstore.Tx) error {
		unused = nil
		known, err := readChunks(tx, hashes)
		if err != nil {
			return err
		}
		for _, c := range copies {
			current := known[c.Hash]
			switch {
			case current == nil:
			case current.State == ChunkStateValidated:
				if current.Copy(c.Hash) != c {
					unused = append(unused, c)
				}
				current.LastReferencedDay = today
				continue
			case current.Copy(c.Hash) == c:
				continue
			default:
				unused = append(unused, current.Copy(c.Hash))
			}
			known[c.Hash] = &ChunkMetadata{
				State: ChunkStateValidated, WriteID: c.WriteID, StorageBackend: c.BackendID, LastReferencedDay: today,
			}
		}
		return writeChunks(tx, known)
	})
	if err != nil {
		return nil, err
	}
	return unused, nil
}

// MaxChunksPerCall is how many chunks can be changed at once.
// It keeps a transaction within what a key-value store such as DynamoDB allows.
const MaxChunksPerCall = 100

// MarkUnusedChunks is the first step of deleting chunks. It marks those whose
// record is still what the caller has seen and returns their copies, including those
// that were marked before. From then on nobody can start to use them: somebody who
// needs one uploads it again, as another copy.
//
// Any use of a chunk since it was seen changes its record, and it is left alone.
func (r *ChunkStore) MarkUnusedChunks(ctx context.Context, seen map[string]*ChunkMetadata) (marked []ChunkCopy, err error) {
	err = r.updateChunks(ctx, slices.Collect(maps.Keys(seen)), func(tx kvstore.Tx, known map[string]*ChunkMetadata) error {
		marked = nil
		changed := map[string]*ChunkMetadata{}
		for hash, meta := range known {
			if *meta != *seen[hash] {
				continue
			}
			marked = append(marked, meta.Copy(hash))
			if meta.State != ChunkStateGCMarked {
				meta.State = ChunkStateGCMarked
				changed[hash] = meta
			}
		}
		return writeChunks(tx, changed)
	})
	if err != nil {
		return nil, err
	}
	return marked, nil
}

// RemoveMarkedChunks is the last step of deleting chunks, once storage has deleted
// these copies. It forgets the chunks, except those that have a new copy by now.
func (r *ChunkStore) RemoveMarkedChunks(ctx context.Context, copies []ChunkCopy) error {
	hashes := make([]string, len(copies))
	for i, c := range copies {
		hashes[i] = c.Hash
	}
	return r.updateChunks(ctx, hashes, func(tx kvstore.Tx, known map[string]*ChunkMetadata) error {
		var gone []string
		for _, c := range copies {
			if meta := known[c.Hash]; meta != nil && meta.State == ChunkStateGCMarked && meta.Copy(c.Hash) == c {
				gone = append(gone, c.Hash)
			}
		}
		return tx.MultiDelete(chunkKeys(gone))
	})
}

// updateChunks reads chunks and changes them in one transaction.
func (r *ChunkStore) updateChunks(ctx context.Context, hashes []string, change func(kvstore.Tx, map[string]*ChunkMetadata) error) error {
	if len(hashes) == 0 {
		return nil
	}
	if len(hashes) > MaxChunksPerCall {
		return fmt.Errorf("%w: at most %d chunks per call, got %d", ErrInvalid, MaxChunksPerCall, len(hashes))
	}
	return r.store.WriteTx(ctx, func(tx kvstore.Tx) error {
		known, err := readChunks(tx, hashes)
		if err != nil {
			return err
		}
		return change(tx, known)
	})
}
