//go:build ee

package eescim

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	entsql "entgo.io/ent/dialect/sql"
	"github.com/elimity-com/scim"
	scimerrors "github.com/elimity-com/scim/errors"
	"github.com/elimity-com/scim/optional"
	"github.com/elimity-com/scim/schema"
	nanoid "github.com/matoous/go-nanoid/v2"
	"github.com/scim2/filter-parser/v2"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/identity"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/group"
	"platrium/internal/infra/db/ent/groupmember"
	"platrium/internal/infra/db/ent/predicate"
	"platrium/internal/infra/db/ent/user"
)

// membersAtOnce is how many members one statement names.
const membersAtOnce = 500

// groups is the resource /Groups. Their names only have to differ within a provider, because
// it can't know the others.
type groups struct{ *Server }

func ownGroup(p provider) predicate.Group {
	return group.And(group.TenantID(p.tenantID), group.IdpID(p.id))
}

// inGroupsOf matches memberships of the groups of a provider.
func inGroupsOf(p provider) predicate.GroupMember {
	return func(s *entsql.Selector) {
		g := entsql.Table(group.Table)
		s.Where(entsql.In(s.C(groupmember.FieldGroupID), entsql.Select(g.C(group.FieldID)).From(g).Where(entsql.EQ(g.C(group.FieldIdpID), p.id))))
	}
}

func (h groups) Get(r *http.Request, id string) (scim.Resource, error) {
	g, err := h.find(r.Context(), h.db.Client, id)
	if err != nil {
		return scim.Resource{}, failure(err)
	}
	all, err := h.resources(r, g)
	if err != nil {
		return scim.Resource{}, failure(err)
	}
	return all[0], nil
}

func (h groups) find(ctx context.Context, c *ent.Client, id string) (*ent.Group, error) {
	g, err := c.Group.Query().Where(group.ID(id), ownGroup(from(ctx))).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, fmt.Errorf("%w: group", identity.ErrNotFound)
	}
	return g, err
}

func (h groups) GetAll(r *http.Request, params scim.ListRequestParams) (scim.Page, error) {
	ctx := r.Context()
	filters, err := where(params, logic[predicate.Group]{group.And, group.Or, group.Not}, groupWith)
	if err != nil {
		return scim.Page{}, err
	}
	q := h.db.Group.Query().Where(append(filters, ownGroup(from(ctx)))...)
	total, err := q.Clone().Count(ctx)
	if err != nil {
		return scim.Page{}, failure(err)
	}
	page := scim.Page{TotalResults: total, Resources: []scim.Resource{}}
	if params.Count == 0 || total == 0 {
		return page, nil
	}
	rows, err := q.Order(group.ByCreatedAt(), group.ByID()).Offset(params.StartIndex - 1).Limit(params.Count).All(ctx)
	if err != nil {
		return scim.Page{}, failure(err)
	}
	if page.Resources, err = h.resources(r, rows...); err != nil {
		return scim.Page{}, failure(err)
	}
	return page, nil
}

// groupWith matches groups by an attribute.
func groupWith(attribute string, value any) (none predicate.Group, ok bool) {
	text, ok := value.(string)
	if !ok {
		return none, false
	}
	switch attribute {
	case "id":
		return group.ID(text), true
	case "externalid":
		return group.ExternalID(text), true
	case "displayname":
		return group.NameEqualFold(text), true
	case "members", "members.value":
		return func(s *entsql.Selector) {
			m := entsql.Table(groupmember.Table)
			s.Where(entsql.In(s.C(group.FieldID), entsql.Select(m.C(groupmember.FieldGroupID)).From(m).Where(entsql.EQ(m.C(groupmember.FieldMemberID), text))))
		}, true
	}
	return none, false
}

// resources describes groups, with their members unless the provider doesn't want them.
func (h groups) resources(r *http.Request, rows ...*ent.Group) ([]scim.Resource, error) {
	members := map[string][]any{}
	if !leavesOutMembers(r) && len(rows) > 0 {
		ids := make([]string, len(rows))
		for i, g := range rows {
			ids[i] = g.ID
		}
		all, err := h.db.GroupMember.Query().Where(groupmember.GroupIDIn(ids...)).Order(groupmember.ByMemberID()).All(r.Context())
		if err != nil {
			return nil, err
		}
		for _, m := range all {
			kind := "User"
			if m.MemberType == string(authz.MemberGroup) {
				kind = "Group"
			}
			members[m.GroupID] = append(members[m.GroupID], map[string]any{"value": m.MemberID, "type": kind})
		}
	}
	out := make([]scim.Resource, 0, len(rows))
	for _, g := range rows {
		attributes := scim.ResourceAttributes{"displayName": g.Name}
		if m := members[g.ID]; m != nil {
			attributes["members"] = m
		}
		resource := scim.Resource{ID: g.ID, Attributes: attributes, Meta: scim.Meta{Created: &g.CreatedAt, LastModified: &g.UpdatedAt}}
		if g.ExternalID != g.ID { // see Create
			resource.ExternalID = optional.NewString(g.ExternalID)
		}
		out = append(out, resource)
	}
	return out, nil
}

