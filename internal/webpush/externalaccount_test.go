package webpush

// externalaccount_test.go covers the refused-sign-in notice (REQ-PUSH-110,
// re #604) on SQLite and Postgres (HEROLD_PG_DSN), with the calendar provider,
// the Web Push and UnifiedPush gateways and the FCM endpoint served by fakes.

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/fcm"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storepg"
	"github.com/hanshuebner/herold/internal/storesqlite"
	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
	"github.com/hanshuebner/herold/internal/vapid"
)

type extEnv struct {
	t      *testing.T
	st     store.Store
	clk    *clock.FakeClock
	svc    *calendargrant.Service
	gcal   *fakegcal.Server
	pid    store.PrincipalID
	unique string
	web    *fakeGateway
	up     *fakeGateway
	fcm    *fakeFCMGateway
	sender *fcm.Sender
	keys   *vapid.Manager
	priv   *ecdh.PrivateKey
	auth   []byte
	disp   *Dispatcher
}

func forBothBackends(t *testing.T, scenario func(t *testing.T, e *extEnv)) {
	t.Run("sqlite", func(t *testing.T) {
		clk := clock.NewFake(time.Date(2026, 4, 25, 12, 0, 0, 0, time.UTC))
		st, err := storesqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), nil, clk)
		if err != nil {
			t.Fatalf("storesqlite.Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		scenario(t, newExtEnv(t, st, clk))
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("HEROLD_PG_DSN")
		if dsn == "" {
			t.Skip("HEROLD_PG_DSN not set; skipping Postgres leg")
		}
		clk := clock.NewFake(time.Date(2026, 4, 25, 12, 0, 0, 0, time.UTC))
		st, err := storepg.OpenWithRand(context.Background(), dsn, t.TempDir(), nil, clk, rand.Reader)
		if err != nil {
			t.Fatalf("storepg.OpenWithRand: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		scenario(t, newExtEnv(t, st, clk))
	})
}

func newExtEnv(t *testing.T, st store.Store, clk *clock.FakeClock) *extEnv {
	t.Helper()
	e := &extEnv{t: t, st: st, clk: clk, unique: fmt.Sprintf("%d", time.Now().UnixNano())}
	e.gcal = fakegcal.New(t, fakegcal.Options{ClientID: "cid", ClientSecret: "secret"})
	e.svc = &calendargrant.Service{Store: st, DataKey: bytes.Repeat([]byte{9}, 32), Clock: clk}
	e.useProvider(e.gcal)

	kp, err := vapid.Generate(nil)
	if err != nil {
		t.Fatalf("vapid.Generate: %v", err)
	}
	e.keys = vapid.NewWithKey(kp)
	e.web, e.up = newGateway(http.StatusCreated), newGateway(http.StatusCreated)
	e.fcm = newFakeFCMGateway(http.StatusOK)
	t.Cleanup(e.web.Close)
	t.Cleanup(e.up.Close)
	t.Cleanup(e.fcm.Close)
	e.sender, err = fcm.New(fcm.Options{
		Tokens:   fcm.StaticTokenSource("fake-bearer"),
		HTTPDoer: e.fcm.srv.Client(),
		BaseURL:  e.fcm.srv.URL + "/v1/projects/test-project/messages:send",
	})
	if err != nil {
		t.Fatalf("fcm.New: %v", err)
	}
	e.priv, err = ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("recipient key: %v", err)
	}
	e.auth = make([]byte, authSecretLen)
	if _, err := rand.Read(e.auth); err != nil {
		t.Fatalf("auth secret: %v", err)
	}
	e.pid = e.principal("alice")
	// A shared Postgres database holds earlier feed rows and
	// subscriptions: read past them with a dispatcher that sends nothing.
	e.restart()
	e.disp.fcm, e.disp.doer = nil, unreachableDoer{}
	e.tick()
	e.restart()
	return e
}

type unreachableDoer struct{}

func (unreachableDoer) Do(*http.Request) (*http.Response, error) {
	return nil, errors.New("unreachable")
}

func (e *extEnv) principal(name string) store.PrincipalID {
	e.t.Helper()
	p, err := e.st.Meta().InsertPrincipal(context.Background(), store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: name + e.unique + "@example.test",
	})
	if err != nil {
		e.t.Fatalf("InsertPrincipal: %v", err)
	}
	return p.ID
}

