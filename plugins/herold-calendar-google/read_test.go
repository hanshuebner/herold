package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/jscalendar"
	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
)

const readAccount = "me@gmail.example"

func berlin(dateTime string) map[string]any {
	return map[string]any{"dateTime": dateTime, "timeZone": "Europe/Berlin"}
}

func meeting(uid, summary, start, end string) map[string]any {
	return map[string]any{"iCalUID": uid, "summary": summary, "start": berlin(start), "end": berlin(end)}
}

func byID(t *testing.T, res plugin.CalendarListChangesResult) map[string]plugin.CalendarChange {
	t.Helper()
	m := map[string]plugin.CalendarChange{}
	for _, c := range res.Events {
		if _, dup := m[c.RemoteEventID]; dup {
			t.Fatalf("event %s listed twice", c.RemoteEventID)
		}
		m[c.RemoteEventID] = c
	}
	return m
}

func parsedEvent(t *testing.T, c plugin.CalendarChange) jscalendar.VEvent {
	t.Helper()
	cal, err := jscalendar.ParseICS(strings.NewReader(c.ICS))
	if err != nil || len(cal.Events) != 1 {
		t.Fatalf("ParseICS(%q): %d events, %v", c.ICS, len(cal.Events), err)
	}
	return cal.Events[0]
}

