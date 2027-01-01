package gimport_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/gimport"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storesqlite"
)

type tokens struct{ refused *int }

func (tokens) AccessToken(context.Context, store.PrincipalID, string) (string, error) {
	return "at", nil
}

func (t tokens) MarkNeedsConsent(context.Context, store.PrincipalID, string) error {
	if t.refused != nil {
		*t.refused++
	}
	return nil
}

// scripted answers ListCalendars with the next error of errs, then succeeds.
type scripted struct {
	mu    sync.Mutex
	errs  []error
	list  []plugin.CalendarInfo
	calls chan struct{}
}

func (s *scripted) ListCalendars(context.Context, plugin.CalendarListCalendarsParams) ([]plugin.CalendarInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls <- struct{}{}
	if len(s.errs) > 0 {
		err := s.errs[0]
		s.errs = s.errs[1:]
		return nil, err
	}
	return s.list, nil
}

func (s *scripted) ListChanges(context.Context, plugin.CalendarListChangesParams) (plugin.CalendarListChangesResult, error) {
	return plugin.CalendarListChangesResult{}, nil
}

// TestSupervisor_BacksOffOnTransientFailures runs the supervisor on a fake
// clock: the pause doubles with each transient failure and returns to the poll
// interval after a success.
func TestSupervisor_BacksOffOnTransientFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, clk, _ := newGrant(t, ctx)
	transient := &plugin.CalendarError{Kind: plugin.CalendarKindTransient, Message: "rate limit"}
	cal := &scripted{errs: []error{transient, transient}, calls: make(chan struct{}, 16)}
	sup := gimport.New(gimport.Options{
		Store: st, Tokens: tokens{}, Calendar: cal, Clock: clk,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		PollInterval: time.Minute, ReconcileInterval: time.Hour,
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = sup.Run(ctx)
	}()
	defer func() { cancel(); <-done }()

	called := func(what string) {
		t.Helper()
		select {
		case <-cal.calls:
		case <-time.After(10 * time.Second):
			t.Fatalf("no call: %s", what)
		}
	}
	// waiting blocks until the reconcile and the worker waits are registered.
	waiting := func() {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for clk.NumWaiters() < 2 {
			if time.Now().After(deadline) {
				t.Fatalf("waiters = %d", clk.NumWaiters())
			}
			time.Sleep(time.Millisecond)
		}
	}
	quiet := func() {
		t.Helper()
		select {
		case <-cal.calls:
			t.Fatalf("call before the pause ended")
		case <-time.After(50 * time.Millisecond):
		}
	}
	called("first cycle")
	for _, pause := range []time.Duration{2 * time.Minute, 4 * time.Minute, time.Minute} {
		waiting()
		clk.Advance(pause - time.Second)
		quiet()
		clk.Advance(time.Second)
		called("after " + pause.String())
	}
}

// newGrant opens a store holding one principal with an active Google grant.
func newGrant(t *testing.T, ctx context.Context) (store.Store, *clock.FakeClock, store.PrincipalID) {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	st, err := storesqlite.Open(ctx, t.TempDir()+"/db.sqlite", nil, clk)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	p, err := st.Meta().InsertPrincipal(ctx, store.Principal{Kind: store.PrincipalKindUser, CanonicalEmail: "a@example.test"})
	if err != nil {
		t.Fatalf("InsertPrincipal: %v", err)
	}
	if err := st.Meta().UpsertCalendarGrant(ctx, store.CalendarGrant{
		PrincipalID: p.ID, Provider: store.CalendarProviderGoogle,
		Status: store.CalendarGrantStatusActive, RefreshTokenSealed: []byte("x"),
	}); err != nil {
		t.Fatalf("UpsertCalendarGrant: %v", err)
	}
	return st, clk, p.ID
}

// TestSyncOnce_RefusalBeforeFirstImport: a refused calendar list marks the
// grant needs-consent although no imported calendar exists yet.
func TestSyncOnce_RefusalBeforeFirstImport(t *testing.T) {
	ctx := context.Background()
	st, clk, pid := newGrant(t, ctx)
	refused := 0
	cal := &scripted{
		errs:  []error{&plugin.CalendarError{Kind: plugin.CalendarKindUnauthorized, Message: "401"}},
		calls: make(chan struct{}, 1),
	}
	sup := gimport.New(gimport.Options{
		Store: st, Tokens: tokens{refused: &refused}, Calendar: cal, Clock: clk,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err := sup.SyncOnce(ctx, pid); !errors.Is(err, plugin.ErrCalendarUnauthorized) {
		t.Fatalf("SyncOnce = %v", err)
	}
	if refused != 1 {
		t.Fatalf("MarkNeedsConsent calls = %d", refused)
	}
}
