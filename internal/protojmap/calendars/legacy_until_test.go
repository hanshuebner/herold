package calendars_test

import (
	"context"
	"encoding/json"
	"errors"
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
		// Every row without the marker was read with until as UTC, whatever
		// its shape; a marked one already holds local time.
		plain := strings.NewReplacer("legacy@example.test", "plain@example.test",
			`"organizer":`, `"a2":`, `"updated":"2026-02-01T10:00:00Z",`, ``,
			`,"updated":"2026-02-01T10:00:00Z"`, ``).Replace(legacyInvitation)
		insertRow(t, f, calID, "plain@example.test", plain)
		marked := strings.NewReplacer("legacy@example.test", "marked@example.test",
			`"@type":"Event",`, `"@type":"Event","netzhansa.com:untilClock":true,`).Replace(legacyInvitation)
		kept := insertRow(t, f, calID, "marked@example.test", marked)
		var once string
		for run := 1; run <= 2; run++ {
			if err := calendars.BackfillRecurrenceUntil(ctx, f.srv.Store, slog.Default()); err != nil {
				t.Fatalf("backfill: %v", err)
			}
			if run == 1 {
				once = storedBody(t, f, legacy)
			}
		}
		for _, uid := range []string{"legacy@example.test", "plain@example.test"} {
			if got := march(t, f, uid); got != 3 {
				t.Errorf("%s: %d occurrences, want 3", uid, got)
			}
		}
		if got := storedBody(t, f, legacy); got != once || !strings.Contains(once, `"until":"2026-03-04T09:00:00"`) {
			t.Errorf("after one run %s, after two %s", once, got)
		}
		if got := storedBody(t, f, kept); got != marked {
			t.Errorf("marked event changed: %s", got)
		}
	})
}

func storedBody(t *testing.T, f *fixture, id store.CalendarEventID) string {
	t.Helper()
	ev, err := f.srv.Store.Meta().GetCalendarEvent(context.Background(), id)
	if err != nil {
		t.Fatalf("GetCalendarEvent: %v", err)
	}
	return string(ev.JSCalendarJSON)
}

// faultyStore fails the n-th IncrementJMAPState once and counts event
// listings.
type faultyStore struct {
	store.Store
	meta *faultyMeta
}

func (s faultyStore) Meta() store.Metadata { return s.meta }

type faultyMeta struct {
	store.Metadata
	failBump, bumps, listings int
}

func (m *faultyMeta) IncrementJMAPState(ctx context.Context, pid store.PrincipalID, kind store.JMAPStateKind) (int64, error) {
	m.bumps++
	if m.bumps == m.failBump {
		return 0, errors.New("injected")
	}
	return m.Metadata.IncrementJMAPState(ctx, pid, kind)
}

func (m *faultyMeta) ListCalendarEvents(ctx context.Context, filter store.CalendarEventFilter) ([]store.CalendarEvent, error) {
	m.listings++
	return m.Metadata.ListCalendarEvents(ctx, filter)
}

// A conversion interrupted at a state bump is completed by the next run, which
// leaves no row without its state change; once complete, later runs do not
// read the events.
func TestCalendarEvent_StoredUntilInterrupted(t *testing.T) {
	for name, failBump := range map[string]int{"first row": 1, "second row": 2} {
		t.Run(name, func(t *testing.T) {
			onBackends(t, func(t *testing.T, f *fixture) {
				ctx := context.Background()
				calID := makeCalendar(t, f, "Default")
				var ids []store.CalendarEventID
				for _, uid := range []string{"one@example.test", "two@example.test"} {
					ids = append(ids, insertRow(t, f, calID, uid,
						strings.Replace(legacyInvitation, "legacy@example.test", uid, 1)))
				}
				states := func() int64 {
					st, err := f.srv.Store.Meta().GetJMAPStates(ctx, f.pid)
					if err != nil {
						t.Fatalf("GetJMAPStates: %v", err)
					}
					return st.CalendarEvent
				}
				start := states()
				st := faultyStore{f.srv.Store, &faultyMeta{Metadata: f.srv.Store.Meta(), failBump: failBump}}
				if err := calendars.BackfillRecurrenceUntil(ctx, st, slog.Default()); err == nil {
					t.Fatalf("interrupted run succeeded")
				}
				if err := calendars.BackfillRecurrenceUntil(ctx, st, slog.Default()); err != nil {
					t.Fatalf("rerun: %v", err)
				}
				// One bump per converted row.
				if got := states() - start; got != 2 {
					t.Errorf("CalendarEvent state advanced by %d, want 2", got)
				}
				for _, id := range ids {
					ev, err := f.srv.Store.Meta().GetCalendarEvent(ctx, id)
					if err != nil {
						t.Fatalf("GetCalendarEvent: %v", err)
					}
					if !strings.Contains(string(ev.RRuleJSON), "09:00:00") ||
						!strings.Contains(string(ev.JSCalendarJSON), `"until":"2026-03-04T09:00:00"`) {
						t.Errorf("event %d: rrule %s body %s", id, ev.RRuleJSON, ev.JSCalendarJSON)
					}
				}
				listed := st.meta.listings
				if err := calendars.BackfillRecurrenceUntil(ctx, st, slog.Default()); err != nil {
					t.Fatalf("third run: %v", err)
				}
				if st.meta.listings != listed {
					t.Errorf("a completed conversion listed events again")
				}
			})
		})
	}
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

// An all-day series with a date as LocalDateTime until, as the Suite sends a
// date-only UNTIL, includes its last day.
func TestCalendarEvent_Set_AllDayUntilDate(t *testing.T) {
	onBackends(t, func(t *testing.T, f *fixture) {
		calID := makeCalendar(t, f, "Default")
		makeEvent(t, f, calID, map[string]any{
			"uid": "allday@example.test", "title": "Fair", "start": "2026-03-02T00:00:00",
			"duration": "P1D", "showWithoutTime": true,
			"recurrenceRules": []any{map[string]any{"frequency": "daily", "until": "2026-03-04T00:00:00"}},
		})
		if got := march(t, f, "allday@example.test"); got != 3 {
			t.Errorf("%d occurrences, want 3", got)
		}
	})
}