func leavesOutMembers(r *http.Request) bool {
	names := func(parameter string) []string {
		return strings.FieldsFunc(strings.ToLower(r.URL.Query().Get(parameter)), func(c rune) bool { return c == ',' || c == ' ' })
	}
	wanted := names("attributes")
	return slices.Contains(names("excludedAttributes"), "members") ||
		len(wanted) > 0 && !slices.ContainsFunc(wanted, func(n string) bool { return strings.HasPrefix(n, "members") })
}

func (h groups) Create(r *http.Request, sent scim.ResourceAttributes) (scim.Resource, error) {
	ctx := r.Context()
	p := from(ctx)
	name, _ := sent["displayName"].(string)
	externalID, _ := sent[schema.CommonAttributeExternalID].(string)
	members, err := h.known(ctx, memberIDs(sent["members"]), true)
	if err != nil {
		return scim.Resource{}, failure(err)
	}
	id := nanoid.Must()
	if externalID == "" {
		externalID = id // Okta has none for groups
	}
	err = h.serialized(ctx, func(tx *ent.Tx) error {
		if err := h.free(ctx, tx, "", &name, externalID); err != nil {
			return err
		}
		audit.InTx(ctx, tx, audit.Event{Action: audit.GroupCreated, Item: audit.Group(id, name)})
		return tx.Group.Create().SetID(id).SetTenantID(p.tenantID).SetIdpID(p.id).SetExternalID(externalID).SetName(name).Exec(ctx)
	})
	if err == nil {
		err = h.each(ctx, id, members, h.members.AddMember)
	}
	if err != nil {
		return scim.Resource{}, failure(err)
	}
	return h.Get(r, id)
}

// free checks what a group is to be called, and trims it.
func (h groups) free(ctx context.Context, tx *ent.Tx, exceptID string, name *string, externalID string) error {
	if *name = strings.TrimSpace(*name); *name == "" || len(*name) > maxText || len(externalID) > maxText {
		return invalid("A group needs a displayName, and neither that nor its externalId can be longer than %d bytes.", maxText)
	}
	if used, err := tx.Group.Query().Where(ownGroup(from(ctx)), group.IDNEQ(exceptID), group.Or(group.NameEqualFold(*name), group.ExternalID(externalID))).Exist(ctx); err != nil {
		return err
	} else if used {
		return taken("There is already a group with this displayName or externalId.")
	}
	return nil
}

func (h groups) Replace(r *http.Request, id string, sent scim.ResourceAttributes) (scim.Resource, error) {
	ctx := r.Context()
	name, _ := sent["displayName"].(string)
	externalID, _ := sent[schema.CommonAttributeExternalID].(string)
	if err := h.rename(ctx, id, name, externalID); err != nil {
		return scim.Resource{}, failure(err)
	}
	if err := h.setMembers(ctx, id, memberIDs(sent["members"])); err != nil {
		return scim.Resource{}, failure(err)
	}
	return h.Get(r, id)
}

// rename changes what a group is called. Empty leaves it as it is.
func (h groups) rename(ctx context.Context, id, name, externalID string) error {
	return h.serialized(ctx, func(tx *ent.Tx) error {
		g, err := h.find(ctx, tx.Client(), id)
		if err != nil {
			return err
		}
		if name == "" {
			name = g.Name
		}
		if externalID == "" {
			externalID = g.ExternalID
		}
		if err := h.free(ctx, tx, id, &name, externalID); err != nil {
			return err
		}
		if name == g.Name && externalID == g.ExternalID {
			return nil
		}
		if name != g.Name {
			e := audit.Event{Action: audit.GroupRenamed, Item: audit.Group(id, name), Details: audit.Details{}}
			e.Details.Change("name", g.Name, name)
			audit.InTx(ctx, tx, e)
		}
		return tx.Group.UpdateOneID(id).SetName(name).SetExternalID(externalID).Exec(ctx)
	})
}

// Patch answers without the group, which may have a lot of members.
func (h groups) Patch(r *http.Request, id string, operations []scim.PatchOperation) (scim.Resource, error) {
	ctx := r.Context()
	if _, err := h.find(ctx, h.db.Client, id); err != nil {
		return scim.Resource{}, failure(err)
	}
	for _, op := range operations {
		if op.Path != nil {
			if err := h.apply(ctx, id, op.Op, *op.Path, op.Value); err != nil {
				return scim.Resource{}, failure(err)
			}
			continue
		}
		values, _ := op.Value.(map[string]any)
		for name, value := range values {
			path, err := filter.ParsePath([]byte(name))
			if err != nil {
				return scim.Resource{}, scimerrors.ScimErrorInvalidPath
			}
			if err := h.apply(ctx, id, op.Op, path, value); err != nil {
				return scim.Resource{}, failure(err)
			}
		}
	}
	return scim.Resource{}, nil
}

