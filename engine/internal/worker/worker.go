// Package worker runs jobs in the background.
//
// It knows no job by name: those are in the jobs package, and whoever starts a
// worker hands them over. Any number of workers may run at once, on one database.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent/scheduledjob"
	"platrium/internal/infra/telemetry"
)

const (
	// runLease is how long after its last sign of life a worker counts as crashed.
	// It gives one three times in that period.
	runLease = 2 * time.Minute
	// checkEvery is how often a worker looks at the clock, and at which queues there
	// are. A timer for the whole interval would go wrong when the machine sleeps or
	// its clock is set.
	checkEvery = 30 * time.Second
	// finishTimeout bounds saving how a run ended, also while the process stops.
	finishTimeout = 5 * time.Second

	maxText = 2000
)

// errTakenOver stops a run whose job another worker has started since.
var errTakenOver = errors.New("another worker took this job over")

// Worker publishes jobs at their planned times, and runs what is in the queues.
type Worker struct {
	db   *db.DB
	jobs *JobController

	lease, check           time.Duration
	messageLease, minRetry time.Duration
	finish                 time.Duration // for batches, when the worker stops
	now                    func() time.Time
}

// New returns a worker for the jobs that a job controller knows. It does nothing
// before Run.
func New(jobs *JobController) *Worker {
	return &Worker{
		db: jobs.db, jobs: jobs, now: time.Now,
		lease: runLease, check: checkEvery, messageLease: messageLease, minRetry: minRetry, finish: finishTimeout,
	}
}

// Run works until ctx is done, then stops the jobs that are running and returns
// once they have.
func (w *Worker) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() { w.schedule(ctx) })
	wg.Go(func() { w.follow(ctx) })
	wg.Wait()
}

// schedule publishes the jobs that run at set times whenever one is due. Which worker
// runs them is up to the queue.
//
// The first look happens at once. If the latest planned time went by while no
// worker was there, the job runs now, once, however many times were missed.
func (w *Worker) schedule(ctx context.Context) {
	ticker := time.NewTicker(w.check)
	defer ticker.Stop()
	times := map[string]*due{}
	for {
		for _, g := range w.jobs.groups {
			for _, h := range g.Jobs {
				if !h.timed {
					continue
				}
				if times[h.name] == nil {
					times[h.name] = &due{}
				}
				if err := w.plan(ctx, listed{h, g}, times[h.name]); err != nil && ctx.Err() == nil {
					log.Printf("worker: could not check whether %s has to run, trying again soon: %v", h.name, err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// due is what this worker knows about the planned times of a job.
type due struct {
	done   time.Time // the latest one that needs nothing more from this worker
	unsent string    // a run that this worker marked as waiting, but couldn't publish yet
}

// plan publishes the latest planned time of a job, unless another worker has.
func (w *Worker) plan(ctx context.Context, h listed, d *due) error {
	args, err := json.Marshal(h.planned)
	if err != nil {
		return err
	}
	if planned := h.latest(w.now()); planned.After(d.done) {
		run, err := w.jobs.wait(ctx, h.name, args, &planned)
		if err != nil {
			return err
		}
		d.done, d.unsent = planned, run
	}
	if d.unsent == "" {
		return nil
	}
	if err := w.jobs.send(ctx, h, message{Job: h.name, Args: args, Run: d.unsent}, w.jobs.queues.Publish); err != nil {
		return err
	}
	d.unsent = ""
	return nil
}

// begin takes a waiting run for this worker, and says whether it may start. It may not
// if another message was faster, if another run took its place, or if the job is still
// running: then the worker that runs it publishes this one once it is done.
func (w *Worker) begin(ctx context.Context, job, runID string) (bool, error) {
	now := w.now().UTC()
	n, err := w.db.ScheduledJob.Update().
		Where(scheduledjob.ID(job), scheduledjob.WaitingRunID(runID), idle(now)).
		ClearWaitingRunID().ClearWaitingArgs().
		SetRunID(runID).
		SetStartedAt(now).
		SetRunningUntil(now.Add(w.lease)).
		Save(ctx)
	return n > 0, err
}

// publishWaiting publishes the run that came up while the job was running, if there is
// one. Its first message found the job busy.
func (w *Worker) publishWaiting(ctx context.Context, h listed) error {
	row, err := w.db.ScheduledJob.Get(ctx, h.name)
	if err != nil || row.WaitingRunID == nil || row.WaitingArgs == nil {
		return err
	}
	return w.jobs.send(ctx, h, message{Job: h.name, Args: *row.WaitingArgs, Run: *row.WaitingRunID}, w.jobs.queues.Publish)
}

// run does the work of a run that this worker began, and saves how it ended.
func (w *Worker) run(ctx context.Context, h listed, runID string, args Args) {
	jobCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var renewing sync.WaitGroup
	renewing.Go(func() { w.renew(jobCtx, cancel, h.name, runID) })

	start := time.Now()
	result, err := protect(jobCtx, h.name, func(ctx context.Context) (string, error) { return h.run(ctx, args) })
	if err != nil && ctx.Err() != nil {
		err = errors.New("stopped before it was done, because the worker was shut down")
	} else if cause := context.Cause(jobCtx); err != nil && errors.Is(cause, errTakenOver) {
		err = cause
	}
	cancel(nil)
	renewing.Wait()

	took := time.Since(start).Round(time.Millisecond)
	if err != nil {
		log.Printf("worker: %s failed after %s: %v", h.name, took, err)
	} else {
		log.Printf("worker: %s finished in %s. %s", h.name, took, result)
	}

	// Also when ctx is over: otherwise the job would count as running for a while.
	saveCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)
	defer stop()
	upd := w.db.ScheduledJob.Update().
		Where(scheduledjob.ID(h.name), scheduledjob.RunID(runID)).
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
		log.Printf("worker: how %s ended could not be saved: %v", h.name, err)
	}
	if err := w.publishWaiting(saveCtx, h); err != nil {
		log.Printf("worker: the next run of %s could not be started: %v", h.name, err)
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
func protect(ctx context.Context, job string, work func(context.Context) (string, error)) (result string, err error) {
	start := time.Now()
	ctx, end := telemetry.Trace(ctx, "job "+job, "job_name", job)
	defer func() {
		end(telemetry.Outcome(err))
		telemetry.Jobs.Since(ctx, start, job, telemetry.Outcome(err))
	}()
	defer func() {
		if r := recover(); r != nil {
			log.Printf("worker: %s panicked: %v\n%s", job, r, debug.Stack())
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return work(ctx)
}

// clip shortens a text to what is worth keeping in the database.
func clip(s string) string {
	if len(s) > maxText {
		s = s[:maxText] + "…"
	}
	// Postgres refuses text that isn't valid UTF-8 or has zero bytes in it.
	return strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\x00", "?")
}
