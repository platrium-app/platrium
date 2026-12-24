package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ConfidentialityTag is something a tenant calls its files, such as "Internal". An item
// has at most one of its own, and also counts as what the folders it is in are.
type ConfidentialityTag struct{ ent.Schema }

func (ConfidentialityTag) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (ConfidentialityTag) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		field.String("name").MaxLen(nameLen).NotEmpty(),
		// Lowercased, so that names are unique whatever their case on every backend.
		field.String("name_key").MaxLen(nameLen).NotEmpty(),
		field.String("description").MaxLen(1000).Default(""),
		field.String("color").MaxLen(16).NotEmpty(),
		// The higher, the more confidential.
		field.Int("level"),
	}
}

func (ConfidentialityTag) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("tenant", Tenant.Type).Ref("confidentiality_tags").
			Field("tenant_id").Unique().Required().Immutable(),
		// Deleting a tag takes it off everything.
		edge.To("items", DriveItem.Type).
			Annotations(entsql.OnDelete(entsql.SetNull)),
	}
}

func (ConfidentialityTag) Indexes() []ent.Index {
	return []ent.Index{index.Fields("tenant_id", "name_key").Unique()}
}
