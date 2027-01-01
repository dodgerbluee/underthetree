package main

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"
)

// Add a new numbered file for each change. Released files are never edited.
//
//go:embed migrations/*.sql
var migrationFiles embed.FS

//go:embed migrations/00001_baseline.sql
var schema string

func databasePath() string {
	if path := os.Getenv("DATABASE_PATH"); path != "" {
		return path
	}
	return filepath.Join(os.Getenv("DATA_DIR"), "christmas.db")
}

func openDatabase(path string) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve SQLite database path %q: %w", path, err)
	}
	dir := filepath.Dir(absolute)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return nil, fmt.Errorf("create SQLite data directory %q: %w", dir, err)
	}

	source := url.URL{
		Scheme: "file",
		Path:   absolute,
		RawQuery: url.Values{"_pragma": {
			"busy_timeout(10000)",
			"journal_mode(WAL)",
			"synchronous(NORMAL)",
			"foreign_keys(ON)",
			"secure_delete(ON)",
		}}.Encode(),
	}
	db, err := sql.Open("sqlite", source.String())
	if err != nil {
		return nil, fmt.Errorf("open SQLite at %q: %w", absolute, err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open SQLite at %q (uid %d gid %d): %w", absolute, os.Geteuid(), os.Getegid(), err)
	}
	if err := migrate(context.Background(), db, absolute); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade SQLite database at %q: %w", absolute, err)
	}
	return db, nil
}

func migrate(ctx context.Context, db *sql.DB, path string) error {
	files, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, files)
	if err != nil {
		return err
	}
	var existing, versioned bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='users'),
		EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='goose_db_version')`).Scan(&existing, &versioned); err != nil {
		return err
	}
	pending := true
	if versioned {
		if pending, err = provider.HasPending(ctx); err != nil {
			return err
		}
	}
	if !pending {
		return nil
	}
	if existing {
		sources := provider.ListSources()
		if err := backup(ctx, db, fmt.Sprintf("%s.before-v%d", path, sources[len(sources)-1].Version)); err != nil {
			return fmt.Errorf("back up before upgrading: %w", err)
		}
		if err := migrateReceivedStatus(db); err != nil {
			return fmt.Errorf("upgrade gift statuses: %w", err)
		}
	}
	_, err = provider.Up(ctx)
	return err
}

// backup writes a complete copy, including changes still in the write-ahead log.
// A copy left by an earlier attempt is the older state, so it is kept.
func backup(ctx context.Context, db *sql.DB, target string) error {
	if _, err := os.Stat(target); err == nil {
		return nil
	}
	partial := target + ".partial"
	if err := os.RemoveAll(partial); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, partial); err != nil {
		return err
	}
	// It holds password hashes and settings.
	if err := os.Chmod(partial, 0600); err != nil {
		return err
	}
	if err := checkCopy(ctx, partial); err != nil {
		return fmt.Errorf("the copy is not usable: %w", errors.Join(err, os.Remove(partial)))
	}
	if err := os.Rename(partial, target); err != nil {
		return err
	}
	slog.Info("Backed up the database before upgrading it", "file", target)
	return nil
}

// checkCopy reads a finished copy from start to end, so a damaged one never becomes the backup.
func checkCopy(ctx context.Context, path string) error {
	source := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	copied, err := sql.Open("sqlite", source.String())
	if err != nil {
		return err
	}
	defer copied.Close()
	var result string
	if err := copied.QueryRowContext(ctx, `PRAGMA integrity_check(1)`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New(result)
	}
	return nil
}

// SQLite requires rebuilding the table to expand the status CHECK constraint.
// Suspend cascades during the rebuild so order, flags and bundle membership survive.
func migrateReceivedStatus(db *sql.DB) error {
	var supported bool
	if err := db.QueryRow(`SELECT instr(sql, 'Received') > 0 FROM sqlite_schema WHERE name='gifts' AND type='table'`).Scan(&supported); err != nil || supported {
		return err
	}
	if _, err := db.Exec("PRAGMA foreign_keys=OFF"); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`CREATE TEMP TABLE saved_gifts AS SELECT * FROM gifts; DROP TABLE gifts;`); err != nil {
		return err
	}
	if _, err := tx.Exec(schema); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO gifts SELECT * FROM saved_gifts; DROP TABLE saved_gifts;`); err != nil {
		return err
	}
	var violations int
	if err := tx.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil {
		return err
	}
	if violations != 0 {
		return fmt.Errorf("%d foreign key violations", violations)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = db.Exec("PRAGMA foreign_keys=ON")
	return err
}
