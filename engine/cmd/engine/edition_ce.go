//go:build !ee

package main

import (
	gqlgraphql "github.com/99designs/gqlgen/graphql"
	"github.com/go-chi/chi/v5"

	"platrium/internal/app"
	"platrium/internal/auth"
	"platrium/internal/graphql"
	"platrium/internal/identity"
	"platrium/internal/orchestrator"
)

// What an edition adds to the engine is in this file and the one next to it. All else is
// the same in both, and doesn't know which one it is in.

type edition struct{}

// extend returns what the edition adds to every process.
func (edition) extend(*app.App) app.Extension { return app.Extension{} }

// schema plugs in what the edition adds to the engine and returns its GraphQL API.
func (edition) schema(_ *app.App, core *graphql.Resolver, _ *orchestrator.TenantOrchestrator) gqlgraphql.ExecutableSchema {
	return graphql.NewExecutableSchema(graphql.Config{Resolvers: core, Directives: core.Directives()})
}

// protocols returns how else people can sign in at external identity providers.
func (edition) protocols(*app.App, *auth.IdpStore, auth.AuthManager) map[auth.IdpType]auth.Protocol {
	return map[auth.IdpType]auth.Protocol{}
}

// routes adds what the edition answers besides that. The routes have no session, and check who
// is asking by themselves.
func (edition) routes(chi.Router, *app.App, *identity.UserStore, *orchestrator.UserOrchestrator) error {
	return nil
}
