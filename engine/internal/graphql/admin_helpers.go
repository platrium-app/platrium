package graphql

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	gqlgraphql "github.com/99designs/gqlgen/graphql"

	"platrium/internal/audit"
	"platrium/internal/auth"
	"platrium/internal/authz"
	"platrium/internal/identity"
	"platrium/internal/orchestrator"
)

const (
	defaultAdminPage = 50
	maxAdminPage     = 200
)

// Requires implements the @requires directive: the field runs only for a
// signed-in user whose role carries the permission. It is the declared gate;
// the orchestrators re-check, and also enforce the rules a directive cannot,
// such as which users the caller may act on.
func (r *Resolver) Requires(ctx context.Context, _ any, next gqlgraphql.Resolver, permission authz.Permission) (any, error) {
	// Identity also rejects a user who has been disabled since signing in.
	c, err := r.Actors.Identity(ctx)
	if err != nil {
		return nil, err
	}
	field := gqlgraphql.GetFieldContext(ctx)
	if !c.Perms.Has(permission) {
		err := fmt.Errorf("%w: requires the %s permission", authz.ErrForbidden, permission)
		audit.RefuseAdmin(ctx, field.Field.Name, err)
		return nil, err
	}
	if field.Object == "Query" {
		audit.Viewed(ctx, field.Field.Name)
	}
	result, err := next(ctx)
	if errors.Is(err, authz.ErrForbidden) { // a rule about whom or what they may administer
		audit.RefuseAdmin(ctx, field.Field.Name, err)
	}
	return result, err
}

// Directives wires the schema's directives to their implementations.
func (r *Resolver) Directives() DirectiveRoot {
	return DirectiveRoot{Requires: r.Requires}
}

func mapAdminUser(m *orchestrator.ManagedUser) *AdminUser {
	u := m.UserListItem
	return &AdminUser{
		ID:             u.ID,
		Email:          u.Email,
		DisplayName:    u.DisplayName,
		Role:           u.Role,
		Disabled:       u.Disabled(),
		DisabledAt:     u.DisabledAt,
		CreatedAt:      u.CreatedAt,
		Source:         &IdentitySource{ID: u.IdpID, Name: u.IdpName, Type: u.IdpType, IsLocal: auth.IdpType(u.IdpType).IsLocal()},
		EditableFields: mapUserFields(m.EditableFields),
		Manageable:     m.Manageable,
	}
}

func mapAdminGroup(g *orchestrator.ManagedGroup) *AdminGroup {
	return &AdminGroup{
		ID:        g.ID,
		Name:      g.Name,
		CreatedAt: g.CreatedAt,
		Source:    &IdentitySource{ID: g.IdpID, Name: g.IdpName, Type: g.IdpType, IsLocal: auth.IdpType(g.IdpType).IsLocal()},
		UserCount: g.UserCount,
		Editable:  g.Editable,
	}
}

func mapUserFields(fs []orchestrator.UserField) []UserField {
	out := make([]UserField, 0, len(fs))
	for _, f := range fs {
		out = append(out, UserField(f))
	}
	return out
}

func encodeUserCursor(u *orchestrator.ManagedUser) string {
	return encodeCursor(identity.UserCursor{DisplayName: u.DisplayName, ID: u.ID})
}

// encodeCursor makes the position of the last row that was returned opaque to clients.
func encodeCursor(position any) string {
	b, _ := json.Marshal(position)
	return base64.RawURLEncoding.EncodeToString(b)
}

// decodeCursor returns nil for no cursor.
func decodeCursor[T any](s *string) (*T, error) {
	if s == nil || *s == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(*s)
	var position T
	if err == nil {
		err = json.Unmarshal(b, &position)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: invalid cursor", authz.ErrInvalid)
	}
	return &position, nil
}

// adminPage is how many rows an administrator's list returns at once.
func adminPage(first *int) int {
	if first == nil || *first <= 0 {
		return defaultAdminPage
	}
	return min(*first, maxAdminPage)
}
