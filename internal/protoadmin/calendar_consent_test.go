package protoadmin_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/store"
)

// fakeIDToken builds an unsigned JWT carrying claims, as a token endpoint
// returns in id_token.
func fakeIDToken(t *testing.T, claims map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"RS256"}`)) + "." + enc(raw) + ".sig"
}

// calendarConsentEnv is a harness with a stub Google token endpoint whose
// id_token is chosen per test (empty for none).
type calendarConsentEnv struct {
	h       *harness
	pid     uint64
	key     string
	idToken *string
}

func newCalendarConsentEnv(t *testing.T, storedScope string) *calendarConsentEnv {
	t.Helper()
	return newCalendarConsentEnvWith(t, storedScope, stubCalendarPlugin{})
}

func newCalendarConsentEnvWith(t *testing.T, storedScope string, p protoadmin.CalendarPlugin) *calendarConsentEnv {
	t.Helper()
	e := &calendarConsentEnv{idToken: new(string)}
	tok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]any{
			"access_token": "at", "refresh_token": "rt", "expires_in": 3599,
			"scope": "openid email https://www.googleapis.com/auth/calendar.events https://www.googleapis.com/auth/calendar.calendarlist.readonly",
		}
		if *e.idToken != "" {
			resp["id_token"] = *e.idToken
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(tok.Close)
	e.h = newCalendarHarnessWith(t, p)
	e.pid, e.key = e.h.bootstrap("sa@example.com")
	body := calendarClientBody()
	body["token_url"] = tok.URL
	if storedScope != "" {
		body["scope"] = storedScope
	}
	if res, buf := e.h.doRequest("POST", "/api/v1/calendar/oauth-clients", e.key, body); res.StatusCode != http.StatusCreated {
		t.Fatalf("create client = %d: %s", res.StatusCode, buf)
	}
	return e
}

// consent runs begin and the callback and returns the callback's Location
// and the authorize URL's scope.
func (e *calendarConsentEnv) consent(t *testing.T) (location, scope string) {
	t.Helper()
	path := "/api/v1/principals/" + pidStr(e.pid) + "/calendar-grants/google/begin"
	res, buf := e.h.doRequest("POST", path, e.key, map[string]any{"return_url": "/#/mail"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("begin = %d: %s", res.StatusCode, buf)
	}
	var out struct {
		RedirectURL string `json:"redirect_url"`
	}
	if err := json.Unmarshal(buf, &out); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(out.RedirectURL)
	if err != nil {
		t.Fatal(err)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	cb, _ := e.h.doRequestRaw(noFollow, "GET", "/api/v1/calendar-grants/google/callback?code=c&state="+url.QueryEscape(u.Query().Get("state")))
	return cb.Header.Get("Location"), u.Query().Get("scope")
}

func TestCalendarConsent_ScopeAlwaysIncludesOpenIDEmail(t *testing.T) {
	cases := []struct{ name, stored, want string }{
		{"calendar scope only", "https://www.googleapis.com/auth/calendar.events",
			"https://www.googleapis.com/auth/calendar.events openid email " + calendargrant.ScopeCalendarList},
		{"already complete", "openid email https://www.googleapis.com/auth/calendar.events " + calendargrant.ScopeCalendarList,
			"openid email https://www.googleapis.com/auth/calendar.events " + calendargrant.ScopeCalendarList},
		{"partly present, duplicated", "email x email", "email x openid " + calendargrant.ScopeCalendarList},
		{"default", "", "openid email https://www.googleapis.com/auth/calendar.events " + calendargrant.ScopeCalendarList},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newCalendarConsentEnv(t, c.stored)
			_, scope := e.consent(t)
			if scope != c.want {
				t.Fatalf("scope = %q, want %q", scope, c.want)
			}
		})
	}
}

func TestCalendarConsent_CallbackStoresAccountEmail(t *testing.T) {
	e := newCalendarConsentEnv(t, "")
	*e.idToken = fakeIDToken(t, map[string]any{"email": "me@gmail.example.test", "email_verified": true})
	loc, _ := e.consent(t)
	if !strings.Contains(loc, "calendar_grant=connected") {
		t.Fatalf("location = %q, want connected", loc)
	}
	g, err := e.h.Store().GetCalendarGrant(context.Background(), store.PrincipalID(e.pid), store.CalendarProviderGoogle)
	if err != nil || g.AccountEmail != "me@gmail.example.test" || g.Status != store.CalendarGrantStatusActive {
		t.Fatalf("grant = %+v err=%v", g, err)
	}
	res, buf := e.h.doRequest("GET", "/api/v1/principals/"+pidStr(e.pid)+"/calendar-grants", e.key, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(buf), `"status":"active"`) {
		t.Fatalf("list = %d: %s", res.StatusCode, buf)
	}
}

func TestCalendarConsent_TokenResponseWithoutEmailIsAFailure(t *testing.T) {
	cases := []struct {
		name    string
		idToken func(t *testing.T) string
	}{
		{"no id_token", func(*testing.T) string { return "" }},
		{"malformed", func(*testing.T) string { return "not-a-jwt" }},
		{"no email claim", func(t *testing.T) string { return fakeIDToken(t, map[string]any{"sub": "1"}) }},
		{"unverified", func(t *testing.T) string {
			return fakeIDToken(t, map[string]any{"email": "me@gmail.example.test", "email_verified": false})
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newCalendarConsentEnv(t, "")
			*e.idToken = c.idToken(t)
			loc, _ := e.consent(t)
			if !strings.Contains(loc, "calendar_grant=no_account_email") {
				t.Fatalf("location = %q, want no_account_email", loc)
			}
			_, err := e.h.Store().GetCalendarGrant(context.Background(), store.PrincipalID(e.pid), store.CalendarProviderGoogle)
			if !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("grant stored despite the failure: err=%v", err)
			}
		})
	}
}

// TestCalendarGrants_GrantWithoutEmailNeedsConsent: a grant stored before the
// account address was collected is listed as needs-consent and the events
// endpoint answers 409 needs_consent for it; a grant with an address passes
// the check.
func TestCalendarGrants_GrantWithoutEmailNeedsConsent(t *testing.T) {
	e := newCalendarConsentEnv(t, "")
	ctx := context.Background()
	pid := store.PrincipalID(e.pid)
	if err := e.h.Store().UpsertCalendarGrant(ctx, store.CalendarGrant{
		PrincipalID: pid, Provider: store.CalendarProviderGoogle,
		RefreshTokenSealed: []byte("sealed"), Status: store.CalendarGrantStatusActive,
		Scope: calendargrant.ScopeCalendarList,
	}); err != nil {
		t.Fatal(err)
	}
	list := "/api/v1/principals/" + pidStr(e.pid) + "/calendar-grants"
	res, buf := e.h.doRequest("GET", list, e.key, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(buf), `"status":"needs-consent"`) {
		t.Fatalf("list = %d: %s", res.StatusCode, buf)
	}
	add := list + "/google/events"
	body := map[string]any{"email_id": "1", "part_id": "1"}
	res, buf = e.h.doRequest("POST", add, e.key, body)
	if res.StatusCode != http.StatusConflict || !strings.Contains(string(buf), "needs_consent") {
		t.Fatalf("add without email = %d: %s", res.StatusCode, buf)
	}

	if err := e.h.Store().UpsertCalendarGrant(ctx, store.CalendarGrant{
		PrincipalID: pid, Provider: store.CalendarProviderGoogle,
		RefreshTokenSealed: []byte("sealed"), Status: store.CalendarGrantStatusActive,
		Scope:        calendargrant.ScopeCalendarList,
		AccountEmail: "me@gmail.example.test",
	}); err != nil {
		t.Fatal(err)
	}
	res, buf = e.h.doRequest("GET", list, e.key, nil)
	if !strings.Contains(string(buf), `"status":"active"`) {
		t.Fatalf("list with email = %d: %s", res.StatusCode, buf)
	}
	res, buf = e.h.doRequest("POST", add, e.key, body)
	if res.StatusCode == http.StatusConflict {
		t.Fatalf("add with email = 409: %s", buf)
	}
}

// TestCalendarGrants_GrantWithoutListScopeNeedsConsent: a grant whose stored
// scope lacks the calendar list scope is listed as needs-consent and the
// events endpoint answers 409 needs_consent for it.
func TestCalendarGrants_GrantWithoutListScopeNeedsConsent(t *testing.T) {
	e := newCalendarConsentEnv(t, "")
	ctx := context.Background()
	pid := store.PrincipalID(e.pid)
	g := store.CalendarGrant{
		PrincipalID: pid, Provider: store.CalendarProviderGoogle,
		RefreshTokenSealed: []byte("sealed"), Status: store.CalendarGrantStatusActive,
		AccountEmail: "me@gmail.example.test",
		Scope:        "openid email https://www.googleapis.com/auth/calendar.events",
	}
	if err := e.h.Store().UpsertCalendarGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	list := "/api/v1/principals/" + pidStr(e.pid) + "/calendar-grants"
	res, buf := e.h.doRequest("GET", list, e.key, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(buf), `"status":"needs-consent"`) {
		t.Fatalf("list = %d: %s", res.StatusCode, buf)
	}
	res, buf = e.h.doRequest("POST", list+"/google/events", e.key, map[string]any{"email_id": "1", "part_id": "1"})
	if res.StatusCode != http.StatusConflict || !strings.Contains(string(buf), "needs_consent") {
		t.Fatalf("add = %d: %s", res.StatusCode, buf)
	}

	g.Scope += " " + calendargrant.ScopeCalendarList
	if err := e.h.Store().UpsertCalendarGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	res, buf = e.h.doRequest("GET", list, e.key, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(buf), `"status":"active"`) {
		t.Fatalf("list with the scope = %d: %s", res.StatusCode, buf)
	}
}
