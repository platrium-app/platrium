//go:build !ee

package main

import (
	gqlgraphql "github.com/99designs/gqlgen/graphql"

	"platrium/internal/graphql"
	"platrium/internal/infra/db"
	"platrium/internal/orchestrator"
)

// What an edition adds to the engine is in this file and the one next to it. All else is
// the same in both, and doesn't know which one it is in.

// addEdition plugs in what the edition adds and returns its GraphQL API.
func addEdition(core *graphql.Resolver, _ *db.DB, _ *orchestrator.TenantOrchestrator) gqlgraphql.ExecutableSchema {
	return graphql.NewExecutableSchema(graphql.Config{Resolvers: core, Directives: core.Directives()})
}
