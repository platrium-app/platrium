package graphql

import (
	"maps"
	"slices"

	"platrium/internal/infra/queue"
)

func (r *Resolver) mapQueue(q queue.Registered) *WorkerQueue {
	out := &WorkerQueue{
		ID:         q.ID,
		Name:       q.Name(),
		OwnerKind:  q.Owner.Kind,
		OwnerID:    q.Owner.ID,
		Backend:    q.Driver,
		External:   q.External,
		Attributes: []*QueueAttribute{},
		KeyFields:  mapFormFields(r.Queues.KeyFields(q.Registration)),
		Replaced:   q.Replaced,
		Registered: q,
		CreatedAt:  q.CreatedAt,
	}
	for _, name := range slices.Sorted(maps.Keys(q.Attributes)) {
		out.Attributes = append(out.Attributes, &QueueAttribute{Name: name, Value: q.Attributes[name]})
	}
	if q.JobGroup != "" {
		out.JobGroup = &q.JobGroup
	}
	return out
}
