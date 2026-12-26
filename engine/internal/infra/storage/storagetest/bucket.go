package storagetest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"platrium/internal/fsops"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
)

// EventQueues is a kind of queue that only the storage writes to. Nobody can make
// one through it, as is usual for the queue of somebody else.
type EventQueues struct{ queues *queue.Memory }

// NewEventQueues returns a driver for the events of a Bucket.
func NewEventQueues() EventQueues { return EventQueues{queue.NewMemory()} }

func (EventQueues) Shareable() bool                              { return true }
func (EventQueues) Check() []string                              { return nil }
func (e EventQueues) Open(context.Context) (queue.Broker, error) { return e, nil }

// Queue implements queue.Broker.
func (e EventQueues) Queue(name string) queue.Queue { return readOnly{e.queues.Queue(name)} }

// External implements queue.Broker. A queue is found by its "url".
func (e EventQueues) External(a queue.Attributes) (queue.Queue, error) {
	if a["url"] == "" || len(a) != 1 {
		return nil, errors.New("it needs a url and nothing else")
	}
	return e.Queue(a["url"]), nil
}

type readOnly struct{ queue.Queue }

var errReadOnly = errors.New("only the storage may do that")

func (readOnly) Create(context.Context) (queue.Attributes, error) { return nil, errReadOnly }
func (readOnly) Publish(context.Context, []byte) error            { return errReadOnly }
func (readOnly) PublishAndWait(context.Context, []byte) error     { return errReadOnly }

// Bucket is storage that clients reach without the engine. It reports what arrived
// in a queue, in a format of its own.
type Bucket struct {
	id       string
	url      string
	events   queue.Queue // as the server sees it, and as the bucket does
	arrivals queue.Queue

	mu      sync.Mutex
	objects map[string][]byte
}

var _ storage.Backend = (*Bucket)(nil)

// NewBucket returns an empty bucket that works until the test ends.
func NewBucket(t *testing.T, id string, queues EventQueues) *Bucket {
	b := &Bucket{id: id, objects: map[string][]byte{}}
	srv := httptest.NewServer(b)
	t.Cleanup(srv.Close)
	b.url = srv.URL + "/"
	b.events = queues.Queue(b.queueURL())
	b.arrivals = queues.queues.Queue(b.queueURL())
	return b
}

func (b *Bucket) queueURL() string { return "https://queues.test/" + b.id }

// EventQueue is what the setup of such a bucket registers.
func (b *Bucket) EventQueue() queue.Registration {
	r := storage.EventQueue("bucket", b.id)
	r.External, r.Driver, r.Attributes = true, "bucket", queue.Attributes{"url": b.queueURL()}
	return r
}

// Events is the queue itself.
func (b *Bucket) Events() queue.Queue { return b.events }

// bucketEvent has the same shape as those of S3.
type bucketEvent struct {
	Records []bucketRecord
}

type bucketRecord struct {
	EventName string `json:"eventName"`
	S3        struct {
		Object struct {
			Key string `json:"key"`
		} `json:"object"`
	} `json:"s3"`
}

// UploadEvents implements storage.Backend.
func (b *Bucket) UploadEvents() storage.UploadEvents {
	return storage.UploadEvents{Elsewhere: true, Parse: func(message []byte) ([]string, error) {
		var e bucketEvent
		if err := json.Unmarshal(message, &e); err != nil {
			return nil, err
		}
		var paths []string
		for _, r := range e.Records {
			if strings.HasPrefix(r.EventName, "ObjectCreated:") {
				paths = append(paths, r.S3.Object.Key)
			}
		}
		return paths, nil
	}}
}

// Report says that these objects arrived, whether or not that is true.
func (b *Bucket) Report(keys ...string) error {
	var e bucketEvent
	for _, k := range keys {
		r := bucketRecord{EventName: "ObjectCreated:Put"}
		r.S3.Object.Key = k
		e.Records = append(e.Records, r)
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return b.Send(raw)
}

// Send puts any message in the queue.
func (b *Bucket) Send(message []byte) error { return b.arrivals.Publish(context.Background(), message) }

func (b *Bucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Path, "/")
	if r.Method == http.MethodGet {
		b.mu.Lock()
		data, ok := b.objects[key]
		b.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, key, time.Time{}, strings.NewReader(string(data)))
		return
	}
	data, err := io.ReadAll(r.Body)
	sum := sha256.Sum256(data)
	if err != nil || hex.EncodeToString(sum[:]) != r.Header.Get("X-Hash") || r.URL.Query().Get("size") != strconv.Itoa(len(data)) {
		http.Error(w, "the bytes don't match", http.StatusBadRequest)
		return
	}
	b.mu.Lock()
	b.objects[key] = data
	b.mu.Unlock()
	if err := b.Report(key); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// GenerateChunkUploadURLs implements storage.Backend.
func (b *Bucket) GenerateChunkUploadURLs(_ context.Context, chunks map[string]storage.ChunkUploadInfo) (map[string]storage.Upload, error) {
	out := make(map[string]storage.Upload, len(chunks))
	for hash, info := range chunks {
		out[hash] = storage.Upload{URL: fmt.Sprintf("%s%s?size=%d", b.url, info.Path, info.Size), Headers: map[string]string{"x-hash": hash}}
	}
	return out, nil
}

// GenerateChunkDownloadURLs implements storage.Backend.
func (b *Bucket) GenerateChunkDownloadURLs(_ context.Context, copies []fsops.ChunkCopy) (map[string]storage.DownloadURL, error) {
	out := make(map[string]storage.DownloadURL, len(copies))
	for _, c := range copies {
		out[c.Hash] = storage.DownloadURL{URL: b.url + key(c), ExpiresAt: time.Now().Add(time.Hour)}
	}
	return out, nil
}

// DeleteChunks implements storage.Backend.
func (b *Bucket) DeleteChunks(_ context.Context, copies []fsops.ChunkCopy) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range copies {
		delete(b.objects, key(c))
	}
	return nil
}

// ChunkSizes implements storage.Backend.
func (b *Bucket) ChunkSizes(_ context.Context, copies []fsops.ChunkCopy) (map[fsops.ChunkCopy]int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[fsops.ChunkCopy]int64{}
	for _, c := range copies {
		if data, ok := b.objects[key(c)]; ok {
			out[c] = int64(len(data))
		}
	}
	return out, nil
}

// FindChunks implements storage.Backend.
func (b *Bucket) FindChunks(_ context.Context, hashes []string) ([]fsops.ChunkCopy, error) {
	var out []fsops.ChunkCopy
	for _, k := range b.Keys() {
		if c, ok := storage.ParseChunkPath(b.id, k); ok && slices.Contains(hashes, c.Hash) {
			out = append(out, c)
		}
	}
	return out, nil
}

// Keys returns the paths of everything in the bucket.
func (b *Bucket) Keys() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Sorted(maps.Keys(b.objects))
}

func key(c fsops.ChunkCopy) string {
	return storage.GetShardedPath(storage.ObjectTypeChunk, storage.ChunkName(c))
}
