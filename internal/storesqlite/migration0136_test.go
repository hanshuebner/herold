package storesqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/hanshuebner/herold/internal/storesqlite"
)

// TestMigration0136ExistingRows applies migration 0136 to a schema-135
// fixture: a webhook the audit log shows an operator setting up is that
// operator's, all others the super-admin's.
func TestMigration0136ExistingRows(t *testing.T) {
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
	apply(0, 135)
	for _, q := range []string{
		`PRAGMA foreign_keys = OFF`,
		`INSERT INTO principals (id, kind, canonical_email, flags, created_at_us, updated_at_us) VALUES (7, 1, 'op@x.test', 4, 1, 1), (8, 1, 'root@x.test', 36, 1, 1)`,
		`INSERT INTO webhooks (id, owner_kind, owner_id, target_url, hmac_secret, delivery_mode, retry_policy_json, active, created_at_us, updated_at_us)
		 VALUES (1, 1, 'x.test', 'u', x'00', 1, '{}', 1, 1, 1), (2, 1, 'x.test', 'u', x'00', 1, '{}', 1, 1, 1),
		        (3, 1, 'x.test', 'u', x'00', 1, '{}', 1, 1, 1), (4, 1, 'x.test', 'u', x'00', 1, '{}', 1, 1, 1)`,
		`INSERT INTO audit_log (at_us, actor_kind, actor_id, action, subject, outcome)
		 VALUES (1, 1, '7', 'hook.create', 'webhook:1', 1), (2, 1, '8', 'hook.create', 'webhook:2', 1),
		        (3, 1, '7', 'hook.create', 'webhook:4', 1), (4, 1, '8', 'hook.update', 'webhook:4', 1),
		        (5, 3, 'system', 'hook.create', 'webhook:3', 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	apply(135, 136)
	var got string
	if err := db.QueryRowContext(ctx, `
		SELECT group_concat(created_by, ',') FROM (SELECT created_by FROM webhooks ORDER BY id)`).Scan(&got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if want := "7,0,0,7"; got != want {
		t.Fatalf("created_by = %q, want %q", got, want)
	}
}
