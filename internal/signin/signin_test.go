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

// A hold taken when the account row could not be read, as after a login
// that used up its deadline, is decided by the next read.
func TestHoldTakenWithoutAccountRow(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	s, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"), slog.New(slog.NewTextHandler(io.Discard, nil)), clk)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	insert := func(email string, flags store.PrincipalFlags) store.Principal {
		p, err := s.Meta().InsertPrincipal(ctx, store.Principal{
			Kind: store.PrincipalKindUser, CanonicalEmail: email, PasswordHash: "one", Flags: flags,
		})
		if err != nil {
			t.Fatalf("InsertPrincipal: %v", err)
		}
		return p
	}
	ended, cancel := context.WithCancel(ctx)
	cancel()
	take := func(pid store.PrincipalID) *signin.Hold {
		h := signin.New(ended, s.Meta(), clk, pid, signin.Mark(s.Meta()), nil)
		t.Cleanup(h.Release)
		return h
	}

	p := insert("a@signin.test", 0)
	h := take(p.ID)
	if !h.Valid(ctx) || !h.ValidNow(ctx) {
		t.Fatal("a failed read ended the sign-in")
	}
	p.PasswordHash = "two"
	if err := s.Meta().UpdatePrincipal(ctx, p); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}
	if h.Valid(ctx) {
		t.Error("the hold outlives a new password")
	}
	if take(insert("b@signin.test", store.PrincipalFlagDisabled).ID).Valid(ctx) {
		t.Error("the hold of a disabled account is valid")
	}
	if take(99999).Valid(ctx) {
		t.Error("the hold of a missing account is valid")
	}
	if take(insert("c@signin.test", 0).ID).ValidNow(ended) {
		t.Error("a flow completes without a read of its account")
	}
}
