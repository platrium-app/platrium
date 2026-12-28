package graphql

import (
	"context"

	"platrium/internal/infra/storage"
)

func mapStorageType(t storage.Type) *StorageBackendType {
	out := &StorageBackendType{
		ID: t.Name, Title: t.Title, Description: t.Description, Fields: MapFormFields(t.Fields), CanSetUpByHand: t.ByHand(),
		Before: mapInstructions(t.Before), BeforeByHand: mapInstructions(t.BeforeByHand),
	}
	for _, s := range t.Steps {
		out.Steps = append(out.Steps, &StorageStepInfo{Key: s.ID, Title: s.Title, ByHand: s.ByHand()})
	}
	return out
}

func MapStoragePool(p storage.Pool) *StoragePool {
	return &StoragePool{ID: p.ID, Name: p.Name, Strategy: p.Strategy}
}

func orNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func mapStorageBackend(b storage.Status) *StorageBackend {
	out := &StorageBackend{
		ID: b.ID, Pool: b.Pool, Name: b.Name, Type: b.Type.Name, TypeTitle: b.Type.Title, State: b.State, Problem: orNil(b.Problem),
		Settings:   MapFormValues(b.Settings),
		SecretsSet: append([]string{}, b.SecretsSet...), ByHand: b.ByHand, CreatedAt: b.CreatedAt,
		Steps: mapStorageSteps(b.Steps), Teardown: mapStorageSteps(b.Teardown),
		Leaves: append([]string{}, b.Leaves...), Stays: append([]string{}, b.Stays...),
	}
	if h := b.Webhook; h != nil {
		out.Webhook = &StorageWebhook{URL: h.URL, TokenCreatedAt: h.TokenCreatedAt, Replacing: h.Replacing}
	}
	out.Move = MapStorageMove(b.Move)
	return out
}

// MapStorageMove returns nil if there is no move.
func MapStorageMove(m *storage.MoveStatus) *StorageMove {
	if m == nil {
		return nil
	}
	return &StorageMove{
		To: m.To, State: m.State, Progress: m.Progress, WaitsUntil: m.WaitsUntil, Chunks: m.Moved, Size: m.Bytes,
		Unreadable: append([]string{}, m.Unreadable...), Problem: orNil(m.Problem), RetryAt: m.RetryAt,
		StartedAt: m.StartedAt, EndedAt: m.EndedAt,
	}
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
			Enter: MapFormFields(s.Enter), Webhook: s.Webhook, Entered: MapFormValues(s.Entered),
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

// StorageBackend returns a backend after something was done with it.
func (r *Resolver) StorageBackend(ctx context.Context, id string, err error) (*StorageBackend, error) {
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
