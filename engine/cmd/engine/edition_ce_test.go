//go:build !ee

package main

import "platrium/internal/audit"

const enterprise = "only the Enterprise Edition does this"

// unseen has the actions that this edition doesn't record, and why.
var unseen = map[audit.Action]string{
	audit.ServerStopped: "in TestTheServerStartsAndStops",
	audit.TenantCreated: enterprise, audit.TenantChanged: enterprise, audit.LicenseInstalled: enterprise,
	audit.DestinationChanged: enterprise, audit.DestinationEnabled: enterprise, audit.DestinationDisabled: enterprise,
	audit.StoragePoolAdded: enterprise, audit.StoragePoolRenamed: enterprise, audit.StoragePoolRemoved: enterprise, audit.StoragePoolSet: enterprise, audit.TenantPoolSet: enterprise,
	audit.DeduplicationChanged: enterprise, audit.DestinationDeleted: enterprise, audit.DestinationTested: enterprise, audit.DestinationWorks: enterprise,
	audit.ProvisioningEnabled: enterprise, audit.ProvisioningTokenChanged: enterprise, audit.ProvisioningDisabled: enterprise, audit.DriveWithoutAdmin: enterprise,
}

// edition does what only this edition offers.
func (s *server) edition() {}
