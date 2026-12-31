//go:build ee

package eescim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"platrium/internal/audit"
	"platrium/internal/audit/audittest"
	"platrium/internal/auth"
	"platrium/internal/authz"
	"platrium/internal/authz/sqlauthz"
	"platrium/internal/ee/licensing"
	"platrium/internal/ee/licensing/licensingtest"
	"platrium/internal/fsops"
	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/grant"
	"platrium/internal/infra/db/ent/idpprovider"
	"platrium/internal/infra/db/ent/user"
	"platrium/internal/orchestrator"
)

// env is an organization with an external identity provider that has a token.
type env struct {
	t      *testing.T
	db     *db.DB
	az     *sqlauthz.Authorizer
	fs     *fsops.FSOps
	admin  *Admin
	server *httptest.Server
	events *audittest.Recorder

	tenant, idp, other string
	boss               authz.Principal
	token              string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx, d := t.Context(), dbtest.New(t)
	users := identity.NewUserStore(d)
	e := &env{t: t, db: d, az: sqlauthz.New(d), events: &audittest.Recorder{}}
	e.fs = fsops.NewFSOps(d, nil, e.az)
	license := licensingtest.Licensed(t, d)
	e.admin = NewAdmin(d, users, auth.NewIdpStore(d), license, "https://files.example.com/")
	provisioner := orchestrator.NewUserOrchestrator(users, e.fs)

	e.tenant = d.Tenant.Create().SetAlias("acme").SetName("Acme").SaveX(ctx).ID
	idp := func(kind idpprovider.Type, name string) string {
		return d.IdpProvider.Create().SetTenantID(e.tenant).SetType(kind).SetName(name).SaveX(ctx).ID
	}
	local := idp("LOCAL", "Platrium")
	e.idp, e.other = idp("OIDC", "Okta"), idp("OIDC", "Entra")
	e.boss = authz.Principal{TenantID: e.tenant, UserID: e.account(local, "boss", authz.TenantRoleSuperAdmin)}

	server, err := NewServer(d, users, provisioner, e.az, license, "https://files.example.com/")
	if err != nil {
		t.Fatal(err)
	}
	e.server = httptest.NewServer(audittest.Middleware(e.events)(server))
	t.Cleanup(e.server.Close)
	if e.token, _, err = e.admin.CreateToken(ctx, e.boss, e.idp); err != nil {
		t.Fatal(err)
	}
	return e
}

// account is somebody who signed in, without anything from SCIM.
func (e *env) account(idp, name, role string) string {
	return e.db.User.Create().SetTenantID(e.tenant).SetIdpID(idp).SetExternalID(name).SetEmail(name + "@acme.com").
		SetDisplayName(name).SetRole(role).SaveX(e.t.Context()).ID
}

type object = map[string]any

// call sends a request as a provider does, and returns the answer if its status is the expected one.
func (e *env) call(method, path, body string, status int) object {
	e.t.Helper()
	req, _ := http.NewRequestWithContext(e.t.Context(), method, e.server.URL+Path+path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/scim+json")
	req.Header.Set("Authorization", "Bearer "+e.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != status {
		e.t.Fatalf("%s %s %s: %s %s", method, path, body, res.Status, raw)
	}
	var out object
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			e.t.Fatalf("%s: %v", raw, err)
		}
	}
	return out
}

func (e *env) find(resource, filter string) []any {
	e.t.Helper()
	list := e.call("GET", "/"+resource+"?startIndex=1&count=100&filter="+url.QueryEscape(filter), "", 200)
	found, _ := list["Resources"].([]any)
	if fmt.Sprint(list["totalResults"]) != fmt.Sprint(len(found)) {
		e.t.Errorf("%s: %v", filter, list)
	}
	return found
}

func (e *env) user(id string) *ent.User {
	return e.db.User.Query().Where(user.ID(id)).WithScim().OnlyX(e.t.Context())
}

