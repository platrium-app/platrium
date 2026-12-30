package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// IdpProvider is the protocol-agnostic definition of an identity provider
// (OIDC, SAML or LOCAL) owned by exactly one tenant: who it is and how users
// and groups arriving through it are provisioned. Protocol settings live in a
// 1:1 table per type (idp_oidc_configs, ...), so each can have typed, required
// columns.
type IdpProvider struct{ ent.Schema }

func (IdpProvider) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (IdpProvider) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		// A provider's protocol never changes: its config row belongs to it.
		field.Enum("type").Values("OIDC", "SAML", "LOCAL").Immutable(),
		field.String("name").MaxLen(nameLen).NotEmpty(),
		// A disabled provider is hidden from the login picker and refuses sign-ins;
		// its users and their data are untouched.
		field.Bool("enabled").Default(true),
		// Provisioning policy, shared by every protocol. jit_users says whether a
		// first sign-in creates the user; default_role is what they start with
		// (never an administrative role, enforced by the store); a non-empty
		// allowed_email_domains limits who may sign in.
		field.Bool("jit_users").Default(false),
		field.String("default_role").MaxLen(32).Default("MEMBER"),
		field.JSON("allowed_email_domains", []string{}).Optional(),
	}
}

func (IdpProvider) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("tenant", Tenant.Type).Ref("idp_providers").
			Field("tenant_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Restrict)),
		edge.To("users", User.Type),
		edge.To("groups", Group.Type),
		edge.To("scim_connection", ScimConnection.Type).Unique().
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("oidc_config", IdpOIDCConfig.Type).Unique().
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("saml_config", IdpSAMLConfig.Type).Unique().
			Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (IdpProvider) Indexes() []ent.Index {
	return []ent.Index{index.Fields("tenant_id")}
}

// User is an identity belonging to exactly one tenant, bound to the IdP that
// authenticated it.
type User struct{ ent.Schema }

func (User) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (User) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		field.String("idp_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		// Only the provider can change it, over SCIM.
		field.String("external_id").MaxLen(nameLen).SchemaType(binaryType(nameLen)).NotEmpty(),
		field.String("email").MaxLen(emailLen),
		field.String("display_name").MaxLen(nameLen),
		// Free-form so new roles don't need a schema change. The permissions
		// layer owns the vocabulary.
		field.String("role").MaxLen(32).Default("MEMBER"),
		// Set when an administrator disables the account; NULL while active.
		// A disabled user keeps their data and identity but cannot sign in,
		// and every credential they hold stops working at once.
		field.Time("disabled_at").SchemaType(timestampType).Optional().Nillable(),
		// Every session and token issued to the user before this moment is void.
		// It is the one place "sign this user out everywhere" lands, whatever
		// triggered it (a password reset, an identity provider's logout notice),
		// so enforcing it needs no list of sessions. NULL means none was revoked.
		field.Time("sessions_valid_after").SchemaType(timestampType).Optional().Nillable(),
		// Goes up when the user joins or leaves a group, which can open or close any
		// number of places at once. A client then lists everything again.
		field.Int64("access_seq").Default(0),
	}
}

func (User) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("tenant", Tenant.Type).Ref("users").
			Field("tenant_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Restrict)),
		edge.From("idp", IdpProvider.Type).Ref("users").
			Field("idp_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Restrict)),
		edge.To("devices", Device.Type),
		edge.To("auth_tokens", AuthToken.Type).
			Annotations(entsql.OnDelete(entsql.Restrict)),
		// owner_id is nullable (tenant-owned drives), so the foreign key must be
		// declared here with an explicit action: the default SET NULL would also
		// forbid the owner_id CHECK on MySQL and MariaDB.
		edge.To("owned_drives", Drive.Type).
			Annotations(entsql.OnDelete(entsql.Restrict)),
		edge.To("credential", LocalCredential.Type).Unique(),
		edge.To("recent_items", RecentItem.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("file_tokens", FileToken.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("file_locks", FileLock.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("scim", ScimUser.Type).Unique().
			Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (User) Indexes() []ent.Index {
	return []ent.Index{
		// One platform identity per (IdP, subject).
		index.Fields("idp_id", "external_id").Unique(),
		index.Fields("tenant_id", "email"),
		// The admin user list pages by (display name, id) within a tenant.
		index.Fields("tenant_id", "display_name", "id"),
	}
}

// Group is a set of people within a tenant. One of the LOCAL provider is managed in Platrium,
// any other mirrors a group of its IdP.
type Group struct{ ent.Schema }

func (Group) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (Group) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		field.String("idp_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		// Only the provider can change it, over SCIM.
		field.String("external_id").MaxLen(nameLen).SchemaType(binaryType(nameLen)).NotEmpty(),
		field.String("name").MaxLen(nameLen).NotEmpty(),
	}
}

func (Group) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("tenant", Tenant.Type).Ref("groups").
			Field("tenant_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Restrict)),
		edge.From("idp", IdpProvider.Type).Ref("groups").
			Field("idp_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Restrict)),
	}
}

func (Group) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("idp_id", "external_id").Unique(),
		// The admin group list pages by (name, id) within a tenant.
		index.Fields("tenant_id", "name", "id"),
	}
}

// Domain is an email domain claimed by a tenant. Names are globally unique
// and stored lowercase.
type Domain struct{ ent.Schema }

func (Domain) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (Domain) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		field.String("name").MaxLen(nameLen).NotEmpty(),
		field.Bool("is_verified").Default(false),
	}
}

func (Domain) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("tenant", Tenant.Type).Ref("domains").
			Field("tenant_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Restrict)),
	}
}

func (Domain) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("name").Unique(),
		index.Fields("tenant_id"),
	}
}

func (Domain) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"domain_name_lowercase": "name = LOWER(name)",
		}},
	}
}

// Device is a user's registered native client (iOS, macOS, Android app). It is
// created together with the AuthToken the client signs in with, and deleted
// with it.
type Device struct{ ent.Schema }

func (Device) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (Device) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		field.String("user_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		field.String("name").MaxLen(nameLen).NotEmpty(),
		// IOS, MACOS, ANDROID, ... Free-form so new platforms need no migration.
		field.String("platform").MaxLen(32).NotEmpty(),
		field.String("app_version").MaxLen(64).Default(""),
	}
}

func (Device) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("devices").
			Field("user_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Restrict)),
		// The token cascades with its device, so deleting a device signs it out.
		edge.To("token", AuthToken.Type).Unique().
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("devicepush_targets", DevicepushTarget.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("followed", DriveFollower.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Device) Indexes() []ent.Index {
	return []ent.Index{index.Fields("tenant_id", "user_id")}
}
