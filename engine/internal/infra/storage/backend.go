package storage

import (
	"context"
	"path"
	"regexp"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/fsops"
)

// ObjectType defines the root classification for storage paths.
type ObjectType string

const (
	ObjectTypeChunk ObjectType = "chunk"
	// ObjectTypeTest is what a backend is tried out with while it is set up.
	ObjectTypeTest ObjectType = "test"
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

// GetShardedPath is where an object lives in a backend. Two levels of folders,
// from the start of its name, keep any one of them small: there are 65,536 in all. The
// layout is the same in every backend.
func GetShardedPath(objectType ObjectType, name string) string {
	return path.Join(string(objectType), name[0:2], name[2:4], name)
}

// chunkPathPrefix is what the paths of all copies of a chunk start with.
func chunkPathPrefix(hash string) string { return GetShardedPath(ObjectTypeChunk, hash+".") }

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

// TestPath is where a new test object goes. Storage has to report it like any other.
func TestPath() string { return path.Join(string(ObjectTypeTest), nanoid.Must()) }

// isTestPath says whether TestPath made this path.
func isTestPath(p string) bool { return path.Dir(p) == string(ObjectTypeTest) }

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
	// Size is exactly how many bytes the chunk has. The storage must refuse any other
	// number of them, also if they match the hash.
	Size int64
}

// Upload is where to send the bytes of a chunk, with an HTTP PUT.
type Upload struct {
	URL string
	// Headers have to be sent exactly like this, in addition to what a client sends anyway.
	Headers map[string]string
}

// Backend represents a specific storage mechanism (AttachedFS, S3, Ceph, etc.).
type Backend interface {
	// GenerateChunkUploadURLs takes chunk metadata to build presigned write targets.
	GenerateChunkUploadURLs(ctx context.Context, chunks map[string]ChunkUploadInfo) (map[string]Upload, error)

	// GenerateChunkDownloadURLs builds direct-to-client presigned read targets to bypass the double download tax.
	// They are returned by chunk hash.
	GenerateChunkDownloadURLs(ctx context.Context, copies []fsops.ChunkCopy) (map[string]DownloadURL, error)

	// DeleteChunks deletes copies of chunks. One that isn't there is not an error.
	DeleteChunks(ctx context.Context, copies []fsops.ChunkCopy) error

	// ChunkSizes returns how many bytes each copy takes up. One that isn't there is
	// left out.
	ChunkSizes(ctx context.Context, copies []fsops.ChunkCopy) (map[fsops.ChunkCopy]int64, error)

	// FindChunks returns the copies that it has of chunks, by their hashes. It is for the
	// few whose event got lost: nobody else knows the WriteID in the name of an object.
	FindChunks(ctx context.Context, hashes []string) ([]fsops.ChunkCopy, error)

	// UploadEvents says how the server learns which objects arrived, so that it can
	// make their chunks VALIDATED.
	//
	// Storage must refuse bytes that don't match the hash in the object's name, so an
	// object that arrived is known to be right. It may be reported more than once.
	UploadEvents() UploadEvents
}
