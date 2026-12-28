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
	st, m := api(t, "POST", ev+"/import", at, `{"iCalUID":"u1","summary":"A","organizer":{"email":"USER@gmail.example"},"start":{"date":"2026-12-01"},"end":{"date":"2026-12-02"}}`)
	if st != 200 {
		t.Fatalf("import: %d %v", st, m)
	}
	id := m["id"].(string)
	// Re-import of the same UID keeps the id.
	_, m2 := api(t, "POST", ev+"/import", at, `{"iCalUID":"u1","summary":"A2","attendees":[{"email":"user@gmail.example"}],"start":{"date":"2026-12-01"},"end":{"date":"2026-12-02"}}`)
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

func TestImportEnforcesOwnerRule(t *testing.T) {
	s := fakegcal.New(t, fakegcal.Options{UserEmail: "Me@Gmail.example"})
	if s.AccountEmail() != "Me@Gmail.example" {
		t.Fatalf("AccountEmail = %q", s.AccountEmail())
	}
	at := s.NewAccessToken()
	ev := s.BaseURL() + "/calendar/v3/calendars/primary/events/import"
	times := `"start":{"date":"2026-12-01"},"end":{"date":"2026-12-02"}`

	// Neither organizer nor attendee: Google's 400, in Google's error shape.
	st, m := api(t, "POST", ev, at, `{"iCalUID":"u1","organizer":{"email":"o@example.org"},"attendees":[{"email":"alice@example.local"}],`+times+`}`)
	if st != 400 {
		t.Fatalf("status = %d %v", st, m)
	}
	e, _ := m["error"].(map[string]any)
	if e["message"] != fakegcal.ImportOwnerMessage || e["code"].(float64) != 400 || e["errors"] == nil {
		t.Fatalf("error body = %v", m)
	}
	if len(s.Events()) != 0 {
		t.Fatal("rejected event stored")
	}

	// Attendee (case-insensitive, mailto: stripped) and organizer are accepted.
	for i, body := range []string{
		`{"iCalUID":"u2","attendees":[{"email":"mailto:me@gmail.EXAMPLE"}],` + times + `}`,
		`{"iCalUID":"u3","organizer":{"email":"ME@gmail.example"},` + times + `}`,
	} {
		if st, m := api(t, "POST", ev, at, body); st != 200 {
			t.Fatalf("case %d: %d %v", i, st, m)
		}
	}

	// A token for another account is judged against that account.
	other := s.NewAccessTokenFor("other@example.org")
	if st, _ := api(t, "POST", ev, other, `{"iCalUID":"u4","attendees":[{"email":"me@gmail.example"}],`+times+`}`); st != 400 {
		t.Fatalf("other account: %d", st)
	}
}

func TestTokenEndpointIssuesIDTokenForOpenID(t *testing.T) {
	s := fakegcal.New(t, fakegcal.Options{UserEmail: "me@gmail.example"})
	exchange := func(scope string) map[string]any {
		q := url.Values{
			"client_id": {"cid"}, "redirect_uri": {"http://localhost/cb"}, "response_type": {"code"},
			"scope": {scope}, "access_type": {"offline"},
		}
		resp, err := noRedirect().Get(s.AuthURL() + "?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		loc, _ := url.Parse(resp.Header.Get("Location"))
		st, m := tokenCall(t, s, url.Values{"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")},
			"redirect_uri": {"http://localhost/cb"}, "client_id": {"cid"}})
		if st != 200 {
			t.Fatalf("exchange: %d %v", st, m)
		}
		return m
	}

	m := exchange("openid email https://www.googleapis.com/auth/calendar.events")
	idt, _ := m["id_token"].(string)
	parts := strings.Split(idt, ".")
	if len(parts) != 3 || parts[2] != "" {
		t.Fatalf("id_token = %q", idt)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatal(err)
	}
	if claims["email"] != "me@gmail.example" || claims["email_verified"] != true || claims["aud"] != "cid" {
		t.Fatalf("claims = %v", claims)
	}

	if m := exchange("https://www.googleapis.com/auth/calendar.events"); m["id_token"] != nil {
		t.Fatalf("id_token without openid scope: %v", m["id_token"])
	}
}

