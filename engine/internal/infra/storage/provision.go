package storage

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"runtime/debug"
	"slices"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/framework/form"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/predicate"
	"platrium/internal/infra/db/ent/storagebackend"
	"platrium/internal/infra/db/schema"
	"platrium/internal/infra/queue"
)

// StepState is how far a step of the setup is.
type StepState string

const (
	StepPending StepState = "PENDING"
	StepRunning StepState = "RUNNING"
	// StepWaiting is a step that goes on once storage reports a test object.
	StepWaiting StepState = "WAITING"
	// StepByHand is a step that an administrator does.
	StepByHand StepState = "BY_HAND"
	StepDone   StepState = "DONE"
	StepFailed StepState = "FAILED"
)

const (
	// provisionLease is how long after its last sign of life a run counts as crashed.
	provisionLease = time.Minute
	// stuckAfter is how long a setup may stand still before a worker is asked again. The
	// first request may have been lost with a server that stopped.
	stuckAfter = 15 * time.Second
	// saveTimeout bounds saving how a step ended, also while the process stops.
	saveTimeout = 5 * time.Second
)

// ProvisionArgs says which backend to set up. The job is in the jobs package.
type ProvisionArgs struct {
	Backend string `json:"backend" help:"The ID of the storage backend."`
}

func (ProvisionArgs) JobName() string { return "provision_storage" }

// request asks a worker to go on. If that fails, Look asks again.
func (b *Backends) request(ctx context.Context, id string) {
	if err := b.Request(ctx, ProvisionArgs{Backend: id}); err != nil {
		log.Printf("storage: could not request the setup of the backend %s, trying again soon: %v", id, err)
	}
}

// errTakenOver stops a run that isn't in charge of the backend any more.
var errTakenOver = errors.New("another run took over, or the backend was removed")

// Provision goes on with setting a backend up or removing it, from the first step that
// isn't done. It returns once the backend is connected or gone, a step failed, or one has
// to wait for the storage or an administrator. That is all saved, so an error only means
// that it should be called again.
//
// It may be called at any time and any number of times: one run works on a backend at
// once.
func (b *Backends) Provision(ctx context.Context, id string) error {
	run, now := nanoid.Must(), b.now().UTC()
	n, err := b.db.StorageBackend.Update().
		Where(
			storagebackend.ID(id), storagebackend.StateIn(string(StateProvisioning), string(StateDeprovisioning)),
			storagebackend.Or(storagebackend.RunningUntilIsNil(), storagebackend.RunningUntilLTE(now)),
		).
		SetRunID(run).SetRunningUntil(now.Add(b.lease)).AddVersion(1).Save(ctx)
	if err != nil || n == 0 {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go b.renew(ctx, cancel, func(ctx context.Context, until time.Time) (int, error) {
		return b.db.StorageBackend.Update().Where(storagebackend.ID(id), storagebackend.RunID(run)).SetRunningUntil(until).Save(ctx)
	})

	for {
		more, err := b.step(ctx, id, run)
		if errors.Is(err, errTakenOver) || errors.Is(err, apperr.ErrNotFound) {
			return nil
		}
		if err != nil || !more {
			return err
		}
	}
}

// renew keeps saying that a run is alive until ctx is done. keep saves until when, and returns
// 0 if the run isn't in charge any more.
func (b *Backends) renew(ctx context.Context, cancel context.CancelCauseFunc, keep func(context.Context, time.Time) (int, error)) {
	ticker := time.NewTicker(b.lease / 3)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		n, err := keep(ctx, b.now().UTC().Add(b.lease))
		if err == nil && n == 0 {
			cancel(errTakenOver)
			return
		}
	}
}

// mine is update for the run that is in charge.
func (b *Backends) mine(ctx context.Context, id, run string, change func(*ent.StorageBackend, *ent.StorageBackendUpdate), events ...*audit.Event) error {
	return b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		if r.RunID == nil || *r.RunID != run {
			return errTakenOver
		}
		change(r, u)
		return nil
	}, events...)
}

