//go:build !ee

package main

import (
	gqlgraphql "github.com/99designs/gqlgen/graphql"

	"platrium/internal/graphql"
)

// What an edition adds to the engine is in this file and the one next to it. All else is
// the same in both, and doesn't know which one it is in.

func graphQLSchema(core *graphql.Resolver) gqlgraphql.ExecutableSchema {
	return graphql.NewExecutableSchema(graphql.Config{Resolvers: core, Directives: core.Directives()})
}
