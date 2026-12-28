package jscalendar

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// icsEvent converts a VEVENT with the given content lines and reads the result
// back from its JSON, as a stored event is.
func icsEvent(t *testing.T, lines ...string) Event {
	t.Helper()
	ics := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:u@example.test\r\n" +
		strings.Join(lines, "\r\n") + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	cal, err := ParseICS(strings.NewReader(ics))
	if err != nil {
		t.Fatalf("ParseICS: %v", err)
	}
	ev, err := cal.Events[0].ToJSCalendarEvent("")
	if err != nil {
		t.Fatalf("ToJSCalendarEvent: %v", err)
	}
	return reread(t, ev)
}

func reread(t *testing.T, ev Event) Event {
	t.Helper()
	b, err := ev.MarshalJSON()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out Event
	if err := out.UnmarshalJSON(b); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return out
}

// starts lists the occurrences of 2026 on the event's clock.
func starts(t *testing.T, ev Event) []string {
	t.Helper()
	occs, err := ev.Expand(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), 0)
	if err != nil {
		t.Fatalf("Expand: %v", err)
	}
	out := []string{}
	for _, o := range occs {
		out = append(out, o.Start.In(ev.Zone()).Format("01-02T15:04"))
	}
	return out
}

func expectStarts(t *testing.T, ev Event, want ...string) {
	t.Helper()
	if got := starts(t, ev); !slices.Equal(got, want) {
		t.Errorf("occurrences = %q, want %q", got, want)
	}
}

func TestICS_SeveralRRulesAndRDates(t *testing.T) {
	expectStarts(t, icsEvent(t,
		"DTSTART;TZID=Europe/Berlin:20260302T090000",
		"RRULE:FREQ=DAILY;COUNT=2",
		"RRULE:FREQ=WEEKLY;COUNT=2",
		"RDATE;TZID=Europe/Berlin:20260401T100000,20260402T100000",
		"EXDATE;TZID=Europe/Berlin:20260402T100000",
	), "03-02T09:00", "03-03T09:00", "03-09T09:00", "04-01T10:00")
}

// A series made of RDATE lines alone consists of its start and those dates.
func TestICS_RDateWithoutRRule(t *testing.T) {
	ev := icsEvent(t,
		"DTSTART;TZID=Europe/Berlin:20260302T090000",
		"RDATE;TZID=Europe/Berlin:20260401T090000",
	)
	if !ev.IsRecurring() {
		t.Errorf("IsRecurring = false")
	}
	expectStarts(t, ev, "03-02T09:00", "04-01T09:00")
	rid := time.Date(2026, 3, 2, 8, 0, 0, 0, time.UTC)
	if has, err := ev.HasOccurrence(rid); err != nil || !has {
		t.Errorf("HasOccurrence(start) = %v %v", has, err)
	}
}

func TestICS_RDatePeriod(t *testing.T) {
	ev := icsEvent(t,
		"DTSTART:20260302T090000Z", "DURATION:PT1H", "RRULE:FREQ=DAILY;COUNT=1",
		"RDATE;VALUE=PERIOD:20260401T100000Z/PT3H",
	)
	occs, err := ev.Expand(time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC), 0)
	if err != nil || len(occs) != 1 || occs[0].End.Sub(occs[0].Start) != 3*time.Hour {
		t.Fatalf("occurrences = %+v err=%v", occs, err)
	}
}

func TestExpand_ExcludedRecurrenceRules(t *testing.T) {
	var ev Event
	if err := ev.UnmarshalJSON([]byte(`{"@type":"Event","uid":"u","start":"2026-03-02T09:00:00",
		"timeZone":"Europe/Berlin",
		"recurrenceRules":[{"frequency":"daily","count":7}],
		"excludedRecurrenceRules":[{"frequency":"weekly","byDay":[{"day":"sa"},{"day":"su"}]}]}`)); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	expectStarts(t, ev, "03-02T09:00", "03-03T09:00", "03-04T09:00", "03-05T09:00", "03-06T09:00")
}
