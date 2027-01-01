package emailsubmission

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/store"
)

// partly is a redelivery that one recipient accepts and one refuses.
var partly = &extsubmit.Outcome{State: extsubmit.OutcomeOK, Recipients: []extsubmit.RecipientOutcome{
	{Rcpt: "bob@remote.test", Accepted: true, Reply: "250 ok"},
	{Rcpt: "carol@remote.test", Category: extsubmit.OutcomePermanent, Reply: "550 5.1.1 unknown"},
}}

func parkTwo(t *testing.T, st store.Store) *abandonFixture {
	t.Helper()
	return submit(t, st, nil, map[string]any{"envelope": map[string]any{
		"mailFrom": map[string]any{"email": "alice@example.test"},
		"rcptTo": []any{
			map[string]any{"email": "bob@remote.test"},
			map[string]any{"email": "carol@remote.test"},
		},
	}})
}

// passes runs the retry loop n times, five minutes apart.
func (f *abandonFixture) passes(n int) {
	for range n {
		f.tick(5 * time.Minute)
	}
}

// ended checks that nothing is parked or due any more and that further polls
// and passes stay silent.
func (f *abandonFixture) ended(t *testing.T, logs *bytes.Buffer) {
	t.Helper()
	if got := f.parked(t); got != 0 {
		t.Errorf("parked rows = %d, want 0", got)
	}
	due, err := f.st.Meta().ListDueExternalRelays(context.Background(), f.clk.Now())
	if err != nil || len(due) != 0 {
		t.Errorf("due rows = %d (%v), want 0", len(due), err)
	}
	f.logs.Reset()
	logs.Reset()
	for range 3 {
		f.later(context.Background(), t)
	}
	if f.logs.Len()+logs.Len() != 0 {
		t.Errorf("still logging: %s%s", f.logs, logs)
	}
}

// captureLog redirects the default logger, which the relay paths use.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return buf
}

func (f *abandonFixture) dropInbox(t *testing.T) {
	t.Helper()
	if err := f.st.Meta().DeleteMailbox(context.Background(), f.inbox.ID); err != nil {
		t.Fatalf("DeleteMailbox: %v", err)
	}
}

