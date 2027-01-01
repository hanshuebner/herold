package e2e

// oidc_stepup_test.go drives the confirmation of a web session at an
// external OIDC provider that counts as a second factor (re #628,
// REQ-AUTH-44, REQ-AUTH-74, REQ-AUTH-83) over HTTP, on SQLite and
// Postgres: the grant, every refusal, the elevating sign-in, and the
// operations that a linked second factor puts behind elevation.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/authsession"
	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/directoryoidc"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/testfakes/fakeoidc"
	"github.com/hanshuebner/herold/internal/testharness"
	"github.com/hanshuebner/herold/test/e2e/fixtures"
)

const (
	stepUpProvider = "PocketID"
	stepUpPassword = "correct-horse-battery-staple"
	stepUpSubject  = "passkey-subject"
	// An admin route: 200 for an elevated admin session only.
	stepUpAdminRoute = "/api/v1/principals"
)

type stepUpEnv struct {
	st    store.Store
	clk   *clock.FakeClock
	dir   *directory.Directory
	rp    *directoryoidc.RP
	idp   *fakeoidc.Server
	srv   *protoadmin.Server
	base  string
	http  http.RoundTripper
	email string
	pid   store.PrincipalID
	// totpSecrets holds the secrets giveTOTP enrolled.
	totpSecrets map[store.PrincipalID]string
}

// newStepUpEnv serves the admin API over st with an admin account that has
// a password, no TOTP, and a link to a provider that counts as a second
// factor.
func newStepUpEnv(t *testing.T, st store.Store, mutate ...func(*protoadmin.Options)) *stepUpEnv {
	t.Helper()
	ctx := context.Background()
	clk := fixtures.NewFakeClock()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	dir := directory.New(st.Meta(), quiet, clk, nil)
	rp := directoryoidc.New(st.Meta(), quiet, &http.Client{Timeout: 5 * time.Second}, clk)
	opts := protoadmin.Options{
		RequestsPerMinutePerKey: 10000,
		Session: authsession.SessionConfig{
			SigningKey:     []byte("oidc-step-up-test-key-32-bytes!!"),
			CookieName:     "herold_public_session",
			CSRFCookieName: "herold_public_csrf",
			TTL:            24 * time.Hour,
			IdleTTL:        time.Hour,
		},
	}
	for _, m := range mutate {
		m(&opts)
	}
	srv := protoadmin.NewServer(st, dir, rp, quiet, clk, opts)
	th, _ := testharness.Start(t, testharness.Options{
		Store:     st,
		Clock:     clk,
		Listeners: []testharness.ListenerSpec{{Name: "admin", Protocol: "http"}},
	})
	if err := th.AttachAdmin("admin", srv, protoadmin.ListenerModePlain); err != nil {
		t.Fatalf("AttachAdmin: %v", err)
	}
	client, base := th.DialAdminByName(ctx, "admin")

	idp := fakeoidc.New(t, fakeoidc.Options{ClientID: "herold", ClientSecret: "s3cret", RequirePKCE: true, Now: clk.Now})
	idp.SetIdentity(fakeoidc.Identity{Subject: stepUpSubject, Email: "a@idp.test", EmailVerified: true})
	secretFile := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secretFile, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rp.AddProvider(ctx, directoryoidc.ProviderConfig{
		Name:            stepUpProvider,
		IssuerURL:       idp.IssuerURL(),
		ClientID:        "herold",
		ClientSecretRef: "file:" + secretFile,
		SecondFactor:    true,
	}); err != nil {
		t.Fatalf("AddProvider: %v", err)
	}
	e := &stepUpEnv{srv: srv, st: st, clk: clk, dir: dir, rp: rp, idp: idp, base: base, http: client.Transport,
		email: "boss@stepup.example.test"}
	e.pid = e.account(t, e.email, store.PrincipalFlagAdmin|store.PrincipalFlagSuperAdmin)
	e.link(t, e.pid, stepUpSubject)
	return e
}

