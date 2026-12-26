//go:build ee

package main

import (
	gqlgraphql "github.com/99designs/gqlgen/graphql"

	eegraphql "platrium/internal/ee/graphql"
	"platrium/internal/ee/tenants"
	"platrium/internal/graphql"
	"platrium/internal/infra/db"
	"platrium/internal/orchestrator"
)

// addEdition plugs in what the edition adds and returns its GraphQL API.
func addEdition(core *graphql.Resolver, database *db.DB, setup *orchestrator.TenantOrchestrator) gqlgraphql.ExecutableSchema {
	core.FSOps.TenantLimit = tenants.Limit
	return eegraphql.NewSchema(&eegraphql.Resolver{Core: core, TenantAdmin: tenants.NewAdmin(database, core.UserStore, setup)})
}