func (h groups) apply(ctx context.Context, id, op string, path filter.Path, value any) error {
	text, _ := value.(string)
	remove := op == scim.PatchOperationRemove
	switch name := strings.ToLower(path.AttributePath.AttributeName); {
	case name == "members":
		ids := memberIDs(value)
		if path.ValueExpression != nil { // such as members[value eq "…"]
			by, ok := path.ValueExpression.(*filter.AttributeExpression)
			one, isText := "", false
			if ok && by.Operator == filter.EQ && strings.EqualFold(by.AttributePath.AttributeName, "value") {
				one, isText = by.CompareValue.(string)
			}
			if !isText {
				return scimerrors.ScimErrorInvalidPath
			}
			ids = []string{one}
		}
		switch {
		case remove && path.ValueExpression == nil && value == nil:
			return h.setMembers(ctx, id, nil)
		case remove:
			members, err := h.known(ctx, ids, false)
			if err != nil {
				return err
			}
			return h.each(ctx, id, members, h.members.RemoveMember)
		case op == scim.PatchOperationReplace:
			return h.setMembers(ctx, id, ids)
		default:
			members, err := h.known(ctx, ids, true)
			if err != nil {
				return err
			}
			return h.each(ctx, id, members, h.members.AddMember)
		}
	case remove:
		return scimerrors.ScimErrorMutability
	case name == "displayname":
		if strings.TrimSpace(text) == "" {
			return scimerrors.ScimErrorInvalidValue
		}
		return h.rename(ctx, id, text, "")
	case name == "externalid":
		return h.rename(ctx, id, "", text)
	}
	return nil
}

func (h groups) Delete(r *http.Request, id string) error {
	ctx := r.Context()
	if _, err := h.find(ctx, h.db.Client, id); err != nil {
		return failure(err)
	}
	return failure(h.members.DeleteGroup(ctx, from(ctx).tenantID, id))
}

// memberIDs reads the IDs out of a list of members.
func memberIDs(members any) []string {
	var out []string
	all, _ := members.([]any)
	for _, m := range all {
		m, _ := m.(map[string]any)
		if id, _ := m["value"].(string); id != "" {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

type memberSet map[authz.MemberType][]string

// known sorts members into users and groups. The provider can only name its own. With all,
// one that doesn't exist is an error.
func (h groups) known(ctx context.Context, ids []string, all bool) (memberSet, error) {
	p, out := from(ctx), memberSet{}
	for some := range slices.Chunk(ids, membersAtOnce) {
		people, err := h.db.User.Query().Where(user.IDIn(some...), visible(p)).IDs(ctx)
		if err != nil {
			return nil, err
		}
		within, err := h.db.Group.Query().Where(group.IDIn(some...), ownGroup(p)).IDs(ctx)
		if err != nil {
			return nil, err
		}
		if all && len(people)+len(within) != len(some) {
			return nil, invalid("Some members don't exist.")
		}
		out[authz.MemberUser] = append(out[authz.MemberUser], people...)
		out[authz.MemberGroup] = append(out[authz.MemberGroup], within...)
	}
	return out, nil
}

// setMembers makes exactly these the members of a group.
func (h groups) setMembers(ctx context.Context, id string, ids []string) error {
	want, err := h.known(ctx, ids, true)
	if err != nil {
		return err
	}
	have, err := h.db.GroupMember.Query().Where(groupmember.GroupID(id)).All(ctx)
	if err != nil {
		return err
	}
	gone, isIn := memberSet{}, map[string]bool{}
	for _, m := range have {
		isIn[m.MemberID] = true
		if _, stays := slices.BinarySearch(ids, m.MemberID); !stays {
			gone[authz.MemberType(m.MemberType)] = append(gone[authz.MemberType(m.MemberType)], m.MemberID)
		}
	}
	for kind := range want {
		want[kind] = slices.DeleteFunc(want[kind], func(id string) bool { return isIn[id] })
	}
	// New ones first, so that the group isn't empty in between.
	if err := h.each(ctx, id, want, h.members.AddMember); err != nil {
		return err
	}
	return h.each(ctx, id, gone, h.members.RemoveMember)
}

func (h groups) each(ctx context.Context, id string, members memberSet,
	do func(ctx context.Context, tenantID, groupID string, kind authz.MemberType, ids ...string) error) error {
	for kind, ids := range members {
		for some := range slices.Chunk(ids, membersAtOnce) {
			if err := do(ctx, from(ctx).tenantID, id, kind, some...); err != nil {
				return err
			}
		}
	}
	return nil
}