// restart replaces the dispatcher with a new one over the same store, which
// resumes from the persisted cursor as Run does.
func (e *extEnv) restart() {
	e.t.Helper()
	d, err := New(Options{
		Store: e.st, VAPID: e.keys, FCM: e.sender, Clock: e.clk, Hostname: "example.test",
		HTTPDoer:  http.DefaultClient,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		CursorKey: "webpush-ext-" + e.unique,
	})
	if err != nil {
		e.t.Fatalf("webpush.New: %v", err)
	}
	seq, err := e.st.Meta().GetFTSCursor(context.Background(), d.cursorKey)
	if err != nil {
		e.t.Fatalf("GetFTSCursor: %v", err)
	}
	d.cursor.Store(seq)
	e.disp = d
}

func (e *extEnv) tick() {
	e.t.Helper()
	// Past the coalescing window of any earlier send.
	e.clk.Advance(time.Minute)
	e.poll()
}

// poll reads the feed and attempts the due notices at the current time.
func (e *extEnv) poll() {
	e.t.Helper()
	for {
		n, err := e.disp.tick(context.Background())
		if err != nil {
			e.t.Fatalf("tick: %v", err)
		}
		if n == 0 {
			return
		}
	}
}

// subscribe registers one subscription per transport for e.pid.
func (e *extEnv) subscribe(rules string, types ...string) {
	e.t.Helper()
	for _, sub := range []store.PushSubscription{
		{DeviceClientID: "web", URL: e.web.URL(), P256DH: e.priv.PublicKey().Bytes(), Auth: e.auth},
		{DeviceClientID: "up", Transport: store.PushTransportUnifiedPush, URL: e.up.URL(), P256DH: e.priv.PublicKey().Bytes(), Auth: e.auth},
		{DeviceClientID: "fcm", Transport: store.PushTransportFCM, FCMToken: "token" + e.unique},
	} {
		sub.PrincipalID, sub.Verified, sub.Types = e.pid, true, types
		if rules != "" {
			sub.NotificationRulesJSON = []byte(rules)
		}
		if _, err := e.st.Meta().InsertPushSubscription(context.Background(), sub); err != nil {
			e.t.Fatalf("InsertPushSubscription: %v", err)
		}
	}
}

func (e *extEnv) useProvider(p *fakegcal.Server) {
	e.t.Helper()
	sealed, err := e.svc.SealSecret("secret")
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.Meta().UpsertCalendarOAuthClient(context.Background(), store.CalendarOAuthClient{
		Provider: store.CalendarProviderGoogle, ClientID: "cid", ClientSecretSealed: sealed,
		AuthURL: p.AuthURL(), TokenURL: p.TokenURL(), RevokeURL: p.RevokeURL(), Scope: calendargrant.ScopeCalendarList,
	}); err != nil {
		e.t.Fatal(err)
	}
}

// connect stores a usable calendar grant whose refresh token the fake
// provider does not know, as a completed consent that is later revoked.
func (e *extEnv) connect() {
	e.t.Helper()
	ctx := context.Background()
	rt, err := e.svc.SealSecret("revoked-token")
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.Meta().UpsertCalendarGrant(ctx, store.CalendarGrant{
		PrincipalID: e.pid, Provider: store.CalendarProviderGoogle, RefreshTokenSealed: rt,
		Status: store.CalendarGrantStatusActive, AccountEmail: "alice@gmail.example.test",
		Scope: calendargrant.ScopeCalendarList,
	}); err != nil {
		e.t.Fatal(err)
	}
	if err := e.svc.SyncRefusal(ctx, e.pid, store.CalendarProviderGoogle); err != nil {
		e.t.Fatal(err)
	}
}

// refuse lets the grant's next token request be rejected by the provider.
func (e *extEnv) refuse() {
	e.t.Helper()
	e.clk.Advance(time.Second)
	if _, err := e.svc.AccessToken(context.Background(), e.pid, store.CalendarProviderGoogle); err == nil {
		e.t.Fatal("AccessToken succeeded, want a refusal")
	}
}

func (e *extEnv) expect(n int) {
	e.t.Helper()
	if w, u, f := len(e.web.Calls()), len(e.up.Calls()), len(e.fcm.Calls()); w != n || u != n || f != n {
		e.t.Fatalf("pushes: web %d, unifiedpush %d, fcm %d; want %d each", w, u, f, n)
	}
}

