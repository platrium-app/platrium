package storage

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/fsops"
	"platrium/internal/pipelines"
	"platrium/internal/secrets"
)

// Config says where an installation keeps its files at the start.
type Config struct {
	AttachedPath string `env:"STORAGE_ATTACHEDFS_PATH" envDefault:"./data" help:"The folder that a new standalone installation keeps its files in. Only the first start uses it. After that, storage is managed in the admin console."`
}

// AttachedFSConfig is the settings of one such backend.
type AttachedFSConfig struct {
	MountPath string `json:"mount_path" label:"Path" help:"The mounted disk or folder, as this server sees it. It has to exist already." example:"/mnt/platrium" role:"place"`
}

const WriteCacheDir = "writecache"

const (
	// downloadURLLifetime is how long a presigned read URL works.
	downloadURLLifetime = 15 * time.Minute
	// recordTimeout is how long an upload waits for its chunk to be recorded.
	recordTimeout = 30 * time.Second
	// keepFree is how many bytes a disk needs to have left to count as not full. Uploads that
	// have their URL already still fit.
	keepFree = 1 << 30
)

// ErrNotRecorded says that a chunk was stored, but that the server doesn't know
// about it yet. The same upload can be sent again.
var ErrNotRecorded = errors.New("the chunk could not be recorded")

// AttachedFSType is the name of this type of backend.
const AttachedFSType = "attachedfs"

// AttachedFSBackend implements StorageBackend for any OS-attached file system.
type AttachedFSBackend struct {
	store      AttachedFSStore
	backendId  string
	mountPath  string
	apiBaseURL string
	hmacSecret string
	queues     Queues
	disks      Disks
}

// Ensure the driver perfectly satisfies the core storage data contract
var _ Backend = (*AttachedFSBackend)(nil)

// AttachedFS is storage on a disk that the operating system has mounted.
type AttachedFS struct {
	Store  AttachedFSStore
	Queues Queues
	// AppURL is the public address of the engine, which serves these chunks itself.
	AppURL string
	Keys   *secrets.Keyring
	Disks  Disks
	// Clustered says that there are more servers than this one.
	Clustered bool
}

// Disks notes on every disk whose it is, so that an empty folder where a disk isn't
// mounted isn't taken for the disk.
type Disks interface {
	TagDisk(storageID, folder string) error
	CheckDisk(storageID, folder string) error
	UntagDisk(storageID, folder string) error
}

var _ Driver[AttachedFSConfig] = AttachedFS{}

// Type describes this kind of storage.
func (a AttachedFS) Type() Type { return Describe[AttachedFSConfig](a) }

// About implements Driver.
func (a AttachedFS) About() About {
	where := "on this server"
	if a.Clustered {
		where = "at the same path on every engine and worker, such as a network drive"
	}
	return About{Name: AttachedFSType, Title: "Attached FS", Description: "A disk or folder that is mounted " + where + "."}
}

// Setup implements Driver.
func (a AttachedFS) Setup() []StepOf[AttachedFSConfig] {
	return []StepOf[AttachedFSConfig]{
		{
			Step: Step{ID: "folder", Title: "Find the folder"},
			Do:   func(_ context.Context, w *Work[AttachedFSConfig]) error { return findFolder(w.Settings.MountPath) },
		},
		{
			Step: Step{
				ID: "tag", Title: "Mark it as this storage",
				Warnings: []string{"Keep the files cluster-id and storage-id in the folder. They show that the right disk is mounted."},
			},
			Do: func(_ context.Context, w *Work[AttachedFSConfig]) error {
				return a.Disks.TagDisk(w.ID, w.Settings.MountPath)
			},
		},
		{
			Step: Step{ID: "test", Title: "Write and read a test file"},
			Do:   func(_ context.Context, w *Work[AttachedFSConfig]) error { return tryFolder(w.Settings.MountPath) },
		},
	}
}

// Teardown implements Driver.
func (a AttachedFS) Teardown() Teardown[AttachedFSConfig] {
	return Teardown[AttachedFSConfig]{
		Steps: []UndoOf[AttachedFSConfig]{{
			Undo: Undo{ID: "untag", Title: "Remove the marks from the folder", Undoes: "tag"},
			Do: func(_ context.Context, on On[AttachedFSConfig]) error {
				if err := findFolder(on.Settings.MountPath); err != nil {
					return err
				}
				return a.Disks.UntagDisk(on.ID, on.Settings.MountPath)
			},
			Leaves: func(on On[AttachedFSConfig]) string {
				return "The files cluster-id and storage-id in " + on.Settings.MountPath
			},
		}},
		Stays: func(on On[AttachedFSConfig]) []string { return []string{"The folder " + on.Settings.MountPath} },
	}
}

