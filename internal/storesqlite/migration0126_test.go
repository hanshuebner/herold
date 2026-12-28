package storesqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/hanshuebner/herold/internal/storesqlite"
)

// TestMigration0126ExistingCalendarRows applies migration 0126 to a
// schema-125 fixture database: existing calendars and events read as
// owned in Herold, and any number of them share the empty import and
// remote-event ids under the partial unique indexes.
func TestMigration0126ExistingCalendarRows(t *testing.T) {
	ctx := context.Background()
	db, err := storesqlite.OpenRaw(filepath.Join(t.TempDir(), "meta.db"))
	if err != nil {
		t.Fatalf("OpenRaw: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	apply := func(after, through int) {
		t.Helper()
		bodies, err := storesqlite.MigrationsBetween(after, through)
		if err != nil || len(bodies) == 0 {
			t.Fatalf("MigrationsBetween(%d, %d) = %d bodies, %v", after, through, len(bodies), err)
		}
		for _, b := range bodies {
			if _, err := db.ExecContext(ctx, b); err != nil {
				t.Fatalf("apply migration: %v", err)
			}
		}
	}
	apply(0, 125)
	// The fixture holds calendar rows without their principal.
	for _, q := range []string{
		`PRAGMA foreign_keys = OFF`,
		`INSERT INTO calendars (id, principal_id, name, created_at_us, updated_at_us)
		 VALUES (1, 1, 'a', 1, 1), (2, 1, 'b', 1, 1)`,
		`INSERT INTO calendar_events (id, calendar_id, principal_id, uid, jscalendar_json,
		   start_us, end_us, summary, created_at_us, updated_at_us)
		 VALUES (1, 1, 1, 'u1', x'7b7d', 1, 2, 's', 1, 1), (2, 1, 1, 'u2', x'7b7d', 1, 2, 's', 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	apply(125, 126)

	var n int
	if err := db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM calendars
		 WHERE import_provider = '' AND import_remote_id = '' AND import_sync_token = ''
		   AND import_last_sync_at_us = 0 AND import_last_error = '' AND import_enabled = 0`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("calendars after migration = %d, %v; want 2", n, err)
	}
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM calendar_events WHERE remote_event_id = ''`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("events after migration = %d, %v; want 2", n, err)
	}
}
