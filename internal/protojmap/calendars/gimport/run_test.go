package gimport_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/gimport"
	"github.com/hanshuebner/herold/internal/store"
)

// needsConsentTokens records a refusal on the stored grant, as the grant
// service does.
type needsConsentTokens struct {
	tokens
	st store.Store
}

func (n needsConsentTokens) MarkNeedsConsent(ctx context.Context, pid store.PrincipalID, provider string) error {
	g, err := n.st.Meta().GetCalendarGrant(ctx, pid, provider)
	if err != nil {
		return err
	}
	g.Status = store.CalendarGrantStatusNeedsConsent
	return n.st.Meta().UpsertCalendarGrant(ctx, g)
}

// running is a Supervisor running on a fake clock with a scripted calendar.
type running struct {
	t   *testing.T
	clk *clock.FakeClock
	cal *scripted
}

func run(t *testing.T, st store.Store, clk *clock.FakeClock, tok needsConsentTokens, opts gimport.Options, errs ...error) running {
	t.Helper()
	cal := &scripted{errs: errs, calls: make(chan struct{}, 64)}
	opts.Store, opts.Tokens, opts.Calendar, opts.Clock = st, tok, cal, clk
	opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = gimport.New(opts).Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	return running{t: t, clk: clk, cal: cal}
}

func (r running) called(what string) {
	r.t.Helper()
	select {
	case <-r.cal.calls:
	case <-time.After(10 * time.Second):
		r.t.Fatalf("no call: %s", what)
	}
}

func (r running) quiet(what string) {
	r.t.Helper()
	select {
	case <-r.cal.calls:
		r.t.Fatalf("unexpected call: %s", what)
	case <-time.After(50 * time.Millisecond):
	}
}

// waiting blocks until n waits are registered on the fake clock.
func (r running) waiting(n int) {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for r.clk.NumWaiters() < n {
		if time.Now().After(deadline) {
			r.t.Fatalf("waiters = %d, want %d", r.clk.NumWaiters(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestSupervisor_StopsOnUnauthorized: a refused grant ends its worker, and no
// further cycle runs.
func TestSupervisor_StopsOnUnauthorized(t *testing.T) {
	st, clk, pid := newGrant(t, context.Background())
	r := run(t, st, clk, needsConsentTokens{st: st},
		gimport.Options{PollInterval: time.Minute, ReconcileInterval: time.Hour},
		&plugin.CalendarError{Kind: plugin.CalendarKindUnauthorized, Message: "401"})
	r.called("first cycle")
	r.waiting(1) // the reconcile wait alone: the worker has returned
	for range 3 {
		clk.Advance(time.Hour)
		r.quiet("after the refusal")
		r.waiting(1)
	}
	g, err := st.Meta().GetCalendarGrant(context.Background(), pid, store.CalendarProviderGoogle)
	if err != nil || g.Status != store.CalendarGrantStatusNeedsConsent {
		t.Fatalf("grant = %+v err=%v", g, err)
	}
}

// TestSupervisor_StopsWorkerOfGoneGrant: disconnecting a grant cancels its
// worker at the next reconcile.
func TestSupervisor_StopsWorkerOfGoneGrant(t *testing.T) {
	ctx := context.Background()
	st, clk, pid := newGrant(t, ctx)
	r := run(t, st, clk, needsConsentTokens{st: st},
		gimport.Options{PollInterval: time.Hour, ReconcileInterval: time.Minute})
	r.called("first cycle")
	r.waiting(2)
	if err := st.Meta().DeleteCalendarGrant(ctx, pid, store.CalendarProviderGoogle); err != nil {
		t.Fatalf("DeleteCalendarGrant: %v", err)
	}
	clk.Advance(time.Minute)
	// The reconcile wait is registered again once the worker is gone.
	r.waiting(2)
	clk.Advance(2 * time.Hour)
	r.quiet("after the grant was deleted")
}

// TestSupervisor_BackoffCap: the pause after consecutive failures stops
// growing at MaxBackoff.
func TestSupervisor_BackoffCap(t *testing.T) {
	st, clk, _ := newGrant(t, context.Background())
	transient := &plugin.CalendarError{Kind: plugin.CalendarKindTransient, Message: "rate limit"}
	r := run(t, st, clk, needsConsentTokens{st: st},
		gimport.Options{PollInterval: time.Minute, ReconcileInterval: 24 * time.Hour, MaxBackoff: 3 * time.Minute},
		transient, transient, transient, transient)
	r.called("first cycle")
	for _, pause := range []time.Duration{2 * time.Minute, 3 * time.Minute, 3 * time.Minute, 3 * time.Minute} {
		r.waiting(2)
		clk.Advance(pause - time.Second)
		r.quiet("before " + pause.String())
		clk.Advance(time.Second)
		r.called("after " + pause.String())
	}
}

// notReady is the failure of a call to a plugin that is still starting.
var notReady = &plugin.CalendarError{Kind: plugin.CalendarKindTransient, Message: "plugin starting", NotReady: true}

// pauses expects the next cycle after each of the given pauses and not before.
func (r running) pauses(pauses ...time.Duration) {
	r.t.Helper()
	for _, pause := range pauses {
		r.waiting(2)
		r.clk.Advance(pause - time.Millisecond)
		r.quiet("before " + pause.String())
		r.clk.Advance(time.Millisecond)
		r.called("after " + pause.String())
	}
}

// TestSupervisor_PluginHealthyAfterFirstCycle: a cycle that meets a plugin
// still starting is repeated after a second, and the import then runs at the
// poll interval (issue #600).
func TestSupervisor_PluginHealthyAfterFirstCycle(t *testing.T) {
	st, clk, pid := newGrant(t, context.Background())
	r := run(t, st, clk, needsConsentTokens{st: st},
		gimport.Options{PollInterval: time.Minute, ReconcileInterval: 24 * time.Hour},
		notReady)
	r.called("first cycle")
	r.pauses(time.Second)
	r.waiting(2)
	g, err := st.Meta().GetCalendarGrant(context.Background(), pid, store.CalendarProviderGoogle)
	if err != nil || g.LastError != "" {
		t.Fatalf("grant = %+v err=%v", g, err)
	}
	r.pauses(time.Minute)
}

// TestSupervisor_PluginNotReady: the pause of a plugin that stays unready
// doubles up to the poll interval, and the waits leave the backoff of provider
// failures where it is.
func TestSupervisor_PluginNotReady(t *testing.T) {
	st, clk, _ := newGrant(t, context.Background())
	transient := &plugin.CalendarError{Kind: plugin.CalendarKindTransient, Message: "rate limit"}
	r := run(t, st, clk, needsConsentTokens{st: st},
		gimport.Options{PollInterval: time.Minute, ReconcileInterval: 24 * time.Hour},
		notReady, notReady, notReady, notReady, notReady, notReady, notReady, notReady,
		transient, notReady, transient)
	r.called("first cycle")
	s := time.Second
	r.pauses(s, 2*s, 4*s, 8*s, 16*s, 32*s, 60*s, 60*s,
		2*time.Minute, s, 4*time.Minute, time.Minute)
}
