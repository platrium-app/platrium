package storage_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http/httptest"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"platrium/internal/api"
	"platrium/internal/fsops"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/kvstore"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/storage/storagetest"
	"platrium/internal/secrets"
	"platrium/internal/worker"
	"platrium/internal/worker/jobs"
)

// flakyKV fails write transactions while down is set.
type flakyKV struct {
	kvstore.KVStore
	down atomic.Bool
}

func (f *flakyKV) WriteTx(ctx context.Context, fn func(kvstore.Tx) error) error {
	if f.down.Load() {
		return errors.New("the KV store is down")
	}
	return f.KVStore.WriteTx(ctx, fn)
}

type rig struct {
	m       *storage.Manager
	afs     *storage.AttachedFSBackend
	chunks  *fsops.ChunkStore
	chunkKV *flakyKV
	jobs    *worker.JobController
	dir     string
	kv      kvstore.KVStore
	url     string
}

// newRig opens an attached disk that is served over HTTP. Nothing records what
// arrives before work is called.
func newRig(t *testing.T) *rig {
	t.Helper()
	kv, err := kvstore.NewInMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kv.Close() })
	r := &rig{chunkKV: &flakyKV{KVStore: kv}, dir: t.TempDir()}
	r.chunks = fsops.NewChunkStore(r.chunkKV)
	d := dbtest.New(t)
	queues, err := queue.NewController(t.Context(), d, secrets.New("test"), "c1", queue.Config{Broker: "memory"}.Backends(false))
	if err != nil {
		t.Fatal(err)
	}
	r.m = storage.NewManager(r.chunks, queues)
	r.jobs, err = worker.NewJobController(nil, queues, []worker.Group{{Name: storage.EventsGroup, Limit: 1, Jobs: []worker.Handler{
		worker.Handle(&jobs.StorageEvents{Chunks: r.chunks, FSOps: fsops.NewFSOps(d, nil, nil), Storage: r.m}, worker.Batch(100), worker.From(r.m.ReadStorageEvent)),
	}}})
	if err != nil {
		t.Fatal(err)
	}

	router := chi.NewRouter()
	router.Mount("/api/attachedfs", api.NewAttachedFSHandler(r.m).Routes())
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	r.kv, r.url = kv, srv.URL
	r.open(t, queues)
	return r
}

// open starts the attached disk, which reports what arrives in queues.
func (r *rig) open(t *testing.T, queues storage.Queues) {
	t.Helper()
	disks := storage.AttachedFS{Store: storage.NewAttachedFSStore(r.kv), Queues: queues, AppURL: r.url, Disks: storagetest.Disks{}, Keys: secrets.New("test-secret-key")}
	r.afs = disks.Backend("default", storage.AttachedFSConfig{MountPath: r.dir})
	if err := r.m.StartBackend(t.Context(), storage.AttachedFSType, "default", r.afs); err != nil {
		t.Fatal(err)
	}
	r.m.UploadTo(map[string][]string{"": {"default"}})
}

// work starts a worker that records what arrives, until the test ends.
func (r *rig) work(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.New(r.jobs).Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
}

func TestAttachedFSContract(t *testing.T) {
	storagetest.Run(t, "attachedfs", "default", func(t *testing.T, queues storage.Queues) (storage.Backend, queue.Queue) {
		r := newRig(t)
		r.open(t, queues)
		return r.afs, nil
	})
}

// The bucket is only a test, but shows that the contract fits storage that reports to
// a queue.
func TestBucketContract(t *testing.T) {
	storagetest.Run(t, "bucket", "b1", func(t *testing.T, _ storage.Queues) (storage.Backend, queue.Queue) {
		b := storagetest.NewBucket(t, "b1", storagetest.NewEventQueues())
		return b, b.Events()
	})
}

type silent struct{ storage.Backend }

func (silent) UploadEvents() storage.UploadEvents { return storage.UploadEvents{} }

