package protoadmin_test

// imap_import_oauth_test.go drives the IMAP import consent flow against the
// in-tree fake IdP and fake IMAP server, on SQLite and (with HEROLD_PG_DSN)
// Postgres (re #602, REQ-IMAP-IMP-75..77).

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/imapimport"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/secrets"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/sysconfig"
	"github.com/hanshuebner/herold/internal/testfakes/fakeidp"
	"github.com/hanshuebner/herold/internal/testfakes/fakeimap"
)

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

const imapOAuthUser = "import@fakeimap.test"

var imapOAuthDataKey = bytes.Repeat([]byte{7}, 32)

type imapOAuthEnv struct {
	h    *harness
	idp  *fakeidp.Server
	imap *fakeimap.Server
	cfg  sysconfig.IMAPImportConfig
	pid  store.PrincipalID
	key  string
	// cookies is the jar of the browser that starts the flows.
	cookies map[string]*http.Cookie
}

func newIMAPOAuthEnv(t *testing.T, b submissionBackend) *imapOAuthEnv {
	t.Helper()
	idp := fakeidp.New(t, fakeidp.Options{RequireOfflineAccess: false})
	srv, err := fakeimap.NewServer()
	if err != nil {
		t.Fatalf("fakeimap: %v", err)
	}
	t.Cleanup(srv.Close)
	if err := srv.AddUser(imapOAuthUser, "unused"); err != nil {
		t.Fatalf("fakeimap user: %v", err)
	}
	t.Setenv("HEROLD_TEST_IMAP_SECRET", idp.ClientSecret())
	base := sysconfig.IMAPImportOAuthProvider{
		ClientID:        idp.ClientID(),
		ClientSecretRef: "$HEROLD_TEST_IMAP_SECRET",
		TokenEndpoint:   idp.TokenURL(),
	}
	full := base
	full.AuthURL = idp.AuthorizeURL()
	full.Scopes = []string{"https://mail.google.com/"}
	cfg := sysconfig.IMAPImportConfig{
		InsecureSkipTLSVerify: true,
		ConcurrentAccounts:    2,
		OAuth:                 map[string]sysconfig.IMAPImportOAuthProvider{"fakeidp": full, "refreshonly": base},
	}
	h := newHarnessWithStoreOpts(t, b.fs, b.clk, func(o *protoadmin.Options) {
		o.IMAPImportDataKey = imapOAuthDataKey
		o.IMAPImport = cfg
		o.IMAPImportOAuthProbe = func(ctx context.Context, a store.IMAPImportAccount, token string) (bool, error) {
			return imapimport.ProbeOAuth(ctx, cfg, a, token)
		}
		o.RequestsPerMinutePerKey = 1000
	})
	pid, key := h.bootstrap("owner@example.test")
	return &imapOAuthEnv{h: h, idp: idp, imap: srv, cfg: cfg, pid: store.PrincipalID(pid), key: key, cookies: map[string]*http.Cookie{}}
}

func (e *imapOAuthEnv) createImport(t *testing.T, user, refreshToken string) store.IMAPImportAccount {
	t.Helper()
	sealed, err := secrets.Seal(imapOAuthDataKey, []byte(refreshToken))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	// With two configured providers an XOAUTH2 import on an unknown host is
	// ambiguous, so the row names its provider through a first consent write.
	acc, err := e.h.h.Store.Meta().CreateIMAPImportAccount(context.Background(), store.IMAPImportAccountCreate{
		PrincipalID: e.pid, AccountName: "Fake", Host: "127.0.0.1", Port: e.imap.Port(),
		TLSMode: store.IMAPImportTLSModeImplicit, Username: user,
		AuthMethod: store.IMAPImportAuthMethodXOAuth2, CredentialCT: sealed,
	})
	if err != nil {
		t.Fatalf("create import: %v", err)
	}
	if err := e.h.h.Store.Meta().SetIMAPImportOAuthCredential(context.Background(), e.pid, acc.ID, "fakeidp", sealed); err != nil {
		t.Fatalf("set provider: %v", err)
	}
	return e.get(t, acc.ID)
}

