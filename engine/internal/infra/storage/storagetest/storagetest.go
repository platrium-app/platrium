// Package storagetest checks that a storage backend does what the rest of the
// server relies on. Every kind of backend runs it in its tests.
package storagetest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/fsops"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
	"platrium/internal/worker"
)

const patience = 20 * time.Second

// Run tests a kind of backend. open returns a new and empty one, whose ID is
// backendID and whose URLs can be reached. One whose bytes go through the engine
// makes its requests to jobs. One that reports to a queue returns what has the queue.
func Run(t *testing.T, backendID string, open func(t *testing.T, jobs storage.JobRequester) (storage.Backend, queue.Broker)) {
	start := func(t *testing.T) *rig {
		r := &rig{id: backendID, requests: make(chan request, 10)}
		var queues queue.Broker
		r.b, queues = open(t, r)
		r.events = r.b.UploadEvents()
		// The Manager checks the rest when it starts a backend.
		if !r.events.ThroughEngine {
			r.queue = queues.Queue(r.events.Address)
		}
		return r
	}

	t.Run("a chunk arrives, is read and is deleted", func(t *testing.T) {
		r := start(t)
		data := randomBytes(t, 100_000)
		c, url := r.presign(t, data)
		put := r.put(url, data)
		r.arrival(t, c).done(nil)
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
			r.arrival(t, c).done(nil)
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
		if a := r.next(t, 100*time.Millisecond); a != nil {
			t.Errorf("an arrival was reported: %q", a.paths)
		}
	})

	// Whoever got the first report crashed.
	t.Run("an arrival is reported until it is recorded", func(t *testing.T) {
		r := start(t)
		data := randomBytes(t, 1000)
		c, url := r.presign(t, data)
		put := r.put(url, data)
		r.arrival(t, c).done(errors.New("it could not be recorded"))
		if r.events.ThroughEngine {
			// Nothing else would report it, so the client has to know.
			if code := <-put; code/100 == 2 {
				t.Errorf("the upload was answered with %d, but its chunk isn't recorded", code)
			}
			put = r.put(url, data)
		}
		r.arrival(t, c).done(nil)
		if code := <-put; code/100 != 2 {
			t.Errorf("the upload was answered with %d", code)
		}
	})
}

type rig struct {
	id     string
	b      storage.Backend
	events storage.UploadEvents
	// Arrivals come from one of these.
	requests chan request
	queue    queue.Queue
}

type request struct {
	args  worker.Args
	ended chan error
}

// RequestAndWait implements storage.JobRequester.
func (r *rig) RequestAndWait(ctx context.Context, args worker.Args) error {
	req := request{args, make(chan error, 1)}
	r.requests <- req
	select {
	case err := <-req.ended:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// arrival is a report of what was stored. done says whether it could be recorded.
type arrival struct {
	paths []string
	done  func(error)
}

// next returns the next report, or nil if there is none for a while.
func (r *rig) next(t *testing.T, wait time.Duration) *arrival {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	if r.events.ThroughEngine {
		select {
		case req := <-r.requests:
			args, ok := req.args.(storage.ConfirmChunksArgs)
			if !ok || args.Backend != r.id {
				t.Fatalf("%+v was requested", req.args)
			}
			return &arrival{[]string{args.Path}, func(err error) { req.ended <- err }}
		case <-ctx.Done():
			return nil
		}
	}
	msgs, err := r.queue.Receive(ctx, 1, time.Minute)
	if err != nil {
		return nil
	}
	paths, err := r.events.Parse(msgs[0].Body)
	if err != nil {
		t.Fatal(err)
	}
	return &arrival{paths, func(failed error) {
		if failed != nil {
			err = r.queue.Hide(t.Context(), msgs, 0)
		} else {
			err = r.queue.Done(t.Context(), msgs)
		}
		if err != nil {
			t.Error(err)
		}
	}}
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
func (r *rig) arrival(t *testing.T, c fsops.ChunkCopy) *arrival {
	t.Helper()
	a := r.next(t, patience)
	if a == nil {
		t.Fatal("no arrival was reported")
	}
	if len(a.paths) != 1 {
		t.Fatalf("paths %q", a.paths)
	}
	if got, ok := storage.ParseChunkPath(r.id, a.paths[0]); !ok || got != c {
		t.Errorf("%q was reported, want %+v", a.paths[0], c)
	}
	return a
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
