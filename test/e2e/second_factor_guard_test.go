package e2e

// second_factor_guard_test.go: an admin keeps a second factor through every
// change, and a change that withdraws a provider's standing ends what the
// provider confirmed (re #628, REQ-AUTH-44, REQ-AUTH-83). SQLite and
// Postgres.

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/hanshuebner/herold/internal/directoryoidc"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/testfakes/fakeoidc"
	"github.com/hanshuebner/herold/test/e2e/fixtures"
)

const otherProvider = "Office"

func principalPath(pid store.PrincipalID) string {
	return "/api/v1/principals/" + strconv.FormatUint(uint64(pid), 10)
}

// elevate confirms b at the provider.
func (b *stepUpBrowser) elevate() {
	b.t.Helper()
	f := b.confirm()
	if status, body := b.call(http.MethodPost, stepUpComplete, f.body()); status != http.StatusOK {
		b.t.Fatalf("complete: %d %v", status, body)
	}
}

// adminKey inserts an API key of pid with the given scope and returns the
// Authorization header.
func (e *stepUpEnv) adminKey(t *testing.T, pid store.PrincipalID, name, scope string, oneShot bool) map[string]string {
	t.Helper()
	key := "hk_guard_" + name + "_" + strconv.Itoa(int(pid))
	if _, err := e.st.Meta().InsertAPIKey(context.Background(), store.APIKey{
		PrincipalID: pid, Hash: protoadmin.HashAPIKey(key), Name: name, ScopeJSON: scope, OneShot: oneShot,
	}); err != nil {
		t.Fatalf("InsertAPIKey: %v", err)
	}
	return map[string]string{"Authorization": "Bearer " + key}
}

// addProvider registers a further provider on the same fake.
func (e *stepUpEnv) addProvider(t *testing.T, name string, secondFactor bool) {
	t.Helper()
	p, err := e.st.Meta().GetOIDCProvider(context.Background(), stepUpProvider)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.rp.AddProvider(context.Background(), directoryoidc.ProviderConfig{
		Name: name, IssuerURL: p.IssuerURL, ClientID: p.ClientID,
		ClientSecretRef: p.ClientSecretRef, SecondFactor: secondFactor,
	}); err != nil {
		t.Fatalf("AddProvider %s: %v", name, err)
	}
}

func (e *stepUpEnv) linkAt(t *testing.T, provider string, pid store.PrincipalID, subject string) {
	t.Helper()
	if err := e.st.Meta().LinkOIDC(context.Background(), store.OIDCLink{
		PrincipalID: pid, ProviderName: provider, Subject: subject,
	}); err != nil {
		t.Fatalf("LinkOIDC: %v", err)
	}
}

// requireStranded checks a 409 that names want.
func requireStranded(t *testing.T, status int, body map[string]any, want string) {
	t.Helper()
	if status != http.StatusConflict || !strings.HasSuffix(body["type"].(string), "/admin_second_factor_required") {
		t.Fatalf("got %d %v, want 409 admin_second_factor_required", status, body)
	}
	accounts, _ := body["accounts"].([]any)
	if len(accounts) != 1 || accounts[0].(map[string]any)["email"] != want {
		t.Fatalf("accounts = %v, want %s", accounts, want)
	}
}

func TestSecondFactorGuard(t *testing.T) {
	fixtures.Run(t, func(t *testing.T, newStore fixtures.BackendFactory) {
		run := func(name string, fn func(t *testing.T, e *stepUpEnv)) {
			t.Run(name, func(t *testing.T) {
				fn(t, newStepUpEnv(t, fixtures.Prepare(t, newStore)))
			})
		}
		run("refused_changes", testGuardRefusedChanges)
		run("totp_disable", testGuardTOTPDisable)
		run("concurrent", testGuardConcurrentRemovals)
		run("elevations_end", testGuardElevationsEnd)
		run("changes_during_exchange", testGuardChangesDuringExchange)
		run("counting_filter", testGuardCountingFilter)
		run("link_prompt", testGuardLinkPrompt)
		run("recovery_key", testGuardRecoveryKey)
	})
}

