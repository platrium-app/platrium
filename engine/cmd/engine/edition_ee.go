//go:build ee

package main

import (
	gqlgraphql "github.com/99designs/gqlgen/graphql"

	"platrium/internal/app"
	"platrium/internal/ee/auditlog"
	eegraphql "platrium/internal/ee/graphql"
	"platrium/internal/ee/licensing"
	"platrium/internal/ee/tenants"
	"platrium/internal/ee/tenantstorage"
	"platrium/internal/graphql"
	"platrium/internal/infra/db"
	"platrium/internal/orchestrator"
)

type edition struct{ auditLog *auditlog.Service }

// extend returns what the edition adds to every process.
func (e *edition) extend(a *app.App) app.Extension {
	e.auditLog = auditlog.New(a)
	return e.auditLog.Extension()
}

// schema plugs in what the edition adds to the engine and returns its GraphQL API.
func (e *edition) schema(core *graphql.Resolver, database *db.DB, setup *orchestrator.TenantOrchestrator) gqlgraphql.ExecutableSchema {
	core.FSOps.TenantLimit = tenants.Limit
	license := licensing.New()
	return eegraphql.NewSchema(&eegraphql.Resolver{
		Core: core, TenantAdmin: tenants.NewAdmin(database, core.UserStore, setup, license),
		AuditLogAdmin:      auditlog.NewAdmin(e.auditLog, core.UserStore, license),
		TenantStorageAdmin: tenantstorage.NewAdmin(database, core.UserStore, core.Backends, license),
	})
}