// Otherwise its chunks would be stored but never usable, and nobody would know why.
func TestABackendMustSayWhatArrives(t *testing.T) {
	m := storage.NewManager(nil, storagetest.NewQueues())
	if err := m.StartBackend(t.Context(), "silent", "b", silent{}); err == nil {
		t.Error("it was started")
	}
	if _, active := m.GetActiveBackend("b"); active {
		t.Error("it is active")
	}
}

// chunkOf is a chunk of the organization "org".
func chunkOf(hash string) fsops.ChunkID { return fsops.ChunkID{Hash: hash, Owner: "org"} }

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// presign returns the staging ID and signature of a new upload.
func (r *rig) presign(t *testing.T, data []byte) (stagingID, sig string) {
	t.Helper()
	hash := hashOf(data)
	urls, err := r.m.GenerateChunkUploadURLs(t.Context(), map[fsops.ChunkID]int64{chunkOf(hash): int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(urls[chunkOf(hash)].URL)
	if err != nil {
		t.Fatal(err)
	}
	return path.Base(u.Path), u.Query().Get("sig")
}

// files lists every file under the mount by name.
func (r *rig) files(t *testing.T) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(r.dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, d.Name())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (r *rig) current(t *testing.T, hash string) *fsops.ChunkMetadata {
	t.Helper()
	got, err := r.chunks.GetChunks(t.Context(), []fsops.ChunkID{chunkOf(hash)})
	if err != nil {
		t.Fatal(err)
	}
	return got[chunkOf(hash)]
}

func TestTwoUploadsOfOneChunkLeaveOneFile(t *testing.T) {
	r := newRig(t)
	r.work(t)
	data := []byte("the same bytes")
	hash := hashOf(data)
	idA, sigA := r.presign(t, data)
	idB, sigB := r.presign(t, data)
	for _, u := range [][2]string{{idA, sigA}, {idB, sigB}} {
		if err := r.afs.CommitLocalWrite(t.Context(), u[0], u[1], bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	}

	if left := r.files(t); len(left) != 1 || left[0] != path.Base(storage.ChunkName(r.current(t, hash).Copy(chunkOf(hash)))) {
		t.Errorf("left %v, recorded %+v", left, r.current(t, hash))
	}

	urls, err := r.m.GenerateChunkDownloadURLs(t.Context(), []fsops.ChunkID{chunkOf(hash)})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(urls[chunkOf(hash)].URL)
	f, err := r.afs.GetChunkReader(strings.TrimPrefix(u.Path, "/api/attachedfs/default/"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got, _ := io.ReadAll(f); !bytes.Equal(got, data) {
		t.Errorf("read %q", got)
	}
}

func TestWrongBytesAreNotStored(t *testing.T) {
	r := newRig(t)
	id, sig := r.presign(t, []byte("right"))
	if err := r.afs.CommitLocalWrite(t.Context(), id, sig, bytes.NewReader([]byte("wrong"))); err == nil {
		t.Error("bytes that don't match the hash must be refused")
	}
	if err := r.afs.CommitLocalWrite(t.Context(), id, "00", bytes.NewReader([]byte("right"))); err == nil {
		t.Error("a bad signature must be refused")
	}
	if left := r.files(t); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// A client that is told that its chunk arrived never sends it again. If the engine
// crashed before the chunk was recorded, its file could not be downloaded.
func TestAnUploadIsAnsweredOnceItsChunkIsRecorded(t *testing.T) {
	r := newRig(t)
	data := []byte("not recorded yet")
	hash := hashOf(data)
	id, sig := r.presign(t, data)
	answered := make(chan error, 1)
	go func() { answered <- r.afs.CommitLocalWrite(context.Background(), id, sig, bytes.NewReader(data)) }()
	select {
	case err := <-answered:
		t.Fatalf("answered while nobody records anything: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	r.work(t)
	if err := <-answered; err != nil {
		t.Fatal(err)
	}
	if r.current(t, hash) == nil {
		t.Error("answered, but not recorded")
	}
}

// After a crash, or when recording takes too long, the client gets no answer or an
// error, and sends the chunk to the same URL again.
func TestAnUploadThatWasNotRecordedCanBeSentAgain(t *testing.T) {
	r := newRig(t)
	data := []byte("sent twice")
	hash := hashOf(data)
	id, sig := r.presign(t, data)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := r.afs.CommitLocalWrite(ctx, id, sig, bytes.NewReader(data)); !errors.Is(err, storage.ErrNotRecorded) {
		t.Fatalf("got %v", err)
	}
	r.work(t)
	if err := r.afs.CommitLocalWrite(t.Context(), id, sig, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if left := r.files(t); r.current(t, hash) == nil || len(left) != 1 {
		t.Errorf("recorded %+v, files %v", r.current(t, hash), left)
	}
	if err := r.afs.CommitLocalWrite(t.Context(), id, sig, bytes.NewReader(data)); err == nil {
		t.Error("the URL must not work for ever")
	}
}

// A chunk that arrives while the KV store is down must not be forgotten.
func TestUploadsWaitForTheStoreToComeBack(t *testing.T) {
	r := newRig(t)
	r.work(t)
	data := []byte("arrived during an outage")
	hash := hashOf(data)
	id, sig := r.presign(t, data)
	r.chunkKV.down.Store(true)
	time.AfterFunc(200*time.Millisecond, func() { r.chunkKV.down.Store(false) })
	if err := r.afs.CommitLocalWrite(t.Context(), id, sig, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if r.current(t, hash) == nil {
		t.Error("answered, but not recorded")
	}
}

func TestChunkPaths(t *testing.T) {
	c := fsops.ChunkCopy{ChunkID: chunkOf(hashOf(nil)), WriteID: "w", BackendID: "b"}
	name := storage.ChunkName(c)
	p := storage.ChunkPath(c)
	if got, ok := storage.ParseChunkPath("b", p); !ok || got != c {
		t.Errorf("parsed %+v, %v", got, ok)
	}
	for _, bad := range []string{"", ".", "/", name, "/" + p, "other/" + p, "chunk/org/00/00/" + path.Base(p), strings.Replace(p, "org", "other/org", 1), strings.Replace(p, "org/", "", 1), path.Dir(p)} {
		if got, ok := storage.ParseChunkPath("b", bad); ok {
			t.Errorf("%q must be refused, got %+v", bad, got)
		}
	}
}

func TestChunkNames(t *testing.T) {
	r := newRig(t)
	hash := hashOf(nil)
	want := fsops.ChunkCopy{ChunkID: fsops.ChunkID{Hash: hash, Owner: "-o_R9"}, WriteID: "a_B-9"}
	if got, ok := storage.ParseChunkName(storage.ChunkName(want)); !ok || got != want {
		t.Errorf("parsed %+v, %v", got, ok)
	}
	for _, name := range []string{"", hash, "o/" + hash, hash + ".a", "/" + hash + ".a", "../" + hash + ".a", "a/b/" + hash + ".a", "o/" + hash + ".", "o/" + hash + ".a/b", "o/" + hash + ".a.b",
		"../../etc/passwd", "o/" + hash[1:] + ".a", "o/" + hash + ".a\n"} {
		if _, ok := storage.ParseChunkName(name); ok {
			t.Errorf("%q must be refused", name)
		}
		if _, err := r.afs.GetChunkReader(name); err == nil {
			t.Errorf("reading %q must be refused", name)
		}
	}
	gone := []fsops.ChunkCopy{{ChunkID: chunkOf(hash), WriteID: "never-there", BackendID: "default"}}
	if err := r.m.DeleteChunks(t.Context(), gone); err != nil {
		t.Errorf("deleting a chunk that isn't there: %v", err)
	}
	gone[0].BackendID = "unknown"
	if err := r.m.DeleteChunks(t.Context(), gone); err == nil {
		t.Error("an unknown backend must be reported")
	}
}
