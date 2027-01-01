package protoadmin_test

// Acceptance tests for the refused sign-in of external accounts (re #607):
// for each kind and sign-in method, a refusal, a repeated one, a restart, a
// transient failure and a recovery, against the in-tree fakes. Each step
// asserts GET /api/v1/me/external-accounts and the ExternalAccount state. Each
// runs on SQLite and, with HEROLD_PG_DSN set, on Postgres.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/imapimport"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/secrets"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storepg"
	"github.com/hanshuebner/herold/internal/storesqlite/sqlitetest"
	"github.com/hanshuebner/herold/internal/sysconfig"
	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
	"github.com/hanshuebner/herold/internal/testfakes/fakeidp"
	"github.com/hanshuebner/herold/internal/testfakes/fakeimap"
	"github.com/hanshuebner/herold/internal/testfakes/fakesmtp"
)

// flakyEndpoint forwards to a token endpoint, or answers with a fixed failure.
type flakyEndpoint struct {
	srv   *httptest.Server
	fail  atomic.Pointer[tokenFailure]
	calls atomic.Int32
}

type tokenFailure struct {
	status int
	code   string
}

// tokenTransients are token endpoint answers that leave the verdict open.
var tokenTransients = []tokenFailure{
	{http.StatusServiceUnavailable, "temporarily_unavailable"},
	{http.StatusTooManyRequests, "rate_limit_exceeded"},
	{http.StatusUnauthorized, "invalid_client"},
}

func newFlakyEndpoint(t *testing.T, target string) *flakyEndpoint {
	t.Helper()
	f := &flakyEndpoint{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		if tf := f.fail.Load(); tf != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tf.status)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": tf.code})
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, target, r.Body)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		req.Header = r.Header.Clone()
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

