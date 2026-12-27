package fsops

import (
	"bytes"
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
//
// If there is a second copy, this follows after a zero byte:
//
//	[0:8]    DeleteAfter, big-endian int64
//	[8]      length of WriteID
//	[9:..]   WriteID, then StorageBackend
type ChunkMetadata struct {
	State             ChunkState
	WriteID           string
	StorageBackend    string
	LastReferencedDay int64
	// Second is only there while the chunk moves to another backend.
	Second SecondCopy
}

const (
	chunkHeaderLen  = 1 + 8 + 1
	secondHeaderLen = 1 + 1
)

// SecondCopy is the other copy of a chunk that moves: first the one on its way, which
// nobody may use yet, and then the old one until it is deleted. Both are known to the record,
// so nothing takes them for one that is left over, or forgets them.
type SecondCopy struct {
	WriteID        string
	StorageBackend string
	// Old says that it can be deleted. One on its way can't.
	Old bool
}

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

// Copies returns all copies that the record knows, first the one that counts.
func (m *ChunkMetadata) Copies(hash string) []ChunkCopy {
	if m.Second == (SecondCopy{}) {
		return []ChunkCopy{m.Copy(hash)}
	}
	return []ChunkCopy{m.Copy(hash), m.Second.Copy(hash)}
}

// Copy returns the second copy of the chunk.
func (s SecondCopy) Copy(hash string) ChunkCopy {
	return ChunkCopy{Hash: hash, WriteID: s.WriteID, BackendID: s.StorageBackend}
}

func checkWriteID(id string) error {
	if id == "" || len(id) > math.MaxUint8 {
		return fmt.Errorf("chunk write ID must be 1 to %d bytes, got %d", math.MaxUint8, len(id))
	}
	return nil
}

// Marshal packs the record.
func (m *ChunkMetadata) Marshal() ([]byte, error) {
	if err := checkWriteID(m.WriteID); err != nil {
		return nil, err
	}
	b := make([]byte, chunkHeaderLen, chunkHeaderLen+len(m.WriteID)+len(m.StorageBackend))
	b[0] = byte(m.State)
	binary.BigEndian.PutUint64(b[1:9], uint64(m.LastReferencedDay))
	b[9] = byte(len(m.WriteID))
	b = append(b, m.WriteID...)
	b = append(b, m.StorageBackend...)
	if m.Second == (SecondCopy{}) {
		return b, nil
	}
	if err := checkWriteID(m.Second.WriteID); err != nil {
		return nil, err
	}
	old := byte(0)
	if m.Second.Old {
		old = 1
	}
	b = append(b, 0, old, byte(len(m.Second.WriteID)))
	b = append(b, m.Second.WriteID...)
	return append(b, m.Second.StorageBackend...), nil
}

// UnmarshalChunkMetadata unpacks a record.
func UnmarshalChunkMetadata(b []byte) (*ChunkMetadata, error) {
	if len(b) < chunkHeaderLen || b[9] == 0 || len(b) < chunkHeaderLen+int(b[9]) {
		return nil, errMalformed
	}
	id := b[chunkHeaderLen : chunkHeaderLen+int(b[9])]
	backend, second, moves := bytes.Cut(b[chunkHeaderLen+len(id):], []byte{0})
	m := &ChunkMetadata{
		State:             ChunkState(b[0]),
		LastReferencedDay: int64(binary.BigEndian.Uint64(b[1:9])),
		WriteID:           string(id),
		StorageBackend:    string(backend),
	}
	if !moves {
		return m, nil
	}
	if len(second) < secondHeaderLen || second[1] == 0 || len(second) < secondHeaderLen+int(second[1]) {
		return nil, errMalformed
	}
	id = second[secondHeaderLen : secondHeaderLen+int(second[1])]
	m.Second = SecondCopy{
		Old:            second[0] == 1,
		WriteID:        string(id),
		StorageBackend: string(second[secondHeaderLen+len(id):]),
	}
	return m, nil
}

var errMalformed = errors.New("malformed chunk metadata payload")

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

// changedAtOnce is how many chunks one transaction changes. Each takes up to 4 of the 100
// keys that it can use: its record, and its entries in the index.
const changedAtOnce = 25

// updateChunks is the only way to change records. change gets some of the hashes, and all
// that is known about them, which it changes, adds to or deletes from. It may run again
// with the same ones. What it returns is collected, also if there is an error later.
//
// The index of chunks by backend follows from the records, in the same transaction.
func (r *ChunkStore) updateChunks(ctx context.Context, hashes []string, change func(hashes []string, known map[string]*ChunkMetadata) []ChunkCopy) (all []ChunkCopy, err error) {
	for batch := range slices.Chunk(slices.Compact(slices.Sorted(slices.Values(hashes))), changedAtOnce) {
		var out []ChunkCopy
		err := r.store.WriteTx(ctx, func(tx kvstore.Tx) error {
			known, err := readChunks(tx, batch)
			if err != nil {
				return err
			}
			before := make(map[string]ChunkMetadata, len(known))
			for hash, meta := range known {
				before[hash] = *meta
			}
			out = change(batch, known)
			for _, hash := range batch {
				was, existed := before[hash]
				if err := writeChunk(tx, hash, was, existed, known[hash]); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return all, err
		}
		all = append(all, out...)
	}
	return all, nil
}

// writeChunk saves what changed about a chunk, which is gone if now is nil.
func writeChunk(tx kvstore.Tx, hash string, was ChunkMetadata, existed bool, now *ChunkMetadata) error {
	in := map[string]bool{} // the backends, and whether the chunk is there now
	if existed {
		for _, c := range was.Copies(hash) {
			in[c.BackendID] = false
		}
	}
	switch {
	case now == nil && !existed, now != nil && existed && *now == was:
		return nil
	case now == nil:
		if err := tx.Delete(chunkKey(hash)); err != nil {
			return err
		}
	default:
		b, err := now.Marshal()
		if err != nil {
			return fmt.Errorf("chunk %s: %w", hash, err)
		}
		if err := tx.Set(chunkKey(hash), b); err != nil {
			return err
		}
		for _, c := range now.Copies(hash) {
			if _, indexed := in[c.BackendID]; indexed {
				delete(in, c.BackendID)
				continue
			}
			in[c.BackendID] = true
		}
	}
	for backendID, there := range in {
		var err error
		if there {
			err = tx.Set(indexKey(backendID, hash), nil)
		} else {
			err = tx.Delete(indexKey(backendID, hash))
		}
		if err != nil {
			return err
		}
	}
	return nil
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
	entries, next, err := r.store.Scan(ctx, kvstore.NSChunkMetadata, cursor, limit)
	if err != nil {
		return nil, "", err
	}
	chunks = make(map[string]*ChunkMetadata, len(entries))
	for _, e := range entries {
		meta, err := UnmarshalChunkMetadata(e.Value)
		if err != nil {
			log.Printf("chunk store: ignoring the record of chunk %s: %v", e.ID, err)
			continue
		}
		chunks[e.ID] = meta
	}
	return chunks, next, nil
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
	_, err = r.updateChunks(ctx, stale, func(batch []string, known map[string]*ChunkMetadata) []ChunkCopy {
		for _, hash := range batch {
			delete(out, hash)
		}
		for hash, meta := range known {
			if meta.State == ChunkStateValidated {
				meta.LastReferencedDay = max(meta.LastReferencedDay, today)
			}
			out[hash] = meta
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// AddValidatedChunks records copies that storage confirmed. The first copy of a
// chunk is the one that counts, and stays so until the chunk is marked for
// deletion: then the new copy takes its place, and the chunk is VALIDATED again.
//
// It returns the copies that no record knows, which the caller must delete from storage,
// also if there is an error. Reporting the same copy twice is harmless. A late report of
// the very copy that is marked is ignored, because its bytes may be gone already.
func (r *ChunkStore) AddValidatedChunks(ctx context.Context, copies []ChunkCopy) (unused []ChunkCopy, err error) {
	today := todayTimestamp()
	arrived := map[string][]ChunkCopy{}
	for _, c := range copies {
		arrived[c.Hash] = append(arrived[c.Hash], c)
	}
	return r.updateChunks(ctx, slices.Collect(maps.Keys(arrived)), func(batch []string, known map[string]*ChunkMetadata) (unused []ChunkCopy) {
		for _, hash := range batch {
			for _, c := range arrived[hash] {
				current := known[hash]
				isKnown := current != nil && slices.Contains(current.Copies(hash), c)
				switch {
				case current == nil:
				case current.State == ChunkStateValidated:
					// One that is on its way to another backend must stay.
					if !isKnown {
						unused = append(unused, c)
					}
					current.LastReferencedDay = today
					continue
				case isKnown:
					continue
				default:
					unused = append(unused, current.Copies(hash)...)
				}
				known[hash] = &ChunkMetadata{
					State: ChunkStateValidated, WriteID: c.WriteID, StorageBackend: c.BackendID, LastReferencedDay: today,
				}
			}
		}
		return unused
	})
}

// MaxChunksPerCall is how many chunks callers handle at once.
const MaxChunksPerCall = 100

// MarkUnusedChunks is the first step of deleting chunks. It marks those whose
// record is still what the caller has seen and returns their copies, including those
// that were marked before. From then on nobody can start to use them: somebody who
// needs one uploads it again, as another copy.
//
// Any use of a chunk since it was seen changes its record, and it is left alone.
func (r *ChunkStore) MarkUnusedChunks(ctx context.Context, seen map[string]*ChunkMetadata) (marked []ChunkCopy, err error) {
	return r.updateChunks(ctx, slices.Collect(maps.Keys(seen)), func(_ []string, known map[string]*ChunkMetadata) (marked []ChunkCopy) {
		for hash, meta := range known {
			if *meta == *seen[hash] {
				marked = append(marked, meta.Copies(hash)...)
				meta.State = ChunkStateGCMarked
			}
		}
		return marked
	})
}

// RemoveMarkedChunks is the last step of deleting chunks, once storage has deleted
// these copies. It forgets the chunks, except those that have a new copy by now.
func (r *ChunkStore) RemoveMarkedChunks(ctx context.Context, copies []ChunkCopy) error {
	deleted, hashes := setOf(copies)
	_, err := r.updateChunks(ctx, hashes, func(_ []string, known map[string]*ChunkMetadata) []ChunkCopy {
		for hash, meta := range known {
			if meta.State == ChunkStateGCMarked && !slices.ContainsFunc(meta.Copies(hash), func(c ChunkCopy) bool { return !deleted[c] }) {
				delete(known, hash)
			}
		}
		return nil
	})
	return err
}

// setOf returns copies as a set, and their hashes.
func setOf(copies []ChunkCopy) (set map[ChunkCopy]bool, hashes []string) {
	set = make(map[ChunkCopy]bool, len(copies))
	for _, c := range copies {
		set[c] = true
		hashes = append(hashes, c.Hash)
	}
	return set, hashes
}
