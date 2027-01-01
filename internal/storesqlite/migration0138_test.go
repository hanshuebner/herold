package storesqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/hanshuebner/herold/internal/storesqlite"
)

// TestMigration0138ExistingRows applies migration 0138 to a schema-137
// fixture: with a domain operator every account that is no super-admin is
// marked, without one none is. An account that already is an operator is
// marked only when another operator holds the domain of its address.
func TestMigration0138ExistingRows(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct{ operatorFlags, want string }{
		"with an operator":    {"4", "68,36,64"},
		"without an operator": {"0", "0,36,0"},
	} {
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
		apply(0, 137)
		if _, err := db.ExecContext(ctx, `INSERT INTO principals (id, kind, canonical_email, flags, created_at_us, updated_at_us)
			VALUES (7, 1, 'op@x.test', `+c.operatorFlags+`, 1, 1), (8, 1, 'root@x.test', 36, 1, 1), (9, 1, 'u@x.test', 0, 1, 1)`); err != nil {
			t.Fatalf("seed: %v", err)
		}
		apply(137, 138)
		var got string
		if err := db.QueryRowContext(ctx, `
			SELECT group_concat(flags, ',') FROM (SELECT flags FROM principals ORDER BY id)`).Scan(&got); err != nil {
			t.Fatalf("read: %v", err)
		}
		if got != c.want {
			t.Errorf("%s: flags = %q, want %q", name, got, c.want)
		}
	}
}

// An operator who alone holds the domain of its address set its own account
// up, so the upgrade asks nothing of it at its next domain.
func TestMigration0138Operators(t *testing.T) {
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
	apply(0, 137)
	// 7 and 8 operate their own domains, 9 has its address where 7 operates.
	for _, stmt := range []string{
		`INSERT INTO principals (id, kind, canonical_email, flags, created_at_us, updated_at_us)
		 VALUES (7, 1, 'a@a.test', 4, 1, 1), (8, 1, 'b@b.test', 4, 1, 1), (9, 1, 'c@a.test', 4, 1, 1)`,
		`INSERT INTO grants (subject_kind, subject_id, resource_kind, resource_id, level, provenance, granted_at_us)
		 VALUES ('principal', 7, 'domain', 'a.test', 'operator', 'local', 1),
		        ('principal', 8, 'domain', 'b.test', 'operator', 'local', 1),
		        ('principal', 9, 'domain', 'c.test', 'operator', 'local', 1)`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	apply(137, 138)
	var got string
	if err := db.QueryRowContext(ctx, `
		SELECT group_concat(flags, ',') FROM (SELECT flags FROM principals ORDER BY id)`).Scan(&got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if got != "4,4,68" {
		t.Errorf("flags = %q, want \"4,4,68\"", got)
	}
}
