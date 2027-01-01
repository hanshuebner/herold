package storepg_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hanshuebner/herold/internal/storepg"
)

// TestMigration0136ExistingRows is storesqlite's test of the same name for
// Postgres.
func TestMigration0136ExistingRows(t *testing.T) {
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
	exec(`CREATE SCHEMA migration0136_fixture`)
	exec(`SET LOCAL search_path TO migration0136_fixture`)
	apply(0, 135)
	// The fixture holds rows without what refers to them.
	exec(`SET LOCAL session_replication_role = replica`)
	exec(`INSERT INTO principals (id, kind, canonical_email, flags, created_at_us, updated_at_us) OVERRIDING SYSTEM VALUE VALUES (7, 1, 'op@x.test', 4, 1, 1), (8, 1, 'root@x.test', 36, 1, 1)`)
	exec(`INSERT INTO webhooks (id, owner_kind, owner_id, target_url, hmac_secret, delivery_mode, retry_policy_json, active, created_at_us, updated_at_us) OVERRIDING SYSTEM VALUE
		 VALUES (1, 1, 'x.test', 'u', '\x00', 1, '{}', TRUE, 1, 1), (2, 1, 'x.test', 'u', '\x00', 1, '{}', TRUE, 1, 1),
		        (3, 1, 'x.test', 'u', '\x00', 1, '{}', TRUE, 1, 1), (4, 1, 'x.test', 'u', '\x00', 1, '{}', TRUE, 1, 1)`)
	exec(`INSERT INTO audit_log (at_us, actor_kind, actor_id, action, subject, outcome)
		 VALUES (1, 1, '7', 'hook.create', 'webhook:1', 1), (2, 1, '8', 'hook.create', 'webhook:2', 1),
		        (3, 1, '7', 'hook.create', 'webhook:4', 1), (4, 1, '8', 'hook.update', 'webhook:4', 1),
		        (5, 3, 'system', 'hook.create', 'webhook:3', 1)`)
	apply(135, 136)
	var got string
	if err := tx.QueryRow(ctx, `
		SELECT string_agg(created_by::text, ',' ORDER BY id) FROM webhooks`).Scan(&got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if want := "7,0,0,7"; got != want {
		t.Fatalf("created_by = %q, want %q", got, want)
	}
}
