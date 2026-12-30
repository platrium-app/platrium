//go:build ee

package eescim

import (
	"strings"

	"github.com/elimity-com/scim"
	scimerrors "github.com/elimity-com/scim/errors"
	"github.com/scim2/filter-parser/v2"
)

// logic is how the predicates of a kind of row are combined.
type logic[P any] struct {
	and, or func(...P) P
	not     func(P) P
}

// where turns what a provider asks for into a predicate. equals gets the name of an attribute
// in lowercase, such as "emails.value". Providers only look for the row that matches exactly,
// so nothing but "eq" is offered.
func where[P any](params scim.ListRequestParams, l logic[P], equals func(attribute string, value any) (P, bool)) ([]P, error) {
	if params.FilterValidator == nil {
		return nil, nil
	}
	p, ok := translate(params.FilterValidator.GetFilter(), "", l, equals)
	if !ok {
		return nil, scimerrors.ScimErrorInvalidFilter
	}
	return []P{p}, nil
}

func translate[P any](e filter.Expression, within string, l logic[P], equals func(string, any) (P, bool)) (none P, ok bool) {
	switch e := e.(type) {
	case *filter.AttributeExpression:
		if e.Operator != filter.EQ {
			return none, false
		}
		name := within + e.AttributePath.AttributeName
		if sub := e.AttributePath.SubAttributeName(); sub != "" {
			name += "." + sub
		}
		return equals(strings.ToLower(name), e.CompareValue)
	case *filter.LogicalExpression:
		left, ok := translate(e.Left, within, l, equals)
		if !ok {
			return none, false
		}
		right, ok := translate(e.Right, within, l, equals)
		if !ok {
			return none, false
		}
		if e.Operator == filter.AND {
			return l.and(left, right), true
		}
		return l.or(left, right), true
	case *filter.NotExpression:
		p, ok := translate(e.Expression, within, l, equals)
		if !ok {
			return none, false
		}
		return l.not(p), true
	case *filter.ValuePath: // such as emails[type eq "work" and value eq "ada@example.com"]
		return translate(e.ValueFilter, e.AttributePath.AttributeName+".", l, equals)
	}
	return none, false
}
