package sqlauthz

import (
	"context"
	"time"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/predicate"
)

// recordShare tells the audit log about a grant that is made, changed or removed. before or
// after is nil if there is none.
func recordShare(ctx context.Context, tx *ent.Tx, item *ent.DriveItem, before, after *authz.Grant) error {
	if !audit.Wanted(ctx, item.TenantID) {
		return nil
	}
	action, subject := audit.ShareChanged, authz.Subject{}
	switch {
	case before == nil:
		action, subject = audit.ItemShared, after.Subject
	case after == nil:
		action, subject = audit.ShareRevoked, before.Subject
	default:
		subject = after.Subject
	}
	details := grantChange(before, after)
	if len(details) == 0 {
		return nil
	}
	name, err := subjectName(ctx, tx, subject)
	if err != nil {
		return err
	}
	details["with.type"], details["with.id"], details["with.name"] = string(subject.Type), subject.ID, name
	return audit.Items(ctx, tx, action, details, item)
}

// recordGeneralAccess is recordShare for general access.
func recordGeneralAccess(ctx context.Context, tx *ent.Tx, item *ent.DriveItem, before, after *authz.Grant) error {
	level := func(g *authz.Grant) authz.SubjectType {
		if g == nil {
			return "RESTRICTED"
		}
		return g.Subject.Type
	}
	details := grantChange(before, after)
	details.Change("access", level(before), level(after))
	if len(details) == 0 {
		return nil
	}
	action := audit.GeneralAccessChanged
	if was, is := level(before) == authz.SubjectPublic, level(after) == authz.SubjectPublic; is && !was {
		action = audit.PublicLinkOn
	} else if was && !is {
		action = audit.PublicLinkOff
	}
	return audit.Items(ctx, tx, action, details, item)
}

func grantChange(before, after *authz.Grant) audit.Details {
	details := audit.Details{}
	describe := func(g *authz.Grant) (role, download, expires string) {
		if g == nil {
			return "", "", ""
		}
		download, expires = "no", "never"
		if g.Caps.Has(authz.CapDownload) {
			download = "yes"
		}
		if g.ExpiresAt != nil {
			expires = g.ExpiresAt.UTC().Format(time.RFC3339)
		}
		return string(g.Role), download, expires
	}
	wasRole, wasDownload, wasExpires := describe(before)
	role, download, expires := describe(after)
	details.Change("role", wasRole, role)
	details.Change("download", wasDownload, download)
	details.Change("expires", wasExpires, expires)
	return details
}

func subjectName(ctx context.Context, tx *ent.Tx, s authz.Subject) (string, error) {
	switch s.Type {
	case authz.SubjectUser:
		u, err := tx.User.Get(ctx, s.ID)
		if err != nil {
			return "", ent.MaskNotFound(err)
		}
		return u.Email, nil
	case authz.SubjectGroup:
		g, err := tx.Group.Get(ctx, s.ID)
		if err != nil {
			return "", ent.MaskNotFound(err)
		}
		return g.Name, nil
	case authz.SubjectTenant:
		return "everybody in the organization", nil
	}
	return "everybody with the link", nil
}

// granted returns the grant that matches, or nil.
func granted(ctx context.Context, tx *ent.Tx, match ...predicate.Grant) (*authz.Grant, error) {
	g, err := tx.Grant.Query().Where(match...).First(ctx)
	if err != nil {
		return nil, ent.MaskNotFound(err)
	}
	return grantFromEnt(g), nil
}
