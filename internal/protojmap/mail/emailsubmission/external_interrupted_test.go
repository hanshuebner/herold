package emailsubmission

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
)

// restart replaces the retry loop with that of a new process: same store, no
// memory of earlier attempts.
func (f *abandonFixture) restart() {
	f.retryer = &extsubmit.Retryer{
		Meta: f.meta, Blobs: f.retryer.Blobs, Submit: f.sub, Now: f.clk.Now,
		Logger: f.retryer.Logger, Notify: f.retryer.Notify,
	}
}

func (f *abandonFixture) wire(t *testing.T) string {
	t.Helper()
	args, _ := json.Marshal(map[string]any{"accountId": protojmap.AccountIDForPrincipal(f.p.ID)})
	resp, mErr := getHandler{h: f.h}.executeAs(f.p, args)
	if mErr != nil {
		t.Fatalf("EmailSubmission/get: %v", mErr)
	}
	js, _ := json.Marshal(resp)
	return string(js)
}

// endedUncertain checks what follows an interrupted first attempt.
func (f *abandonFixture) endedUncertain(t *testing.T, calls int) {
	t.Helper()
	ctx := context.Background()
	f.clk.Advance(200 * time.Hour)
	for range 3 {
		f.later(ctx, t)
	}
	js := f.wire(t)
	for _, want := range []string{`"undoStatus":"final"`, `"delivered":"no"`, "may have been delivered"} {
		if !strings.Contains(js, want) {
			t.Errorf("EmailSubmission/get lacks %s: %s", want, js)
		}
	}
	if got := f.inboxCount(t); got != 1 {
		t.Errorf("notices = %d, want 1", got)
	}
	if f.sub.calls != calls {
		t.Errorf("submit calls = %d, want %d", f.sub.calls, calls)
	}
}

func testInterrupted(t *testing.T, open func(*testing.T) store.Store) {
	ctx := context.Background()

	// The attempt's goroutine ends inside Submit, as a stopping process does.
	t.Run("immediate send", func(t *testing.T) {
		f := submit(t, open(t), func(*abandonFixture) { runtime.Goexit() }, nil)
		f.restart()
		f.endedUncertain(t, 1)
	})

	t.Run("end of the send window", func(t *testing.T) {
		f := scheduled(t, open(t))
		f.sub.after = runtime.Goexit
		f.dispatch(ctx, t)
		f.restart()
		f.endedUncertain(t, 1)
	})

	// A row as earlier versions left it: pending, no mark.
	t.Run("unmarked row of an earlier version", func(t *testing.T) {
		f := scheduled(t, open(t))
		due, err := f.st.Meta().ListDueExternalRelays(ctx, f.clk.Now())
		if err != nil || len(due) != 1 {
			t.Fatalf("due rows = %d (%v), want 1", len(due), err)
		}
		if ok, err := f.st.Meta().ClaimExternalRelay(ctx, due[0].ID); err != nil || !ok {
			t.Fatalf("ClaimExternalRelay: %v %v", ok, err)
		}
		f.restart()
		f.endedUncertain(t, 0)
	})
}