func (e *imapOAuthEnv) get(t *testing.T, id string) store.IMAPImportAccount {
	t.Helper()
	a, err := e.h.h.Store.Meta().GetIMAPImportAccount(context.Background(), id)
	if err != nil {
		t.Fatalf("get import: %v", err)
	}
	return a
}

func (e *imapOAuthEnv) credential(t *testing.T, id string) string {
	t.Helper()
	pt, err := secrets.Open(imapOAuthDataKey, e.get(t, id).CredentialCT)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return string(pt)
}

func startPath(id string) string { return "/api/v1/me/imap-imports/" + id + "/oauth/start" }

// start runs the start endpoint and returns the authorisation URL. The flow
// cookie lands in the env's browser jar.
func (e *imapOAuthEnv) start(t *testing.T, id string) *url.URL {
	t.Helper()
	req, err := http.NewRequest("POST", e.h.baseURL+startPath(id),
		strings.NewReader(`{"return_url":"/#/mail"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+e.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := e.h.client.Do(req)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer res.Body.Close()
	for _, c := range res.Cookies() {
		if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/api/v1/oauth/imap-import/callback" || c.MaxAge <= 0 {
			t.Fatalf("flow cookie = %+v", c)
		}
		e.cookies[c.Name] = c
	}
	var out struct {
		AuthURL string `json:"auth_url"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&out) != nil {
		t.Fatalf("start = %d", res.StatusCode)
	}
	u, err := url.Parse(out.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// consent follows the authorisation URL at the fake IdP and returns the
// callback path it redirects to.
func consent(t *testing.T, authURL *url.URL) string {
	t.Helper()
	res, err := noRedirect.Get(authURL.String())
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	res.Body.Close()
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil || loc.Path != "/api/v1/oauth/imap-import/callback" {
		t.Fatalf("authorize = %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	return loc.RequestURI()
}

func (e *imapOAuthEnv) callback(t *testing.T, path string) string {
	t.Helper()
	return e.callbackFrom(t, path, e.cookies)
}

// callbackFrom delivers the callback from a browser holding cookies.
func (e *imapOAuthEnv) callbackFrom(t *testing.T, path string, cookies map[string]*http.Cookie) string {
	t.Helper()
	req, err := http.NewRequest("GET", e.h.baseURL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cookies {
		req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	client := *e.h.client
	client.CheckRedirect = noRedirect.CheckRedirect
	client.Jar = nil
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusFound {
		t.Fatalf("callback = %d", res.StatusCode)
	}
	return res.Header.Get("Location")
}

func waitIMAP(t *testing.T, clk *clock.FakeClock, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		// Ends the worker's backoff waits.
		clk.Advance(31 * time.Second)
		time.Sleep(100 * time.Millisecond)
	}
}

func TestIMAPImportOAuth_RepairsRevokedImport(t *testing.T) {
	for _, b := range openSubmissionBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			logs := &lockedBuffer{}
			logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			prev := slog.Default()
			slog.SetDefault(logger)
			t.Cleanup(func() { slog.SetDefault(prev) })

			e := newIMAPOAuthEnv(t, b)
			old := e.idp.AuthenticateOffline(t, "http://x.test/cb", "s", "").RefreshToken
			acc := e.createImport(t, imapOAuthUser, old)
			e.idp.RevokeAll()

			workerClock := clock.NewFake(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
			pool := imapimport.NewPool(imapimport.PoolOptions{
				Store: b.fs, DataKey: imapOAuthDataKey, Config: e.cfg,
				Logger: logger, Clock: workerClock, PollInterval: 50 * time.Millisecond,
			})
			ctx, cancel := context.WithCancel(context.Background())
			stopped := make(chan struct{})
			go func() { defer close(stopped); _ = pool.Run(ctx) }()
			defer func() { cancel(); <-stopped }()

			waitIMAP(t, workerClock, "the refused refresh", func() bool {
				for _, s := range pool.Snapshot() {
					if s.AccountID == acc.ID && s.ConsecutiveFailures > 0 {
						return true
					}
				}
				return false
			})
			if _, err := b.fs.Meta().SetExternalAccountRefused(context.Background(),
				store.ExternalAccountRef{Kind: store.ExternalAccountIMAP, ID: acc.ID}, true); err != nil {
				t.Fatal(err)
			}

			authURL := e.start(t, acc.ID)
			q := authURL.Query()
			if q.Get("scope") != "https://mail.google.com/" || q.Get("code_challenge") == "" || q.Get("state") == "" {
				t.Fatalf("authorisation URL = %s", authURL)
			}
			cb := consent(t, authURL)
			loc := e.callback(t, cb)
			if loc != "/#/mail?imap_oauth=connected" {
				t.Fatalf("location = %q", loc)
			}
			fresh := e.credential(t, acc.ID)
			if fresh == old {
				t.Fatal("refresh token unchanged")
			}
			got := e.get(t, acc.ID)
			if got.OAuthProvider != "fakeidp" || got.AuthMethod != store.IMAPImportAuthMethodXOAuth2 || !got.RefusedSince.IsZero() {
				t.Fatalf("row = provider %q auth %q refused %v", got.OAuthProvider, got.AuthMethod, got.RefusedSince)
			}
			waitIMAP(t, workerClock, "a sign-in with the new token", func() bool {
				a := e.get(t, acc.ID)
				return a.LastSuccessAt != nil && a.State == store.IMAPImportAccountStateEnabled
			})

			// A replayed state is refused.
			if loc := e.callback(t, cb); loc != "/#/settings?imap_oauth=expired" {
				t.Fatalf("replay = %q", loc)
			}
			for _, secret := range []string{old, fresh, e.idp.ClientSecret()} {
				if strings.Contains(logs.String(), secret) {
					t.Errorf("logs contain %q", secret)
				}
			}
		})
	}
}

func TestIMAPImportOAuth_Failures(t *testing.T) {
	for _, b := range openSubmissionBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			e := newIMAPOAuthEnv(t, b)
			acc := e.createImport(t, imapOAuthUser, "refresh-old")
			unchanged := func(id, want string) {
				t.Helper()
				if got := e.credential(t, id); got != want {
					t.Fatalf("credential changed to %q", got)
				}
			}

			// Only the owner starts the flow.
			other := e.h.createPrincipal(e.key, "other@example.test")
			_, otherKey := e.h.createAPIKey(e.key, other)
			if res, buf := e.h.doRequest("POST", startPath(acc.ID), otherKey, map[string]any{}); res.StatusCode != http.StatusForbidden {
				t.Fatalf("foreign owner = %d: %s", res.StatusCode, buf)
			}
			if res, _ := e.h.doRequest("POST", startPath("missing"), e.key, map[string]any{}); res.StatusCode != http.StatusNotFound {
				t.Fatalf("missing import = %d", res.StatusCode)
			}
			if res, _ := e.h.doRequest("POST", startPath(acc.ID), e.key, map[string]any{"return_url": "https://evil.test/"}); res.StatusCode != http.StatusBadRequest {
				t.Fatalf("absolute return_url = %d", res.StatusCode)
			}

			// A provider without a consent client.
			plain := e.createImport(t, imapOAuthUser, "refresh-old")
			if err := e.h.h.Store.Meta().SetIMAPImportOAuthCredential(context.Background(), e.pid, plain.ID, "refreshonly", plain.CredentialCT); err != nil {
				t.Fatal(err)
			}
			res, buf := e.h.doRequest("POST", startPath(plain.ID), e.key, map[string]any{})
			if res.StatusCode != http.StatusConflict || !strings.Contains(string(buf), "imap_oauth_consent_unavailable") {
				t.Fatalf("unconfigured = %d: %s", res.StatusCode, buf)
			}

			// The provider reports an error.
			for errCode, outcome := range map[string]string{"access_denied": "cancelled", "server_error": "failed"} {
				state := e.start(t, acc.ID).Query().Get("state")
				loc := e.callback(t, "/api/v1/oauth/imap-import/callback?error="+errCode+"&state="+url.QueryEscape(state))
				if loc != "/#/mail?imap_oauth="+outcome {
					t.Fatalf("%s = %q", errCode, loc)
				}
				unchanged(acc.ID, "refresh-old")
			}

			// The token endpoint rejects the code.
			state := e.start(t, acc.ID).Query().Get("state")
			if loc := e.callback(t, "/api/v1/oauth/imap-import/callback?code=bogus&state="+url.QueryEscape(state)); loc != "/#/mail?imap_oauth=failed" {
				t.Fatalf("bad code = %q", loc)
			}
			unchanged(acc.ID, "refresh-old")

			// The upstream refuses the token for the import's user name.
			stranger := e.createImport(t, "someone@else.test", "refresh-old")
			if loc := e.callback(t, consent(t, e.start(t, stranger.ID))); loc != "/#/mail?imap_oauth=signin_refused" {
				t.Fatalf("other account = %q", loc)
			}
			unchanged(stranger.ID, "refresh-old")

			// An expired state.
			cb := consent(t, e.start(t, acc.ID))
			b.clk.Advance(11 * time.Minute)
			if loc := e.callback(t, cb); loc != "/#/settings?imap_oauth=expired" {
				t.Fatalf("expired = %q", loc)
			}
			unchanged(acc.ID, "refresh-old")

			// An import removed during the consent stays removed.
			cb = consent(t, e.start(t, acc.ID))
			if err := e.h.h.Store.Meta().DeleteIMAPImportAccount(context.Background(), e.pid, acc.ID); err != nil {
				t.Fatal(err)
			}
			if loc := e.callback(t, cb); loc != "/#/mail?imap_oauth=removed" {
				t.Fatalf("removed = %q", loc)
			}
			if _, err := e.h.h.Store.Meta().GetIMAPImportAccount(context.Background(), acc.ID); err == nil {
				t.Fatal("removed import reappeared")
			}
		})
	}
}

// The state works only in the browser that started the flow: another browser
// (no cookie, or the cookie of another flow) stores nothing and leaves the
// flow usable. Two flows started in parallel in one browser both complete.
func TestIMAPImportOAuth_BoundToStartingBrowser(t *testing.T) {
	for _, b := range openSubmissionBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			e := newIMAPOAuthEnv(t, b)
			first := e.createImport(t, imapOAuthUser, "refresh-old")
			second := e.createImport(t, imapOAuthUser, "refresh-old")
			cb1 := consent(t, e.start(t, first.ID))
			cb2 := consent(t, e.start(t, second.ID))
			if len(e.cookies) != 2 {
				t.Fatalf("flow cookies = %d, want 2", len(e.cookies))
			}

			forged := map[string]*http.Cookie{}
			for name := range e.cookies {
				forged[name] = &http.Cookie{Name: name, Value: "another-browser"}
			}
			for _, jar := range []map[string]*http.Cookie{nil, forged} {
				if loc := e.callbackFrom(t, cb1, jar); loc != "/#/settings?imap_oauth=expired" {
					t.Fatalf("other browser = %q", loc)
				}
				if got := e.credential(t, first.ID); got != "refresh-old" {
					t.Fatalf("other browser stored %q", got)
				}
			}

			for id, cb := range map[string]string{first.ID: cb1, second.ID: cb2} {
				if loc := e.callback(t, cb); loc != "/#/mail?imap_oauth=connected" {
					t.Fatalf("starting browser = %q", loc)
				}
				if got := e.credential(t, id); got == "refresh-old" {
					t.Fatal("credential unchanged")
				}
			}
		})
	}
}
