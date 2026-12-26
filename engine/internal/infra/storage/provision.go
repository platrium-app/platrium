package storage

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"slices"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/apperr"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/storagebackend"
	"platrium/internal/infra/db/schema"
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

// Provision goes on with setting a backend up, from the first step that isn't done. It
// returns once the backend is connected, a step failed, or one has to wait for the
// storage or an administrator. That is all saved, so an error only means that it should
// be called again.
//
// It may be called at any time and any number of times: one run works on a backend at
// once.
func (b *Backends) Provision(ctx context.Context, id string) error {
	run, now := nanoid.Must(), b.now().UTC()
	n, err := b.db.StorageBackend.Update().
		Where(
			storagebackend.ID(id), storagebackend.State(string(StateProvisioning)),
			storagebackend.Or(storagebackend.RunningUntilIsNil(), storagebackend.RunningUntilLTE(now)),
		).
		SetRunID(run).SetRunningUntil(now.Add(b.lease)).AddVersion(1).Save(ctx)
	if err != nil || n == 0 {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go b.renew(ctx, cancel, id, run)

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

// renew keeps saying that a run is alive until ctx is done.
func (b *Backends) renew(ctx context.Context, cancel context.CancelCauseFunc, id, run string) {
	ticker := time.NewTicker(b.lease / 3)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		n, err := b.db.StorageBackend.Update().Where(storagebackend.ID(id), storagebackend.RunID(run)).
			SetRunningUntil(b.now().UTC().Add(b.lease)).Save(ctx)
		if err == nil && n == 0 {
			cancel(errTakenOver)
			return
		}
	}
}

// mine is update for the run that is in charge.
func (b *Backends) mine(ctx context.Context, id, run string, change func(*ent.StorageBackend, *ent.StorageBackendUpdate)) error {
	return b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		if r.RunID == nil || *r.RunID != run {
			return errTakenOver
		}
		change(r, u)
		return nil
	})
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
	if !known {
		return false, b.mine(ctx, id, run, func(_ *ent.StorageBackend, u *ent.StorageBackendUpdate) { release(u) })
	}
	i := current(t, r)
	if i < 0 {
		return false, b.mine(ctx, id, run, func(_ *ent.StorageBackend, u *ent.StorageBackendUpdate) {
			release(u.SetState(string(StateConnected)).SetProblem("").SetArrived(nil).SetCheckedAt(b.now().UTC()))
		})
	}
	step := t.Steps[i]
	if r.ByHand && step.byHand != nil {
		return false, b.mine(ctx, id, run, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) {
			s := stepOf(r, step.ID)
			s.State = string(StepByHand)
			release(u.SetSteps(withStep(r, s)))
		})
	}

	var w *Work[map[string]string]
	err = b.mine(ctx, id, run, func(now *ent.StorageBackend, u *ent.StorageBackendUpdate) {
		r = now
		s := stepOf(r, step.ID)
		started := b.now().UTC()
		s.State, s.Message, s.StartedAt, s.EndedAt, s.WaitUntil = string(StepRunning), "", &started, nil, nil
		if s.Results == nil {
			s.Attempt++ // and not the second half of one that waited
			s.Results = map[string]string{}
		}
		w = &Work[map[string]string]{Attempt: s.Attempt, own: s.Results, arrived: r.Arrived}
		u.SetSteps(withStep(r, s))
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
		s := stepOf(r, step.ID)
		s.Results = w.own
		ended := b.now().UTC()
		var wait Wait
		switch {
		case err == nil:
			s.State, s.EndedAt = string(StepDone), &ended
			more = !stopped
			if stopped {
				release(u)
			}
		case stopped:
			s.State = string(StepPending) // for the next run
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
			s.Message, s.Results = clean(err, t, w.Settings), nil
			release(u.SetState(string(StateProvisioningFailed)))
			log.Printf("storage: setting up the backend %s failed at the step %q: %s", id, step.Title, s.Message)
		}
		u.SetSteps(withStep(r, s))
	})
	if saved == nil && stopped {
		saved = context.Cause(ctx)
	}
	return more, saved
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
				if s := stepOf(r, t.Steps[i].ID); StepState(s.State) == StepWaiting {
					waiting, s.State = true, string(StepPending)
					u.SetSteps(withStep(r, s))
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

// CompleteStep says that an administrator did a step by hand, and what it produced.
func (b *Backends) CompleteStep(ctx context.Context, id, stepID string, entered map[string]string) error {
	err := b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		t, _ := b.typeOf(r.Type)
		i := current(t, r)
		if State(r.State) != StateProvisioning || i < 0 || t.Steps[i].ID != stepID || StepState(stepOf(r, stepID).State) != StepByHand {
			return fmt.Errorf("%w: this step isn't waiting for you", apperr.ErrConflict)
		}
		if err := checkValues(t.Steps[i].Enter, entered); err != nil {
			return err
		}
		s, now := stepOf(r, stepID), b.now().UTC()
		s.State, s.EndedAt, s.Results, s.Entered = string(StepDone), &now, entered, entered
		u.SetSteps(withStep(r, s))
		return nil
	})
	if err == nil {
		b.request(ctx, id)
	}
	return err
}

