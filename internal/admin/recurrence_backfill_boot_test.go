package admin

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storesqlite"
)

// TestStartServer_ConvertsStoredInvitationUntil: a boot converts the UTC
// recurrence until of a stored invitation to the event's clock (issue #596).
func TestStartServer_ConvertsStoredInvitationUntil(t *testing.T) {
	ctx := context.Background()
	_, cfg := minimalConfigFixture(t)
	open := func() store.Store {
		st, err := storesqlite.Open(ctx, cfg.Server.Storage.SQLite.Path, discardLogger(), clock.NewReal())
		if err != nil {
			t.Fatalf("storesqlite.Open: %v", err)
		}
		return st
	}
	st := open()
	p, err := st.Meta().InsertPrincipal(ctx, store.Principal{Kind: store.PrincipalKindUser, CanonicalEmail: "a@test.local"})
	if err != nil {
		t.Fatalf("InsertPrincipal: %v", err)
	}
	cal, err := st.Meta().InsertCalendar(ctx, store.Calendar{PrincipalID: p.ID, Name: "Calendar"})
	if err != nil {
		t.Fatalf("InsertCalendar: %v", err)
	}
	start := time.Date(2026, 3, 2, 8, 0, 0, 0, time.UTC)
	id, err := st.Meta().InsertCalendarEvent(ctx, store.CalendarEvent{
		PrincipalID: p.ID, CalendarID: cal, UID: "legacy@example.test", IsRecurring: true,
		Start: start, End: start.Add(time.Hour),
		JSCalendarJSON: []byte(`{"@type":"Event","uid":"legacy@example.test","start":"2026-03-02T09:00:00",` +
			`"timeZone":"Europe/Berlin","updated":"2026-02-01T10:00:00Z",` +
			`"participants":{"organizer":{"roles":{"owner":true}}},` +
			`"recurrenceRules":[{"frequency":"daily","until":"2026-03-04T08:00:00"}]}`),
	})
	if err != nil {
		t.Fatalf("InsertCalendarEvent: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	_, done, cancel := startTestServerWithConfig(t, cfg)
	cancel()
	<-done

	st = open()
	defer st.Close()
	ev, err := st.Meta().GetCalendarEvent(ctx, id)
	if err != nil {
		t.Fatalf("GetCalendarEvent: %v", err)
	}
	if !strings.Contains(string(ev.JSCalendarJSON), `"until":"2026-03-04T09:00:00"`) {
		t.Fatalf("body = %s", ev.JSCalendarJSON)
	}
}
