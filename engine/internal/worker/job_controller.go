package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/apperr"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/predicate"
	"platrium/internal/infra/db/ent/scheduledjob"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/telemetry"
)

// validName is what a job or a group may be called. That of a group is part of the
// name of its queue, which can't be long.
var validName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,32}$`)

// JobController is where the rest of the server requests jobs, and learns how they
// are doing. It runs none itself: a worker does, in this process or another.
type JobController struct {
	db     *db.DB
	queues *queue.Controller
	groups []Group
	jobs   map[string]listed // by name
	now    func() time.Time
}

// listed is a job with the group it is in.
type listed struct {
	Handler
	group Group
}

// NewJobController returns a job controller for the jobs of these groups.
func NewJobController(d *db.DB, queues *queue.Controller, groups []Group) (*JobController, error) {
	c := &JobController{db: d, queues: queues, groups: groups, jobs: map[string]listed{}, now: time.Now}
	names := map[string]bool{}
	for _, g := range groups {
		if err := g.check(); err != nil {
			return nil, err
		}
		if names[g.Name] {
			return nil, fmt.Errorf("two job groups are called %s", g.Name)
		}
		names[g.Name] = true
		for _, h := range g.Jobs {
			if err := h.check(); err != nil {
				return nil, err
			}
			if _, taken := c.jobs[h.name]; taken {
				return nil, fmt.Errorf("two jobs are called %s", h.name)
			}
			c.jobs[h.name] = listed{h, g}
		}
	}
	return c, nil
}

// Request asks for one run of a job with these args. It returns once the queue of
// the job's group has it, and a worker with room runs the job soon after.
//
// A job that runs at set times has one waiting run at most. If the job is running, it
// runs once more after that. The same request made again while the run waits is still
// one run, and one with other args takes its place.
func (c *JobController) Request(ctx context.Context, args Args) error {
	return c.request(ctx, args, c.queues.Publish)
}

// RequestAndWait is Request, but returns once a crash of this process can't lose the
// request any more. If queues are in memory, that is when the job is done, or has
// started if it runs at set times. If ctx ends first, the job still runs.
func (c *JobController) RequestAndWait(ctx context.Context, args Args) error {
	return c.request(ctx, args, c.queues.PublishAndWait)
}

// Prepare makes sure that the queue of a job is there. After that, Request needs no database
// for a job without set times, so it can be called in the middle of a transaction.
func (c *JobController) Prepare(ctx context.Context, job string) error {
	h, err := c.job(job)
	if err != nil {
		return err
	}
	return c.queues.Register(ctx, h.group.queue())
}

type publish func(context.Context, queue.Registration, []byte) error

func (c *JobController) request(ctx context.Context, args Args, publish publish) error {
	h, err := c.job(args.JobName())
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
	run := ""
	if h.timed {
		if run, err = c.wait(ctx, h.name, raw, nil); err != nil {
			return fmt.Errorf("failed to request the job %s: %w", h.name, err)
		}
	}
	return c.send(ctx, h, message{Job: h.name, Args: raw, Run: run}, publish)
}

// send puts a run in the queue of the job's group.
func (c *JobController) send(ctx context.Context, h listed, m message, publish publish) error {
	m.Trace = telemetry.Link(ctx)
	raw, err := json.Marshal(m)
	if err == nil {
		err = publish(ctx, h.group.queue(), raw)
	}
	if err != nil {
		return fmt.Errorf("failed to request the job %s: %w", h.name, err)
	}
	return nil
}

// RequestJSON is Request for args that come from an administrator, as a JSON object.
// It is only for jobs that Jobs lists. If the args don't fit the job, it returns
// apperr.ErrInvalid and nothing is started.
func (c *JobController) RequestJSON(ctx context.Context, job string, raw []byte) error {
	h, err := c.job(job)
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

func (c *JobController) job(name string) (listed, error) {
	h, ok := c.jobs[name]
	if !ok {
		return h, fmt.Errorf("%w: job %q", apperr.ErrNotFound, name)
	}
	return h, nil
}

// wait marks a run of a job as waiting, in place of one that was, and returns its ID.
// Whoever calls it then publishes the message, and only a message with that ID starts
// the run. If the same run was waiting already, it keeps its ID, because its message
// may be next.
//
// With a planned time it returns nothing if that is taken already, or if the job is
// running. Any number of workers may try at once, and one of them gets it. The planned
// time is the same for all of them, so clocks that differ a little don't matter.
func (c *JobController) wait(ctx context.Context, job string, args []byte, planned *time.Time) (run string, err error) {
	for range 10 {
		id := nanoid.Must()
		row, err := c.db.ScheduledJob.Get(ctx, job)
		if ent.IsNotFound(err) {
			err = c.db.ScheduledJob.Create().SetID(job).SetNillablePlannedAt(planned).SetWaitingRunID(id).SetWaitingArgs(args).Exec(ctx)
			if !ent.IsConstraintError(err) {
				return id, err
			}
			continue // somebody else was faster
		}
		if err != nil {
			return "", err
		}
		upd := c.db.ScheduledJob.Update().Where(scheduledjob.ID(job)).SetWaitingArgs(args)
		if planned != nil {
			now := c.now().UTC()
			if row.PlannedAt != nil && !row.PlannedAt.Before(*planned) || running(row, now) {
				return "", nil
			}
			upd.SetPlannedAt(*planned).
				Where(idle(now), scheduledjob.Or(scheduledjob.PlannedAtIsNil(), scheduledjob.PlannedAtLT(*planned)))
		}
		// Only if it is still as it was read, so that nobody's run is replaced unseen.
		if row.WaitingRunID == nil {
			upd.Where(scheduledjob.WaitingRunIDIsNil())
		} else {
			upd.Where(scheduledjob.WaitingRunID(*row.WaitingRunID))
			if row.WaitingArgs != nil && bytes.Equal(*row.WaitingArgs, args) {
				if id = *row.WaitingRunID; planned == nil {
					return id, nil
				}
			}
		}
		if n, err := upd.SetWaitingRunID(id).Save(ctx); err != nil || n > 0 {
			return id, err
		}
	}
	return "", errors.New("the job kept changing")
}

// running says whether a worker is running the job.
func running(r *ent.ScheduledJob, now time.Time) bool {
	return r.RunningUntil != nil && r.RunningUntil.After(now)
}

// idle matches a job that no worker is running.
func idle(now time.Time) predicate.ScheduledJob {
	return scheduledjob.Or(scheduledjob.RunningUntilIsNil(), scheduledjob.RunningUntilLTE(now))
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
	Group       string
	Description string
	Args        []Arg
	Every       time.Duration
	NextAt      time.Time // the next planned time
	State       JobState
	// Waiting says that a run is waiting for a worker with room, or for the end of the
	// one that is running.
	Waiting   bool
	StartedAt *time.Time
	// FinishedAt, Error and Result are empty while the job runs and after a crash.
	FinishedAt *time.Time
	Error      *string
	Result     *string
}

// Names returns the names of all jobs.
func (c *JobController) Names() []string { return slices.Sorted(maps.Keys(c.jobs)) }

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
	for _, g := range c.groups {
		for _, h := range g.Jobs {
			if !h.timed {
				continue
			}
			args, err := describeArgs(h.args)
			if err != nil {
				return nil, err
			}
			j := JobStatus{
				Name: h.name, Group: g.Name, Description: h.description, Args: args, Every: h.every,
				NextAt: h.latest(now).Add(h.every), State: JobNeverRan,
			}
			if r := byName[h.name]; r != nil {
				j.describe(r, now)
			}
			out = append(out, j)
		}
	}
	return out, nil
}

func (j *JobStatus) describe(r *ent.ScheduledJob, now time.Time) {
	j.Waiting = r.WaitingRunID != nil
	j.StartedAt = r.StartedAt
	switch {
	case r.StartedAt == nil:
		return
	case running(r, now):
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
