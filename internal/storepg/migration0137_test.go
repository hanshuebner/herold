package storepg_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hanshuebner/herold/internal/storepg"
)

// TestMigration0137ExistingRows is storesqlite's test of the same name for
// Postgres.
func TestMigration0137ExistingRows(t *testing.T) {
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
	exec(`CREATE SCHEMA migration0137_fixture`)
	exec(`SET LOCAL search_path TO migration0137_fixture`)
	apply(0, 136)
	// The fixture holds rows without what refers to them.
	exec(`SET LOCAL session_replication_role = replica`)
	exec(`INSERT INTO principals (id, kind, canonical_email, flags, created_at_us, updated_at_us) OVERRIDING SYSTEM VALUE VALUES (7, 1, 'op@x.test', 4, 1, 1), (8, 1, 'root@x.test', 36, 1, 1), (9, 1, 'u@x.test', 0, 1, 1)`)
	exec(`INSERT INTO api_keys (id, principal_id, hash, name, created_at_us, last_used_at_us) OVERRIDING SYSTEM VALUE
		 VALUES (1, 9, 'a', 'n', 1, 0), (2, 9, 'b', 'n', 1, 0), (3, 7, 'c', 'n', 1, 0), (4, 9, 'd', 'n', 1, 0)`)
	exec(`INSERT INTO audit_log (at_us, actor_kind, actor_id, action, subject, outcome)
		 VALUES (1, 1, '7', 'apikey.create', 'apikey:1', 1), (2, 1, '8', 'apikey.create', 'apikey:2', 1),
		        (3, 1, '7', 'apikey.create', 'apikey:3', 1), (4, 1, '9', 'apikey.create', 'apikey:4', 1)`)
	apply(136, 137)
	var got string
	if err := tx.QueryRow(ctx, `
		SELECT string_agg(created_by::text, ',' ORDER BY id) FROM api_keys`).Scan(&got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if want := "7,0,0,0"; got != want {
		t.Fatalf("created_by = %q, want %q", got, want)
	}
}
