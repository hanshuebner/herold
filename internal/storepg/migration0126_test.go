package storepg_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hanshuebner/herold/internal/storepg"
)

// TestMigration0126ExistingCalendarRows is storesqlite's test of the same
// name for Postgres. The schema-125 fixture lives in its own schema inside
// a transaction that is rolled back.
func TestMigration0126ExistingCalendarRows(t *testing.T) {
	dsn, ok := getDSN(t)
	if !ok {
		t.Skip("HEROLD_PG_DSN not set; skipping Postgres integration test")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	exec := func(q string) {
		t.Helper()
		if _, err := tx.Exec(ctx, q); err != nil {
			t.Fatalf("exec: %v\n%s", err, q)
		}
	}
	apply := func(after, through int) {
		t.Helper()
		bodies, err := storepg.MigrationsBetween(after, through)
		if err != nil || len(bodies) == 0 {
			t.Fatalf("MigrationsBetween(%d, %d) = %d bodies, %v", after, through, len(bodies), err)
		}
		for _, b := range bodies {
			exec(b)
		}
	}
	exec(`CREATE SCHEMA migration0126_fixture`)
	exec(`SET LOCAL search_path TO migration0126_fixture`)
	apply(0, 125)
	exec(`INSERT INTO principals (kind, canonical_email, created_at_us, updated_at_us)
	      VALUES (0, 'fixture@example.test', 1, 1)`)
	exec(`INSERT INTO calendars (principal_id, name, created_at_us, updated_at_us)
	      SELECT id, n, 1, 1 FROM principals, unnest(ARRAY['a','b']) AS n`)
	exec(`INSERT INTO calendar_events (calendar_id, principal_id, uid, jscalendar_json,
	        start_us, end_us, summary, created_at_us, updated_at_us)
	      SELECT id, principal_id, name, '{}'::bytea, 1, 2, 's', 1, 1 FROM calendars`)
	apply(125, 126)

	var cals, events int
	if err := tx.QueryRow(ctx, `
		SELECT (SELECT COUNT(*) FROM calendars
		         WHERE import_provider = '' AND import_remote_id = '' AND import_sync_token = ''
		           AND import_last_sync_at_us = 0 AND import_last_error = '' AND NOT import_enabled),
		       (SELECT COUNT(*) FROM calendar_events WHERE remote_event_id = '')`).Scan(&cals, &events); err != nil {
		t.Fatalf("count: %v", err)
	}
	if cals != 2 || events != 2 {
		t.Fatalf("after migration: calendars %d, events %d; want 2, 2", cals, events)
	}
}
