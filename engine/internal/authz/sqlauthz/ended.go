package sqlauthz

import (
	"context"
	"fmt"
	"time"

	"platrium/internal/authz"
	"platrium/internal/infra/db/ent/grant"
)

// EndedGrants lists p's grants in some drives whose time was up by now.
func (a *Authorizer) EndedGrants(ctx context.Context, p authz.Principal, driveIDs []string, now time.Time) ([]authz.EndedGrant, error) {
	rows, err := a.db.Grant.Query().
		Where(grant.DriveIDIn(driveIDs...), grant.TenantID(p.TenantID), grant.ExpiresAtLTE(now.UTC()), subjectMatches(p)).
		Select(grant.FieldDriveID, grant.FieldResourceID, grant.FieldExpiresAt).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list ended grants: %w", err)
	}
	out := make([]authz.EndedGrant, len(rows))
	for i, g := range rows {
		out[i] = authz.EndedGrant{DriveID: g.DriveID, ItemID: g.ResourceID, At: *g.ExpiresAt}
	}
	return out, nil
}
