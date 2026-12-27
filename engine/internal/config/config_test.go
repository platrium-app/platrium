package config

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"platrium/internal/framework/driver"
	"platrium/internal/infra/kvstore"
)

// valid is the least that an engine needs.
func valid(change map[string]string) map[string]string {
	e := map[string]string{
		"APP_URL": "http://localhost:3000", "PLATRIUM_SECRET_KEY": "k",
		"DB_DRIVER": "sqlite", "DB_DSN": "file:x.db", "KV_BADGER_PATH": "/tmp/kv",
	}
	maps.Copy(e, change)
	return e
}

// Docker Compose passes on what isn't set as an empty text.
func TestEmptyListsAreNone(t *testing.T) {
	if c, err := load(valid(map[string]string{"TRUSTED_PROXIES": "", "OUTBOUND_PRIVATE_NETWORKS": ""})); err != nil {
		t.Error(err, c)
	}
}

func TestDefaults(t *testing.T) {
	c, err := load(valid(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Deployment != Standalone || c.Port != 3000 || c.KV.Backend != "badger" || c.DB.MaxOpenConns != 25 || !c.DB.AutoMigrate ||
		c.Trash.Retention() != 30*24*time.Hour || c.DevUIProxy != "http://localhost:5173" || c.Setup.TestAccount {
		t.Errorf("wrong defaults: %+v", c)
	}
	c, err = load(valid(map[string]string{"PORT": "", "TRUSTED_PROXIES": "", "AUTH_NATIVE_HTTPS_REDIRECTS": "https://a.test,https://b.test", "DB_DRIVER": "PostgreSQL"}))
	if err != nil || c.Port != 3000 || len(c.Auth.NativeHTTPSRedirects) != 2 || c.DB.DriverName() != "postgres" {
		t.Errorf("%+v %v", c, err)
	}
}

func TestEveryProblemIsReportedAtOnce(t *testing.T) {
	_, err := load(map[string]string{
		"PORT": "abc", "DB_DRIVER": "oracle", "DB_DSN": "", "PLATRIUM_SECRET_KEY": "", "TRASH_RETENTION_DAYS": "0", "APP_URL": "files.example.com",
	})
	var problems Problems
	if !errors.As(err, &problems) {
		t.Fatalf("got %v", err)
	}
	for _, want := range []string{
		"PORT has a value that can't be used", "DB_DSN is empty.", "PLATRIUM_SECRET_KEY is empty.",
		"DB_DRIVER=oracle isn't known. Use mariadb, mysql, postgres or sqlite.", "KV_BADGER_PATH is not set",
		"TRASH_RETENTION_DAYS=0 is too low", `APP_URL "files.example.com" is not a valid`,
	} {
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, want) }) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
	if len(problems) != 7 {
		t.Errorf("%d problems, want 7:\n%v", len(problems), err)
	}
	if _, err := load(nil); !strings.Contains(err.Error(), "DB_DRIVER is not set.") || strings.Contains(err.Error(), "isn't known") {
		t.Errorf("an empty environment: %v", err)
	}
}

func TestOnlyTheChosenDriverNeedsItsSettings(t *testing.T) {
	_, err := load(valid(map[string]string{"KV_BACKEND": "etcd", "KV_BADGER_PATH": ""}))
	if err == nil || strings.Contains(err.Error(), "KV_BADGER_PATH") || !strings.Contains(err.Error(), "KV_BACKEND=etcd isn't known. Use badger or dynamodb.") {
		t.Errorf("got %v", err)
	}
}

func TestClusterNeedsPartsThatCanBeShared(t *testing.T) {
	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"badger":   {map[string]string{"KV_BACKEND": "badger", "DB_DRIVER": "postgres"}, "KV_BACKEND=badger can't be shared"},
		"no kv":    {map[string]string{"DB_DRIVER": "postgres"}, "KV_BACKEND is not set, and a cluster needs one"},
		"sqlite":   {nil, "DB_DRIVER=sqlite can't be shared between processes, which a cluster needs. Use mariadb, mysql or postgres."},
		"no redis": {map[string]string{"DB_DRIVER": "postgres", "QUEUE_BACKEND": "redis", "LIVE_BUS": "redis"}, "REDIS_URL is not set"},
	} {
		c.env = valid(c.env)
		c.env["PLATRIUM_DEPLOYMENT_TYPE"] = "cluster"
		if _, err := load(c.env); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
		}
	}
	c, err := load(valid(map[string]string{
		"PLATRIUM_DEPLOYMENT_TYPE": "cluster", "DB_DRIVER": "postgres", "KV_BACKEND": "dynamodb", "KV_DYNAMODB_TABLE": "platrium",
		"KV_DYNAMODB_REGION": "eu-central-1", "QUEUE_BACKEND": "redis", "LIVE_BUS": "redis", "REDIS_URL": "redis://localhost",
	}))
	if err != nil || c.Queue.RedisURL == "" || c.Live.RedisURL == "" {
		t.Errorf("a cluster that has everything: %v", err)
	}
	if _, err := load(valid(map[string]string{"PLATRIUM_DEPLOYMENT_TYPE": "swarm"})); err == nil || !strings.Contains(err.Error(), "Use standalone or cluster") {
		t.Errorf("got %v", err)
	}
}

type fakeKind bool

func (k fakeKind) Shareable() bool { return bool(k) }

// The rules only use what drivers say about themselves, so a driver that can be
// shared passes without a change to them.
func TestRulesAcceptAShareableDriver(t *testing.T) {
	kinds := map[string]driver.Kind{"badger": kvstore.Drivers()["badger"], "shared": fakeKind(true)}
	c := Config{Deployment: Cluster}
	if p := c.checkDeployment([]part{{setting: "KV_BACKEND", chosen: "shared", kinds: kinds}}); len(p) != 0 {
		t.Errorf("refused: %v", p)
	}
	p := c.checkDeployment([]part{{setting: "KV_BACKEND", chosen: "badger", kinds: kinds}})
	if len(p) != 1 || !strings.HasSuffix(p[0], "Use shared.") {
		t.Errorf("got %v", p)
	}
}

func TestEverySettingIsDescribed(t *testing.T) {
	usage, envs, names := Usage(), map[string]bool{}, map[string]bool{}
	for _, f := range Fields() {
		if f.Help == "" {
			t.Errorf("%s has no help tag", f.Env)
		}
		// describe finds the variable by the name of the Go field.
		if envs[f.Env] || names[f.name] {
			t.Errorf("%s (%s) is there twice", f.Env, f.name)
		}
		envs[f.Env], names[f.name] = true, true
		if !strings.Contains(usage, f.Env) {
			t.Errorf("%s is not in --help", f.Env)
		}
	}
	if !envs["KV_BADGER_PATH"] || !envs["PORT"] {
		t.Errorf("settings are missing: %v", envs)
	}
}
