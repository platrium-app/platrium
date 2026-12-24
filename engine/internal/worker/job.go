package worker

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"platrium/internal/infra/queue"
)

// Args is what a run of a job is given. It also says which job that is, so
// whoever wants to start a job needs only its args, and not the code that does the
// work with everything that code imports.
//
// Args are a struct of strings, numbers, booleans and raw JSON that is stored as JSON. Its
// fields have a json tag for their name and a help tag, which is all the jobs page
// needs to ask for them. They hold IDs, never the text of a message or the name of
// a file.
type Args interface {
	// JobName is the name of the job, the same for all of its args. It is stored
	// and names a queue: lowercase letters, digits and underscores.
	JobName() string
}

// CheckedArgs are Args that can be wrong in ways their types don't show. Check is
// called whenever they are read, and what it refuses never reaches the job.
type CheckedArgs interface {
	Args
	Check() error
}

// Job is what every job is. Each has a file of its own in the jobs package, named
// after the job. The fields of a Job are what it works with, such as the database,
// and its args say what to do.
type Job[A Args] interface {
	// Description says what the job does, for administrators.
	Description() string
	// Run does the work, and returns what it did in a sentence or two, or nothing if
	// that isn't worth telling. After an error, a request is tried again later. It must be safe to stop halfway, to run again, and to run
	// twice at once. It should return soon after ctx is done.
	Run(ctx context.Context, args A) (result string, err error)
}

// BatchJob is a Job that is faster when it does several runs together.
type BatchJob[A Args] interface {
	Job[A]
	// RunBatch does what Run would do for each of these. They succeed or fail
	// together, so after an error all of them are done again.
	RunBatch(ctx context.Context, args []A) error
}

// Handler is a job with everything the worker has to know about it.
type Handler struct {
	name, description string

	args reflect.Type
	// parse reads args from JSON and refuses those that don't fit the job.
	parse    func([]byte) (Args, error)
	run      func(context.Context, Args) (string, error)
	runBatch func(context.Context, []Args) error // nil if the job isn't a BatchJob

	timed   bool
	every   time.Duration
	planned Args // what a planned run is given

	limit, batch int
	// from reads messages that weren't made by a request. It is nil if the messages
	// are the args.
	from *format
}

type format struct {
	args reflect.Type
	read func(ctx context.Context, owner queue.Owner, message []byte) ([]Args, error)
}

// Option says when and how a job runs.
type Option func(*Handler)

// Handle registers a job. It runs whenever it is requested, once for each request,
// and requests wait in a queue of its own. With Every it runs at set times too.
func Handle[A Args](job Job[A], options ...Option) Handler {
	var none A
	h := Handler{
		name: none.JobName(), description: job.Description(),
		args: reflect.TypeOf(none), parse: parseArgs[A],
		run:   func(ctx context.Context, args Args) (string, error) { return job.Run(ctx, args.(A)) },
		limit: 1, batch: 1,
	}
	if b, ok := job.(BatchJob[A]); ok {
		h.runBatch = func(ctx context.Context, args []Args) error {
			typed := make([]A, len(args))
			for i, a := range args {
				typed[i] = a.(A)
			}
			return b.RunBatch(ctx, typed)
		}
	}
	for _, o := range options {
		o(&h)
	}
	return h
}

// Every plans a job at every multiple of an interval, counted in UTC: with an
// hour that is on the hour, and with 24 hours at midnight.
//
// Such a job never overlaps itself, and only one request for it waits at a time.
func Every(interval time.Duration, args Args) Option {
	return func(h *Handler) { h.timed, h.every, h.planned = true, interval, args }
}

// Limit is how many runs, or batches, one worker works on at once for each queue of
// the job. Without it that is one.
func Limit(n int) Option { return func(h *Handler) { h.limit = n } }

// Batch gives a BatchJob up to n requests at once: those that are there, without
// waiting for more.
func Batch(n int) Option { return func(h *Handler) { h.batch = n } }

// From gives a job the messages of queues that others registered for it, such as the
// events of a storage backend. Nobody can request such a job, and it has no queue of
// its own. read is given the owner of the queue. It returns the args of every run
// that the message asks for, or apperr.ErrInvalid if the message makes no sense.
func From[A Args](read func(ctx context.Context, owner queue.Owner, message []byte) ([]A, error)) Option {
	return func(h *Handler) {
		h.from = &format{args: reflect.TypeFor[A](), read: func(ctx context.Context, owner queue.Owner, message []byte) ([]Args, error) {
			typed, err := read(ctx, owner, message)
			out := make([]Args, len(typed))
			for i, a := range typed {
				out[i] = a
			}
			return out, err
		}}
	}
}

// Name is the name of the job.
func (h Handler) Name() string { return h.name }

// check returns why a job can't be used like this.
func (h Handler) check() error {
	switch {
	case !validName.MatchString(h.name):
		return fmt.Errorf("%q can't be the name of a job: use up to 35 lowercase letters, digits and underscores", h.name)
	case h.timed && h.every <= 0:
		return fmt.Errorf("the job %s has no interval", h.name)
	case h.timed && reflect.TypeOf(h.planned) != h.args:
		return fmt.Errorf("the job %s is planned with the args of another job", h.name)
	case h.timed && (h.limit != 1 || h.batch != 1 || h.from != nil):
		return fmt.Errorf("the job %s runs at set times and has no queue, so Limit, Batch and From don't work with it", h.name)
	case h.limit < 1 || h.batch < 1:
		return fmt.Errorf("the limit and the batch of the job %s must be at least 1", h.name)
	case h.batch > 1 && h.runBatch == nil:
		return fmt.Errorf("the job %s has a batch, but no RunBatch", h.name)
	}
	if h.from != nil && h.from.args != h.args {
		return fmt.Errorf("the job %s reads messages as the args of another job", h.name)
	}
	if _, err := describeArgs(h.args); err != nil {
		return fmt.Errorf("the job %s can't be used: %w", h.name, err)
	}
	return nil
}

// latest is the latest planned time at now.
func (h Handler) latest(now time.Time) time.Time { return now.UTC().Truncate(h.every) }
