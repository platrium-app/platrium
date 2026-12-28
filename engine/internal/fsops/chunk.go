package fsops

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"platrium/internal/infra/db/ent/cluster"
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

// SharedChunks is the owner of chunks that all organizations use together. No organization
// can have this ID.
const SharedChunks = "shared"

// ChunkID names a chunk. The same bytes are stored once for each owner, which is the ID of
// an organization or SharedChunks. Files only ever lead to chunks of the owner that their
// manifest names, so nobody else's are found for them.
type ChunkID struct {
	Hash  string // lowercase hex SHA-256
	Owner string
}

// String is the ID as it is in the key-value store. The hash comes first, which spreads the
// records evenly, however large one owner is.
func (c ChunkID) String() string { return c.Hash + ":" + c.Owner }

// ParseChunkID reads what String returns.
func ParseChunkID(s string) (ChunkID, error) {
	hash, owner, ok := strings.Cut(s, ":")
	if b, err := hex.DecodeString(hash); !ok || owner == "" || err != nil || len(b) != hashLen {
		return ChunkID{}, fmt.Errorf("%q is not a chunk", s)
	}
	return ChunkID{Hash: hash, Owner: owner}, nil
}

// ChunkIDs names chunks of one owner by their hashes.
func ChunkIDs(owner string, hashes []string) []ChunkID {
	out := make([]ChunkID, len(hashes))
	for i, h := range hashes {
		out[i] = ChunkID{Hash: h, Owner: owner}
	}
	return out
}

// ChunkOwner returns who will own the chunks that an organization uploads now.
func (f *FSOps) ChunkOwner(ctx context.Context, tenantID string) (string, error) {
	shared, err := f.db.Cluster.Query().Where(cluster.SharesChunks(true)).Exist(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to look whether organizations share chunks: %w", err)
	}
	if shared {
		return SharedChunks, nil
	}
	return tenantID, nil
}

