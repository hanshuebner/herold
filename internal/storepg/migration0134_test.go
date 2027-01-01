package storepg_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hanshuebner/herold/internal/storepg"
)

// TestMigration0134ExistingRows is storesqlite's test of the same name for
// Postgres.
func TestMigration0134ExistingRows(t *testing.T) {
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
	exec(`CREATE SCHEMA migration0134_fixture`)
	exec(`SET LOCAL search_path TO migration0134_fixture`)
	apply(0, 133)
	// The fixture holds rows without their principal or provider.
	exec(`SET LOCAL session_replication_role = replica`)
	exec(`INSERT INTO domains (name, is_local, created_at_us) VALUES ('keep.test', true, 1)`)
	exec(`INSERT INTO grants (subject_id, resource_kind, resource_id, level, granted_at_us)
		 VALUES (1, 'domain', 'keep.test', 'operator', 1), (1, 'domain', 'gone.test', 'operator', 1),
		        (1, 'list', 'gone.test', 'owner', 1)`)
	exec(`INSERT INTO oidc_claim_mapping_rules (provider_name, claim, match_value, resource_kind, resource_id, level, created_at_us)
		 VALUES ('p', 'groups', 'a', 'domain', 'keep.test', 'operator', 1),
		        ('p', 'groups', 'b', 'domain', 'gone.test', 'operator', 1)`)
	exec(`INSERT INTO dkim_keys (domain, selector, algorithm, private_key_pem, public_key_b64, status, created_at_us)
		 VALUES ('Keep.test', 's', 1, 'k', 'p', 1, 1), ('gone.test', 's', 1, 'k', 'p', 1, 1)`)
	apply(133, 134)
	var orphans, all int
	if err := tx.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM grants WHERE resource_id = 'gone.test' AND resource_kind = 'domain')
		     + (SELECT count(*) FROM oidc_claim_mapping_rules WHERE resource_id = 'gone.test')
		     + (SELECT count(*) FROM dkim_keys WHERE domain = 'gone.test'),
		       (SELECT count(*) FROM grants) + (SELECT count(*) FROM oidc_claim_mapping_rules)
		     + (SELECT count(*) FROM dkim_keys)`).Scan(&orphans, &all); err != nil {
		t.Fatalf("read: %v", err)
	}
	if orphans != 0 || all != 4 {
		t.Fatalf("orphans = %d, rows = %d, want 0 and 4", orphans, all)
	}
}
