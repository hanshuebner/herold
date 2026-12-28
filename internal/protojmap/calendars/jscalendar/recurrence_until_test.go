package jscalendar

import "testing"

// recurrenceRules.until is a LocalDateTime in the event's time zone
// (RFC 8984 4.3.3).
func TestExpand_UntilInEventZone(t *testing.T) {
	for zone, c := range map[string]struct {
		until string
		want  []string
	}{
		"America/New_York": {"2026-03-04T09:00:00", []string{"03-02T09:00", "03-03T09:00", "03-04T09:00"}},
		"Europe/Berlin":    {"2026-03-04T08:30:00", []string{"03-02T09:00", "03-03T09:00"}},
	} {
		var ev Event
		if err := ev.UnmarshalJSON([]byte(`{"@type":"Event","uid":"u","start":"2026-03-02T09:00:00","timeZone":"` + zone +
			`","recurrenceRules":[{"frequency":"daily","until":"` + c.until + `"}]}`)); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		expectStarts(t, ev, c.want...)
	}
}

// An iCalendar UNTIL in UTC becomes the clock reading of the event's zone.
func TestICS_UntilInUTC(t *testing.T) {
	ev := icsEvent(t, "DTSTART;TZID=Europe/Berlin:20260302T090000", "RRULE:FREQ=DAILY;UNTIL=20260304T080000Z")
	b, err := ev.RecurrenceRules[0].MarshalJSON()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if want := `{"frequency":"daily","until":"2026-03-04T09:00:00"}`; string(b) != want {
		t.Errorf("rule = %s, want %s", b, want)
	}
	expectStarts(t, ev, "03-02T09:00", "03-03T09:00", "03-04T09:00")
}
