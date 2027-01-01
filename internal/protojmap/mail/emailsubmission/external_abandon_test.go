package emailsubmission

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storesqlite"
)

type abandonBlobs struct{ st store.Store }

func (b abandonBlobs) Get(ctx context.Context, hash string) (io.ReadCloser, error) {
	return b.st.Blobs().Get(ctx, hash)
}

// flakyConfigMeta fails the config lookup with an error other than
// store.ErrNotFound while err is set.
type flakyConfigMeta struct {
	store.Metadata
	err error
}

func (m *flakyConfigMeta) GetIdentitySubmission(ctx context.Context, id string) (store.IdentitySubmission, error) {
	if m.err != nil {
		return store.IdentitySubmission{}, m.err
	}
	return m.Metadata.GetIdentitySubmission(ctx, id)
}

// refusingSubmitter refuses the sign-in after running during.
type refusingSubmitter struct{ during func() }

func (s *refusingSubmitter) Submit(_ context.Context, _ store.IdentitySubmission, env extsubmit.Envelope) extsubmit.Outcome {
	_, _ = io.ReadAll(env.Body)
	if s.during != nil {
		s.during()
	}
	return extsubmit.Outcome{State: extsubmit.OutcomeAuthFailed, Diagnostic: "535 refused"}
}

const abandonIdentityID = "4242"

type abandonFixture struct {
	h       *handlerSet
	st      store.Store
	p       store.Principal
	clk     *clock.FakeClock
	inbox   store.Mailbox
	meta    *flakyConfigMeta
	retryer *extsubmit.Retryer
	logs    *bytes.Buffer
}

// park sends one message through EmailSubmission/set to a relay that refuses
// the sign-in, so that the submission is parked. during runs while the relay
// attempt is in flight.
func park(t *testing.T, st store.Store, during func(*abandonFixture)) *abandonFixture {
	t.Helper()
	ctx := context.Background()
	h, p, mid, _, router := newExternalSetupFromStore(t, st, extsubmit.Outcome{})
	f := &abandonFixture{h: h, st: st, p: p, clk: h.clk.(*clock.FakeClock), logs: &bytes.Buffer{}}
	var err error
	f.inbox, err = st.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: p.ID, Name: "INBOX", Attributes: store.MailboxAttrInbox,
	})
	if err != nil {
		t.Fatalf("InsertMailbox: %v", err)
	}
	if err := st.Meta().InsertJMAPIdentity(ctx, store.JMAPIdentity{
		ID: abandonIdentityID, PrincipalID: p.ID, Email: "alice@example.test",
		MayDelete: true, VerifiedAtUs: f.clk.Now().UnixMicro(),
	}); err != nil {
		t.Fatalf("InsertJMAPIdentity: %v", err)
	}
	cfg := store.IdentitySubmission{
		IdentityID: abandonIdentityID, SubmitHost: "smtp.remote.test", SubmitPort: 465,
		SubmitSecurity: "implicit_tls", SubmitAuthMethod: "password",
		PasswordCT: []byte("v1:ct"), State: store.IdentitySubmissionStateOK, StateAt: f.clk.Now(),
	}
	if err := st.Meta().UpsertIdentitySubmission(ctx, cfg); err != nil {
		t.Fatalf("UpsertIdentitySubmission: %v", err)
	}
	router.cfg = cfg
	sub := &refusingSubmitter{}
	if during != nil {
		sub.during = func() { during(f) }
	}
	h.externalSubmit = sub
	f.meta = &flakyConfigMeta{Metadata: st.Meta()}
	f.retryer = &extsubmit.Retryer{
		Meta: f.meta, Blobs: abandonBlobs{st}, Submit: sub, Now: f.clk.Now,
		Logger: slog.New(slog.NewTextHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelInfo})),
		Notify: AbandonNotifier(st, f.clk),
	}

	args, _ := json.Marshal(map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(p.ID),
		"create": map[string]any{"k1": map[string]any{
			"identityId": abandonIdentityID, "emailId": renderEmailID(mid),
		}},
	})
	resp, mErr := setHandler{h: h}.executeAs(p, args)
	if mErr != nil {
		t.Fatalf("EmailSubmission/set: %v", mErr)
	}
	if len(resp.(setResponse).Created) != 1 {
		js, _ := json.Marshal(resp)
		t.Fatalf("not created: %s", js)
	}
	h.Wait()
	if got := f.parked(t); got != 1 {
		t.Fatalf("parked rows = %d, want 1", got)
	}
	return f
}

func (f *abandonFixture) parked(t *testing.T) int {
	t.Helper()
	rows, err := f.st.Meta().ListEmailSubmissionsHeldForReauth(context.Background(), abandonIdentityID)
	if err != nil {
		t.Fatalf("ListEmailSubmissionsHeldForReauth: %v", err)
	}
	return len(rows)
}

func (f *abandonFixture) submissionState(t *testing.T) int64 {
	t.Helper()
	s, err := f.st.Meta().GetJMAPStates(context.Background(), f.p.ID)
	if err != nil {
		t.Fatalf("GetJMAPStates: %v", err)
	}
	return s.EmailSubmission
}

