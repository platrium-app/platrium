package storage

import (
	"context"
	"errors"
	"fmt"

	"platrium/internal/apperr"
	"platrium/internal/infra/queue"
	"platrium/internal/worker"
)

// EventFormat is what the queues are registered with in which backends report what
// arrived. ReadUploadEvent reads their messages.
const EventFormat = "storage_events"

// ConfirmChunksArgs asks for a chunk that arrived in storage to be recorded, which
// is what makes it usable. The job is in the jobs package.
type ConfirmChunksArgs struct {
	Backend string `json:"backend" help:"The ID of the storage backend that has the chunk."`
	Path    string `json:"path" help:"Where the chunk is in that backend."`
}

func (ConfirmChunksArgs) JobName() string { return "confirm_chunks" }

// UploadEvents says how the server learns what arrived in a backend. It is one of
// two ways:
//   - The bytes go through the engine, which requests ConfirmChunksArgs itself and
//     answers the upload once that can't be lost.
//   - The storage reports it in a queue of its own, at Address.
type UploadEvents struct {
	ThroughEngine bool

	// Driver is the kind of queue, as in queue.Drivers.
	Driver  string
	Address string
	// Parse returns the paths of the objects that a message says were stored. A
	// message about something else has none.
	Parse func(message []byte) (paths []string, err error)
}

func (e UploadEvents) check() error {
	reports := e.Driver != "" && e.Address != "" && e.Parse != nil
	if e.ThroughEngine == reports {
		return errors.New("it doesn't say how the server learns what was uploaded")
	}
	return nil
}

// Queues is where a Manager registers the queues of its backends.
type Queues interface {
	Register(ctx context.Context, r queue.Registration) error
}

// JobRequester starts background jobs. It is a worker.JobController.
type JobRequester interface {
	RequestAndWait(ctx context.Context, args worker.Args) error
}

// registerEvents has the worker read what a backend reports, if it does.
func (m *Manager) registerEvents(ctx context.Context, backendID string, e UploadEvents) error {
	if err := e.check(); err != nil || e.ThroughEngine {
		return err
	}
	return m.queues.Register(ctx, queue.Registration{
		Name: "storage_events_" + backendID, Driver: e.Driver, Address: e.Address,
		Job: ConfirmChunksArgs{}.JobName(), Format: EventFormat, SourceID: backendID,
	})
}

// ReadUploadEvent turns what a backend reported into requests for the chunks to be
// recorded. The backend is the one the queue was registered for, whatever the
// message says.
func (m *Manager) ReadUploadEvent(_ context.Context, backendID string, message []byte) ([]ConfirmChunksArgs, error) {
	backend, ok := m.activeBackends.Load(backendID)
	if !ok {
		// Maybe this process hasn't started it yet.
		return nil, fmt.Errorf("storage backend %q is not active", backendID)
	}
	parse := backend.UploadEvents().Parse
	if parse == nil {
		return nil, fmt.Errorf("storage backend %q has no events", backendID)
	}
	paths, err := parse(message)
	if err != nil {
		return nil, fmt.Errorf("%w: an event of storage backend %q: %w", apperr.ErrInvalid, backendID, err)
	}
	out := make([]ConfirmChunksArgs, len(paths))
	for i, p := range paths {
		out[i] = ConfirmChunksArgs{Backend: backendID, Path: p}
	}
	return out, nil
}