func testInvariants(t *testing.T, open func(*testing.T) store.Store) {
	ctx := context.Background()
	refused := &extsubmit.Outcome{State: extsubmit.OutcomePermanent, Diagnostic: "550 5.7.1 refused"}
	accepted := &extsubmit.Outcome{State: extsubmit.OutcomeOK}

	// One refused sign-in and one attempt with an outcome: two Submit calls.
	sentOnce := func(t *testing.T, f *abandonFixture) {
		t.Helper()
		if f.sub.calls != 2 {
			t.Errorf("submit calls = %d, want 2", f.sub.calls)
		}
	}

	t.Run("A partly accepted, notice insert fails", func(t *testing.T) {
		f := parkTwo(t, open(t))
		f.sub.outcome = partly
		f.meta.failInserts = 5
		f.passes(10)
		sentOnce(t, f)
		if got := f.inboxCount(t); got != 1 {
			t.Errorf("notices = %d, want 1", got)
		}
	})

	t.Run("A partly accepted, no inbox", func(t *testing.T) {
		f := parkTwo(t, open(t))
		f.sub.outcome = partly
		f.dropInbox(t)
		f.passes(900)
		sentOnce(t, f)
	})

	for name, outcome := range map[string]*extsubmit.Outcome{"refused": refused, "accepted": accepted} {
		t.Run("A "+name+", row update fails after the attempt", func(t *testing.T) {
			f := park(t, open(t), nil)
			f.sub.outcome = outcome
			f.sub.after = func() { f.meta.failUpdates = 3 }
			f.passes(8)
			sentOnce(t, f)
			if got := f.parked(t); got != 0 {
				t.Errorf("parked rows = %d, want 0", got)
			}
		})
	}

	t.Run("A restart before the result is stored", func(t *testing.T) {
		f := park(t, open(t), nil)
		f.sub.outcome = accepted
		f.sub.after = func() { f.meta.failUpdates = 1000 }
		f.passes(1)
		// A new process: same store, no memory of the attempt.
		f.meta.failUpdates = 0
		f.retryer = &extsubmit.Retryer{
			Meta: f.meta, Blobs: f.retryer.Blobs, Submit: f.sub, Now: f.clk.Now,
			Logger: f.retryer.Logger, Notify: f.retryer.Notify,
		}
		f.passes(5)
		sentOnce(t, f)
		if got := f.parked(t); got != 0 {
			t.Errorf("parked rows = %d, want 0", got)
		}
	})

	t.Run("B parked, no inbox", func(t *testing.T) {
		logs := captureLog(t)
		f := park(t, open(t), nil)
		if err := f.st.Meta().DeleteIdentitySubmission(ctx, abandonIdentityID); err != nil {
			t.Fatalf("DeleteIdentitySubmission: %v", err)
		}
		f.dropInbox(t)
		f.passes(3)
		f.tick(73 * time.Hour)
		if n := strings.Count(f.logs.String(), "notification dropped"); n != 1 {
			t.Errorf("end logged %d times, want 1: %s", n, f.logs)
		}
		f.ended(t, logs)
	})

	t.Run("B parked, config lookup keeps failing", func(t *testing.T) {
		logs := captureLog(t)
		f := park(t, open(t), nil)
		f.meta.cfgErr = errLocked
		f.tick(73 * time.Hour)
		f.ended(t, logs)
	})

	// window prepares a submission whose send window has closed, polls it
	// every second, and then lets 200 hours pass.
	window := func(t *testing.T, prepare func(*abandonFixture)) {
		t.Helper()
		logs := captureLog(t)
		f := scheduled(t, open(t))
		prepare(f)
		for range 300 {
			f.dispatch(ctx, t)
			f.clk.Advance(time.Second)
		}
		if n := strings.Count(logs.String(), "\n"); n > 20 {
			t.Errorf("%d log lines in 300 polls", n)
		}
		f.clk.Advance(200 * time.Hour)
		f.dispatch(ctx, t)
		f.retryer.RetryHeld(ctx)
		row, err := f.st.Meta().ListDueExternalRelays(ctx, f.clk.Now())
		if err != nil || len(row) != 0 {
			t.Errorf("due rows = %d (%v), want 0", len(row), err)
		}
		f.ended(t, logs)
		if f.sub.calls != 0 {
			t.Errorf("submit calls = %d, want 0", f.sub.calls)
		}
	}

	t.Run("B send window, no inbox", func(t *testing.T) {
		window(t, func(f *abandonFixture) {
			if err := f.st.Meta().DeleteIdentitySubmission(ctx, abandonIdentityID); err != nil {
				t.Fatalf("DeleteIdentitySubmission: %v", err)
			}
			f.dropInbox(t)
		})
	})

	t.Run("B send window, config lookup keeps failing", func(t *testing.T) {
		window(t, func(f *abandonFixture) { f.meta.cfgErr = errLocked })
	})

	for name, inject := range map[string]func(*abandonFixture){
		"message read": func(f *abandonFixture) { f.meta.failReads = 1 },
		"blob read": func(f *abandonFixture) {
			f.h.store = flakyBlobStore{f.h.store, &flakyBlobs{Blobs: f.st.Blobs(), fail: 1}}
		},
	} {
		t.Run("send window, temporary "+name+" error", func(t *testing.T) {
			f := scheduled(t, open(t))
			inject(f)
			f.later(ctx, t)
			f.later(ctx, t)
			if f.sub.calls != 1 {
				t.Errorf("submit calls = %d, want 1", f.sub.calls)
			}
		})
	}

	// removed is a due submission whose configuration is gone.
	removed := func(t *testing.T) (*abandonFixture, store.IdentitySubmission) {
		t.Helper()
		f := scheduled(t, open(t))
		cfg, err := f.st.Meta().GetIdentitySubmission(ctx, abandonIdentityID)
		if err != nil {
			t.Fatalf("GetIdentitySubmission: %v", err)
		}
		if err := f.st.Meta().DeleteIdentitySubmission(ctx, abandonIdentityID); err != nil {
			t.Fatalf("DeleteIdentitySubmission: %v", err)
		}
		return f, cfg
	}

	t.Run("send window, cancel while failing", func(t *testing.T) {
		f, _ := removed(t)
		due, err := f.st.Meta().ListDueExternalRelays(ctx, f.clk.Now())
		if err != nil || len(due) != 1 {
			t.Fatalf("due rows = %d (%v), want 1", len(due), err)
		}
		var canceled bool
		f.meta.beforeNotice = func() {
			canceled, err = f.st.Meta().CancelExternalRelay(ctx, due[0].ID)
			if err != nil {
				t.Errorf("CancelExternalRelay: %v", err)
			}
		}
		f.later(ctx, t)
		row, err := f.st.Meta().GetEmailSubmission(ctx, due[0].ID)
		if err != nil {
			t.Fatalf("GetEmailSubmission: %v", err)
		}
		if canceled && (row.UndoStatus != "canceled" || f.inboxCount(t) != 0) {
			t.Errorf("successful cancel: undoStatus = %s, notices = %d", row.UndoStatus, f.inboxCount(t))
		}
	})

	t.Run("A send window, release fails after the failure", func(t *testing.T) {
		f, cfg := removed(t)
		f.meta.failClaims, f.meta.failConcludes = 1, 1
		f.dispatch(ctx, t)
		if err := f.st.Meta().UpsertIdentitySubmission(ctx, cfg); err != nil {
			t.Fatalf("UpsertIdentitySubmission: %v", err)
		}
		f.later(ctx, t)
		f.later(ctx, t)
		if got := f.inboxCount(t); got > 0 && f.sub.calls > 0 {
			t.Errorf("notices = %d and submit calls = %d: reported as failed and sent", got, f.sub.calls)
		}
	})

	t.Run("callback while the loop is sending", func(t *testing.T) {
		f := park(t, open(t), nil)
		cfg, err := f.st.Meta().GetIdentitySubmission(ctx, abandonIdentityID)
		if err != nil {
			t.Fatalf("GetIdentitySubmission: %v", err)
		}
		sending, release, loop := make(chan struct{}), make(chan struct{}), make(chan struct{})
		f.sub.outcome = accepted
		f.sub.after = func() { close(sending); <-release }
		go func() { defer close(loop); f.tick(5 * time.Minute) }()
		<-sending
		callback := make(chan struct{})
		go func() { defer close(callback); f.retryer.RetryForIdentity(ctx, abandonIdentityID, cfg) }()
		select {
		case <-callback:
		case <-time.After(5 * time.Second):
			t.Errorf("callback blocks behind the loop")
		}
		close(release)
		<-loop
		<-callback
		sentOnce(t, f)
	})
}

// flakyBlobs fails that many Get calls.
type flakyBlobs struct {
	store.Blobs
	fail int
}

func (b *flakyBlobs) Get(ctx context.Context, hash string) (store.BlobReader, error) {
	if b.fail > 0 {
		b.fail--
		return nil, errLocked
	}
	return b.Blobs.Get(ctx, hash)
}

type flakyBlobStore struct {
	store.Store
	blobs store.Blobs
}

func (s flakyBlobStore) Blobs() store.Blobs { return s.blobs }

func TestEmailSubmission_External_Invariants_SQLite(t *testing.T) {
	testInvariants(t, openSQLiteStore)
}

func TestEmailSubmission_External_Invariants_Postgres(t *testing.T) {
	testInvariants(t, openPostgresStore)
}
