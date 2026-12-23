package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/scheduledjob"
	"platrium/internal/infra/queue"
)

// validName is what a job may be called. It is part of the name of its queue, which
// can't be long.
var validName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,34}$`)

// JobController is where the rest of the server requests jobs, and learns how they
// are doing. It runs none itself: a worker does, in this process or another.
type JobController struct {
	db       *db.DB
	queues   *queue.Controller
	handlers []Handler
	// requested tells the worker in this process, if there is one, that it needn't
	// wait for its next look at a job that runs at set times.
	requested map[string]chan struct{}
	now       func() time.Time
}

// NewJobController returns a job controller for these jobs.
func NewJobController(d *db.DB, queues *queue.Controller, handlers []Handler) (*JobController, error) {
	c := &JobController{db: d, queues: queues, handlers: handlers, requested: map[string]chan struct{}{}, now: time.Now}
	for _, h := range handlers {
		if err := h.check(); err != nil {
			return nil, err
		}
		if c.requested[h.name] != nil {
			return nil, fmt.Errorf("two jobs are called %s", h.name)
		}
		c.requested[h.name] = make(chan struct{}, 1)
	}
	return c, nil
}

// Request publishes a job request: one run of a job with these args. It returns
// once the request is stored, and a worker runs the job soon after.
//
// A job that runs at set times has room for one request. If it is running, it runs
// once more after that. The same request made again while it waits is still one run,
// and one with other args is refused meanwhile, with apperr.ErrConflict.
func (c *JobController) Request(ctx context.Context, args Args) error {
	return c.request(ctx, args, c.queues.Publish)
}

// RequestAndWait is Request, but returns once a crash of this process can't lose the
// request any more. If queues are in memory, that is when the job is done. If ctx
// ends first, the job still runs.
func (c *JobController) RequestAndWait(ctx context.Context, args Args) error {
	return c.request(ctx, args, c.queues.PublishAndWait)
}

func (c *JobController) request(ctx context.Context, args Args, publish func(context.Context, queue.Registration, []byte) error) error {
	h, err := c.handler(args.JobName())
	if err != nil {
		return err
	}
	if h.from != nil {
		return fmt.Errorf("the job %s only handles messages of others, so it can't be requested", h.name)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("failed to store the args: %w", err)
	}
	if h.timed {
		return c.save(ctx, h.name, raw) // in the database, so no crash loses it
	}
	if err := publish(ctx, h.queue(), raw); err != nil {
		return fmt.Errorf("failed to request the job %s: %w", h.name, err)
	}
	return nil
}

// RequestJSON is Request for args that come from an administrator, as a JSON object.
// It is only for jobs that Jobs lists. If the args don't fit the job, it returns
// apperr.ErrInvalid and nothing is started.
func (c *JobController) RequestJSON(ctx context.Context, job string, raw []byte) error {
	h, err := c.handler(job)
	if err != nil {
		return err
	}
	if !h.timed {
		return fmt.Errorf("%w: job %q", apperr.ErrNotFound, job)
	}
	args, err := h.parse(raw)
	if err != nil {
		return err
	}
	return c.Request(ctx, args)
}

func (c *JobController) handler(job string) (Handler, error) {
	for _, h := range c.handlers {
		if h.name == job {
			return h, nil
		}
	}
	return Handler{}, fmt.Errorf("%w: job %q", apperr.ErrNotFound, job)
}

// queue is where the requests for a job wait.
func (h Handler) queue() queue.Registration {
	return queue.Registration{Owner: queue.Owner{Kind: "job", ID: h.name}, Purpose: "requests", Job: h.name}
}

// save writes a request to the row of its job, where every worker looks.
func (c *JobController) save(ctx context.Context, job string, args []byte) error {
	err := c.write(ctx, job, args)
	if errors.Is(err, apperr.ErrConflict) {
		return err // for the person who asked
	}
	if err != nil {
		return fmt.Errorf("failed to request the job %s: %w", job, err)
	}
	select {
	case c.requested[job] <- struct{}{}:
	default: // the worker has been told already
	}
	return nil
}

func (c *JobController) write(ctx context.Context, job string, args []byte) error {
	for range 5 {
		now := c.now().UTC()
		n, err := c.db.ScheduledJob.Update().
			Where(scheduledjob.ID(job), scheduledjob.RequestedAtIsNil()).
			SetRequestedAt(now).SetRequestedArgs(args).
			Save(ctx)
		if err != nil || n > 0 {
			return err
		}
		row, err := c.db.ScheduledJob.Get(ctx, job)
		switch {
		case ent.IsNotFound(err):
			err = c.db.ScheduledJob.Create().SetID(job).SetRequestedAt(now).SetRequestedArgs(args).Exec(ctx)
			if !ent.IsConstraintError(err) {
				return err
			}
		case err != nil:
			return err
		case row.RequestedAt == nil: // a worker just took it
		case row.RequestedArgs != nil && bytes.Equal(*row.RequestedArgs, args):
			return nil
		default:
			return fmt.Errorf("%w: a run with other args is waiting to start, try again once it has", apperr.ErrConflict)
		}
	}
	return errors.New("the job kept changing")
}

// JobState is how the latest run of a job went.
type JobState string

const (
	JobNeverRan  JobState = "NEVER_RAN"
	JobRunning   JobState = "RUNNING"
	JobSucceeded JobState = "SUCCEEDED"
	JobFailed    JobState = "FAILED"
	// JobCrashed means that the worker disappeared during the run.
	JobCrashed JobState = "CRASHED"
)

// JobStatus describes a job and its latest run.
type JobStatus struct {
	Name        string
	Description string
	Args        []Arg
	Every       time.Duration
	NextAt      time.Time // the next planned time
	State       JobState
	// Requested says that a request is waiting for a worker.
	Requested bool
	StartedAt *time.Time
	// FinishedAt, Error and Result are empty while the job runs and after a crash.
	FinishedAt *time.Time
	Error      *string
	Result     *string
}

// Jobs describes every job that runs at set times, in the order they are listed in.
func (c *JobController) Jobs(ctx context.Context) ([]JobStatus, error) {
	rows, err := c.db.ScheduledJob.Query().All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to read the jobs: %w", err)
	}
	byName := make(map[string]*ent.ScheduledJob, len(rows))
	for _, r := range rows {
		byName[r.ID] = r
	}
	now := c.now()
	var out []JobStatus
	for _, h := range c.handlers {
		if !h.timed {
			continue
		}
		args, err := describeArgs(h.args)
		if err != nil {
			return nil, err
		}
		j := JobStatus{
			Name: h.name, Description: h.description, Args: args, Every: h.every,
			NextAt: h.latest(now).Add(h.every), State: JobNeverRan,
		}
		if r := byName[h.name]; r != nil {
			j.describe(r, now)
		}
		out = append(out, j)
	}
	return out, nil
}

func (j *JobStatus) describe(r *ent.ScheduledJob, now time.Time) {
	j.Requested = r.RequestedAt != nil
	j.StartedAt = r.StartedAt
	switch {
	case r.StartedAt == nil:
		return
	case r.RunningUntil != nil && r.RunningUntil.After(now):
		j.State = JobRunning
		return
	case r.RunningUntil != nil:
		j.State = JobCrashed
		return
	}
	j.State = JobSucceeded
	if r.Error != nil {
		j.State = JobFailed
	}
	j.FinishedAt, j.Error, j.Result = r.FinishedAt, r.Error, r.Result
}