// Open implements Driver.
func (a AttachedFS) Open(_ context.Context, on On[AttachedFSConfig]) (Backend, error) {
	if err := a.Disks.CheckDisk(on.ID, on.Settings.MountPath); err != nil {
		return nil, err
	}
	return a.Backend(on.ID, on.Settings), nil
}

// Check implements Driver.
func (a AttachedFS) Check(_ context.Context, on On[AttachedFSConfig]) error {
	if err := a.Disks.CheckDisk(on.ID, on.Settings.MountPath); err != nil {
		return err
	}
	return hasRoom(on.Settings.MountPath, keepFree)
}

// hasRoom returns ErrFull if a disk has less than this many bytes left.
func hasRoom(folder string, bytes uint64) error {
	var disk syscall.Statfs_t
	if err := syscall.Statfs(folder, &disk); err != nil {
		return fmt.Errorf("the free space of the disk can't be read: %w", err)
	}
	if uint64(disk.Bavail)*uint64(disk.Bsize) < bytes {
		return ErrFull
	}
	return nil
}

func findFolder(folder string) error {
	if !filepath.IsAbs(folder) {
		return errors.New("the path must be a full one, such as /mnt/platrium")
	}
	info, err := os.Stat(folder)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("there is no folder %s on this server. Mount the disk or create the folder, then try again", folder)
	case err != nil:
		return err
	case !info.IsDir():
		return fmt.Errorf("%s is not a folder", folder)
	}
	return nil
}

// tryFolder does what an upload does, and cleans up.
func tryFolder(folder string) error {
	path := TestPath()
	staged, final := filepath.Join(folder, WriteCacheDir, filepath.Base(path)), filepath.Join(folder, path)
	defer os.Remove(filepath.Dir(final)) // only if it is empty
	defer os.Remove(final)
	defer os.Remove(staged)
	err := errors.Join(os.MkdirAll(filepath.Dir(staged), 0o755), os.MkdirAll(filepath.Dir(final), 0o755))
	if err == nil {
		err = os.WriteFile(staged, []byte(path), 0o644)
	}
	if err != nil {
		return fmt.Errorf("the server can't write to the folder: %w", err)
	}
	if err := os.Link(staged, final); err != nil {
		return fmt.Errorf("the file system of the folder must support hard links: %w", err)
	}
	if found, err := os.ReadFile(final); err != nil || string(found) != path {
		return errors.Join(errors.New("a test file couldn't be read again"), err)
	}
	return nil
}

// Backend returns the storage in one folder.
func (a AttachedFS) Backend(id string, c AttachedFSConfig) *AttachedFSBackend {
	return &AttachedFSBackend{
		store: a.Store, queues: a.Queues, disks: a.Disks, backendId: id, mountPath: c.MountPath,
		apiBaseURL: a.AppURL, hmacSecret: a.Keys.SigningSecret(),
	}
}

// attachedFSEvent is what this backend reports in its queue.
type attachedFSEvent struct {
	Path string `json:"path"`
}

// UploadEvents implements Backend. CommitLocalWrite reports every chunk.
func (l *AttachedFSBackend) UploadEvents() UploadEvents {
	return UploadEvents{Parse: func(message []byte) ([]string, error) {
		var e attachedFSEvent
		if err := json.Unmarshal(message, &e); err != nil {
			return nil, err
		}
		if e.Path == "" {
			return nil, errors.New("it has no path")
		}
		return []string{e.Path}, nil
	}}
}

// report has something recorded that was stored, and returns once a crash can't lose
// that.
func (l *AttachedFSBackend) report(ctx context.Context, path string) error {
	message, err := json.Marshal(attachedFSEvent{path})
	if err != nil {
		return err
	}
	return l.queues.PublishAndWait(ctx, EventQueue(AttachedFSType, l.backendId), message)
}

// GenerateChunkUploadURLs registers temporary write sessions in KV and targets the local instance route with HMAC.
func (l *AttachedFSBackend) GenerateChunkUploadURLs(ctx context.Context, chunks map[fsops.ChunkID]ChunkUploadInfo) (map[fsops.ChunkID]Upload, error) {
	urls := make(map[fsops.ChunkID]Upload, len(chunks))
	for id, info := range chunks {
		stagingId := nanoid.Must()

		if err := l.store.SetUpload(ctx, stagingId, UploadSession{Hash: id.Hash, WriteID: info.WriteID, Path: info.Path, Size: info.Size}); err != nil {
			return nil, fmt.Errorf("failed to create upload session: %w", err)
		}

		sig := l.SignWriteURL(stagingId)
		urls[id] = Upload{URL: fmt.Sprintf("%s/api/attachedfs/%s/%s?sig=%s", l.apiBaseURL, l.backendId, stagingId, sig)}
	}
	return urls, nil
}

