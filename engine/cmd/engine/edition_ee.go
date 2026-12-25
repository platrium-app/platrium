//go:build ee

package main

import (
	gqlgraphql "github.com/99designs/gqlgen/graphql"

	eegraphql "platrium/internal/ee/graphql"
	"platrium/internal/graphql"
)

func graphQLSchema(core *graphql.Resolver) gqlgraphql.ExecutableSchema {
	return eegraphql.NewSchema(&eegraphql.Resolver{Core: core})
}
