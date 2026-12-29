package jobs

import (
	"context"
	"errors"
	"fmt"
	"io"

	"platrium/internal/fsops"
	"platrium/internal/infra/storage"
	"platrium/internal/thumbnail"
)

type MakeThumbnailArgs struct {
	VersionID string `json:"version_id" help:"The version of a file to make a thumbnail of."`
}

func (MakeThumbnailArgs) JobName() string { return "make_thumbnail" }

// MakeThumbnail makes the thumbnail of a version, and stores it with the chunks of the file.
type MakeThumbnail struct {
	FSOps   *fsops.FSOps
	Storage *storage.Manager
}

func (*MakeThumbnail) Description() string {
	return "Makes the thumbnail of a file after it was uploaded."
}

func (j *MakeThumbnail) Run(ctx context.Context, args MakeThumbnailArgs) (result string, err error) {
	v, err := j.FSOps.StartThumbnail(ctx, args.VersionID)
	if err != nil || v == nil {
		return "", err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, j.FSOps.RetryThumbnail(context.WithoutCancel(ctx), v.ID))
		}
	}()
	ref, err := fsops.ParseManifestRef(v.Manifest)
	if err != nil {
		return "", err
	}
	file := &chunkReader{size: v.Size, index: -1, read: func(i int) ([]byte, error) {
		ids, err := j.FSOps.Chunks(ctx, ref, i, 1)
		if err != nil {
			return nil, err
		}
		return j.Storage.ReadChunk(ctx, ids[0])
	}}
	picture, err := thumbnail.Make(ctx, v.MimeType, file, v.Size)
	if errors.Is(err, thumbnail.ErrImpossible) || errors.Is(err, storage.ErrUnreadable) {
		return fmt.Sprintf("Version %s has none: %v.", v.ID, err), nil
	}
	if err != nil {
		return "", fmt.Errorf("version %s: %w", v.ID, err)
	}
	hash, err := j.Storage.StoreChunk(ctx, ref.Owner(), picture)
	if err != nil {
		return "", fmt.Errorf("failed to store the thumbnail of version %s: %w", v.ID, err)
	}
	return "", j.FSOps.SetThumbnail(ctx, v, hash)
}

// chunkReader reads a file from its chunks, and keeps the last one.
type chunkReader struct {
	read     func(index int) ([]byte, error)
	size, at int64
	index    int
	chunk    []byte
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if r.at >= r.size {
		return 0, io.EOF
	}
	if i := int(r.at / fsops.ChunkSize); i != r.index {
		chunk, err := r.read(i)
		if err != nil {
			return 0, err
		}
		if want := fsops.ChunkLen(r.size, int64(i) == (r.size-1)/fsops.ChunkSize); int64(len(chunk)) != want {
			return 0, fmt.Errorf("%w: chunk %d has %d bytes and not %d", storage.ErrUnreadable, i, len(chunk), want)
		}
		r.chunk, r.index = chunk, i
	}
	n := copy(p, r.chunk[r.at%fsops.ChunkSize:])
	r.at += int64(n)
	return n, nil
}

func (r *chunkReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += r.at
	case io.SeekEnd:
		offset += r.size
	}
	if offset < 0 {
		return 0, errors.New("there is nothing before the start of a file")
	}
	r.at = offset
	return offset, nil
}
