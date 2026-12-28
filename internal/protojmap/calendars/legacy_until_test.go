package calendars_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/protojmap/calendars"
	"github.com/hanshuebner/herold/internal/store"
)

// legacyInvitation is a series as the mail intake stored it before until was
// read on the event's clock: DTSTART 09:00 Europe/Berlin and
// UNTIL=20260304T080000Z, the instant of the third and last occurrence.
const legacyInvitation = `{"@type":"Event","duration":"PT1H","participants":{"a1":{"kind":"individual","participationStatus":"needs-action","roles":{"attendee":true},"sendTo":{"imip":"mailto:alice@example.test"}},"organizer":{"kind":"individual","name":"Bob","participationStatus":"needs-action","roles":{"owner":true},"sendTo":{"imip":"mailto:bob@example.test"}}},"recurrenceRules":[{"frequency":"daily","until":"2026-03-04T08:00:00"}],"start":"2026-03-02T09:00:00","timeZone":"Europe/Berlin","title":"Standup","uid":"legacy@example.test","updated":"2026-02-01T10:00:00Z"}`

func insertRow(t *testing.T, f *fixture, calID, uid, body string) store.CalendarEventID {
	t.Helper()
	var cal uint64
	fmt.Sscan(calID, &cal)
	start := time.Date(2026, 3, 2, 8, 0, 0, 0, time.UTC)
	id, err := f.srv.Store.Meta().InsertCalendarEvent(context.Background(), store.CalendarEvent{
		PrincipalID: f.pid, CalendarID: store.CalendarID(cal), UID: uid, Summary: "Standup",
		JSCalendarJSON: []byte(body), Start: start, End: start.Add(time.Hour), IsRecurring: true,
		RRuleJSON: []byte(`[{"frequency":"daily","until":"2026-03-04T08:00:00"}]`),
	})
	if err != nil {
		t.Fatalf("InsertCalendarEvent: %v", err)
	}
	return id
}

func march(t *testing.T, f *fixture, uid string) int {
	t.Helper()
	filter := span("2026-03-01T00:00:00", "2026-04-01T00:00:00")
	filter["uid"] = uid
	return query(t, f, map[string]any{"expandRecurrences": true, "filter": filter}).Total
}

func TestCalendarEvent_StoredInvitationUntil(t *testing.T) {
	onBackends(t, func(t *testing.T, f *fixture) {
		calID := makeCalendar(t, f, "Default")
		ctx := context.Background()
		legacy := insertRow(t, f, calID, "legacy@example.test", legacyInvitation)
		// A series a client created over JMAP holds local time already, and
		// so does an invitation stored with the marker.
		local := strings.NewReplacer("legacy@example.test", "local@example.test",
			`"organizer":`, `"a2":`).Replace(legacyInvitation)
		marked := strings.NewReplacer("legacy@example.test", "marked@example.test",
			`"@type":"Event",`, `"@type":"Event","netzhansa.com:untilClock":true,`).Replace(legacyInvitation)
		kept := map[store.CalendarEventID]string{
			insertRow(t, f, calID, "local@example.test", local):   local,
			insertRow(t, f, calID, "marked@example.test", marked): marked,
		}
		body := func(id store.CalendarEventID) string {
			ev, err := f.srv.Store.Meta().GetCalendarEvent(ctx, id)
			if err != nil {
				t.Fatalf("GetCalendarEvent: %v", err)
			}
			return string(ev.JSCalendarJSON)
		}
		var once string
		for run := 1; run <= 2; run++ {
			if err := calendars.BackfillRecurrenceUntil(ctx, f.srv.Store, slog.Default()); err != nil {
				t.Fatalf("backfill: %v", err)
			}
			if run == 1 {
				once = body(legacy)
			}
		}
		if got := march(t, f, "legacy@example.test"); got != 3 {
			t.Errorf("stored invitation: %d occurrences, want 3", got)
		}
		if body(legacy) != once || !strings.Contains(once, `"until":"2026-03-04T09:00:00"`) {
			t.Errorf("after one run %s, after two %s", once, body(legacy))
		}
		for id, want := range kept {
			if body(id) != want {
				t.Errorf("event %d changed: %s", id, body(id))
			}
		}
	})
}

// The Suite sends until as a UTC instant.
func TestCalendarEvent_Set_UntilAsInstant(t *testing.T) {
	onBackends(t, func(t *testing.T, f *fixture) {
		calID := makeCalendar(t, f, "Default")
		id := makeEvent(t, f, calID, map[string]any{
			"uid": "instant@example.test", "title": "Standup", "start": "2026-03-02T09:00:00",
			"duration": "PT1H", "timeZone": "Europe/Berlin",
			"recurrenceRules": []any{map[string]any{"frequency": "daily", "until": "2026-03-04T08:00:00Z"}},
		})
		if got := march(t, f, "instant@example.test"); got != 3 {
			t.Errorf("created with a UTC until: %d occurrences, want 3", got)
		}
		_, raw := f.invoke(t, "CalendarEvent/get", map[string]any{"accountId": f.account(), "ids": []string{id}})
		var out struct {
			List []struct {
				Rules []map[string]any `json:"recurrenceRules"`
			} `json:"list"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || len(out.List) != 1 {
			t.Fatalf("get: %s %v", raw, err)
		}
		if until := out.List[0].Rules[0]["until"]; until != "2026-03-04T09:00:00" {
			t.Errorf("until = %v", until)
		}
	})
}
