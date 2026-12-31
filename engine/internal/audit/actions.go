package audit

import (
	"cmp"
	"maps"
	"regexp"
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

	GroupCreated       Action = "group.created"
	GroupRenamed       Action = "group.renamed"
	GroupDeleted       Action = "group.deleted"
	GroupMemberAdded   Action = "group.member_added"
	GroupMemberRemoved Action = "group.member_removed"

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

	ProvisioningEnabled      Action = "identity_provider.provisioning_enabled"
	ProvisioningTokenChanged Action = "identity_provider.provisioning_token_changed"
	ProvisioningDisabled     Action = "identity_provider.provisioning_disabled"

	AppCreated  Action = "workspace_app.created"
	AppChanged  Action = "workspace_app.changed"
	AppEnabled  Action = "workspace_app.enabled"
	AppDisabled Action = "workspace_app.disabled"
	AppDeleted  Action = "workspace_app.deleted"

	TenantCreated Action = "tenant.created"
	TenantChanged Action = "tenant.changed"

	LicenseInstalled Action = "license.installed"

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
	DeduplicationChanged  Action = "storage.deduplication_changed"
	StoragePoolAdded      Action = "storage.pool_added"
	StoragePoolRenamed    Action = "storage.pool_renamed"
	StoragePoolRemoved    Action = "storage.pool_removed"
	StoragePoolStrategy   Action = "storage.pool_strategy_changed"
	StoragePoolSet        Action = "storage.pool_changed"
	TenantPoolSet         Action = "organization.storage_pool_changed"

	QueueKeysChanged Action = "queue.keys_changed"
	QueueRemoved     Action = "queue.removed"
	JobRequested     Action = "job.requested"

	AdminViewed Action = "admin.viewed"

	FolderCreated   Action = "folder.created"
	FolderColored   Action = "folder.color_changed"
	FileCreated     Action = "file.created"
	FileSaved       Action = "file.saved"
	FileCopied      Action = "file.copied"
	FileOpened      Action = "file.opened"
	FileOpenedInApp Action = "file.opened_in_app"
	FileLocked      Action = "file.locked"
	FileUnlocked    Action = "file.unlocked"
	FileTokenMade   Action = "file.token_created"
	ItemRenamed     Action = "item.renamed"
	ItemMoved       Action = "item.moved"
	ItemTagged      Action = "item.tag_changed"
	ItemTrashed     Action = "item.trashed"
	ItemRestored    Action = "item.restored"
	ItemDeleted     Action = "item.deleted"
	TrashExpired    Action = "drive.trash_expired"
	VersionNamed    Action = "version.renamed"
	VersionRestored Action = "version.restored"
	VersionDeleted  Action = "version.deleted"
	VersionsThinned Action = "version.thinned"

	DriveCreated         Action = "drive.created"
	DriveWithoutAdmin    Action = "drive.without_admin"
	ItemShared           Action = "sharing.added"
	ShareChanged         Action = "sharing.changed"
	ShareRevoked         Action = "sharing.revoked"
	GeneralAccessChanged Action = "sharing.general_access_changed"
	PublicLinkOn         Action = "sharing.public_link_on"
	PublicLinkOff        Action = "sharing.public_link_off"
	InheritanceChanged   Action = "sharing.inheritance_changed"

	// These are only ever refused.
	ItemRefused  Action = "refused.item"
	AdminRefused Action = "refused.administration"
	TokenRefused Action = "refused.token"

	ServerStarted Action = "server.started"
	ServerStopped Action = "server.stopped"

	DestinationChanged  Action = "audit_log.destination_changed"
	DestinationEnabled  Action = "audit_log.enabled"
	DestinationDisabled Action = "audit_log.disabled"
	DestinationDeleted  Action = "audit_log.destination_deleted"
	DestinationTested   Action = "audit_log.tested"
	DestinationWorks    Action = "audit_log.works_again"
)

