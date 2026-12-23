package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Queue says that a queue exists and which job handles its messages, which is how
// workers find out what to read. The messages are never here.
//
// Queues belong to the installation and not to a tenant. There are no credentials
// here either: those are settings of the driver or of whatever the queue is for.
type Queue struct{ ent.Schema }

func (Queue) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}} }

func (Queue) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").MaxLen(nameLen).NotEmpty().Immutable().SchemaType(binaryType(nameLen)),
		field.String("driver").MaxLen(32).NotEmpty().Immutable(),
		// Where the driver finds it, such as a URL. Empty for a queue that this server
		// made, whose name is enough.
		field.Text("address").Default(""),
		// The name of the job. Empty if no job reads this queue.
		field.String("job").MaxLen(idLen).Default(""),
		// How to turn a message into the job's args, and what sent it. Empty if the
		// messages are the args.
		field.String("format").MaxLen(idLen).Default(""),
		field.String("source_id").MaxLen(idLen).Default("").SchemaType(idType),
		field.Time("created_at").Default(utcNow).Immutable().SchemaType(timestampType),
	}
}

func (Queue) Indexes() []ent.Index {
	return []ent.Index{index.Fields("name", "driver").Unique()}
}
