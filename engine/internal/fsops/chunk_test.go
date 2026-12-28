package fsops

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"slices"
	"strings"
	"testing"

	"platrium/internal/infra/kvstore"
)

// newChunkStore returns an empty store, in DynamoDB if the tests have one.
func newChunkStore(t *testing.T) *ChunkStore {
	t.Helper()
	var kv kvstore.KVStore
	var err error
	if dynamo := os.Getenv("PLATRIUM_TEST_DYNAMODB_URL"); dynamo != "" {
		t.Setenv("AWS_ACCESS_KEY_ID", "test")
		t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
		kv, err = kvstore.Open(t.Context(), kvstore.Config{Backend: "dynamodb", DynamoDB: kvstore.DynamoDBConfig{
			Table: "chunks-" + rand.Text(), Region: "eu-central-1", Endpoint: dynamo,
		}})
	} else {
		kv, err = kvstore.NewInMemoryStore()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kv.Close() })
	return NewChunkStore(kv)
}

// chunk returns the ID of a chunk of the organization "org".
func chunk(content string) ChunkID {
	sum := sha256.Sum256([]byte(content))
	return ChunkID{Hash: hex.EncodeToString(sum[:]), Owner: "org"}
}

func (r *ChunkStore) put(t *testing.T, id ChunkID, m ChunkMetadata) {
	t.Helper()
	_, err := r.updateChunks(context.Background(), []ChunkID{id}, func(_ []ChunkID, known map[ChunkID]*ChunkMetadata) []ChunkCopy {
		known[id] = &m
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (r *ChunkStore) get(t *testing.T, id ChunkID) ChunkMetadata {
	t.Helper()
	got, err := r.GetChunks(context.Background(), []ChunkID{id})
	if err != nil || got[id] == nil {
		t.Fatalf("get %s: %v, %v", id, got, err)
	}
	return *got[id]
}

func TestChunkMetadataRoundTrip(t *testing.T) {
	for _, m := range []ChunkMetadata{
		{State: ChunkStateValidated, WriteID: "w", StorageBackend: "default", LastReferencedDay: 1_700_000_000},
		{State: ChunkStateGCMarked, WriteID: strings.Repeat("x", 255)},
		{State: ChunkStateValidated, WriteID: "w", StorageBackend: "a", Second: SecondCopy{WriteID: "on-its-way", StorageBackend: "b"}},
		{State: ChunkStateValidated, WriteID: "w", StorageBackend: "b", Second: SecondCopy{WriteID: "old", StorageBackend: "a", Old: true}},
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
	copyOf := func(id string) ChunkCopy { return ChunkCopy{ChunkID: chunk("h"), WriteID: id, BackendID: "b"} }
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
		if m := r.get(t, chunk("h")); m.State != ChunkStateValidated || m.WriteID != current || m.LastReferencedDay != today {
			t.Errorf("%s: record %+v, want write %s", what, m, current)
		}
	}

	expect("two in one batch", add(copyOf("one"), copyOf("two")), []ChunkCopy{copyOf("two")}, "one")
	expect("reported again", add(copyOf("one")), nil, "one")

	r.put(t, chunk("h"), ChunkMetadata{State: ChunkStateValidated, WriteID: "one", StorageBackend: "b", LastReferencedDay: 5})
	expect("a later upload", add(copyOf("three")), []ChunkCopy{copyOf("three")}, "one")

	r.put(t, chunk("h"), ChunkMetadata{State: ChunkStateGCMarked, WriteID: "one", StorageBackend: "b", LastReferencedDay: 5})
	expect("uploaded after it was marked", add(copyOf("four")), []ChunkCopy{copyOf("one")}, "four")
}

// Storage may repeat a report after the garbage collector marked that very copy.
// Its bytes may be gone, so the chunk must not come back.
func TestALateReportDoesNotReviveAMarkedCopy(t *testing.T) {
	r := newChunkStore(t)
	marked := ChunkMetadata{State: ChunkStateGCMarked, WriteID: "one", StorageBackend: "b", LastReferencedDay: 5}
	r.put(t, chunk("h"), marked)
	one, two := ChunkCopy{ChunkID: chunk("h"), WriteID: "one", BackendID: "b"}, ChunkCopy{ChunkID: chunk("h"), WriteID: "two", BackendID: "b"}
	if unused, err := r.AddValidatedChunks(t.Context(), []ChunkCopy{one}); err != nil || len(unused) != 0 {
		t.Errorf("unused %v, %v", unused, err)
	}
	if m := r.get(t, chunk("h")); m != marked {
		t.Errorf("record %+v", m)
	}
	if unused, err := r.AddValidatedChunks(t.Context(), []ChunkCopy{one, two, one}); err != nil || !slices.Equal(unused, []ChunkCopy{one, one}) {
		t.Errorf("unused %v, %v", unused, err)
	}
	if m := r.get(t, chunk("h")); m.State != ChunkStateValidated || m.WriteID != "two" {
		t.Errorf("record %+v", m)
	}
}

func TestDeletingChunksInSteps(t *testing.T) {
	ctx := t.Context()
	r := newChunkStore(t)
	old := func(id string) ChunkMetadata {
		return ChunkMetadata{State: ChunkStateValidated, WriteID: id, StorageBackend: "b", LastReferencedDay: 5}
	}
	for _, h := range []string{"unused", "used-again", "uploaded-again", "marked-before"} {
		r.put(t, chunk(h), old("w"))
	}
	before := old("w")
	before.State = ChunkStateGCMarked
	r.put(t, chunk("marked-before"), before)

	seen, _, err := r.ListChunks(ctx, "", 10)
	if err != nil || len(seen) != 4 {
		t.Fatalf("%v, %v", seen, err)
	}
	if _, err := r.ReferenceExistingChunks(ctx, []ChunkID{chunk("used-again")}); err != nil {
		t.Fatal(err)
	}
	marked, err := r.MarkUnusedChunks(ctx, seen)
	if err != nil || len(marked) != 3 {
		t.Fatalf("marked %v, %v", marked, err)
	}
	if m := r.get(t, chunk("used-again")); m.State != ChunkStateValidated {
		t.Error("a chunk that was used since must not be marked")
	}

	again := ChunkCopy{ChunkID: chunk("uploaded-again"), WriteID: "new", BackendID: "b"}
	if _, err := r.AddValidatedChunks(ctx, []ChunkCopy{again}); err != nil {
		t.Fatal(err)
	}
	for range 2 { // a second time is harmless
		if err := r.RemoveMarkedChunks(ctx, marked); err != nil {
			t.Fatal(err)
		}
	}
	left, _, err := r.ListChunks(ctx, "", 10)
	if err != nil || len(left) != 2 || left[chunk("used-again")] == nil || left[chunk("uploaded-again")] == nil || left[chunk("uploaded-again")].WriteID != "new" {
		t.Errorf("left %v, %v", left, err)
	}
}

func TestReferencingChunks(t *testing.T) {
	r := newChunkStore(t)
	today := todayTimestamp()
	r.put(t, chunk("old"), ChunkMetadata{State: ChunkStateValidated, WriteID: "w", LastReferencedDay: 5})
	r.put(t, chunk("marked"), ChunkMetadata{State: ChunkStateGCMarked, WriteID: "w", LastReferencedDay: 5})

	got, err := r.ReferenceExistingChunks(context.Background(), []ChunkID{chunk("old"), chunk("marked"), chunk("unknown")})
	if err != nil || len(got) != 2 {
		t.Fatalf("%v, %v", got, err)
	}
	if got[chunk("old")].LastReferencedDay != today || r.get(t, chunk("old")).LastReferencedDay != today {
		t.Error("a chunk in use must be dated today")
	}
	if got[chunk("marked")].State != ChunkStateGCMarked || r.get(t, chunk("marked")).LastReferencedDay != 5 {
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
	r.put(t, chunk("h"), ChunkMetadata{State: ChunkStateValidated, WriteID: "w", LastReferencedDay: 5})
	kv := &markBetween{KVStore: r.store}
	kv.mark = func() {
		r.put(t, chunk("h"), ChunkMetadata{State: ChunkStateGCMarked, WriteID: "w", LastReferencedDay: 5})
	}
	got, err := NewChunkStore(kv).ReferenceExistingChunks(context.Background(), []ChunkID{chunk("h")})
	if err != nil {
		t.Fatal(err)
	}
	if got[chunk("h")].State != ChunkStateGCMarked || r.get(t, chunk("h")).State != ChunkStateGCMarked {
		t.Errorf("reported %+v, stored %+v", got[chunk("h")], r.get(t, chunk("h")))
	}
}

// The same bytes of two owners are two chunks. Whatever happens to one, the other stays.
func TestOwnersShareNothing(t *testing.T) {
	ctx, r := t.Context(), newChunkStore(t)
	mine := chunk("h")
	theirs, shared := ChunkID{mine.Hash, "org-2"}, ChunkID{mine.Hash, SharedChunks}
	first := ChunkCopy{ChunkID: mine, WriteID: "w", BackendID: "b"}
	if unused, err := r.AddValidatedChunks(ctx, []ChunkCopy{first}); err != nil || len(unused) != 0 {
		t.Fatalf("%v, %v", unused, err)
	}
	if got, err := r.ReferenceExistingChunks(ctx, []ChunkID{theirs, shared}); err != nil || len(got) != 0 {
		t.Errorf("found chunks of another owner: %v, %v", got, err)
	}
	// Not taken for a second copy that nobody needs.
	if unused, err := r.AddValidatedChunks(ctx, []ChunkCopy{{ChunkID: theirs, WriteID: "w2", BackendID: "b"}}); err != nil || len(unused) != 0 {
		t.Errorf("%v, %v", unused, err)
	}
	m := r.get(t, mine)
	if _, err := r.MarkUnusedChunks(ctx, map[ChunkID]*ChunkMetadata{mine: &m}); err != nil {
		t.Fatal(err)
	}
	if err := r.RemoveMarkedChunks(ctx, []ChunkCopy{first}); err != nil {
		t.Fatal(err)
	}
	left, _, err := r.ListChunks(ctx, "", 10)
	if err != nil || len(left) != 1 || left[theirs] == nil || left[theirs].State != ChunkStateValidated {
		t.Errorf("left %v, %v", left, err)
	}
	r.checkIndex(t)
}

func TestChunkIDs(t *testing.T) {
	id := chunk("h")
	if got, err := ParseChunkID(id.String()); err != nil || got != id {
		t.Errorf("got %v, %v", got, err)
	}
	for _, s := range []string{"", id.Hash, id.Hash + ":", "abc:org", ":org", "org:" + id.Hash} {
		if _, err := ParseChunkID(s); err == nil {
			t.Errorf("%q was taken for a chunk", s)
		}
	}
}
