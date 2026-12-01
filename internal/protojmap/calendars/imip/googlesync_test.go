package imip_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/imip"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storepg"
	"github.com/hanshuebner/herold/internal/storesqlite"
	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
)

// gsyncBackends returns sqlite always and postgres when HEROLD_PG_DSN names a
// database the test may wipe.
func gsyncBackends() []struct {
	name string
	open func(t *testing.T, clk clock.Clock) store.Store
} {
	type backend = struct {
		name string
		open func(t *testing.T, clk clock.Clock) store.Store
	}
	out := []backend{{"sqlite", func(t *testing.T, clk clock.Clock) store.Store {
		st, err := storesqlite.Open(context.Background(), filepath.Join(t.TempDir(), "store.db"), nil, clk)
		if err != nil {
			t.Fatalf("storesqlite.Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	}}}
	dsn := os.Getenv("HEROLD_PG_DSN")
	if dsn == "" {
		return out
	}
	return append(out, backend{"postgres", func(t *testing.T, clk clock.Clock) store.Store {
		st, err := storepg.Open(context.Background(), dsn, filepath.Join(t.TempDir(), "blobs"), nil, clk)
		if err != nil {
			t.Fatalf("storepg.Open: %v", err)
		}
		if tr, ok := st.(interface{ TruncateAll(context.Context) error }); ok {
			if err := tr.TruncateAll(context.Background()); err != nil {
				t.Fatalf("TruncateAll: %v", err)
			}
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	}})
}

// startCalendarPlugin runs the real herold-calendar-google plugin under the
// supervisor, pointed at the fake, and returns the typed client.
func startCalendarPlugin(t *testing.T, fake *fakegcal.Server) *plugin.CalendarClient {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test: builds a plugin binary")
	}
	if runtime.GOOS == "windows" {
		t.Skip("plugin supervisor uses POSIX signals")
	}
	bin := filepath.Join(t.TempDir(), "herold-calendar-google")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/hanshuebner/herold/plugins/herold-calendar-google").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	mgr := plugin.NewManager(plugin.ManagerOptions{ServerVersion: "test"})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = mgr.Shutdown(ctx)
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	p, err := mgr.Start(ctx, plugin.Spec{
		Name: "gcal", Path: bin, Type: plugin.TypeCalendar,
		Lifecycle: plugin.LifecycleLongRunning,
		Options:   map[string]any{"api_base_url": fake.BaseURL()},
	})
	if err != nil {
		t.Fatalf("plugin Start: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for p.State() != plugin.StateHealthy {
		if time.Now().After(deadline) {
			t.Fatalf("plugin not healthy: state=%s lastErr=%s", p.State(), p.LastError())
		}
		time.Sleep(20 * time.Millisecond)
	}
	return mgr.CalendarClient("gcal")
}

// testTokens is a CalendarTokenSource backed by the fake's token minting.
type testTokens struct {
	mu            sync.Mutex
	token         string
	err           error
	needsConsent  int
	tokenRequests int
}

func (s *testTokens) AccessToken(_ context.Context, _ store.PrincipalID, _ string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokenRequests++
	if s.err != nil {
		return "", s.err
	}
	return s.token, nil
}

func (s *testTokens) MarkNeedsConsent(context.Context, store.PrincipalID, string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.needsConsent++
	return nil
}

func (s *testTokens) counts() (needsConsent, requests int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.needsConsent, s.tokenRequests
}

type gsyncEnv struct {
	*fixture
	fake   *fakegcal.Server
	cal    *plugin.CalendarClient
	tokens *testTokens
}

// gsyncSeedUID is the UID of the event the tests link to a Google event.
const gsyncSeedUID = "gsync@example.test"

func gsyncICS(method string, seq int, summary string) string {
	s := cteICS(gsyncSeedUID, summary, seq)
	return strings.Replace(s, "METHOD:REQUEST", "METHOD:"+method, 1)
}

// runGsyncBackends runs fn on every backend with a fake Google, the real
// plugin and a worker with auto-sync enabled.
func runGsyncBackends(t *testing.T, fn func(t *testing.T, e *gsyncEnv), tune ...func(*imip.Options)) {
	for _, b := range gsyncBackends() {
		t.Run(b.name, func(t *testing.T) {
			fake := fakegcal.New(t, fakegcal.Options{})
			cal := startCalendarPlugin(t, fake)
			tokens := &testTokens{token: fake.NewAccessToken()}
			clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
			st := b.open(t, clk)
			f := newFixtureOn(t, st, clk, func(o *imip.Options) {
				*o = imip.WithGoogleSync(*o, imip.GoogleSync{
					Tokens: tokens, Calendar: cal, Provider: store.CalendarProviderGoogle,
				})
				for _, tn := range tune {
					tn(o)
				}
			})
			fn(t, &gsyncEnv{fixture: f, fake: fake, cal: cal, tokens: tokens})
		})
	}
}

// seedLink creates the event in the fake Google calendar (as the Suite's
// "add to Google" action would) and records the link at sequence seq.
func (e *gsyncEnv) seedLink(t *testing.T, seq int, summary string) string {
	t.Helper()
	res, err := e.cal.UpsertEvent(context.Background(), plugin.CalendarUpsertEventParams{
		AccessToken: e.tokens.token, CalendarID: "primary", ICalUID: gsyncSeedUID,
		Sequence: seq, ICS: gsyncICS("REQUEST", seq, summary), OwnerEmail: e.fake.AccountEmail(),
	})
	if err != nil {
		t.Fatalf("seed upsert: %v", err)
	}
	e.seedGrant(t, e.fake.AccountEmail())
	if err := e.store.Meta().UpsertCalendarEventLink(context.Background(), store.CalendarEventLink{
		PrincipalID: e.pid, Provider: store.CalendarProviderGoogle, ICalUID: gsyncSeedUID,
		RemoteEventID: res.RemoteEventID, Sequence: seq,
	}); err != nil {
		t.Fatalf("seed link: %v", err)
	}
	return res.RemoteEventID
}

// seedGrant stores the principal's Google grant with the given account
// address; the worker reads the address from it.
func (e *gsyncEnv) seedGrant(t *testing.T, email string) {
	t.Helper()
	if err := e.store.Meta().UpsertCalendarGrant(context.Background(), store.CalendarGrant{
		PrincipalID: e.pid, Provider: store.CalendarProviderGoogle,
		RefreshTokenSealed: []byte("sealed"), Status: store.CalendarGrantStatusActive,
		AccountEmail: email,
	}); err != nil {
		t.Fatalf("seed grant: %v", err)
	}
}

// remoteAttendees lists the attendee addresses of the fake's only event.
func (e *gsyncEnv) remoteAttendees(t *testing.T) []string {
	t.Helper()
	evs := e.fake.Events()
	if len(evs) != 1 {
		t.Fatalf("fake holds %d events, want 1", len(evs))
	}
	var out []string
	atts, _ := evs[0].Body["attendees"].([]any)
	for _, a := range atts {
		m, _ := a.(map[string]any)
		if em, _ := m["email"].(string); em != "" {
			out = append(out, em)
		}
	}
	return out
}

func (e *gsyncEnv) link(t *testing.T) (store.CalendarEventLink, error) {
	t.Helper()
	return e.store.Meta().GetCalendarEventLink(context.Background(), e.pid, store.CalendarProviderGoogle, gsyncSeedUID)
}

func (e *gsyncEnv) remoteSummaries() []string {
	var out []string
	for _, ev := range e.fake.Events() {
		s, _ := ev.Body["summary"].(string)
		out = append(out, s)
	}
	return out
}

func TestGoogleSync_HigherSequenceUpdatesLinkedEvent(t *testing.T) {
	runGsyncBackends(t, func(t *testing.T, e *gsyncEnv) {
		remoteID := e.seedLink(t, 0, "Original")
		deliverIMIP(t, e.fixture, []byte(gsyncICS("REQUEST", 1, "Rescheduled")))
		runIntakeOnce(t, e.fixture)

		if got := e.remoteSummaries(); len(got) != 1 || got[0] != "Rescheduled" {
			t.Fatalf("remote summaries = %q", got)
		}
		l, err := e.link(t)
		if err != nil {
			t.Fatalf("link: %v", err)
		}
		if l.Sequence != 1 || l.RemoteEventID != remoteID {
			t.Fatalf("link = %+v, want sequence 1 and remote id %q", l, remoteID)
		}
		if got := eventSummaries(t, e.fixture); len(got) != 1 || got[0] != "Rescheduled" {
			t.Fatalf("herold calendar = %q", got)
		}
	})
}

func TestGoogleSync_EqualSequenceMakesNoCall(t *testing.T) {
	runGsyncBackends(t, func(t *testing.T, e *gsyncEnv) {
		e.seedLink(t, 1, "Original")
		deliverIMIP(t, e.fixture, []byte(gsyncICS("REQUEST", 1, "Same sequence")))
		runIntakeOnce(t, e.fixture)

		if got := e.remoteSummaries(); len(got) != 1 || got[0] != "Original" {
			t.Fatalf("remote summaries = %q, want the event untouched", got)
		}
		if _, n := e.tokens.counts(); n != 0 {
			t.Fatalf("token requested %d times, want 0", n)
		}
	})
}

func TestGoogleSync_NoLinkMakesNoCall(t *testing.T) {
	runGsyncBackends(t, func(t *testing.T, e *gsyncEnv) {
		deliverIMIP(t, e.fixture, []byte(gsyncICS("REQUEST", 3, "Never added to Google")))
		runIntakeOnce(t, e.fixture)

		if got := e.remoteSummaries(); len(got) != 0 {
			t.Fatalf("remote summaries = %q, want none", got)
		}
		if _, n := e.tokens.counts(); n != 0 {
			t.Fatalf("token requested %d times, want 0", n)
		}
		if got := eventSummaries(t, e.fixture); len(got) != 1 {
			t.Fatalf("herold calendar = %q, want the event applied", got)
		}
	})
}

func TestGoogleSync_CancelDeletesEventAndLink(t *testing.T) {
	runGsyncBackends(t, func(t *testing.T, e *gsyncEnv) {
		e.seedLink(t, 0, "Original")
		deliverIMIP(t, e.fixture, []byte(gsyncICS("CANCEL", 1, "Original")))
		runIntakeOnce(t, e.fixture)

		if got := e.remoteSummaries(); len(got) != 0 {
			t.Fatalf("remote summaries = %q, want the event deleted", got)
		}
		if _, err := e.link(t); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("link err = %v, want ErrNotFound", err)
		}
	})
}

func TestGoogleSync_UnauthorizedMarksNeedsConsentKeepsLink(t *testing.T) {
	runGsyncBackends(t, func(t *testing.T, e *gsyncEnv) {
		e.seedLink(t, 0, "Original")
		e.tokens.token = "revoked-token"
		deliverIMIP(t, e.fixture, []byte(gsyncICS("REQUEST", 1, "Rescheduled")))
		runIntakeOnce(t, e.fixture)

		if n, _ := e.tokens.counts(); n != 1 {
			t.Fatalf("MarkNeedsConsent called %d times, want 1", n)
		}
		l, err := e.link(t)
		if err != nil || l.Sequence != 0 {
			t.Fatalf("link = %+v err=%v, want it kept at sequence 0", l, err)
		}
		if got := e.remoteSummaries(); len(got) != 1 || got[0] != "Original" {
			t.Fatalf("remote summaries = %q", got)
		}
	})
}

func TestGoogleSync_NoGrantSkipsSilently(t *testing.T) {
	runGsyncBackends(t, func(t *testing.T, e *gsyncEnv) {
		e.seedLink(t, 0, "Original")
		e.tokens.err = fmt.Errorf("principal %d: %w", e.pid, imip.ErrNoCalendarGrant)
		deliverIMIP(t, e.fixture, []byte(gsyncICS("REQUEST", 1, "Rescheduled")))
		runIntakeOnce(t, e.fixture)

		if n, _ := e.tokens.counts(); n != 0 {
			t.Fatalf("MarkNeedsConsent called %d times, want 0", n)
		}
		if got := e.remoteSummaries(); len(got) != 1 || got[0] != "Original" {
			t.Fatalf("remote summaries = %q", got)
		}
		// A later pass does not retry a no-grant skip.
		e.fixture.fake.Advance(time.Minute)
		runIntakeOnce(t, e.fixture)
		if _, n := e.tokens.counts(); n != 1 {
			t.Fatalf("token requested %d times, want exactly the first attempt", n)
		}
	})
}

func TestGoogleSync_NotFoundOnUpdateRecreates(t *testing.T) {
	runGsyncBackends(t, func(t *testing.T, e *gsyncEnv) {
		oldID := e.seedLink(t, 0, "Original")
		// The user deleted the event at Google.
		if err := e.cal.DeleteEvent(context.Background(), plugin.CalendarDeleteEventParams{
			AccessToken: e.tokens.token, CalendarID: "primary", RemoteEventID: oldID,
		}); err != nil {
			t.Fatalf("delete: %v", err)
		}
		deliverIMIP(t, e.fixture, []byte(gsyncICS("REQUEST", 1, "Rescheduled")))
		runIntakeOnce(t, e.fixture)

		if got := e.remoteSummaries(); len(got) != 1 || got[0] != "Rescheduled" {
			t.Fatalf("remote summaries = %q, want the event re-created", got)
		}
		l, err := e.link(t)
		if err != nil || l.Sequence != 1 || l.RemoteEventID == "" {
			t.Fatalf("link = %+v err=%v", l, err)
		}
		if l.RemoteEventID != e.fake.Events()[0].ID {
			t.Fatalf("link remote id %q does not match the re-created event %q", l.RemoteEventID, e.fake.Events()[0].ID)
		}
	})
}

func TestGoogleSync_TransientFailureIsRetried(t *testing.T) {
	runGsyncBackends(t, func(t *testing.T, e *gsyncEnv) {
		e.seedLink(t, 0, "Original")
		resp, err := http.Post(e.fake.BaseURL()+"/_inject", "application/json",
			strings.NewReader(`{"status":503,"count":1}`))
		if err != nil {
			t.Fatalf("inject: %v", err)
		}
		_ = resp.Body.Close()

		deliverIMIP(t, e.fixture, []byte(gsyncICS("REQUEST", 1, "Rescheduled")))
		runIntakeOnce(t, e.fixture)
		if l, _ := e.link(t); l.Sequence != 0 {
			t.Fatalf("link sequence = %d after a failed sync, want 0", l.Sequence)
		}
		if got := e.remoteSummaries(); len(got) != 1 || got[0] != "Original" {
			t.Fatalf("remote summaries = %q after a failed sync", got)
		}

		// The next pass retries without a new message arriving. The
		// herold-side apply is not repeated.
		before, err := e.store.Meta().GetJMAPStates(context.Background(), e.pid)
		if err != nil {
			t.Fatal(err)
		}
		e.fixture.fake.Advance(time.Minute)
		runIntakeOnce(t, e.fixture)
		if got := e.remoteSummaries(); len(got) != 1 || got[0] != "Rescheduled" {
			t.Fatalf("remote summaries = %q after the retry", got)
		}
		if l, err := e.link(t); err != nil || l.Sequence != 1 {
			t.Fatalf("link = %+v err=%v after the retry, want sequence 1", l, err)
		}
		after, _ := e.store.Meta().GetJMAPStates(context.Background(), e.pid)
		if after.CalendarEvent != before.CalendarEvent {
			t.Fatalf("retry re-applied the herold-side change")
		}

		// Once it succeeded the marker is cleared: a further pass makes no call.
		_, reqs := e.tokens.counts()
		e.fixture.fake.Advance(time.Minute)
		runIntakeOnce(t, e.fixture)
		if _, n := e.tokens.counts(); n != reqs {
			t.Fatalf("token requested again after a successful retry")
		}
	})
}

// TestGoogleSync_UpdateCarriesGrantAccountEmail: the update reaches the
// calendar plugin with the grant's account address, so the Google event keeps
// the account as an attendee.
func TestGoogleSync_UpdateCarriesGrantAccountEmail(t *testing.T) {
	runGsyncBackends(t, func(t *testing.T, e *gsyncEnv) {
		e.seedLink(t, 0, "Original")
		deliverIMIP(t, e.fixture, []byte(gsyncICS("REQUEST", 1, "Rescheduled")))
		runIntakeOnce(t, e.fixture)

		if got := e.remoteSummaries(); len(got) != 1 || got[0] != "Rescheduled" {
			t.Fatalf("remote summaries = %q", got)
		}
		found := false
		for _, a := range e.remoteAttendees(t) {
			if a == e.fake.AccountEmail() {
				found = true
			}
		}
		if !found {
			t.Fatalf("attendees = %q, want the account %q", e.remoteAttendees(t), e.fake.AccountEmail())
		}
	})
}

// TestGoogleSync_GrantWithoutAccountEmailSkipsUpdate: a grant stored before
// the account address was collected awaits re-consent; the worker makes no
// Google call for it.
func TestGoogleSync_GrantWithoutAccountEmailSkipsUpdate(t *testing.T) {
	runGsyncBackends(t, func(t *testing.T, e *gsyncEnv) {
		e.seedLink(t, 0, "Original")
		e.seedGrant(t, "")
		deliverIMIP(t, e.fixture, []byte(gsyncICS("REQUEST", 1, "Rescheduled")))
		runIntakeOnce(t, e.fixture)

		if got := e.remoteSummaries(); len(got) != 1 || got[0] != "Original" {
			t.Fatalf("remote summaries = %q, want the event untouched", got)
		}
		if l, err := e.link(t); err != nil || l.Sequence != 0 {
			t.Fatalf("link = %+v err=%v, want sequence 0", l, err)
		}
	})
}

// lockedBuffer is a bytes.Buffer safe for the worker goroutine and the test.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// refusalCase injects one 403 with a reason into the fake and expects the
// worker to log and audit it.
type refusalCase struct {
	name       string
	reason     string
	action     string
	wantStatus string // grant status afterwards
	wantNeeds  int    // MarkNeedsConsent calls
}

func TestGoogleSync_RefusalIsLoggedAndAuditedWithEmail(t *testing.T) {
	for _, tc := range []refusalCase{
		{"unauthorized", "authError", "calendar.grant.needs_consent", store.CalendarGrantStatusActive, 1},
		{"invalid", "forbiddenForNonOrganizer", "calendar.event.refused", store.CalendarGrantStatusActive, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := &lockedBuffer{}
			runGsyncBackends(t, func(t *testing.T, e *gsyncEnv) {
				e.seedLink(t, 0, "Original")
				resp, err := http.Post(e.fake.BaseURL()+"/_inject", "application/json",
					strings.NewReader(`{"status":403,"count":1,"reason":"`+tc.reason+`"}`))
				if err != nil {
					t.Fatalf("inject: %v", err)
				}
				resp.Body.Close()
				deliverIMIP(t, e.fixture, []byte(gsyncICS("REQUEST", 1, "Rescheduled")))
				runIntakeOnce(t, e.fixture)

				out := logs.String()
				var line string
				for _, l := range strings.Split(out, "\n") {
					if strings.Contains(l, "imip: google sync") && strings.Contains(l, "status 403") {
						line = l
					}
				}
				if line == "" {
					t.Fatalf("no refusal logged; log:\n%s", out)
				}
				for _, want := range []string{"status 403", tc.reason, "injected failure", e.fake.AccountEmail()} {
					if !strings.Contains(line, want) {
						t.Errorf("log line lacks %q: %s", want, line)
					}
				}
				if n, _ := e.tokens.counts(); n != tc.wantNeeds {
					t.Errorf("MarkNeedsConsent called %d times, want %d", n, tc.wantNeeds)
				}
				g, err := e.store.Meta().GetCalendarGrant(context.Background(), e.pid, store.CalendarProviderGoogle)
				if err != nil || g.Status != tc.wantStatus {
					t.Errorf("grant = %+v err=%v, want status %s", g, err, tc.wantStatus)
				}
				entries, err := e.store.Meta().ListAuditLog(context.Background(), store.AuditLogFilter{Action: tc.action})
				if err != nil || len(entries) != 1 {
					t.Fatalf("audit %s: %v entries=%d", tc.action, err, len(entries))
				}
				en := entries[0]
				if !strings.Contains(en.Message, e.fake.AccountEmail()) || en.Metadata["email"] != e.fake.AccountEmail() ||
					!strings.Contains(en.Metadata["detail"], "status 403") || !strings.Contains(en.Metadata["detail"], tc.reason) ||
					en.Subject != fmt.Sprintf("principal:%d", e.pid) || en.Outcome != store.OutcomeFailure {
					t.Errorf("audit entry = %+v", en)
				}
				l, err := e.link(t)
				if err != nil || l.Sequence != 0 {
					t.Errorf("link = %+v err=%v, want it kept at sequence 0", l, err)
				}
			}, func(o *imip.Options) {
				o.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
			})
		})
	}
}
