package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"path"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"platrium/internal/fsops"
	"platrium/internal/infra/kvstore"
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
	m       *Manager
	afs     *AttachedFSBackend
	chunks  *fsops.ChunkStore
	chunkKV *flakyKV
	dir     string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	t.Setenv("APP_URL", "http://localhost:3000")
	t.Setenv("PLATRIUM_SECRET_KEY", "test-secret-key")
	kv, err := kvstore.NewInMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kv.Close() })
	r := &rig{chunkKV: &flakyKV{KVStore: kv}, dir: t.TempDir()}
	r.chunks = fsops.NewChunkStore(r.chunkKV)
	r.m = NewManager(r.chunks)
	r.m.RegisterBackendType("attachedfs", AttachedFSBackendFactory(NewAttachedFSStore(kv)))
	cfg, _ := json.Marshal(AttachedFSConfig{MountPath: r.dir})
	if err := r.m.StartBackend(t.Context(), "default", BackendConfig{Type: "attachedfs", Config: cfg}); err != nil {
		t.Fatal(err)
	}
	r.m.StartChunkValidationWorker(t.Context())
	b, _ := r.m.GetActiveBackend("default")
	r.afs = b.(*AttachedFSBackend)
	return r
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

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting: %s", what)
		}
	}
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
	data := []byte("the same bytes")
	hash := hashOf(data)
	idA, sigA := r.presign(t, hash)
	idB, sigB := r.presign(t, hash)
	for _, u := range [][2]string{{idA, sigA}, {idB, sigB}} {
		if err := r.afs.CommitLocalWrite(t.Context(), u[0], u[1], bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	}

	eventually(t, "one copy recorded, the other deleted", func() bool {
		m := r.current(t, hash)
		if m == nil {
			return false
		}
		left := r.files(t)
		return len(left) == 1 && left[0] == ChunkName(m.Copy(hash))
	})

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

// A chunk that arrived while the KV store was down must not be forgotten.
func TestUploadsAreRecordedOnceTheStoreIsBack(t *testing.T) {
	r := newRig(t)
	r.chunkKV.down.Store(true)
	data := []byte("arrived during an outage")
	hash := hashOf(data)
	id, sig := r.presign(t, hash)
	if err := r.afs.CommitLocalWrite(t.Context(), id, sig, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * validationInterval) // at least one attempt fails
	if r.current(t, hash) != nil {
		t.Fatal("recorded while the store was down")
	}
	r.chunkKV.down.Store(false)
	eventually(t, "the chunk to be recorded", func() bool { return r.current(t, hash) != nil })
}

func TestChunkNames(t *testing.T) {
	r := newRig(t)
	hash := hashOf(nil)
	if h, id, ok := ParseChunkName(ChunkName(fsops.ChunkCopy{Hash: hash, WriteID: "a_B-9"})); !ok || h != hash || id != "a_B-9" {
		t.Errorf("parsed %q, %q, %v", h, id, ok)
	}
	for _, name := range []string{"", hash, hash + ".", hash + ".a/b", hash + ".a.b", "../../etc/passwd", hash[1:] + ".a", hash + ".a\n"} {
		if _, _, ok := ParseChunkName(name); ok {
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
