package emailsubmission

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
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

var errLocked = errors.New("database is locked")

// faultMeta injects store failures.
type faultMeta struct {
	store.Metadata
	// cfgErr fails the config lookup while set.
	cfgErr error
	// identityErr fails the identity lookup while set.
	identityErr error
	// failUpdates, failInserts and failClaims fail that many calls.
	failUpdates, failInserts, failClaims int
	// failConcludes and failReads fail that many calls.
	failConcludes, failReads int
	// beforeNotice runs once, when a notification looks for the Inbox;
	// afterInsert runs once, after a message insert.
	beforeNotice, afterInsert func()
	// subject, when set, replaces the subject of every message read.
	subject string
}

func (m *faultMeta) GetIdentitySubmission(ctx context.Context, id string) (store.IdentitySubmission, error) {
	if m.cfgErr != nil {
		return store.IdentitySubmission{}, m.cfgErr
	}
	return m.Metadata.GetIdentitySubmission(ctx, id)
}

func (m *faultMeta) GetJMAPIdentity(ctx context.Context, id string) (store.JMAPIdentity, error) {
	if m.identityErr != nil {
		return store.JMAPIdentity{}, m.identityErr
	}
	return m.Metadata.GetJMAPIdentity(ctx, id)
}

func (m *faultMeta) ClaimExternalRelay(ctx context.Context, id string) (bool, error) {
	if m.failClaims > 0 {
		m.failClaims--
		return false, errLocked
	}
	return m.Metadata.ClaimExternalRelay(ctx, id)
}

func (m *faultMeta) ConcludeExternalRelay(ctx context.Context, id string, held bool, undo string, props []byte) (bool, error) {
	if m.failConcludes > 0 {
		m.failConcludes--
		return false, errLocked
	}
	return m.Metadata.(interface {
		ConcludeExternalRelay(context.Context, string, bool, string, []byte) (bool, error)
	}).ConcludeExternalRelay(ctx, id, held, undo, props)
}

func (m *faultMeta) GetMessage(ctx context.Context, id store.MessageID) (store.Message, error) {
	if m.failReads > 0 {
		m.failReads--
		return store.Message{}, errLocked
	}
	msg, err := m.Metadata.GetMessage(ctx, id)
	if err == nil && m.subject != "" {
		msg.Envelope.Subject = m.subject
	}
	return msg, err
}

func (m *faultMeta) UpdateEmailSubmissionHeld(ctx context.Context, id string, held bool, undo string, props []byte) error {
	if m.failUpdates > 0 {
		m.failUpdates--
		return errLocked
	}
	return m.Metadata.UpdateEmailSubmissionHeld(ctx, id, held, undo, props)
}

func (m *faultMeta) ListMailboxes(ctx context.Context, pid store.PrincipalID) ([]store.Mailbox, error) {
	if f := m.beforeNotice; f != nil {
		m.beforeNotice = nil
		f()
	}
	return m.Metadata.ListMailboxes(ctx, pid)
}

func (m *faultMeta) InsertMessage(ctx context.Context, msg store.Message, targets []store.MessageMailbox) (store.UID, store.ModSeq, error) {
	if m.failInserts > 0 {
		m.failInserts--
		return 0, 0, errLocked
	}
	uid, modseq, err := m.Metadata.InsertMessage(ctx, msg, targets)
	if f := m.afterInsert; f != nil {
		m.afterInsert = nil
		f()
	}
	return uid, modseq, err
}

type faultStore struct {
	store.Store
	meta *faultMeta
}

func (s faultStore) Meta() store.Metadata { return s.meta }

// refusingSubmitter refuses the sign-in after running during.
type refusingSubmitter struct {
	during func()
	// outcome replaces the refused sign-in once set.
	outcome *extsubmit.Outcome
	calls   int
	// after runs once, when a Submit call with an outcome set returns.
	after func()
}

func (s *refusingSubmitter) Submit(_ context.Context, _ store.IdentitySubmission, env extsubmit.Envelope) extsubmit.Outcome {
	_, _ = io.ReadAll(env.Body)
	s.calls++
	if f := s.after; f != nil && s.outcome != nil {
		s.after = nil
		f()
	}
	if s.outcome != nil {
		return *s.outcome
	}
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
	meta    *faultMeta
	sub     *refusingSubmitter
	retryer *extsubmit.Retryer
	logs    *bytes.Buffer
}

// park sends one message through EmailSubmission/set to a relay that refuses
// the sign-in, so that the submission is parked. during runs while the relay
// attempt is in flight.
func park(t *testing.T, st store.Store, during func(*abandonFixture)) *abandonFixture {
	t.Helper()
	f := submit(t, st, during, nil)
	if got := f.parked(t); got != 1 {
		t.Fatalf("parked rows = %d, want 1", got)
	}
	return f
}

