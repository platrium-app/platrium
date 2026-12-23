package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"platrium/internal/api"
	"platrium/internal/fsops"
	"platrium/internal/infra/kvstore"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/storage/storagetest"
	"platrium/internal/secrets"
)

// afsServer serves a real attached-FS backend over HTTP and returns a signed
// download URL for one chunk of random bytes.
func afsServer(t *testing.T, size int) (chunkURL string, data []byte, srv *httptest.Server) {
	t.Helper()

	kv, err := kvstore.NewInMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kv.Close() })

	dir := t.TempDir()
	sm := storage.NewManager(fsops.NewChunkStore(kv), storagetest.NewQueues())
	sm.RegisterBackendType("attachedfs", storage.AttachedFSBackendFactory(storage.NewAttachedFSStore(kv), storagetest.NewQueues(), "http://localhost:3000", secrets.New("test-secret-key")))
	cfg, _ := json.Marshal(storage.AttachedFSConfig{MountPath: dir})
	if err := sm.StartBackend(context.Background(), "default", storage.BackendConfig{Type: "attachedfs", Config: cfg}); err != nil {
		t.Fatal(err)
	}

	data = make([]byte, size)
	rand.New(rand.NewSource(1)).Read(data)
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	chunk := fsops.ChunkCopy{Hash: hash, WriteID: "w1", BackendID: "default"}
	path := filepath.Join(dir, storage.GetShardedPath(storage.ObjectTypeChunk, storage.ChunkName(chunk)))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}

	backend, _ := sm.GetActiveBackend("default")
	urls, err := backend.GenerateChunkDownloadURLs(context.Background(), []fsops.ChunkCopy{chunk})
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Mount("/api/attachedfs", api.NewAttachedFSHandler(sm).Routes())
	srv = httptest.NewServer(r)
	t.Cleanup(srv.Close)

	// The signed URL names APP_URL; keep its path and signature, point it at the test server.
	u, _ := url.Parse(urls[hash].URL)
	return srv.URL + u.RequestURI(), data, srv
}

func get(t *testing.T, url, rangeHeader string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res, body
}

func TestDownloadHonorsByteRanges(t *testing.T) {
	const size = 4 << 20
	u, data, _ := afsServer(t, size)

	res, body := get(t, u, "")
	if res.StatusCode != http.StatusOK || !bytes.Equal(body, data) || res.Header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("full read: %d, %d bytes, Accept-Ranges=%q", res.StatusCode, len(body), res.Header.Get("Accept-Ranges"))
	}

	for _, c := range []struct {
		header     string
		start, end int // inclusive
	}{
		{"bytes=10-19", 10, 19},
		{"bytes=0-0", 0, 0},
		{"bytes=65536-131071", 65536, 131071},                              // one 64 KiB PDF.js-sized read
		{"bytes=4194000-", 4194000, size - 1},                              // open-ended
		{"bytes=-100", size - 100, size - 1},                               // suffix
		{fmt.Sprintf("bytes=%d-%d", size-5, size+500), size - 5, size - 1}, // clamped to the end
	} {
		res, body := get(t, u, c.header)
		want := data[c.start : c.end+1]
		if res.StatusCode != http.StatusPartialContent || !bytes.Equal(body, want) {
			t.Errorf("%s: status %d, got %d bytes want %d", c.header, res.StatusCode, len(body), len(want))
		}
		if got, want := res.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-%d/%d", c.start, c.end, size); got != want {
			t.Errorf("%s: Content-Range %q, want %q", c.header, got, want)
		}
	}

	if res, _ := get(t, u, fmt.Sprintf("bytes=%d-", size)); res.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Errorf("a range past the end: %d", res.StatusCode)
	}
}

func TestDownloadRejectsBadSignatures(t *testing.T) {
	u, _, _ := afsServer(t, 1024)
	bad := u[:len(u)-4] + "0000"
	if res, _ := get(t, bad, "bytes=0-9"); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("tampered signature: %d", res.StatusCode)
	}
}

// Not an assertion: shows what the server alone can do, to tell whether a slow
// download is the server's doing. Run with -v.
func TestDownloadServerThroughput(t *testing.T) {
	const size = 4 << 20
	u, _, _ := afsServer(t, size)

	const fulls = 50
	start := time.Now()
	for range fulls {
		get(t, u, "")
	}
	d := time.Since(start)
	t.Logf("full 4 MiB chunk: %.1f ms each, %.0f MB/s", float64(d.Milliseconds())/fulls, float64(fulls*size)/d.Seconds()/1e6)

	const ranges = 500
	start = time.Now()
	for i := range ranges {
		off := (i * 65536) % (size - 65536)
		get(t, u, fmt.Sprintf("bytes=%d-%d", off, off+65535))
	}
	d = time.Since(start)
	t.Logf("64 KiB range:     %.2f ms each, %.0f MB/s", float64(d.Microseconds())/1000/ranges, float64(ranges*65536)/d.Seconds()/1e6)
}
