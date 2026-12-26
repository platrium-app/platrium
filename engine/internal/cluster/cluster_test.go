package cluster

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/kvstore"
)

var settings = Settings{DeploymentType: "standalone", KeyFingerprint: "k1"}

func newKV(t *testing.T) kvstore.KVStore {
	t.Helper()
	kv, err := kvstore.NewInMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kv.Close() })
	return kv
}

func setKV(t *testing.T, kv kvstore.KVStore, id string) {
	t.Helper()
	if err := kv.WriteTx(t.Context(), func(tx kvstore.Tx) error { return tx.Set(clusterIDKey, []byte(id)) }); err != nil {
		t.Fatal(err)
	}
}

func insert(t *testing.T, d *db.DB, id string, s State, until *time.Time) {
	t.Helper()
	err := d.Cluster.Create().SetID(id).SetSlot(1).SetState(string(s)).SetNillableSetupUntil(until).
		SetDeploymentType("standalone").SetKeyFingerprint("k1").Exec(t.Context())
	if err != nil {
		t.Fatal(err)
	}
}

func state(t *testing.T, d *db.DB) State {
	t.Helper()
	row, err := d.Cluster.Query().Only(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return State(row.State)
}

func refused(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("want a refusal with %q, got %v", want, err)
	}
}

func TestFirstStartAndTheNextOne(t *testing.T) {
	d, kv := dbtest.New(t), newKV(t)
	first, err := Join(t.Context(), d, kv, settings)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == "" || state(t, d) != WaitingForAdmin {
		t.Fatalf("ID %q, state %q", first.ID, state(t, d))
	}
	if ready, err := first.Ready(t.Context()); ready || err != nil {
		t.Errorf("ready before there is an administrator: %v %v", ready, err)
	}
	again, err := Join(t.Context(), d, kv, settings)
	if err != nil || again.ID != first.ID {
		t.Fatalf("the next start: %+v %v", again, err)
	}
	// An engine that is running notices when another one finishes onboarding.
	if err := again.MakeReady(t.Context(), func(*ent.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if ready, err := first.Ready(t.Context()); !ready || err != nil {
		t.Errorf("the other engine: %v %v", ready, err)
	}
	if again, err = Join(t.Context(), d, kv, settings); err != nil {
		t.Fatal(err)
	}
	if ready, _ := again.Ready(t.Context()); !ready {
		t.Error("not ready after a restart")
	}
}

func TestADatabaseInUseKeepsItsData(t *testing.T) {
	d, kv := dbtest.New(t), newKV(t)
	if _, err := d.Tenant.Create().SetAlias("acme").SetName("Acme").SetNativeSlot(1).Save(t.Context()); err != nil {
		t.Fatal(err)
	}
	c, err := Join(t.Context(), d, kv, settings)
	if err != nil {
		t.Fatal(err)
	}
	if ready, _ := c.Ready(t.Context()); !ready {
		t.Error("onboarding would open on a server that has an administrator")
	}
	if n, _ := d.Tenant.Query().Count(t.Context()); n != 1 {
		t.Errorf("%d tenants", n)
	}
}

// Only the native tenant administers the installation, so another one doesn't
// make it ready.
func TestATenantThatIsNotNativeLeavesOnboardingOpen(t *testing.T) {
	d, kv := dbtest.New(t), newKV(t)
	if _, err := d.Tenant.Create().SetAlias("acme").SetName("Acme").Save(t.Context()); err != nil {
		t.Fatal(err)
	}
	c, err := Join(t.Context(), d, kv, settings)
	if err != nil {
		t.Fatal(err)
	}
	if ready, _ := c.Ready(t.Context()); ready || state(t, d) != WaitingForAdmin {
		t.Errorf("ready %v, state %s", ready, state(t, d))
	}
	if n, _ := d.Tenant.Query().Count(t.Context()); n != 1 {
		t.Errorf("%d tenants", n)
	}
}

func TestStoresThatDontBelongTogether(t *testing.T) {
	for _, s := range []State{WaitingForAdmin, Ready} {
		d, kv := dbtest.New(t), newKV(t)
		d.Cluster.Delete().ExecX(t.Context())
		insert(t, d, "one", s, nil)
		_, err := Join(t.Context(), d, kv, settings)
		refused(t, err, "the key-value store is empty")
		setKV(t, kv, "two")
		_, err = Join(t.Context(), d, kv, settings)
		refused(t, err, "installation one, but the key-value store to two")
	}

	d, kv := dbtest.New(t), newKV(t)
	d.Cluster.Delete().ExecX(t.Context())
	setKV(t, kv, "one")
	_, err := Join(t.Context(), d, kv, settings)
	refused(t, err, "the database is empty")
	if n, _ := d.Cluster.Query().Count(t.Context()); n != 0 {
		t.Error("a refused engine must not write anything")
	}
}

func TestSettingsThatDiffer(t *testing.T) {
	d, kv := dbtest.New(t), newKV(t)
	if _, err := Join(t.Context(), d, kv, settings); err != nil {
		t.Fatal(err)
	}
	_, err := Join(t.Context(), d, kv, Settings{DeploymentType: "standalone", KeyFingerprint: "k2"})
	refused(t, err, "PLATRIUM_SECRET_KEY")
}

func TestStandaloneBecomesACluster(t *testing.T) {
	d, kv := dbtest.New(t), newKV(t)
	first, err := Join(t.Context(), d, kv, settings)
	if err != nil {
		t.Fatal(err)
	}
	clustered := Settings{DeploymentType: "cluster", KeyFingerprint: "k1"}

	// With another key-value store it isn't the same installation anymore.
	_, err = Join(t.Context(), d, newKV(t), clustered)
	refused(t, err, "the key-value store is empty")
	if row := d.Cluster.Query().OnlyX(t.Context()); row.DeploymentType != "standalone" {
		t.Error("a refused engine changed the type")
	}

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if c, err := Join(t.Context(), d, kv, clustered); err != nil || c.ID != first.ID {
				t.Errorf("%+v %v", c, err)
			}
		})
	}
	wg.Wait()
	_, err = Join(t.Context(), d, kv, settings)
	refused(t, err, "PLATRIUM_DEPLOYMENT_TYPE=cluster, and that can't be changed to standalone")
}