// GenerateChunkDownloadURLs implements stateless time-bound URL generation for chunks.
func (l *AttachedFSBackend) GenerateChunkDownloadURLs(ctx context.Context, copies []fsops.ChunkCopy) (map[fsops.ChunkID]DownloadURL, error) {
	urls := make(map[fsops.ChunkID]DownloadURL, len(copies))

	// TODO: Take an arg for expiry if default isn't the preferred one.
	expiresAt := time.Now().Add(downloadURLLifetime)
	expiresStr := strconv.FormatInt(expiresAt.Unix(), 10)

	for _, c := range copies {
		name := ChunkName(c)
		sig := l.SignReadURL(name, expiresStr)
		urls[c.ChunkID] = DownloadURL{
			URL:       fmt.Sprintf("%s/api/attachedfs/%s/%s?expires=%s&sig=%s", l.apiBaseURL, l.backendId, name, expiresStr, sig),
			ExpiresAt: time.Unix(expiresAt.Unix(), 0),
		}
	}
	return urls, nil
}

// commit safely streams the HTTP request body directly to disk, performing real-time cryptographic hash validation.
// It returns once the chunk is sure to be recorded: a client that is told that its
// chunk arrived commits a file that uses it, and doesn't send it again.
func (l *AttachedFSBackend) commit(ctx context.Context, stagingId string, signature string, stream io.Reader) error {
	// 0. Validate HMAC Signature
	if !l.VerifyWriteURL(stagingId, signature) {
		return fmt.Errorf("Invalid Write Signature!")
	}

	// 1. Look up what this URL may write
	upload, err := l.store.GetUpload(ctx, stagingId)
	if err != nil {
		return fmt.Errorf("invalid or expired write session: %w", err)
	}

	stagingDir := filepath.Join(l.mountPath, WriteCacheDir)
	finalPath := filepath.Join(l.mountPath, upload.Path)

	// 2. Without the disk, the bytes would end up in the empty folder where it belongs
	if err := l.disks.CheckDisk(l.backendId, l.mountPath); err != nil {
		return err
	}

	// Provision directories for the staging write cache
	if err := os.MkdirAll(stagingDir, 0755); err != nil {
		return fmt.Errorf("failed to create write cache dir: %w", err)
	}

	// 3. Create the staging file. The random suffix gives every request its own: a
	// client that sends a chunk twice at once must not overwrite bytes that the other
	// request has already checked.
	tmpFile, err := os.CreateTemp(stagingDir, stagingId+".*")
	if err != nil {
		return fmt.Errorf("failed to create tmp file: %w", err)
	}
	writeCachePath := tmpFile.Name()

	var streamSuccess bool
	defer func() {
		tmpFile.Close()
		if !streamSuccess {
			os.Remove(writeCachePath)
		}
	}()

	// 4. Build the ingestion pipeline with inline cryptographic hash verification. One byte
	// too many is enough to know that the size is wrong.
	pipeline := pipelines.NewEncodingPipeline(io.LimitReader(stream, upload.Size+1)).EnableHashVerification(upload.Hash)
	validStream, err := pipeline.Build()
	if err != nil {
		return fmt.Errorf("failed to build pipeline: %w", err)
	}

	// Temporary files are private to the user that made them; chunks are not.
	if err := tmpFile.Chmod(0644); err != nil {
		return fmt.Errorf("failed to set chunk permissions: %w", err)
	}

	// 5. Stream the verified payload directly to the staging file
	n, err := io.Copy(tmpFile, validStream)
	if err != nil {
		return fmt.Errorf("upload or verification failed: %w", err)
	}
	if n != upload.Size {
		return fmt.Errorf("%w: it has to have %d bytes", errWrongSize, upload.Size)
	}

	// Flush writes to hardware platters before closing handles
	if err := errors.Join(tmpFile.Sync(), tmpFile.Close()); err != nil {
		return fmt.Errorf("failed to write chunk: %w", err)
	}

	// 6. Ensure target sharded chunk directories exist
	if err := os.MkdirAll(filepath.Dir(finalPath), 0755); err != nil {
		return fmt.Errorf("failed to create final dir: %w", err)
	}

	// 7. Perform an exclusive finalize using a hard-link rotation.
	// Since writecache and chunks share the same volume mount, a hard link is instant and atomic.
	// If it already exists, Link fails with an 'exists' error, letting us drop the duplicate safely.
	err = os.Link(writeCachePath, finalPath)
	if err != nil {
		if os.IsExist(err) {
			// The same upload was sent twice and the other request finished first.
			os.Remove(writeCachePath)
		} else {
			return fmt.Errorf("failed to link finalized chunk: %w", err)
		}
	} else {
		// Link succeeded; clean up the original staging cache pointer file
		os.Remove(writeCachePath)
	}

	streamSuccess = true

	// 8. Report the chunk, and wait until a crash can't lose that
	recordCtx, cancel := context.WithTimeout(ctx, recordTimeout)
	defer cancel()
	if err := l.report(recordCtx, upload.Path); err != nil {
		return fmt.Errorf("%w: %w", ErrNotRecorded, err)
	}

	// 9. The upload session comes last, so that the URL works again after any failure.
	// One that is left behind expires.
	if err := l.store.DeleteUpload(ctx, stagingId); err != nil {
		log.Printf("storage: could not delete an upload session: %v", err)
	}
	return nil
}

