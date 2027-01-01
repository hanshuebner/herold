package emailsubmission

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/protojmap/mail/identity"
	"github.com/hanshuebner/herold/internal/store"
)

const removedDiag = "configuration of this identity was removed"

func testRefusedRedelivery(t *testing.T, open func(*testing.T) store.Store) {
	refused := &extsubmit.Outcome{State: extsubmit.OutcomePermanent, Diagnostic: "550 5.7.1 refused"}

	t.Run("refused", func(t *testing.T) {
		f := park(t, open(t), nil)
		f.sub.outcome = refused
		before := f.submissionState(t)
		f.tick(5 * time.Minute)
		f.tick(5 * time.Minute)
		f.assertFailed(t, before, "550 5.7.1 refused")
	})

	t.Run("row update fails twice", func(t *testing.T) {
		f := park(t, open(t), nil)
		f.sub.outcome = refused
		before := f.submissionState(t)
		f.meta.failUpdates = 2
		for range 3 {
			f.tick(5 * time.Minute)
		}
		f.assertFailed(t, before, "550 5.7.1 refused")
	})

	t.Run("notification insert fails", func(t *testing.T) {
		f := park(t, open(t), nil)
		f.sub.outcome = refused
		before := f.submissionState(t)
		f.meta.failInserts = 1
		f.tick(5 * time.Minute)
		f.tick(5 * time.Minute)
		f.assertFailed(t, before, "550 5.7.1 refused")
	})

	t.Run("one recipient refused", func(t *testing.T) {
		f := submit(t, open(t), nil, map[string]any{"envelope": map[string]any{
			"mailFrom": map[string]any{"email": "alice@example.test"},
			"rcptTo": []any{
				map[string]any{"email": "bob@remote.test"},
				map[string]any{"email": "carol@remote.test"},
			},
		}})
		f.sub.outcome = &extsubmit.Outcome{State: extsubmit.OutcomeOK, Recipients: []extsubmit.RecipientOutcome{
			{Rcpt: "bob@remote.test", Accepted: true, Reply: "250 ok"},
			{Rcpt: "carol@remote.test", Category: extsubmit.OutcomePermanent, Reply: "550 5.1.1 unknown"},
		}}
		before := f.submissionState(t)
		f.tick(5 * time.Minute)
		f.assertFailed(t, before, "550 5.1.1 unknown")
		args, _ := json.Marshal(map[string]any{"accountId": protojmap.AccountIDForPrincipal(f.p.ID)})
		resp, mErr := getHandler{h: f.h}.executeAs(f.p, args)
		if mErr != nil {
			t.Fatalf("EmailSubmission/get: %v", mErr)
		}
		js, _ := json.Marshal(resp)
		if !strings.Contains(string(js), `"delivered":"yes"`) {
			t.Errorf("accepted recipient is not delivered: %s", js)
		}
	})
}

// scheduled creates a submission held for the send window, relayed through the
// production identity router.
func scheduled(t *testing.T, st store.Store) *abandonFixture {
	t.Helper()
	sendAt := time.Date(2026, 1, 1, 0, 0, 10, 0, time.UTC)
	f := submit(t, st, nil, map[string]any{"sendAt": sendAt.Format(time.RFC3339)})
	if f.sub.calls != 0 {
		t.Fatalf("submit calls = %d before the window closed", f.sub.calls)
	}
	faulty := faultStore{f.st, f.meta}
	f.h.store = faulty
	f.h.externalRouter = identity.NewStoreWith(faulty, f.clk)
	f.sub.outcome = &extsubmit.Outcome{State: extsubmit.OutcomeOK}
	f.clk.Advance(time.Minute)
	return f
}

func (f *abandonFixture) dispatch(ctx context.Context, t *testing.T) {
	t.Helper()
	if _, err := f.h.DispatchDueExternalRelays(ctx, f.clk.Now()); err != nil && ctx.Err() == nil {
		t.Fatalf("DispatchDueExternalRelays: %v", err)
	}
	f.h.Wait()
}

