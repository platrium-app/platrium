package db

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"entgo.io/ent/dialect"
)

// ent makes the index on drive_items that has names in order. This file adds one that
// also finds the middle of a name, where the database can have it:
//
//	postgres  a trigram index, if the pg_trgm extension is there or can be turned on
//	mysql     a full-text index with the ngram parser
//	sqlite    an FTS5 table that triggers keep in step
//	mariadb   none
//
// It only makes searching faster. Results are the same without it.

const (
	nameIndex = "driveitem_search_name_trigram"
	// indexedLen is the shortest word that the index is asked for, in characters.
	indexedLen = 3
	// setupLock keeps engines that start together from setting up the database at once.
	// On Postgres it belongs to the database, on MySQL to the server.
	setupLock = 7283640182
)

// setUp makes the tables and indexes. Of several engines, one does it while the others
// wait. The lock belongs to the connection, so it is free again if that engine dies.
func (d *DB) setUp(ctx context.Context) error {
	if d.dialect == dialect.SQLite { // one process, and one connection
		if err := d.Schema.Create(ctx); err != nil {
			return fmt.Errorf("failed to migrate schema: %w", err)
		}
		return d.withConn(ctx, d.createNameIndex)
	}
	return d.withConn(ctx, func(ctx context.Context, conn *sql.Conn) error {
		lock, unlock := "SELECT pg_advisory_lock($1)", "SELECT pg_advisory_unlock($1)"
		if d.dialect == dialect.MySQL {
			lock = "SELECT GET_LOCK(MD5(CONCAT(?, DATABASE())), 31536000)"
			unlock = "SELECT RELEASE_LOCK(MD5(CONCAT(?, DATABASE())))"
		}
		waiting := time.AfterFunc(5*time.Second, func() {
			log.Print("database: waiting for another engine to finish setting it up")
		})
		_, err := conn.ExecContext(ctx, lock, setupLock)
		waiting.Stop()
		if err != nil {
			return fmt.Errorf("failed to lock the database setup: %w", err)
		}
		defer conn.ExecContext(context.WithoutCancel(ctx), unlock, setupLock)

		if err := d.Schema.Create(ctx); err != nil {
			return fmt.Errorf("failed to migrate schema: %w", err)
		}
		return d.createNameIndex(ctx, conn)
	})
}

func (d *DB) withConn(ctx context.Context, fn func(context.Context, *sql.Conn) error) error {
	conn, err := d.sqlDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return fn(ctx, conn)
}

// createNameIndex makes the index if it is missing. A database that refuses it is used
// without, and asked again at the next start.
func (d *DB) createNameIndex(ctx context.Context, conn *sql.Conn) error {
	exists, err := d.hasNameIndex(ctx, conn)
	if err != nil || exists {
		return err
	}
	create := d.createPostgresIndex
	switch d.dialect {
	case dialect.MySQL:
		var version string
		if err := conn.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
			return err
		}
		if strings.Contains(version, "MariaDB") {
			return nil
		}
		create = createMySQLIndex
	case dialect.SQLite:
		create = createSQLiteIndex
	}
	if err := create(ctx, conn); err != nil {
		if ctx.Err() != nil || conn.PingContext(ctx) != nil {
			return fmt.Errorf("failed to create the index for searching names: %w", err)
		}
		log.Printf("database: searching names will be slower in large drives, their index can't be created: %v", err)
	}
	return nil
}

func (d *DB) hasNameIndex(ctx context.Context, conn *sql.Conn) (bool, error) {
	// Postgres doesn't use an index that isn't valid.
	query, args := "SELECT COUNT(*) FROM pg_index WHERE indexrelid = to_regclass($1) AND indisvalid", []any{nameIndex}
	switch d.dialect {
	case dialect.MySQL:
		query = "SELECT COUNT(*) > 0 FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = 'drive_items' AND index_name = ?"
	case dialect.SQLite:
		// The triggers are gone if a migration had to rebuild the table.
		query = "SELECT COUNT(*) = 5 FROM sqlite_master WHERE name LIKE 'drive_item_names%' AND name IN ('drive_item_names', 'drive_item_names_fts', 'drive_item_names_insert', 'drive_item_names_update', 'drive_item_names_delete')"
		args = nil
	}
	var exists int
	if err := conn.QueryRowContext(ctx, query, args...).Scan(&exists); err != nil {
		return false, fmt.Errorf("failed to look for the index of names: %w", err)
	}
	return exists == 1, nil
}

func (d *DB) createPostgresIndex(ctx context.Context, conn *sql.Conn) error {
	// CREATE INDEX CONCURRENTLY by hand leaves an invalid one if it is interrupted, but
	// also while it is still at work. So this doesn't drop it.
	var invalid bool
	if err := conn.QueryRowContext(ctx, "SELECT to_regclass($1) IS NOT NULL", nameIndex).Scan(&invalid); err != nil {
		return err
	}
	if invalid {
		return fmt.Errorf("%[1]s is there but not valid. If nothing is building it any more, run DROP INDEX %[1]s and restart the engine", nameIndex)
	}
	if _, err := conn.ExecContext(ctx, "CREATE EXTENSION IF NOT EXISTS pg_trgm"); err != nil {
		return err
	}
	// Some services keep extensions in a schema that isn't searched by itself.
	var schema string
	if err := conn.QueryRowContext(ctx, "SELECT quote_ident(nspname) FROM pg_extension JOIN pg_namespace n ON n.oid = extnamespace WHERE extname = 'pg_trgm'").Scan(&schema); err != nil {
		return err
	}
	_, err := conn.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS "+nameIndex+" ON drive_items USING gin (search_name "+schema+".gin_trgm_ops)")
	return err
}