// SignWriteURL generates a HMAC signature for a stagingId bound to this backend instance.
func (l *AttachedFSBackend) SignWriteURL(stagingId string) string {
	h := hmac.New(sha256.New, []byte(l.hmacSecret))
	h.Write([]byte(l.backendId + ":" + stagingId))
	return hex.EncodeToString(h.Sum(nil))
}

// VerifyWriteURL checks if a provided signature matches the stagingId bound to this backend instance.
func (l *AttachedFSBackend) VerifyWriteURL(stagingId string, signature string) bool {
	expected := l.SignWriteURL(stagingId)
	return hmac.Equal([]byte(expected), []byte(signature))
}

// SignReadURL generates a stateless time-bound HMAC signature for reading the chunk stored under name.
func (l *AttachedFSBackend) SignReadURL(name string, expiresStr string) string {
	h := hmac.New(sha256.New, []byte(l.hmacSecret))
	h.Write([]byte(l.backendId + ":" + name + ":" + expiresStr))
	return hex.EncodeToString(h.Sum(nil))
}

// VerifyReadURL checks if the provided signature matches the chunk's name and expiry.
func (l *AttachedFSBackend) VerifyReadURL(name string, expiresStr string, signature string) bool {
	expected := l.SignReadURL(name, expiresStr)
	return hmac.Equal([]byte(expected), []byte(signature))
}

func (l *AttachedFSBackend) chunkPath(c fsops.ChunkCopy) string {
	return filepath.Join(l.mountPath, ChunkPath(c))
}

// GetChunkReader opens the chunk stored under name and returns a stream that supports seeking.
// Only names that ChunkName makes are accepted, so a name can't lead out of the mount.
// The caller is responsible for closing the stream.
func (l *AttachedFSBackend) GetChunkReader(name string) (io.ReadSeekCloser, error) {
	c, ok := ParseChunkName(name)
	if !ok {
		return nil, fmt.Errorf("%q is not a chunk name", name)
	}
	return os.Open(l.chunkPath(c))
}

// DeleteChunks implements Backend.
func (l *AttachedFSBackend) DeleteChunks(ctx context.Context, copies []fsops.ChunkCopy) error {
	var failed []error
	for _, c := range copies {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failed, err)...)
		}
		if err := os.Remove(l.chunkPath(c)); err != nil && !errors.Is(err, os.ErrNotExist) {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

// ChunkSizes implements Backend.
func (l *AttachedFSBackend) ChunkSizes(ctx context.Context, copies []fsops.ChunkCopy) (map[fsops.ChunkCopy]int64, error) {
	sizes := make(map[fsops.ChunkCopy]int64, len(copies))
	for _, c := range copies {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, err := os.Stat(l.chunkPath(c))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		sizes[c] = info.Size()
	}
	return sizes, nil
}

// FindChunks implements Backend.
func (l *AttachedFSBackend) FindChunks(ctx context.Context, ids []fsops.ChunkID) ([]fsops.ChunkCopy, error) {
	if err := l.disks.CheckDisk(l.backendId, l.mountPath); err != nil {
		return nil, err // nothing would be found where the disk isn't mounted
	}
	var out []fsops.ChunkCopy
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		prefix := chunkPathPrefix(id)
		entries, err := os.ReadDir(filepath.Join(l.mountPath, filepath.Dir(prefix)))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		for _, e := range entries {
			if p := path.Join(path.Dir(prefix), e.Name()); strings.HasPrefix(p, prefix) {
				if c, ok := ParseChunkPath(l.backendId, p); ok {
					out = append(out, c)
				}
			}
		}
	}
	return out, nil
}