// submit creates one EmailSubmission whose relay attempt refuses the sign-in.
// create adds properties to the EmailSubmission/set create object.
func submit(t *testing.T, st store.Store, during func(*abandonFixture), create map[string]any) *abandonFixture {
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
	f.meta = &faultMeta{Metadata: st.Meta()}
	f.sub = sub
	f.retryer = &extsubmit.Retryer{
		Meta: f.meta, Blobs: abandonBlobs{st}, Submit: sub, Now: f.clk.Now,
		Logger:   slog.New(slog.NewTextHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelInfo})),
		Notify:   AbandonNotifier(faultStore{st, f.meta}, f.clk),
		Attempts: &h.attempts,
	}

	object := map[string]any{"identityId": abandonIdentityID, "emailId": renderEmailID(mid)}
	maps.Copy(object, create)
	args, _ := json.Marshal(map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(p.ID),
		"create":    map[string]any{"k1": object},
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

	t.Run("redelivered", func(t *testing.T) {
		f := park(t, open(t), nil)
		f.sub.outcome = &extsubmit.Outcome{State: extsubmit.OutcomeOK}
		before := f.submissionState(t)
		f.tick(5 * time.Minute)
		f.tick(5 * time.Minute)
		if got := f.parked(t); got != 0 {
			t.Fatalf("parked rows = %d, want 0", got)
		}
		if f.sub.calls != 2 {
			t.Errorf("submit calls = %d, want the refused one and one redelivery", f.sub.calls)
		}
		if got := f.submissionState(t); got <= before {
			t.Errorf("EmailSubmission state = %d, want > %d", got, before)
		}
		if got := f.inboxCount(t); got != 0 {
			t.Errorf("inbox messages = %d, want 0", got)
		}
	})

	// removed parks a message and removes its configuration.
	removed := func(t *testing.T) *abandonFixture {
		t.Helper()
		f := park(t, open(t), nil)
		if err := f.st.Meta().DeleteIdentitySubmission(ctx, abandonIdentityID); err != nil {
			t.Fatalf("DeleteIdentitySubmission: %v", err)
		}
		return f
	}

	t.Run("row update fails twice", func(t *testing.T) {
		f := removed(t)
		before := f.submissionState(t)
		f.meta.failUpdates = 2
		f.tick(5 * time.Minute)
		f.tick(5 * time.Minute)
		f.tick(5 * time.Minute)
		f.assertFailed(t, before, "configuration of this identity was removed")
	})

	t.Run("shutdown after the notification", func(t *testing.T) {
		f := removed(t)
		before := f.submissionState(t)
		stopping, stop := context.WithCancel(ctx)
		f.meta.afterInsert = stop
		f.retryer.RetryHeld(stopping)
		if got := f.parked(t); got != 1 {
			t.Fatalf("parked rows = %d, want 1 after the shutdown", got)
		}
		f.tick(5 * time.Minute)
		f.assertFailed(t, before, "configuration of this identity was removed")
	})

	t.Run("notification insert fails", func(t *testing.T) {
		f := removed(t)
		before := f.submissionState(t)
		f.meta.failInserts = 1
		f.tick(5 * time.Minute)
		if got := f.parked(t); got != 1 {
			t.Fatalf("parked rows = %d, want 1 while the notification is missing", got)
		}
		f.tick(5 * time.Minute)
		f.assertFailed(t, before, "configuration of this identity was removed")
	})

	t.Run("callback during the loop", func(t *testing.T) {
		f := park(t, open(t), nil)
		before := f.submissionState(t)
		cfg, err := f.st.Meta().GetIdentitySubmission(ctx, abandonIdentityID)
		if err != nil {
			t.Fatalf("GetIdentitySubmission: %v", err)
		}
		done := make(chan struct{})
		f.meta.beforeNotice = func() {
			go func() {
				defer close(done)
				f.retryer.RetryForIdentity(ctx, abandonIdentityID, cfg)
			}()
			// The second caller gets time to run to its end; serialised,
			// it waits for this one instead.
			select {
			case <-done:
			case <-time.After(2 * time.Second):
			}
		}
		f.tick(73 * time.Hour)
		<-done
		f.assertFailed(t, before, "hold window")
	})

	t.Run("transient store error", func(t *testing.T) {
		f := park(t, open(t), nil)
		f.meta.cfgErr = errLocked
		before := f.submissionState(t)
		f.tick(71 * time.Hour)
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

func openSQLiteStore(t *testing.T) store.Store {
	t.Helper()
	st, err := storesqlite.Open(context.Background(), filepath.Join(t.TempDir(), "store.db"), nil,
		clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("storesqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestEmailSubmission_External_Abandon_SQLite(t *testing.T) {
	testAbandon(t, openSQLiteStore)
}

func TestEmailSubmission_External_Abandon_Postgres(t *testing.T) {
	testAbandon(t, openPostgresStore)
}