type externalEntry struct {
	Kind     string     `json:"kind"`
	ID       string     `json:"id"`
	Account  string     `json:"account"`
	Auth     string     `json:"auth"`
	Provider string     `json:"provider"`
	State    string     `json:"state"`
	Since    *time.Time `json:"since"`
	// SubAccount is set for the entry of a sub-account.
	SubAccount *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"sub_account"`
}

// eachExternalBackend runs fn on every available backend with a store whose
// clock the test advances, so a moved refusal time shows.
func eachExternalBackend(t *testing.T, fn func(t *testing.T, open externalStore)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		fn(t, func(t *testing.T, clk *clock.FakeClock) store.Store { return sqlitetest.Open(t, clk) })
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("HEROLD_PG_DSN")
		if dsn == "" {
			t.Skip("HEROLD_PG_DSN not set")
		}
		fn(t, func(t *testing.T, clk *clock.FakeClock) store.Store {
			st, err := storepg.Open(context.Background(), dsn, t.TempDir(), nil, clk)
			if err != nil {
				t.Fatalf("storepg.Open: %v", err)
			}
			t.Cleanup(func() { _ = st.Close() })
			tr, ok := st.(interface{ TruncateAll(context.Context) error })
			if !ok {
				t.Fatal("storepg has no TruncateAll")
			}
			if err := tr.TruncateAll(context.Background()); err != nil {
				t.Fatalf("truncate: %v", err)
			}
			return st
		})
	})
}

type externalStore func(t *testing.T, clk *clock.FakeClock) store.Store

type externalEnv struct {
	*submissionHarness
	key string
	pid store.PrincipalID
	seq int64 // ExternalAccount state at the last expect
}

func newExternalEnv(t *testing.T, open externalStore, opts protoadmin.Options) *externalEnv {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	opts.RequestsPerMinutePerKey = 10000
	sh := newSubmissionHarnessWithStore(t, open(t, clk), clk, opts)
	sh.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	_, key := sh.bootstrap("owner@example.test")
	p, err := sh.fs.Meta().GetPrincipalByEmail(context.Background(), "owner@example.test")
	if err != nil {
		t.Fatalf("principal: %v", err)
	}
	return &externalEnv{submissionHarness: sh, key: key, pid: p.ID}
}

func (e *externalEnv) entry(id string) externalEntry {
	e.t.Helper()
	res, buf := e.doRequest("GET", "/api/v1/me/external-accounts", e.key, nil)
	if res.StatusCode != http.StatusOK {
		e.t.Fatalf("list = %d: %s", res.StatusCode, buf)
	}
	for _, secret := range []string{"fakeimap-password", "refresh-", "access-", "smtp-password"} {
		if bytes.Contains(buf, []byte(secret)) {
			e.t.Fatalf("response carries a credential: %s", buf)
		}
	}
	var out struct {
		Items []externalEntry `json:"items"`
	}
	if err := json.Unmarshal(buf, &out); err != nil {
		e.t.Fatalf("decode: %v", err)
	}
	for _, it := range out.Items {
		if it.ID == id {
			return it
		}
	}
	e.t.Fatalf("no entry %s in %s", id, buf)
	return externalEntry{}
}

// expect asserts the entry's state and the number of transitions since the
// previous call, and returns since.
func (e *externalEnv) expect(step, id, state string, transitions int64) time.Time {
	e.t.Helper()
	got := e.entry(id)
	st, err := e.fs.Meta().GetJMAPStates(context.Background(), e.pid)
	if err != nil {
		e.t.Fatalf("states: %v", err)
	}
	if got.State != state || st.ExternalAccount != e.seq+transitions {
		e.t.Fatalf("%s: state %q, ExternalAccount %d; want %q, %d",
			step, got.State, st.ExternalAccount, state, e.seq+transitions)
	}
	e.seq = st.ExternalAccount
	e.clk.Advance(time.Minute)
	if (got.Since != nil) != (state == "refused") {
		e.t.Fatalf("%s: since = %v in state %q", step, got.Since, state)
	}
	if got.Since == nil {
		return time.Time{}
	}
	return *got.Since
}

func sameSince(t *testing.T, step string, first, now time.Time) {
	t.Helper()
	if !first.Equal(now) {
		t.Fatalf("%s: since moved from %v to %v", step, first, now)
	}
}

func TestExternalAccounts_Calendar(t *testing.T) {
	eachExternalBackend(t, testExternalCalendar)
}

func testExternalCalendar(t *testing.T, open externalStore) {
	gcal := fakegcal.New(t, fakegcal.Options{ClientID: "cid", ClientSecret: "sec"})
	token := newFlakyEndpoint(t, gcal.TokenURL())
	key := bytes.Repeat([]byte{3}, 32)
	svc := &calendargrant.Service{DataKey: key}
	e := newExternalEnv(t, open, protoadmin.Options{
		CalendarGrants: protoadmin.CalendarGrantOptions{Service: svc, Plugin: stubCalendarPlugin{}},
	})
	svc.Store = e.fs
	res, buf := e.doRequest("POST", "/api/v1/calendar/oauth-clients", e.key, map[string]any{
		"client_id": "cid", "client_secret": "sec", "auth_url": gcal.AuthURL(),
		"token_url": token.srv.URL, "revoke_url": gcal.RevokeURL(),
	})
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("client = %d: %s", res.StatusCode, buf)
	}
	consent := func() {
		t.Helper()
		path := "/api/v1/principals/" + strconv.FormatUint(uint64(e.pid), 10) + "/calendar-grants/google/begin"
		res, buf := e.doRequest("POST", path, e.key, map[string]any{"return_url": "/#/mail"})
		var out struct {
			RedirectURL string `json:"redirect_url"`
		}
		if err := json.Unmarshal(buf, &out); err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("begin = %d: %s", res.StatusCode, buf)
		}
		cb := followToCallback(t, e.submissionHarness, out.RedirectURL)
		res, buf = e.doRequest("GET", cb, "", nil)
		if loc := res.Header.Get("Location"); res.StatusCode >= 400 || !bytes.Contains([]byte(loc), []byte("connected")) {
			t.Fatalf("callback = %d %s: %s", res.StatusCode, loc, buf)
		}
	}
	// An import cycle starts by asking for an access token; a restarted
	// server has none cached.
	cycle := func() error {
		s := &calendargrant.Service{Store: e.fs, DataKey: key}
		_, err := s.AccessToken(context.Background(), e.pid, "google")
		return err
	}

	consent()
	if got := e.entry("google"); got.Kind != "calendar" || got.Auth != "oauth" || got.Provider != "google" || got.Account != gcal.AccountEmail() {
		t.Fatalf("entry = %+v", got)
	}
	e.expect("connected", "google", "ok", 0)
	for _, tf := range tokenTransients {
		token.fail.Store(&tf)
		if err := cycle(); err == nil {
			t.Fatalf("%d: cycle succeeded", tf.status)
		}
		e.expect(tf.code, "google", "ok", 0)
	}
	token.fail.Store(nil)
	gcal.RevokeAll()
	if err := cycle(); err == nil {
		t.Fatal("cycle with a revoked grant succeeded")
	}
	first := e.expect("revoked", "google", "refused", 1)
	if err := svc.MarkNeedsConsent(context.Background(), e.pid, "google"); err != nil {
		t.Fatal(err)
	}
	_ = cycle() // restarted service
	sameSince(t, "repeated", first, e.expect("repeated", "google", "refused", 0))
	consent()
	e.expect("reconnected", "google", "ok", 1)
}

// followToCallback requests the provider's authorize URL and returns the
// path and query of the redirect back to herold.
func followToCallback(t *testing.T, sh *submissionHarness, authorizeURL string) string {
	t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Get(authorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	u, err := url.Parse(res.Header.Get("Location"))
	if err != nil || res.StatusCode != http.StatusFound {
		t.Fatalf("authorize = %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	return u.Path + "?" + u.RawQuery
}

func smtpEnv(t *testing.T, open externalStore, idp *fakeidp.Server, token *flakyEndpoint) (*externalEnv, *fakesmtp.Server, *extsubmit.Submitter, string) {
	t.Helper()
	smtp := fakesmtp.New(t, fakesmtp.Options{})
	var sender atomic.Pointer[extsubmit.Submitter]
	opts := protoadmin.Options{
		ExternalTestSender: func(ctx context.Context, sub store.IdentitySubmission, env extsubmit.Envelope) extsubmit.Outcome {
			return sender.Load().Submit(ctx, sub, env)
		},
	}
	if idp != nil {
		opts.OAuthProviders = map[string]protoadmin.OAuthProviderOptions{"gmail": {
			ClientID: idp.ClientID(), ClientSecret: idp.ClientSecret(),
			AuthURL: idp.AuthorizeURL(), TokenURL: token.srv.URL, Scopes: []string{"https://mail.google.com/"},
		}}
	}
	e := newExternalEnv(t, open, opts)
	s := &extsubmit.Submitter{DataKey: testDataKey, Now: e.clk.Now}
	if idp != nil {
		s.Refresher = &extsubmit.Refresher{Meta: e.fs.Meta(), DataKey: testDataKey, Now: e.clk.Now}
		s.OAuthCredsByTokenURL = map[string]extsubmit.OAuthClientCredentials{
			token.srv.URL: {ClientID: idp.ClientID(), ClientSecret: idp.ClientSecret(), TokenEndpoint: token.srv.URL},
		}
	}
	sender.Store(s)
	id := e.insertIdentity(uint64(e.pid), "owner@example.test")
	return e, smtp, s, id
}

func (e *externalEnv) sendTest(id string) {
	e.t.Helper()
	res, buf := e.doRequest("POST", "/api/v1/identities/"+id+"/submission/test", e.key, nil)
	if res.StatusCode >= 500 {
		e.t.Fatalf("test = %d: %s", res.StatusCode, buf)
	}
}

// pointAt sets the host and port of the identity's submission row.
func (e *externalEnv) pointAt(id, addr string, change func(*store.IdentitySubmission)) {
	e.t.Helper()
	sub, err := e.fs.Meta().GetIdentitySubmission(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		e.t.Fatal(err)
	}
	sub.SubmitHost = host
	sub.SubmitPort, _ = strconv.Atoi(port)
	sub.SubmitSecurity = "none"
	if change != nil {
		change(&sub)
	}
	if err := e.fs.Meta().UpsertIdentitySubmission(context.Background(), sub); err != nil {
		e.t.Fatal(err)
	}
}

func TestExternalAccounts_SMTPPassword(t *testing.T) {
	eachExternalBackend(t, testExternalSMTPPassword)
}

func testExternalSMTPPassword(t *testing.T, open externalStore) {
	e, smtp, _, id := smtpEnv(t, open, nil, nil)
	e.passwordSMTP(id, smtp)
	if got := e.entry(id); got.Kind != "smtp" || got.Auth != "password" || got.Account != "owner@example.test" {
		t.Fatalf("entry = %+v", got)
	}
	e.sendTest(id)
	e.expect("working", id, "ok", 0)
	smtp.SetThrottleAuth(true)
	e.sendTest(id)
	e.expect("throttled", id, "ok", 0)
	smtp.SetThrottleAuth(false)
	e.pointAt(id, "127.0.0.1:1", nil)
	e.sendTest(id)
	e.expect("unreachable", id, "ok", 0)
	e.pointAt(id, smtp.Addr(), nil)

	smtp.SetRejectAuth(true)
	e.sendTest(id)
	first := e.expect("refused", id, "refused", 1)
	e.sendTest(id)
	sameSince(t, "repeated", first, e.expect("repeated", id, "refused", 0))
	smtp.SetRejectAuth(false)
	smtp.SetThrottleAuth(true)
	e.sendTest(id)
	sameSince(t, "throttled while refused", first, e.expect("throttled while refused", id, "refused", 0))
	smtp.SetThrottleAuth(false)
	e.sendTest(id)
	e.expect("recovered", id, "ok", 1)
}

func TestExternalAccounts_SMTPOAuth(t *testing.T) {
	eachExternalBackend(t, testExternalSMTPOAuth)
}

func testExternalSMTPOAuth(t *testing.T, open externalStore) {
	idp := fakeidp.New(t, fakeidp.Options{AccessTTL: time.Second})
	token := newFlakyEndpoint(t, idp.TokenURL())
	e, smtp, sender, id := smtpEnv(t, open, idp, token)
	connect := func() { e.connectSMTP(id, smtp) }
	connect()
	if got := e.entry(id); got.Auth != "oauth" || got.Provider != "gmail" {
		t.Fatalf("entry = %+v", got)
	}
	e.expect("connected", id, "ok", 0)
	// The access token is due for refresh from here on.
	e.clk.Advance(time.Hour)
	for _, tf := range tokenTransients {
		token.fail.Store(&tf)
		e.sendTest(id)
		e.expect(tf.code, id, "ok", 0)
	}
	token.fail.Store(nil)
	idp.RevokeAll()
	e.sendTest(id)
	first := e.expect("revoked", id, "refused", 1)
	e.sendTest(id)
	sameSince(t, "repeated", first, e.expect("repeated", id, "refused", 0))
	// The retry worker of a restarted server, with a submitter of its own.
	e.park(id, 1)
	e.retryPass(&extsubmit.Submitter{
		DataKey: sender.DataKey, Now: sender.Now, OAuthCredsByTokenURL: sender.OAuthCredsByTokenURL,
		Refresher: &extsubmit.Refresher{Meta: e.fs.Meta(), DataKey: testDataKey, Now: e.clk.Now},
	})
	sameSince(t, "after restart", first, e.expect("after restart", id, "refused", 0))
	connect()
	e.expect("reconnected", id, "ok", 1)
}

// passwordSMTP gives the identity a password configuration for the fake.
func (e *externalEnv) passwordSMTP(id string, smtp *fakesmtp.Server) {
	e.t.Helper()
	sealed, err := secrets.Seal(testDataKey, []byte("smtp-password"))
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.fs.Meta().UpsertIdentitySubmission(context.Background(), store.IdentitySubmission{
		IdentityID: id, SubmitHost: "127.0.0.1", SubmitPort: 1, SubmitSecurity: "none",
		SubmitAuthMethod: "password", PasswordCT: sealed,
	}); err != nil {
		e.t.Fatal(err)
	}
	e.pointAt(id, smtp.Addr(), nil)
}

// park stores n submissions of the identity that wait for its sign-in.
func (e *externalEnv) park(identityID string, n int) {
	e.t.Helper()
	ctx := context.Background()
	mb, err := e.fs.Meta().InsertMailbox(ctx, store.Mailbox{PrincipalID: e.pid, Name: "parked"})
	if err != nil {
		e.t.Fatalf("InsertMailbox: %v", err)
	}
	body := "From: owner@example.test\r\nTo: rcpt@remote.test\r\nSubject: parked\r\n\r\nbody\r\n"
	ref, err := e.fs.Blobs().Put(ctx, strings.NewReader(body))
	if err != nil {
		e.t.Fatalf("Put: %v", err)
	}
	for range n {
		if _, _, err := e.fs.Meta().InsertMessage(ctx, store.Message{Blob: ref, Size: int64(len(body))},
			[]store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
			e.t.Fatalf("InsertMessage: %v", err)
		}
	}
	msgs, err := e.fs.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: n})
	if err != nil || len(msgs) != n {
		e.t.Fatalf("ListMessages = %d, %v", len(msgs), err)
	}
	now := e.clk.Now()
	for i, m := range msgs {
		if err := e.fs.Meta().InsertEmailSubmission(ctx, store.EmailSubmissionRow{
			ID: strconv.Itoa(900 + i), EnvelopeID: store.EnvelopeID(strconv.Itoa(900 + i)),
			PrincipalID: e.pid, IdentityID: identityID, EmailID: m.ID,
			SendAtUs: now.UnixMicro(), CreatedAtUs: now.UnixMicro(), UndoStatus: "pending",
			Properties: []byte(`{"rcptTo":["rcpt@remote.test"],"mailFrom":"owner@example.test","extState":"auth-failed"}`),
			External:   true, HeldForReauth: true, HoldDeadlineUs: now.Add(72 * time.Hour).UnixMicro(),
		}); err != nil {
			e.t.Fatalf("InsertEmailSubmission: %v", err)
		}
	}
	e.assertParked(identityID, n)
}

func (e *externalEnv) assertParked(identityID string, want int) {
	e.t.Helper()
	rows, err := e.fs.Meta().ListEmailSubmissionsHeldForReauth(context.Background(), identityID)
	if err != nil || len(rows) != want {
		e.t.Fatalf("parked = %d, %v; want %d", len(rows), err, want)
	}
}

// parkedBlobs adapts store.Blobs to the retry worker's blob surface.
type parkedBlobs struct{ store.Blobs }

func (b parkedBlobs) Get(ctx context.Context, hash string) (io.ReadCloser, error) {
	return b.Blobs.Get(ctx, hash)
}

// retryPass is one pass of the retry worker of a freshly started server.
func (e *externalEnv) retryPass(sender *extsubmit.Submitter) {
	(&extsubmit.Retryer{
		Meta: e.fs.Meta(), Blobs: parkedBlobs{e.fs.Blobs()}, Submit: sender, Now: e.clk.Now,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}).RetryHeld(context.Background())
}

func TestExternalAccounts_SMTPRetryWorker(t *testing.T) {
	eachExternalBackend(t, testExternalSMTPRetryWorker)
}

func testExternalSMTPRetryWorker(t *testing.T, open externalStore) {
	e, smtp, sender, id := smtpEnv(t, open, nil, nil)
	e.passwordSMTP(id, smtp)
	e.park(id, 3)
	smtp.SetThrottleAuth(true)
	e.retryPass(sender)
	e.expect("throttled", id, "ok", 0)
	smtp.SetThrottleAuth(false)
	smtp.SetRejectAuth(true)
	e.retryPass(sender)
	first := e.expect("refused", id, "refused", 1)
	e.retryPass(sender)
	sameSince(t, "repeated", first, e.expect("repeated", id, "refused", 0))
	smtp.SetRejectAuth(false)
	e.retryPass(sender)
	e.expect("delivered", id, "ok", 1)
	e.assertParked(id, 0)
}

// TestExternalAccounts_SMTPOAuthRetryWorker: several parked messages and an
// access token that is due for refresh move the state once per change of the
// sign-in.
func TestExternalAccounts_SMTPOAuthRetryWorker(t *testing.T) {
	eachExternalBackend(t, testExternalSMTPOAuthRetryWorker)
}

func testExternalSMTPOAuthRetryWorker(t *testing.T, open externalStore) {
	idp := fakeidp.New(t, fakeidp.Options{AccessTTL: time.Second})
	token := newFlakyEndpoint(t, idp.TokenURL())
	e, smtp, sender, id := smtpEnv(t, open, idp, token)
	e.connectSMTP(id, smtp)
	e.park(id, 3)
	// expire makes the stored access token due for a refresh.
	expire := func() {
		e.pointAt(id, smtp.Addr(), func(sub *store.IdentitySubmission) {
			sub.OAuthExpiresAt = e.clk.Now().Add(-time.Minute)
			sub.RefreshDue = sub.OAuthExpiresAt
		})
	}
	authFailed := func(step string) {
		t.Helper()
		sub, err := e.fs.Meta().GetIdentitySubmission(context.Background(), id)
		if err != nil || sub.State != store.IdentitySubmissionStateAuthFailed {
			t.Fatalf("%s: identity state %q, %v; want auth-failed", step, sub.State, err)
		}
	}

	smtp.SetRejectAuth(true)
	expire()
	before := token.calls.Load()
	e.retryPass(sender)
	first := e.expect("refused", id, "refused", 1)
	authFailed("refused")
	if got := token.calls.Load() - before; got != 1 {
		t.Fatalf("token requests for 3 parked messages = %d, want 1", got)
	}

	// A token refresh alone leaves the identity flagged (re #131).
	smtp.SetRejectAuth(false)
	smtp.SetThrottleAuth(true)
	expire()
	before = token.calls.Load()
	e.sendTest(id)
	if token.calls.Load() == before {
		t.Fatal("the test send did not refresh the token")
	}
	sameSince(t, "refreshed", first, e.expect("refreshed", id, "refused", 0))
	authFailed("refreshed")
	expire()
	e.retryPass(sender)
	sameSince(t, "refreshed in the worker", first, e.expect("refreshed in the worker", id, "refused", 0))

	smtp.SetThrottleAuth(false)
	expire()
	e.retryPass(sender)
	e.expect("delivered", id, "ok", 1)
	e.assertParked(id, 0)
}

// connectSMTP runs the identity's OAuth consent against the fake provider.
func (e *externalEnv) connectSMTP(id string, smtp *fakesmtp.Server) {
	e.t.Helper()
	res, buf := e.doRequest("POST", "/api/v1/identities/"+id+"/submission/oauth/start?provider=gmail", e.key, nil)
	loc := res.Header.Get("Location")
	if loc == "" {
		var out struct {
			AuthURL string `json:"auth_url"`
		}
		_ = json.Unmarshal(buf, &out)
		loc = out.AuthURL
	}
	res, buf = e.doRequest("GET", followToCallback(e.t, e.submissionHarness, loc), "", nil)
	if res.StatusCode >= 400 {
		e.t.Fatalf("callback = %d: %s", res.StatusCode, buf)
	}
	// The callback keeps the provider's SMTP host; dial the fake.
	e.pointAt(id, smtp.Addr(), nil)
}

// importRun runs a freshly started IMAP import pool, as after a server
// restart, until done reports true for the account.
func (e *externalEnv) importRun(cfg sysconfig.IMAPImportConfig, id string, done func(store.IMAPImportAccount, string) bool) {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	pool := imapimport.NewPool(imapimport.PoolOptions{
		Store: e.fs, DataKey: testDataKey, Config: cfg,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Clock: clock.NewReal(),
	})
	stopped := make(chan struct{})
	go func() { defer close(stopped); _ = pool.Run(ctx) }()
	defer func() { cancel(); <-stopped }()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		acc, err := e.fs.Meta().GetIMAPImportAccount(context.Background(), id)
		if err != nil {
			e.t.Fatal(err)
		}
		lastErr := ""
		for _, st := range pool.Snapshot() {
			if st.AccountID == id {
				lastErr = st.LastError
			}
		}
		if done(acc, lastErr) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatal("import pool: condition not reached")
}

func failedAttempt(_ store.IMAPImportAccount, lastErr string) bool { return lastErr != "" }

func succeededCycle(a store.IMAPImportAccount, _ string) bool {
	return a.LastSuccessAt != nil && a.RefusedSince.IsZero()
}

func (e *externalEnv) createImport(srv *fakeimap.Server, method store.IMAPImportAuthMethod, credential string) store.IMAPImportAccount {
	e.t.Helper()
	if err := srv.AddUser("import@fakeimap.test", "fakeimap-password"); err != nil {
		e.t.Fatal(err)
	}
	sealed, err := secrets.Seal(testDataKey, []byte(credential))
	if err != nil {
		e.t.Fatal(err)
	}
	acc, err := e.fs.Meta().CreateIMAPImportAccount(context.Background(), store.IMAPImportAccountCreate{
		PrincipalID: e.pid, AccountName: "fake", Host: "127.0.0.1", Port: srv.Port(),
		TLSMode: store.IMAPImportTLSModeImplicit, Username: "import@fakeimap.test",
		AuthMethod: method, CredentialCT: sealed,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return acc
}

func newFakeIMAP(t *testing.T) *fakeimap.Server {
	t.Helper()
	srv, err := fakeimap.NewServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv
}

func TestExternalAccounts_IMAPPassword(t *testing.T) {
	eachExternalBackend(t, testExternalIMAPPassword)
}

func testExternalIMAPPassword(t *testing.T, open externalStore) {
	srv := newFakeIMAP(t)
	e := newExternalEnv(t, open, protoadmin.Options{})
	acc := e.createImport(srv, store.IMAPImportAuthMethodPassword, "fakeimap-password")
	cfg := sysconfig.IMAPImportConfig{InsecureSkipTLSVerify: true}
	if got := e.entry(acc.ID); got.Kind != "imap" || got.Auth != "password" || got.Account != "import@fakeimap.test" {
		t.Fatalf("entry = %+v", got)
	}
	e.importRun(cfg, acc.ID, succeededCycle)
	e.expect("working", acc.ID, "ok", 0)
	srv.SetMode(fakeimap.ModeUnavailable)
	e.importRun(cfg, acc.ID, failedAttempt)
	e.expect("unavailable", acc.ID, "ok", 0)
	srv.SetMode(fakeimap.ModeRefused)
	e.importRun(cfg, acc.ID, failedAttempt)
	first := e.expect("refused", acc.ID, "refused", 1)
	e.importRun(cfg, acc.ID, failedAttempt)
	sameSince(t, "repeated after restart", first, e.expect("repeated", acc.ID, "refused", 0))
	srv.SetMode(fakeimap.ModeUnavailable)
	e.importRun(cfg, acc.ID, failedAttempt)
	sameSince(t, "unavailable while refused", first, e.expect("unavailable while refused", acc.ID, "refused", 0))
	srv.SetMode(fakeimap.ModeOK)
	e.importRun(cfg, acc.ID, succeededCycle)
	e.expect("recovered", acc.ID, "ok", 1)
	srv.SetMode(fakeimap.ModeAppPassword)
	e.importRun(cfg, acc.ID, failedAttempt)
	e.expect("application-specific password required", acc.ID, "refused", 1)

	// Disabling the import ends the notice: nothing signs in any more.
	res, buf := e.doRequest("PATCH", "/api/v1/principals/"+strconv.FormatUint(uint64(e.pid), 10)+"/imap-imports/"+acc.ID,
		e.key, map[string]any{"state": "disabled"})
	if res.StatusCode >= 300 {
		t.Fatalf("disable = %d: %s", res.StatusCode, buf)
	}
	e.expect("disabled", acc.ID, "ok", 1)
}

func TestExternalAccounts_IMAPOAuth(t *testing.T) {
	eachExternalBackend(t, testExternalIMAPOAuth)
}

func testExternalIMAPOAuth(t *testing.T, open externalStore) {
	srv := newFakeIMAP(t)
	idp := fakeidp.New(t, fakeidp.Options{})
	token := newFlakyEndpoint(t, idp.TokenURL())
	t.Setenv("FAKEIDP_SECRET_607", idp.ClientSecret())
	cfg := sysconfig.IMAPImportConfig{
		InsecureSkipTLSVerify: true,
		OAuth: map[string]sysconfig.IMAPImportOAuthProvider{"fake": {
			ClientID: idp.ClientID(), ClientSecretRef: "$FAKEIDP_SECRET_607", TokenEndpoint: token.srv.URL,
		}},
	}
	e := newExternalEnv(t, open, protoadmin.Options{})
	grant := func() string { return idp.Authenticate(t, "http://localhost/cb", "s", "mail").RefreshToken }
	acc := e.createImport(srv, store.IMAPImportAuthMethodXOAuth2, grant())
	if got := e.entry(acc.ID); got.Auth != "oauth" {
		t.Fatalf("entry = %+v", got)
	}
	e.importRun(cfg, acc.ID, succeededCycle)
	e.expect("working", acc.ID, "ok", 0)
	for _, tf := range tokenTransients {
		token.fail.Store(&tf)
		e.importRun(cfg, acc.ID, failedAttempt)
		e.expect(tf.code, acc.ID, "ok", 0)
	}
	token.fail.Store(nil)

	// The IMAP server refuses the token.
	srv.SetMode(fakeimap.ModeRefused)
	e.importRun(cfg, acc.ID, failedAttempt)
	e.expect("token refused", acc.ID, "refused", 1)
	srv.SetMode(fakeimap.ModeOK)
	e.importRun(cfg, acc.ID, succeededCycle)
	e.expect("recovered", acc.ID, "ok", 1)

	// The provider revokes the authorisation.
	idp.RevokeAll()
	e.importRun(cfg, acc.ID, failedAttempt)
	first := e.expect("revoked", acc.ID, "refused", 1)
	e.importRun(cfg, acc.ID, failedAttempt)
	sameSince(t, "repeated after restart", first, e.expect("repeated", acc.ID, "refused", 0))
	sealed, err := secrets.Seal(testDataKey, []byte(grant()))
	if err != nil {
		t.Fatal(err)
	}
	cur, err := e.fs.Meta().GetIMAPImportAccount(context.Background(), acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.fs.Meta().UpdateIMAPImportAccount(context.Background(), store.IMAPImportAccountUpdate{
		ID: cur.ID, PrincipalID: cur.PrincipalID, IdentityID: cur.IdentityID, AccountName: cur.AccountName,
		Host: cur.Host, Port: cur.Port, TLSMode: cur.TLSMode, Username: cur.Username, AuthMethod: cur.AuthMethod,
		CredentialCT: sealed, State: store.IMAPImportAccountStateEnabled,
	}); err != nil {
		t.Fatal(err)
	}
	e.importRun(cfg, acc.ID, succeededCycle)
	e.expect("reauthorised", acc.ID, "ok", 1)

	// A consented credential names its provider; the entry reports that name.
	if err := e.fs.Meta().SetIMAPImportOAuthCredential(context.Background(), cur.PrincipalID, cur.ID, "fake", sealed); err != nil {
		t.Fatal(err)
	}
	if got := e.entry(acc.ID); got.Provider != "fake" {
		t.Fatalf("provider = %q, want the stored one", got.Provider)
	}
}

// TestExternalAccounts_OwnOnly: another principal sees none of the owner's
// accounts.
func TestExternalAccounts_OwnOnly(t *testing.T) {
	eachExternalBackend(t, testExternalOwnOnly)
}

func testExternalOwnOnly(t *testing.T, open externalStore) {
	e := newExternalEnv(t, open, protoadmin.Options{})
	if err := e.fs.Meta().UpsertCalendarGrant(context.Background(),
		store.CalendarGrant{PrincipalID: e.pid, Provider: "google"}); err != nil {
		t.Fatal(err)
	}
	id := e.insertIdentity(uint64(e.pid), "owner@example.test")
	e.passwordSMTP(id, fakesmtp.New(t, fakesmtp.Options{}))
	imp := e.createImport(newFakeIMAP(t), store.IMAPImportAuthMethodPassword, "fakeimap-password")
	for _, own := range []string{"google", id, imp.ID} {
		e.entry(own)
	}
	other := e.createUser(e.key, "other@example.test")
	res, buf := e.doRequest("GET", "/api/v1/me/external-accounts", other, nil)
	if res.StatusCode != http.StatusOK || !bytes.Contains(buf, []byte(`"items":[]`)) {
		t.Fatalf("other principal = %d: %s", res.StatusCode, buf)
	}
	if res, _ := e.doRequest("GET", "/api/v1/me/external-accounts", "", nil); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d", res.StatusCode)
	}
}
