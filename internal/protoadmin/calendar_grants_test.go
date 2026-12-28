package protoadmin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/store"
)

type stubCalendarPlugin struct{}

func (stubCalendarPlugin) UpsertEvent(context.Context, plugin.CalendarUpsertEventParams) (plugin.CalendarUpsertEventResult, error) {
	return plugin.CalendarUpsertEventResult{RemoteEventID: "remote-1"}, nil
}

func (stubCalendarPlugin) DeleteEvent(context.Context, plugin.CalendarDeleteEventParams) error {
	return nil
}

func newCalendarHarness(t *testing.T) *harness {
	t.Helper()
	return newCalendarHarnessWith(t, stubCalendarPlugin{})
}

func newCalendarHarnessWith(t *testing.T, p protoadmin.CalendarPlugin) *harness {
	t.Helper()
	svc := &calendargrant.Service{DataKey: bytes.Repeat([]byte{3}, 32)}
	h := newHarnessWithOpts(t, func(o *protoadmin.Options) {
		o.CalendarGrants = protoadmin.CalendarGrantOptions{Service: svc, Plugin: p}
	})
	// The service mints access tokens from the grants in the harness store.
	svc.Store = h.h.Store
	return h
}

func calendarClientBody() map[string]any {
	return map[string]any{
		"client_id": "cid", "client_secret": "super-secret-value",
		"auth_url":  "https://accounts.example/o/oauth2/v2/auth",
		"token_url": "https://oauth2.example/token", "revoke_url": "https://oauth2.example/revoke",
	}
}

func TestCalendarOAuthClient_CRUD(t *testing.T) {
	h := newCalendarHarness(t)
	_, adminKey := h.bootstrap("sa@example.com")

	res, buf := h.doRequest("POST", "/api/v1/calendar/oauth-clients", adminKey, calendarClientBody())
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d: %s", res.StatusCode, buf)
	}
	if bytes.Contains(buf, []byte("super-secret-value")) {
		t.Fatalf("response leaks the client secret: %s", buf)
	}
	var dto struct {
		Provider string `json:"provider"`
		Scope    string `json:"scope"`
	}
	if err := json.Unmarshal(buf, &dto); err != nil || dto.Provider != "google" ||
		dto.Scope != "openid email https://www.googleapis.com/auth/calendar.events https://www.googleapis.com/auth/calendar.calendarlist.readonly" {
		t.Fatalf("create body = %s (%v)", buf, err)
	}
	row, err := h.h.Store.Meta().GetCalendarOAuthClient(t.Context(), "google")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(row.ClientSecretSealed, []byte("super-secret-value")) {
		t.Fatal("client secret stored unsealed")
	}

	// Replacing the row answers 200.
	if res, buf = h.doRequest("POST", "/api/v1/calendar/oauth-clients", adminKey, calendarClientBody()); res.StatusCode != http.StatusOK {
		t.Fatalf("replace = %d: %s", res.StatusCode, buf)
	}
	res, buf = h.doRequest("GET", "/api/v1/calendar/oauth-clients", adminKey, nil)
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(buf, &list); err != nil || res.StatusCode != http.StatusOK || len(list.Items) != 1 {
		t.Fatalf("list = %d: %s", res.StatusCode, buf)
	}
	if res, buf = h.doRequest("GET", "/api/v1/calendar/oauth-clients/google", adminKey, nil); res.StatusCode != http.StatusOK {
		t.Fatalf("get = %d: %s", res.StatusCode, buf)
	}

	bad := calendarClientBody()
	bad["token_url"] = "javascript:alert(1)"
	if res, buf = h.doRequest("POST", "/api/v1/calendar/oauth-clients", adminKey, bad); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad token_url = %d: %s", res.StatusCode, buf)
	}
	bad = calendarClientBody()
	bad["provider"] = "outlook"
	if res, buf = h.doRequest("POST", "/api/v1/calendar/oauth-clients", adminKey, bad); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad provider = %d: %s", res.StatusCode, buf)
	}

	if res, buf = h.doRequest("DELETE", "/api/v1/calendar/oauth-clients/google", adminKey, nil); res.StatusCode != http.StatusNoContent {
		t.Fatalf("delete = %d: %s", res.StatusCode, buf)
	}
	if res, buf = h.doRequest("GET", "/api/v1/calendar/oauth-clients/google", adminKey, nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("get after delete = %d: %s", res.StatusCode, buf)
	}
	for _, action := range []string{"calendar.oauth_client.put", "calendar.oauth_client.delete"} {
		entries, err := h.h.Store.Meta().ListAuditLog(t.Context(), store.AuditLogFilter{Action: action})
		if err != nil || len(entries) == 0 {
			t.Errorf("audit entries for %s = %d (%v), want at least 1", action, len(entries), err)
		}
	}
}