// last decodes the latest push of each transport, asserts all three carry the
// same payload, and returns it.
func (e *extEnv) last() map[string]any {
	e.t.Helper()
	decrypt := func(g *fakeGateway) []byte {
		calls := g.Calls()
		plain, err := decryptForTest(calls[len(calls)-1].Body, e.priv, e.auth)
		if err != nil {
			e.t.Fatalf("decrypt: %v", err)
		}
		return plain
	}
	calls := e.fcm.Calls()
	data := calls[len(calls)-1].Data["payload"]
	web := decrypt(e.web)
	if string(web) != data || string(decrypt(e.up)) != data {
		e.t.Fatalf("payloads differ: web %s, fcm %s", web, data)
	}
	var out map[string]any
	if err := json.Unmarshal(web, &out); err != nil {
		e.t.Fatalf("payload: %v", err)
	}
	return out
}

func (e *extEnv) assertNotice(kind, id, account, route string) {
	e.t.Helper()
	got := e.last()
	changed, _ := got["changed"].(map[string]any)
	types, _ := changed[fmt.Sprintf("a%d", e.pid)].(map[string]any)
	if got["@type"] != "StateChange" || types["ExternalAccount"] == nil {
		e.t.Fatalf("envelope = %v", got)
	}
	delete(got, "@type")
	delete(got, "changed")
	want := map[string]any{
		"kind": "external-account", "type": "external-account",
		"accountKind": kind, "accountId": id, "account": account, "url": route,
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		e.t.Fatalf("payload = %v, want %v", got, want)
	}
}

func TestExternalAccountPush_TransitionRestartRepeatAndRebreak(t *testing.T) {
	forBothBackends(t, func(t *testing.T, e *extEnv) {
		e.subscribe("", "Email", "ExternalAccount")
		e.connect()
		e.tick()
		e.expect(0)

		e.refuse()
		e.tick()
		e.expect(1)
		e.assertNotice("calendar", "google", "alice@gmail.example.test",
			"/#/settings/external-accounts/calendar/google")
		if p := e.fcm.Calls()[0].AndroidPriority; p != fcm.PriorityNormal {
			t.Fatalf("priority = %q", p)
		}

		// Repeated refusals, through the grant service and the store.
		if err := e.svc.MarkNeedsConsent(context.Background(), e.pid, store.CalendarProviderGoogle); err != nil {
			t.Fatal(err)
		}
		e.tick()
		e.restart()
		e.tick()
		e.expect(1)

		e.connect() // repair
		e.tick()
		e.expect(1)
		e.refuse()
		e.restart()
		e.tick()
		e.expect(2)
	})
}

func TestExternalAccountPush_RepairedOrRemovedBeforeDispatch(t *testing.T) {
	forBothBackends(t, func(t *testing.T, e *extEnv) {
		e.subscribe("")
		e.connect()
		e.refuse()
		e.connect()
		e.tick()
		e.expect(0)

		e.refuse()
		if err := e.st.Meta().DeleteCalendarGrant(context.Background(), e.pid, store.CalendarProviderGoogle); err != nil {
			t.Fatal(err)
		}
		e.tick()
		e.expect(0)

		// Broken, repaired and broken again before dispatch: one notice.
		e.connect()
		e.refuse()
		e.connect()
		e.refuse()
		e.tick()
		e.expect(1)
	})
}

func TestExternalAccountPush_TransientFailureSendsNone(t *testing.T) {
	forBothBackends(t, func(t *testing.T, e *extEnv) {
		e.subscribe("")
		e.connect()
		down := fakegcal.New(t, fakegcal.Options{ClientID: "cid", ClientSecret: "secret"})
		e.useProvider(down)
		down.Close()
		e.refuse() // the token request fails on the transport
		e.tick()
		e.expect(0)
	})
}

