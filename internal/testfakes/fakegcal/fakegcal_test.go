package fakegcal_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
)

func noRedirect() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func tokenCall(t *testing.T, s *fakegcal.Server, form url.Values) (int, map[string]any) {
	t.Helper()
	resp, err := http.PostForm(s.TokenURL(), form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func authorize(t *testing.T, s *fakegcal.Server, challenge string) string {
	t.Helper()
	q := url.Values{
		"client_id": {"cid"}, "redirect_uri": {"http://localhost/cb"}, "response_type": {"code"},
		"scope": {"https://www.googleapis.com/auth/calendar.events"}, "state": {"st1"},
		"access_type": {"offline"}, "prompt": {"consent"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"},
	}
	resp, err := noRedirect().Get(s.AuthURL() + "?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorize status %d", resp.StatusCode)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if loc.Query().Get("state") != "st1" {
		t.Fatalf("state not echoed: %s", loc)
	}
	return loc.Query().Get("code")
}

func TestOAuthFlow(t *testing.T) {
	s := fakegcal.New(t, fakegcal.Options{ClientID: "cid", ClientSecret: "sec"})
	verifier := "verifier-verifier-verifier-verifier-1234567"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	// Wrong verifier is refused.
	code := authorize(t, s, challenge)
	st, m := tokenCall(t, s, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {"http://localhost/cb"}, "client_id": {"cid"}, "client_secret": {"sec"}, "code_verifier": {"nope"}})
	if st != 400 || m["error"] != "invalid_grant" {
		t.Fatalf("bad verifier: %d %v", st, m)
	}

	code = authorize(t, s, challenge)
	st, m = tokenCall(t, s, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {"http://localhost/cb"}, "client_id": {"cid"}, "client_secret": {"sec"}, "code_verifier": {verifier}})
	if st != 200 {
		t.Fatalf("exchange: %d %v", st, m)
	}
	rt, _ := m["refresh_token"].(string)
	at, _ := m["access_token"].(string)
	if rt == "" || at == "" {
		t.Fatalf("missing tokens: %v", m)
	}
	// Code is single use.
	st, _ = tokenCall(t, s, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {"http://localhost/cb"}, "client_id": {"cid"}, "client_secret": {"sec"}, "code_verifier": {verifier}})
	if st != 400 {
		t.Fatalf("code reuse: %d", st)
	}
	// Wrong client secret.
	st, _ = tokenCall(t, s, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {"cid"}, "client_secret": {"bad"}})
	if st != 401 {
		t.Fatalf("bad secret: %d", st)
	}
	// Refresh.
	st, m = tokenCall(t, s, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {"cid"}, "client_secret": {"sec"}})
	if st != 200 || m["access_token"] == "" {
		t.Fatalf("refresh: %d %v", st, m)
	}
	// Revoke, then refresh fails.
	resp, err := http.PostForm(s.RevokeURL(), url.Values{"token": {rt}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("revoke: %d", resp.StatusCode)
	}
	st, m = tokenCall(t, s, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {"cid"}, "client_secret": {"sec"}})
	if st != 400 || m["error"] != "invalid_grant" {
		t.Fatalf("refresh after revoke: %d %v", st, m)
	}
}

func api(t *testing.T, method, u, token, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, u, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp.StatusCode, m
}

func TestEventsLifecycle(t *testing.T) {
	s := fakegcal.New(t, fakegcal.Options{})
	at := s.NewAccessToken()
	ev := s.BaseURL() + "/calendar/v3/calendars/primary/events"

	if st, _ := api(t, "POST", ev+"/import", "bogus", `{}`); st != 401 {
		t.Fatalf("bad token: %d", st)
	}
	st, m := api(t, "POST", ev+"/import", at, `{"iCalUID":"u1","summary":"A","start":{"date":"2026-12-01"},"end":{"date":"2026-12-02"}}`)
	if st != 200 {
		t.Fatalf("import: %d %v", st, m)
	}
	id := m["id"].(string)
	// Re-import of the same UID keeps the id.
	_, m2 := api(t, "POST", ev+"/import", at, `{"iCalUID":"u1","summary":"A2","start":{"date":"2026-12-01"},"end":{"date":"2026-12-02"}}`)
	if m2["id"] != id || len(s.Events()) != 1 {
		t.Fatalf("re-import: %v events=%d", m2, len(s.Events()))
	}
	st, m = api(t, "PATCH", ev+"/"+id, at, `{"summary":"B","location":null}`)
	if st != 200 || m["summary"] != "B" {
		t.Fatalf("patch: %d %v", st, m)
	}
	if st, _ := api(t, "PATCH", ev+"/missing", at, `{}`); st != 404 {
		t.Fatalf("patch missing: %d", st)
	}
	if st, _ := api(t, "DELETE", ev+"/"+id, at, ``); st != 204 {
		t.Fatalf("delete: %d", st)
	}
	if st, _ := api(t, "DELETE", ev+"/"+id, at, ``); st != 410 {
		t.Fatalf("delete twice: %d", st)
	}
	if len(s.Events()) != 0 {
		t.Fatal("event not removed")
	}

	// Failure injection.
	if st, _ := api(t, "POST", s.BaseURL()+"/_inject", at, `{"status":503,"count":1}`); st != 204 {
		t.Fatalf("inject: %d", st)
	}
	if st, _ := api(t, "GET", ev+"/x", at, ``); st != 503 {
		t.Fatalf("injected: %d", st)
	}
	if st, _ := api(t, "GET", ev+"/x", at, ``); st != 404 {
		t.Fatalf("after injection: %d", st)
	}

	s.RevokeAll()
	if st, _ := api(t, "GET", ev+"/x", at, ``); st != 401 {
		t.Fatalf("after RevokeAll: %d", st)
	}
}
