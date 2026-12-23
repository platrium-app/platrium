// Package storagetest checks that a storage backend does what the rest of the
// server relies on. Every kind of backend runs it in its tests.
package storagetest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"testing"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/fsops"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
)

const patience = 20 * time.Second

// Run tests a kind of backend. open returns a new and empty one, whose ID is
// backendID and whose URLs can be reached.
func Run(t *testing.T, backendID string, open func(t *testing.T) storage.Backend) {
	start := func(t *testing.T) *rig {
		b := open(t)
		events, err := b.OpenUploadEvents(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if events.Source == nil || events.Parse == nil {
			t.Fatal("the upload events can't be read")
		}
		return &rig{id: backendID, b: b, events: events}
	}

	t.Run("a chunk arrives, is read and is deleted", func(t *testing.T) {
		r := start(t)
		data := randomBytes(t, 100_000)
		c, url := r.presign(t, data)
		put := r.put(url, data)
		msgs := r.arrival(t, c, time.Minute)
		if err := r.events.Source.Done(t.Context(), msgs); err != nil {
			t.Fatal(err)
		}
		if code := <-put; code/100 != 2 {
			t.Fatalf("the upload was answered with %d", code)
		}

		urls, err := r.b.GenerateChunkDownloadURLs(t.Context(), []fsops.ChunkCopy{c})
		if err != nil {
			t.Fatal(err)
		}
		if !urls[c.Hash].ExpiresAt.After(time.Now()) {
			t.Errorf("the download URL expires at %s", urls[c.Hash].ExpiresAt)
		}
		if got := get(t, urls[c.Hash].URL, ""); !bytes.Equal(got, data) {
			t.Error("other bytes came back")
		}
		if got := get(t, urls[c.Hash].URL, "bytes=1000-1999"); !bytes.Equal(got, data[1000:2000]) {
			t.Error("a range came back wrong")
		}
		if size, ok := r.size(t, c); !ok || size != int64(len(data)) {
			t.Errorf("size %d, %v", size, ok)
		}
		for range 2 { // the second time it isn't there
			if err := r.b.DeleteChunks(t.Context(), []fsops.ChunkCopy{c}); err != nil {
				t.Errorf("deleting: %v", err)
			}
			if _, ok := r.size(t, c); ok {
				t.Error("still there after it was deleted")
			}
		}
	})

	t.Run("deleting one copy leaves another", func(t *testing.T) {
		r := start(t)
		data := randomBytes(t, 1000)
		var copies []fsops.ChunkCopy
		for range 2 {
			c, url := r.presign(t, data)
			put := r.put(url, data)
			if err := r.events.Source.Done(t.Context(), r.arrival(t, c, time.Minute)); err != nil {
				t.Fatal(err)
			}
			<-put
			copies = append(copies, c)
		}
		if err := r.b.DeleteChunks(t.Context(), copies[:1]); err != nil {
			t.Fatal(err)
		}
		if _, ok := r.size(t, copies[0]); ok {
			t.Error("the deleted copy is still there")
		}
		if _, ok := r.size(t, copies[1]); !ok {
			t.Error("the other copy is gone")
		}
	})

	t.Run("wrong bytes are refused", func(t *testing.T) {
		r := start(t)
		data := randomBytes(t, 1000)
		c, url := r.presign(t, data)
		if code := <-r.put(url, randomBytes(t, 1000)); code/100 == 2 {
			t.Errorf("the upload was answered with %d", code)
		}
		if _, ok := r.size(t, c); ok {
			t.Error("the bytes were stored")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if msgs, err := r.events.Source.Receive(ctx, 1, time.Minute); err == nil {
			t.Errorf("an arrival was reported: %q", msgs[0].Body)
		}
	})

	t.Run("an arrival is reported until it is done", func(t *testing.T) {
		r := start(t)
		data := randomBytes(t, 1000)
		c, url := r.presign(t, data)
		put := r.put(url, data)
		r.arrival(t, c, 50*time.Millisecond) // whoever got this one crashed
		if err := r.events.Source.Done(t.Context(), r.arrival(t, c, time.Minute)); err != nil {
			t.Fatal(err)
		}
		if code := <-put; code/100 != 2 {
			t.Errorf("the upload was answered with %d", code)
		}
	})
}

type rig struct {
	id     string
	b      storage.Backend
	events storage.UploadEvents
}

func (r *rig) presign(t *testing.T, data []byte) (fsops.ChunkCopy, string) {
	t.Helper()
	sum := sha256.Sum256(data)
	c := fsops.ChunkCopy{Hash: hex.EncodeToString(sum[:]), WriteID: nanoid.Must(), BackendID: r.id}
	urls, err := r.b.GenerateChunkUploadURLs(t.Context(), map[string]storage.ChunkUploadInfo{
		c.Hash: {WriteID: c.WriteID, Path: storage.GetShardedPath(storage.ObjectTypeChunk, storage.ChunkName(c))},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c, urls[c.Hash]
}

// put uploads in the background, because a backend may answer only once the arrival
// is done. It returns the status, or 0 if there was no answer.
func (r *rig) put(url string, data []byte) <-chan int {
	answered := make(chan int, 1)
	go func() {
		req, err := http.NewRequest(http.MethodPut, url, bytes.NewReader(data))
		if err != nil {
			answered <- 0
			return
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			answered <- 0
			return
		}
		res.Body.Close()
		answered <- res.StatusCode
	}()
	return answered
}

// arrival waits for the report of a copy.
func (r *rig) arrival(t *testing.T, c fsops.ChunkCopy, hide time.Duration) []queue.Message {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	msgs, err := r.events.Source.Receive(ctx, 1, hide)
	if err != nil {
		t.Fatalf("no arrival was reported: %v", err)
	}
	paths, err := r.events.Parse(msgs[0].Body)
	if err != nil || len(paths) != 1 {
		t.Fatalf("paths %q, %v", paths, err)
	}
	if got, ok := storage.ParseChunkPath(r.id, paths[0]); !ok || got != c {
		t.Errorf("%q was reported, want %+v", paths[0], c)
	}
	return msgs
}

func (r *rig) size(t *testing.T, c fsops.ChunkCopy) (int64, bool) {
	t.Helper()
	sizes, err := r.b.ChunkSizes(t.Context(), []fsops.ChunkCopy{c})
	if err != nil {
		t.Fatal(err)
	}
	size, ok := sizes[c]
	return size, ok
}

func get(t *testing.T, url, byteRange string) []byte {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode/100 != 2 {
		t.Fatalf("the download was answered with %d, %v", res.StatusCode, err)
	}
	return body
}

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}