func TestExternalAccountPush_Rules(t *testing.T) {
	// The fake clock stands at 12:xx UTC.
	for _, tc := range []struct {
		name, rules string
		types       []string
		want        int
	}{
		{"stored rules without the key", `{"perEventType":{"mail":false}}`, nil, 1},
		{"disabled", `{"perEventType":{"external_account":false}}`, nil, 0},
		{"master off", `{"master":false}`, nil, 0},
		{"quiet hours", `{"quietHours":{"startHourLocal":11,"endHourLocal":14,"tz":"UTC"}}`, nil, 0},
		{"quiet hours override", `{"quietHours":{"startHourLocal":11,"endHourLocal":14,"tz":"UTC"},"quietHoursOverride":{"external_account":true}}`, nil, 1},
		{"types without ExternalAccount", "", []string{"Email", "Message", "Conversation"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forBothBackends(t, func(t *testing.T, e *extEnv) {
				e.subscribe(tc.rules, tc.types...)
				e.connect()
				e.refuse()
				e.tick()
				e.expect(tc.want)
			})
		})
	}
}

func TestExternalAccountPush_SMTPAndIMAP_Payload(t *testing.T) {
	forBothBackends(t, func(t *testing.T, e *extEnv) {
		ctx := context.Background()
		meta := e.st.Meta()
		e.subscribe("")
		identityID := "id /?#" + e.unique
		if err := meta.InsertJMAPIdentity(ctx, store.JMAPIdentity{
			ID: identityID, PrincipalID: e.pid, Name: "work", Email: "work@example.test", MayDelete: true,
		}); err != nil {
			t.Fatal(err)
		}
		sub := store.IdentitySubmission{
			IdentityID: identityID, SubmitHost: "smtp.example.test", SubmitPort: 587, SubmitSecurity: "starttls",
			SubmitAuthMethod: "password", SubmitUsername: "smtp-user", PasswordCT: []byte("v1:secret"),
			State: store.IdentitySubmissionStateUnreachable,
		}
		if err := meta.UpsertIdentitySubmission(ctx, sub); err != nil {
			t.Fatal(err)
		}
		e.tick()
		e.expect(0) // unreachable is transient

		sub.State = store.IdentitySubmissionStateAuthFailed
		if err := meta.UpsertIdentitySubmission(ctx, sub); err != nil {
			t.Fatal(err)
		}
		e.tick()
		e.expect(1)
		e.assertNotice("smtp", identityID, "smtp-user",
			"/#/settings/external-accounts/smtp/id%20%2F%3F%23"+e.unique)

		imp, err := meta.CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
			PrincipalID: e.pid, AccountName: "a", Host: "imap.example.test", Port: 993,
			TLSMode: store.IMAPImportTLSModeImplicit, Username: "imap-user",
			AuthMethod: store.IMAPImportAuthMethodPassword, CredentialCT: []byte("v1:secret"),
		})
		if err != nil {
			t.Fatal(err)
		}
		ref := store.ExternalAccountRef{Kind: store.ExternalAccountIMAP, ID: imp.ID}
		e.clk.Advance(time.Second)
		if _, err := meta.SetExternalAccountRefused(ctx, ref, true); err != nil {
			t.Fatal(err)
		}
		e.tick()
		e.expect(2)
		e.assertNotice("imap", imp.ID, "imap-user", "/#/settings/external-accounts/imap/"+imp.ID)

		// Moving refused accounts to another principal notifies neither.
		other := e.principal("bob")
		if _, err := meta.InsertPushSubscription(ctx, store.PushSubscription{
			PrincipalID: other, DeviceClientID: "bob", URL: e.web.URL(), Verified: true,
			P256DH: e.priv.PublicKey().Bytes(), Auth: e.auth,
		}); err != nil {
			t.Fatal(err)
		}
		if err := meta.RebindJMAPIdentityPrincipal(ctx, identityID, other); err != nil {
			t.Fatal(err)
		}
		if err := meta.RebindIMAPImportAccountPrincipal(ctx, imp.ID, other, 0); err != nil {
			t.Fatal(err)
		}
		e.tick()
		e.expect(2)
	})
}

// failFirst lets the gateway answer status to its first n requests.
func failFirst(g *fakeGateway, n, status int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.respond = func(*http.Request) (int, []byte) {
		if len(g.Calls()) <= n {
			return status, nil
		}
		return http.StatusCreated, nil
	}
}

func (e *extEnv) expectCalls(web, up, fcmCalls int) {
	e.t.Helper()
	if w, u, f := len(e.web.Calls()), len(e.up.Calls()), len(e.fcm.Calls()); w != web || u != up || f != fcmCalls {
		e.t.Fatalf("pushes: web %d, unifiedpush %d, fcm %d; want %d, %d, %d", w, u, f, web, up, fcmCalls)
	}
}

