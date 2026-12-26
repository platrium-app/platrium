package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
)

// ScheduledJob is a job that runs at set times. It has one row per job, which
// every run changes, and is what lets only one worker take each planned time. The
// queue only says that a run is due: this row decides whether it starts. It is no
// history: it knows the latest run, and the log knows the earlier ones.
//
// Its ID is the name of the job.
type ScheduledJob struct{ ent.Schema }

func (ScheduledJob) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}} }

func (ScheduledJob) Fields() []ent.Field {
	return []ent.Field{
		// The latest planned time that a worker published. It only moves forward, and
		// is empty before the first.
		field.Time("planned_at").Optional().Nillable().SchemaType(timestampType),
		// The run that is waiting to start, if there is one. Its message is in the queue
		// of the job's group, and any other message is out of date.
		field.String("waiting_run_id").MaxLen(idLen).Optional().Nillable().SchemaType(idType),
		// The args of that run, as JSON.
		field.Bytes("waiting_args").Optional().Nillable(),
		// Identifies the latest run, so that an older one can't write about it.
		field.String("run_id").MaxLen(idLen).Optional().Nillable().SchemaType(idType),
		// Set while the job runs, and moved on by the worker that runs it. Once it
		// has passed, that worker counts as crashed.
		field.Time("running_until").Optional().Nillable().SchemaType(timestampType),
		field.Time("started_at").Optional().Nillable().SchemaType(timestampType),
		// These are about the latest run that ended. One that crashed never did,
		// which leaves finished_at before started_at, or empty.
		field.Time("finished_at").Optional().Nillable().SchemaType(timestampType),
		field.Text("error").Optional().Nillable(),
		// What the job said it did, in a sentence or two.
		field.Text("result").Optional().Nillable(),
	}
}