// testGuardRefusedChanges: each way of taking the one second factor of an
// admin away answers 409 and changes nothing.
func testGuardRefusedChanges(t *testing.T, e *stepUpEnv) {
	b := e.signedIn(t, e.email)
	b.elevate()
	// The API key of a second super-admin.
	second := e.account(t, "cli@stepup.example.test", store.PrincipalFlagAdmin|store.PrincipalFlagSuperAdmin)
	cli := e.adminKey(t, second, "cli", `["admin"]`, false)
	prov := "/api/v1/oidc/providers/" + stepUpProvider
	changes := []struct {
		name, method, path string
		body               any
	}{
		{"setting off", http.MethodPatch, prov, map[string]any{"second_factor": false}},
		{"setting off with auto provision", http.MethodPatch, prov,
			map[string]any{"second_factor": false, "auto_provision": true, "auto_provision_domain": "stepup.example.test"}},
		{"amr dropped", http.MethodPatch, prov, map[string]any{"second_factor_amr": []string{"nobody-can"}}},
		{"provider deleted", http.MethodDelete, prov, nil},
		{"link removed", http.MethodDelete, principalPath(e.pid) + "/oidc-links/" + stepUpProvider, nil},
	}
	for _, c := range changes {
		status, body := b.call(c.method, c.path, c.body)
		t.Log(c.name)
		requireStranded(t, status, body, e.email)
		res, raw := e.browser(t).raw(c.method, c.path, c.body, cli)
		if res.StatusCode != http.StatusConflict {
			t.Fatalf("%s with an API key: %d %s", c.name, res.StatusCode, raw)
		}
	}
	p, err := e.st.Meta().GetOIDCProvider(context.Background(), stepUpProvider)
	if err != nil || !p.SecondFactor || p.AutoProvision || len(p.SecondFactorAMR) != 1 || p.SecondFactorAMR[0] != "phr" {
		t.Fatalf("provider changed by a refused request: %+v %v", p, err)
	}
	links, err := e.st.Meta().ListOIDCLinksByPrincipal(context.Background(), e.pid)
	if err != nil || len(links) != 1 {
		t.Fatalf("links = %v %v", links, err)
	}
	if !b.elevated() {
		t.Fatal("a refused change ended the elevation")
	}
	// Widening the accepted values takes nothing away.
	if status, body := b.call(http.MethodPatch, prov, map[string]any{"second_factor_amr": []string{"phr", "hwk"}}); status != http.StatusOK {
		t.Fatalf("widening: %d %v", status, body)
	}

	// With a second counting provider the first may go.
	e.addProvider(t, otherProvider, true)
	e.linkAt(t, otherProvider, e.pid, "office-subject")
	if status, body := b.call(http.MethodDelete, principalPath(e.pid)+"/oidc-links/"+otherProvider, nil); status != http.StatusNoContent {
		t.Fatalf("unlink one of two: %d %v", status, body)
	}
}

// enrollTOTP enrols and confirms TOTP over b and returns the secret.
func (e *stepUpEnv) enrollTOTP(t *testing.T, b *stepUpBrowser, pid store.PrincipalID, header map[string]string) {
	t.Helper()
	res, raw := b.raw(http.MethodPost, principalPath(pid)+"/totp/enroll", nil, header)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("enroll: %d %s", res.StatusCode, raw)
	}
	var enrolled struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(raw, &enrolled); err != nil || enrolled.Secret == "" {
		t.Fatalf("enroll body: %s", raw)
	}
	secret := enrolled.Secret
	code, err := totp.GenerateCode(secret, e.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	res, raw = b.raw(http.MethodPost, principalPath(pid)+"/totp/confirm", map[string]any{"code": code}, header)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("confirm: %d %s", res.StatusCode, raw)
	}
}

func testGuardTOTPDisable(t *testing.T, e *stepUpEnv) {
	b := e.signedIn(t, e.email)
	b.elevate()
	// An admin with TOTP only.
	only := e.account(t, "totponly@stepup.example.test", store.PrincipalFlagAdmin)
	e.enrollTOTP(t, b, only, nil)
	disable := map[string]any{"current_password": stepUpPassword}
	status, body := b.call(http.MethodDelete, principalPath(only)+"/totp", disable)
	requireStranded(t, status, body, "totponly@stepup.example.test")
	// With a counting link as well, TOTP may go.
	e.enrollTOTP(t, b, e.pid, nil)
	if status, body := b.call(http.MethodDelete, principalPath(e.pid)+"/totp", disable); status != http.StatusNoContent {
		t.Fatalf("disable TOTP beside a counting link: %d %v", status, body)
	}
	// And without the admin role nothing is protected.
	plain := e.account(t, "plain@stepup.example.test", 0)
	e.enrollTOTP(t, b, plain, nil)
	if status, body := b.call(http.MethodDelete, principalPath(plain)+"/totp", disable); status != http.StatusNoContent {
		t.Fatalf("disable TOTP of a non-admin: %d %v", status, body)
	}
}