// testRunningAttempts covers what must leave a running attempt alone, and the
// wait for it at shutdown.
func testRunningAttempts(t *testing.T, open func(*testing.T) store.Store) {
	ctx := context.Background()
	accepted := &extsubmit.Outcome{State: extsubmit.OutcomeOK}

	// delivered checks a submission that ran to its end.
	delivered := func(t *testing.T, f *abandonFixture) {
		t.Helper()
		if js := f.wire(t); !strings.Contains(js, `"delivered":"yes"`) {
			t.Errorf("not delivered: %s", js)
		}
		if got := f.inboxCount(t); got != 0 {
			t.Errorf("notices = %d, want 0", got)
		}
	}

	t.Run("retry loop during the first attempt", func(t *testing.T) {
		f := scheduled(t, open(t))
		f.sub.after = func() {
			f.clk.Advance(200 * time.Hour)
			f.retryer.RetryHeld(ctx)
			if js := f.wire(t); !strings.Contains(js, `"smtpReply":"queued"`) {
				t.Errorf("running attempt rendered as: %s", js)
			}
		}
		f.dispatch(ctx, t)
		delivered(t, f)
	})

	t.Run("result refused by the store", func(t *testing.T) {
		f := scheduled(t, open(t))
		f.sub.outcome = accepted
		f.sub.after = func() { f.meta.failUpdates = 1 }
		f.dispatch(ctx, t)
		f.later(ctx, t)
		delivered(t, f)
		if f.sub.calls != 1 {
			t.Errorf("submit calls = %d, want 1", f.sub.calls)
		}
	})

	// sending starts an attempt that stays inside Submit until release is
	// closed or its context ends.
	sending := func(t *testing.T) (f *abandonFixture, release chan struct{}) {
		t.Helper()
		f = scheduled(t, open(t))
		started := make(chan struct{})
		release = make(chan struct{})
		f.h.externalSubmit = submitFunc(func(attempt context.Context) extsubmit.Outcome {
			close(started)
			select {
			case <-release:
				return *accepted
			case <-attempt.Done():
				return extsubmit.Outcome{State: extsubmit.OutcomePermanent, Uncertain: true,
					Diagnostic: extsubmit.UncertainDiagnostic}
			}
		})
		if _, err := f.h.DispatchDueExternalRelays(ctx, f.clk.Now()); err != nil {
			t.Fatalf("DispatchDueExternalRelays: %v", err)
		}
		<-started
		return f, release
	}

	t.Run("shutdown waits", func(t *testing.T) {
		f, release := sending(t)
		stopped := make(chan error, 1)
		go func() { stopped <- f.h.attempts.Shutdown(ctx) }()
		select {
		case err := <-stopped:
			t.Fatalf("Shutdown returned during the attempt: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
		close(release)
		if err := <-stopped; err != nil {
			t.Errorf("Shutdown: %v", err)
		}
		delivered(t, f)
	})

	t.Run("shutdown runs out of time", func(t *testing.T) {
		f, _ := sending(t)
		expired, cancel := context.WithCancel(ctx)
		cancel()
		if err := f.h.attempts.Shutdown(expired); err == nil {
			t.Errorf("Shutdown reports no cancelled attempt")
		}
		js := f.wire(t)
		if !strings.Contains(js, `"undoStatus":"final"`) || !strings.Contains(js, "may have been delivered") {
			t.Errorf("result not stored: %s", js)
		}
		if got := f.inboxCount(t); got != 1 {
			t.Errorf("notices = %d, want 1", got)
		}
	})

	// A message due while the server stops is sent by the next process.
	t.Run("due during shutdown", func(t *testing.T) {
		f := scheduled(t, open(t))
		if err := f.h.attempts.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		f.dispatch(ctx, t)
		due, err := f.st.Meta().ListDueExternalRelays(ctx, f.clk.Now())
		if err != nil || len(due) != 1 || f.sub.calls != 0 {
			t.Errorf("due rows = %d (%v), submit calls = %d", len(due), err, f.sub.calls)
		}
	})
}

// submitFunc is an ExternalSubmitter made from a function.
type submitFunc func(context.Context) extsubmit.Outcome

func (s submitFunc) Submit(ctx context.Context, _ store.IdentitySubmission, _ extsubmit.Envelope) extsubmit.Outcome {
	return s(ctx)
}

func TestEmailSubmission_External_RunningAttempts_SQLite(t *testing.T) {
	testRunningAttempts(t, openSQLiteStore)
}

func TestEmailSubmission_External_RunningAttempts_Postgres(t *testing.T) {
	testRunningAttempts(t, openPostgresStore)
}

func TestEmailSubmission_External_Interrupted_SQLite(t *testing.T) {
	testInterrupted(t, openSQLiteStore)
}

func TestEmailSubmission_External_Interrupted_Postgres(t *testing.T) {
	testInterrupted(t, openPostgresStore)
}
