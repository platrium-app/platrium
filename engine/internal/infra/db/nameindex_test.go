package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/infra/db/ent"
	"platrium/internal/searchname"
)

// emptyDatabase returns the settings of a new database without tables.
func emptyDatabase(t *testing.T) (Config, *sql.DB) {
	t.Helper()
	cfg := testConfig()
	if cfg.Driver == "sqlite" {
		cfg.DSN = "file:" + t.TempDir() + "/test.db"
		return cfg, nil
	}
	server, err := Open(t.Context(), Config{Driver: cfg.Driver, DSN: cfg.DSN})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	name := "test_" + strings.ToLower(nanoid.MustGenerate("abcdefghijklmnopqrstuvwxyz", 12))
	if _, err := server.sqlDB.ExecContext(t.Context(), "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.sqlDB.ExecContext(context.Background(), "DROP DATABASE "+name) })
	slash := strings.LastIndex(cfg.DSN, "/")
	_, options, _ := strings.Cut(cfg.DSN[slash:], "?")
	cfg.DSN = cfg.DSN[:slash+1] + name + "?" + options
	return cfg, server.sqlDB
}

func open(t *testing.T, cfg Config) *DB {
	t.Helper()
	d, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// indexable is whether the test database can have the index.
func indexable(t *testing.T, d *DB) bool {
	t.Helper()
	if d.dialect != "mysql" {
		return true
	}
	var version string
	if err := d.sqlDB.QueryRow("SELECT VERSION()").Scan(&version); err != nil {
		t.Fatal(err)
	}
	return !strings.Contains(version, "MariaDB")
}

func (d *DB) countNamed(t *testing.T, word string) int {
	t.Helper()
	cond, args := d.NameContains(searchname.Of(word))
	var n int
	if err := d.sqlDB.QueryRow(d.Rebind("SELECT COUNT(*) FROM drive_items i WHERE "+cond), args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestEnginesSetUpTheDatabaseTogether(t *testing.T) {
	cfg, _ := emptyDatabase(t)
	if cfg.Driver == "sqlite" {
		t.Skip("only one engine uses it")
	}
	cfg.MaxOpenConns = 1 // the lock needs a connection of its own even then
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			d, err := Open(t.Context(), cfg)
			if err != nil {
				t.Error(err)
				return
			}
			defer d.Close()
			if d.nameIndexed != indexable(t, d) {
				t.Errorf("name index = %v", d.nameIndexed)
			}
		})
	}
	wg.Wait()
	open(t, cfg) // and one that starts late
}

func TestEngineDiesDuringSetup(t *testing.T) {
	cfg, server := emptyDatabase(t)
	if cfg.Driver == "sqlite" {
		t.Skip("only one engine uses it")
	}
	// The lock as the engine takes it, by one that is killed before it is done.
	first, err := Open(t.Context(), Config{Driver: cfg.Driver, DSN: cfg.DSN, MaxIdleConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	locked, err := first.sqlDB.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	lock, session, kill := "SELECT pg_advisory_lock($1)", "SELECT pg_backend_pid()", "SELECT pg_terminate_backend(%d)"
	if first.dialect == "mysql" {
		lock, session, kill = "SELECT GET_LOCK(MD5(CONCAT(?, DATABASE())), 10)", "SELECT CONNECTION_ID()", "KILL %d"
	}
	var id int
	if _, err := locked.ExecContext(t.Context(), lock, setupLock); err != nil {
		t.Fatal(err)
	}
	if err := locked.QueryRowContext(t.Context(), session).Scan(&id); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		d, err := Open(t.Context(), cfg)
		if err == nil {
			d.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the second engine didn't wait: %v", err)
	case <-time.After(time.Second):
	}
	if _, err := server.ExecContext(t.Context(), fmt.Sprintf(kill, id)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the second engine still waits")
	}
}

// The index is made for names that are there already, and follows them from then on.
func TestNameIndexIsAddedLater(t *testing.T) {
	cfg, _ := emptyDatabase(t)
	ctx := Unguarded(t.Context())
	d := open(t, cfg)
	f := seed(t, d, "acme")
	add := func(d *DB, name string) *ent.DriveItem {
		t.Helper()
		it, err := d.DriveItem.Create().SetTenantID(f.tenant.ID).SetDriveID(f.drive.ID).SetParentID(f.root.ID).
			SetKind("FOLDER").SetName(name).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	old := add(d, "Quarterly Data")
	if !indexable(t, d) {
		if d.nameIndexed || d.countNamed(t, "data") != 1 {
			t.Error("names are found without the index")
		}
		return
	}
	drop := map[string]string{
		"postgres": "DROP INDEX " + nameIndex, "mysql": "DROP INDEX " + nameIndex + " ON drive_items", "sqlite3": "DROP TRIGGER drive_item_names_insert"}
	if _, err := d.sqlDB.Exec(drop[d.dialect]); err != nil {
		t.Fatal(err)
	}
	add(d, "Data of 2025")

	cfg.AutoMigrate = false
	if off := open(t, cfg); off.nameIndexed || off.countNamed(t, "data") != 2 {
		t.Error("without DB_AUTO_MIGRATE nothing is created")
	}
	cfg.AutoMigrate = true
	d = open(t, cfg)
	if !d.nameIndexed {
		t.Fatal("the index is still missing")
	}
	add(d, "more data")
	if err := d.DriveItem.UpdateOne(old).SetName("Quarterly Report").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if n := d.countNamed(t, "data"); n != 2 {
		t.Errorf("%d names have data", n)
	}
	if n := d.countNamed(t, "PÓRT"); n != 1 {
		t.Errorf("%d names have port", n)
	}
	if err := d.DriveItem.DeleteOne(old).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if n := d.countNamed(t, "port"); n != 0 {
		t.Errorf("%d names have port after deleting it", n)
	}
	if d.dialect == "sqlite3" {
		var n int
		if err := d.sqlDB.QueryRow("SELECT COUNT(*) - (SELECT COUNT(*) FROM drive_items) FROM drive_item_names_fts").Scan(&n); err != nil || n != 0 {
			t.Errorf("%d rows too many in the index, %v", n, err)
		}
	}
}

func TestPostgresWithoutTrigrams(t *testing.T) {
	cfg, server := emptyDatabase(t)
	if cfg.DriverName() != "postgres" {
		t.Skip("only for Postgres")
	}
	exec := func(on *sql.DB, stmt string) {
		t.Helper()
		if _, err := on.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	admin := open(t, Config{Driver: cfg.Driver, DSN: cfg.DSN})
	var name string
	if err := admin.sqlDB.QueryRow("SELECT current_database()").Scan(&name); err != nil {
		t.Fatal(err)
	}
	role := name + "_role"
	exec(server, "CREATE ROLE "+role+" LOGIN PASSWORD 'test'")
	t.Cleanup(func() { server.Exec("DROP OWNED BY " + role); server.Exec("DROP ROLE " + role) })
	exec(admin.sqlDB, "CREATE SCHEMA files AUTHORIZATION "+role)
	exec(admin.sqlDB, "ALTER ROLE "+role+" SET search_path = files")
	t.Cleanup(func() { admin.sqlDB.Exec("DROP OWNED BY " + role) })
	cfg.DSN = strings.Replace(cfg.DSN, "postgres:test@", role+":test@", 1)

	d := open(t, cfg) // it may not turn on the extension, and starts anyway
	if d.nameIndexed {
		t.Fatal("who turned on the extension?")
	}
	seed(t, d, "acme")
	if d.countNamed(t, "drive") != 1 {
		t.Error("names are found without the index")
	}
	// An administrator turns it on, in a schema that isn't searched.
	exec(admin.sqlDB, "CREATE EXTENSION pg_trgm SCHEMA public")
	d = open(t, cfg)
	if !d.nameIndexed || d.countNamed(t, "drive") != 1 {
		t.Error("the next start creates the index")
	}
	open(t, cfg)
}

// What is left when CREATE INDEX CONCURRENTLY is interrupted.
func TestInvalidPostgresIndex(t *testing.T) {
	cfg, _ := emptyDatabase(t)
	if cfg.DriverName() != "postgres" {
		t.Skip("only for Postgres")
	}
	d := open(t, cfg)
	seed(t, d, "acme")
	exec := func(stmt string) {
		t.Helper()
		if _, err := d.sqlDB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE pg_index SET indisvalid = false WHERE indexrelid = '" + nameIndex + "'::regclass")
	if again := open(t, cfg); again.nameIndexed || again.countNamed(t, "drive") != 1 {
		t.Error("an invalid index counts as missing")
	}
	exec("DROP INDEX " + nameIndex) // fails if the engine dropped it
	if again := open(t, cfg); !again.nameIndexed {
		t.Error("it is created once the invalid one is gone")
	}
}
