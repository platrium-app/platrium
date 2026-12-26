package storage

import (
	"context"
	"errors"
	"fmt"

	"platrium/internal/apperr"
	"platrium/internal/infra/queue"
)

// EventsGroup is the Job Group that reads what backends report.
const EventsGroup = "storage_events"

// StorageEventArgs says that something was stored in a backend. The job records it
// if it is a chunk, which is what makes that usable. It is in the jobs package.
type StorageEventArgs struct {
	Backend string `json:"backend" help:"The ID of the storage backend."`
	Path    string `json:"path" help:"Where the object is in that backend."`
}

func (StorageEventArgs) JobName() string { return "storage_events" }

// UploadEvents says how the server learns what arrived in a backend: from messages in
// a queue. Without a Driver that is a queue of ours, which the backend publishes to
// itself. Otherwise the storage has its own.
type UploadEvents struct {
	// Driver is the kind of queue, as in queue.Drivers, and Attributes what it needs to
	// find this one.
	Driver     string
	Attributes queue.Attributes
	// Parse returns the paths of the objects that a message says were stored. A
	// message about something else has none.
	Parse func(message []byte) (paths []string, err error)
}

// Queues is where backends have their queues. It is a queue.Controller.
type Queues interface {
	Register(ctx context.Context, r queue.Registration) error
	PublishAndWait(ctx context.Context, r queue.Registration, body []byte) error
}

// EventQueue is the queue with the events of a backend.
func EventQueue(backendType, backendID string, e UploadEvents) queue.Registration {
	return queue.Registration{
		Owner: queue.Owner{Kind: backendType, ID: backendID}, Purpose: "storage_events",
		External: e.Driver != "", Driver: e.Driver, Attributes: e.Attributes,
		JobGroup: EventsGroup,
	}
}

// registerEvents has the worker read what a backend reports.
func (m *Manager) registerEvents(ctx context.Context, backendType, backendID string, e UploadEvents) error {
	if e.Parse == nil {
		return errors.New("it doesn't say how to read them")
	}
	return m.queues.Register(ctx, EventQueue(backendType, backendID, e))
}

// ReadStorageEvent turns what a backend reported into args for the job. The backend
// is the owner of the queue, whatever the message says.
func (m *Manager) ReadStorageEvent(_ context.Context, owner queue.Owner, message []byte) ([]StorageEventArgs, error) {
	backend, ok := m.activeBackends.Load(owner.ID)
	if !ok {
		// Maybe this process hasn't started it yet.
		return nil, fmt.Errorf("storage backend %q is not active", owner.ID)
	}
	paths, err := backend.UploadEvents().Parse(message)
	if err != nil {
		return nil, fmt.Errorf("%w: an event of storage backend %q: %w", apperr.ErrInvalid, owner.ID, err)
	}
	out := make([]StorageEventArgs, len(paths))
	for i, p := range paths {
		out[i] = StorageEventArgs{Backend: owner.ID, Path: p}
	}
	return out, nil
}
