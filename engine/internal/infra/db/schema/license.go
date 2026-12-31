package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
)

// License is the license of the whole installation. There is no row before somebody asks for
// one, and only one after that, whose ID is always the same.
type License struct{ ent.Schema }

func (License) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (License) Fields() []ent.Field {
	return []ent.Field{
		// The key that the license is for. Sealed with secrets.Keyring (enc:v1:...), bound
		// to the ID of the cluster.
		field.Text("installation_key").NotEmpty().Sensitive().Immutable(),
		// The license as it was issued. Its signature is checked whenever it is read, so
		// nothing here can be changed by hand. Empty until there is one.
		field.Text("text").Optional(),
		// Since when there are more users than it allows.
		field.Time("over_limit_since").Optional().Nillable().SchemaType(timestampType),
	}
}

func (License) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "license"}}
}
