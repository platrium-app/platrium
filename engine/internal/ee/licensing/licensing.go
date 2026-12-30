// Package licensing says which features of the Enterprise Edition a server may use.
package licensing

// Feature is something that only the Enterprise Edition has.
type Feature string

const (
	Tenants             Feature = "tenants"
	AuditLog            Feature = "audit_log"
	SharedDeduplication Feature = "shared_deduplication"
	StoragePools        Feature = "storage_pools"
	Provisioning        Feature = "provisioning"
	SAML                Feature = "saml"
)

// License is what a server may use. Features ask it when an administrator sets something up or
// changes it. They never ask for what is already set up, nor to switch something off.
type License struct{}

func New() *License { return &License{} }

// Require returns nil if the server may use a feature, or says what is missing. Every server
// may use every feature.
func (*License) Require(Feature) error { return nil }
