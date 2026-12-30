//go:build ee

package main

import (
	gqlgraphql "github.com/99designs/gqlgen/graphql"
	"github.com/go-chi/chi/v5"

	"platrium/internal/app"
	"platrium/internal/ee/auditlog"
	eegraphql "platrium/internal/ee/graphql"
	"platrium/internal/ee/licensing"
	eescim "platrium/internal/ee/scim"
	"platrium/internal/ee/tenants"
	"platrium/internal/ee/tenantstorage"
	"platrium/internal/graphql"
	"platrium/internal/identity"
	"platrium/internal/orchestrator"
)

type edition struct{ auditLog *auditlog.Service }

// extend returns what the edition adds to every process.
func (e *edition) extend(a *app.App) app.Extension {
	e.auditLog = auditlog.New(a)
	return e.auditLog.Extension()
}

// schema plugs in what the edition adds to the engine and returns its GraphQL API.
func (e *edition) schema(a *app.App, core *graphql.Resolver, setup *orchestrator.TenantOrchestrator) gqlgraphql.ExecutableSchema {
	core.FSOps.TenantLimit = tenants.Limit
	license := licensing.New()
	return eegraphql.NewSchema(&eegraphql.Resolver{
		Core: core, TenantAdmin: tenants.NewAdmin(a.DB, core.UserStore, setup, license),
		AuditLogAdmin:      auditlog.NewAdmin(e.auditLog, core.UserStore, license),
		TenantStorageAdmin: tenantstorage.NewAdmin(a.DB, core.UserStore, core.Backends, license),
		ProvisioningAdmin:  eescim.NewAdmin(a.DB, core.UserStore, core.IdpStore, license, a.Config.AppURL),
	})
}

// routes adds what the edition answers besides that. The routes have no session, and check who
// is asking by themselves.
func (*edition) routes(r chi.Router, a *app.App, users *identity.UserStore, provisioner *orchestrator.UserOrchestrator) error {
	scim, err := eescim.NewServer(a.DB, users, provisioner, a.Authz, a.Config.AppURL)
	if err == nil {
		r.Handle(eescim.Path+"/*", scim)
	}
	return err
}
