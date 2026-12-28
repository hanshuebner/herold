package calendars_test

import (
	"encoding/json"
	"testing"
)

func TestCalendarEvent_Query_ExpandDurationTooLarge(t *testing.T) {
	onBackends(t, func(t *testing.T, f *fixture) {
		name, raw := f.invoke(t, "CalendarEvent/query", map[string]any{
			"accountId": f.account(), "expandRecurrences": true,
			"filter": span("2000-01-01T00:00:00", "2100-01-01T00:00:00"),
		})
		var out struct {
			Type        string `json:"type"`
			MaxDuration string `json:"maxDuration"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || name != "error" ||
			out.Type != "expandDurationTooLarge" || out.MaxDuration != "P3660D" {
			t.Fatalf("answer = %s %s", name, raw)
		}
		// The same span without expansion is answered.
		query(t, f, map[string]any{"filter": span("2000-01-01T00:00:00", "2100-01-01T00:00:00")})
	})
}