// testGuardConcurrentRemovals: of two removals that are each allowed alone,
// one is refused.
func testGuardConcurrentRemovals(t *testing.T, e *stepUpEnv) {
	e.addProvider(t, otherProvider, true)
	b := e.signedIn(t, e.email)
	b.elevate()
	for round := 0; round < 8; round++ {
		pid := e.account(t, "race"+strconv.Itoa(round)+"@stepup.example.test", store.PrincipalFlagAdmin)
		e.linkAt(t, stepUpProvider, pid, "race-a-"+strconv.Itoa(round))
		e.linkAt(t, otherProvider, pid, "race-b-"+strconv.Itoa(round))
		var wg sync.WaitGroup
		status := make([]int, 2)
		for i, provider := range []string{stepUpProvider, otherProvider} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				status[i], _ = b.call(http.MethodDelete, principalPath(pid)+"/oidc-links/"+provider, nil)
			}()
		}
		wg.Wait()
		links, err := e.st.Meta().ListOIDCLinksByPrincipal(context.Background(), pid)
		if err != nil || len(links) != 1 || status[0]+status[1] != http.StatusNoContent+http.StatusConflict {
			t.Fatalf("round %d: status %v, links %v, %v", round, status, links, err)
		}
	}
}

// giveTOTP enrols TOTP for pid through the directory.
func (e *stepUpEnv) giveTOTP(t *testing.T, pid store.PrincipalID) {
	t.Helper()
	ctx := context.Background()
	secret, _, err := e.dir.EnrollTOTP(ctx, pid)
	if err != nil {
		t.Fatalf("EnrollTOTP: %v", err)
	}
	code, err := totp.GenerateCode(secret, e.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := e.dir.ConfirmTOTP(ctx, pid, code); err != nil {
		t.Fatalf("ConfirmTOTP: %v", err)
	}
	if e.totpSecrets == nil {
		e.totpSecrets = map[store.PrincipalID]string{}
	}
	e.totpSecrets[pid] = secret
}

// signedInTOTP returns a browser signed in with password and TOTP code.
func (e *stepUpEnv) signedInTOTP(t *testing.T, email string, pid store.PrincipalID) *stepUpBrowser {
	t.Helper()
	// A code is accepted once.
	e.clk.Advance(31 * time.Second)
	code, err := totp.GenerateCode(e.totpSecrets[pid], e.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	b := e.browser(t)
	status, body := b.call(http.MethodPost, "/api/v1/auth/login",
		map[string]any{"email": email, "password": stepUpPassword, "totp_code": code})
	if status != http.StatusOK {
		t.Fatalf("login: %d %v", status, body)
	}
	return b
}

// testGuardElevationsEnd: switching the setting off, dropping a value,
// unlinking and deleting the provider end the elevations that came from
// that provider, and only those.
func testGuardElevationsEnd(t *testing.T, e *stepUpEnv) {
	user := e.account(t, "deputy@stepup.example.test", store.PrincipalFlagAdmin|store.PrincipalFlagSuperAdmin)
	e.giveTOTP(t, user)
	e.link(t, user, "deputy-subject")
	e.idp.SetIdentity(fakeoidc.Identity{Subject: "deputy-subject"})
	prov := "/api/v1/oidc/providers/" + stepUpProvider

	// The account that makes the changes confirms with a TOTP code.
	e.addProvider(t, otherProvider, true)
	e.linkAt(t, otherProvider, e.pid, stepUpSubject)
	actor := e.adminKey(t, e.pid, "actor", `["admin"]`, false)
	act := func(method, path string, body any, want int) {
		t.Helper()
		res, raw := e.browser(t).raw(method, path, body, actor)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, raw)
		}
	}
	// fresh returns a session elevated by the provider.
	fresh := func() *stepUpBrowser {
		t.Helper()
		b := e.signedInTOTP(t, "deputy@stepup.example.test", user)
		b.elevate()
		if !b.elevated() {
			t.Fatal("not elevated")
		}
		return b
	}

	// A session elevated by a TOTP code keeps its elevation throughout.
	byCode := e.signedInTOTP(t, "deputy@stepup.example.test", user)
	b := fresh()
	act(http.MethodPatch, prov, map[string]any{"second_factor_amr": []string{"phr", "hwk"}}, http.StatusOK)
	if !b.elevated() {
		t.Fatal("widening ended the elevation")
	}
	act(http.MethodPatch, prov, map[string]any{"second_factor_amr": []string{"phr"}}, http.StatusOK)
	if b.elevated() {
		t.Fatal("elevation survives a dropped value")
	}
	b = fresh()
	act(http.MethodPatch, prov, map[string]any{"second_factor": false}, http.StatusOK)
	if b.elevated() {
		t.Fatal("elevation survives the setting being switched off")
	}
	act(http.MethodPatch, prov, map[string]any{"second_factor": true}, http.StatusOK)
	b = fresh()
	act(http.MethodDelete, principalPath(user)+"/oidc-links/"+stepUpProvider, nil, http.StatusNoContent)
	if b.elevated() {
		t.Fatal("elevation survives the unlink")
	}
	e.link(t, user, "deputy-subject")
	b = fresh()
	act(http.MethodDelete, prov, nil, http.StatusNoContent)
	if b.elevated() {
		t.Fatal("elevation survives the provider's removal")
	}
	if !byCode.elevated() {
		t.Fatal("an elevation from a TOTP code ended")
	}
}

