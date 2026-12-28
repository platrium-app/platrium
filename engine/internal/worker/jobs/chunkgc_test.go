package jobs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math/rand/v2"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"platrium/internal/fsops"
	"platrium/internal/infra/kvstore"
	"platrium/internal/infra/storage"
	"platrium/internal/worker"
)

var errCrash = errors.New("crashed")

// hookedKV lets a test act in the middle of a run.
type hookedKV struct {
	kvstore.KVStore
	afterScan   func()
	afterRead   func()
	beforeWrite func() error
}

func (h *hookedKV) ReadTx(ctx context.Context, fn func(kvstore.Tx) error) error {
	err := h.KVStore.ReadTx(ctx, fn)
	if h.afterRead != nil {
		h.afterRead()
	}
	return err
}

func (h *hookedKV) Scan(ctx context.Context, ns kvstore.Namespace, cursor string, limit int) ([]kvstore.Entry, string, error) {
	entries, next, err := h.KVStore.Scan(ctx, ns, cursor, limit)
	if h.afterScan != nil {
		h.afterScan()
	}
	return entries, next, err
}

func (h *hookedKV) WriteTx(ctx context.Context, fn func(kvstore.Tx) error) error {
	if h.beforeWrite != nil {
		if err := h.beforeWrite(); err != nil {
			return err
		}
	}
	return h.KVStore.WriteTx(ctx, fn)
}

// hookedBackend does the same for what is on the disk.
type hookedBackend struct {
	storage.Backend
	beforeDelete func([]fsops.ChunkCopy) error
}

func (h *hookedBackend) DeleteChunks(ctx context.Context, copies []fsops.ChunkCopy) error {
	if h.beforeDelete != nil {
		if err := h.beforeDelete(copies); err != nil {
			return err
		}
	}
	return h.Backend.DeleteChunks(ctx, copies)
}

func (e *env) gc() *ChunkGC {
	return &ChunkGC{DB: e.DB, Manifests: e.Manifests, Chunks: e.Chunks, Storage: e.Storage}
}

