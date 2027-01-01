package protoadmin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

func TestSpamLog_ScopeDaysAndParameters(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	_, adminKey := h.bootstrap("admin@example.com")

	// The harness clock reads 2026-01-01T00:00:00Z. The first record is on
	// 31 December in UTC and on 1 January in Berlin.
	for _, e := range []store.SpamLogEntry{
		{At: time.Date(2025, 12, 31, 23, 30, 0, 0, time.UTC), Subject: "late", Recipients: []string{"u@example.com", "v@other.test"}},
		{At: time.Date(2025, 12, 28, 12, 0, 0, 0, time.UTC), Subject: "foreign", Recipients: []string{"v@other.test"}},
		{At: time.Date(2025, 11, 1, 12, 0, 0, 0, time.UTC), Subject: "old", Recipients: []string{"u@example.com"}},
	} {
		e.Source, e.Verdict, e.Outcome = "smtp", "spam", store.SpamOutcomeJunk
		if err := h.h.Store.Meta().InsertSpamLog(ctx, e, time.Time{}); err != nil {
			t.Fatalf("InsertSpamLog: %v", err)
		}
	}

	get := func(key, path string, want int, out any) {
		t.Helper()
		res, buf := h.doRequest("GET", path, key, nil)
		if res.StatusCode != want {
			t.Fatalf("GET %s = %d, want %d: %s", path, res.StatusCode, want, buf)
		}
		if out != nil {
			if err := json.Unmarshal(buf, out); err != nil {
				t.Fatalf("decode %s: %v", path, err)
			}
		}
	}
	type stats struct {
		Since         string         `json:"since"`
		RetentionDays int            `json:"retention_days"`
		Totals        map[string]int `json:"totals"`
		PerDay        []struct {
			Date       string `json:"date"`
			Classified int    `json:"classified"`
		} `json:"per_day"`
		TopRecipients []struct {
			Address string `json:"address"`
		} `json:"top_recipients"`
	}
	type page struct {
		Items []struct {
			Subject    string   `json:"subject"`
			Recipients []string `json:"recipients"`
		} `json:"items"`
		Next *string `json:"next"`
	}

	var utc, berlin stats
	get(adminKey, "/api/v1/admin/spam-log/stats?days=7", http.StatusOK, &utc)
	get(adminKey, "/api/v1/admin/spam-log/stats?days=7&tz=Europe/Berlin", http.StatusOK, &berlin)
	if utc.RetentionDays != 90 || utc.Totals["classified"] != 2 || len(utc.PerDay) != 7 {
		t.Fatalf("utc stats = %+v", utc)
	}
	if utc.PerDay[5].Date != "2025-12-31" || utc.PerDay[5].Classified != 1 || utc.PerDay[6].Classified != 0 {
		t.Errorf("utc days = %+v", utc.PerDay)
	}
	if berlin.Since != "2025-12-26T00:00:00+01:00" || berlin.PerDay[6].Date != "2026-01-01" || berlin.PerDay[6].Classified != 1 {
		t.Errorf("berlin stats = %+v", berlin)
	}

	// Newest first, paged by cursor.
	var first, second page
	get(adminKey, "/api/v1/admin/spam-log?limit=2", http.StatusOK, &first)
	if len(first.Items) != 2 || first.Items[0].Subject != "late" || first.Next == nil {
		t.Fatalf("first page = %+v", first)
	}
	get(adminKey, "/api/v1/admin/spam-log?limit=2&cursor="+*first.Next, http.StatusOK, &second)
	if len(second.Items) != 1 || second.Items[0].Subject != "old" || second.Next != nil {
		t.Errorf("second page = %+v", second)
	}
	var window page
	get(adminKey, "/api/v1/admin/spam-log?days=30", http.StatusOK, &window)
	if len(window.Items) != 2 {
		t.Errorf("30-day log = %+v", window)
	}

	for _, q := range []string{
		"/stats?days=8", "/stats?tz=Mars/Base", "/stats?tz=Local", "?outcome=gone", "?verdict=maybe",
		"?limit=0", "?cursor=abc", "?days=1",
	} {
		get(adminKey, "/api/v1/admin/spam-log"+q, http.StatusBadRequest, nil)
	}

	// A domain-scoped operator sees its domains' records and recipients,
	// without subjects.
	opID := h.createPrincipal(adminKey, "operator@example.com")
	opPrincipal, err := h.h.Store.Meta().GetPrincipalByID(ctx, store.PrincipalID(opID))
	if err != nil {
		t.Fatalf("GetPrincipalByID: %v", err)
	}
	opPrincipal.Flags = store.PrincipalFlagAdmin
	if err := h.h.Store.Meta().UpdatePrincipal(ctx, opPrincipal); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}
	grantDomainOperator(t, h, store.PrincipalID(opID), "example.com")
	_, opKey := h.createAPIKey(adminKey, opID)
	var op page
	get(opKey, "/api/v1/admin/spam-log", http.StatusOK, &op)
	if len(op.Items) != 2 {
		t.Fatalf("operator log = %+v", op)
	}
	for _, it := range op.Items {
		if it.Subject != "" || len(it.Recipients) != 1 || it.Recipients[0] != "u@example.com" {
			t.Errorf("operator item = %+v", it)
		}
	}
	var opStats stats
	get(opKey, "/api/v1/admin/spam-log/stats", http.StatusOK, &opStats)
	if opStats.Totals["classified"] != 1 || len(opStats.TopRecipients) != 1 || opStats.TopRecipients[0].Address != "u@example.com" {
		t.Errorf("operator stats = %+v", opStats)
	}

	// An ordinary principal is refused, as is a request without credentials.
	_, userKey := h.createAPIKey(adminKey, h.createPrincipal(adminKey, "user@example.com"))
	for _, path := range []string{"/api/v1/admin/spam-log", "/api/v1/admin/spam-log/stats"} {
		get(userKey, path, http.StatusForbidden, nil)
		get("", path, http.StatusUnauthorized, nil)
	}
}
