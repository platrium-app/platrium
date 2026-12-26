package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Queue says that a queue exists and which jobs handle its messages, which is how
// workers find out what to read. The messages are never here.
//
// Queues belong to the installation and not to a tenant.
type Queue struct{ ent.Schema }

func (Queue) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}} }

func (Queue) Fields() []ent.Field {
	return []ent.Field{
		// Made of the owner and the purpose, by the queue controller.
		field.String("name").MaxLen(nameLen).NotEmpty().Immutable().SchemaType(binaryType(nameLen)),
		field.String("driver").MaxLen(32).NotEmpty().Immutable(),
		// Who has the queue, such as a storage backend: what kind of thing that is, and
		// which one.
		field.String("owner_kind").MaxLen(32).NotEmpty().Immutable(),
		field.String("owner_id").MaxLen(idLen).NotEmpty().Immutable().SchemaType(idType),
		field.String("purpose").MaxLen(idLen).NotEmpty().Immutable(),
		// Whether somebody else made it, and this server only reads it.
		field.Bool("external").Default(false),
		// What the driver has to know about the queue, such as its URL. Each driver has
		// its own. There are never credentials here: administrators see these, and those
		// are settings.
		field.JSON("attributes", map[string]string{}).Optional(),
		// The Job Group whose jobs handle the messages. Empty if none does.
		field.String("job_group").MaxLen(idLen).Default(""),
		field.Time("created_at").Default(utcNow).Immutable().SchemaType(timestampType),
	}
}

func (Queue) Indexes() []ent.Index {
	return []ent.Index{index.Fields("name", "driver").Unique()}
}