// step does the next step, and says whether there may be more to do right away.
func (b *Backends) step(ctx context.Context, id, run string) (more bool, err error) {
	r, err := b.db.StorageBackend.Get(ctx, id)
	if ent.IsNotFound(err) {
		return false, notFound(id)
	}
	if err != nil {
		return false, err
	}
	t, known := b.typeOf(r.Type)
	if State(r.State) == StateDeprovisioning {
		return b.undo(ctx, t, known, r, run)
	}
	if !known {
		return false, b.mine(ctx, id, run, func(_ *ent.StorageBackend, u *ent.StorageBackendUpdate) { release(u) })
	}
	var e audit.Event
	i := current(t, r)
	if i < 0 {
		return false, b.mine(ctx, id, run, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) {
			e = event(audit.StorageConnected, r)
			release(u.SetState(string(StateConnected)).SetProblem("").SetArrived(nil).SetCheckedAt(b.now().UTC()))
		}, &e)
	}
	step := t.Steps[i]
	if r.ByHand && step.byHand != nil {
		return false, b.mine(ctx, id, run, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) {
			s := stepOf(r.Steps, step.ID)
			s.State = string(StepByHand)
			release(u.SetSteps(withStep(r.Steps, s)))
		})
	}

	var w *Work[map[string]string]
	err = b.mine(ctx, id, run, func(now *ent.StorageBackend, u *ent.StorageBackendUpdate) {
		r = now
		s := stepOf(r.Steps, step.ID)
		started := b.now().UTC()
		s.State, s.Message, s.StartedAt, s.EndedAt, s.WaitUntil = string(StepRunning), "", &started, nil, nil
		if s.Results == nil {
			s.Attempt++ // and not the second half of one that waited
			s.Results = map[string]string{}
		}
		w = &Work[map[string]string]{Attempt: s.Attempt, own: s.Results, arrived: r.Arrived, warnings: new([]string)}
		u.SetSteps(withStep(r.Steps, s))
	})
	if err != nil {
		return false, err
	}
	if w.On, err = b.on(r); err == nil {
		err = attempt(ctx, func(ctx context.Context) error { return t.do[i](ctx, w) })
	}
	stopped := ctx.Err() != nil

	// Also when ctx is over: otherwise the step would count as running for a while.
	saving, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	saved := b.mine(saving, id, run, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) {
		more = false
		s := stepOf(r.Steps, step.ID)
		s.Results, s.Warnings = w.own, *w.warnings
		ended := b.now().UTC()
		var wait Wait
		switch {
		case err == nil:
			s.State, s.EndedAt = string(StepDone), &ended
			e = stepped(r, step.Title, "")
			more = !stopped
			if stopped {
				release(u)
			}
		case stopped:
			s.State = string(StepPending) // for the next run
			release(u)
		case errors.Is(err, ErrByHand) && step.byHand != nil:
			s.State, s.Results = string(StepByHand), nil
			release(u)
		case errors.As(err, &wait) && len(r.Arrived) > len(w.arrived):
			// It was faster than this.
			s.State, more = string(StepPending), true
		case errors.As(err, &wait):
			until := ended.Add(wait.AtMost)
			s.State, s.Message, s.Otherwise, s.WaitUntil = string(StepWaiting), wait.For, wait.Otherwise, &until
			release(u)
		default:
			s.State, s.EndedAt = string(StepFailed), &ended
			s.Message, s.Results = clean(err, secretsIn(t.Fields, w.Settings)), nil
			e = stepped(r, step.Title, s.Message)
			release(u.SetState(string(StateProvisioningFailed)))
			log.Printf("storage: setting up the backend %s failed at the step %q: %s", id, step.Title, s.Message)
		}
		u.SetSteps(withStep(r.Steps, s))
	}, &e)
	if saved == nil && stopped {
		saved = context.Cause(ctx)
	}
	return more, saved
}

// stepped is a step of setting up or removing a backend that ended, with what went wrong if
// something did.
func stepped(r *ent.StorageBackend, title, problem string) audit.Event {
	e := event(audit.StorageStep, r)
	e.Details["step"] = title
	if problem != "" {
		e.Outcome, e.Reason = audit.Failed, problem
	}
	return e
}