// recorded compares the actions since the last call.
func (e *env) recorded(want ...audit.Action) {
	e.t.Helper()
	var got []audit.Action
	for _, event := range e.events.Take() {
		got = append(got, event.Action)
		if event.Actor.Type != "identity_provider" || event.Actor.ID != e.idp || event.TenantID != e.tenant {
			e.t.Errorf("%s was done by %+v", event.Action, event.Actor)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		e.t.Errorf("recorded %v, not %v", got, want)
	}
}

const oktaUser = `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"Ada@acme.com","name":{"givenName":"Ada","familyName":"Lovelace"},
"emails":[{"primary":true,"value":"ada@acme.com","type":"work"}],"displayName":"Ada Lovelace","locale":"en-US","externalId":"00u1","groups":[],"password":"ignored-Pass1","active":true}`

// What Okta sends when somebody is assigned, changes, leaves and comes back.
func TestOktaUsers(t *testing.T) {
	e := newEnv(t)
	if found := e.find("Users", `userName eq "ada@acme.com"`); len(found) != 0 {
		t.Errorf("found %v", found)
	}
	created := e.call("POST", "/Users", oktaUser, 201)
	id := created["id"].(string)
	if created["externalId"] != "00u1" || created["userName"] != "Ada@acme.com" || created["active"] != true || created["password"] != nil {
		t.Errorf("created %v", created)
	}
	if at := created["meta"].(object)["location"]; at != "https://files.example.com"+Path+"/Users/"+id {
		t.Errorf("it is at %v", at)
	}
	e.recorded(audit.UserCreated)
	u := e.user(id)
	if u.ExternalID != "00u1" || u.Email != "ada@acme.com" || u.DisplayName != "Ada Lovelace" || u.Role != authz.TenantRoleMember || u.QueryOwnedDrives().CountX(t.Context()) != 1 {
		t.Errorf("the account is %+v", u)
	}
	if strings.Contains(fmt.Sprint(u.Edges.Scim.Attributes), "ignored-Pass1") {
		t.Error("the password was kept")
	}
	e.call("POST", "/Users", oktaUser, 409)
	e.call("POST", "/Users", strings.Replace(oktaUser, "00u1", "00u2", 1), 409) // the same userName
	if found := e.find("Users", `userName eq "ada@acme.com"`); len(found) != 1 {
		t.Errorf("found %v", found)
	}

	changed := strings.NewReplacer("Ada Lovelace", "Ada King", `"externalId":"00u1",`, "").Replace(oktaUser)
	if now := e.call("PUT", "/Users/"+id, changed, 200); now["displayName"] != "Ada King" || now["externalId"] != "00u1" {
		t.Errorf("changed to %v", now)
	}
	e.recorded(audit.UserRenamed)
	e.call("PUT", "/Users/"+id, changed, 200)
	e.recorded()

	const active = `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","value":{"active":%v}}]}`
	if now := e.call("PATCH", "/Users/"+id, fmt.Sprintf(active, false), 200); now["active"] != false || e.user(id).DisabledAt == nil {
		t.Errorf("deactivated: %v", now)
	}
	e.recorded(audit.UserDisabled)
	e.call("PATCH", "/Users/"+id, fmt.Sprintf(active, true), 200)
	e.recorded(audit.UserEnabled)
	if e.user(id).DisabledAt != nil {
		t.Error("the user is still disabled")
	}
}

// What Microsoft Entra sends, with its paths and its booleans in quotes.
// Without a license, a provider adds nobody new. Those who are there still change and leave.
func TestWithoutALicense(t *testing.T) {
	e := newEnv(t)
	const person = `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"%[1]s@acme.com","externalId":"%[1]s","active":true}`
	id := e.call("POST", "/Users", fmt.Sprintf(person, "ada"), 201)["id"].(string)
	e.db.License.Update().SetText("").ExecX(t.Context())

	if answer := e.call("POST", "/Users", fmt.Sprintf(person, "bo"), 403); !strings.Contains(fmt.Sprint(answer), "no license") {
		t.Errorf("it says %v", answer)
	}
	e.call("PATCH", "/Users/"+id, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","value":{"active":false}}]}`, 200)
	if e.user(id).DisabledAt == nil {
		t.Error("the provider couldn't disable somebody")
	}
	if _, _, err := e.admin.CreateToken(t.Context(), e.boss, e.idp); !errors.Is(err, licensing.ErrRequired) {
		t.Errorf("a new token: %v", err)
	}
	if _, err := e.admin.Disable(t.Context(), e.boss, e.idp); err != nil {
		t.Errorf("switching it off: %v", err)
	}
}

func TestEntraUsers(t *testing.T) {
	e := newEnv(t)
	const entra = `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User","urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"],
"externalId":"0a21f0f2-8d2a-4f8e-bf98-7363c4aed4ef","userName":"bo@acme.com","active":true,"displayName":"Bo","emails":[{"primary":true,"type":"work","value":"bo@acme.com"}],
"meta":{"resourceType":"User"},"name":{"formatted":"Bo Diddley","familyName":"Diddley","givenName":"Bo"},"roles":[],
"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User":{"department":"Music"}}`
	id := e.call("POST", "/Users", entra, 201)["id"].(string)
	e.recorded(audit.UserCreated)

	e.call("PATCH", "/Users/"+id, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[
{"op":"Replace","path":"emails[type eq \"work\"].value","value":"bo.d@acme.com"},
{"op":"Add","path":"name.givenName","value":"Beau"},
{"op":"Replace","path":"displayName","value":"Beau Diddley"},
{"op":"Add","path":"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User:department","value":"Blues"}]}`, 200)
	if u := e.user(id); u.Email != "bo.d@acme.com" || u.DisplayName != "Beau Diddley" {
		t.Errorf("the account is %+v", u)
	}
	e.recorded(audit.UserRenamed)
	if now := e.call("GET", "/Users/"+id, "", 200); now["name"].(object)["givenName"] != "Beau" || now["name"].(object)["familyName"] != "Diddley" {
		t.Errorf("the name is %v", now["name"])
	}
	// All of it in one value, whose names are paths.
	e.call("PATCH", "/Users/"+id, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[
{"op":"replace","value":{"name.familyName":"D","emails[type eq \"work\"].value":"b@acme.com","displayName":"B"}}]}`, 200)
	if u := e.user(id); u.Email != "b@acme.com" || u.DisplayName != "B" {
		t.Errorf("the account is %+v", u)
	}
	e.events.Take()
	e.call("PATCH", "/Users/"+id, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"Replace","path":"active","value":"False"}]}`, 200)
	if e.user(id).DisabledAt == nil {
		t.Error("the user isn't disabled")
	}
	e.recorded(audit.UserDisabled)

	for _, filter := range []string{
		`externalId eq "0a21f0f2-8d2a-4f8e-bf98-7363c4aed4ef"`, `emails[type eq "work" and value eq "b@acme.com"]`, `emails.value eq "B@acme.com"`,
		`userName eq "BO@acme.com" and active eq false`, `userName eq "nobody" or displayName eq "b"`, `id eq "` + id + `"`, `not (active eq true)`,
	} {
		if found := e.find("Users", filter); len(found) != 1 {
			t.Errorf("%s found %v", filter, found)
		}
	}
	e.call("GET", "/Users?filter="+url.QueryEscape(`userName sw "b"`), "", 400)
	e.call("GET", "/Users?filter="+url.QueryEscape(`title eq "b"`), "", 400)
}

// The provider takes over who signed in already, by the ID and never by the email address.
func TestPeopleWhoSignedIn(t *testing.T) {
	e := newEnv(t)
	id := e.account(e.idp, "00u1", authz.TenantRoleMember)
	if found := e.find("Users", `userName eq "00U1@acme.com"`); len(found) != 1 {
		t.Errorf("found %v", found)
	}
	if got := e.call("POST", "/Users", oktaUser, 201); got["id"] != id {
		t.Errorf("made %v, not %s", got, id)
	}
	e.recorded(audit.UserRenamed)

	mallory := strings.NewReplacer("00u1", "00u9", "Ada@acme.com", "mallory", "ada@acme.com", "boss@acme.com").Replace(oktaUser)
	if got := e.call("POST", "/Users", mallory, 201); got["id"] == e.boss.UserID {
		t.Error("took over an account by its email address")
	}
	e.call("POST", "/Users", strings.Replace(mallory, `"externalId":"00u9",`, "", 1), 400)
}

// A provider that deletes somebody ends their access. Their files stay, and are theirs again.
func TestDeletedUsers(t *testing.T) {
	e := newEnv(t)
	id := e.call("POST", "/Users", oktaUser, 201)["id"].(string)
	group := e.call("POST", "/Groups", fmt.Sprintf(`{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Staff","members":[{"value":%q}]}`, id), 201)["id"].(string)
	e.events.Take()
	e.call("DELETE", "/Users/"+id, "", 204)
	e.recorded(audit.UserDisabled, audit.GroupMemberRemoved)
	e.call("DELETE", "/Users/"+id, "", 404)
	e.call("GET", "/Users/"+id, "", 404)
	if u := e.user(id); u.DisabledAt == nil || u.QueryOwnedDrives().CountX(t.Context()) != 1 {
		t.Errorf("the account is %+v", u)
	}
	if members := e.call("GET", "/Groups/"+group, "", 200)["members"]; members != nil {
		t.Errorf("the group still has %v", members)
	}
	e.call("PATCH", "/Groups/"+group, addMember(id), 400)

	if again := e.call("POST", "/Users", oktaUser, 201); again["id"] != id || again["active"] != true || e.user(id).DisabledAt != nil {
		t.Errorf("came back as %v", again)
	}
	e.recorded(audit.UserEnabled)
}

