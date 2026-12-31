//go:build ee

package eescim

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/elimity-com/scim"
	"github.com/elimity-com/scim/optional"

	"platrium/internal/audit"
	"platrium/internal/auth"
	"platrium/internal/authz"
	"platrium/internal/ee/licensing"
	"platrium/internal/identity"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/groupmember"
	"platrium/internal/infra/db/ent/predicate"
	"platrium/internal/infra/db/ent/scimuser"
	"platrium/internal/infra/db/ent/user"
	"platrium/internal/orchestrator"
)

// users is the resource /Users. The ID of a user is the same as everywhere in Platrium.
type users struct{ *Server }

// visible matches the users that a provider sees: its own, except those that it deleted. Who
// only signed in so far is one of them, so that the provider finds them and takes them over.
func visible(p provider) predicate.User {
	return user.And(user.TenantID(p.tenantID), user.IdpID(p.id), user.Not(user.HasScimWith(scimuser.RemovedAtNotNil())))
}

func (h users) Get(r *http.Request, id string) (scim.Resource, error) {
	u, err := h.find(r.Context(), h.db.Client, id)
	if err != nil {
		return scim.Resource{}, failure(err)
	}
	return userResource(u), nil
}

func (h users) find(ctx context.Context, c *ent.Client, id string) (*ent.User, error) {
	u, err := c.User.Query().Where(user.ID(id), visible(from(ctx))).WithScim().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, fmt.Errorf("%w: user", identity.ErrNotFound)
	}
	return u, err
}

func (h users) GetAll(r *http.Request, params scim.ListRequestParams) (scim.Page, error) {
	ctx := r.Context()
	filters, err := where(params, logic[predicate.User]{user.And, user.Or, user.Not}, userWith)
	if err != nil {
		return scim.Page{}, err
	}
	q := h.db.User.Query().Where(append(filters, visible(from(ctx)))...)
	total, err := q.Clone().Count(ctx)
	if err != nil {
		return scim.Page{}, failure(err)
	}
	page := scim.Page{TotalResults: total, Resources: []scim.Resource{}}
	if params.Count == 0 || total == 0 {
		return page, nil
	}
	rows, err := q.WithScim().Order(user.ByCreatedAt(), user.ByID()).Offset(params.StartIndex - 1).Limit(params.Count).All(ctx)
	if err != nil {
		return scim.Page{}, failure(err)
	}
	for _, u := range rows {
		page.Resources = append(page.Resources, userResource(u))
	}
	return page, nil
}

// userWith matches users by an attribute.
func userWith(attribute string, value any) (none predicate.User, ok bool) {
	if active, is := value.(bool); is && attribute == "active" {
		if active {
			return user.DisabledAtIsNil(), true
		}
		return user.DisabledAtNotNil(), true
	}
	text, ok := value.(string)
	if !ok {
		return none, false
	}
	switch attribute {
	case "id":
		return user.ID(text), true
	case "externalid":
		return user.ExternalID(text), true
	case "username":
		return user.Or(user.HasScimWith(scimuser.UserName(strings.ToLower(text))), user.And(user.Not(user.HasScim()), user.EmailEqualFold(text))), true
	case "displayname":
		return user.DisplayNameEqualFold(text), true
	case "emails", "emails.value":
		return user.EmailEqualFold(text), true
	case "emails.type":
		// Platrium has one address of everybody, which stands for the one for work.
		return user.EmailNEQ(""), strings.EqualFold(text, "work")
	}
	return none, false
}

// describe returns a user as their provider described them, or as they signed in.
func describe(u *ent.User) person {
	p := person{"displayName": u.DisplayName}
	if said := u.Edges.Scim; said != nil {
		p = person(said.Attributes)
	} else {
		p["userName"] = u.Email
		p["emails"] = []any{map[string]any{"value": u.Email, "type": "work", "primary": true}}
	}
	p["externalId"], p["active"] = u.ExternalID, u.DisabledAt == nil
	return p
}

func userResource(u *ent.User) scim.Resource {
	attributes := scim.ResourceAttributes(describe(u))
	delete(attributes, "externalId")
	return scim.Resource{
		ID: u.ID, ExternalID: optional.NewString(u.ExternalID), Attributes: attributes,
		Meta: scim.Meta{Created: &u.CreatedAt, LastModified: &u.UpdatedAt},
	}
}