// later lets a minute pass and runs the scheduler and the retry loop.
func (f *abandonFixture) later(ctx context.Context, t *testing.T) {
	t.Helper()
	f.clk.Advance(time.Minute)
	f.dispatch(ctx, t)
	f.retryer.RetryHeld(ctx)
}

func testSendWindow(t *testing.T, open func(*testing.T) store.Store) {
	ctx := context.Background()

	removed := func(t *testing.T) *abandonFixture {
		t.Helper()
		f := scheduled(t, open(t))
		if err := f.st.Meta().DeleteIdentitySubmission(ctx, abandonIdentityID); err != nil {
			t.Fatalf("DeleteIdentitySubmission: %v", err)
		}
		return f
	}
	// assertAbandoned dispatches until the row is done and checks the result.
	assertAbandoned := func(t *testing.T, f *abandonFixture, before int64) {
		t.Helper()
		f.later(ctx, t)
		f.later(ctx, t)
		f.assertFailed(t, before, removedDiag)
		if f.sub.calls != 0 {
			t.Errorf("submit calls = %d, want 0", f.sub.calls)
		}
		due, err := f.st.Meta().ListDueExternalRelays(ctx, f.clk.Now())
		if err != nil || len(due) != 0 {
			t.Errorf("due rows = %d (%v), want 0", len(due), err)
		}
	}

	for name, inject := range map[string]func(*faultMeta){
		"config removed":             func(*faultMeta) {},
		"notification insert fails":  func(m *faultMeta) { m.failInserts = 1 },
		"row update fails twice":     func(m *faultMeta) { m.failUpdates = 2 },
		"releasing the window fails": func(m *faultMeta) { m.failConcludes = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			f := removed(t)
			before := f.submissionState(t)
			inject(f.meta)
			f.dispatch(ctx, t)
			f.dispatch(ctx, t)
			assertAbandoned(t, f, before)
		})
	}

	t.Run("shutdown after the notification", func(t *testing.T) {
		f := removed(t)
		before := f.submissionState(t)
		stopping, stop := context.WithCancel(ctx)
		f.meta.afterInsert = stop
		f.dispatch(stopping, t)
		assertAbandoned(t, f, before)
	})

	t.Run("identity deleted", func(t *testing.T) {
		f := scheduled(t, open(t))
		if err := f.st.Meta().DeleteJMAPIdentity(ctx, abandonIdentityID); err != nil {
			t.Fatalf("DeleteJMAPIdentity: %v", err)
		}
		assertAbandoned(t, f, f.submissionState(t))
	})

	for name, inject := range map[string]func(*faultMeta, error){
		"transient config error":   func(m *faultMeta, err error) { m.cfgErr = err },
		"transient identity error": func(m *faultMeta, err error) { m.identityErr = err },
	} {
		t.Run(name, func(t *testing.T) {
			f := scheduled(t, open(t))
			inject(f.meta, errLocked)
			f.dispatch(ctx, t)
			if f.sub.calls != 0 || f.inboxCount(t) != 0 {
				t.Fatalf("calls = %d, inbox = %d, want none", f.sub.calls, f.inboxCount(t))
			}
			inject(f.meta, nil)
			f.clk.Advance(time.Minute)
			f.dispatch(ctx, t)
			if f.sub.calls != 1 {
				t.Errorf("submit calls = %d, want the message relayed once", f.sub.calls)
			}
			if got := f.inboxCount(t); got != 0 {
				t.Errorf("inbox messages = %d, want 0", got)
			}
		})
	}
}

func TestEmailSubmission_External_RefusedRedelivery_SQLite(t *testing.T) {
	testRefusedRedelivery(t, openSQLiteStore)
}

func TestEmailSubmission_External_RefusedRedelivery_Postgres(t *testing.T) {
	testRefusedRedelivery(t, openPostgresStore)
}

func TestEmailSubmission_External_SendWindow_SQLite(t *testing.T) {
	testSendWindow(t, openSQLiteStore)
}

func TestEmailSubmission_External_SendWindow_Postgres(t *testing.T) {
	testSendWindow(t, openPostgresStore)
}
