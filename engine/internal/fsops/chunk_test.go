package fsops

import (
	"context"
	"slices"
	"strings"
	"testing"

	"platrium/internal/infra/kvstore"
)

func newChunkStore(t *testing.T) *ChunkStore {
	t.Helper()
	kv, err := kvstore.NewInMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kv.Close() })
	return NewChunkStore(kv)
}

func (r *ChunkStore) put(t *testing.T, hash string, m ChunkMetadata) {
	t.Helper()
	err := r.store.WriteTx(context.Background(), func(tx kvstore.Tx) error {
		return writeChunks(tx, map[string]*ChunkMetadata{hash: &m})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (r *ChunkStore) get(t *testing.T, hash string) ChunkMetadata {
	t.Helper()
	got, err := r.GetChunks(context.Background(), []string{hash})
	if err != nil || got[hash] == nil {
		t.Fatalf("get %s: %v, %v", hash, got, err)
	}
	return *got[hash]
}

func TestChunkMetadataRoundTrip(t *testing.T) {
	for _, m := range []ChunkMetadata{
		{State: ChunkStateValidated, WriteID: "w", StorageBackend: "default", LastReferencedDay: 1_700_000_000},
		{State: ChunkStateGCMarked, WriteID: strings.Repeat("x", 255)},
	} {
		b, err := m.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		if got, err := UnmarshalChunkMetadata(b); err != nil || *got != m {
			t.Errorf("got %+v, %v, want %+v", got, err, m)
		}
		if _, err := UnmarshalChunkMetadata(b[:10]); err == nil {
			t.Error("a record cut short must be refused")
		}
	}
	for _, id := range []string{"", strings.Repeat("x", 256)} {
		if _, err := (&ChunkMetadata{WriteID: id}).Marshal(); err == nil {
			t.Errorf("a write ID of %d bytes must be refused", len(id))
		}
	}
}

func TestTheFirstCopyOfAChunkCounts(t *testing.T) {
	ctx := context.Background()
	r := newChunkStore(t)
	today := todayTimestamp()
	copyOf := func(id string) ChunkCopy { return ChunkCopy{Hash: "h", WriteID: id, BackendID: "b"} }
	add := func(copies ...ChunkCopy) []ChunkCopy {
		t.Helper()
		unused, err := r.AddValidatedChunks(ctx, copies)
		if err != nil {
			t.Fatal(err)
		}
		return unused
	}
	expect := func(what string, got []ChunkCopy, unused []ChunkCopy, current string) {
		t.Helper()
		if !slices.Equal(got, unused) {
			t.Errorf("%s: unused %v, want %v", what, got, unused)
		}
		if m := r.get(t, "h"); m.State != ChunkStateValidated || m.WriteID != current || m.LastReferencedDay != today {
			t.Errorf("%s: record %+v, want write %s", what, m, current)
		}
	}

	expect("two in one batch", add(copyOf("one"), copyOf("two")), []ChunkCopy{copyOf("two")}, "one")
	expect("reported again", add(copyOf("one")), nil, "one")

	r.put(t, "h", ChunkMetadata{State: ChunkStateValidated, WriteID: "one", StorageBackend: "b", LastReferencedDay: 5})
	expect("a later upload", add(copyOf("three")), []ChunkCopy{copyOf("three")}, "one")

	r.put(t, "h", ChunkMetadata{State: ChunkStateGCMarked, WriteID: "one", StorageBackend: "b", LastReferencedDay: 5})
	expect("uploaded after it was marked", add(copyOf("four")), []ChunkCopy{copyOf("one")}, "four")
}

func TestReferencingChunks(t *testing.T) {
	r := newChunkStore(t)
	today := todayTimestamp()
	r.put(t, "old", ChunkMetadata{State: ChunkStateValidated, WriteID: "w", LastReferencedDay: 5})
	r.put(t, "marked", ChunkMetadata{State: ChunkStateGCMarked, WriteID: "w", LastReferencedDay: 5})

	got, err := r.ReferenceExistingChunks(context.Background(), []string{"old", "marked", "unknown"})
	if err != nil || len(got) != 2 {
		t.Fatalf("%v, %v", got, err)
	}
	if got["old"].LastReferencedDay != today || r.get(t, "old").LastReferencedDay != today {
		t.Error("a chunk in use must be dated today")
	}
	if got["marked"].State != ChunkStateGCMarked || r.get(t, "marked").LastReferencedDay != 5 {
		t.Error("a marked chunk must stay as it is")
	}
}

// markBetween marks a chunk for deletion right after the first read, which is
// where a garbage collector could get in between.
type markBetween struct {
	kvstore.KVStore
	mark func()
}

func (s *markBetween) ReadTx(ctx context.Context, fn func(kvstore.Tx) error) error {
	err := s.KVStore.ReadTx(ctx, fn)
	if mark := s.mark; mark != nil {
		s.mark = nil
		mark()
	}
	return err
}

func TestReferencingDoesNotUndoAMark(t *testing.T) {
	r := newChunkStore(t)
	r.put(t, "h", ChunkMetadata{State: ChunkStateValidated, WriteID: "w", LastReferencedDay: 5})
	kv := &markBetween{KVStore: r.store}
	kv.mark = func() {
		r.put(t, "h", ChunkMetadata{State: ChunkStateGCMarked, WriteID: "w", LastReferencedDay: 5})
	}
	got, err := NewChunkStore(kv).ReferenceExistingChunks(context.Background(), []string{"h"})
	if err != nil {
		t.Fatal(err)
	}
	if got["h"].State != ChunkStateGCMarked || r.get(t, "h").State != ChunkStateGCMarked {
		t.Errorf("reported %+v, stored %+v", got["h"], r.get(t, "h"))
	}
}
