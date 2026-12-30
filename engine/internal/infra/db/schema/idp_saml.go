package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// IdpSAMLConfig is the SAML settings of an identity provider. What else there is to know
// about the provider, such as its certificates, is in its metadata.
type IdpSAMLConfig struct{ ent.Schema }

func (IdpSAMLConfig) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (IdpSAMLConfig) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		field.String("idp_id").MaxLen(idLen).SchemaType(idType).Immutable().Unique(),
		// What the provider calls itself. New metadata has to be of the same one.
		field.String("entity_id").MaxLen(1024).NotEmpty().Immutable(),
		// Where the metadata is read again from time to time. Empty if somebody entered it.
		field.String("metadata_url").MaxLen(2048).Default(""),
		field.Text("metadata").NotEmpty(),
		field.Time("metadata_read_at").Default(utcNow).SchemaType(timestampType),
		// Which attributes hold what. Empty means the NameID and the usual names.
		field.String("subject_attribute").MaxLen(nameLen).Default(""),
		field.String("email_attribute").MaxLen(nameLen).Default(""),
		field.String("name_attribute").MaxLen(nameLen).Default(""),
		// What Platrium signs with and providers encrypt for. The key is sealed with
		// secrets.Keyring (enc:v1:...), bound to idp_id.
		field.Text("private_key").NotEmpty().Sensitive(),
		field.Bytes("certificate").NotEmpty(),
	}
}

func (IdpSAMLConfig) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("idp", IdpProvider.Type).Ref("saml_config").
			Field("idp_id").Unique().Required().Immutable(),
	}
}

func (IdpSAMLConfig) Indexes() []ent.Index {
	return []ent.Index{index.Fields("tenant_id")}
}

func (IdpSAMLConfig) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "idp_saml_configs"}}
}