// toUndo returns the steps of the teardown that have something to undo: what a worker
// began to make, and not what an administrator did.
func toUndo(t Type, r *ent.StorageBackend) []Undo {
	return slices.DeleteFunc(slices.Clone(t.undo), func(u Undo) bool { return stepOf(r.Steps, u.Undoes).Attempt == 0 })
}

// undo does the next step of a removal, and says whether there is more to do.
func (b *Backends) undo(ctx context.Context, t Type, known bool, r *ent.StorageBackend, run string) (more bool, err error) {
	if !known {
		return false, b.mine(ctx, r.ID, run, func(_ *ent.StorageBackend, u *ent.StorageBackendUpdate) {
			release(u.SetState(string(StateDeprovisioningFailed)).SetProblem("This version of the server doesn't know the type " + t.Name + ", so it can't clean up."))
		})
	}
	todo := toUndo(t, r)
	i := slices.IndexFunc(todo, func(u Undo) bool { return StepState(stepOf(r.Teardown, u.ID).State) != StepDone })
	if i < 0 {
		return false, b.forget(ctx, r, storagebackend.RunID(run))
	}
	err = b.mine(ctx, r.ID, run, func(now *ent.StorageBackend, u *ent.StorageBackendUpdate) {
		r = now
		s, started := stepOf(r.Teardown, todo[i].ID), b.now().UTC()
		s.State, s.Message, s.StartedAt, s.EndedAt = string(StepRunning), "", &started, nil
		s.Attempt++
		u.SetTeardown(withStep(r.Teardown, s))
	})
	if err != nil {
		return false, err
	}
	on, err := b.on(r)
	if err == nil {
		err = attempt(ctx, func(ctx context.Context) error { return todo[i].do(ctx, on) })
	}
	stopped := ctx.Err() != nil
	saving, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	var e audit.Event
	saved := b.mine(saving, r.ID, run, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) {
		s, ended := stepOf(r.Teardown, todo[i].ID), b.now().UTC()
		more = err == nil && !stopped
		switch {
		case err == nil:
			s.State, s.EndedAt = string(StepDone), &ended
			e = stepped(r, todo[i].Title, "")
		case stopped:
			s.State = string(StepPending)
		default:
			s.State, s.EndedAt, s.Message = string(StepFailed), &ended, clean(err, secretsIn(t.Fields, on.Settings))
			e = stepped(r, todo[i].Title, s.Message)
			u.SetState(string(StateDeprovisioningFailed)).SetProblem("")
			log.Printf("storage: removing the backend %s failed at the step %q: %s", r.ID, todo[i].Title, s.Message)
		}
		if !more {
			release(u)
		}
		u.SetTeardown(withStep(r.Teardown, s))
	}, &e)
	if saved == nil && stopped {
		saved = context.Cause(ctx)
	}
	return more, saved
}

// forget removes a backend from the table, if it still is as expected.
func (b *Backends) forget(ctx context.Context, r *ent.StorageBackend, still ...predicate.StorageBackend) error {
	// First, so that it isn't left behind if this fails half way.
	if err := b.manager.queues.Unregister(ctx, queue.Owner{Kind: r.Type, ID: r.ID}); err != nil {
		return err
	}
	err := b.db.WithTx(ctx, func(tx *ent.Tx) error {
		n, err := tx.StorageBackend.Delete().Where(append(still, storagebackend.ID(r.ID))...).Exec(ctx)
		if err == nil && n == 0 {
			return errChanged
		}
		audit.InTx(ctx, tx, event(audit.StorageRemoved, r))
		return err
	})
	if err == nil {
		b.Changed()
	}
	return err
}