// Create makes an account for somebody who never signed in. If they did, or if the provider
// deleted them before, it takes over the account they have: the same ID is the same person.
func (h users) Create(r *http.Request, sent scim.ResourceAttributes) (scim.Resource, error) {
	ctx := r.Context()
	p := from(ctx)
	facts, err := personFrom(sent).facts()
	if err != nil {
		return scim.Resource{}, err
	}
	licensed := h.license.Require(ctx, licensing.Provisioning) // not in the transaction, which may have the only connection
	var id string
	err = h.serialized(ctx, func(tx *ent.Tx) error {
		u, err := tx.User.Query().Where(user.TenantID(p.tenantID), user.IdpID(p.id), user.ExternalID(facts.externalID)).WithScim().Only(ctx)
		switch {
		case ent.IsNotFound(err):
			if licensed != nil {
				return licensed
			}
			if err := auth.ValidateJITRole(p.defaultRole); err != nil {
				return err
			}
			// Before the account exists, because it would be in its own way.
			if err := h.userNameIsFree(ctx, tx, "", facts.userName); err != nil {
				return err
			}
			created, err := h.provisioner.ProvisionUserTx(ctx, tx, identity.CreateUserParams{
				TenantID: p.tenantID, IdpID: p.id, ExternalID: facts.externalID, Email: facts.email, DisplayName: facts.name, Role: p.defaultRole,
			})
			if err != nil {
				return err
			}
			audit.InTx(ctx, tx, audit.Event{Action: audit.UserCreated, Item: audit.User(created.ID, facts.email), Details: audit.Details{"role": p.defaultRole}})
			if u, err = tx.User.Get(ctx, created.ID); err != nil {
				return err
			}
		case err != nil:
			return err
		case u.Edges.Scim != nil && u.Edges.Scim.RemovedAt == nil:
			return taken("There is already a user with this externalId.")
		}
		id = u.ID
		return h.save(ctx, tx, u, personFrom(sent))
	})
	if err != nil {
		return scim.Resource{}, failure(err)
	}
	return h.Get(r, id)
}

func (h users) Replace(r *http.Request, id string, sent scim.ResourceAttributes) (scim.Resource, error) {
	return h.change(r, id, func(old person) (person, error) {
		now := personFrom(sent)
		// Okta leaves this out if it didn't set it, and nobody means to take it away.
		if now.text("externalId") == "" {
			now["externalId"] = old["externalId"]
		}
		return now, nil
	})
}

func (h users) Patch(r *http.Request, id string, operations []scim.PatchOperation) (scim.Resource, error) {
	return h.change(r, id, func(p person) (person, error) {
		for _, op := range operations {
			if err := p.apply(op); err != nil {
				return nil, err
			}
		}
		return p, nil
	})
}

func (h users) change(r *http.Request, id string, change func(person) (person, error)) (scim.Resource, error) {
	ctx := r.Context()
	err := h.serialized(ctx, func(tx *ent.Tx) error {
		u, err := h.find(ctx, tx.Client(), id)
		if err != nil {
			return err
		}
		now, err := change(describe(u))
		if err != nil {
			return err
		}
		return h.save(ctx, tx, u, now)
	})
	if err != nil {
		return scim.Resource{}, failure(err)
	}
	return h.Get(r, id)
}

// Delete ends the account of somebody who left. Their files stay, so an administrator can
// still get at them, and if the provider creates them again they have it all back.
func (h users) Delete(r *http.Request, id string) error {
	ctx := r.Context()
	// First, so that they lose access even if the rest fails, which the provider then repeats.
	_, err := h.change(r, id, func(p person) (person, error) {
		p["active"] = false
		return p, nil
	})
	if err != nil {
		return err
	}
	in, err := h.db.GroupMember.Query().Where(groupmember.MemberID(id), groupmember.MemberType(string(authz.MemberUser)), inGroupsOf(from(ctx))).
		Select(groupmember.FieldGroupID).Strings(ctx)
	if err != nil {
		return failure(err)
	}
	for _, g := range in {
		if err := h.members.RemoveMember(ctx, from(ctx).tenantID, g, authz.MemberUser, id); err != nil {
			return failure(err)
		}
	}
	return failure(h.db.ScimUser.Update().Where(scimuser.UserID(id)).SetRemovedAt(time.Now().UTC()).Exec(ctx))
}

// serialized runs a change while no other one to the users and groups of the tenant runs.
func (s *Server) serialized(ctx context.Context, fn func(tx *ent.Tx) error) error {
	return s.db.WithTxOpts(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *ent.Tx) error {
		if err := s.users.LockTenantTx(ctx, tx, from(ctx).tenantID); err != nil {
			return err
		}
		return fn(tx)
	})
}