func TestASetupThatCrashed(t *testing.T) {
	past := time.Now().Add(-time.Second).UTC()
	for name, kvID := range map[string]string{"before the key-value store": "", "after it": "one"} {
		t.Run(name, func(t *testing.T) {
			d, kv := dbtest.New(t), newKV(t)
			insert(t, d, "one", SettingUp, &past)
			if kvID != "" {
				setKV(t, kv, kvID)
			}
			c, err := Join(t.Context(), d, kv, settings)
			if err != nil || c.ID != "one" || state(t, d) != WaitingForAdmin {
				t.Fatalf("%+v %v, state %s", c, err, state(t, d))
			}
		})
	}
	t.Run("with another key-value store", func(t *testing.T) {
		d, kv := dbtest.New(t), newKV(t)
		insert(t, d, "one", SettingUp, &past)
		setKV(t, kv, "two")
		_, err := Join(t.Context(), d, kv, settings)
		refused(t, err, "key-value store to two")
	})
}

func TestWaitsForASetupThatIsGoingOn(t *testing.T) {
	d, kv := dbtest.New(t), newKV(t)
	until := time.Now().Add(time.Hour).UTC()
	insert(t, d, "one", SettingUp, &until)

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	j := joiner{db: d, kv: kv, settings: settings, lease: time.Hour, poll: 5 * time.Millisecond, now: time.Now}
	if _, err := j.join(ctx); err == nil {
		t.Fatal("it took over from an engine that is still at it")
	}

	done := make(chan error, 1)
	go func() {
		c, err := j.join(t.Context())
		if err == nil && c.ID != "one" {
			err = errors.New("joined " + c.ID)
		}
		done <- err
	}()
	if err := j.finish(t.Context(), "one"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestEnginesThatStartAtOnce(t *testing.T) {
	for _, crashed := range []bool{false, true} {
		d, kv := dbtest.New(t), newKV(t)
		d.Cluster.Delete().ExecX(t.Context())
		if crashed {
			past := time.Now().Add(-time.Second).UTC()
			insert(t, d, "crashed", SettingUp, &past)
		}
		var wg sync.WaitGroup
		ids := make([]string, 150)
		for i := range ids {
			wg.Go(func() {
				j := joiner{db: d, kv: kv, settings: settings, lease: time.Minute, poll: time.Millisecond, now: time.Now}
				c, err := j.join(t.Context())
				if err != nil {
					t.Error(err)
					return
				}
				ids[i] = c.ID
			})
		}
		wg.Wait()
		for _, id := range ids {
			if id == "" || id != ids[0] {
				t.Fatalf("the engines disagree: %v", ids)
			}
		}
		if n, _ := d.Cluster.Query().Count(t.Context()); n != 1 {
			t.Errorf("%d rows", n)
		}
	}
}

func TestOnlyOneMakesItReady(t *testing.T) {
	d, kv := dbtest.New(t), newKV(t)
	c, err := Join(t.Context(), d, kv, settings)
	if err != nil {
		t.Fatal(err)
	}
	// A failure leaves it open.
	failed := errors.New("failed")
	if err := c.MakeReady(t.Context(), func(*ent.Tx) error { return failed }); !errors.Is(err, failed) || state(t, d) != WaitingForAdmin {
		t.Fatalf("%v, state %s", err, state(t, d))
	}

	var wg sync.WaitGroup
	var created, late atomic.Int32
	for range 8 {
		wg.Go(func() {
			err := c.MakeReady(t.Context(), func(*ent.Tx) error { created.Add(1); return nil })
			switch {
			case errors.Is(err, ErrReady):
				late.Add(1)
			case err != nil:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if created.Load() != 1 || late.Load() != 7 || state(t, d) != Ready {
		t.Errorf("created %d times, refused %d times, state %s", created.Load(), late.Load(), state(t, d))
	}
}

func TestDisk(t *testing.T) {
	c, err := Join(t.Context(), dbtest.New(t), newKV(t), settings)
	if err != nil {
		t.Fatal(err)
	}
	write := func(dir, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	refused(t, c.CheckDisk("default", dir), "Check that it is mounted")
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("a check marked the folder: %v", left)
	}
	for range 2 {
		if err := errors.Join(c.TagDisk("default", dir), c.CheckDisk("default", dir)); err != nil {
			t.Fatal(err)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) != 2 {
		t.Errorf("on the disk: %v", left)
	}
	for _, claim := range []func(string, string) error{c.TagDisk, c.CheckDisk, c.UntagDisk} {
		refused(t, claim("second", dir), "belongs to another storage backend, default")
	}

	// A disk that only says which installation it belongs to is completed.
	half := t.TempDir()
	write(half, "cluster-id", c.ID)
	if err := c.CheckDisk("default", half); err != nil {
		t.Error(err)
	}
	refused(t, c.TagDisk("second", half), "another storage backend")

	if err := errors.Join(c.UntagDisk("default", dir), c.TagDisk("second", dir)); err != nil {
		t.Errorf("a folder can't be used again: %v", err)
	}
	write(dir, "cluster-id", "other\n")
	refused(t, c.CheckDisk("second", dir), "belongs to another installation, other")
	refused(t, c.TagDisk("second", dir), "belongs to another installation, other")
}

// Tokens of the change feed only work for the database they were made for.
func TestFeedEpoch(t *testing.T) {
	d, kv := dbtest.New(t), newKV(t)
	join := func() string {
		t.Helper()
		c, err := Join(t.Context(), d, kv, settings)
		if err != nil {
			t.Fatal(err)
		}
		return c.FeedEpoch
	}
	first := join()
	if first == "" || join() != first {
		t.Fatal("every start has another epoch")
	}
	// What an administrator does after restoring a backup.
	if err := d.Cluster.Update().ClearFeedEpoch().Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	if second := join(); second == "" || second == first {
		t.Errorf("the epoch was cleared, but it is %q again", second)
	}
}