// Remove starts to remove a backend that holds nothing. What the setup made at the
// provider is undone first.
func (b *Backends) Remove(ctx context.Context, id string) error {
	nothing := false
	var e audit.Event
	err := b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		t, _ := b.typeOf(r.Type)
		if ready(r) {
			if err := b.isEmpty(ctx, r); err != nil {
				return err
			}
		} else if err := b.standsStill(t, r); err != nil {
			return err
		}
		teardown := []schema.StorageStep{}
		for _, undo := range toUndo(t, r) {
			teardown = append(teardown, schema.StorageStep{ID: undo.ID, State: string(StepPending)})
		}
		nothing = len(teardown) == 0
		u.SetTeardown(teardown).SetArrived(nil).SetProblem("").SetState(string(StateDeprovisioning))
		e = event(audit.StorageRemovalStarted, r)
		return nil
	}, &e)
	if err != nil {
		return err
	}
	if nothing {
		return b.Provision(ctx, id) // which only has to forget it
	}
	b.request(ctx, id)
	return nil
}

// isEmpty returns an error unless a backend that was set up has no files, and can't get
// any.
func (b *Backends) isEmpty(ctx context.Context, r *ent.StorageBackend) error {
	if r.Enabled {
		return fmt.Errorf("%w: disable it first", apperr.ErrConflict)
	}
	if active(r.Move) {
		return fmt.Errorf("%w: its files are still being moved", apperr.ErrConflict)
	}
	holds, err := b.manager.chunkStore.AnyIn(ctx, r.ID, "")
	if err != nil {
		return fmt.Errorf("failed to look for files in the storage backend: %w", err)
	}
	if holds {
		return fmt.Errorf("%w: there are still files in it", apperr.ErrConflict)
	}
	if r.UploadsUntil != nil {
		if left := r.UploadsUntil.Sub(b.now()); left > 0 {
			return fmt.Errorf("%w: uploads to it that began before may still end. Try again in %d hours", apperr.ErrConflict, int(left.Hours())+1)
		}
	}
	return nil
}

// RemoveAnyway removes a backend whose removal failed. Status.Leaves says what that leaves
// behind at the provider.
func (b *Backends) RemoveAnyway(ctx context.Context, id string) error {
	r, err := b.db.StorageBackend.Get(ctx, id)
	if ent.IsNotFound(err) {
		return notFound(id)
	}
	if err != nil {
		return err
	}
	if State(r.State) != StateDeprovisioningFailed {
		return fmt.Errorf("%w: this is only possible once removing it has failed", apperr.ErrConflict)
	}
	return b.forget(ctx, r, storagebackend.Version(r.Version))
}

// release lets the next run start.
func release(u *ent.StorageBackendUpdate) { u.ClearRunID().ClearRunningUntil() }

// attempt turns a panic into an error, so that it is shown like any other.
func attempt(ctx context.Context, do func(context.Context) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("storage: a step of the setup panicked\n%s", debug.Stack())
			err = errors.New("something went wrong in the server, and its log says what")
		}
	}()
	return do(ctx)
}

// testArrived notes a test object that storage reported, and goes on with the step that
// waits for it.
func (b *Backends) testArrived(ctx context.Context, id, path string) error {
	waiting := false
	err := b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		waiting = false
		if State(r.State) != StateProvisioning || slices.Contains(r.Arrived, path) {
			return errNothing
		}
		u.SetArrived(append(slices.Clone(r.Arrived), path))
		if t, known := b.typeOf(r.Type); known {
			if i := current(t, r); i >= 0 {
				if s := stepOf(r.Steps, t.Steps[i].ID); StepState(s.State) == StepWaiting {
					waiting, s.State = true, string(StepPending)
					u.SetSteps(withStep(r.Steps, s))
				}
			}
		}
		return nil
	})
	if errors.Is(err, errNothing) || errors.Is(err, apperr.ErrNotFound) {
		return nil
	}
	if err == nil && waiting {
		b.request(ctx, id)
	}
	return err
}

var errNothing = errors.New("there is nothing to do")