// lines says what somebody did, after who it was. {item} is the item, and anything else in
// braces is a detail.
var lines = map[Action]string{
	SignIn: "signed in with {item}", SignOut: "signed out",
	CredentialCreated: "signed in the device or created the token “{item}”", CredentialRevoked: "signed out the device or revoked the token “{item}”",
	PushChanged: "turned push notifications of a device {push}",
	UserCreated: "created the user {item}", UserRenamed: "changed the name or email of {item}",
	UserRoleChanged:   "changed the role of {item} from {role.old} to {role.new}",
	UserPasswordReset: "reset the password of {item}", UserDisabled: "disabled {item}", UserEnabled: "enabled {item}",
	GroupCreated: "created the group “{item}”", GroupRenamed: "renamed the group “{name.old}” to “{name.new}”", GroupDeleted: "deleted the group “{item}”",
	GroupMemberAdded: "added {member.name} to the group “{item}”", GroupMemberRemoved: "removed {member.name} from the group “{item}”",
	DriveCreatorsChanged: "changed who may create shared drives", StorageLimitsChanged: "changed the storage limits of {item}",
	DriveLimitChanged: "changed the storage limit of the drive “{item}”",
	TagCreated:        "created the confidentiality tag “{item}”", TagChanged: "changed the confidentiality tag “{item}”",
	TagsReordered: "changed the order of the confidentiality tags", TagDeleted: "deleted the confidentiality tag “{item}”",
	IdpCreated: "added the identity provider “{item}”", IdpChanged: "changed the identity provider “{item}”",
	IdpEnabled: "enabled the identity provider “{item}”", IdpDisabled: "disabled the identity provider “{item}”",
	IdpDeleted:          "deleted the identity provider “{item}”",
	ProvisioningEnabled: "let the identity provider “{item}” manage its users and groups", ProvisioningDisabled: "stopped the identity provider “{item}” from managing its users and groups",
	ProvisioningTokenChanged: "replaced the provisioning token of the identity provider “{item}”",
	AppCreated:               "added the WorkSpace app “{item}”", AppChanged: "changed the WorkSpace app “{item}”",
	AppEnabled: "enabled the WorkSpace app “{item}”", AppDisabled: "disabled the WorkSpace app “{item}”", AppDeleted: "deleted the WorkSpace app “{item}”",
	TenantCreated: "added the organization “{item}”", TenantChanged: "changed the organization “{item}”",
	LicenseInstalled: "installed a license for {item} that ends on {ends_at}",
	StorageAdded:     "added the storage backend “{item}”", StorageRenamed: "renamed the storage backend “{item}”",
	StorageReconfigured: "changed the settings of the storage backend “{item}”", StorageStep: "did a step of setting up or removing the storage backend “{item}”",
	StorageRetried: "started the setup of the storage backend “{item}” again", StorageConnected: "connected the storage backend “{item}”",
	StorageKeysChanged: "changed the keys of the storage backend “{item}”", StorageTokenCreated: "created a webhook token for the storage backend “{item}”",
	StorageEnabled: "enabled the storage backend “{item}”", StorageDisabled: "disabled the storage backend “{item}”",
	StorageRemovalStarted: "started to remove the storage backend “{item}”", StorageRemoved: "removed the storage backend “{item}”",
	MoveStarted: "started to move the files of the storage backend “{item}”", MovePaused: "paused moving the stored files of “{item}”",
	MoveResumed: "went on moving the stored files of “{item}”", MoveStopped: "stopped moving the files of the storage backend “{item}”",
	MoveEnded:        "moved the stored files of “{item}”",
	StoragePoolAdded: "added the storage pool “{item}”", StoragePoolRenamed: "renamed the storage pool “{item}”", StoragePoolRemoved: "removed the storage pool “{item}”",
	StoragePoolStrategy: "changed how the storage pool “{item}” spreads new files from {strategy.old} to {strategy.new}",
	StoragePoolSet:      "put the storage backend “{item}” in another pool", TenantPoolSet: "changed the storage pool of {item}",
	DeduplicationChanged: "changed the scope of deduplication from {scope.old} to {scope.new}",
	QueueKeysChanged:     "changed the keys of the queue {item}", QueueRemoved: "removed the queue {item}", JobRequested: "started the background job {item}",
	AdminViewed:        "viewed {item}",
	DestinationChanged: "changed where the audit log goes, to {item}", DestinationEnabled: "switched the audit log on",
	DestinationDisabled: "switched the audit log off", DestinationDeleted: "deleted where the audit log goes",
	DestinationTested: "tested the audit log", DestinationWorks: "can send the audit log again",

	FolderCreated: "created the folder “{item}”", FolderColored: "changed the color of the folder “{item}”",
	FileCreated: "added the file “{item}”", FileSaved: "saved a new version of “{item}”", FileCopied: "copied “{source.name}” to “{item}”",
	FileOpened: "opened “{item}”", FileOpenedInApp: "opened “{item}” in {app}",
	FileLocked: "locked “{item}”", FileUnlocked: "took the lock off “{item}”", FileTokenMade: "created a token for the file “{item}”",
	ItemRenamed: "renamed “{name.old}” to “{name.new}”", ItemMoved: "moved “{item}” from “{folder.old}” to “{folder.new}”",
	ItemTagged:  "changed the confidentiality tag of “{item}”",
	ItemTrashed: "put “{item}” in the trash", ItemRestored: "took “{item}” out of the trash", ItemDeleted: "deleted “{item}” for good",
	TrashExpired: "emptied what was in the trash of “{item}” for too long",
	VersionNamed: "changed the name of a version of “{item}”", VersionRestored: "restored an old version of “{item}”",
	VersionDeleted: "deleted a version of “{item}”", VersionsThinned: "deleted {versions} old versions of “{item}”",

	DriveCreated: "created the shared drive “{item}”", DriveWithoutAdmin: "left the shared drive “{item}” without an admin",
	ItemShared: "shared “{item}” with {with.name} as {role.new}", ShareChanged: "changed the access of {with.name} to “{item}”",
	ShareRevoked: "removed the access of {with.name} to “{item}”", GeneralAccessChanged: "changed the general access to “{item}”",
	PublicLinkOn: "opened “{item}” to everybody with the link", PublicLinkOff: "closed “{item}” to people who only have the link",
	InheritanceChanged: "changed whether “{item}” has the access of its folder",

	ItemRefused: "tried to use “{item}”", AdminRefused: "tried to use {item}", TokenRefused: "used a token that doesn't work",

	ServerStarted: "started {item}", ServerStopped: "stopped {item}",
}