func createMySQLIndex(ctx context.Context, conn *sql.Conn) error {
	// The index remembers this. Else it leaves out every pair of letters with an "a" or
	// an "i" in it, because those are English stop words.
	if _, err := conn.ExecContext(ctx, "SET SESSION innodb_ft_enable_stopword = OFF"); err != nil {
		return err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), "SET SESSION innodb_ft_enable_stopword = DEFAULT")
	_, err := conn.ExecContext(ctx, "CREATE FULLTEXT INDEX "+nameIndex+" ON drive_items (search_name) WITH PARSER ngram")
	return err
}

func createSQLiteIndex(ctx context.Context, conn *sql.Conn) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const add = "INSERT INTO drive_item_names_fts (rowid, search_name) SELECT id, new.search_name FROM drive_item_names WHERE item_id = new.id;"
	const remove = "DELETE FROM drive_item_names_fts WHERE rowid = (SELECT id FROM drive_item_names WHERE item_id = old.id);"
	for _, stmt := range []string{
		"DROP TRIGGER IF EXISTS drive_item_names_insert",
		"DROP TRIGGER IF EXISTS drive_item_names_update",
		"DROP TRIGGER IF EXISTS drive_item_names_delete",
		"DROP TABLE IF EXISTS drive_item_names_fts",
		"DROP TABLE IF EXISTS drive_item_names",
		// FTS5 rows have a number, and SQLite may change those of drive_items.
		"CREATE TABLE drive_item_names (id INTEGER PRIMARY KEY, item_id TEXT NOT NULL UNIQUE)",
		"CREATE VIRTUAL TABLE drive_item_names_fts USING fts5(search_name, tokenize='trigram', content='', contentless_delete=1)",
		"INSERT INTO drive_item_names (item_id) SELECT id FROM drive_items",
		"INSERT INTO drive_item_names_fts (rowid, search_name) SELECT n.id, i.search_name FROM drive_item_names n JOIN drive_items i ON i.id = n.item_id",
		"CREATE TRIGGER drive_item_names_insert AFTER INSERT ON drive_items BEGIN INSERT INTO drive_item_names (item_id) VALUES (new.id); " + add + " END",
		"CREATE TRIGGER drive_item_names_update AFTER UPDATE OF search_name ON drive_items WHEN old.search_name <> new.search_name BEGIN " + remove + " " + add + " END",
		"CREATE TRIGGER drive_item_names_delete AFTER DELETE ON drive_items BEGIN " + remove + " DELETE FROM drive_item_names WHERE item_id = old.id; END",
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// NameContains is the condition for items, called i in the query, that have a word
// anywhere in their search_name. It has ? placeholders, see Rebind.
func (d *DB) NameContains(word string) (string, []any) {
	cond, args := "i.search_name LIKE ?"+LikeEscape, []any{"%" + EscapeLike(word) + "%"}
	// Postgres and MySQL split names where there is no letter or digit.
	run := longestRun(word)
	switch {
	case !d.nameIndexed:
	case d.dialect == dialect.Postgres:
		// It uses the index by itself, even for a word that is too short. Then it reads
		// all of it, which takes far longer than the one that has names in order.
		if utf8.RuneCountInString(run) < indexedLen {
			cond = "i.search_name || '' LIKE ?" + LikeEscape
		}
	case d.dialect == dialect.MySQL:
		if utf8.RuneCountInString(run) >= indexedLen {
			return "MATCH (i.search_name) AGAINST (? IN BOOLEAN MODE) AND " + cond, append([]any{`"` + run + `"`}, args...)
		}
	case utf8.RuneCountInString(word) >= indexedLen: // SQLite
		return "i.id IN (SELECT item_id FROM drive_item_names WHERE id IN (SELECT rowid FROM drive_item_names_fts WHERE drive_item_names_fts MATCH ?)) AND " + cond,
			append([]any{`"` + strings.ReplaceAll(word, `"`, `""`) + `"`}, args...)
	}
	return cond, args
}

// LikeEscape goes after a LIKE whose pattern has text from EscapeLike. Without it,
// databases disagree on how to escape.
const LikeEscape = " ESCAPE '!'"

// EscapeLike makes text stand for itself in a pattern of LIKE.
func EscapeLike(s string) string {
	return strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(s)
}

func longestRun(word string) string {
	var longest string
	for _, run := range strings.FieldsFunc(word, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if utf8.RuneCountInString(run) > utf8.RuneCountInString(longest) {
			longest = run
		}
	}
	return longest
}
