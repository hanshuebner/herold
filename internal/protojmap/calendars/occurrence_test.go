package calendars_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/hanshuebner/herold/internal/protojmap"
)

func queryExpanded(t *testing.T, f *fixture, filter map[string]any) []string {
	t.Helper()
	_, raw := f.invoke(t, "CalendarEvent/query", map[string]any{
		"accountId":         string(protojmap.AccountIDForPrincipal(f.pid)),
		"expandRecurrences": true,
		"filter":            filter,
	})
	var resp struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	return resp.IDs
}

func getEvent(t *testing.T, f *fixture, id string) map[string]any {
	t.Helper()
	_, raw := f.invoke(t, "CalendarEvent/get", map[string]any{
		"accountId": string(protojmap.AccountIDForPrincipal(f.pid)),
		"ids":       []string{id},
	})
	var resp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp.List) != 1 {
		t.Fatalf("get %s: %v: %s", id, err, raw)
	}
	return resp.List[0]
}

func updateEvent(t *testing.T, f *fixture, id string, patch map[string]any) (notUpdated map[string]any) {
	t.Helper()
	_, raw := f.invoke(t, "CalendarEvent/set", map[string]any{
		"accountId": string(protojmap.AccountIDForPrincipal(f.pid)),
		"update":    map[string]any{id: patch},
	})
	var resp struct {
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	return resp.NotUpdated[id]
}

func TestCalendarEvent_Query_Expanded_WindowAndFilters(t *testing.T) {
	f := setupFixture(t)
	calID := makeCalendar(t, f, "Default")
	series := makeEvent(t, f, calID, map[string]any{
		"title": "Series", "start": "2026-10-07T09:00:00", "duration": "PT1H", "timeZone": "UTC",
		// Starts on a Wednesday; the Monday of that week precedes it.
		"recurrenceRules": []any{map[string]any{
			"frequency": "weekly", "byDay": []any{map[string]any{"day": "mo"}, map[string]any{"day": "we"}},
		}},
		"recurrenceOverrides": map[string]any{
			"2026-10-12T09:00:00": map[string]any{"title": "Retitled", "status": "cancelled"},
			// Moved out of the first two weeks.
			"2026-10-14T09:00:00": map[string]any{"start": "2026-11-14T09:00:00"},
			// Not produced by the rule: an additional occurrence.
			"2026-10-16T15:00:00": map[string]any{},
		},
	})
	single := makeEvent(t, f, calID, map[string]any{
		"title": "Single", "start": "2026-10-13T09:00:00", "duration": "PT1H", "timeZone": "UTC",
	})
	makeEvent(t, f, calID, map[string]any{
		"title": "Far", "start": "2027-03-01T09:00:00", "duration": "PT1H", "timeZone": "UTC",
	})
	window := func(extra map[string]any) map[string]any {
		m := map[string]any{"startAfter": "2026-10-05T00:00:00Z", "startBefore": "2026-10-19T00:00:00Z"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	want := []string{series + "_20261007T090000", series + "_20261012T090000", single, series + "_20261016T150000"}
	if got := queryExpanded(t, f, window(nil)); !slices.Equal(got, want) {
		t.Errorf("ids = %v, want %v", got, want)
	}
	for _, extra := range []map[string]any{{"text": "retitled"}, {"status": "cancelled"}} {
		if got := queryExpanded(t, f, window(extra)); !slices.Equal(got, []string{series + "_20261012T090000"}) {
			t.Errorf("filter %v: ids = %v", extra, got)
		}
	}
	// A window with exactly one occurrence, the Monday of a later week.
	monday := queryExpanded(t, f, map[string]any{"startAfter": "2026-10-26T00:00:00Z", "startBefore": "2026-10-27T00:00:00Z"})
	if !slices.Equal(monday, []string{series + "_20261026T090000"}) {
		t.Fatalf("monday = %v", monday)
	}
	if ev := getEvent(t, f, monday[0]); ev["start"] != "2026-10-26T09:00:00" {
		t.Errorf("start = %v", ev["start"])
	}
}

func TestCalendarEvent_Set_Occurrence_Patches(t *testing.T) {
	f := setupFixture(t)
	calID := makeCalendar(t, f, "Default")
	series := makeEvent(t, f, calID, map[string]any{
		"title": "Series", "start": "2026-10-05T09:00:00", "duration": "PT1H", "timeZone": "UTC",
		"recurrenceRules": []any{map[string]any{"frequency": "daily", "count": 3}},
		"participants": map[string]any{"a": map[string]any{
			"name": "Alice", "participationStatus": "needs-action",
		}},
	})
	occ := series + "_20261006T090000"

	if e := updateEvent(t, f, occ, map[string]any{"participants/a/participationStatus": "accepted"}); e != nil {
		t.Fatalf("pointer patch: %v", e)
	}
	ev := getEvent(t, f, occ)
	alice := ev["participants"].(map[string]any)["a"].(map[string]any)
	if alice["participationStatus"] != "accepted" || alice["name"] != "Alice" {
		t.Errorf("participant = %v", alice)
	}

	// Writing back the object as read is accepted.
	ev["title"] = "Changed"
	if e := updateEvent(t, f, occ, ev); e != nil {
		t.Fatalf("whole object: %v", e)
	}
	if got := getEvent(t, f, occ)["title"]; got != "Changed" {
		t.Errorf("title = %v", got)
	}

	for name, patch := range map[string]map[string]any{
		"rules":    {"recurrenceRules": []any{}},
		"uid":      {"uid": "other"},
		"calendar": {"calendarId": "999999"},
		"start":    {"start": "tomorrow"},
		"duration": {"duration": "1h"},
		"path":     {"nothing/here": 1},
	} {
		if e := updateEvent(t, f, occ, patch); e == nil {
			t.Errorf("%s: patch accepted", name)
		}
	}

	// Restoring the series values removes the override entry.
	if e := updateEvent(t, f, occ, map[string]any{
		"title": "Series", "participants/a/participationStatus": "needs-action",
	}); e != nil {
		t.Fatalf("revert: %v", e)
	}
	if o, ok := getEvent(t, f, series)["recurrenceOverrides"]; ok {
		t.Errorf("overrides remain: %v", o)
	}
}
