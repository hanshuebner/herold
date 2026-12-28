package calendars_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
)

type queryAnswer struct {
	IDs   []string `json:"ids"`
	Total int      `json:"total"`
}

func (f *fixture) account() string { return string(protojmap.AccountIDForPrincipal(f.pid)) }

func query(t *testing.T, f *fixture, args map[string]any) queryAnswer {
	t.Helper()
	args["accountId"], args["calculateTotal"] = f.account(), true
	name, raw := f.invoke(t, "CalendarEvent/query", args)
	var out queryAnswer
	if err := json.Unmarshal(raw, &out); err != nil || name != "CalendarEvent/query" {
		t.Fatalf("query: %s %s %v", name, raw, err)
	}
	return out
}

// methodError returns the type and description of the error a call answers.
func methodError(t *testing.T, f *fixture, method string, args map[string]any) (string, string) {
	t.Helper()
	args["accountId"] = f.account()
	name, raw := f.invoke(t, method, args)
	var out struct {
		Type        string `json:"type"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || name != "error" {
		t.Fatalf("%s: no error: %s %s", method, name, raw)
	}
	return out.Type, out.Description
}

func span(after, before string) map[string]any {
	return map[string]any{"after": after, "before": before}
}

func TestCalendarEvent_Query_ConsidersEveryEvent(t *testing.T) {
	onBackends(t, func(t *testing.T, f *fixture) {
		calID := makeCalendar(t, f, "Default")
		var cal uint64
		fmt.Sscan(calID, &cal)
		old := time.Date(2020, 1, 1, 9, 0, 0, 0, time.UTC)
		for i := 0; i < 1001; i++ {
			uid := fmt.Sprintf("old-%d", i)
			if _, err := f.srv.Store.Meta().InsertCalendarEvent(context.Background(), store.CalendarEvent{
				PrincipalID: f.pid, CalendarID: store.CalendarID(cal), UID: uid, Summary: "old",
				JSCalendarJSON: []byte(`{"@type":"Event","uid":"` + uid + `","start":"2020-01-01T09:00:00","duration":"PT1H","timeZone":"UTC"}`),
				Start:          old, End: old.Add(time.Hour),
			}); err != nil {
				t.Fatalf("InsertCalendarEvent: %v", err)
			}
		}
		newest := makeEvent(t, f, calID, map[string]any{
			"title": "Newest", "start": "2026-12-30T09:00:00", "duration": "PT1H", "timeZone": "UTC",
		})
		got := query(t, f, map[string]any{"filter": span("2026-12-30T00:00:00", "2026-12-31T00:00:00")})
		if !slices.Equal(got.IDs, []string{newest}) || got.Total != 1 {
			t.Errorf("day of the newest: %+v, want %s", got, newest)
		}
		if all := query(t, f, map[string]any{}); all.Total != 1002 || len(all.IDs) != 1002 {
			t.Errorf("unfiltered: total %d, %d ids", all.Total, len(all.IDs))
		}
		if kind, _ := methodError(t, f, "CalendarEvent/get", map[string]any{"ids": nil}); kind != "requestTooLarge" {
			t.Errorf("get all: %s", kind)
		}
	})
}

// week makes the calendar of the examples of the requirement.
func week(t *testing.T, f *fixture) (late, series, holiday, first string) {
	t.Helper()
	calID := makeCalendar(t, f, "Default")
	late = makeEvent(t, f, calID, map[string]any{
		"title": "Late", "start": "2026-12-27T23:00:00", "duration": "PT2H", "timeZone": "Europe/Berlin",
	})
	series = makeEvent(t, f, calID, map[string]any{
		"title": "Standup", "start": "2026-12-21T09:00:00", "duration": "PT30M", "timeZone": "Europe/Berlin",
		"recurrenceRules": []any{map[string]any{"frequency": "weekly", "count": 4,
			"byDay": []any{map[string]any{"day": "mo"}, map[string]any{"day": "we"}}}},
		"recurrenceOverrides": map[string]any{
			// Moved into the week from before it, and out of it.
			"2026-12-23T09:00:00": map[string]any{"start": "2026-12-31T09:00:00"},
			"2026-12-28T09:00:00": map[string]any{"start": "2027-01-11T09:00:00"},
			"2026-12-30T09:00:00": map[string]any{"start": "2026-12-30T10:30:00", "title": "Standup (moved)"},
		},
	})
	holiday = makeEvent(t, f, calID, map[string]any{
		"title": "Holiday", "start": "2027-01-01T00:00:00", "duration": "P1D", "showWithoutTime": true,
	})
	first = makeEvent(t, f, calID, map[string]any{
		"title": "First day", "start": "2026-12-28T00:00:00", "duration": "P1D", "showWithoutTime": true,
	})
	return late, series, holiday, first
}

func TestCalendarEvent_Query_Overlap(t *testing.T) {
	onBackends(t, func(t *testing.T, f *fixture) {
		late, series, holiday, first := week(t, f)
		occ := func(at string) string { return series + "_" + at }
		ask := func(zone, after, before string) []string {
			t.Helper()
			return query(t, f, map[string]any{
				"timeZone": zone, "expandRecurrences": true, "filter": span(after, before),
			}).IDs
		}
		for _, c := range []struct {
			name, zone, after, before string
			want                      []string
		}{
			{"week in Berlin", "Europe/Berlin", "2026-12-28T00:00:00", "2027-01-04T00:00:00",
				[]string{late, first, occ("20261230T090000"), occ("20261223T090000"), holiday}},
			// The first day begins and ends with New York's midnights.
			{"first day in New York", "America/New_York", "2026-12-28T00:00:00", "2026-12-28T01:00:00", []string{first}},
			{"its evening", "America/New_York", "2026-12-28T23:00:00", "2026-12-29T00:00:00", []string{first}},
			{"after it", "America/New_York", "2026-12-29T00:00:00", "2026-12-29T23:00:00", []string{}},
			{"ends where the span begins", "Europe/Berlin", "2026-12-28T01:00:00", "2026-12-28T02:00:00", []string{first}},
			{"moved out of its day", "Europe/Berlin", "2026-12-23T00:00:00", "2026-12-24T00:00:00", []string{}},
		} {
			if got := ask(c.zone, c.after, c.before); !slices.Equal(got, c.want) {
				t.Errorf("%s: ids = %v, want %v", c.name, got, c.want)
			}
		}
		// Without expansion the series stands for its occurrences.
		for after, want := range map[string]bool{"2026-12-31T00:00:00": true, "2027-02-01T00:00:00": false} {
			got := query(t, f, map[string]any{"filter": map[string]any{"after": after}})
			if slices.Contains(got.IDs, series) != want {
				t.Errorf("after %s: ids = %v", after, got.IDs)
			}
		}
		for _, filter := range []map[string]any{{}, {"after": "2026-12-28T00:00:00"}, {"before": "2026-12-28T00:00:00"}} {
			kind, _ := methodError(t, f, "CalendarEvent/query", map[string]any{"expandRecurrences": true, "filter": filter})
			if kind != "invalidArguments" {
				t.Errorf("expand with %v: %s", filter, kind)
			}
		}
	})
}

func TestCalendarEvent_Query_Refusals(t *testing.T) {
	onBackends(t, func(t *testing.T, f *fixture) {
		for _, c := range []struct {
			args       map[string]any
			kind, what string
		}{
			{map[string]any{"filter": map[string]any{"colour": "red"}}, "unsupportedFilter", "colour"},
			{map[string]any{"filter": map[string]any{"After": "2027-06-01T00:00:00"}}, "unsupportedFilter", "After"},
			{map[string]any{"filter": map[string]any{"operator": "OR", "conditions": []any{}}}, "unsupportedFilter", "conditions"},
			{map[string]any{"sort": []any{map[string]any{"property": "title"}}}, "unsupportedSort", "title"},
			{map[string]any{"timeZone": "Mars/Olympus"}, "invalidArguments", ""},
		} {
			kind, what := methodError(t, f, "CalendarEvent/query", c.args)
			if kind != c.kind || (c.what != "" && what != c.what) {
				t.Errorf("%v: %s %q", c.args, kind, what)
			}
		}
	})
}

func TestCalendarEvent_Query_UnexpandableSeries(t *testing.T) {
	onBackends(t, func(t *testing.T, f *fixture) {
		calID := makeCalendar(t, f, "Default")
		id := makeEvent(t, f, calID, map[string]any{
			"title": "Hourly", "start": "2026-01-10T09:00:00", "duration": "PT30M", "timeZone": "UTC",
			"recurrenceRules": []any{map[string]any{"frequency": "hourly", "count": 3}},
		})
		for _, expand := range []bool{true, false} {
			for _, c := range []struct {
				after, before string
				want          []string
			}{
				{"2026-01-10T00:00:00", "2026-01-11T00:00:00", []string{id}},
				{"2027-06-01T00:00:00", "2027-06-02T00:00:00", []string{}},
				{"2025-06-01T00:00:00", "2025-06-02T00:00:00", []string{}},
			} {
				got := query(t, f, map[string]any{"expandRecurrences": expand, "filter": span(c.after, c.before)})
				if !slices.Equal(got.IDs, c.want) {
					t.Errorf("expand=%v from %s: ids = %v, want %v", expand, c.after, got.IDs, c.want)
				}
			}
		}
	})
}

func TestCalendarEvent_Get_UTCInstants(t *testing.T) {
	onBackends(t, func(t *testing.T, f *fixture) {
		_, series, holiday, _ := week(t, f)
		moved := series + "_20261230T090000"
		_, raw := f.invoke(t, "CalendarEvent/get", map[string]any{
			"accountId": f.account(), "ids": []string{moved, holiday, series}, "timeZone": "Europe/Berlin",
			"properties": []string{"title", "start", "utcStart", "utcEnd"},
		})
		var got struct {
			List []map[string]any `json:"list"`
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		event := func(id, title, start, utcStart, utcEnd string) map[string]any {
			return map[string]any{"id": id, "title": title, "start": start, "utcStart": utcStart, "utcEnd": utcEnd}
		}
		want := []map[string]any{
			event(moved, "Standup (moved)", "2026-12-30T10:30:00", "2026-12-30T09:30:00Z", "2026-12-30T10:00:00Z"),
			event(holiday, "Holiday", "2027-01-01T00:00:00", "2026-12-31T23:00:00Z", "2027-01-01T23:00:00Z"),
			event(series, "Standup", "2026-12-21T09:00:00", "2026-12-21T08:00:00Z", "2026-12-21T08:30:00Z"),
		}
		if !reflect.DeepEqual(got.List, want) {
			t.Errorf("list = %v, want %v", got.List, want)
		}
		if ev := getEvent(t, f, holiday); ev["utcStart"] != nil || ev["utcEnd"] != nil {
			t.Errorf("utc properties come unasked: %v", ev)
		}
		// Writing back what was read leaves the computed properties out.
		if e := updateEvent(t, f, holiday, got.List[1]); e != nil {
			t.Fatalf("echo: %v", e)
		}
		if ev := getEvent(t, f, holiday); ev["utcStart"] != nil {
			t.Errorf("utcStart stored: %v", ev)
		}
	})
}