func (f *abandonFixture) inboxCount(t *testing.T) int {
	t.Helper()
	msgs, err := f.st.Meta().ListMessages(context.Background(), f.inbox.ID, store.MessageFilter{Limit: 100})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	return len(msgs)
}

func (f *abandonFixture) tick(after time.Duration) {
	f.clk.Advance(after)
	f.retryer.RetryHeld(context.Background())
}

// assertFailed checks what the sender gets for an abandoned submission.
func (f *abandonFixture) assertFailed(t *testing.T, before int64, diag string) {
	t.Helper()
	if got := f.parked(t); got != 0 {
		t.Fatalf("parked rows = %d, want 0", got)
	}
	args, _ := json.Marshal(map[string]any{"accountId": protojmap.AccountIDForPrincipal(f.p.ID)})
	resp, mErr := getHandler{h: f.h}.executeAs(f.p, args)
	if mErr != nil {
		t.Fatalf("EmailSubmission/get: %v", mErr)
	}
	js, _ := json.Marshal(resp)
	for _, want := range []string{`"undoStatus":"final"`, `"delivered":"no"`, diag} {
		if !strings.Contains(string(js), want) {
			t.Errorf("EmailSubmission/get lacks %s: %s", want, js)
		}
	}
	if strings.Contains(string(js), `"dsnBlobIds":[]`) {
		t.Errorf("no dsnBlobIds: %s", js)
	}
	if got := f.submissionState(t); got <= before {
		t.Errorf("EmailSubmission state = %d, want > %d", got, before)
	}
	if got := f.inboxCount(t); got != 1 {
		t.Errorf("inbox messages = %d, want 1 delivery status notification", got)
	}
}

func testAbandon(t *testing.T, open func(*testing.T) store.Store) {
	ctx := context.Background()

	// assertQuiet checks that further ticks log and deliver nothing.
	assertQuiet := func(t *testing.T, f *abandonFixture) {
		t.Helper()
		f.logs.Reset()
		f.tick(5 * time.Minute)
		f.tick(5 * time.Minute)
		if f.logs.Len() != 0 {
			t.Errorf("later ticks still log: %s", f.logs)
		}
		if got := f.inboxCount(t); got != 1 {
			t.Errorf("inbox messages = %d, want 1", got)
		}
	}

	t.Run("config removed", func(t *testing.T) {
		f := park(t, open(t), nil)
		if err := f.st.Meta().DeleteIdentitySubmission(ctx, abandonIdentityID); err != nil {
			t.Fatalf("DeleteIdentitySubmission: %v", err)
		}
		before := f.submissionState(t)
		f.tick(5 * time.Minute)
		f.assertFailed(t, before, "configuration of this identity was removed")
		assertQuiet(t, f)
	})

	t.Run("identity deleted", func(t *testing.T) {
		f := park(t, open(t), nil)
		if err := f.st.Meta().DeleteJMAPIdentity(ctx, abandonIdentityID); err != nil {
			t.Fatalf("DeleteJMAPIdentity: %v", err)
		}
		before := f.submissionState(t)
		f.tick(5 * time.Minute)
		f.assertFailed(t, before, "configuration of this identity was removed")
		assertQuiet(t, f)
	})

	t.Run("refused after removal", func(t *testing.T) {
		f := park(t, open(t), func(f *abandonFixture) {
			if err := f.st.Meta().DeleteJMAPIdentity(ctx, abandonIdentityID); err != nil {
				t.Errorf("DeleteJMAPIdentity: %v", err)
			}
		})
		before := f.submissionState(t)
		f.tick(5 * time.Minute)
		f.assertFailed(t, before, "configuration of this identity was removed")
		assertQuiet(t, f)
	})

	t.Run("hold window expired", func(t *testing.T) {
		f := park(t, open(t), nil)
		before := f.submissionState(t)
		f.tick(73 * time.Hour)
		f.assertFailed(t, before, "hold window")
		assertQuiet(t, f)
	})

	t.Run("transient store error", func(t *testing.T) {
		f := park(t, open(t), nil)
		f.meta.err = errors.New("database is locked")
		before := f.submissionState(t)
		f.tick(73 * time.Hour)
		if got := f.parked(t); got != 1 {
			t.Fatalf("parked rows = %d, want 1", got)
		}
		if got := f.submissionState(t); got != before {
			t.Errorf("EmailSubmission state = %d, want %d", got, before)
		}
		if got := f.inboxCount(t); got != 0 {
			t.Errorf("inbox messages = %d, want 0", got)
		}
	})
}

func TestEmailSubmission_External_Abandon_SQLite(t *testing.T) {
	testAbandon(t, func(t *testing.T) store.Store {
		st, err := storesqlite.Open(context.Background(), filepath.Join(t.TempDir(), "store.db"), nil,
			clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
		if err != nil {
			t.Fatalf("storesqlite.Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	})
}

func TestEmailSubmission_External_Abandon_Postgres(t *testing.T) {
	testAbandon(t, openPostgresStore)
}
