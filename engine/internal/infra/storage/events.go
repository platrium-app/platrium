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

const eventsPurpose = "storage_events"

// StorageEventArgs says that something was stored in a backend. The job records it
// if it is a chunk, which is what makes that usable. It is in the jobs package.
type StorageEventArgs struct {
	Backend string `json:"backend" help:"The ID of the storage backend."`
	Path    string `json:"path" help:"Where the object is in that backend."`
}

func (StorageEventArgs) JobName() string { return "storage_events" }

// UploadEvents says how the server learns what arrived in a backend: from messages in
// a queue. That is one of our own queues, which the backend publishes to itself, unless
// the messages come from Elsewhere.
type UploadEvents struct {
	// Elsewhere says that the storage sends the messages. The setup registered the queue,
	// and from then on the two have nothing to do with each other: the queue may have
	// got other keys, for example. So opening the backend doesn't touch it.
	Elsewhere bool
	// Parse returns the paths of the objects that a message says were stored. A
	// message about something else has none.
	Parse func(message []byte) (paths []string, err error)
}

// Queues is where backends have their queues. It is a queue.Controller.
type Queues interface {
	Register(ctx context.Context, r queue.Registration) error
	Find(ctx context.Context, owner queue.Owner, purpose string) (r queue.Registered, ok bool, err error)
	Check(ctx context.Context, r queue.Registration) error
	Delete(ctx context.Context, owner queue.Owner, purpose string) error
	Unregister(ctx context.Context, owner queue.Owner, purpose string) error
	Publish(ctx context.Context, r queue.Registration, body []byte) error
	PublishAndWait(ctx context.Context, r queue.Registration, body []byte) error
}

// EventQueue is the queue with the events of a backend that publishes them itself.
func EventQueue(backendType, backendID string) queue.Registration {
	return queue.Registration{Owner: queue.Owner{Kind: backendType, ID: backendID}, Purpose: eventsPurpose, JobGroup: EventsGroup}
}

// ReportTest passes on that a test object arrived. It says false if the path is no such
// object.
func (m *Manager) ReportTest(ctx context.Context, e StorageEventArgs) (bool, error) {
	if !isTestPath(e.Path) || m.TestArrived == nil {
		return false, nil
	}
	return true, m.TestArrived(ctx, e.Backend, e.Path)
}

// registerEvents has the worker read what a backend reports.
func (m *Manager) registerEvents(ctx context.Context, backendType, backendID string, e UploadEvents) error {
	if e.Parse == nil {
		return errors.New("it doesn't say how to read them")
	}
	if e.Elsewhere {
		return nil
	}
	return m.queues.Register(ctx, EventQueue(backendType, backendID))
}

// ReadStorageEvent turns what a backend reported into args for the job. The backend
// is the owner of the queue, whatever the message says.
func (m *Manager) ReadStorageEvent(ctx context.Context, owner queue.Owner, message []byte) ([]StorageEventArgs, error) {
	backend, err := m.backend(ctx, owner.ID)
	if err != nil {
		return nil, err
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