// The provider can't undo what an administrator of Platrium did, or lock everybody out.
func TestAdministratorsHaveTheLastWord(t *testing.T) {
	e := newEnv(t)
	id := e.call("POST", "/Users", oktaUser, 201)["id"].(string)
	disable := func(id string, disabled bool) error {
		return e.db.WithTx(t.Context(), func(tx *ent.Tx) error {
			return identity.NewUserStore(e.db).SetDisabledTx(t.Context(), tx, e.tenant, id, disabled)
		})
	}
	if err := disable(id, true); err != nil {
		t.Fatal(err)
	}
	if now := e.call("PUT", "/Users/"+id, oktaUser, 200); now["active"] != false || e.user(id).DisabledAt == nil {
		t.Errorf("the provider enabled %v", now)
	}
	if err := errors.Join(disable(id, false), disable(e.boss.UserID, true)); err != nil {
		t.Fatal(err)
	}
	e.db.User.UpdateOneID(id).SetRole(authz.TenantRoleSuperAdmin).ExecX(t.Context())
	e.call("PUT", "/Users/"+id, strings.Replace(oktaUser, `"active":true`, `"active":false`, 1), 403)
	e.call("DELETE", "/Users/"+id, "", 403)
	if u := e.user(id); u.DisabledAt != nil || u.Role != authz.TenantRoleSuperAdmin {
		t.Errorf("the last administrator is %+v", u)
	}
}

