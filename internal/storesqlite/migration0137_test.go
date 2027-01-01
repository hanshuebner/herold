package storesqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/hanshuebner/herold/internal/storesqlite"
)

// TestMigration0137ExistingRows applies migration 0137 to a schema-136
// fixture: a key the audit log shows an operator making for another account
// records that operator, all others none.
func TestMigration0137ExistingRows(t *testing.T) {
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
	apply(0, 136)
	for _, q := range []string{
		`PRAGMA foreign_keys = OFF`,
		`INSERT INTO principals (id, kind, canonical_email, flags, created_at_us, updated_at_us) VALUES (7, 1, 'op@x.test', 4, 1, 1), (8, 1, 'root@x.test', 36, 1, 1), (9, 1, 'u@x.test', 0, 1, 1)`,
		`INSERT INTO api_keys (id, principal_id, hash, name, created_at_us, last_used_at_us)
		 VALUES (1, 9, 'a', 'n', 1, 0), (2, 9, 'b', 'n', 1, 0), (3, 7, 'c', 'n', 1, 0), (4, 9, 'd', 'n', 1, 0)`,
		`INSERT INTO audit_log (at_us, actor_kind, actor_id, action, subject, outcome)
		 VALUES (1, 1, '7', 'apikey.create', 'apikey:1', 1), (2, 1, '8', 'apikey.create', 'apikey:2', 1),
		        (3, 1, '7', 'apikey.create', 'apikey:3', 1), (4, 1, '9', 'apikey.create', 'apikey:4', 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	apply(136, 137)
	var got string
	if err := db.QueryRowContext(ctx, `
		SELECT group_concat(created_by, ',') FROM (SELECT created_by FROM api_keys ORDER BY id)`).Scan(&got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if want := "7,0,0,0"; got != want {
		t.Fatalf("created_by = %q, want %q", got, want)
	}
}
