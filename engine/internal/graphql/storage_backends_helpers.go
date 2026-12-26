package graphql

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/authz"
	"platrium/internal/infra/storage"
	"platrium/internal/notifications"
)

// storagePause collects changes that follow each other quickly.
const storagePause = 100 * time.Millisecond

func mapStorageType(t storage.Type) *StorageBackendType {
	out := &StorageBackendType{
		ID: t.Name, Title: t.Title, Description: t.Description, Fields: mapStorageFields(t.Fields), CanSetUpByHand: t.ByHand(),
	}
	for _, s := range t.Steps {
		out.Steps = append(out.Steps, &StorageStepInfo{ID: s.ID, Title: s.Title, ByHand: s.ByHand()})
	}
	return out
}

func mapStorageFields(fields []storage.Field) []*StorageField {
	out := make([]*StorageField, len(fields))
	for i, f := range fields {
		out[i] = &StorageField{
			Name: f.Name, Label: f.Label, Help: f.Help, Kind: f.Kind, Required: f.Required, Example: orNil(f.Example),
			Choices: []*StorageChoice{},
		}
		for _, c := range f.Choices {
			out[i].Choices = append(out[i].Choices, &StorageChoice{Value: c.Value, Label: c.Label})
		}
	}
	return out
}

func mapStorageValues(values map[string]string) []*StorageValue {
	out := []*StorageValue{}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		out = append(out, &StorageValue{Name: name, Value: values[name]})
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
		TakesNewFiles: b.NewFiles, CanStoreFiles: !b.Type.StoresNothing, Settings: mapStorageValues(b.Settings),
		SecretsSet: append([]string{}, b.SecretsSet...), ByHand: b.ByHand, Steps: []*StorageStep{}, CreatedAt: b.CreatedAt,
	}
	for _, s := range b.Steps {
		step := &StorageStep{
			ID: s.ID, Title: s.Title, State: s.State, Message: orNil(s.Message), Warnings: append([]string{}, s.Warnings...),
			StartedAt: s.StartedAt, EndedAt: s.EndedAt, WaitsUntil: s.WaitUntil, Instructions: []*StorageInstruction{},
			Enter: mapStorageFields(s.Enter), Entered: mapStorageValues(s.Entered),
		}
		for _, in := range s.Instructions {
			step.Instructions = append(step.Instructions, &StorageInstruction{Text: in.Text, Code: orNil(in.Code)})
		}
		out.Steps = append(out.Steps, step)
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

func storageValues(in []*StorageValueInput) (map[string]string, error) {
	out := make(map[string]string, len(in))
	for _, v := range in {
		if _, twice := out[v.Name]; twice {
			return nil, fmt.Errorf("%w: %q is there twice", apperr.ErrInvalid, v.Name)
		}
		out[v.Name] = v.Value
	}
	return out, nil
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

// followStorage sends all storage backends after every change, until ctx ends or the
// user may not see them any more.
func (r *Resolver) followStorage(ctx context.Context) (<-chan []*StorageBackend, error) {
	follower := r.Broker.Follow([]string{notifications.StorageTopic})
	first, err := r.storageBackends(ctx)
	if err != nil {
		follower.Stop()
		return nil, err
	}
	out := make(chan []*StorageBackend, 1)
	out <- first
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
			all, err := r.storageBackends(ctx)
			if err != nil {
				return // the client connects again
			}
			select {
			case <-ctx.Done():
				return
			case out <- all:
			}
		}
	}()
	return out, nil
}

// mayManageStorage checks a connection that has been open for a while.
func (r *Resolver) mayManageStorage(ctx context.Context) error {
	if err := r.SignedIn(ctx); err != nil {
		return err
	}
	_, err := r.Requires(ctx, nil, func(context.Context) (any, error) { return nil, nil }, authz.PermStorageBackendsManage)
	return err
}
