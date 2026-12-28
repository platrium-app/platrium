package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"syscall"
	"time"

	"platrium/internal/fsops"
	"platrium/internal/infra/telemetry"
	"platrium/internal/pipelines"
)

// running is an open backend, and reports how long it takes for what it asks its storage.
type running struct {
	Backend
	kind string // such as s3
}

func (r running) time(ctx context.Context, operation string, do func(context.Context) error) error {
	start := time.Now()
	ctx, end := telemetry.Step(ctx, "storage "+operation, "storage", r.kind)
	err := do(ctx)
	end(telemetry.Outcome(err))
	telemetry.Storage.Since(ctx, start, r.kind, operation, telemetry.Outcome(err))
	return err
}

// DeleteChunks implements Backend.
func (r running) DeleteChunks(ctx context.Context, copies []fsops.ChunkCopy) error {
	return r.time(ctx, "delete", func(ctx context.Context) error { return r.Backend.DeleteChunks(ctx, copies) })
}

// ChunkSizes implements Backend.
func (r running) ChunkSizes(ctx context.Context, copies []fsops.ChunkCopy) (sizes map[fsops.ChunkCopy]int64, err error) {
	err = r.time(ctx, "sizes", func(ctx context.Context) error {
		sizes, err = r.Backend.ChunkSizes(ctx, copies)
		return err
	})
	return sizes, err
}

// FindChunks implements Backend.
func (r running) FindChunks(ctx context.Context, ids []fsops.ChunkID) (found []fsops.ChunkCopy, err error) {
	err = r.time(ctx, "find", func(ctx context.Context) error {
		found, err = r.Backend.FindChunks(ctx, ids)
		return err
	})
	return found, err
}

// Kind is the type of an open backend, for metrics.
func (m *Manager) Kind(backendID string) string {
	r, _ := m.activeBackends.Load(backendID)
	return r.kind // which is empty if there is none
}

// errWrongSize says that an upload has more or fewer bytes than were announced.
var errWrongSize = errors.New("the chunk has the wrong size")

// CommitLocalWrite stores an uploaded chunk, and reports how that went.
func (l *AttachedFSBackend) CommitLocalWrite(ctx context.Context, stagingId string, signature string, stream io.Reader) error {
	start := time.Now()
	ctx, end := telemetry.Step(ctx, "storage write", "storage", AttachedFSType)
	err := l.commit(ctx, stagingId, signature, stream)
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		err = fmt.Errorf("%w: %w", ErrFull, err)
	}
	end(telemetry.Outcome(err))
	telemetry.Storage.Since(ctx, start, AttachedFSType, "write", telemetry.Outcome(err))

	result := telemetry.Failed
	var tooBig *http.MaxBytesError
	switch {
	case err == nil:
		return nil // the event says that it arrived
	case errors.Is(err, errWrongSize), errors.As(err, &tooBig):
		result = telemetry.WrongSize
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, context.Canceled):
		result = telemetry.CutShort
	case errors.Is(err, pipelines.ErrHashMismatch):
		result = telemetry.WrongHash
	}
	telemetry.UploadChunks.Add(ctx, 1, AttachedFSType, result)
	return err
}
