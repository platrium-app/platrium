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
	"runtime/debug"
	"strings"
	"sync"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/predicate"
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

	maxText = 2000
)

// errTakenOver stops a run whose job another worker has started since.
var errTakenOver = errors.New("another worker took this job over")

// Worker runs jobs at their planned times, and when somebody requests one.
type Worker struct {
	db   *db.DB
	jobs *JobController

	lease, check time.Duration
	now          func() time.Time
}

// New returns a worker for the jobs that a job controller knows. It does nothing
// before Run.
func New(jobs *JobController) *Worker {
	return &Worker{db: jobs.db, jobs: jobs, lease: runLease, check: checkEvery, now: time.Now}
}

// Run works until ctx is done, then stops the jobs that are running and returns
// once they have.
func (w *Worker) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, s := range w.jobs.schedules {
		wg.Go(func() { w.keep(ctx, s) })
	}
	wg.Wait()
}

// keep runs one job whenever it is due or requested.
//
// The first look happens at once. If the latest planned time went by while no
// worker was there, the job runs now, once, however many times were missed.
func (w *Worker) keep(ctx context.Context, s Schedule) {
	ticker := time.NewTicker(w.check)
	defer ticker.Stop()
	var done time.Time // the latest planned time that needs nothing more from this worker
	for {
		planned := s.planned(w.now())
		runID, err := "", error(nil)
		if planned.After(done) {
			if runID, err = w.claimPlanned(ctx, s.Name(), planned); err == nil {
				done = planned
			}
		}
		if err == nil && runID == "" {
			runID, err = w.claimRequested(ctx, s.Name())
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("worker: could not check whether %s has to run, trying again soon: %v", s.Name(), err)
		}
		if runID != "" {
			w.run(ctx, s, runID)
			// Times that came up meanwhile are skipped, as other workers did.
			done = s.planned(w.now())
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-w.jobs.requested[s.Name()]:
		}
	}
}

// idle matches a job that no worker is running.
func idle(now time.Time) predicate.ScheduledJob {
	return scheduledjob.Or(scheduledjob.RunningUntilIsNil(), scheduledjob.RunningUntilLTE(now))
}

// claimPlanned takes a planned time for this worker. It returns the ID of the run,
// or nothing if the time is taken already or the job is still running.
//
// It is a single statement that only succeeds for the first worker, and the
// planned time is the same for all of them, so clocks that differ a little don't
// matter.
func (w *Worker) claimPlanned(ctx context.Context, job string, planned time.Time) (string, error) {
	runID, now := nanoid.Must(), w.now().UTC()
	n, err := w.db.ScheduledJob.Update().
		Where(
			scheduledjob.ID(job), idle(now),
			scheduledjob.Or(scheduledjob.PlannedAtIsNil(), scheduledjob.PlannedAtLT(planned)),
		).
		SetPlannedAt(planned).
		ClearRequestedAt(). // one run does for both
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

// claimRequested takes a job request for this worker. It returns the ID of the
// run, or nothing if there is no request or the job is still running. In that case
// the request stays, and a later look finds it.
func (w *Worker) claimRequested(ctx context.Context, job string) (string, error) {
	runID, now := nanoid.Must(), w.now().UTC()
	waiting := []predicate.ScheduledJob{scheduledjob.ID(job), scheduledjob.RequestedAtNotNil(), idle(now)}
	// Nearly always there is none, and looking costs less than an update.
	if any, err := w.db.ScheduledJob.Query().Where(waiting...).Exist(ctx); err != nil || !any {
		return "", err
	}
	n, err := w.db.ScheduledJob.Update().Where(waiting...).
		ClearRequestedAt().
		SetRunID(runID).
		SetStartedAt(now).
		SetRunningUntil(now.Add(w.lease)).
		Save(ctx)
	if err != nil || n == 0 {
		return "", err
	}
	return runID, nil
}

// run runs a job that this worker claimed, and saves how it ended.
func (w *Worker) run(ctx context.Context, s Schedule, runID string) {
	jobCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var renewing sync.WaitGroup
	renewing.Go(func() { w.renew(jobCtx, cancel, s.Name(), runID) })

	start := time.Now()
	result, err := protect(jobCtx, s)
	if err != nil && ctx.Err() != nil {
		err = errors.New("stopped before it was done, because the worker was shut down")
	} else if cause := context.Cause(jobCtx); err != nil && errors.Is(cause, errTakenOver) {
		err = cause
	}
	cancel(nil)
	renewing.Wait()

	took := time.Since(start).Round(time.Millisecond)
	if err != nil {
		log.Printf("worker: %s failed after %s: %v", s.Name(), took, err)
	} else {
		log.Printf("worker: %s finished in %s. %s", s.Name(), took, result)
	}

	// Also when ctx is over: otherwise the job would count as running for a while.
	saveCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)
	defer stop()
	upd := w.db.ScheduledJob.Update().
		Where(scheduledjob.ID(s.Name()), scheduledjob.RunID(runID)).
		ClearRunningUntil().
		SetFinishedAt(w.now().UTC())
	// Either set or cleared: Postgres refuses both in one statement.
	if err != nil {
		upd.SetError(clip(err.Error()))
	} else {
		upd.ClearError()
	}
	if result != "" {
		upd.SetResult(clip(result))
	} else {
		upd.ClearResult()
	}
	if err := upd.Exec(saveCtx); err != nil {
		log.Printf("worker: how %s ended could not be saved: %v", s.Name(), err)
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
func protect(ctx context.Context, s Schedule) (result string, err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("worker: %s panicked: %v\n%s", s.Name(), r, debug.Stack())
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return s.run(ctx)
}

// clip shortens a text to what is worth keeping in the database.
func clip(s string) string {
	if len(s) > maxText {
		s = s[:maxText] + "…"
	}
	// Postgres refuses text that isn't valid UTF-8 or has zero bytes in it.
	return strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\x00", "?")
}
