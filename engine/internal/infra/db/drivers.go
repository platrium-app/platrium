package db

import (
	"context"
	"fmt"
	"strings"
	"time"

	"entgo.io/ent/dialect"
	"github.com/go-sql-driver/mysql"

	"platrium/internal/framework/driver"
)

// source is what a driver opens: the settings, and the options of Open.
type source struct {
	Config
	openOptions
}

// Check is empty for now: DB_DSN is required by its tag, whatever the driver.
func (source) Check() []string { return nil }

var drivers = driver.Registry[source, *DB]{
	"postgres": func(s source) driver.Driver[*DB] { return postgresDriver{s} },
	"mysql":    func(s source) driver.Driver[*DB] { return mysqlDriver{s} },
	"mariadb":  func(s source) driver.Driver[*DB] { return mysqlDriver{s} },
	"sqlite":   func(s source) driver.Driver[*DB] { return sqliteDriver{s} },
}

// Drivers returns every driver by name.
func Drivers() map[string]driver.Kind { return drivers.Kinds() }

// DriverName is the name of the chosen driver, as in Drivers.
func (c Config) DriverName() string {
	if d := strings.ToLower(c.Driver); d != "postgresql" {
		return d
	}
	return "postgres"
}

// Check returns what is wrong with the settings of the chosen driver.
func (c Config) Check() []string { return drivers.Check(c.DriverName(), source{Config: c}) }

type postgresDriver struct{ source }

func (postgresDriver) Shareable() bool { return true }

func (d postgresDriver) Open(ctx context.Context) (*DB, error) {
	return d.connect(ctx, "pgx", dialect.Postgres)
}

// mysqlDriver is for MariaDB too, which speaks the same dialect.
type mysqlDriver struct{ source }

func (mysqlDriver) Shareable() bool { return true }

func (d mysqlDriver) Open(ctx context.Context) (*DB, error) {
	my, err := mysql.ParseDSN(d.DSN)
	if err != nil {
		return nil, fmt.Errorf("invalid mysql dsn: %w", err)
	}
	// Required so DATETIME columns scan into time.Time, in UTC.
	my.ParseTime = true
	my.Loc = time.UTC
	// Else the index of names leaves out every pair of letters with an "a" or an "i" in
	// it, because those are English stop words. The index takes this from the connection
	// that creates it, and again from any that rebuilds the table, so all of them have it.
	if my.Params == nil {
		my.Params = map[string]string{}
	}
	my.Params["innodb_ft_enable_stopword"] = "OFF"
	d.DSN = my.FormatDSN()
	return d.connect(ctx, "mysql", dialect.MySQL)
}

type sqliteDriver struct{ source }

// Shareable is false: the database is a file on one machine.
func (sqliteDriver) Shareable() bool { return false }

func (d sqliteDriver) Open(ctx context.Context) (*DB, error) {
	for name, value := range map[string]string{
		"foreign_keys": "1",
		"busy_timeout": "5000", // ms to wait for another program that has the file, such as a backup
	} {
		if !strings.Contains(d.DSN, name) {
			sep := "?"
			if strings.Contains(d.DSN, "?") {
				sep = "&"
			}
			d.DSN += sep + "_pragma=" + name + "(" + value + ")"
		}
	}
	// A single connection keeps in-memory databases coherent and avoids
	// SQLITE_BUSY under concurrent writers.
	d.MaxOpenConns, d.MaxIdleConns, d.ConnMaxLifetime = 1, 1, 0
	return d.connect(ctx, "sqlite", dialect.SQLite)
}