// Retry goes on with the setup from a step: the one that failed or waits, which is also
// meant if it is empty, or one before that.
func (b *Backends) Retry(ctx context.Context, id, stepID string) error {
	err := b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		t, _ := b.typeOf(r.Type)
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
	})
	if err == nil {
		b.request(ctx, id)
	}
	return err
}

// Reconfigure changes the settings of a backend that isn't set up yet, and starts from
// the first step. A secret that is left empty stays what it was.
func (b *Backends) Reconfigure(ctx context.Context, id string, settings map[string]string, byHand bool) error {
	err := b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		t, _ := b.typeOf(r.Type)
		if err := b.standsStill(t, r); err != nil {
			return err
		}
		kept, err := b.openSecrets(r)
		if err != nil {
			return err
		}
		all := map[string]string{}
		for name, value := range settings {
			if value == "" && kept[name] != "" {
				value = kept[name]
			}
			all[name] = value
		}
		if err := t.fits(all); err != nil {
			return err
		}
		if byHand && !t.ByHand() {
			return fmt.Errorf("%w: nothing has to be done by hand for this type", apperr.ErrInvalid)
		}
		shown, secret := t.split(all)
		sealed, err := b.seal(id, secret)
		if err != nil {
			return err
		}
		u.SetSettings(shown).SetSecrets(sealed).SetByHand(byHand).
			SetSteps(nil).SetArrived(nil).SetState(string(StateProvisioning))
		return nil
	})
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
	case State(r.State) == StateProvisioningFailed:
		return nil
	}
	if i := current(t, r); i >= 0 {
		if s := StepState(stepOf(r, t.Steps[i].ID).State); s == StepWaiting || s == StepByHand {
			return nil
		}
	}
	return fmt.Errorf("%w: a step is running, so try again once it has ended", apperr.ErrConflict)
}

// unstick ends a step that waited for too long, and asks for a run if there should be one
// and isn't. It returns when to look again at the latest.
func (b *Backends) unstick(ctx context.Context, r *ent.StorageBackend) time.Duration {
	t, known := b.typeOf(r.Type)
	if !known || State(r.State) != StateProvisioning {
		return lookEvery
	}
	now := b.now()
	if i := current(t, r); i >= 0 {
		switch s := stepOf(r, t.Steps[i].ID); StepState(s.State) {
		case StepByHand:
			return lookEvery
		case StepWaiting:
			if s.WaitUntil == nil || now.Before(*s.WaitUntil) {
				if s.WaitUntil == nil {
					return lookEvery
				}
				return s.WaitUntil.Sub(now) + 10*time.Millisecond
			}
			err := b.update(ctx, r.ID, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
				s, ended := stepOf(r, s.ID), now.UTC()
				if StepState(s.State) != StepWaiting || s.WaitUntil == nil || now.Before(*s.WaitUntil) {
					return errNothing
				}
				s.State, s.EndedAt, s.WaitUntil, s.Message, s.Results = string(StepFailed), &ended, nil, s.Otherwise, nil
				u.SetSteps(withStep(r, s)).SetState(string(StateProvisioningFailed))
				return nil
			})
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
