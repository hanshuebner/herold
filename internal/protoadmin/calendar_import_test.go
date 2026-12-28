package protoadmin_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/store"
)

type importedCalendarView struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Color      string     `json:"color"`
	Enabled    bool       `json:"enabled"`
	LastSyncAt *time.Time `json:"last_sync_at"`
	LastError  string     `json:"last_error"`
}

type calendarGrantView struct {
	Provider     string                 `json:"provider"`
	AccountEmail string                 `json:"account_email"`
	Calendars    []importedCalendarView `json:"calendars"`
}

// seedImportedCalendar gives pid a grant and returns the id of an imported
// calendar with the provider id remote.
func seedImportedCalendar(t *testing.T, st store.Store, pid uint64, remote string) store.CalendarID {
	t.Helper()
	ctx := t.Context()
	if err := st.Meta().UpsertCalendarGrant(ctx, store.CalendarGrant{
		PrincipalID: store.PrincipalID(pid), Provider: store.CalendarProviderGoogle,
		RefreshTokenSealed: []byte("sealed"), Status: store.CalendarGrantStatusActive,
		Scope: calendargrant.ScopeCalendarList, AccountEmail: "me@gmail.example.test",
	}); err != nil {
		t.Fatal(err)
	}
	color := "#112233"
	id, err := st.Meta().UpsertImportedCalendar(ctx, store.Calendar{
		PrincipalID: store.PrincipalID(pid), Name: remote, Color: &color,
		Import: &store.CalendarImport{Provider: store.CalendarProviderGoogle, RemoteCalendarID: remote, Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCalendarImportAPI(t *testing.T) {
	for _, b := range openSubmissionBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			svc := &calendargrant.Service{DataKey: bytes.Repeat([]byte{3}, 32)}
			h := newHarnessWithStoreOpts(t, b.fs, b.clk, func(o *protoadmin.Options) {
				o.CalendarGrants = protoadmin.CalendarGrantOptions{Service: svc, Plugin: stubCalendarPlugin{}}
			})
			svc.Store = h.h.Store
			ctx := t.Context()
			_, adminKey := h.bootstrap("sa@example.com")
			if res, buf := h.doRequest("POST", "/api/v1/calendar/oauth-clients", adminKey, calendarClientBody()); res.StatusCode != http.StatusCreated {
				t.Fatalf("create client = %d: %s", res.StatusCode, buf)
			}
			pid := h.createPrincipal(adminKey, "user@example.com")
			_, key := h.createScopedAPIKey(adminKey, pid, []string{"end-user"}, false)
			other := h.createPrincipal(adminKey, "other@example.com")

			calID := seedImportedCalendar(t, h.h.Store, pid, "team")
			otherID := seedImportedCalendar(t, h.h.Store, other, "private")
			ownID, err := h.h.Store.Meta().InsertCalendar(ctx, store.Calendar{
				PrincipalID: store.PrincipalID(pid), Name: "Own",
			})
			if err != nil {
				t.Fatal(err)
			}

			base := "/api/v1/principals/" + pidStr(pid) + "/calendar-grants"
			list := func() []calendarGrantView {
				t.Helper()
				res, buf := h.doRequest("GET", base, key, nil)
				if res.StatusCode != http.StatusOK {
					t.Fatalf("list = %d: %s", res.StatusCode, buf)
				}
				var out []calendarGrantView
				if err := json.Unmarshal(buf, &out); err != nil {
					t.Fatalf("list body %s: %v", buf, err)
				}
				return out
			}
			calPath := func(id store.CalendarID) string {
				return base + "/google/calendars/" + pidStr(uint64(id))
			}

			got := list()
			if len(got) != 1 || got[0].AccountEmail != "me@gmail.example.test" || len(got[0].Calendars) != 1 {
				t.Fatalf("list = %+v", got)
			}
			want := importedCalendarView{ID: pidStr(uint64(calID)), Name: "team", Color: "#112233", Enabled: true}
			if got[0].Calendars[0] != want {
				t.Fatalf("calendar = %+v, want %+v", got[0].Calendars[0], want)
			}

			syncedAt := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
			if err := h.h.Store.Meta().UpdateImportedCalendarSync(ctx, calID, store.CalendarSyncState{
				SyncToken: "tok", LastSyncAt: syncedAt, LastError: "rate limited",
			}); err != nil {
				t.Fatal(err)
			}
			c := list()[0].Calendars[0]
			if c.LastSyncAt == nil || !c.LastSyncAt.Equal(syncedAt) || c.LastError != "rate limited" {
				t.Fatalf("sync state = %+v", c)
			}

			for _, enabled := range []bool{false, true} {
				res, buf := h.doRequest("PATCH", calPath(calID), key, map[string]any{"enabled": enabled})
				var view importedCalendarView
				if err := json.Unmarshal(buf, &view); err != nil || res.StatusCode != http.StatusOK ||
					view.Enabled != enabled || view.ID != want.ID {
					t.Fatalf("patch enabled=%v = %d: %s", enabled, res.StatusCode, buf)
				}
				if got := list()[0].Calendars[0].Enabled; got != enabled {
					t.Fatalf("listed enabled = %v, want %v", got, enabled)
				}
			}
			entries, err := h.h.Store.Meta().ListAuditLog(ctx, store.AuditLogFilter{Action: "calendar.import.set_enabled"})
			if err != nil || len(entries) != 2 {
				t.Fatalf("audit entries = %d (%v), want 2", len(entries), err)
			}

			// Another principal's calendar, an own calendar and unknown ids
			// are not found.
			off := map[string]any{"enabled": false}
			for name, path := range map[string]string{
				"another's":    calPath(otherID),
				"not imported": calPath(ownID),
				"unknown":      calPath(999999),
				"malformed":    base + "/google/calendars/abc",
				"provider":     base + "/outlook/calendars/" + want.ID,
			} {
				if res, buf := h.doRequest("PATCH", path, key, off); res.StatusCode != http.StatusNotFound {
					t.Errorf("%s = %d, want 404: %s", name, res.StatusCode, buf)
				}
			}
			otherPath := "/api/v1/principals/" + pidStr(other) + "/calendar-grants/google/calendars/" + pidStr(uint64(otherID))
			for name, k := range map[string]string{"user": key, "admin": adminKey} {
				if res, buf := h.doRequest("PATCH", otherPath, k, off); res.StatusCode != http.StatusForbidden {
					t.Errorf("%s on another principal = %d, want 403: %s", name, res.StatusCode, buf)
				}
			}
			if res, buf := h.doRequest("PATCH", calPath(calID), key, map[string]any{}); res.StatusCode != http.StatusBadRequest {
				t.Errorf("empty body = %d, want 400: %s", res.StatusCode, buf)
			}
			if cal, err := h.h.Store.Meta().GetCalendar(ctx, otherID); err != nil || !cal.Import.Enabled {
				t.Fatalf("other principal's calendar changed: %+v (%v)", cal, err)
			}

			// Disconnect removes the principal's imported calendars only.
			if res, buf := h.doRequest("DELETE", base+"/google", key, nil); res.StatusCode != http.StatusNoContent {
				t.Fatalf("disconnect = %d: %s", res.StatusCode, buf)
			}
			if rows, err := h.h.Store.Meta().ListImportedCalendars(ctx, store.PrincipalID(pid), ""); err != nil || len(rows) != 0 {
				t.Fatalf("imported calendars after disconnect = %+v (%v)", rows, err)
			}
			for _, id := range []store.CalendarID{ownID, otherID} {
				if _, err := h.h.Store.Meta().GetCalendar(ctx, id); err != nil {
					t.Fatalf("calendar %d after disconnect: %v", id, err)
				}
			}
			if got := list(); len(got) != 0 {
				t.Fatalf("list after disconnect = %+v", got)
			}
		})
	}
}
