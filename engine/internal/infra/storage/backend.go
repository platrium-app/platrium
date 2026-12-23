package storage

import (
	"context"
	"encoding/json"
	"path"
	"regexp"
	"time"

	"platrium/internal/fsops"
	"platrium/internal/infra/queue"
)

// ObjectType defines the root classification for storage paths.
type ObjectType string

const (
	ObjectTypeChunk ObjectType = "chunk"
	// Future Object Type could have a combined category for Video Thumbnail, Profile Picture, etc.
	// that are stored as full files without CAS chunks.
)

// ChunkName is what a copy of a chunk is called in storage: its hash, so anyone
// can check its bytes, and the ID of the upload that wrote it, so no other upload
// writes the same object.
func ChunkName(c fsops.ChunkCopy) string { return c.Hash + "." + c.WriteID }

var chunkName = regexp.MustCompile(`^([0-9a-f]{64})\.([A-Za-z0-9_-]+)$`)

// ParseChunkName splits a name into the hash and the write ID. ok is false for
// anything that ChunkName would not have made, which makes a parsed name safe to
// use in a path.
func ParseChunkName(name string) (hash, writeID string, ok bool) {
	m := chunkName.FindStringSubmatch(name)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// GetShardedPath is where an object lives in a backend. Three levels of folders,
// from the start of its name, keep any one of them small. The layout is the same
// in every backend.
func GetShardedPath(objectType ObjectType, name string) string {
	return path.Join(string(objectType), name[0:2], name[2:4], name[4:6], name)
}

// ParseChunkPath returns which copy is stored at a path that a backend reported. ok
// is false if it isn't one of our chunks.
func ParseChunkPath(backendID, p string) (c fsops.ChunkCopy, ok bool) {
	name := path.Base(p)
	hash, writeID, ok := ParseChunkName(name)
	if !ok || p != GetShardedPath(ObjectTypeChunk, name) {
		return fsops.ChunkCopy{}, false
	}
	return fsops.ChunkCopy{Hash: hash, WriteID: writeID, BackendID: backendID}, true
}

// DownloadURL is a presigned read target and the moment it stops working. A
// client may keep and reuse the URL until then, which is what lets it read many
// small ranges of a chunk without asking the server each time.
type DownloadURL struct {
	URL       string
	ExpiresAt time.Time
}

// ChunkUploadInfo contains metadata required by backends to generate precise upload URLs.
type ChunkUploadInfo struct {
	// WriteID is the ID of this upload. The backend reports it back in the ChunkCopy.
	WriteID string
	// Path is where the object must end up.
	Path string
}

// BackendFactory is a factory function that enables registering a new backend type with StorageManager.
type BackendFactory func(ctx context.Context, backendId string, config json.RawMessage) (Backend, error)

type BackendConfig struct {
	Type   string          `json:"type"`   // "s3", "attached_fs"
	Config json.RawMessage `json:"config"` // Custom backend properties
}

// Backend represents a specific storage mechanism (AttachedFS, S3, Ceph, etc.).
type Backend interface {
	// GenerateChunkUploadURLs takes chunk metadata to build presigned write targets.
	GenerateChunkUploadURLs(ctx context.Context, chunks map[string]ChunkUploadInfo) (map[string]string, error)

	// GenerateChunkDownloadURLs builds direct-to-client presigned read targets to bypass the double download tax.
	// They are returned by chunk hash.
	GenerateChunkDownloadURLs(ctx context.Context, copies []fsops.ChunkCopy) (map[string]DownloadURL, error)

	// DeleteChunks deletes copies of chunks. One that isn't there is not an error.
	DeleteChunks(ctx context.Context, copies []fsops.ChunkCopy) error

	// ChunkSizes returns how many bytes each copy takes up. One that isn't there is
	// left out.
	ChunkSizes(ctx context.Context, copies []fsops.ChunkCopy) (map[fsops.ChunkCopy]int64, error)

	// OpenUploadEvents connects to where this storage says which objects arrived. Only
	// the worker calls it, and makes their chunks VALIDATED.
	//
	// Storage must refuse bytes that don't match the hash in the object's name, so an
	// object that arrived is known to be right. It may be reported more than once.
	OpenUploadEvents(ctx context.Context) (UploadEvents, error)
}

// UploadEvents is how a backend reports what arrived. A backend has no loop of its
// own: the worker reads the messages, retries, and says when they are done.
type UploadEvents struct {
	Source queue.Source
	// Parse returns the paths of the objects that a message says were stored.
	Parse func(message []byte) (paths []string, err error)
}