// adminData names what Viewed and RefuseAdmin are told of, by the name of the query.
var adminData = map[string]string{
	"adminUsers": "the list of users", "adminGroups": "the list of groups", "adminIdentitySources": "where users come from", "sharedDriveCreators": "who may create shared drives",
	"identityProviders": "the identity providers", "identityProvider": "an identity provider", "newSamlProvider": "the addresses for a new SAML provider", "samlConnection": "the SAML settings of an identity provider",
	"storageSettings": "the storage limits", "adminDrives": "the drives of the organization",
	"storageBackends": "the storage backends", "storageBackendTypes": "the kinds of storage backends", "storageBackendsChanged": "the storage backends", "storagePools": "the storage pools", "tenantStorage": "the storage pools of the tenants", "deduplicationScope": "the scope of deduplication",
	"workerQueues": "the queues", "backgroundJobs": "the background jobs",
	"workspaceReady": "the settings of WorkSpace apps", "workspaceApps": "the WorkSpace apps",
	"license": "the license of the server", "tenants": "the organizations", "provisioning": "how identity providers manage their users and groups", "auditLog": "the settings of the audit log", "auditLogChanged": "the settings of the audit log",
}

var placeholder = regexp.MustCompile(`{[a-z._]+}`)

// Line says who did what, for people who read the event.
func (e Event) Line() string {
	said := placeholder.ReplaceAllStringFunc(lines[e.Action], func(name string) string {
		if name = name[1 : len(name)-1]; name == "item" {
			return cmp.Or(e.Item.Name, e.Item.ID)
		}
		return e.Details[name]
	})
	who := cmp.Or(e.Actor.Name, e.Actor.ID, "Somebody")
	switch e.Actor.Type {
	case System.Type:
		who = "Platrium"
	case visitor.Type:
		who = "A visitor"
	}
	switch line := who + " " + said; e.Outcome {
	case Refused:
		return "Refused: " + line
	case Failed:
		return "Failed: " + line
	case Started:
		return "Started: " + line
	default:
		return line
	}
}

// Actions lists every action.
func Actions() []Action { return slices.Sorted(maps.Keys(lines)) }