func addMember(id string) string {
	return fmt.Sprintf(`{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"Add","path":"members","value":[{"value":%q}]}]}`, id)
}

func (e *env) members(group string) (out []string) {
	e.t.Helper()
	all, _ := e.call("GET", "/Groups/"+group, "", 200)["members"].([]any)
	for _, m := range all {
		out = append(out, m.(object)["value"].(string))
	}
	return out
}

func TestGroups(t *testing.T) {
	e := newEnv(t)
	person := func(n int) string {
		return e.call("POST", "/Users", strings.NewReplacer("00u1", fmt.Sprint("p", n), "Ada@acme.com", fmt.Sprintf("p%d@acme.com", n)).Replace(oktaUser), 201)["id"].(string)
	}
	ada, bo, cy := person(1), person(2), person(3)
	e.events.Take()

	created := e.call("POST", "/Groups", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Staff","members":[]}`, 201)
	id := created["id"].(string)
	if created["displayName"] != "Staff" || created["externalId"] != nil {
		t.Errorf("created %v", created)
	}
	e.call("POST", "/Groups", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"staff"}`, 409)
	e.recorded(audit.GroupCreated)

	patch := func(operations string) {
		t.Helper()
		e.call("PATCH", "/Groups/"+id, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[`+operations+`]}`, 204)
	}
	has := func(want ...string) {
		t.Helper()
		slices.Sort(want)
		if got := e.members(id); !slices.Equal(got, want) {
			t.Errorf("the members are %v, not %v", got, want)
		}
	}
	e.call("PATCH", "/Groups/"+id, addMember(ada), 204)
	e.call("PATCH", "/Groups/"+id, addMember(ada), 204) // again
	has(ada)
	e.recorded(audit.GroupMemberAdded)
	patch(fmt.Sprintf(`{"op":"replace","path":"members","value":[{"value":%q},{"value":%q}]}`, bo, cy))
	has(bo, cy)
	patch(fmt.Sprintf(`{"op":"remove","path":"members[value eq \"%s\"]"}`, bo)) // Okta
	has(cy)
	patch(fmt.Sprintf(`{"op":"Add","path":"members","value":[{"value":%q}]},{"op":"Remove","path":"members","value":[{"value":%q}]}`, ada, cy)) // Entra
	has(ada)
	patch(fmt.Sprintf(`{"op":"replace","value":{"id":%q,"displayName":"Everyone"}}`, id)) // Okta
	patch(`{"op":"Replace","path":"externalId","value":"g-1"}`)
	if found := e.find("Groups", `displayName eq "everyone" and externalId eq "g-1"`); len(found) != 1 {
		t.Errorf("found %v", found)
	}
	if found := e.find("Groups", fmt.Sprintf(`members eq %q and id eq %q`, ada, id)); len(found) != 1 {
		t.Errorf("found %v", found)
	}
	if short := e.call("GET", "/Groups/"+id+"?excludedAttributes=members", "", 200); short["members"] != nil {
		t.Errorf("it still has %v", short)
	}

	// A group in a group, and what the people in it get.
	team := e.call("POST", "/Groups", fmt.Sprintf(`{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Team","members":[{"value":%q}]}`, bo), 201)["id"].(string)
	e.call("PATCH", "/Groups/"+id, addMember(team), 204)
	if p, err := e.az.Principal(t.Context(), e.tenant, bo); err != nil || len(p.GroupIDs) != 2 {
		t.Errorf("bo is in %v, %v", p.GroupIDs, err)
	}
	e.call("PATCH", "/Groups/"+team, addMember(id), 400)
	e.call("PUT", "/Groups/"+id, fmt.Sprintf(`{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Staff","members":[{"value":%q}]}`, cy), 200)
	has(cy)
	patch(`{"op":"remove","path":"members"}`)
	has()
	e.call("DELETE", "/Groups/"+id, "", 204)
	e.call("GET", "/Groups/"+id, "", 404)
}