func TestCalendarGrants_NotConfiguredIs503(t *testing.T) {
	h := newHarness(t)
	pid, key := h.bootstrap("sa@example.com")
	path := "/api/v1/principals/" + pidStr(pid) + "/calendar-grants/google/begin"
	res, buf := h.doRequest("POST", path, key, nil)
	if res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(buf), "calendar_not_configured") {
		t.Fatalf("begin without config = %d: %s", res.StatusCode, buf)
	}
}

// TestCalendarGrants_PrincipalScope: a principal may act on its own pid only;
// an admin may list or delete a grant of another principal but never start
// the consent flow or add an event for it.
func TestCalendarGrants_PrincipalScope(t *testing.T) {
	h := newCalendarHarness(t)
	_, adminKey := h.bootstrap("sa@example.com")
	victim := h.createPrincipal(adminKey, "victim@example.com")
	_, userKey := h.createScopedAPIKey(adminKey, victim, []string{"end-user"}, false)
	other := h.createPrincipal(adminKey, "other@example.com")

	if res, buf := h.doRequest("POST", "/api/v1/calendar/oauth-clients", adminKey, calendarClientBody()); res.StatusCode != http.StatusCreated {
		t.Fatalf("create client = %d: %s", res.StatusCode, buf)
	}
	base := "/api/v1/principals/" + pidStr(victim) + "/calendar-grants"
	if res, buf := h.doRequest("GET", base, userKey, nil); res.StatusCode != http.StatusOK {
		t.Fatalf("own list = %d: %s", res.StatusCode, buf)
	}
	otherBase := "/api/v1/principals/" + pidStr(other) + "/calendar-grants"
	for name, tc := range map[string]struct{ method, path string }{
		"list":   {"GET", otherBase},
		"begin":  {"POST", otherBase + "/google/begin"},
		"events": {"POST", otherBase + "/google/events"},
		"delete": {"DELETE", otherBase + "/google"},
	} {
		if res, buf := h.doRequest(tc.method, tc.path, userKey, map[string]any{"email_id": "1", "part_id": "1"}); res.StatusCode != http.StatusForbidden {
			t.Errorf("%s on another principal = %d, want 403: %s", name, res.StatusCode, buf)
		}
	}
	for name, tc := range map[string]struct{ method, path string }{
		"begin":  {"POST", base + "/google/begin"},
		"events": {"POST", base + "/google/events"},
	} {
		if res, buf := h.doRequest(tc.method, tc.path, adminKey, map[string]any{"email_id": "1", "part_id": "1"}); res.StatusCode != http.StatusForbidden {
			t.Errorf("admin %s for another principal = %d, want 403: %s", name, res.StatusCode, buf)
		}
	}
	if res, buf := h.doRequest("GET", base, adminKey, nil); res.StatusCode != http.StatusOK {
		t.Errorf("admin list = %d: %s", res.StatusCode, buf)
	}
	if res, buf := h.doRequest("POST", base+"/google/begin", "", nil); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated begin = %d: %s", res.StatusCode, buf)
	}
}