func TestPatchRefusedForNonOrganizer(t *testing.T) {
	s := fakegcal.New(t, fakegcal.Options{UserEmail: "me@gmail.example"})
	at := s.NewAccessToken()
	ev := s.BaseURL() + "/calendar/v3/calendars/primary/events"
	times := `"start":{"date":"2026-12-01"},"end":{"date":"2026-12-02"}`

	st, m := api(t, "POST", ev+"/import", at, `{"iCalUID":"u1","summary":"A","organizer":{"email":"org@example.org"},"attendees":[{"email":"me@gmail.example"}],`+times+`}`)
	if st != 200 {
		t.Fatalf("import: %d %v", st, m)
	}
	id := m["id"].(string)

	st, m = api(t, "PATCH", ev+"/"+id, at, `{"summary":"B"}`)
	if st != 403 {
		t.Fatalf("patch of a third-party event: %d %v", st, m)
	}
	e, _ := m["error"].(map[string]any)
	errs, _ := e["errors"].([]any)
	if e["message"] != fakegcal.NonOrganizerMessage || len(errs) != 1 ||
		errs[0].(map[string]any)["reason"] != "forbiddenForNonOrganizer" {
		t.Fatalf("error body = %v", m)
	}
	if got := s.Events()[0].Body["summary"]; got != "A" {
		t.Fatalf("refused patch changed the event: %v", got)
	}

	// A repeated import of the iCalUID updates the same copy.
	st, m = api(t, "POST", ev+"/import", at, `{"iCalUID":"u1","summary":"C","sequence":3,"organizer":{"email":"org@example.org"},"attendees":[{"email":"me@gmail.example"}],`+times+`}`)
	if st != 200 || m["id"] != id || m["summary"] != "C" || len(s.Events()) != 1 {
		t.Fatalf("re-import: %d %v events=%d", st, m, len(s.Events()))
	}

	// The organizer's own account may patch.
	st, m = api(t, "POST", ev+"/import", at, `{"iCalUID":"u2","organizer":{"email":"ME@gmail.example"},`+times+`}`)
	if st != 200 {
		t.Fatalf("import own: %d %v", st, m)
	}
	if st, m := api(t, "PATCH", ev+"/"+m["id"].(string), at, `{"summary":"D"}`); st != 200 {
		t.Fatalf("patch own: %d %v", st, m)
	}

	// Injection carries a caller-chosen reason.
	if st, _ := api(t, "POST", s.BaseURL()+"/_inject", at, `{"status":403,"reason":"somethingElse"}`); st != 204 {
		t.Fatal("inject")
	}
	st, m = api(t, "GET", ev+"/x", at, ``)
	e, _ = m["error"].(map[string]any)
	if st != 403 || e["errors"].([]any)[0].(map[string]any)["reason"] != "somethingElse" {
		t.Fatalf("injected: %d %v", st, m)
	}
}

// Stored events keep every attendee's responseStatus through import and
// patch, and the inspection endpoint exposes it.
func TestAttendeeResponseStatusKeptAndExposed(t *testing.T) {
	s := fakegcal.New(t, fakegcal.Options{UserEmail: "me@gmail.example"})
	at := s.NewAccessToken()
	base := s.BaseURL() + "/calendar/v3/calendars/primary/events"
	times := `"start":{"date":"2026-12-01"},"end":{"date":"2026-12-02"}`
	st, m := api(t, "POST", base+"/import", at, `{"iCalUID":"u1","attendees":[{"email":"me@gmail.example","responseStatus":"accepted"},{"email":"a@example.org","responseStatus":"needsAction"}],`+times+`}`)
	if st != 200 {
		t.Fatalf("import: %d %v", st, m)
	}
	if got, ok := s.Events()[0].AttendeeStatus("ME@gmail.example"); !ok || got != "accepted" {
		t.Fatalf("after import: %q %v", got, ok)
	}
	id, _ := m["id"].(string)
	if st, m := api(t, "PATCH", base+"/"+id, at, `{"attendees":[{"email":"me@gmail.example","responseStatus":"tentative"}]}`); st != 200 {
		t.Fatalf("patch: %d %v", st, m)
	}
	if got, _ := s.Events()[0].AttendeeStatus("me@gmail.example"); got != "tentative" {
		t.Fatalf("after patch: %q", got)
	}
	resp, err := http.Get(s.EventsURL())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(raw), `"responseStatus":"tentative"`) {
		t.Fatalf("/_events lacks the status: %s", raw)
	}
}

