//go:build ee

package eegraphql

import (
	"github.com/99designs/gqlgen/graphql"

	"platrium/internal/ee/auditlog"
	"platrium/internal/ee/licensing"
	eesaml "platrium/internal/ee/saml"
	eescim "platrium/internal/ee/scim"
	"platrium/internal/ee/tenants"
	"platrium/internal/ee/tenantstorage"
	core "platrium/internal/graphql"
)

// Resolver answers the enterprise schema, which is the core one with more in it. The
// core's fields go to the core's own resolvers, so only what is new is written here.
type Resolver struct {
	Core        *core.Resolver
	TenantAdmin *tenants.Admin
	// AuditLogAdmin is where audit logs are set up.
	AuditLogAdmin *auditlog.Admin
	// TenantStorageAdmin is how the files of organizations are kept apart.
	TenantStorageAdmin *tenantstorage.Admin
	// ProvisioningAdmin is how identity providers get to manage their users and groups.
	ProvisioningAdmin *eescim.Admin
	// LicenseAdmin is where the license of the server is.
	LicenseAdmin *licensing.Admin
	// SamlAdmin is where identity providers that speak SAML are set up.
	SamlAdmin *eesaml.Admin
}

// NewSchema returns the enterprise GraphQL API.
func NewSchema(r *Resolver) graphql.ExecutableSchema {
	return NewExecutableSchema(Config{Resolvers: r, Directives: DirectiveRoot{Requires: r.Core.Requires}})
}

func (r *Resolver) File() FileResolver               { return r.Core.File() }
func (r *Resolver) Folder() FolderResolver           { return r.Core.Folder() }
func (r *Resolver) WorkerQueue() WorkerQueueResolver { return r.Core.WorkerQueue() }
func (r *Resolver) Subscription() SubscriptionResolver {
	return &subscriptionResolver{r.Core.Subscription(), r}
}
func (r *Resolver) Query() QueryResolver       { return &queryResolver{r.Core.Query(), r} }
func (r *Resolver) Mutation() MutationResolver { return &mutationResolver{r.Core.Mutation(), r} }

type queryResolver struct {
	core.QueryResolver
	*Resolver
}

type mutationResolver struct {
	core.MutationResolver
	*Resolver
}

type subscriptionResolver struct {
	core.SubscriptionResolver
	*Resolver
}