// testGuardChangesDuringExchange: what happens between the start of a code
// exchange and its answer decides too.
func testGuardChangesDuringExchange(t *testing.T, e *stepUpEnv) {
	ctx := context.Background()
	e.giveTOTP(t, e.pid)
	actor := e.adminKey(t, e.pid, "actor", `["admin"]`, false)
	prov := "/api/v1/oidc/providers/" + stepUpProvider
	during := func(name string, act func(b *stepUpBrowser), wantStatus int, reason string) {
		t.Helper()
		b := e.signedInTOTP(t, e.email, e.pid)
		f := b.confirm()
		e.idp.SetTokenHook(func() { act(b) })
		status, body := b.call(http.MethodPost, stepUpComplete, f.body())
		e.idp.SetTokenHook(nil)
		if status != wantStatus || (reason != "" && body["reason"] != reason) {
			t.Fatalf("%s: %d %v", name, status, body)
		}
		rows, err := e.st.Meta().ListSessionsByPrincipal(ctx, e.pid, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if el, err := e.st.Meta().GetActiveElevation(ctx, row.SessionID, e.clk.Now().UnixMicro()); err == nil && el.Provider != "" {
				t.Fatalf("%s: an elevation from the provider exists", name)
			}
		}
	}

	during("sign-out", func(b *stepUpBrowser) {
		// A second client with the same cookies signs out.
		other := e.browser(t)
		for _, n := range []string{"herold_public_session", "herold_public_csrf"} {
			other.setCookie(n, b.cookie(n))
		}
		if status, body := other.call(http.MethodPost, "/api/v1/auth/logout", nil); status != http.StatusNoContent {
			t.Errorf("logout: %d %v", status, body)
		}
	}, http.StatusForbidden, "session_mismatch")

	// "Sign out from another device" leaves a tombstoned row.
	during("revocation", func(b *stepUpBrowser) {
		if err := e.st.Meta().TombstoneSession(ctx, b.cookie("herold_public_csrf"), e.pid,
			e.clk.Now().UnixMicro(), time.Hour.Microseconds()); err != nil {
			t.Errorf("TombstoneSession: %v", err)
		}
	}, http.StatusForbidden, "session_mismatch")

	during("setting switched off", func(*stepUpBrowser) {
		res, raw := e.browser(t).raw(http.MethodPatch, prov, map[string]any{"second_factor": false}, actor)
		if res.StatusCode != http.StatusOK {
			t.Errorf("patch: %d %s", res.StatusCode, raw)
		}
	}, http.StatusForbidden, "provider_disabled")
}

