package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// DeletedItem says that an item was deleted for good, for clients that still know
// it. It is written in the transaction that deletes the item, and removed after a
// while (see fsops.TrimFeed). It has no foreign keys, because what it is about is
// gone.
//
// Its ID is the ID of the item.
type DeletedItem struct{ ent.Schema }

func (DeletedItem) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}} }

func (DeletedItem) Fields() []ent.Field {
	return []ent.Field{
		field.String("drive_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		// The last one the item had. Nobody could reach it any more by then.
		field.Int64("generation").Immutable(),
		field.Time("deleted_at").Default(utcNow).Immutable().SchemaType(timestampType),
	}
}

func (DeletedItem) Indexes() []ent.Index {
	return []ent.Index{
		// The change feed.
		index.Fields("drive_id", "generation", "id"),
		index.Fields("deleted_at"),
	}
}