func (e *extEnv) subscriptionIDs() []store.PushSubscriptionID {
	e.t.Helper()
	subs, err := e.st.Meta().ListPushSubscriptionsByPrincipal(context.Background(), e.pid)
	if err != nil {
		e.t.Fatal(err)
	}
	var ids []store.PushSubscriptionID
	for _, s := range subs {
		ids = append(ids, s.ID)
	}
	return ids
}

func TestExternalAccountPush_ResendsAfterTransientGatewayFailure(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			forBothBackends(t, func(t *testing.T, e *extEnv) {
				e.subscribe("")
				failFirst(e.web, 1, status)
				e.fcm.mu.Lock()
				e.fcm.status = status
				e.fcm.mu.Unlock()
				e.connect()
				e.refuse()
				e.poll()
				e.expectCalls(1, 1, 1)
				e.fcm.mu.Lock()
				e.fcm.status = http.StatusOK
				e.fcm.mu.Unlock()
				e.tick()
				e.expectCalls(2, 1, 2)
				e.tick()
				e.expectCalls(2, 1, 2)
				if n := len(e.subscriptionIDs()); n != 3 {
					t.Fatalf("subscriptions = %d, want 3", n)
				}
			})
		})
	}
}

func TestExternalAccountPush_ResendIsBoundedAndEndsOnGone(t *testing.T) {
	forBothBackends(t, func(t *testing.T, e *extEnv) {
		e.subscribe("")
		failFirst(e.web, 100, http.StatusServiceUnavailable)
		failFirst(e.up, 100, http.StatusGone)
		e.connect()
		e.refuse()
		for range 10 {
			e.clk.Advance(5 * time.Minute)
			e.poll()
		}
		e.expectCalls(DefaultMaxAttempts5xx, 1, 1)
	})
}

func TestExternalAccountPush_WaitsOutRetryBackoff(t *testing.T) {
	forBothBackends(t, func(t *testing.T, e *extEnv) {
		e.subscribe("")
		e.connect()
		e.refuse()
		for _, id := range e.subscriptionIDs() {
			for range 4 { // 64 s of backoff
				e.disp.scheduleRetry(store.PushSubscription{ID: id}, true)
			}
		}
		e.poll()
		e.expect(0)
		e.tick()
		e.expect(0)
		e.tick()
		e.expect(1)
	})
}

func TestExternalAccountPush_ExemptFromRateLimit(t *testing.T) {
	forBothBackends(t, func(t *testing.T, e *extEnv) {
		e.subscribe("")
		e.connect()
		e.refuse()
		for _, id := range e.subscriptionIDs() {
			for {
				if out, _ := e.disp.rl.Allow(id); out != rateOK {
					break
				}
			}
		}
		e.poll()
		e.expect(1)
	})
}

// failingStore fails the named Metadata reads.
type failingStore struct {
	store.Store
	meta *failingMeta
}

func (s failingStore) Meta() store.Metadata { return s.meta }

type failingMeta struct {
	store.Metadata
	subscriptions, grants bool
	only                  store.PrincipalID // zero fails every principal
	grantReads            int
}

func (m *failingMeta) fails(on bool, pid store.PrincipalID) bool {
	return on && (m.only == 0 || m.only == pid)
}

func (m *failingMeta) ListPushSubscriptionsByPrincipal(ctx context.Context, pid store.PrincipalID) ([]store.PushSubscription, error) {
	if m.fails(m.subscriptions, pid) {
		return nil, errors.New("injected")
	}
	return m.Metadata.ListPushSubscriptionsByPrincipal(ctx, pid)
}

func (m *failingMeta) ListCalendarGrants(ctx context.Context, pid store.PrincipalID) ([]store.CalendarGrant, error) {
	m.grantReads++
	if m.fails(m.grants, pid) {
		return nil, errors.New("injected")
	}
	return m.Metadata.ListCalendarGrants(ctx, pid)
}

func TestExternalAccountPush_TransientReadErrorDeliversOnce(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail func(*failingMeta, bool)
	}{
		{"subscriptions", func(m *failingMeta, v bool) { m.subscriptions = v }},
		{"accounts", func(m *failingMeta, v bool) { m.grants = v }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forBothBackends(t, func(t *testing.T, e *extEnv) {
				e.subscribe("")
				e.connect()
				e.refuse()
				meta := &failingMeta{Metadata: e.st.Meta()}
				tc.fail(meta, true)
				e.disp.store = failingStore{e.st, meta}
				e.poll()
				e.expect(0)
				tc.fail(meta, false)
				e.tick()
				e.expect(1)
				e.tick()
				e.expect(1)
			})
		})
	}
}