// A provider knows nothing of the users and groups that aren't its own.
func TestProvidersAreApart(t *testing.T) {
	e := newEnv(t)
	id := e.call("POST", "/Users", oktaUser, 201)["id"].(string)
	group := e.call("POST", "/Groups", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Staff"}`, 201)["id"].(string)
	first := e.token
	other, _, err := e.admin.CreateToken(t.Context(), e.boss, e.other)
	if err != nil {
		t.Fatal(err)
	}
	e.token = other
	for _, id := range []string{id, e.boss.UserID} {
		e.call("GET", "/Users/"+id, "", 404)
		e.call("PUT", "/Users/"+id, oktaUser, 404)
		e.call("DELETE", "/Users/"+id, "", 404)
	}
	e.call("DELETE", "/Groups/"+group, "", 404)
	e.call("PATCH", "/Groups/"+group, addMember(id), 404)
	if n := e.call("GET", "/Users", "", 200)["totalResults"]; n != 0.0 {
		t.Errorf("it sees %v users", n)
	}
	own := e.call("POST", "/Groups", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Staff"}`, 201)["id"].(string)
	e.call("PATCH", "/Groups/"+own, addMember(id), 400)
	e.call("POST", "/Users", oktaUser, 201) // the same ID at another provider is somebody else

	// Only the newest token works, and none once it is off.
	if _, _, err := e.admin.CreateToken(t.Context(), e.boss, e.other); err != nil {
		t.Fatal(err)
	}
	e.call("GET", "/Users", "", 401)
	e.token = first
	e.call("GET", "/Users", "", 200)
	if c, err := e.admin.Disable(t.Context(), e.boss, e.idp); err != nil || c.On || c.Users != 1 || c.Groups != 1 {
		t.Errorf("%+v, %v", c, err)
	}
	e.call("GET", "/Users", "", 401)
	if e.user(id).DisabledAt != nil {
		t.Error("turning it off disabled a user")
	}
}

// What a provider does to its groups can leave a shared drive without an admin, which is recorded.
func TestDriveWithoutAdmin(t *testing.T) {
	e := newEnv(t)
	id := e.call("POST", "/Users", oktaUser, 201)["id"].(string)
	group := e.call("POST", "/Groups", fmt.Sprintf(`{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Staff","members":[{"value":%q}]}`, id), 201)["id"].(string)
	var drive *fsops.Drive
	if err := e.db.WithTx(t.Context(), func(tx *ent.Tx) (err error) {
		drive, err = e.fs.CreateDriveTx(t.Context(), tx, fsops.CreateDriveParams{TenantID: e.tenant, Name: "Plans", Type: fsops.DriveTypeShared})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.az.GrantInitial(t.Context(), e.tenant, drive.ID, e.boss.UserID, authz.RoleDriveAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := e.az.Grant(t.Context(), e.boss, authz.GrantInput{ItemID: drive.ID, Subject: authz.Subject{Type: authz.SubjectGroup, ID: group}, Role: authz.RoleDriveAdmin}); err != nil {
		t.Fatal(err)
	}
	if err := e.db.ChangeDrives(t.Context(), []string{drive.ID}, func(ctx context.Context, tx *ent.Tx) error {
		_, err := tx.Grant.Delete().Where(grant.SubjectID(e.boss.UserID)).Exec(db.InDrive(ctx, drive.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.events.Take()
	if err := e.az.RemoveMember(t.Context(), e.tenant, group, authz.MemberUser, id); err == nil {
		t.Error("an administrator can do it too")
	}
	e.call("DELETE", "/Groups/"+group, "", 204)
	e.recorded(audit.GroupDeleted, audit.DriveWithoutAdmin)
}

func TestAdminAccess(t *testing.T) {
	e := newEnv(t)
	member := authz.Principal{TenantID: e.tenant, UserID: e.account(e.idp, "m", authz.TenantRoleMember)}
	if _, err := e.admin.List(t.Context(), member); !errors.Is(err, authz.ErrForbidden) {
		t.Errorf("a member can list: %v", err)
	}
	if _, _, err := e.admin.CreateToken(t.Context(), member, e.idp); !errors.Is(err, authz.ErrForbidden) {
		t.Errorf("a member can create a token: %v", err)
	}
	all, err := e.admin.List(t.Context(), e.boss)
	if err != nil || len(all) != 2 {
		t.Fatalf("%v, %v", all, err)
	}
	stranger := e.db.Tenant.Create().SetAlias("evil").SetName("Evil").SaveX(t.Context()).ID
	theirs := e.db.IdpProvider.Create().SetTenantID(stranger).SetType("OIDC").SetName("Theirs").SaveX(t.Context()).ID
	if _, _, err := e.admin.CreateToken(t.Context(), e.boss, theirs); !errors.Is(err, identity.ErrNotFound) {
		t.Errorf("a token for another organization: %v", err)
	}
	if e.admin.URL != "https://files.example.com/api/scim/v2" {
		t.Error(e.admin.URL)
	}
}

func TestPagesAndDiscovery(t *testing.T) {
	e := newEnv(t)
	for i := range 5 {
		e.account(e.idp, fmt.Sprint("u", i), authz.TenantRoleMember)
	}
	seen := map[string]bool{}
	for start := 1; start <= 5; start += 2 {
		list := e.call("GET", fmt.Sprintf("/Users?startIndex=%d&count=2", start), "", 200)
		for _, u := range list["Resources"].([]any) {
			seen[u.(object)["id"].(string)] = true
		}
	}
	if len(seen) != 5 {
		t.Errorf("saw %d users", len(seen))
	}
	for _, path := range []string{"/ServiceProviderConfig", "/ResourceTypes", "/Schemas"} {
		e.call("GET", path, "", 200)
	}
	e.token = "wrong"
	if answer := e.call("GET", "/ServiceProviderConfig", "", 401); answer["status"] != "401" {
		t.Errorf("%v", answer)
	}
}
