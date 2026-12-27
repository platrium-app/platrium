//go:build !ee

package main

import (
	gqlgraphql "github.com/99designs/gqlgen/graphql"

	"platrium/internal/app"
	"platrium/internal/graphql"
	"platrium/internal/infra/db"
	"platrium/internal/orchestrator"
)

// What an edition adds to the engine is in this file and the one next to it. All else is
// the same in both, and doesn't know which one it is in.

type edition struct{}

// extend returns what the edition adds to every process.
func (edition) extend(*app.App) app.Extension { return app.Extension{} }

// schema plugs in what the edition adds to the engine and returns its GraphQL API.
func (edition) schema(core *graphql.Resolver, _ *db.DB, _ *orchestrator.TenantOrchestrator) gqlgraphql.ExecutableSchema {
	return graphql.NewExecutableSchema(graphql.Config{Resolvers: core, Directives: core.Directives()})
}