// mail delivers a message into a new inbox of e.pid.
func (e *extEnv) mail() {
	e.t.Helper()
	ctx := context.Background()
	mb, err := e.st.Meta().InsertMailbox(ctx, store.Mailbox{PrincipalID: e.pid, Name: "INBOX"})
	if err != nil {
		e.t.Fatal(err)
	}
	ref, err := e.st.Blobs().Put(ctx, strings.NewReader("body"))
	if err != nil {
		e.t.Fatal(err)
	}
	if _, _, err := e.st.Meta().InsertMessage(ctx, store.Message{
		Blob: ref, Size: ref.Size, Envelope: store.Envelope{From: "x@example.test", Subject: "hello"},
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		e.t.Fatal(err)
	}
}

func TestExternalAccountPush_UnreadableAccountHoldsUpNothing(t *testing.T) {
	forBothBackends(t, func(t *testing.T, e *extEnv) {
		a := e.pid
		e.subscribe("")
		e.connect()
		e.refuse()
		e.pid = e.principal("bob")
		e.subscribe("")
		e.connect()
		e.refuse()
		e.mail()

		meta := &failingMeta{Metadata: e.st.Meta(), grants: true, only: a}
		e.disp.store = failingStore{e.st, meta}
		e.poll()
		e.expect(2) // bob's refusal and mail
		for range 10 {
			e.clk.Advance(5 * time.Minute)
			e.poll()
		}
		e.expect(2)
		if len(e.disp.preparations) != 0 {
			t.Fatalf("preparations = %d, want the unreadable one given up", len(e.disp.preparations))
		}
		e.restart()
		e.tick()
		e.expect(2)
	})
}

func TestExternalAccountPush_NoSubscriptionReadsNoAccounts(t *testing.T) {
	forBothBackends(t, func(t *testing.T, e *extEnv) {
		e.connect()
		e.refuse()
		meta := &failingMeta{Metadata: e.st.Meta()}
		e.disp.store = failingStore{e.st, meta}
		e.poll()
		if meta.grantReads != 0 || len(e.disp.preparations) != 0 {
			t.Fatalf("grant reads = %d, preparations = %d; want 0, 0", meta.grantReads, len(e.disp.preparations))
		}
	})
}

func TestExternalAccountPush_RepairCancelsResend(t *testing.T) {
	forBothBackends(t, func(t *testing.T, e *extEnv) {
		e.subscribe("")
		failFirst(e.web, 1, http.StatusServiceUnavailable)
		e.connect()
		e.refuse()
		e.poll()
		e.expectCalls(1, 1, 1)
		e.connect()
		e.tick()
		e.expectCalls(1, 1, 1)
	})
}

func TestExternalAccountPush_CoalescingWindow(t *testing.T) {
	forBothBackends(t, func(t *testing.T, e *extEnv) {
		e.subscribe("")
		e.connect()
		e.refuse()
		e.poll()
		e.expect(1)

		// A new breakage inside the window is held, and a repair cancels it.
		e.connect()
		e.refuse()
		e.poll()
		e.expect(1)
		e.connect()
		e.tick()
		e.expect(1)

		e.refuse()
		e.poll()
		e.expect(2)
		e.connect()
		e.refuse()
		e.poll()
		e.expect(2)
		e.tick()
		e.expect(3)
	})
}

type panickingDoer struct{}

func (panickingDoer) Do(*http.Request) (*http.Response, error) { panic("process stops") }

// TestExternalAccountPush_CursorDurableBeforeSend stops the dispatcher between
// persisting the cursor and the POST.
func TestExternalAccountPush_CursorDurableBeforeSend(t *testing.T) {
	forBothBackends(t, func(t *testing.T, e *extEnv) {
		e.subscribe("")
		e.connect()
		e.refuse()
		e.disp.doer = panickingDoer{}
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("no POST attempted")
				}
			}()
			e.poll()
		}()
		sent := len(e.fcm.Calls()) // FCM has its own HTTP client
		e.restart()
		e.tick()
		e.expectCalls(0, 0, sent)
	})
}
