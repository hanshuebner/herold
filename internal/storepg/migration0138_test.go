package storepg_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/hanshuebner/herold/internal/storepg"
)

// TestMigration0138ExistingRows is storesqlite's test of the same name for
// Postgres.
func TestMigration0138ExistingRows(t *testing.T) {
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
	for name, c := range map[string]struct{ operatorFlags, want string }{
		"with an operator":    {"4", "68,36,64"},
		"without an operator": {"0", "0,36,0"},
	} {
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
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
		exec(`CREATE SCHEMA migration0138_fixture`)
		exec(`SET LOCAL search_path TO migration0138_fixture`)
		apply(0, 137)
		exec(`INSERT INTO principals (id, kind, canonical_email, flags, created_at_us, updated_at_us) OVERRIDING SYSTEM VALUE
			VALUES (7, 1, 'op@x.test', ` + c.operatorFlags + `, 1, 1), (8, 1, 'root@x.test', 36, 1, 1), (9, 1, 'u@x.test', 0, 1, 1)`)
		apply(137, 138)
		var got string
		if err := tx.QueryRow(ctx, `
			SELECT string_agg(flags::text, ',' ORDER BY id) FROM principals`).Scan(&got); err != nil {
			t.Fatalf("read: %v", err)
		}
		if got != c.want {
			t.Errorf("%s: flags = %q, want %q", name, got, c.want)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatalf("rollback: %v", err)
		}
	}
}
