package graphql

import (
	"context"
	"strings"
	"time"

	gqlgraphql "github.com/99designs/gqlgen/graphql"
	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/vektah/gqlparser/v2/ast"

	"platrium/internal/infra/telemetry"
)

// Measure has a server report how long queries and mutations take. They are called by their
// first field: clients can choose any name for them, but only fields that exist.
func Measure(srv *handler.Server) {
	srv.AroundOperations(func(ctx context.Context, next gqlgraphql.OperationHandler) gqlgraphql.ResponseHandler {
		op := gqlgraphql.GetOperationContext(ctx).Operation
		field := firstField(op)
		if field == "" || op.Operation == ast.Subscription {
			return next(ctx)
		}
		start := time.Now()
		ctx, end := telemetry.Trace(ctx, string(op.Operation)+" "+field)
		answer := next(ctx)
		return func(ctx context.Context) *gqlgraphql.Response {
			res := answer(ctx)
			if res == nil {
				return nil
			}
			outcome := outcomeOf(res)
			end(outcome)
			telemetry.GraphQL.Since(ctx, start, field, outcome)
			return res
		}
	})
}

func firstField(op *ast.OperationDefinition) string {
	if op == nil {
		return ""
	}
	for _, s := range op.SelectionSet {
		if f, ok := s.(*ast.Field); ok && !strings.HasPrefix(f.Name, "__") {
			return f.Name
		}
	}
	return ""
}

func outcomeOf(res *gqlgraphql.Response) string {
	if len(res.Errors) == 0 {
		return "ok"
	}
	switch code, _ := res.Errors[0].Extensions["code"].(string); code {
	case "":
		return "error"
	case "BAD_REQUEST", "GRAPHQL_VALIDATION_FAILED", "GRAPHQL_PARSE_FAILED":
		return "invalid"
	default:
		return strings.ToLower(code)
	}
}
