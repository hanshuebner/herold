package storesqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/hanshuebner/herold/internal/storesqlite"
)

// TestMigration0129ExistingRows applies migration 0129 to a schema-128
// fixture: grants that need consent and submissions in state auth-failed
// start as refused with the time they last changed, all others do not.
func TestMigration0129ExistingRows(t *testing.T) {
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
	apply(0, 128)
	const scope = "openid https://www.googleapis.com/auth/calendar.calendarlist.readonly"
	for _, q := range []string{
		`PRAGMA foreign_keys = OFF`,
		`INSERT INTO calendar_grants (principal_id, provider, refresh_token_sealed, status, scope,
		   account_email, connected_at_us, updated_at_us)
		 VALUES (1, 'google', x'00', 'active', '` + scope + `', 'a@x.test', 1, 11),
		        (2, 'google', x'00', 'needs-consent', '` + scope + `', 'a@x.test', 1, 12),
		        (3, 'google', x'00', 'active', 'openid', 'a@x.test', 1, 13),
		        (4, 'google', x'00', 'active', '` + scope + `', '', 1, 14)`,
		`INSERT INTO identity_submission (identity_id, submit_host, submit_port, submit_security,
		   submit_auth_method, state, state_at_us, created_at_us, updated_at_us)
		 VALUES ('a', 'h', 587, 'starttls', 'password', 'auth-failed', 21, 1, 1),
		        ('b', 'h', 587, 'starttls', 'password', 'ok', 22, 1, 1),
		        ('c', 'h', 587, 'starttls', 'password', 'unreachable', 23, 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	apply(128, 129)
	var got string
	if err := db.QueryRowContext(ctx, `
		SELECT (SELECT group_concat(refused_since_us, ',') FROM
		          (SELECT refused_since_us FROM calendar_grants ORDER BY principal_id))
		    || ';' || (SELECT group_concat(refused_since_us, ',') FROM
		          (SELECT refused_since_us FROM identity_submission ORDER BY identity_id))`).Scan(&got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if want := "0,12,13,14;21,0,0"; got != want {
		t.Fatalf("refused_since_us = %q, want %q", got, want)
	}
}