func compareChunks(a, b ChunkID) int {
	return cmp.Or(strings.Compare(a.Hash, b.Hash), strings.Compare(a.Owner, b.Owner))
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
// Every upload of a chunk writes a new object, named by the chunk and the WriteID of
// that upload, so no two uploads ever write the same object. A copy
// can be deleted without any risk of deleting one that was just uploaded.
type ChunkCopy struct {
	ChunkID
	WriteID   string
	BackendID string
}

// Copy returns the copy of the chunk that the record points at.
func (m *ChunkMetadata) Copy(id ChunkID) ChunkCopy {
	return ChunkCopy{ChunkID: id, WriteID: m.WriteID, BackendID: m.StorageBackend}
}

// Copies returns all copies that the record knows, first the one that counts.
func (m *ChunkMetadata) Copies(id ChunkID) []ChunkCopy {
	if m.Second == (SecondCopy{}) {
		return []ChunkCopy{m.Copy(id)}
	}
	return []ChunkCopy{m.Copy(id), m.Second.Copy(id)}
}

// Copy returns the second copy of the chunk.
func (s SecondCopy) Copy(id ChunkID) ChunkCopy {
	return ChunkCopy{ChunkID: id, WriteID: s.WriteID, BackendID: s.StorageBackend}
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

func chunkKey(id ChunkID) kvstore.Key {
	return kvstore.Key{Namespace: kvstore.NSChunkMetadata, ID: id.String()}
}

// readChunks looks chunks up. Those that aren't known are left out, and so are
// records that can't be read: the chunk is then uploaded and recorded again.
func readChunks(tx kvstore.Tx, ids []ChunkID) (map[ChunkID]*ChunkMetadata, error) {
	keys := make([]kvstore.Key, len(ids))
	for i, id := range ids {
		keys[i] = chunkKey(id)
	}
	raw, err := tx.MultiGet(keys)
	if err != nil {
		return nil, err
	}
	out := make(map[ChunkID]*ChunkMetadata, len(raw))
	for _, id := range ids {
		data, known := raw[id.String()]
		if !known {
			continue
		}
		meta, err := UnmarshalChunkMetadata(data)
		if err != nil {
			log.Printf("chunk store: ignoring the record of chunk %s: %v", id, err)
			continue
		}
		out[id] = meta
	}
	return out, nil
}

// changedAtOnce is how many chunks one transaction changes. Each takes up to 4 of the 100
// keys that it can use: its record, and its entries in the index.
const changedAtOnce = 25

// updateChunks is the only way to change records. change gets some of the chunks, and all
// that is known about them, which it changes, adds to or deletes from. It may run again
// with the same ones. What it returns is collected, also if there is an error later.
//
// The index of chunks by backend follows from the records, in the same transaction.
func (r *ChunkStore) updateChunks(ctx context.Context, ids []ChunkID, change func(ids []ChunkID, known map[ChunkID]*ChunkMetadata) []ChunkCopy) (all []ChunkCopy, err error) {
	for batch := range slices.Chunk(slices.Compact(slices.SortedFunc(slices.Values(ids), compareChunks)), changedAtOnce) {
		var out []ChunkCopy
		err := r.store.WriteTx(ctx, func(tx kvstore.Tx) error {
			known, err := readChunks(tx, batch)
			if err != nil {
				return err
			}
			before := make(map[ChunkID]ChunkMetadata, len(known))
			for id, meta := range known {
				before[id] = *meta
			}
			out = change(batch, known)
			for _, id := range batch {
				was, existed := before[id]
				if err := writeChunk(tx, id, was, existed, known[id]); err != nil {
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
func writeChunk(tx kvstore.Tx, id ChunkID, was ChunkMetadata, existed bool, now *ChunkMetadata) error {
	in := map[string]bool{} // the backends, and whether the chunk is there now
	if existed {
		for _, c := range was.Copies(id) {
			in[c.BackendID] = false
		}
	}
	switch {
	case now == nil && !existed, now != nil && existed && *now == was:
		return nil
	case now == nil:
		if err := tx.Delete(chunkKey(id)); err != nil {
			return err
		}
	default:
		b, err := now.Marshal()
		if err != nil {
			return fmt.Errorf("chunk %s: %w", id, err)
		}
		if err := tx.Set(chunkKey(id), b); err != nil {
			return err
		}
		for _, c := range now.Copies(id) {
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
			err = tx.Set(indexKey(backendID, id), nil)
		} else {
			err = tx.Delete(indexKey(backendID, id))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// GetChunks looks up what is known about chunks. Those that aren't known are left out.
func (r *ChunkStore) GetChunks(ctx context.Context, ids []ChunkID) (map[ChunkID]*ChunkMetadata, error) {
	var out map[ChunkID]*ChunkMetadata
	err := r.store.ReadTx(ctx, func(tx kvstore.Tx) (err error) {
		out, err = readChunks(tx, ids)
		return err
	})
	return out, err
}

// ListChunks goes through all chunks there are, up to limit at a time, starting
// after the cursor (empty for the first page). next is empty on the last
// page. A page can hold fewer than limit, because records that can't be read are
// left out.
func (r *ChunkStore) ListChunks(ctx context.Context, cursor string, limit int) (chunks map[ChunkID]*ChunkMetadata, next string, err error) {
	entries, next, err := r.store.Scan(ctx, kvstore.NSChunkMetadata, cursor, limit)
	if err != nil {
		return nil, "", err
	}
	chunks = make(map[ChunkID]*ChunkMetadata, len(entries))
	for _, e := range entries {
		id, err := ParseChunkID(e.ID)
		if err != nil {
			return nil, "", err
		}
		meta, err := UnmarshalChunkMetadata(e.Value)
		if err != nil {
			log.Printf("chunk store: ignoring the record of chunk %s: %v", e.ID, err)
			continue
		}
		chunks[id] = meta
	}
	return chunks, next, nil
}

// ReferenceExistingChunks looks chunks up for somebody about to use them, and
// records that those that are VALIDATED were used today. Chunks that aren't known
// are left out, and nothing is written about them: that happens when storage
// reports that they arrived.
func (r *ChunkStore) ReferenceExistingChunks(ctx context.Context, ids []ChunkID) (map[ChunkID]*ChunkMetadata, error) {
	today := todayTimestamp()
	out, err := r.GetChunks(ctx, ids)
	if err != nil {
		return nil, err
	}
	var stale []ChunkID
	for id, meta := range out {
		if meta.State == ChunkStateValidated && meta.LastReferencedDay < today {
			stale = append(stale, id)
		}
	}
	if len(stale) == 0 {
		return out, nil
	}

	// Read them again in the transaction that writes them. A record that changed
	// since then must be neither overwritten nor reported as it was.
	_, err = r.updateChunks(ctx, stale, func(batch []ChunkID, known map[ChunkID]*ChunkMetadata) []ChunkCopy {
		for _, id := range batch {
			delete(out, id)
		}
		for id, meta := range known {
			if meta.State == ChunkStateValidated {
				meta.LastReferencedDay = max(meta.LastReferencedDay, today)
			}
			out[id] = meta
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
	arrived := map[ChunkID][]ChunkCopy{}
	for _, c := range copies {
		arrived[c.ChunkID] = append(arrived[c.ChunkID], c)
	}
	return r.updateChunks(ctx, slices.Collect(maps.Keys(arrived)), func(batch []ChunkID, known map[ChunkID]*ChunkMetadata) (unused []ChunkCopy) {
		for _, id := range batch {
			for _, c := range arrived[id] {
				current := known[id]
				isKnown := current != nil && slices.Contains(current.Copies(id), c)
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
					unused = append(unused, current.Copies(id)...)
				}
				known[id] = &ChunkMetadata{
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
func (r *ChunkStore) MarkUnusedChunks(ctx context.Context, seen map[ChunkID]*ChunkMetadata) (marked []ChunkCopy, err error) {
	return r.updateChunks(ctx, slices.Collect(maps.Keys(seen)), func(_ []ChunkID, known map[ChunkID]*ChunkMetadata) (marked []ChunkCopy) {
		for id, meta := range known {
			if *meta == *seen[id] {
				marked = append(marked, meta.Copies(id)...)
				meta.State = ChunkStateGCMarked
			}
		}
		return marked
	})
}

// RemoveMarkedChunks is the last step of deleting chunks, once storage has deleted
// these copies. It forgets the chunks, except those that have a new copy by now.
func (r *ChunkStore) RemoveMarkedChunks(ctx context.Context, copies []ChunkCopy) error {
	deleted, ids := setOf(copies)
	_, err := r.updateChunks(ctx, ids, func(_ []ChunkID, known map[ChunkID]*ChunkMetadata) []ChunkCopy {
		for id, meta := range known {
			if meta.State == ChunkStateGCMarked && !slices.ContainsFunc(meta.Copies(id), func(c ChunkCopy) bool { return !deleted[c] }) {
				delete(known, id)
			}
		}
		return nil
	})
	return err
}

// setOf returns copies as a set, and which chunks they are of.
func setOf(copies []ChunkCopy) (set map[ChunkCopy]bool, ids []ChunkID) {
	set = make(map[ChunkCopy]bool, len(copies))
	for _, c := range copies {
		set[c] = true
		ids = append(ids, c.ChunkID)
	}
	return set, ids
}
