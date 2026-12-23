package worker

import (
	"context"
	"fmt"
	"reflect"
	"regexp"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/scheduledjob"
)

// validName is what a job may be called. A queue service allows about 80
// characters, and the names of its queues start with that of the installation.
var validName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// JobController is where the rest of the server requests jobs, and learns how they
// are doing. It runs none itself: a worker does, in this process or another.
type JobController struct {
	db        *db.DB
	schedules []Schedule
	// requested tells the worker in this process, if there is one, that it needn't
	// wait for its next look.
	requested map[string]chan struct{}
	now       func() time.Time
}

// NewJobController returns a job controller for these jobs.
func NewJobController(d *db.DB, schedules []Schedule) (*JobController, error) {
	c := &JobController{db: d, schedules: schedules, requested: map[string]chan struct{}{}, now: time.Now}
	for _, s := range schedules {
		name := s.Name()
		switch {
		case !validName.MatchString(name):
			return nil, fmt.Errorf("%q can't be the name of a job: use up to 40 lowercase letters, digits and underscores", name)
		case c.requested[name] != nil:
			return nil, fmt.Errorf("two jobs are called %s", name)
		case s.every <= 0:
			return nil, fmt.Errorf("the job %s has no interval", name)
		}
		c.requested[name] = make(chan struct{}, 1)
	}
	return c, nil
}

// Request publishes a job request. It returns once the request is saved, and a
// worker runs the job soon after.
//
// If the job is running, it runs once more after that. Requests that wait at the
// same time become one run.
func (c *JobController) Request(ctx context.Context, args Args) error {
	s, err := c.schedule(args.JobName())
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(args, s.args) {
		// The request would run with the args of the schedule.
		return fmt.Errorf("%w: the job %s can't be requested with args of its own", apperr.ErrInvalid, s.Name())
	}
	return c.save(ctx, s.Name())
}

// RequestScheduled publishes a job request with the args that the job's schedule
// has.
func (c *JobController) RequestScheduled(ctx context.Context, job string) error {
	s, err := c.schedule(job)
	if err != nil {
		return err
	}
	return c.Request(ctx, s.args)
}

func (c *JobController) schedule(job string) (Schedule, error) {
	for _, s := range c.schedules {
		if s.Name() == job {
			return s, nil
		}
	}
	return Schedule{}, fmt.Errorf("%w: job %q", apperr.ErrNotFound, job)
}

// save writes a request to the row of its job, where every worker looks.
func (c *JobController) save(ctx context.Context, job string) error {
	request := func() (int, error) {
		return c.db.ScheduledJob.Update().Where(scheduledjob.ID(job)).SetRequestedAt(c.now().UTC()).Save(ctx)
	}
	n, err := request()
	if err == nil && n == 0 {
		// It never ran, or MySQL found the same time there already.
		err = c.db.ScheduledJob.Create().SetID(job).SetRequestedAt(c.now().UTC()).Exec(ctx)
		if ent.IsConstraintError(err) {
			_, err = request()
		}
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

// Jobs describes every job, in the order they are listed in.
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
	out := make([]JobStatus, len(c.schedules))
	for i, s := range c.schedules {
		out[i] = JobStatus{
			Name: s.Name(), Description: s.description, Every: s.every,
			NextAt: s.planned(now).Add(s.every), State: JobNeverRan,
		}
		if r := byName[s.Name()]; r != nil {
			out[i].describe(r, now)
		}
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