// CompleteStep says that an administrator did a step by hand, and what it produced. If
// the step has to check or use that, it does so first.
func (b *Backends) CompleteStep(ctx context.Context, id, stepID string, entered map[string]string) error {
	waiting := func(r *ent.StorageBackend) (Type, int, error) {
		t, _ := b.typeOf(r.Type)
		i := current(t, r)
		if State(r.State) != StateProvisioning || i < 0 || t.Steps[i].ID != stepID || StepState(stepOf(r.Steps, stepID).State) != StepByHand {
			return t, i, fmt.Errorf("%w: this step isn't waiting for you", apperr.ErrConflict)
		}
		return t, i, nil
	}
	r, err := b.db.StorageBackend.Get(ctx, id)
	if ent.IsNotFound(err) {
		return notFound(id)
	}
	if err != nil {
		return err
	}
	t, i, err := waiting(r)
	if err != nil {
		return err
	}
	if t.Steps[i].Webhook && len(r.WebhookTokens) == 0 {
		return fmt.Errorf("%w: create a token for the storage first", apperr.ErrInvalid)
	}
	fields := t.Steps[i].Enter
	if err := form.Check(fields, entered); err != nil {
		return err
	}
	// A secret is only for the step, and never saved here.
	shown, _ := form.Split(fields, entered)
	w := &Work[map[string]string]{Attempt: 1, Entered: entered, own: maps.Clone(shown), warnings: new([]string)}
	if t.entered[i] != nil {
		if w.On, err = b.on(r); err != nil {
			return err
		}
		trying, cancel := context.WithTimeout(ctx, tryTimeout)
		defer cancel()
		if err := attempt(trying, func(ctx context.Context) error { return t.entered[i](ctx, w) }); err != nil {
			secret := append(secretsIn(t.Fields, w.Settings), secretsIn(fields, entered)...)
			return fmt.Errorf("%w: %s", apperr.ErrInvalid, clean(err, secret))
		}
	}
	var e audit.Event
	err = b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		if _, _, err := waiting(r); err != nil {
			return err
		}
		s, now := stepOf(r.Steps, stepID), b.now().UTC()
		s.State, s.EndedAt, s.Results, s.Entered, s.Warnings = string(StepDone), &now, w.own, shown, *w.warnings
		u.SetSteps(withStep(r.Steps, s))
		e = stepped(r, t.Steps[i].Title, "")
		return nil
	}, &e)
	if err == nil {
		b.request(ctx, id)
	}
	return err
}

// Retry goes on with the setup from a step: the one that failed or waits, which is also
// meant if it is empty, or one before that. A removal that failed goes on where it was.
func (b *Backends) Retry(ctx context.Context, id, stepID string) error {
	var e audit.Event
	err := b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		t, _ := b.typeOf(r.Type)
		e = event(audit.StorageRetried, r)
		if State(r.State) == StateDeprovisioningFailed && stepID == "" {
			u.SetState(string(StateDeprovisioning)).SetProblem("")
			return nil
		}
		if err := b.standsStill(t, r); err != nil {
			return err
		}
		at := current(t, r)
		from := at
		if stepID != "" {
			from = slices.IndexFunc(t.Steps, func(s Step) bool { return s.ID == stepID })
		}
		if from < 0 || from > at {
			return fmt.Errorf("%w: the setup can't start again there", apperr.ErrInvalid)
		}
		e.Details["step"] = t.Steps[from].Title
		steps := slices.Clone(r.Steps)
		for _, step := range t.Steps[from:] {
			for i := range steps {
				if steps[i].ID == step.ID {
					// What was typed is offered again.
					steps[i] = schema.StorageStep{ID: step.ID, State: string(StepPending), Attempt: steps[i].Attempt, Entered: steps[i].Entered}
				}
			}
		}
		u.SetSteps(steps).SetArrived(nil).SetState(string(StateProvisioning))
		return nil
	}, &e)
	if err == nil {
		b.request(ctx, id)
	}
	return err
}

