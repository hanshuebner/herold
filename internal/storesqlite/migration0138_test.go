package storesqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/hanshuebner/herold/internal/storesqlite"
)

// TestMigration0138ExistingRows applies migration 0138 to a schema-137
// fixture: with a domain operator every account that is no super-admin is
// marked, without one none is.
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
