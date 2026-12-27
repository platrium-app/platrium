package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// AuditDestination is where the audit log of a tenant goes. The events aren't in the database.
type AuditDestination struct{ ent.Schema }

func (AuditDestination) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (AuditDestination) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Unique().Immutable(),
		field.String("type").MaxLen(16).NotEmpty(),
		// What was typed into its form, with the secrets sealed.
		field.JSON("settings", map[string]string{}),
		field.Text("secrets").Sensitive(),
		field.Bool("enabled").Default(true),
		field.Time("last_success_at").Optional().Nillable().SchemaType(timestampType),
		// Since when nothing gets through, and why. Null while it works.
		field.Time("failing_since").Optional().Nillable().SchemaType(timestampType),
		field.String("problem").MaxLen(512).Default(""),
		// Events that were lost since it last began to fail, and from when they were.
		field.Int64("dropped").Default(0),
		field.Time("dropped_from").Optional().Nillable().SchemaType(timestampType),
		field.Time("dropped_to").Optional().Nillable().SchemaType(timestampType),
	}
}

func (AuditDestination) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("tenant", Tenant.Type).Ref("audit_destination").
			Field("tenant_id").Unique().Required().Immutable(),
	}
}
