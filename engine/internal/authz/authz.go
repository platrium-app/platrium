package authz

import (
	"context"
	"time"
)

// An authz engine is the contract below, assembled from four small interfaces.
// An engine implements all of them, and each engine keeps its own data and
// owns writes as well as reads, so nothing is ever dual-written: the default
// SQL engine writes SQL tables, and an OpenFGA engine would write tuples.
// Switching engines is a one-time migration, not a sync. Callers depend on
// only the part they use (the file layer needs Checker, not Sharing), which
// keeps them easy to fake in tests.

// Resolver turns a signed-in user into the principal checks run as.
type Resolver interface {
	// Principal resolves a signed-in user, including every group they belong
	// to. How membership is expanded is the engine's business: the SQL engine
	// reads a flattened closure table, another engine may not need the list.
	// It does not check that the user exists or may sign in: that is identity's
	// question, answered by package actor before this is asked.
	Principal(ctx context.Context, tenantID, userID string) (Principal, error)
}

// Checker answers what a principal may do to an item.
type Checker interface {
	// Caps returns the capabilities p holds on an item. An item that does not
	// exist, or is not visible to p, yields no capabilities and no error, so
	// callers cannot probe for existence.
	Caps(ctx context.Context, p Principal, itemID string) (Capability, error)
	// CapsMany is Caps for many items in one round trip. Every requested ID has
	// an entry in the result.
	CapsMany(ctx context.Context, p Principal, itemIDs []string) (map[string]Capability, error)
	// TrashCapsMany is CapsMany for items that are themselves in the trash. Caps
	// and CapsMany yield nothing for an item that is in the trash, or inside
	// something that is, so no ordinary operation can reach it. This is the one
	// way in, for the operations on the trash: it answers what p would hold if
	// nothing were in the trash, and yields nothing for every other item.
	TrashCapsMany(ctx context.Context, p Principal, itemIDs []string) (map[string]Capability, error)
	// Check reports whether p holds every capability in need on the item.
	Check(ctx context.Context, p Principal, itemID string, need Capability) (bool, error)
	// EndedGrants lists p's grants in some drives whose time was up by now. They have
	// no effect any more, and nothing was written when that happened.
	EndedGrants(ctx context.Context, p Principal, driveIDs []string, now time.Time) ([]EndedGrant, error)
}

// EndedGrant is a grant whose time is up.
type EndedGrant struct {
	DriveID, ItemID string
	At              time.Time
}

// Sharing reads and changes who can open an item.
type Sharing interface {
	// SharedWithMe lists items shared directly with p or p's groups, as entry
	// points. Pass the last ItemID of the previous page as after.
	SharedWithMe(ctx context.Context, p Principal, limit int, after string) ([]SharedItem, error)
	// RecentlyShared lists the same items, the latest first and without pages. It leaves
	// out what p gave themselves, such as a shared drive they created.
	RecentlyShared(ctx context.Context, p Principal, limit int) ([]SharedItem, error)
	// SharedRoots lists every item that SharedWithMe does, without what p may do with
	// it. A search looks in them.
	SharedRoots(ctx context.Context, p Principal) ([]SharedRoot, error)
	// ListGrants returns the grants on an item. Requires CapShare.
	ListGrants(ctx context.Context, actor Principal, itemID string) ([]Grant, error)
	// ItemAccess returns an item's grants, whether it inherits, and the access
	// that reaches it from ancestors. Requires CapShare.
	ItemAccess(ctx context.Context, actor Principal, itemID string) (*ItemAccess, error)

	// Grant shares an item. The actor needs CapShare and cannot hand out
	// capabilities they do not hold themselves.
	Grant(ctx context.Context, actor Principal, in GrantInput) (*Grant, error)
	// Revoke removes a grant. The actor needs CapShare on the grant's item.
	Revoke(ctx context.Context, actor Principal, grantID string) error
	// GrantInitial gives a user a role on an item with no acting user. It is for
	// trusted server code that has just created something nobody can reach yet,
	// such as a new shared drive, and must never be reachable from a request that
	// names its own arguments. It is idempotent.
	GrantInitial(ctx context.Context, tenantID, itemID, userID string, role Role) error

	// SetGeneralAccess sets who else can open an item beyond the people and
	// groups added by name: restricted, the whole organization, or anyone with
	// the link. It replaces any earlier general access in one step. Requires
	// CapShare; public access also needs the tenant to allow it.
	SetGeneralAccess(ctx context.Context, actor Principal, in GeneralAccessInput) error
	// GeneralAccessOptions lists the levels that can be chosen for an item right
	// now, narrowest first. A level the tenant does not allow, such as public
	// links when it has turned them off, is left out. Requires CapShare.
	GeneralAccessOptions(ctx context.Context, actor Principal, itemID string) ([]LevelDef, error)
	// SetInheritance stops (false) or resumes (true) an item inheriting its
	// ancestors' grants. Requires CapManage. It changes no grants. A restricted
	// item hides ancestors' grants from everyone except managers: a grant that
	// carries MANAGE, a Drive Admin's, still applies, so restricting cannot lock
	// a drive's admins out.
	SetInheritance(ctx context.Context, actor Principal, itemID string, inherit bool) error
}

// Membership maintains group membership.
type Membership interface {
	// AddMember and RemoveMember maintain group membership. They are
	// administrative (tenant admin or SCIM), not file operations. What would leave a
	// shared drive without anybody who manages it is refused with ErrInvalid.
	AddMember(ctx context.Context, tenantID, groupID string, mt MemberType, memberIDs ...string) error
	RemoveMember(ctx context.Context, tenantID, groupID string, mt MemberType, memberIDs ...string) error
	// DeleteGroup removes a group, its memberships and what was shared with it. The same
	// rule applies.
	DeleteGroup(ctx context.Context, tenantID, groupID string) error
	// ForProvider returns a Membership for what an identity provider says about its own
	// groups. It is never refused for leaving a shared drive without anybody who manages it,
	// because the provider would only try again. The audit log says so instead.
	ForProvider() Membership
}

// Authorizer is what an authz engine implements: every part of the contract.
type Authorizer interface {
	Resolver
	Checker
	Sharing
	Membership
}
