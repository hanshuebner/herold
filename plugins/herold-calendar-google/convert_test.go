package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func post(url, body string) (int, error) {
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

func TestICSToEvent_AllDayRecurringUTC(t *testing.T) {
	in := "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:a\r\n" +
		"DTSTART;VALUE=DATE:20261224\r\n" +
		"RRULE:FREQ=YEARLY\r\nEXDATE;VALUE=DATE:20271224\r\nSTATUS:CONFIRMED\r\nTRANSP:TRANSPARENT\r\n" +
		"SUMMARY:Holiday\r\n  continued\r\nEND:VEVENT\r\nEND:VCALENDAR"
	ev, err := icsToEvent(in)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Start.Date != "2026-12-24" || ev.End.Date != "2026-12-25" {
		t.Fatalf("start/end = %+v / %+v", ev.Start, ev.End)
	}
	if len(ev.Recurrence) != 2 || ev.Recurrence[0] != "RRULE:FREQ=YEARLY" || !strings.HasPrefix(ev.Recurrence[1], "EXDATE;VALUE=DATE:") {
		t.Fatalf("recurrence = %v", ev.Recurrence)
	}
	if ev.Summary != "Holiday continued" || ev.Status != "confirmed" || ev.Transparency != "transparent" {
		t.Fatalf("event = %+v", ev)
	}
}

func TestICSToEvent_UTCAndDuration(t *testing.T) {
	in := "BEGIN:VEVENT\nUID:b\nDTSTART:20261201T090000Z\nDURATION:PT1H30M\nEND:VEVENT"
	ev, err := icsToEvent(in)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Start.DateTime != "2026-12-01T09:00:00Z" || ev.End.DateTime != "2026-12-01T10:30:00Z" || ev.Start.TimeZone != "UTC" {
		t.Fatalf("start/end = %+v / %+v", ev.Start, ev.End)
	}
}

func TestICSToEvent_UnknownTZIDFallsBackToUTC(t *testing.T) {
	in := "BEGIN:VEVENT\nUID:c\nDTSTART;TZID=Eastern Standard Time:20261201T090000\nDTEND;TZID=Eastern Standard Time:20261201T100000\nEND:VEVENT"
	ev, err := icsToEvent(in)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Start.TimeZone != "UTC" || ev.Start.DateTime != "2026-12-01T09:00:00" {
		t.Fatalf("start = %+v", ev.Start)
	}
}

func TestICSToEvent_PrefersMasterOverOverride(t *testing.T) {
	in := "BEGIN:VEVENT\nUID:d\nRECURRENCE-ID:20261208T090000Z\nDTSTART:20261208T100000Z\nSUMMARY:override\nEND:VEVENT\n" +
		"BEGIN:VEVENT\nUID:d\nDTSTART:20261201T090000Z\nRRULE:FREQ=WEEKLY\nSUMMARY:master\nEND:VEVENT"
	ev, err := icsToEvent(in)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Summary != "master" {
		t.Fatalf("summary = %q", ev.Summary)
	}
}

func TestICSToEvent_Errors(t *testing.T) {
	for _, in := range []string{"", "BEGIN:VCALENDAR\nEND:VCALENDAR", "BEGIN:VEVENT\nUID:x\nEND:VEVENT", "BEGIN:VEVENT\nDTSTART:garbage\nEND:VEVENT",
		"BEGIN:VEVENT\nDTSTART:20261201T090000Z\nDURATION:xx\nEND:VEVENT"} {
		if _, err := icsToEvent(in); err == nil {
			t.Errorf("no error for %q", in)
		}
	}
}

func TestPatchBodyClearsAbsentFields(t *testing.T) {
	ev, err := icsToEvent("BEGIN:VEVENT\nUID:e\nDTSTART:20261201T090000Z\nDTEND:20261201T100000Z\nEND:VEVENT")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(ev.patchBody())
	for _, k := range []string{`"location":null`, `"description":null`, `"recurrence":null`, `"attendees":null`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("patch body lacks %s: %s", k, b)
		}
	}
	if strings.Contains(string(b), "iCalUID") {
		t.Errorf("patch body carries iCalUID: %s", b)
	}
}

// FuzzICSToEvent checks that arbitrary text never panics the conversion and
// that every converted event marshals to JSON.
func FuzzICSToEvent(f *testing.F) {
	f.Add(ics("1"))
	f.Add("BEGIN:VEVENT\nDTSTART;VALUE=DATE:20261224\nRRULE:FREQ=DAILY\nEND:VEVENT")
	f.Add("BEGIN:VEVENT\nDTSTART:20261201T090000Z\nDURATION:-P1DT2H\nATTENDEE;CN=\"a;b\":mailto:x@y\nEND:VEVENT")
	f.Add("BEGIN:VEVENT\nBEGIN:VALARM\nEND:VALARM\nDTSTART;TZID=Europe/Berlin:20261201T090000\nEND:VEVENT")
	f.Fuzz(func(t *testing.T, in string) {
		ev, err := icsToEvent(in)
		if err != nil {
			return
		}
		if _, err := json.Marshal(ev); err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if _, err := json.Marshal(ev.patchBody()); err != nil {
			t.Fatalf("marshal patch: %v", err)
		}
	})
}

func FuzzParseDuration(f *testing.F) {
	f.Add("PT1H")
	f.Add("-P1W")
	f.Add("P1DT2H3M4S")
	f.Fuzz(func(t *testing.T, in string) { _, _ = parseDuration(in) })
}

func TestEnsureOwnerAttendee(t *testing.T) {
	base := func() calendarEvent {
		return calendarEvent{
			Organizer: &eventOrganizer{Email: "Olga@Example.org"},
			Attendees: []eventAttendee{{Email: "alice@example.org", ResponseStatus: "accepted"}},
		}
	}
	t.Run("added when absent", func(t *testing.T) {
		e := base()
		e.ensureOwnerAttendee("me@gmail.example", "")
		if len(e.Attendees) != 2 || e.Attendees[1].Email != "me@gmail.example" || e.Attendees[1].ResponseStatus != "needsAction" {
			t.Fatalf("attendees = %+v", e.Attendees)
		}
	})
	t.Run("added to an event without attendees", func(t *testing.T) {
		e := calendarEvent{}
		e.ensureOwnerAttendee("me@gmail.example", "")
		if len(e.Attendees) != 1 {
			t.Fatalf("attendees = %+v", e.Attendees)
		}
	})
	t.Run("not duplicated as attendee", func(t *testing.T) {
		e := base()
		e.ensureOwnerAttendee("mailto:ALICE@example.org", "")
		if len(e.Attendees) != 1 || e.Attendees[0].ResponseStatus != "accepted" {
			t.Fatalf("attendees = %+v", e.Attendees)
		}
	})
	t.Run("not added as organizer", func(t *testing.T) {
		e := base()
		e.ensureOwnerAttendee("olga@example.org", "")
		if len(e.Attendees) != 1 {
			t.Fatalf("attendees = %+v", e.Attendees)
		}
	})
	t.Run("untouched when empty", func(t *testing.T) {
		for _, owner := range []string{"", "  ", "mailto:"} {
			e := base()
			e.ensureOwnerAttendee(owner, "")
			if len(e.Attendees) != 1 {
				t.Fatalf("owner %q: attendees = %+v", owner, e.Attendees)
			}
		}
	})
}