func getJSON(t *testing.T, target, token string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func TestCalendarListNeedsItsScope(t *testing.T) {
	s := fakegcal.New(t, fakegcal.Options{ClientID: "cid"})
	// authorize asks for calendar.events only.
	st, m := tokenCall(t, s, url.Values{"grant_type": {"authorization_code"}, "code": {authorize(t, s, "")},
		"redirect_uri": {"http://localhost/cb"}, "client_id": {"cid"}})
	if st != 200 {
		t.Fatalf("exchange: %d %v", st, m)
	}
	list := s.BaseURL() + "/calendar/v3/users/me/calendarList"
	at, _ := m["access_token"].(string)
	if st, body := getJSON(t, list, at); st != http.StatusForbidden {
		t.Fatalf("list without the scope = %d %v", st, body)
	}
	if st, body := getJSON(t, list, s.NewAccessToken()); st != http.StatusOK {
		t.Fatalf("list = %d %v", st, body)
	}
}

func TestExpireSyncEndpoint(t *testing.T) {
	s := fakegcal.New(t, fakegcal.Options{})
	tok := s.NewAccessToken()
	events := s.BaseURL() + "/calendar/v3/calendars/primary/events"
	_, m := getJSON(t, events, tok)
	sync, _ := m["nextSyncToken"].(string)
	if sync == "" {
		t.Fatalf("no sync token: %v", m)
	}
	withToken := events + "?syncToken=" + url.QueryEscape(sync)
	if st, body := getJSON(t, withToken, tok); st != http.StatusOK {
		t.Fatalf("sync = %d %v", st, body)
	}
	resp, err := http.Post(s.BaseURL()+"/_expire_sync", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if st, body := getJSON(t, withToken, tok); st != http.StatusGone {
		t.Fatalf("sync after expiry = %d %v", st, body)
	}
}

func TestSyncAfterDeletingAnException(t *testing.T) {
	s := fakegcal.New(t, fakegcal.Options{})
	tok := s.NewAccessToken()
	start := func(v string) map[string]any {
		return map[string]any{"dateTime": v, "timeZone": "Europe/Berlin"}
	}
	series := s.PutEvent("primary", map[string]any{
		"start": start("2026-12-07T09:00:00+01:00"), "end": start("2026-12-07T09:15:00+01:00"),
		"recurrence": []any{"RRULE:FREQ=WEEKLY;COUNT=5"},
	})
	ex := s.PutException("primary", series, start("2026-12-14T09:00:00+01:00"), map[string]any{
		"start": start("2026-12-14T11:00:00+01:00"), "end": start("2026-12-14T11:15:00+01:00"),
	})
	events := s.BaseURL() + "/calendar/v3/calendars/primary/events"
	_, m := getJSON(t, events, tok)
	sync, _ := m["nextSyncToken"].(string)

	if !s.DeleteEvent("primary", ex) {
		t.Fatal("exception not deleted")
	}
	st, m := getJSON(t, events+"?syncToken="+url.QueryEscape(sync), tok)
	items, _ := m["items"].([]any)
	if st != http.StatusOK || len(items) != 1 {
		t.Fatalf("sync = %d %v", st, m)
	}
	got, _ := items[0].(map[string]any)
	original, _ := got["originalStartTime"].(map[string]any)
	if got["id"] != ex || got["status"] != "cancelled" || got["recurringEventId"] != series ||
		original["dateTime"] != "2026-12-14T09:00:00+01:00" || original["timeZone"] != "Europe/Berlin" {
		t.Fatalf("cancelled exception = %v", got)
	}
}
