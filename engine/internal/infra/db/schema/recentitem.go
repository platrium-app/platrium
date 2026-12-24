package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// RecentItem is a file that a user opened or edited. Nobody else sees it.
type RecentItem struct{ ent.Schema }

func (RecentItem) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}} }

func (RecentItem) Fields() []ent.Field {
	return []ent.Field{
		field.String("user_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		field.String("item_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		// When that was last, in microseconds since 1970, and which of the two it was.
		field.Int64("at"),
		field.Bool("edited"),
	}
}

func (RecentItem) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("recent_items").
			Field("user_id").Unique().Required().Immutable(),
		edge.From("item", DriveItem.Type).Ref("recent_for").
			Field("item_id").Unique().Required().Immutable(),
	}
}

func (RecentItem) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "item_id").Unique(),
		index.Fields("user_id", "at", "id"),
	}
}
