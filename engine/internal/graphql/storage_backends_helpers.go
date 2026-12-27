package graphql

import (
	"context"
	"time"

	"platrium/internal/authz"
	"platrium/internal/infra/storage"
	"platrium/internal/notifications"
)

// storagePause collects changes that follow each other quickly.
const storagePause = 100 * time.Millisecond

func mapStorageType(t storage.Type) *StorageBackendType {
	out := &StorageBackendType{
		ID: t.Name, Title: t.Title, Description: t.Description, Fields: mapFormFields(t.Fields), CanSetUpByHand: t.ByHand(),
		Before: mapInstructions(t.Before), BeforeByHand: mapInstructions(t.BeforeByHand),
	}
	for _, s := range t.Steps {
		out.Steps = append(out.Steps, &StorageStepInfo{Key: s.ID, Title: s.Title, ByHand: s.ByHand()})
	}
	return out
}

func orNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func mapStorageBackend(b storage.Status) *StorageBackend {
	out := &StorageBackend{
		ID: b.ID, Name: b.Name, Type: b.Type.Name, TypeTitle: b.Type.Title, State: b.State, Problem: orNil(b.Problem),
		Settings:   mapFormValues(b.Settings),
		SecretsSet: append([]string{}, b.SecretsSet...), ByHand: b.ByHand, CreatedAt: b.CreatedAt,
		Steps: mapStorageSteps(b.Steps), Teardown: mapStorageSteps(b.Teardown),
		Leaves: append([]string{}, b.Leaves...), Stays: append([]string{}, b.Stays...),
	}
	if h := b.Webhook; h != nil {
		out.Webhook = &StorageWebhook{URL: h.URL, TokenCreatedAt: h.TokenCreatedAt, Replacing: h.Replacing}
	}
	if m := b.Move; m != nil {
		out.Move = &StorageMove{
			To: m.To, State: m.State, Progress: m.Progress, WaitsUntil: m.WaitsUntil, Chunks: m.Moved, Size: m.Bytes,
			Unreadable: append([]string{}, m.Unreadable...), Problem: orNil(m.Problem), RetryAt: m.RetryAt,
			StartedAt: m.StartedAt, EndedAt: m.EndedAt,
		}
	}
	return out
}

func mapInstructions(all []storage.Instruction) []*StorageInstruction {
	out := make([]*StorageInstruction, len(all))
	for i, in := range all {
		out[i] = &StorageInstruction{Text: in.Text, Code: orNil(in.Code), For: orNil(in.For)}
	}
	return out
}

func mapStorageSteps(steps []storage.StepStatus) []*StorageStep {
	out := make([]*StorageStep, len(steps))
	for i, s := range steps {
		out[i] = &StorageStep{
			Key: s.ID, Title: s.Title, State: s.State, Message: orNil(s.Message), Warnings: append([]string{}, s.Warnings...),
			StartedAt: s.StartedAt, EndedAt: s.EndedAt, WaitsUntil: s.WaitUntil, Instructions: mapInstructions(s.Instructions),
			Enter: mapFormFields(s.Enter), Webhook: s.Webhook, Entered: mapFormValues(s.Entered),
		}
	}
	return out
}

func mapStorageBackends(all []storage.Status) []*StorageBackend {
	out := make([]*StorageBackend, len(all))
	for i, b := range all {
		out[i] = mapStorageBackend(b)
	}
	return out
}

// storageBackend returns a backend after something was done with it.
func (r *Resolver) storageBackend(ctx context.Context, id string, err error) (*StorageBackend, error) {
	if err != nil {
		return nil, err
	}
	b, err := r.Backends.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return mapStorageBackend(b), nil
}

func (r *Resolver) storageBackends(ctx context.Context) ([]*StorageBackend, error) {
	all, err := r.Backends.List(ctx)
	return mapStorageBackends(all), err
}

// followStorage says right away and after every change that there may be something new,
// until ctx ends or the user may not see the storage backends any more.
func (r *Resolver) followStorage(ctx context.Context) <-chan bool {
	follower := r.Broker.Follow([]string{notifications.StorageTopic})
	out := make(chan bool, 1)
	out <- true
	go func() {
		defer close(out)
		defer follower.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-follower.Changed():
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(storagePause):
			}
			if err := r.mayManageStorage(ctx); err != nil {
				return // signed out, or no administrator any more
			}
			select {
			case <-ctx.Done():
				return
			case out <- true:
			}
		}
	}()
	return out
}

// mayManageStorage checks a connection that has been open for a while.
func (r *Resolver) mayManageStorage(ctx context.Context) error {
	if err := r.SignedIn(ctx); err != nil {
		return err
	}
	_, err := r.Requires(ctx, nil, func(context.Context) (any, error) { return nil, nil }, authz.PermStorageBackendsManage)
	return err
}