// userNameIsFree refuses a name that another user has, as the provider would see them.
func (h users) userNameIsFree(ctx context.Context, tx *ent.Tx, exceptID, name string) error {
	has, _ := userWith("username", name)
	if used, err := tx.User.Query().Where(visible(from(ctx)), user.IDNEQ(exceptID), has).Exist(ctx); err != nil {
		return err
	} else if used {
		return taken("There is already a user with this userName.")
	}
	return nil
}

// save makes a user what their provider says they are.
func (h users) save(ctx context.Context, tx *ent.Tx, u *ent.User, now person) error {
	p, said := from(ctx), u.Edges.Scim
	f, err := now.facts()
	if err != nil {
		return err
	}
	if err := h.userNameIsFree(ctx, tx, u.ID, f.userName); err != nil {
		return err
	}

	details := audit.Details{}
	details.Change("email", u.Email, f.email)
	details.Change("name", u.DisplayName, f.name)
	details.Change("external_id", u.ExternalID, f.externalID)
	if len(details) > 0 {
		if f.externalID != u.ExternalID {
			if used, err := tx.User.Query().Where(user.IdpID(p.id), user.ExternalID(f.externalID)).Exist(ctx); err != nil {
				return err
			} else if used {
				return taken("There is already a user with this externalId.")
			}
		}
		if err := tx.User.UpdateOneID(u.ID).SetEmail(f.email).SetDisplayName(f.name).SetExternalID(f.externalID).Exec(ctx); err != nil {
			return fmt.Errorf("failed to update a user: %w", err)
		}
		audit.InTx(ctx, tx, audit.Event{Action: audit.UserRenamed, Item: audit.User(u.ID, f.email), Details: details})
	}

	// An administrator of Platrium who disabled somebody has the last word: only what the
	// provider disabled does it enable again.
	var deactivatedAt *time.Time
	byProvider := u.DisabledAt != nil && said != nil && said.DeactivatedAt != nil && said.DeactivatedAt.Equal(*u.DisabledAt)
	if byProvider {
		deactivatedAt = said.DeactivatedAt
	}
	// Somebody whom the provider creates again is back, even if it doesn't say "active".
	active := f.active == nil && said != nil && said.RemovedAt != nil || f.active != nil && *f.active
	switch {
	case active && byProvider:
		if err := h.setDisabled(ctx, tx, u, f.email, false); err != nil {
			return err
		}
		deactivatedAt = nil
	case f.active != nil && !*f.active && u.DisabledAt == nil:
		if err := h.setDisabled(ctx, tx, u, f.email, true); err != nil {
			return err
		}
		saved, err := tx.User.Get(ctx, u.ID)
		if err != nil {
			return err
		}
		deactivatedAt = saved.DisabledAt
	}

	key := strings.ToLower(f.userName)
	if said == nil {
		err = tx.ScimUser.Create().SetUserID(u.ID).SetIdpID(p.id).SetUserName(key).SetAttributes(now.stored()).SetNillableDeactivatedAt(deactivatedAt).Exec(ctx)
	} else {
		change := tx.ScimUser.UpdateOneID(said.ID).SetUserName(key).SetAttributes(now.stored()).ClearRemovedAt()
		if deactivatedAt != nil {
			change.SetDeactivatedAt(*deactivatedAt)
		} else {
			change.ClearDeactivatedAt()
		}
		err = change.Exec(ctx)
	}
	if err != nil {
		return fmt.Errorf("failed to save what the provider said: %w", err)
	}
	return nil
}

func (h users) setDisabled(ctx context.Context, tx *ent.Tx, u *ent.User, email string, disabled bool) error {
	action := audit.UserEnabled
	if disabled {
		action = audit.UserDisabled
		target, err := h.users.GetItemTx(ctx, tx, u.TenantID, u.ID)
		if err != nil {
			return err
		}
		account, err := h.users.AccountTx(ctx, tx, u.TenantID, u.ID)
		if err != nil {
			return err
		}
		if err := orchestrator.KeepAnAdmin(ctx, tx, h.users, account.Native, target.User, authz.NewPermissionSet()); err != nil {
			return err
		}
	}
	audit.InTx(ctx, tx, audit.Event{Action: action, Item: audit.User(u.ID, email)})
	return h.users.SetDisabledTx(ctx, tx, u.TenantID, u.ID, disabled)
}
