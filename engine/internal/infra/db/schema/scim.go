package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ScimConnection lets an identity provider manage its users and groups by itself. A provider
// without one can't. Only the SHA-256 of its token is stored.
type ScimConnection struct{ ent.Schema }

func (ScimConnection) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (ScimConnection) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		field.String("idp_id").MaxLen(idLen).SchemaType(idType).Immutable().Unique(),
		field.String("token_hash").MaxLen(64).SchemaType(binaryType(64)).NotEmpty().Unique().Sensitive(),
		// First characters of the token, safe to show in the UI.
		field.String("token_prefix").MaxLen(16),
		field.Time("token_created_at").Default(utcNow).SchemaType(timestampType),
		field.Time("last_used_at").Optional().Nillable().SchemaType(timestampType),
	}
}

func (ScimConnection) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("idp", IdpProvider.Type).Ref("scim_connection").
			Field("idp_id").Unique().Required().Immutable(),
	}
}

func (ScimConnection) Indexes() []ent.Index {
	return []ent.Index{index.Fields("tenant_id")}
}

// ScimUser is what an identity provider said about one of its users. A user who only signed
// in has none.
type ScimUser struct{ ent.Schema }

func (ScimUser) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (ScimUser) Fields() []ent.Field {
	return []ent.Field{
		field.String("user_id").MaxLen(idLen).SchemaType(idType).Immutable().Unique(),
		field.String("idp_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		// The SCIM userName in lowercase, because it is the same in any case.
		field.String("user_name").MaxLen(nameLen).NotEmpty(),
		// The names and email addresses as the provider wrote them, which it reads back.
		field.JSON("attributes", map[string]any{}),
		// The user's disabled_at, if it was the provider that disabled them. If they differ, an
		// administrator did, which the provider can't undo.
		field.Time("deactivated_at").Optional().Nillable().SchemaType(timestampType),
		// When the provider deleted the user. Their account and files stay.
		field.Time("removed_at").Optional().Nillable().SchemaType(timestampType),
	}
}

func (ScimUser) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("scim").
			Field("user_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (ScimUser) Indexes() []ent.Index {
	return []ent.Index{index.Fields("idp_id", "user_name")}
}