// records returns what is known about every chunk.
func (e *env) records(t *testing.T) map[string]fsops.ChunkMetadata {
	t.Helper()
	out := map[string]fsops.ChunkMetadata{}
	for cursor := ""; ; {
		page, next, err := fsops.NewChunkStore(e.kv).ListChunks(t.Context(), cursor, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for id, meta := range page {
			out[id.Hash] = *meta
		}
		if next == "" {
			return out
		}
		cursor = next
	}
}

func (e *env) path(c fsops.ChunkCopy) string {
	return filepath.Join(e.disk, storage.ChunkPath(c))
}

// stored says whether the first copy of a chunk is on the disk.
func (e *env) stored(t *testing.T, hash string) bool {
	t.Helper()
	_, err := os.Stat(e.path(fsops.ChunkCopy{ChunkID: chunkOf(hash), WriteID: "w"}))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// work records what is uploaded, until the test ends.
func (e *env) work(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.New(e.jobs).Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
}

// upload does what a client and the API do for one chunk: use the one that is
// there, or send the bytes. After that it has to stay.
func (e *env) upload(ctx context.Context, data []byte) error {
	hash := hashOf(data)
	known, err := e.Chunks.ReferenceExistingChunks(ctx, []fsops.ChunkID{chunkOf(hash)})
	if err != nil {
		return err
	}
	if m := known[chunkOf(hash)]; m != nil && m.State == fsops.ChunkStateValidated {
		return nil
	}
	urls, err := e.Storage.GenerateChunkUploadURLs(ctx, map[fsops.ChunkID]int64{chunkOf(hash): int64(len(data))})
	if err != nil {
		return err
	}
	u, err := url.Parse(urls[chunkOf(hash)].URL)
	if err != nil {
		return err
	}
	return e.backend.Backend.(*storage.AttachedFSBackend).CommitLocalWrite(ctx, path.Base(u.Path), u.Query().Get("sig"), bytes.NewReader(data))
}

// readable checks that a chunk can be downloaded, with the right bytes.
func (e *env) readable(ctx context.Context, data []byte) error {
	hash := hashOf(data)
	urls, err := e.Storage.GenerateChunkDownloadURLs(ctx, []fsops.ChunkID{chunkOf(hash)})
	if err != nil {
		return err
	}
	if urls[chunkOf(hash)].URL == "" {
		return errors.New("it has no download URL")
	}
	u, err := url.Parse(urls[chunkOf(hash)].URL)
	if err != nil {
		return err
	}
	f, err := e.backend.Backend.(*storage.AttachedFSBackend).GetChunkReader(strings.TrimPrefix(u.Path, "/api/attachedfs/disk/"))
	if err != nil {
		return err
	}
	defer f.Close()
	got, err := io.ReadAll(f)
	if err == nil && !bytes.Equal(got, data) {
		err = errors.New("it has other bytes")
	}
	return err
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// old stores bytes that nobody has used for a month.
func (e *env) old(t *testing.T, data []byte) (hash string) {
	t.Helper()
	hash = hashOf(data)
	e.chunk(t, hash, len(data), 30)
	if err := os.WriteFile(e.path(fsops.ChunkCopy{ChunkID: chunkOf(hash), WriteID: "w"}), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return hash
}

func TestChunkGCDeletesOnlyWhatIsUnused(t *testing.T) {
	e := newEnv(t)
	unused, recent, used, trashed, purged := hashN(1), hashN(2), hashN(3), hashN(4), hashN(5)
	for _, h := range []string{unused, used, trashed, purged} {
		e.chunk(t, h, 1_000_000, 30)
	}
	e.chunk(t, recent, 1_000_000, 1)
	// More than one page of them, spread among the rest.
	for i := range 250 {
		e.chunk(t, hashN(1000+i), 1000, 30)
	}
	e.file(t, used)
	e.trash(t, e.file(t, purged), time.Hour)
	if _, err := (&PurgeExpiredTrash{FSOps: e.FSOps}).Run(t.Context(), PurgeExpiredTrashArgs{}); err != nil {
		t.Fatal(err)
	}
	e.trash(t, e.file(t, trashed), -time.Hour)

	before := e.records(t)
	got, err := e.gc().Run(t.Context(), ChunkGCArgs{ReportOnly: true})
	if want := "Nothing was deleted. Would be deleted: 251 (1.2 MB). Unused but recent, so kept for now: 2 (2.0 MB). Chunks looked at: 255."; err != nil || got != want {
		t.Errorf("report only: %q, %v", got, err)
	}
	if len(e.records(t)) != len(before) || !e.stored(t, unused) {
		t.Fatal("a report must not delete anything")
	}

	got, err = e.gc().Run(t.Context(), ChunkGCArgs{})
	if want := "Deleted: 251 (1.2 MB). Unused but recent, so kept for now: 2 (2.0 MB). Chunks looked at: 255."; err != nil || got != want {
		t.Errorf("%q, %v", got, err)
	}
	left := e.records(t)
	for _, h := range []string{recent, used, trashed, purged} {
		if m, ok := left[h]; !ok || m != before[h] || !e.stored(t, h) {
			t.Errorf("chunk %s: record %+v, stored %v", h, m, e.stored(t, h))
		}
	}
	if len(left) != 4 || e.stored(t, unused) {
		t.Errorf("%d records left, unused chunk stored: %v", len(left), e.stored(t, unused))
	}

	got, err = e.gc().Run(t.Context(), ChunkGCArgs{})
	if err != nil || !strings.HasPrefix(got, "Deleted: 0 (0.0 MB).") {
		t.Errorf("second run: %q, %v", got, err)
	}
}

// Wherever a run stops, no chunk that counts as there may be without its bytes, and
// the next run does the rest.
func TestChunkGCAfterACrash(t *testing.T) {
	for name, crash := range map[string]func(e *env){
		"before marking": func(e *env) { e.chunkKV.beforeWrite = func() error { return errCrash } },
		"after marking":  func(e *env) { e.backend.beforeDelete = func([]fsops.ChunkCopy) error { return errCrash } },
		"with some bytes deleted": func(e *env) {
			e.backend.beforeDelete = func(copies []fsops.ChunkCopy) error {
				return errors.Join(errCrash, e.backend.Backend.DeleteChunks(context.Background(), copies[:1]))
			}
		},
		"with all bytes deleted": func(e *env) {
			writes := 0
			e.chunkKV.beforeWrite = func() error {
				if writes++; writes == 2 { // the first one marks, the second removes
					return errCrash
				}
				return nil
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.work(t)
			a, b := []byte("one that nobody uses"), []byte("one that is needed again")
			hashA, hashB := e.old(t, a), e.old(t, b)
			crash(e)
			if _, err := e.gc().Run(t.Context(), ChunkGCArgs{}); !errors.Is(err, errCrash) {
				t.Fatalf("got %v", err)
			}
			e.chunkKV.beforeWrite, e.backend.beforeDelete = nil, nil
			for hash, m := range e.records(t) {
				if m.State == fsops.ChunkStateValidated && !e.stored(t, hash) {
					t.Errorf("chunk %s counts as there, but its bytes are gone", hash)
				}
			}

			// Somebody uploads one of them before the next run.
			if err := e.upload(t.Context(), b); err != nil {
				t.Fatal(err)
			}
			if err := e.readable(t.Context(), b); err != nil {
				t.Errorf("after the upload: %v", err)
			}
			if _, err := e.gc().Run(t.Context(), ChunkGCArgs{}); err != nil {
				t.Fatal(err)
			}
			if err := e.readable(t.Context(), b); err != nil {
				t.Errorf("after the next run: %v", err)
			}
			left := e.records(t)
			if _, there := left[hashA]; there || len(left) != 1 || e.stored(t, hashA) {
				t.Errorf("the unused chunk was not cleaned up: %v", left)
			}
			if m := left[hashB]; m.State != fsops.ChunkStateValidated {
				t.Errorf("record %+v", m)
			}
		})
	}
}

// Somebody needs a chunk at the worst moments: after it was found to be unused, and
// after it was marked.
func TestAChunkThatIsNeededDuringARunSurvives(t *testing.T) {
	data := []byte("needed after all")
	for name, during := range map[string]func(e *env, do func()){
		"after it was listed": func(e *env, do func()) { e.chunkKV.afterScan = do },
		"after it was marked": func(e *env, do func()) {
			e.backend.beforeDelete = func([]fsops.ChunkCopy) error { do(); return nil }
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.work(t)
			e.old(t, data)
			var once atomic.Bool // recording the new copy deletes the old one, and calls the hook again
			during(e, func() {
				if once.Swap(true) {
					return
				}
				if err := e.upload(context.Background(), data); err != nil {
					t.Error(err)
				}
			})
			if _, err := e.gc().Run(t.Context(), ChunkGCArgs{}); err != nil {
				t.Fatal(err)
			}
			if !once.Load() {
				t.Fatal("the upload never happened")
			}
			if err := e.readable(t.Context(), data); err != nil {
				t.Error(err)
			}
		})
	}
}

// A chunk that can't be deleted must not keep the others from going.
func TestChunkGCGoesOnAfterAFailure(t *testing.T) {
	e := newEnv(t)
	for i := range 250 {
		e.chunk(t, hashN(i), 1000, 30)
	}
	failed := 0
	e.backend.beforeDelete = func(copies []fsops.ChunkCopy) error {
		if failed == 0 {
			failed = len(copies)
			return errCrash
		}
		return nil
	}
	got, err := e.gc().collect(t.Context(), time.Now(), false)
	if !errors.Is(err, errCrash) || got.Failed != failed || got.Unused.Chunks != 250-failed || len(e.records(t)) != failed {
		t.Errorf("%+v, %v, %d records left", got, err, len(e.records(t)))
	}
}

// Many uploads want the very chunks that two collectors are deleting.
func TestUploadsDuringChunkGC(t *testing.T) {
	e := newEnv(t)
	e.work(t)
	const rounds, chunks = 6, 150
	for round := range rounds {
		data := make([][]byte, chunks)
		for i := range data {
			data[i] = []byte(hashN(round*chunks + i))
			e.old(t, data[i])
		}
		wanted := data[:chunks/2]
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				if _, err := e.gc().Run(t.Context(), ChunkGCArgs{}); err != nil {
					t.Error(err)
				}
			})
		}
		for range 4 {
			wg.Go(func() {
				for _, i := range rand.Perm(len(wanted)) {
					if err := e.upload(t.Context(), wanted[i]); err != nil {
						t.Error(err)
					} else if err := e.readable(t.Context(), wanted[i]); err != nil {
						t.Errorf("right after the upload: %v", err)
					}
				}
			})
		}
		wg.Wait()
		if _, err := e.gc().Run(t.Context(), ChunkGCArgs{}); err != nil {
			t.Fatal(err)
		}
		for _, d := range wanted {
			if err := e.readable(t.Context(), d); err != nil {
				t.Errorf("in the end: %v", err)
			}
		}
		if n := len(e.records(t)); n != (round+1)*len(wanted) {
			t.Errorf("%d records left, want %d", n, (round+1)*len(wanted))
		}
	}
	files := 0
	err := filepath.WalkDir(e.disk, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files++
		}
		return err
	})
	if err != nil || files != rounds*chunks/2 {
		t.Errorf("%d files on the disk, want %d (%v)", files, rounds*chunks/2, err)
	}
}

// A file keeps the chunk of its owner, and not the same bytes of another.
func TestChunkGCLooksAtTheOwner(t *testing.T) {
	e := newEnv(t)
	e.file(t, hashN(1))
	e.chunk(t, hashN(1), 10, 30)
	other := fsops.ChunkID{Hash: hashN(1), Owner: fsops.SharedChunks}
	old := &fsops.ChunkMetadata{State: fsops.ChunkStateValidated, WriteID: "w", StorageBackend: "disk", LastReferencedDay: 5}
	raw, err := old.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.kv.WriteTx(t.Context(), func(tx kvstore.Tx) error {
		return tx.Set(kvstore.Key{Namespace: kvstore.NSChunkMetadata, ID: other.String()}, raw)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.gc().Run(t.Context(), ChunkGCArgs{}); err != nil {
		t.Fatal(err)
	}
	left, _, err := e.Chunks.ListChunks(t.Context(), "", 10)
	if err != nil || len(left) != 1 || left[chunkOf(hashN(1))] == nil || !e.stored(t, hashN(1)) {
		t.Errorf("left %v, %v", left, err)
	}
}
