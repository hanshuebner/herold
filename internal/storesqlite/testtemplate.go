package storesqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// migratedTemplate holds the bytes of an empty, fully migrated database.
// It is built at most once per test process, by the same applyMigrations
// that serves every Open.
var migratedTemplate = sync.OnceValues(buildMigratedTemplate)

// seedForTest gives a test binary's fresh store its schema by writing the
// migrated template to path. The whole migration chain takes 10 to 30 s
// under the race detector, and the test suites open thousands of stores.
// It does nothing outside a test binary and for a database that exists
// already; applyMigrations then finds the schema current, or brings it
// there.
func seedForTest(path string) error {
	if !testing.Testing() {
		return nil
	}
	for _, p := range []string{path, path + "-wal", path + "-journal"} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	}
	if fi, err := os.Stat(filepath.Dir(path)); err != nil || !fi.IsDir() {
		return nil // sql.Open reports the unusable path
	}
	tmpl, err := migratedTemplate()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil // sql.Open reports the unusable path
	}
	if _, err := f.Write(tmpl); err != nil {
		_ = f.Close()
		return fmt.Errorf("storesqlite: write test template: %w", err)
	}
	return f.Close()
}

func buildMigratedTemplate() ([]byte, error) {
	dir, err := os.MkdirTemp("", "herold-sqlite-template-")
	if err != nil {
		return nil, fmt.Errorf("storesqlite: test template: %w", err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "template.db")
	if err := migrateFile(context.Background(), path); err != nil {
		return nil, fmt.Errorf("storesqlite: test template: %w", err)
	}
	return os.ReadFile(path)
}

// migrateFile creates the database at path, runs every migration on it and
// folds the WAL into the main file, so that the file alone is the database.
func migrateFile(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", buildDSN(path, Options{BulkImport: true}))
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	if err := applyMigrations(ctx, db, slog.New(slog.DiscardHandler)); err != nil {
		_ = db.Close()
		return err
	}
	var busy, logged, moved int
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logged, &moved); err != nil {
		_ = db.Close()
		return err
	}
	if busy != 0 {
		_ = db.Close()
		return errors.New("wal checkpoint was busy")
	}
	return db.Close()
}
