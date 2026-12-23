// Package worker runs jobs in the background.
//
// It knows no job by name: those are in the jobs package, and whoever starts a
// worker hands them over. Any number of workers may run at once, on one database.
package worker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/scheduledjob"
)

const (
	// runLease is how long after its last sign of life a worker counts as crashed.
	// It gives one three times in that period.
	runLease = 2 * time.Minute
	// checkEvery is how often a worker looks at the clock. A timer for the whole
	// interval would go wrong when the machine sleeps or its clock is set.
	checkEvery = 30 * time.Second
	// finishTimeout bounds saving how a run ended, also while the process stops.
	finishTimeout = 5 * time.Second

	maxError = 2000
)

// validName is what a job may be called. A queue service allows about 80
// characters, and the names of its queues start with that of the installation.
var validName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// errTakenOver stops a run whose job another worker has started since.
var errTakenOver = errors.New("another worker took this job over")

// Worker runs jobs at their planned times. For each time, one worker does.
type Worker struct {
	db        *db.DB
	schedules []Schedule

	lease, check time.Duration
	now          func() time.Time
}

// New returns a worker for these jobs. It does nothing before Run.
func New(d *db.DB, schedules []Schedule) (*Worker, error) {
	seen := map[string]bool{}
	for _, s := range schedules {
		switch {
		case !validName.MatchString(s.name):
			return nil, fmt.Errorf("%q can't be the name of a job: use up to 40 lowercase letters, digits and underscores", s.name)
		case seen[s.name]:
			return nil, fmt.Errorf("two jobs are called %s", s.name)
		case s.every <= 0:
			return nil, fmt.Errorf("the job %s has no interval", s.name)
		}
		seen[s.name] = true
	}
	return &Worker{db: d, schedules: schedules, lease: runLease, check: checkEvery, now: time.Now}, nil
}

// Run works until ctx is done, then stops the jobs that are running and returns
// once they have.
func (w *Worker) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, s := range w.schedules {
		wg.Go(func() { w.keep(ctx, s) })
	}
	wg.Wait()
}

// keep runs one job whenever it is due.
//
// The first look happens at once. If the latest planned time went by while no
// worker was there, the job runs now, once, however many times were missed.
func (w *Worker) keep(ctx context.Context, s Schedule) {
	ticker := time.NewTicker(w.check)
	defer ticker.Stop()
	var done time.Time // the latest planned time that needs nothing more from this worker
	for {
		if planned := s.planned(w.now()); planned.After(done) {
			switch runID, err := w.claim(ctx, s.name, planned); {
			case err != nil:
				if ctx.Err() == nil {
					log.Printf("worker: %s is due but could not be started, trying again soon: %v", s.name, err)
				}
			case runID == "":
				done = planned
			default:
				w.run(ctx, s, runID)
				// Times that came up meanwhile are skipped, as other workers did.
				done = s.planned(w.now())
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// claim takes a planned time for this worker. It returns the ID of the run, or
// nothing if the time is taken already or the previous run is still going.
//
// It is a single statement that only succeeds for the first worker, and the
// planned time is the same for all of them, so clocks that differ a little don't
// matter.
func (w *Worker) claim(ctx context.Context, job string, planned time.Time) (string, error) {
	runID, now := nanoid.Must(), w.now().UTC()
	n, err := w.db.ScheduledJob.Update().
		Where(
			scheduledjob.ID(job),
			scheduledjob.PlannedAtLT(planned),
			scheduledjob.Or(scheduledjob.RunningUntilIsNil(), scheduledjob.RunningUntilLTE(now)),
		).
		SetPlannedAt(planned).
		SetRunID(runID).
		SetStartedAt(now).
		SetRunningUntil(now.Add(w.lease)).
		Save(ctx)
	if err != nil {
		return "", err
	}
	if n > 0 {
		return runID, nil
	}
	if known, err := w.db.ScheduledJob.Query().Where(scheduledjob.ID(job)).Exist(ctx); err != nil || known {
		return "", err
	}
	// It never ran. Whoever adds the row has the run.
	err = w.db.ScheduledJob.Create().
		SetID(job).
		SetPlannedAt(planned).
		SetRunID(runID).
		SetStartedAt(now).
		SetRunningUntil(now.Add(w.lease)).
		Exec(ctx)
	if ent.IsConstraintError(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return runID, nil
}

// run runs a job that this worker claimed, and saves how it ended.
func (w *Worker) run(ctx context.Context, s Schedule, runID string) {
	jobCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var renewing sync.WaitGroup
	renewing.Go(func() { w.renew(jobCtx, cancel, s.name, runID) })

	start := time.Now()
	err := protect(jobCtx, s.run)
	if err != nil && ctx.Err() != nil {
		err = errors.New("stopped before it was done, because the worker was shut down")
	} else if cause := context.Cause(jobCtx); err != nil && errors.Is(cause, errTakenOver) {
		err = cause
	}
	cancel(nil)
	renewing.Wait()

	took := time.Since(start).Round(time.Millisecond)
	if err != nil {
		log.Printf("worker: %s failed after %s: %v", s.name, took, err)
	} else {
		log.Printf("worker: %s finished in %s", s.name, took)
	}

	// Also when ctx is over: otherwise the job would count as running for a while.
	saveCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)
	defer stop()
	upd := w.db.ScheduledJob.Update().
		Where(scheduledjob.ID(s.name), scheduledjob.RunID(runID)).
		ClearRunningUntil().
		SetFinishedAt(w.now().UTC())
	if err != nil {
		upd.SetError(clip(err.Error()))
	} else {
		upd.ClearError()
	}
	if err := upd.Exec(saveCtx); err != nil {
		log.Printf("worker: how %s ended could not be saved: %v", s.name, err)
	}
}

// renew keeps saying that a run is alive until ctx is done. If another worker has
// taken the job over, it cancels the run.
func (w *Worker) renew(ctx context.Context, cancel context.CancelCauseFunc, job, runID string) {
	ticker := time.NewTicker(w.lease / 3)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		n, err := w.db.ScheduledJob.Update().
			Where(scheduledjob.ID(job), scheduledjob.RunID(runID)).
			SetRunningUntil(w.now().UTC().Add(w.lease)).
			Save(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			log.Printf("worker: could not save that %s is still running: %v", job, err)
		case n == 0:
			cancel(errTakenOver)
			return
		}
	}
}

// protect turns a panic into an error. A broken job must not take down the engine
// it runs in.
func protect(ctx context.Context, run func(context.Context) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	return run(ctx)
}

// clip shortens an error to what is worth keeping in the database.
func clip(s string) string {
	if len(s) > maxError {
		s = s[:maxError] + "…"
	}
	// Postgres refuses text that isn't valid UTF-8 or has zero bytes in it.
	return strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\x00", "?")
}
