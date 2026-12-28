package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"platrium/internal/fsops"
	"platrium/internal/infra/storage"
)

// findLost runs the job as if it were later.
func (e *env) findLost(t *testing.T, later time.Duration) (string, error) {
	t.Helper()
	events := &StorageEvents{Chunks: e.Chunks, FSOps: e.FSOps, Storage: e.Storage}
	return (&FindLostChunks{DB: e.DB, Storage: e.Storage, Events: events}).find(t.Context(), time.Now().Add(later))
}

// arriveSilently stores chunks without an event.
func (e *env) arriveSilently(t *testing.T, hashes ...string) {
	t.Helper()
	for _, h := range hashes {
		p := e.path(fsops.ChunkCopy{ChunkID: chunkOf(h), WriteID: "lost"})
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte("x"), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLostEventsAreMadeUpFor(t *testing.T) {
	e := newEnv(t)
	a, b, c, never := hashN(1), hashN(2), hashN(3), hashN(4)
	whole, partly := e.file(t, a, b, c), e.file(t, never, b)
	e.arriveSilently(t, a, b, c)
	for _, run := range []struct {
		later time.Duration
		says  string
		whole bool
	}{
		{0, "Versions of files that were completed: 0. Versions whose data never arrived: 0.", false}, // the events may still come
		{2 * time.Hour, "Versions of files that were completed: 1. Versions whose data never arrived: 0.", true},
		{48 * time.Hour, "Versions of files that were completed: 0. Versions whose data never arrived: 1.", true},
	} {
		if got, err := e.findLost(t, run.later); err != nil || got != run.says {
			t.Errorf("after %v: %q, %v", run.later, got, err)
		}
		if e.processing(t, whole) == run.whole || !e.processing(t, partly) {
			t.Errorf("after %v: a file is in the wrong state", run.later)
		}
	}
}

// unsearchable is a storage that doesn't answer.
type unsearchable struct {
	storage.Backend
	err error
}

func (u unsearchable) FindChunks(context.Context, []fsops.ChunkID) ([]fsops.ChunkCopy, error) {
	return nil, u.err
}

func TestAStorageThatCantBeSearched(t *testing.T) {
	e := newEnv(t)
	id := e.file(t, hashN(1))
	e.arriveSilently(t, hashN(1))
	down := errors.New("no answer")
	if err := e.Storage.StartBackend(t.Context(), storage.AttachedFSType, "down", unsearchable{e.backend, down}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.findLost(t, 2*time.Hour); !errors.Is(err, down) {
		t.Errorf("%v", err)
	}
	if e.processing(t, id) {
		t.Error("the other storage has it")
	}
}
