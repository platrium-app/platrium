package audit

import (
	"maps"
	"slices"
)

// Action is what somebody did. SIEMs have rules about them, so one that exists keeps its name.
type Action string

const (
	SignIn  Action = "auth.sign_in"
	SignOut Action = "auth.sign_out"

	CredentialCreated Action = "credential.created"
	CredentialRevoked Action = "credential.revoked"
	PushChanged       Action = "credential.push_changed"

	UserCreated       Action = "user.created"
	UserRenamed       Action = "user.renamed"
	UserRoleChanged   Action = "user.role_changed"
	UserPasswordReset Action = "user.password_reset"
	UserDisabled      Action = "user.disabled"
	UserEnabled       Action = "user.enabled"

	DriveCreatorsChanged Action = "organization.drive_creators_changed"
	StorageLimitsChanged Action = "organization.storage_limits_changed"
	DriveLimitChanged    Action = "drive.limit_changed"

	TagCreated    Action = "tag.created"
	TagChanged    Action = "tag.changed"
	TagsReordered Action = "tag.reordered"
	TagDeleted    Action = "tag.deleted"

	IdpCreated  Action = "identity_provider.created"
	IdpChanged  Action = "identity_provider.changed"
	IdpEnabled  Action = "identity_provider.enabled"
	IdpDisabled Action = "identity_provider.disabled"
	IdpDeleted  Action = "identity_provider.deleted"

	AppCreated  Action = "workspace_app.created"
	AppChanged  Action = "workspace_app.changed"
	AppEnabled  Action = "workspace_app.enabled"
	AppDisabled Action = "workspace_app.disabled"
	AppDeleted  Action = "workspace_app.deleted"

	TenantCreated Action = "tenant.created"
	TenantChanged Action = "tenant.changed"

	StorageAdded          Action = "storage.added"
	StorageRenamed        Action = "storage.renamed"
	StorageReconfigured   Action = "storage.reconfigured"
	StorageStep           Action = "storage.setup_step"
	StorageRetried        Action = "storage.setup_retried"
	StorageConnected      Action = "storage.connected"
	StorageKeysChanged    Action = "storage.keys_changed"
	StorageTokenCreated   Action = "storage.webhook_token_created"
	StorageEnabled        Action = "storage.enabled"
	StorageDisabled       Action = "storage.disabled"
	StorageRemovalStarted Action = "storage.removal_started"
	StorageRemoved        Action = "storage.removed"
	MoveStarted           Action = "storage.move_started"
	MovePaused            Action = "storage.move_paused"
	MoveResumed           Action = "storage.move_resumed"
	MoveStopped           Action = "storage.move_stopped"
	MoveEnded             Action = "storage.move_ended"

	QueueKeysChanged Action = "queue.keys_changed"
	QueueRemoved     Action = "queue.removed"
	JobRequested     Action = "job.requested"

	AdminViewed Action = "admin.viewed"

	DestinationChanged  Action = "audit_log.destination_changed"
	DestinationEnabled  Action = "audit_log.enabled"
	DestinationDisabled Action = "audit_log.disabled"
	DestinationDeleted  Action = "audit_log.destination_deleted"
	DestinationTested   Action = "audit_log.tested"
	DestinationWorks    Action = "audit_log.works_again"
)

// titles says what each action is, for people who read an event.
var titles = map[Action]string{
	SignIn: "Signed in", SignOut: "Signed out",
	CredentialCreated: "Created a token or signed in a device", CredentialRevoked: "Revoked a token or signed out a device",
	PushChanged: "Changed where push notifications of a device go",
	UserCreated: "Created a user", UserRenamed: "Changed the name or email of a user", UserRoleChanged: "Changed the role of a user",
	UserPasswordReset: "Reset the password of a user", UserDisabled: "Disabled a user", UserEnabled: "Enabled a user",
	DriveCreatorsChanged: "Changed who may create shared drives", StorageLimitsChanged: "Changed the storage limits of the organization",
	DriveLimitChanged: "Changed the storage limit of a drive",
	TagCreated:        "Created a confidentiality tag", TagChanged: "Changed a confidentiality tag",
	TagsReordered: "Reordered the confidentiality tags", TagDeleted: "Deleted a confidentiality tag",
	IdpCreated: "Added an identity provider", IdpChanged: "Changed an identity provider", IdpEnabled: "Enabled an identity provider",
	IdpDisabled: "Disabled an identity provider", IdpDeleted: "Deleted an identity provider",
	AppCreated: "Added a WorkSpace app", AppChanged: "Changed a WorkSpace app", AppEnabled: "Enabled a WorkSpace app",
	AppDisabled: "Disabled a WorkSpace app", AppDeleted: "Deleted a WorkSpace app",
	TenantCreated: "Added an organization", TenantChanged: "Changed an organization",
	StorageAdded: "Added a storage backend", StorageRenamed: "Renamed a storage backend",
	StorageReconfigured: "Changed the settings of a storage backend", StorageStep: "Did a step of setting up or removing a storage backend",
	StorageRetried: "Started the setup of a storage backend again", StorageConnected: "Connected a storage backend",
	StorageKeysChanged: "Changed the keys of a storage backend", StorageTokenCreated: "Created a webhook token for a storage backend",
	StorageEnabled: "Enabled a storage backend", StorageDisabled: "Disabled a storage backend",
	StorageRemovalStarted: "Started to remove a storage backend", StorageRemoved: "Removed a storage backend",
	MoveStarted: "Started to move the files of a storage backend", MovePaused: "Paused moving the files of a storage backend",
	MoveResumed: "Went on moving the files of a storage backend", MoveStopped: "Stopped moving the files of a storage backend",
	MoveEnded:        "Moved the files of a storage backend",
	QueueKeysChanged: "Changed the keys of a queue", QueueRemoved: "Removed a queue", JobRequested: "Started a background job",
	AdminViewed:        "Viewed administration data",
	DestinationChanged: "Changed where the audit log goes", DestinationEnabled: "Switched the audit log on",
	DestinationDisabled: "Switched the audit log off", DestinationDeleted: "Deleted where the audit log goes",
	DestinationTested: "Tested the audit log", DestinationWorks: "The audit log can be sent again",
}

// Title says what the action is.
func (a Action) Title() string { return titles[a] }

// Actions lists every action.
func Actions() []Action { return slices.Sorted(maps.Keys(titles)) }
