package storage_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http/httptest"
	"net/url"
	"path"
	"path/filepath"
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
	queues, err := queue.NewController(t.Context(), dbtest.New(t), "c1", queue.Config{Broker: "memory"}.Backends(false))
	if err != nil {
		t.Fatal(err)
	}
	r.m = storage.NewManager(r.chunks, queues)
	r.jobs, err = worker.NewJobController(nil, queues, []worker.Handler{
		worker.Handle(&jobs.ConfirmChunks{Chunks: r.chunks, Storage: r.m}, worker.Batch(100)),
	})
	if err != nil {
		t.Fatal(err)
	}

	router := chi.NewRouter()
	router.Mount("/api/attachedfs", api.NewAttachedFSHandler(r.m).Routes())
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	r.kv, r.url = kv, srv.URL
	r.open(t, r.jobs)
	return r
}

// open starts the attached disk with something that takes its requests.
func (r *rig) open(t *testing.T, requester storage.JobRequester) {
	t.Helper()
	r.m.RegisterBackendType("attachedfs", storage.AttachedFSBackendFactory(storage.NewAttachedFSStore(r.kv), requester, r.url, secrets.New("test-secret-key")))
	cfg, _ := json.Marshal(storage.AttachedFSConfig{MountPath: r.dir})
	if err := r.m.StartBackend(t.Context(), "default", storage.BackendConfig{Type: "attachedfs", Config: cfg}); err != nil {
		t.Fatal(err)
	}
	b, _ := r.m.GetActiveBackend("default")
	r.afs = b.(*storage.AttachedFSBackend)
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
	storagetest.Run(t, "default", func(t *testing.T, requester storage.JobRequester) (storage.Backend, queue.Broker) {
		r := newRig(t)
		r.open(t, requester)
		return r.afs, nil
	})
}

// The bucket is only a test, but shows that the contract fits storage that reports to
// a queue.
func TestBucketContract(t *testing.T) {
	storagetest.Run(t, "b1", func(t *testing.T, _ storage.JobRequester) (storage.Backend, queue.Broker) {
		queues := storagetest.NewEventQueues()
		return storagetest.NewBucket(t, "b1", queues), queues
	})
}

type silent struct {
	storage.Backend
	events storage.UploadEvents
}

func (s silent) UploadEvents() storage.UploadEvents { return s.events }

// Otherwise its chunks would be stored but never usable, and nobody would know why.
func TestABackendMustSayWhatArrives(t *testing.T) {
	m := storage.NewManager(nil, nil)
	parse := func([]byte) ([]string, error) { return nil, nil }
	for what, e := range map[string]storage.UploadEvents{
		"nothing":    {},
		"no parser":  {Driver: "sqs", Address: "a"},
		"no address": {Driver: "sqs", Parse: parse},
		"both ways":  {ThroughEngine: true, Driver: "sqs", Address: "a", Parse: parse},
	} {
		m.RegisterBackendType("silent", func(context.Context, string, json.RawMessage) (storage.Backend, error) {
			return silent{events: e}, nil
		})
		if err := m.StartBackend(t.Context(), "b", storage.BackendConfig{Type: "silent"}); err == nil {
			t.Errorf("%s: it was started", what)
		}
		if _, active := m.GetActiveBackend("b"); active {
			t.Errorf("%s: it is active", what)
		}
	}
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// presign returns the staging ID and signature of a new upload.
func (r *rig) presign(t *testing.T, hash string) (stagingID, sig string) {
	t.Helper()
	urls, err := r.m.GenerateChunkUploadURLs(t.Context(), []string{hash})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(urls[hash])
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
	got, err := r.chunks.GetChunks(t.Context(), []string{hash})
	if err != nil {
		t.Fatal(err)
	}
	return got[hash]
}

func TestTwoUploadsOfOneChunkLeaveOneFile(t *testing.T) {
	r := newRig(t)
	r.work(t)
	data := []byte("the same bytes")
	hash := hashOf(data)
	idA, sigA := r.presign(t, hash)
	idB, sigB := r.presign(t, hash)
	for _, u := range [][2]string{{idA, sigA}, {idB, sigB}} {
		if err := r.afs.CommitLocalWrite(t.Context(), u[0], u[1], bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	}

	if left := r.files(t); len(left) != 1 || left[0] != storage.ChunkName(r.current(t, hash).Copy(hash)) {
		t.Errorf("left %v, recorded %+v", left, r.current(t, hash))
	}

	urls, err := r.m.GenerateChunkDownloadURLs(t.Context(), []string{hash})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(urls[hash].URL)
	f, err := r.afs.GetChunkReader(path.Base(u.Path))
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
	id, sig := r.presign(t, hashOf([]byte("right")))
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
	id, sig := r.presign(t, hash)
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
	id, sig := r.presign(t, hash)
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
	id, sig := r.presign(t, hash)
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
	c := fsops.ChunkCopy{Hash: hashOf(nil), WriteID: "w", BackendID: "b"}
	name := storage.ChunkName(c)
	p := storage.GetShardedPath(storage.ObjectTypeChunk, name)
	if got, ok := storage.ParseChunkPath("b", p); !ok || got != c {
		t.Errorf("parsed %+v, %v", got, ok)
	}
	for _, bad := range []string{"", ".", "/", name, "/" + p, "other/" + p, "chunk/00/00/00/" + name, path.Dir(p)} {
		if got, ok := storage.ParseChunkPath("b", bad); ok {
			t.Errorf("%q must be refused, got %+v", bad, got)
		}
	}
}

func TestChunkNames(t *testing.T) {
	r := newRig(t)
	hash := hashOf(nil)
	if h, id, ok := storage.ParseChunkName(storage.ChunkName(fsops.ChunkCopy{Hash: hash, WriteID: "a_B-9"})); !ok || h != hash || id != "a_B-9" {
		t.Errorf("parsed %q, %q, %v", h, id, ok)
	}
	for _, name := range []string{"", hash, hash + ".", hash + ".a/b", hash + ".a.b", "../../etc/passwd", hash[1:] + ".a", hash + ".a\n"} {
		if _, _, ok := storage.ParseChunkName(name); ok {
			t.Errorf("%q must be refused", name)
		}
		if _, err := r.afs.GetChunkReader(name); err == nil {
			t.Errorf("reading %q must be refused", name)
		}
	}
	gone := []fsops.ChunkCopy{{Hash: hash, WriteID: "never-there", BackendID: "default"}}
	if err := r.m.DeleteChunks(t.Context(), gone); err != nil {
		t.Errorf("deleting a chunk that isn't there: %v", err)
	}
	gone[0].BackendID = "unknown"
	if err := r.m.DeleteChunks(t.Context(), gone); err == nil {
		t.Error("an unknown backend must be reported")
	}
}
