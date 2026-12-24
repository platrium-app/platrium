package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// DevicepushTarget is something on a device that push notifications reach. Apple gives the app
// and the part that shows our files in Finder a token each.
type DevicepushTarget struct{ ent.Schema }

func (DevicepushTarget) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (DevicepushTarget) Fields() []ent.Field {
	return []ent.Field{
		field.String("device_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		// See the devicepush package for both.
		field.String("purpose").MaxLen(32).NotEmpty().Immutable(),
		field.String("transport").MaxLen(32).NotEmpty(),
		field.String("token").MaxLen(1024).NotEmpty().Sensitive(),
		// What the device calls the account, for a file provider.
		field.String("domain").MaxLen(128).Default(""),
	}
}

func (DevicepushTarget) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("device", Device.Type).Ref("devicepush_targets").
			Field("device_id").Unique().Required().Immutable(),
	}
}

func (DevicepushTarget) Indexes() []ent.Index {
	return []ent.Index{index.Fields("device_id", "purpose").Unique()}
}

// DriveFollower says that a device reads the change feed of a drive, or of something
// that is shared from it.
type DriveFollower struct{ ent.Schema }

func (DriveFollower) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}} }

func (DriveFollower) Fields() []ent.Field {
	return []ent.Field{
		field.String("device_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		field.String("drive_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		// The generation of the drive up to which the device read the feed.
		field.Int64("seen"),
		// The generation of the last push, and when that was. While it is above seen, the
		// device has been told and only has to read.
		field.Int64("pushed").Default(0),
		field.Time("pushed_at").Optional().Nillable().SchemaType(timestampType),
	}
}

func (DriveFollower) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("device", Device.Type).Ref("followed").
			Field("device_id").Unique().Required().Immutable(),
		edge.From("drive", Drive.Type).Ref("followers").
			Field("drive_id").Unique().Required().Immutable(),
	}
}

func (DriveFollower) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("drive_id", "device_id").Unique(),
		index.Fields("device_id"),
	}
}
