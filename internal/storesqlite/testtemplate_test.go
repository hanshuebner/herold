package storesqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
)

// databaseContent lists the schema and the row count of every table.
func databaseContent(t *testing.T, path string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", buildDSN(path, Options{}))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT type, name, COALESCE(sql, '') FROM sqlite_master ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out, tables []string
	for rows.Next() {
		var kind, name, text string
		if err := rows.Scan(&kind, &name, &text); err != nil {
			t.Fatal(err)
		}
		out = append(out, kind+" "+name+" "+text)
		if kind == "table" {
			tables = append(tables, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, name := range tables {
		var n string
		if err := db.QueryRow(`SELECT COUNT(*) FROM "` + name + `"`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		out = append(out, name+" rows "+n)
	}
	return out
}

// A store opened in a test has the schema and seed rows of a database that
// ran the migrations itself.
func TestOpen_SeededStoreEqualsMigratedOne(t *testing.T) {
	ctx := context.Background()
	direct := filepath.Join(t.TempDir(), "direct.db")
	if err := migrateFile(ctx, direct); err != nil {
		t.Fatal(err)
	}
	seeded := filepath.Join(t.TempDir(), "seeded.db")
	st, err := Open(ctx, seeded, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	want, got := databaseContent(t, direct), databaseContent(t, seeded)
	if len(want) < 100 {
		t.Fatalf("migrated database lists %d entries, want its whole schema", len(want))
	}
	if !slices.Equal(want, got) {
		t.Errorf("seeded store differs from a migrated one:\n got %q\nwant %q", got, want)
	}
}