// Reconfigure changes the settings of a backend that isn't set up yet, and starts from
// the first step. A secret that is left empty stays what it was. What was already made
// at the provider has to stay in reach, so that it can be undone.
func (b *Backends) Reconfigure(ctx context.Context, id string, settings map[string]string, byHand bool) error {
	var e audit.Event
	err := b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		t, _ := b.typeOf(r.Type)
		if err := b.standsStill(t, r); err != nil {
			return err
		}
		kept, err := b.openSecrets(r)
		if err != nil {
			return err
		}
		all := form.Keep(t.Fields, settings, kept)
		if err := form.Check(t.Fields, all); err != nil {
			return err
		}
		if byHand && !t.ByHand() {
			return fmt.Errorf("%w: nothing has to be done by hand for this type", apperr.ErrInvalid)
		}
		if len(toUndo(t, r)) > 0 {
			moved := byHand && !r.ByHand
			for _, f := range t.Fields {
				moved = moved || f.Place && all[f.Name] != r.Settings[f.Name]
			}
			if moved {
				return fmt.Errorf("%w: a part of it is set up there already. Remove this storage and add it again instead", apperr.ErrConflict)
			}
		}
		steps := slices.Clone(r.Steps)
		for i, s := range steps {
			steps[i] = schema.StorageStep{ID: s.ID, State: string(StepPending), Attempt: s.Attempt}
		}
		shown, secret := form.Split(t.Fields, all)
		sealed, err := b.keys.SealValues(secret, id)
		if err != nil {
			return err
		}
		u.SetSettings(shown).SetSecrets(sealed).SetByHand(byHand).
			SetSteps(steps).SetArrived(nil).SetState(string(StateProvisioning))
		e = event(audit.StorageReconfigured, r)
		changes(e.Details, t.Fields, r.Settings, shown, settings)
		return nil
	}, &e)
	if err == nil {
		b.request(ctx, id)
	}
	return err
}

// standsStill returns an error unless a setup failed or waits.
func (b *Backends) standsStill(t Type, r *ent.StorageBackend) error {
	switch {
	case ready(r):
		return fmt.Errorf("%w: it is set up already", apperr.ErrConflict)
	case State(r.State) == StateDeprovisioning || State(r.State) == StateDeprovisioningFailed:
		return fmt.Errorf("%w: it is being removed", apperr.ErrConflict)
	case State(r.State) == StateProvisioningFailed:
		return nil
	}
	if i := current(t, r); i >= 0 {
		if s := StepState(stepOf(r.Steps, t.Steps[i].ID).State); s == StepWaiting || s == StepByHand {
			return nil
		}
	}
	return fmt.Errorf("%w: a step is running, so try again once it has ended", apperr.ErrConflict)
}

// unstick ends a step that waited for too long, and asks for a run if there should be one
// and isn't. It returns when to look again at the latest.
func (b *Backends) unstick(ctx context.Context, r *ent.StorageBackend) time.Duration {
	if ready(r) {
		return b.unstickMove(ctx, rowOf(r))
	}
	t, known := b.typeOf(r.Type)
	removing := State(r.State) == StateDeprovisioning
	if !removing && (!known || State(r.State) != StateProvisioning) {
		return lookEvery
	}
	now := b.now()
	if i := current(t, r); i >= 0 && !removing {
		switch s := stepOf(r.Steps, t.Steps[i].ID); StepState(s.State) {
		case StepByHand:
			return lookEvery
		case StepWaiting:
			if s.WaitUntil == nil || now.Before(*s.WaitUntil) {
				if s.WaitUntil == nil {
					return lookEvery
				}
				return s.WaitUntil.Sub(now) + 10*time.Millisecond
			}
			var e audit.Event
			err := b.update(ctx, r.ID, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
				s, ended := stepOf(r.Steps, s.ID), now.UTC()
				if StepState(s.State) != StepWaiting || s.WaitUntil == nil || now.Before(*s.WaitUntil) {
					return errNothing
				}
				s.State, s.EndedAt, s.WaitUntil, s.Message, s.Results = string(StepFailed), &ended, nil, s.Otherwise, nil
				u.SetSteps(withStep(r.Steps, s)).SetState(string(StateProvisioningFailed))
				e = stepped(r, t.Steps[i].Title, s.Message)
				return nil
			}, &e)
			if err != nil && !errors.Is(err, errNothing) && ctx.Err() == nil {
				log.Printf("storage: %v", err)
			}
			return lookEvery
		}
	}
	if r.RunningUntil != nil && r.RunningUntil.After(now) {
		return lookEvery
	}
	if waited := now.Sub(r.UpdatedAt); waited < stuckAfter {
		return stuckAfter - waited
	}
	b.request(ctx, r.ID)
	return lookEvery
}