func (e *stepUpEnv) account(t *testing.T, email string, flags store.PrincipalFlags) store.PrincipalID {
	t.Helper()
	ctx := context.Background()
	if _, err := e.st.Meta().GetDomain(ctx, "stepup.example.test"); err != nil {
		if err := e.st.Meta().InsertDomain(ctx, store.Domain{Name: "stepup.example.test", IsLocal: true}); err != nil {
			t.Fatalf("InsertDomain: %v", err)
		}
	}
	pid, err := e.dir.CreatePrincipal(ctx, email, stepUpPassword)
	if err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	p, err := e.st.Meta().GetPrincipalByID(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	p.Flags |= flags
	if err := e.st.Meta().UpdatePrincipal(ctx, p); err != nil {
		t.Fatal(err)
	}
	return pid
}

func (e *stepUpEnv) link(t *testing.T, pid store.PrincipalID, subject string) {
	t.Helper()
	if err := e.st.Meta().LinkOIDC(context.Background(), store.OIDCLink{
		PrincipalID: pid, ProviderName: stepUpProvider, Subject: subject,
	}); err != nil {
		t.Fatalf("LinkOIDC: %v", err)
	}
}

// audits returns the auth.step_up entries.
func (e *stepUpEnv) audits(t *testing.T) []store.AuditLogEntry {
	t.Helper()
	rows, err := e.st.Meta().ListAuditLog(context.Background(), store.AuditLogFilter{Action: "auth.step_up"})
	if err != nil {
		t.Fatalf("ListAuditLog: %v", err)
	}
	return rows
}

func (e *stepUpEnv) requireAudit(t *testing.T, outcome store.AuditOutcome, message string) {
	t.Helper()
	rows := e.audits(t)
	for _, r := range rows {
		if r.Outcome == outcome && r.Message == message && r.Metadata["method"] == "oidc" {
			return
		}
	}
	t.Fatalf("no auth.step_up audit with outcome %v message %q in %+v", outcome, message, rows)
}

// stepUpBrowser is one user agent with its own cookie jar.
type stepUpBrowser struct {
	t      *testing.T
	e      *stepUpEnv
	client *http.Client
	jar    *cookiejar.Jar
}

func (e *stepUpEnv) browser(t *testing.T) *stepUpBrowser {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	return &stepUpBrowser{t: t, e: e, jar: jar, client: &http.Client{
		Transport:     e.http,
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// signedIn returns a browser with a password session, which is not
// elevated.
func (e *stepUpEnv) signedIn(t *testing.T, email string) *stepUpBrowser {
	t.Helper()
	b := e.browser(t)
	status, body := b.call(http.MethodPost, "/api/v1/auth/login",
		map[string]any{"email": email, "password": stepUpPassword})
	if status != http.StatusOK {
		t.Fatalf("login: %d %v", status, body)
	}
	return b
}

func (b *stepUpBrowser) cookie(name string) string {
	u, _ := url.Parse(b.e.base + "/")
	for _, c := range b.jar.Cookies(u) {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

func (b *stepUpBrowser) setCookie(name, value string) {
	u, _ := url.Parse(b.e.base + "/")
	b.jar.SetCookies(u, []*http.Cookie{{Name: name, Value: value, Path: "/"}})
}

func (b *stepUpBrowser) raw(method, target string, body any, header map[string]string) (*http.Response, []byte) {
	b.t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rdr = bytes.NewReader(raw)
	}
	if strings.HasPrefix(target, "/") {
		target = b.e.base + target
	}
	req, err := http.NewRequest(method, target, rdr)
	if err != nil {
		b.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := b.cookie("herold_public_csrf"); tok != "" && method != http.MethodGet {
		req.Header.Set("X-CSRF-Token", tok)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := b.client.Do(req)
	if err != nil {
		b.t.Fatalf("%s %s: %v", method, target, err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res, out
}

func (b *stepUpBrowser) call(method, target string, body any) (int, map[string]any) {
	b.t.Helper()
	res, raw := b.raw(method, target, body, nil)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out
}

func (b *stepUpBrowser) elevated() bool {
	b.t.Helper()
	status, _ := b.call(http.MethodGet, stepUpAdminRoute, nil)
	switch status {
	case http.StatusOK:
		return true
	case http.StatusForbidden:
		return false
	}
	b.t.Fatalf("GET %s: status %d", stepUpAdminRoute, status)
	return false
}

// pendingStepUp is a flow up to the provider's redirect back.
type pendingStepUp struct {
	state, code string
	authURL     *url.URL
}

func (f pendingStepUp) body() map[string]any {
	return map[string]any{"state": f.state, "code": f.code}
}

// confirm starts a step-up in b and lets the provider redirect back.
func (b *stepUpBrowser) confirm() pendingStepUp {
	b.t.Helper()
	status, body := b.call(http.MethodPost, "/api/v1/auth/step-up/oidc/begin",
		map[string]any{"provider_id": stepUpProvider, "mode": "popup"})
	if status != http.StatusOK {
		b.t.Fatalf("begin: %d %v", status, body)
	}
	authURL, err := url.Parse(body["auth_url"].(string))
	if err != nil {
		b.t.Fatal(err)
	}
	back := fakeoidc.FollowAuthorizeURL(b.t, authURL.String())
	f := pendingStepUp{state: back.Query().Get("state"), code: back.Query().Get("code"), authURL: authURL}
	if f.state != body["state"] || f.code == "" {
		b.t.Fatalf("provider redirected to %s", back)
	}
	return f
}

const stepUpComplete = "/api/v1/auth/step-up/oidc/complete"

func (b *stepUpBrowser) requireRefused(f pendingStepUp, reason string) map[string]any {
	b.t.Helper()
	status, body := b.call(http.MethodPost, stepUpComplete, f.body())
	if status != http.StatusForbidden || body["reason"] != reason {
		b.t.Fatalf("complete: status %d body %v, want 403 reason %q", status, body, reason)
	}
	if b.elevated() {
		b.t.Fatalf("session is elevated after a refusal (%s)", reason)
	}
	return body
}

func TestOIDCStepUp(t *testing.T) {
	fixtures.Run(t, func(t *testing.T, newStore fixtures.BackendFactory) {
		// Each scenario gets an emptied store.
		run := func(name string, fn func(t *testing.T, e *stepUpEnv)) {
			t.Run(name, func(t *testing.T) {
				fn(t, newStepUpEnv(t, fixtures.Prepare(t, newStore)))
			})
		}
		run("grant", testStepUpGrant)
		run("refusals", testStepUpRefusedTokens)
		run("state_and_session", testStepUpStateAndSession)
		run("begin", testStepUpBegin)
		run("sign_in", testStepUpSignIn)
		run("guarded_operations", testStepUpGuardedOperations)
	})
}

func testStepUpGrant(t *testing.T, e *stepUpEnv) {
	b := e.signedIn(t, e.email)
	status, body := b.call(http.MethodGet, stepUpAdminRoute, nil)
	if status != http.StatusForbidden || body["step_up_required"] != true {
		t.Fatalf("unelevated admin route: %d %v", status, body)
	}
	want := `{"providers":[{"id":"PocketID","name":"PocketID"}],"totp":false}`
	if got, _ := json.Marshal(body["step_up_methods"]); string(got) != want {
		t.Fatalf("step_up_methods = %s, want %s", got, want)
	}
	for _, path := range []string{"/api/v1/auth/me", "/api/v1/auth/whoami"} {
		_, me := b.call(http.MethodGet, path, nil)
		if got, _ := json.Marshal(me["step_up_methods"]); string(got) != want {
			t.Fatalf("%s step_up_methods = %s, want %s", path, got, want)
		}
	}

	sessions := func() int {
		rows, err := e.st.Meta().ListSessionsByPrincipal(context.Background(), e.pid, 0)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	before := sessions()
	sessionCookie := b.cookie("herold_public_session")

	f := b.confirm()
	q := f.authURL.Query()
	for k, v := range map[string]string{"prompt": "login", "max_age": "0", "code_challenge_method": "S256"} {
		if q.Get(k) != v {
			t.Fatalf("authorization request %s = %q, want %q", k, q.Get(k), v)
		}
	}
	if q.Get("nonce") == "" || q.Get("code_challenge") == "" || q.Get("redirect_uri") != e.base+"/api/v1/oidc/callback" {
		t.Fatalf("authorization request: %s", f.authURL)
	}

	// The provider's redirect is cross-site: it carries no Strict cookie,
	// and landing on it grants nothing and spends nothing.
	res, page := e.browser(t).raw(http.MethodGet, "/api/v1/oidc/callback?state="+url.QueryEscape(f.state)+"&code="+f.code, nil, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(page), "/api/v1/oidc/step-up.js") {
		t.Fatalf("callback page: %d %s", res.StatusCode, page)
	}
	csp := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "script-src 'self';") ||
		strings.Contains(csp, "unsafe") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("callback page CSP = %q", csp)
	}
	if res.Header.Get("Cross-Origin-Opener-Policy") != "" || res.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("callback page headers = %v", res.Header)
	}
	if strings.Contains(string(page), f.code) || strings.Contains(string(page), f.state) {
		t.Fatalf("callback page reflects query parameters: %s", page)
	}
	res, script := e.browser(t).raw(http.MethodGet, "/api/v1/oidc/step-up.js", nil, nil)
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/javascript") ||
		!strings.Contains(string(script), "herold:step-up") {
		t.Fatalf("callback script: %d %v", res.StatusCode, res.Header)
	}
	if b.elevated() {
		t.Fatal("elevated before the complete request")
	}

	// A complete request without the CSRF token is refused.
	res, _ = b.raw(http.MethodPost, stepUpComplete, f.body(), map[string]string{"X-CSRF-Token": "wrong"})
	if res.StatusCode != http.StatusForbidden || b.elevated() {
		t.Fatalf("complete with a wrong CSRF token: %d", res.StatusCode)
	}

	status, body = b.call(http.MethodPost, stepUpComplete, f.body())
	if status != http.StatusOK || body["elevation_expires_at"] == "" || body["provider_id"] != stepUpProvider {
		t.Fatalf("complete: %d %v", status, body)
	}
	if !b.elevated() {
		t.Fatal("not elevated after the confirmation")
	}
	e.requireAudit(t, store.OutcomeSuccess, "")
	if got := e.audits(t)[0].Metadata["provider"]; got != stepUpProvider {
		t.Fatalf("audit provider = %q", got)
	}
	if sessions() != before || b.cookie("herold_public_session") != sessionCookie {
		t.Fatal("a step-up created or replaced a session")
	}

	// Redirect mode hands back the path it was started with, and the
	// elevation is the session's own: another session stays unelevated.
	other := e.signedIn(t, e.email)
	if other.elevated() {
		t.Fatal("a second session of the account is elevated")
	}
	status, body = other.call(http.MethodPost, "/api/v1/auth/step-up/oidc/begin",
		map[string]any{"provider_id": stepUpProvider, "mode": "redirect", "return_path": "/admin/#/accounts?x=1"})
	if status != http.StatusOK || !strings.HasPrefix(body["state"].(string), "su.r.") {
		t.Fatalf("redirect begin: %d %v", status, body)
	}
	back := fakeoidc.FollowAuthorizeURL(t, body["auth_url"].(string))
	status, body = other.call(http.MethodPost, stepUpComplete,
		map[string]any{"state": back.Query().Get("state"), "code": back.Query().Get("code")})
	if status != http.StatusOK || body["return_path"] != "/admin/#/accounts?x=1" {
		t.Fatalf("redirect complete: %d %v", status, body)
	}
}

// testStepUpRefusedTokens covers every reason the provider's answer is not
// enough.
func testStepUpRefusedTokens(t *testing.T, e *stepUpEnv) {
	ctx := context.Background()
	b := e.signedIn(t, e.email)
	identity := fakeoidc.Identity{Subject: stepUpSubject, Email: "a@idp.test", EmailVerified: true}
	someoneElse := e.account(t, "other@stepup.example.test", 0)
	e.link(t, someoneElse, "subject-of-another-account")

	cases := []struct {
		name   string
		setup  func()
		reason string
	}{
		{"old auth_time", func() {
			e.idp.SetSessionAuthTime(stepUpSubject, e.clk.Now().Add(-time.Hour))
			e.idp.SetFault(fakeoidc.Fault{IgnorePrompt: true})
		}, "not_fresh"},
		{"auth_time just before the request", func() {
			e.idp.SetSessionAuthTime(stepUpSubject, e.clk.Now().Add(-31*time.Second))
			e.idp.SetFault(fakeoidc.Fault{IgnorePrompt: true})
		}, "not_fresh"},
		{"missing auth_time", func() { e.idp.SetFault(fakeoidc.Fault{OmitAuthTime: true}) }, "not_fresh"},
		{"auth_time in the future", func() {
			e.idp.SetSessionAuthTime(stepUpSubject, e.clk.Now().Add(time.Hour))
			e.idp.SetFault(fakeoidc.Fault{IgnorePrompt: true})
		}, "not_fresh"},
		{"missing amr", func() { e.idp.SetAMR() }, "weak_method"},
		{"amr otp", func() { e.idp.SetAMR("otp") }, "weak_method"},
		{"subject nobody linked", func() {
			e.idp.SetIdentity(fakeoidc.Identity{Subject: "stranger"})
		}, "wrong_account"},
		{"subject of another account", func() {
			e.idp.SetIdentity(fakeoidc.Identity{Subject: "subject-of-another-account"})
		}, "wrong_account"},
		{"wrong nonce", func() { e.idp.SetFault(fakeoidc.Fault{WrongNonce: true}) }, "provider_error"},
		{"wrong audience", func() { e.idp.SetFault(fakeoidc.Fault{WrongAudience: true}) }, "provider_error"},
		{"unsigned token", func() { e.idp.SetFault(fakeoidc.Fault{Alg: "none"}) }, "provider_error"},
	}
	for _, tc := range cases {
		e.idp.SetFault(fakeoidc.Fault{})
		e.idp.SetAMR("phr")
		e.idp.SetIdentity(identity)
		e.idp.SetSessionAuthTime(stepUpSubject, e.clk.Now())
		tc.setup()
		f := b.confirm()
		t.Log(tc.name)
		b.requireRefused(f, tc.reason)
		e.requireAudit(t, store.OutcomeFailure, tc.reason)
	}
	e.idp.SetFault(fakeoidc.Fault{})
	e.idp.SetAMR("phr")
	e.idp.SetIdentity(identity)

	// The provider reports an error in place of a code.
	f := b.confirm()
	status, body := b.call(http.MethodPost, stepUpComplete,
		map[string]any{"state": f.state, "code": f.code, "error": "access_denied"})
	if status != http.StatusForbidden || body["reason"] != "cancelled" || b.elevated() {
		t.Fatalf("provider error: %d %v", status, body)
	}

	// A provider without the setting: switched off while the flow is open.
	f = b.confirm()
	if _, err := e.rp.SetSecondFactor(ctx, stepUpProvider, false, nil); err != nil {
		t.Fatal(err)
	}
	b.requireRefused(f, "provider_disabled")
	e.requireAudit(t, store.OutcomeFailure, "provider_disabled")

	// A provider that accepts other values than the token carries.
	if _, err := e.rp.SetSecondFactor(ctx, stepUpProvider, true, []string{"hwk"}); err != nil {
		t.Fatal(err)
	}
	b.requireRefused(b.confirm(), "weak_method")

	// The same session succeeds once everything is in order, so the
	// refusals above are not an artefact of the setup.
	if _, err := e.rp.SetSecondFactor(ctx, stepUpProvider, true, nil); err != nil {
		t.Fatal(err)
	}
	f = b.confirm()
	if status, body := b.call(http.MethodPost, stepUpComplete, f.body()); status != http.StatusOK {
		t.Fatalf("control: %d %v", status, body)
	}
}

func testStepUpStateAndSession(t *testing.T, e *stepUpEnv) {
	const flowCookie = "herold_oidc_stepup"

	// A second use of a state.
	a := e.signedIn(t, e.email)
	e.idp.SetAMR("otp")
	f := a.confirm()
	a.requireRefused(f, "weak_method")
	e.idp.SetAMR("phr")
	a.setCookie(flowCookie, f.state)
	a.requireRefused(f, "expired")
	f = a.confirm()
	if status, body := a.call(http.MethodPost, stepUpComplete, f.body()); status != http.StatusOK {
		t.Fatalf("control: %d %v", status, body)
	}
	a.setCookie(flowCookie, f.state)
	if status, body := a.call(http.MethodPost, stepUpComplete, f.body()); status != http.StatusForbidden || body["reason"] != "expired" {
		t.Fatalf("second use: %d %v", status, body)
	}

	// Another browser: without the flow cookie the request is refused and
	// the flow stays open.
	a = e.signedIn(t, e.email)
	victim := e.signedIn(t, e.email)
	f = a.confirm()
	victim.requireRefused(f, "browser_mismatch")
	if a.elevated() {
		t.Fatal("elevated by another browser's request")
	}
	// Another session, even with the flow cookie.
	victim.setCookie(flowCookie, f.state)
	body := victim.requireRefused(f, "session_mismatch")
	if body["return_path"] != nil {
		t.Fatalf("another session learns the flow's data: %v", body)
	}
	if a.elevated() {
		t.Fatal("elevated by another session's request")
	}
	// That spent the state.
	a.requireRefused(f, "expired")

	// Another account's session.
	e.account(t, "intruder@stepup.example.test", store.PrincipalFlagAdmin)
	intruder := e.signedIn(t, "intruder@stepup.example.test")
	f = a.confirm()
	intruder.setCookie(flowCookie, f.state)
	intruder.requireRefused(f, "session_mismatch")

	// An expired state.
	a = e.signedIn(t, e.email)
	f = a.confirm()
	e.clk.Advance(6 * time.Minute)
	a.requireRefused(f, "expired")

	// Sign-out between start and completion.
	f = a.confirm()
	session, csrf := a.cookie("herold_public_session"), a.cookie("herold_public_csrf")
	if status, _ := a.call(http.MethodPost, "/api/v1/auth/logout", nil); status != http.StatusNoContent {
		t.Fatalf("logout: %d", status)
	}
	a.setCookie("herold_public_session", session)
	a.setCookie("herold_public_csrf", csrf)
	a.setCookie(flowCookie, f.state)
	if status, body := a.call(http.MethodPost, stepUpComplete, f.body()); status != http.StatusUnauthorized {
		t.Fatalf("complete after sign-out: %d %v", status, body)
	}
}

func testStepUpBegin(t *testing.T, e *stepUpEnv) {
	ctx := context.Background()
	b := e.signedIn(t, e.email)
	begin := func(b *stepUpBrowser, body map[string]any) (int, map[string]any) {
		return b.call(http.MethodPost, "/api/v1/auth/step-up/oidc/begin", body)
	}
	for _, path := range []string{"", "//evil.test", "https://evil.test/", `/\evil.test`, "javascript:alert(1)", "/a b", "/\nx", "admin/"} {
		status, body := begin(b, map[string]any{"provider_id": stepUpProvider, "mode": "redirect", "return_path": path})
		if status != http.StatusBadRequest {
			t.Fatalf("return_path %q: %d %v", path, status, body)
		}
	}
	if status, _ := begin(b, map[string]any{"provider_id": stepUpProvider, "mode": "frame"}); status != http.StatusBadRequest {
		t.Fatalf("unknown mode: %d", status)
	}

	// No link.
	e.account(t, "unlinked@stepup.example.test", store.PrincipalFlagAdmin)
	u := e.signedIn(t, "unlinked@stepup.example.test")
	status, body := begin(u, map[string]any{"provider_id": stepUpProvider, "mode": "popup"})
	if status != http.StatusForbidden || !strings.HasSuffix(body["type"].(string), "/step_up_unavailable") {
		t.Fatalf("begin without a link: %d %v", status, body)
	}
	// An admin without TOTP and without a second-factor provider is told to
	// enroll.
	status, body = u.call(http.MethodPost, "/api/v1/auth/step-up", map[string]any{"totp_code": "123456"})
	if status != http.StatusBadRequest || body["enroll_required"] != true {
		t.Fatalf("TOTP step-up without TOTP: %d %v", status, body)
	}

	// A provider without the setting.
	if _, err := e.rp.SetSecondFactor(ctx, stepUpProvider, false, nil); err != nil {
		t.Fatal(err)
	}
	status, body = begin(b, map[string]any{"provider_id": stepUpProvider, "mode": "popup"})
	if status != http.StatusForbidden || !strings.HasSuffix(body["type"].(string), "/step_up_unavailable") {
		t.Fatalf("begin at a provider without the setting: %d %v", status, body)
	}
	e.requireAudit(t, store.OutcomeFailure, "unavailable")
	_, me := b.call(http.MethodGet, "/api/v1/auth/me", nil)
	if got, _ := json.Marshal(me["step_up_methods"]); string(got) != `{"providers":[],"totp":false}` {
		t.Fatalf("step_up_methods = %s", got)
	}

	// Bearer callers confirm by TOTP.
	key := "hk_stepup_test_" + strconv.Itoa(int(e.pid))
	if _, err := e.st.Meta().InsertAPIKey(ctx, store.APIKey{
		PrincipalID: e.pid, Hash: protoadmin.HashAPIKey(key), Name: "k", ScopeJSON: `["admin"]`,
	}); err != nil {
		t.Fatal(err)
	}
	res, raw := e.browser(t).raw(http.MethodPost, "/api/v1/auth/step-up/oidc/begin",
		map[string]any{"provider_id": stepUpProvider, "mode": "popup"},
		map[string]string{"Authorization": "Bearer " + key})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bearer begin: %d %s", res.StatusCode, raw)
	}
}

// testStepUpSignIn: which sign-ins start elevated.
func testStepUpSignIn(t *testing.T, e *stepUpEnv) {
	ctx := context.Background()
	signIn := func() *stepUpBrowser {
		b := e.browser(t)
		status, body := b.call(http.MethodPost, "/api/v1/auth/oidc/begin", map[string]any{"provider_id": stepUpProvider})
		if status != http.StatusOK {
			t.Fatalf("begin sign-in: %d %v", status, body)
		}
		back := fakeoidc.FollowAuthorizeURL(t, body["auth_url"].(string))
		res, raw := b.raw(http.MethodGet, back.String(), nil, nil)
		if res.StatusCode != http.StatusFound || res.Header.Get("Location") != "/" {
			t.Fatalf("sign-in callback: %d %q %s", res.StatusCode, res.Header.Get("Location"), raw)
		}
		return b
	}
	check := func(name string, want bool) {
		t.Helper()
		if got := signIn().elevated(); got != want {
			t.Fatalf("%s: elevated = %v, want %v", name, got, want)
		}
	}

	check("fresh passkey sign-in", true)
	e.requireAudit(t, store.OutcomeSuccess, "")
	e.idp.SetSessionAuthTime(stepUpSubject, e.clk.Now().Add(-4*time.Minute))
	check("provider session of four minutes", true)
	e.idp.SetSessionAuthTime(stepUpSubject, e.clk.Now().Add(-6*time.Minute))
	check("older provider session", false)
	e.idp.SetSessionAuthTime(stepUpSubject, e.clk.Now())
	e.idp.SetAMR("otp")
	check("one-time code", false)
	e.idp.SetAMR()
	check("missing amr", false)
	e.idp.SetAMR("phr")
	e.idp.SetFault(fakeoidc.Fault{OmitAuthTime: true})
	check("missing auth_time", false)
	e.idp.SetFault(fakeoidc.Fault{})
	if _, err := e.rp.SetSecondFactor(ctx, stepUpProvider, false, nil); err != nil {
		t.Fatal(err)
	}
	check("provider without the setting", false)
}

// testStepUpGuardedOperations: a linked second factor puts the operations
// that create or remove a way to confirm behind elevation, and satisfies
// the admin grant.
func testStepUpGuardedOperations(t *testing.T, e *stepUpEnv) {
	b := e.signedIn(t, e.email)
	me := "/api/v1/principals/" + strconv.FormatUint(uint64(e.pid), 10)
	guarded := []struct {
		method, path string
		body         map[string]any
	}{
		{http.MethodPost, me + "/oidc-links/begin", map[string]any{"provider_id": stepUpProvider}},
		{http.MethodDelete, me + "/oidc-links/" + stepUpProvider, nil},
		{http.MethodPost, me + "/totp/enroll", nil},
		{http.MethodPost, me + "/totp/confirm", map[string]any{"code": "123456"}},
		{http.MethodPost, me + "/api-keys", map[string]any{"label": "x", "scope": []string{"admin"}, "allow_admin_scope": true}},
		{http.MethodPut, me + "/password", map[string]any{"current_password": stepUpPassword, "new_password": stepUpPassword + "-2"}},
	}
	for _, g := range guarded {
		status, body := b.call(g.method, g.path, g.body)
		if status != http.StatusForbidden || body["step_up_required"] != true {
			t.Fatalf("%s %s unelevated: %d %v, want step_up_required", g.method, g.path, status, body)
		}
	}

	f := b.confirm()
	if status, body := b.call(http.MethodPost, stepUpComplete, f.body()); status != http.StatusOK {
		t.Fatalf("complete: %d %v", status, body)
	}
	if status, body := b.call(http.MethodPost, me+"/totp/enroll", nil); status != http.StatusOK {
		t.Fatalf("enroll while elevated: %d %v", status, body)
	}

	// Granting the admin role (REQ-AUTH-44).
	target := e.account(t, "deputy@stepup.example.test", 0)
	path := "/api/v1/principals/" + strconv.FormatUint(uint64(target), 10)
	grant := map[string]any{"flags": []string{"admin"}}
	if status, body := b.call(http.MethodPatch, path, grant); status != http.StatusConflict {
		t.Fatalf("grant without a second factor: %d %v", status, body)
	}
	e.link(t, target, "deputy-subject")
	if status, body := b.call(http.MethodPatch, path, grant); status != http.StatusOK {
		t.Fatalf("grant with a linked second factor: %d %v", status, body)
	}

	// The provider setting is a super-admin's to change, and a refused
	// patch changes nothing.
	prov := "/api/v1/oidc/providers/" + stepUpProvider
	status, body := b.call(http.MethodPatch, prov, map[string]any{"second_factor_amr": []string{"a b"}})
	if status != http.StatusBadRequest {
		t.Fatalf("bad amr: %d %v", status, body)
	}
	deputy := e.signedIn(t, "deputy@stepup.example.test")
	e.idp.SetIdentity(fakeoidc.Identity{Subject: "deputy-subject"})
	f = deputy.confirm()
	if status, body := deputy.call(http.MethodPost, stepUpComplete, f.body()); status != http.StatusOK {
		t.Fatalf("deputy complete: %d %v", status, body)
	}
	if status, body := deputy.call(http.MethodPatch, prov, map[string]any{"second_factor": false}); status != http.StatusForbidden {
		t.Fatalf("setting changed by a non-super admin: %d %v", status, body)
	}
	status, body = b.call(http.MethodPatch, prov, map[string]any{"second_factor_amr": []string{"phr", "hwk"}})
	if status != http.StatusOK || body["second_factor"] != true {
		t.Fatalf("patch amr: %d %v", status, body)
	}
}
