package storepg_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hanshuebner/herold/internal/storepg"
)

// TestMigration0129ExistingRows is storesqlite's test of the same name for
// Postgres. The schema-128 fixture lives in its own schema inside a
// transaction that is rolled back.
func TestMigration0129ExistingRows(t *testing.T) {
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
	exec(`CREATE SCHEMA migration0129_fixture`)
	exec(`SET LOCAL search_path TO migration0129_fixture`)
	apply(0, 128)
	// The fixture holds rows without their principal or identity.
	exec(`SET LOCAL session_replication_role = replica`)
	const scope = "openid https://www.googleapis.com/auth/calendar.calendarlist.readonly"
	exec(`INSERT INTO calendar_grants (principal_id, provider, refresh_token_sealed, status, scope,
	        account_email, connected_at_us, updated_at_us)
	      VALUES (1, 'google', '\x00', 'active', '` + scope + `', 'a@x.test', 1, 11),
	             (2, 'google', '\x00', 'needs-consent', '` + scope + `', 'a@x.test', 1, 12),
	             (3, 'google', '\x00', 'active', 'openid', 'a@x.test', 1, 13),
	             (4, 'google', '\x00', 'active', '` + scope + `', '', 1, 14)`)
	exec(`INSERT INTO identity_submission (identity_id, submit_host, submit_port, submit_security,
	        submit_auth_method, state, state_at_us, created_at_us, updated_at_us)
	      VALUES ('a', 'h', 587, 'starttls', 'password', 'auth-failed', 21, 1, 1),
	             ('b', 'h', 587, 'starttls', 'password', 'ok', 22, 1, 1),
	             ('c', 'h', 587, 'starttls', 'password', 'unreachable', 23, 1, 1)`)
	apply(128, 129)
	var got string
	if err := tx.QueryRow(ctx, `
		SELECT (SELECT string_agg(refused_since_us::text, ',' ORDER BY principal_id) FROM calendar_grants)
		    || ';' || (SELECT string_agg(refused_since_us::text, ',' ORDER BY identity_id) FROM identity_submission)`).Scan(&got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if want := "0,12,13,14;21,0,0"; got != want {
		t.Fatalf("refused_since_us = %q, want %q", got, want)
	}
}
