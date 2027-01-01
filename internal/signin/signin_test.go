package signin_test

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/signin"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storesqlite"
)

// A change written by another process (the offline CLI) has no in-memory
// report; the hold sees it in the account row.
func TestHoldSeesAnotherWriter(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	path := filepath.Join(t.TempDir(), "db.sqlite")
	open := func() store.Store {
		s, err := storesqlite.Open(ctx, path, slog.New(slog.NewTextHandler(io.Discard, nil)), clk)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	server, cli := open(), open()
	p, err := server.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: "a@signin.test", PasswordHash: "one",
	})
	if err != nil {
		t.Fatalf("InsertPrincipal: %v", err)
	}
	hold := signin.New(ctx, server.Meta(), clk, p.ID, signin.Mark(server.Meta()), nil)
	defer hold.Release()

	p.PasswordHash = "two"
	if err := cli.Meta().UpdatePrincipal(ctx, p); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}
	clk.Advance(time.Minute)
	if hold.Valid(ctx) {
		t.Fatal("the hold outlives a password written by another process")
	}
}