func TestPlugin_ListCalendarsFollowsPages(t *testing.T) {
	fake := fakegcal.New(t, fakegcal.Options{UserEmail: readAccount, PageSize: 2})
	fake.AddCalendar(fakegcal.Calendar{
		ID: "team@group.calendar.google.com", Summary: "Team", SummaryOverride: "My team",
		Description: "Planning", TimeZone: "Europe/London", BackgroundColor: "#ff0000", AccessRole: "reader",
	})
	fake.AddCalendar(fakegcal.Calendar{ID: "hidden", Summary: "Hidden", Hidden: true, AccessRole: "owner"})
	fake.AddCalendar(fakegcal.Calendar{ID: "old", Summary: "Old", AccessRole: "owner"})
	fake.RemoveCalendar("old")
	cc := startPlugin(t, fake, nil)

	got, err := cc.ListCalendars(context.Background(), plugin.CalendarListCalendarsParams{AccessToken: fake.NewAccessToken()})
	if err != nil {
		t.Fatal(err)
	}
	want := []plugin.CalendarInfo{
		{ID: readAccount, Summary: readAccount, TimeZone: "Europe/Berlin", Color: "#9fe1e7", AccessRole: "owner", Primary: true},
		{ID: "team@group.calendar.google.com", Summary: "My team", Description: "Planning", TimeZone: "Europe/London", Color: "#ff0000", AccessRole: "reader"},
		{ID: "hidden", Summary: "Hidden", AccessRole: "owner"},
		{ID: "old", Summary: "Old", AccessRole: "owner", Deleted: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("calendars = %+v", got)
	}
}

func TestPlugin_ListChanges(t *testing.T) {
	fake := fakegcal.New(t, fakegcal.Options{UserEmail: readAccount, PageSize: 2})
	cc := startPlugin(t, fake, nil)
	tok := fake.NewAccessToken()
	ctx := context.Background()

	first := meeting("a@example.org", "Review, Q1; plan", "2026-12-01T10:00:00+01:00", "2026-12-01T11:00:00+01:00")
	first["description"] = "Line one\nLine two " + strings.Repeat("long text ", 20)
	first["location"] = "Room 4"
	first["organizer"] = map[string]any{"email": "olga@example.org", "displayName": "Olga"}
	first["attendees"] = []any{map[string]any{"email": readAccount, "responseStatus": "accepted"}}
	aID := fake.PutEvent("primary", first)
	bID := fake.PutEvent("primary", meeting("b@example.org", "Lunch", "2026-12-02T12:00:00+01:00", "2026-12-02T13:00:00+01:00"))
	series := meeting("s@example.org", "Standup", "2026-12-07T09:00:00+01:00", "2026-12-07T09:15:00+01:00")
	series["recurrence"] = []any{"RRULE:FREQ=WEEKLY;COUNT=5"}
	sID := fake.PutEvent("primary", series)
	dayID := fake.PutEvent("primary", map[string]any{
		"iCalUID": "d@example.org", "summary": "Holiday",
		"start": map[string]any{"date": "2026-12-24"}, "end": map[string]any{"date": "2026-12-25"},
	})

	// The account address names the primary calendar.
	full, err := cc.ListChanges(ctx, plugin.CalendarListChangesParams{AccessToken: tok, CalendarID: readAccount})
	if err != nil {
		t.Fatal(err)
	}
	m := byID(t, full)
	if len(m) != 4 || full.NextSyncToken == "" || full.NextPageToken != "" {
		t.Fatalf("full read over two pages = %+v", full)
	}
	a := parsedEvent(t, m[aID])
	if m[aID].ICalUID != "a@example.org" || m[aID].Status != "confirmed" || a.UID != "a@example.org" ||
		a.Summary != "Review, Q1; plan" || a.Location != "Room 4" || a.Description != first["description"] ||
		a.TZID != "Europe/Berlin" || a.DTStart.UTC().Format("15:04") != "09:00" {
		t.Fatalf("event a = %+v / %+v", m[aID], a)
	}
	for _, want := range []string{`ORGANIZER;CN="Olga":mailto:olga@example.org`, "PARTSTAT=ACCEPTED"} {
		if !strings.Contains(strings.ReplaceAll(m[aID].ICS, "\r\n ", ""), want) {
			t.Fatalf("ics lacks %q:\n%s", want, m[aID].ICS)
		}
	}
	if !strings.Contains(m[sID].ICS, "RRULE:FREQ=WEEKLY;COUNT=5\r\n") {
		t.Fatalf("series ics:\n%s", m[sID].ICS)
	}
	if !strings.Contains(m[dayID].ICS, "DTSTART;VALUE=DATE:20261224\r\n") {
		t.Fatalf("all-day ics:\n%s", m[dayID].ICS)
	}

	// Nothing changed: empty listing.
	params := plugin.CalendarListChangesParams{AccessToken: tok, CalendarID: "primary", SyncToken: full.NextSyncToken}
	none, err := cc.ListChanges(ctx, params)
	if err != nil || len(none.Events) != 0 || none.NextSyncToken == "" {
		t.Fatalf("unchanged: %+v %v", none, err)
	}

	// A change, a deletion, a moved and a removed occurrence.
	changed := meeting("a@example.org", "Review moved", "2026-12-03T10:00:00+01:00", "2026-12-03T11:00:00+01:00")
	changed["id"] = aID
	changed["sequence"] = 1
	fake.PutEvent("primary", changed)
	fake.DeleteEvent("primary", bID)
	moved := berlin("2026-12-14T09:00:00+01:00")
	exID := fake.PutException("primary", sID, moved,
		meeting("", "Standup late", "2026-12-14T11:00:00+01:00", "2026-12-14T11:15:00+01:00"))
	goneID := fake.CancelInstance("primary", sID, berlin("2026-12-21T09:00:00+01:00"))

	delta, err := cc.ListChanges(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	m = byID(t, delta)
	if len(m) != 4 {
		t.Fatalf("delta = %+v", delta.Events)
	}
	if ev := parsedEvent(t, m[aID]); ev.Summary != "Review moved" || ev.Sequence != 1 {
		t.Fatalf("changed = %+v", ev)
	}
	if got := m[bID]; got.Status != plugin.CalendarEventStatusCancelled || got.ICS != "" {
		t.Fatalf("deleted = %+v", got)
	}
	ex := m[exID]
	wantStart := &plugin.CalendarEventTime{DateTime: "2026-12-14T09:00:00+01:00", TimeZone: "Europe/Berlin"}
	if ex.RecurringEventID != sID || ex.ICalUID != "s@example.org" || !reflect.DeepEqual(ex.OriginalStart, wantStart) {
		t.Fatalf("exception = %+v", ex)
	}
	if !strings.Contains(ex.ICS, "RECURRENCE-ID;TZID=Europe/Berlin:20261214T090000\r\n") ||
		!strings.Contains(ex.ICS, "DTSTART;TZID=Europe/Berlin:20261214T110000\r\n") {
		t.Fatalf("exception ics:\n%s", ex.ICS)
	}
	gone := m[goneID]
	if gone.Status != plugin.CalendarEventStatusCancelled || gone.RecurringEventID != sID || gone.OriginalStart == nil {
		t.Fatalf("cancelled occurrence = %+v", gone)
	}

	// Removing the modified occurrence, with its series kept, reports a
	// cancelled occurrence.
	params.SyncToken = delta.NextSyncToken
	fake.DeleteEvent("primary", exID)
	removed, err := cc.ListChanges(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	wantGone := []plugin.CalendarChange{{
		RemoteEventID: exID, Status: plugin.CalendarEventStatusCancelled,
		RecurringEventID: sID, OriginalStart: wantStart,
	}}
	if !reflect.DeepEqual(removed.Events, wantGone) {
		t.Fatalf("removed occurrence = %+v", removed.Events)
	}

	// An expired token is its own kind; a full read restarts the sync.
	params.SyncToken = removed.NextSyncToken
	fake.ExpireSyncTokens("primary")
	_, err = cc.ListChanges(ctx, params)
	if !errors.Is(err, plugin.ErrCalendarSyncTokenExpired) || errors.Is(err, plugin.ErrCalendarNotFound) {
		t.Fatalf("expired token: err = %v", err)
	}
	params.SyncToken = ""
	again, err := cc.ListChanges(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	m = byID(t, again)
	// a, series, all-day, moved occurrence, two removals.
	if len(m) != 6 || again.NextSyncToken == "" {
		t.Fatalf("full read after expiry = %+v", again.Events)
	}
}

func TestPlugin_ReadErrors(t *testing.T) {
	fake := fakegcal.New(t, fakegcal.Options{})
	cc := startPlugin(t, fake, nil)
	ctx := context.Background()
	tok := fake.NewAccessToken()

	_, err := cc.ListCalendars(ctx, plugin.CalendarListCalendarsParams{AccessToken: "bogus"})
	if !errors.Is(err, plugin.ErrCalendarUnauthorized) {
		t.Fatalf("bad token: %v", err)
	}
	_, err = cc.ListChanges(ctx, plugin.CalendarListChangesParams{AccessToken: tok, CalendarID: "nope"})
	if !errors.Is(err, plugin.ErrCalendarNotFound) {
		t.Fatalf("unknown calendar: %v", err)
	}
	if st, err := post(fake.BaseURL()+"/_inject", `{"status":403,"reason":"rateLimitExceeded"}`); err != nil || st != 204 {
		t.Fatalf("inject: %d %v", st, err)
	}
	_, err = cc.ListChanges(ctx, plugin.CalendarListChangesParams{AccessToken: tok})
	if !errors.Is(err, plugin.ErrCalendarTransient) {
		t.Fatalf("rate limit: %v", err)
	}
}
