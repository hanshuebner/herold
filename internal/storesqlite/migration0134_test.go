package storesqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/hanshuebner/herold/internal/storesqlite"
)

// TestMigration0134ExistingRows applies migration 0134 to a schema-133
// fixture: the rights, rules and keys of a domain that is not hosted go,
// all others stay.
func TestMigration0134ExistingRows(t *testing.T) {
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
	apply(0, 133)
	for _, q := range []string{
		`PRAGMA foreign_keys = OFF`,
		`INSERT INTO domains (name, is_local, created_at_us) VALUES ('keep.test', 1, 1)`,
		`INSERT INTO grants (subject_id, resource_kind, resource_id, level, granted_at_us)
		 VALUES (1, 'domain', 'keep.test', 'operator', 1), (1, 'domain', 'gone.test', 'operator', 1),
		        (1, 'list', 'gone.test', 'owner', 1)`,
		`INSERT INTO oidc_claim_mapping_rules (provider_name, claim, match_value, resource_kind, resource_id, level, created_at_us)
		 VALUES ('p', 'groups', 'a', 'domain', 'keep.test', 'operator', 1),
		        ('p', 'groups', 'b', 'domain', 'gone.test', 'operator', 1)`,
		`INSERT INTO dkim_keys (domain, selector, algorithm, private_key_pem, public_key_b64, status, created_at_us)
		 VALUES ('Keep.test', 's', 1, 'k', 'p', 1, 1), ('gone.test', 's', 1, 'k', 'p', 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	apply(133, 134)
	var orphans, all int
	if err := db.QueryRowContext(ctx, `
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