// testGuardCountingFilter: a link counts only at a provider with the
// setting.
func testGuardCountingFilter(t *testing.T, e *stepUpEnv) {
	e.addProvider(t, otherProvider, false)
	e.linkAt(t, otherProvider, e.pid, "office-subject")
	plain := e.account(t, "office@stepup.example.test", store.PrincipalFlagAdmin)
	e.linkAt(t, otherProvider, plain, "office-only")

	methods := func(email string) []any {
		b := e.signedIn(t, email)
		_, me := b.call(http.MethodGet, "/api/v1/auth/me", nil)
		return me["step_up_methods"].(map[string]any)["providers"].([]any)
	}
	got := methods(e.email)
	if len(got) != 1 || got[0].(map[string]any)["id"] != stepUpProvider {
		t.Fatalf("providers = %v, want %s only", got, stepUpProvider)
	}
	if got := methods("office@stepup.example.test"); len(got) != 0 {
		t.Fatalf("providers of an account linked to a non-counting provider = %v", got)
	}
	// The non-counting link gives the account nothing to fall back on.
	b := e.signedIn(t, e.email)
	b.elevate()
	status, body := b.call(http.MethodDelete, principalPath(e.pid)+"/oidc-links/"+stepUpProvider, nil)
	requireStranded(t, status, body, e.email)
	status, body = b.call(http.MethodPost, "/api/v1/auth/step-up/oidc/begin",
		map[string]any{"provider_id": otherProvider, "mode": "popup"})
	if status != http.StatusForbidden {
		t.Fatalf("begin at a non-counting provider: %d %v", status, body)
	}
}

// testGuardLinkPrompt: a link flow asks the provider to authenticate anew.
func testGuardLinkPrompt(t *testing.T, e *stepUpEnv) {
	e.account(t, "new@stepup.example.test", 0)
	e.addProvider(t, otherProvider, false)
	b := e.signedIn(t, "new@stepup.example.test")
	_, me := b.call(http.MethodGet, "/api/v1/auth/me", nil)
	pid := store.PrincipalID(me["principal_id"].(float64))
	status, body := b.call(http.MethodPost, principalPath(pid)+"/oidc-links/begin", map[string]any{"provider_id": otherProvider})
	if status != http.StatusOK {
		t.Fatalf("begin link: %d %v", status, body)
	}
	if !strings.Contains(body["auth_url"].(string), "prompt=login") {
		t.Fatalf("auth_url = %s", body["auth_url"])
	}

	// A sign-in whose auth_time lies in the future starts unelevated.
	e.idp.SetSessionAuthTime(stepUpSubject, e.clk.Now().Add(time.Hour))
	s := e.browser(t)
	_, begin := s.call(http.MethodPost, "/api/v1/auth/oidc/begin", map[string]any{"provider_id": stepUpProvider})
	back := fakeoidc.FollowAuthorizeURL(t, begin["auth_url"].(string))
	if res, raw := s.raw(http.MethodGet, back.String(), nil, nil); res.StatusCode != http.StatusFound {
		t.Fatalf("sign-in: %d %s", res.StatusCode, raw)
	}
	if s.elevated() {
		t.Fatal("a future auth_time elevates")
	}
}

// testGuardRecoveryKey: the one-shot key of "herold recover" enrols TOTP
// for an admin whose provider cannot be reached; an ordinary key does not.
func testGuardRecoveryKey(t *testing.T, e *stepUpEnv) {
	ordinary := e.adminKey(t, e.pid, "ordinary", `["mail.send"]`, false)
	res, raw := e.browser(t).raw(http.MethodPost, principalPath(e.pid)+"/totp/enroll", nil, ordinary)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("enroll with an ordinary key: %d %s", res.StatusCode, raw)
	}
	recovery := e.adminKey(t, e.pid, "recovery", `["mail.send"]`, true)
	e.enrollTOTP(t, e.browser(t), e.pid, recovery)
	// With TOTP in place the provider may go.
	cli := e.adminKey(t, e.pid, "cli", `["admin"]`, false)
	res, raw = e.browser(t).raw(http.MethodDelete, "/api/v1/oidc/providers/"+stepUpProvider, nil, cli)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("delete after recovery: %d %s", res.StatusCode, raw)
	}
}