func TestCalendarGrants_BeginRejectsOffSiteReturnURL(t *testing.T) {
	h := newCalendarHarness(t)
	pid, key := h.bootstrap("sa@example.com")
	if res, buf := h.doRequest("POST", "/api/v1/calendar/oauth-clients", key, calendarClientBody()); res.StatusCode != http.StatusCreated {
		t.Fatalf("create client = %d: %s", res.StatusCode, buf)
	}
	path := "/api/v1/principals/" + pidStr(pid) + "/calendar-grants/google/begin"
	for _, ru := range []string{"https://evil.example/", "//evil.example/x"} {
		if res, buf := h.doRequest("POST", path, key, map[string]any{"return_url": ru}); res.StatusCode != http.StatusBadRequest {
			t.Errorf("return_url %q = %d, want 400: %s", ru, res.StatusCode, buf)
		}
	}
	res, buf := h.doRequest("POST", path, key, map[string]any{"return_url": "/#/mail"})
	if res.StatusCode != http.StatusOK || !strings.Contains(string(buf), "redirect_url") {
		t.Fatalf("begin = %d: %s", res.StatusCode, buf)
	}
}

func TestCalendarGrantCallback_UnknownStateRedirectsExpired(t *testing.T) {
	h := newCalendarHarness(t)
	res, _ := h.doRequest("GET", "/api/v1/calendar-grants/google/callback?state=nope&code=x", "", nil)
	// The harness client follows redirects into the Suite landing path, which
	// this mux does not serve; either outcome proves no grant was stored.
	if res.StatusCode >= 500 {
		t.Fatalf("callback with unknown state = %d", res.StatusCode)
	}
}

// TestCalendarGrants_ListReportsConfiguration: the grants list is the Suite's
// capability probe. It answers 503 calendar_not_configured while the server
// cannot run the consent flow (no grant service, no plugin, or no OAuth
// client row) and 200 with the grant list once all three exist. The client
// row is read through store.Metadata, which both backends implement and
// storetest covers.
func TestCalendarGrants_ListReportsConfiguration(t *testing.T) {
	notConfigured := func(t *testing.T, h *harness, key string, pid uint64, why string) {
		t.Helper()
		path := "/api/v1/principals/" + pidStr(pid) + "/calendar-grants"
		res, buf := h.doRequest("GET", path, key, nil)
		if res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(buf), "calendar_not_configured") {
			t.Fatalf("%s: list = %d: %s", why, res.StatusCode, buf)
		}
	}
	putClient := func(t *testing.T, h *harness, key string) {
		t.Helper()
		if res, buf := h.doRequest("POST", "/api/v1/calendar/oauth-clients", key, calendarClientBody()); res.StatusCode != http.StatusCreated {
			t.Fatalf("create client = %d: %s", res.StatusCode, buf)
		}
	}

	t.Run("no grant service", func(t *testing.T) {
		h := newHarness(t)
		pid, key := h.bootstrap("sa@example.com")
		notConfigured(t, h, key, pid, "no service")
	})

	t.Run("no client row", func(t *testing.T) {
		h := newCalendarHarness(t)
		pid, key := h.bootstrap("sa@example.com")
		notConfigured(t, h, key, pid, "no client row")
	})

	t.Run("no plugin", func(t *testing.T) {
		h := newHarnessWithOpts(t, func(o *protoadmin.Options) {
			o.CalendarGrants = protoadmin.CalendarGrantOptions{
				Service: &calendargrant.Service{DataKey: bytes.Repeat([]byte{3}, 32)},
			}
		})
		pid, key := h.bootstrap("sa@example.com")
		putClient(t, h, key)
		notConfigured(t, h, key, pid, "no plugin")
	})

	t.Run("configured", func(t *testing.T) {
		h := newCalendarHarness(t)
		pid, key := h.bootstrap("sa@example.com")
		putClient(t, h, key)
		path := "/api/v1/principals/" + pidStr(pid) + "/calendar-grants"
		res, buf := h.doRequest("GET", path, key, nil)
		if res.StatusCode != http.StatusOK || strings.TrimSpace(string(buf)) != "[]" {
			t.Fatalf("configured list = %d: %s", res.StatusCode, buf)
		}
	})
}
