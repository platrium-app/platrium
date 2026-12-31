//go:build ee

package eegraphql

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/99designs/gqlgen/client"
	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/transport"

	"platrium/internal/auth"
	"platrium/internal/auth/actor"
	"platrium/internal/auth/protocol/local"
	"platrium/internal/auth/session"
	"platrium/internal/authz"
	"platrium/internal/authz/sqlauthz"
	"platrium/internal/ee/licensing/licensingtest"
	"platrium/internal/ee/tenants"
	"platrium/internal/ee/tenantstorage"
	"platrium/internal/fsops"
	core "platrium/internal/graphql"
	"platrium/internal/identity"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/tenant"
	"platrium/internal/infra/db/ent/user"
	"platrium/internal/infra/kvstore"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/storage/storagetest"
	"platrium/internal/orchestrator"
	"platrium/internal/search"
	"platrium/internal/secrets"
)

// The whole enterprise API: the server's administrators add an organization and limit it.
// Its people sign in with its alias, and neither side sees anything of the other.
func TestTenants(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	kv, err := kvstore.NewInMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer kv.Close()
	az := sqlauthz.New(d)
	fs := fsops.NewFSOps(d, fsops.NewManifestStore(kv), az)
	fs.TenantLimit = tenants.Limit
	users, tenantStore, idps, policies := identity.NewUserStore(d), identity.NewTenantStore(d), auth.NewIdpStore(d), identity.NewPolicyStore(d)
	lus := local.NewLocalUserStore(d, orchestrator.NewUserOrchestrator(users, fs))
	setup := orchestrator.NewTenantOrchestrator(tenantStore, idps, lus)
	if _, err := setup.ProvisionNewTenant(ctx, d.WithTx, orchestrator.NewTenant{
		Name: "Home", Alias: "home", AdminName: "Hanna", AdminEmail: "hanna@example.com", AdminPassword: "a-password", IsNative: true,
	}); err != nil {
		t.Fatal(err)
	}
	queues := storagetest.NewQueues()
	backends := storage.NewBackends(d, storage.NewManager(fsops.NewChunkStore(kv), queues), secrets.New("k"), storage.S3{Queues: queues}.Type())
	srv := handler.New(NewSchema(&Resolver{
		TenantAdmin:        tenants.NewAdmin(d, users, setup, licensingtest.Licensed(t, d)),
		TenantStorageAdmin: tenantstorage.NewAdmin(d, users, backends, licensingtest.Licensed(t, d)),
		Core: &core.Resolver{
			Backends: backends,
			Actors:   actor.NewResolver(az, users), FSOps: fs, Authz: az, TenantStore: tenantStore, UserStore: users,
			DriveOrch:    orchestrator.NewDriveOrchestrator(d, fs, az, users, policies),
			UserAdmin:    orchestrator.NewUserAdmin(d, users, idps, lus),
			StorageAdmin: orchestrator.NewStorageAdmin(d, fs, users),
			Searcher:     search.New(d, fs, az),
		},
	}))
	srv.AddTransport(transport.POST{})
	srv.SetErrorPresenter(core.ErrorPresenter)
	person := func(email string) *ent.User { return d.User.Query().Where(user.Email(email)).OnlyX(ctx) }
	do := func(email, query string) (map[string]any, error) {
		c := client.New(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if email != "" {
				u := person(email)
				r = r.WithContext(session.WithSession(r.Context(), &session.PlatriumSession{UserID: u.ID, TenantID: u.TenantID}))
			}
			srv.ServeHTTP(w, r)
		}))
		var resp map[string]any
		return resp, c.Post(query, &resp)
	}
	must := func(email, query string) string {
		t.Helper()
		c, err := do(email, query)
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return fmt.Sprint(c)
	}
	refused := func(email, query, code string) {
		t.Helper()
		if _, err := do(email, query); err == nil || !strings.Contains(err.Error(), `"code":"`+code+`"`) {
			t.Errorf("%s as %q: got %v, want %s", query, email, err, code)
		}
	}
	create := func(alias, limit string) string {
		return fmt.Sprintf(`mutation { createTenant(input: {name: " Acme ", alias: %q, storageLimit: %s, adminName: "Ada", adminEmail: "ada@example.com", adminPassword: "a-password"}) { alias name isNative userCount storageUsed storageLimit } }`, alias, limit)
	}
	const list = `{ tenants { name alias isNative userCount storageUsed storageLimit } }`

	refused("", list, "UNAUTHENTICATED")
	refused("hanna@example.com", create("a b", "null"), "BAD_REQUEST")
	refused("hanna@example.com", create("acme", "0"), "BAD_REQUEST")
	refused("hanna@example.com", create("home", "null"), "CONFLICT")
	if n := d.Tenant.Query().CountX(ctx) + d.User.Query().CountX(ctx); n != 2 {
		t.Fatalf("a refused organization left something behind: %d", n)
	}
	if got, want := must("hanna@example.com", create("Acme", "1000")), "map[createTenant:map[alias:acme isNative:false name:Acme storageLimit:1000 storageUsed:0 userCount:1]]"; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	ada, hanna := person("ada@example.com"), person("hanna@example.com")

	// Signing in: the alias gives the provider, and the password is right there only.
	if got := must("", `{ tenantAuthConfigByAlias(alias: "ACME") { name providers { id } } }`); !strings.Contains(got, ada.IdpID) || strings.Contains(got, hanna.IdpID) {
		t.Fatalf("the wrong way to sign in: %s", got)
	}
	refused("", `{ tenantAuthConfigByAlias(alias: "nobody") { name } }`, "NOT_FOUND")
	if ok, err := lus.VerifyPassword(ctx, ada.ID, "a-password"); !ok || err != nil {
		t.Fatalf("the first administrator can't sign in: %v", err)
	}

	// Its administrator manages it, and not the server.
	refused("ada@example.com", list, "FORBIDDEN")
	refused("ada@example.com", create("other", "null"), "FORBIDDEN")
	refused("ada@example.com", fmt.Sprintf(`mutation { updateTenant(id: %q, name: "Acme") { id } }`, ada.TenantID), "FORBIDDEN")
	d.Drive.Update().SetStorageUsed(300).SetVersionsUsed(50).ExecX(ctx)
	if got := must("ada@example.com", `{ me { tenantName } storageSettings { totalUsed totalQuota } }`); got != "map[me:map[tenantName:Acme] storageSettings:map[totalQuota:1000 totalUsed:350]]" {
		t.Fatal(got)
	}

	// Nobody sees anything of the other organization.
	for _, c := range []struct{ me, them *ent.User }{{ada, hanna}, {hanna, ada}} {
		theirDrive := d.Drive.Query().Where(drive.OwnerID(c.them.ID)).OnlyX(ctx)
		folder, err := fs.CreateFolder(ctx, authz.Principal{TenantID: c.them.TenantID, UserID: c.them.ID}, theirDrive.ID, "Secret plans")
		if err != nil {
			t.Fatal(err)
		}
		got := must(c.me.Email, `{ drives { id name } sharedWithMe { edges { node { __typename } } } adminDrives { edges { node { id name } } } adminUsers { edges { node { email } } } search(text: "Secret") { edges { node { __typename } } } searchDirectory(query: "a") { id name email } }`)
		for _, theirs := range []string{theirDrive.ID, folder.ID, c.them.Email, c.them.ID, "Secret"} {
			if strings.Contains(got, theirs) {
				t.Errorf("%s sees %q: %s", c.me.Email, theirs, got)
			}
		}
		refused(c.me.Email, fmt.Sprintf(`{ item(id: %q) { ... on Folder { name } } }`, folder.ID), "NOT_FOUND")
		refused(c.me.Email, fmt.Sprintf(`mutation { renameItem(id: %q, newName: "mine") { __typename } }`, folder.ID), "NOT_FOUND")
	}

	// The list has numbers only, by name.
	if got, want := must("hanna@example.com", list), "map[tenants:["+
		"map[alias:acme isNative:false name:Acme storageLimit:1000 storageUsed:350 userCount:1] "+
		"map[alias:home isNative:true name:Home storageLimit:<nil> storageUsed:350 userCount:1]]]"; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	must("hanna@example.com", fmt.Sprintf(`mutation { updateTenant(id: %q, name: "Acme Corp", storageLimit: null) { id } }`, ada.TenantID))
	if tn := d.Tenant.Query().Where(tenant.ID(ada.TenantID)).OnlyX(ctx); tn.Name != "Acme Corp" || tn.StorageLimit != nil {
		t.Fatalf("not updated: %v", tn)
	}
	refused("hanna@example.com", `mutation { updateTenant(id: "nobody", name: "x") { id } }`, "NOT_FOUND")
	refused("hanna@example.com", fmt.Sprintf(`mutation { updateTenant(id: %q, name: " ") { id } }`, ada.TenantID), "BAD_REQUEST")

	// Only the server's administrators choose who shares chunks.
	d.Cluster.Create().SetSlot(1).SetState("ready").SetDeploymentType("standalone").SetKeyFingerprint("x").SaveX(ctx)
	owner := func() string {
		t.Helper()
		o, err := fs.ChunkOwner(ctx, ada.TenantID)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	const read, set = "{ deduplicationScope }", "mutation { setDeduplicationScope(scope: %s) }"
	for _, query := range []string{read, fmt.Sprintf(set, "CLUSTER")} {
		refused("", query, "UNAUTHENTICATED")
		refused("ada@example.com", query, "FORBIDDEN")
	}
	if got := must("hanna@example.com", read); got != "map[deduplicationScope:TENANT]" || owner() != ada.TenantID {
		t.Errorf("at first: %s, chunks of %s", got, owner())
	}
	for scope, want := range map[string]string{"CLUSTER": fsops.SharedChunks, "TENANT": ada.TenantID} {
		must("hanna@example.com", fmt.Sprintf(set, scope))
		if got := must("hanna@example.com", read); got != "map[deduplicationScope:"+scope+"]" || owner() != want {
			t.Errorf("%s: %s, chunks of %s", scope, got, owner())
		}
	}
	must("hanna@example.com", fmt.Sprintf(set, "TENANT"))

	// They also choose which storage pool a tenant has.
	pool := d.StoragePool.Create().SetName("Acme").SaveX(ctx).ID
	backend := func(id string) *ent.StorageBackendCreate {
		return d.StorageBackend.Create().SetID(id).SetType(storage.S3Type).SetState(string(storage.StateConnected)).SetSettings(map[string]string{})
	}
	backend("home").SaveX(ctx)
	backend("acme").SetPoolID(pool).SaveX(ctx)
	assign := func(id string) string {
		return fmt.Sprintf(`mutation { setTenantStoragePool(tenantId: %q, pool: %q) { tenantName pool move { to state } } }`, ada.TenantID, id)
	}
	const pools = "{ storagePools { id name } tenantStorage { tenantName pool } storageBackends { id pool } }"
	remove := fmt.Sprintf("mutation { removeStoragePool(id: %q) }", pool)
	for _, query := range []string{
		pools, assign(pool), remove, `mutation { addStoragePool(name: "x") { id } }`, fmt.Sprintf(`mutation { renameStoragePool(id: %q, name: "x") { id } }`, pool),
		`mutation { setStorageBackendPool(id: "home", pool: "default") { id } }`, fmt.Sprintf("mutation { pauseTenantStorageMove(tenantId: %q) { pool } }", ada.TenantID),
		fmt.Sprintf("mutation { resumeTenantStorageMove(tenantId: %q) { pool } }", ada.TenantID),
	} {
		refused("", query, "UNAUTHENTICATED")
		refused("ada@example.com", query, "FORBIDDEN")
	}
	refused("hanna@example.com", assign("nothing"), "NOT_FOUND")
	refused("hanna@example.com", assign("default"), "CONFLICT")
	refused("hanna@example.com", `mutation { addStoragePool(name: " ") { id } }`, "BAD_REQUEST")
	refused("hanna@example.com", remove, "CONFLICT")

	must("hanna@example.com", fmt.Sprintf(set, "CLUSTER"))
	refused("hanna@example.com", assign(pool), "CONFLICT")
	must("hanna@example.com", fmt.Sprintf(set, "TENANT"))
	if got, want := must("hanna@example.com", assign(pool)), fmt.Sprintf("map[setTenantStoragePool:map[move:map[state:RUNNING to:%s] pool:%s tenantName:Acme Corp]]", pool, pool); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	refused("hanna@example.com", fmt.Sprintf(set, "CLUSTER"), "CONFLICT")
	if got, want := must("hanna@example.com", pools), fmt.Sprintf("map[storageBackends:[map[id:home pool:default] map[id:acme pool:%s]] storagePools:[map[id:default name:] map[id:%s name:Acme]] tenantStorage:[map[pool:%s tenantName:Acme Corp]]]", pool, pool, pool); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	must("hanna@example.com", assign("default"))
	must("hanna@example.com", fmt.Sprintf(set, "CLUSTER"))
}
