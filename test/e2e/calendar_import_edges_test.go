package e2e

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/protojmap/calendars"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/gimport"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
	"github.com/hanshuebner/herold/test/e2e/fixtures"
)

type fakeTokens struct{ fake *fakegcal.Server }

func (f fakeTokens) AccessToken(context.Context, store.PrincipalID, string) (string, error) {
	return f.fake.NewAccessToken(), nil
}

func (fakeTokens) MarkNeedsConsent(context.Context, store.PrincipalID, string) error { return nil }

// importEnv is one principal with a Google grant, imported from fakegcal
// through the real plugin.
type importEnv struct {
	t      *testing.T
	ctx    context.Context
	st     store.Store
	fake   *fakegcal.Server
	pid    store.PrincipalID
	opts   gimport.Options
	worker *gimport.Supervisor
}

func runImportEnv(t *testing.T, fn func(e *importEnv)) {
	if testing.Short() {
		t.Skip("integration test: builds a plugin binary")
	}
	if runtime.GOOS == "windows" {
		t.Skip("plugin supervisor uses POSIX signals")
	}
	fixtures.Run(t, func(t *testing.T, newStore fixtures.BackendFactory) {
		st := fixtures.Prepare(t, newStore)
		ctx := context.Background()
		fake := fakegcal.New(t, fakegcal.Options{ClientID: gcalClientID, ClientSecret: gcalSecret})
		p, err := st.Meta().InsertPrincipal(ctx, store.Principal{
			Kind: store.PrincipalKindUser, CanonicalEmail: "edges-" + t.Name() + "@example.test",
		})
		if err != nil {
			t.Fatalf("InsertPrincipal: %v", err)
		}
		if err := st.Meta().UpsertCalendarGrant(ctx, store.CalendarGrant{
			PrincipalID: p.ID, Provider: store.CalendarProviderGoogle,
			Status: store.CalendarGrantStatusActive, RefreshTokenSealed: []byte("x"),
		}); err != nil {
			t.Fatalf("UpsertCalendarGrant: %v", err)
		}
		e := &importEnv{t: t, ctx: ctx, st: st, fake: fake, pid: p.ID, opts: gimport.Options{
			Store: st, Tokens: fakeTokens{fake}, Calendar: startGoogleCalendarPlugin(t, fake),
			Clock: clock.NewReal(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		}}
		e.worker = gimport.New(e.opts)
		fn(e)
	})
}

func (e *importEnv) sync() {
	e.t.Helper()
	if err := e.worker.SyncOnce(e.ctx, e.pid); err != nil {
		e.t.Fatalf("sync: %v", err)
	}
}

// imported returns the events of the imported calendars.
func (e *importEnv) imported() []store.CalendarEvent {
	e.t.Helper()
	cals, err := e.st.Meta().ListImportedCalendars(e.ctx, e.pid, store.CalendarProviderGoogle)
	if err != nil {
		e.t.Fatalf("ListImportedCalendars: %v", err)
	}
	var out []store.CalendarEvent
	for _, c := range cals {
		rows, err := e.st.Meta().ListCalendarEvents(e.ctx, store.CalendarEventFilter{CalendarID: &c.ID})
		if err != nil {
			e.t.Fatalf("ListCalendarEvents: %v", err)
		}
		out = append(out, rows...)
	}
	return out
}

func (e *importEnv) expect(when string, want ...string) {
	e.t.Helper()
	got := []string{}
	for _, r := range e.imported() {
		got = append(got, r.Summary)
	}
	sort.Strings(got)
	sort.Strings(want)
	if !slices.Equal(got, want) {
		e.t.Fatalf("%s: imported = %q, want %q", when, got, want)
	}
}

func (e *importEnv) bumpEvents() {
	e.t.Helper()
	if _, err := e.st.Meta().IncrementJMAPState(e.ctx, e.pid, store.JMAPStateKindCalendarEvent); err != nil {
		e.t.Fatalf("IncrementJMAPState: %v", err)
	}
}

// ownEvent stores an event with uid in a calendar of the principal's own.
func (e *importEnv) ownEvent(uid string) store.CalendarEventID {
	e.t.Helper()
	cal, err := e.st.Meta().InsertCalendar(e.ctx, store.Calendar{PrincipalID: e.pid, Name: "Own " + uid})
	if err != nil {
		e.t.Fatalf("InsertCalendar: %v", err)
	}
	id, err := e.st.Meta().InsertCalendarEvent(e.ctx, store.CalendarEvent{
		CalendarID: cal, PrincipalID: e.pid, UID: uid, Summary: "own",
		JSCalendarJSON: []byte(`{"@type":"Event","uid":"` + uid + `","start":"2026-03-02T09:00:00"}`),
	})
	if err != nil {
		e.t.Fatalf("InsertCalendarEvent: %v", err)
	}
	e.bumpEvents()
	return id
}

func (e *importEnv) deleteOwn(id store.CalendarEventID) {
	e.t.Helper()
	if err := e.st.Meta().DeleteCalendarEvent(e.ctx, id); err != nil {
		e.t.Fatalf("DeleteCalendarEvent: %v", err)
	}
	e.bumpEvents()
}

func gEvent(id, uid, summary, start, end string) map[string]any {
	ev := gTimed(summary, start, end)
	ev["id"], ev["iCalUID"] = id, uid
	return ev
}

// gInstance is one occurrence of a series the listing does not carry.
func gInstance(series, stamp, summary, original, start, end string) map[string]any {
	ev := gEvent(series+"_"+stamp, series+"@google.com", summary, start, end)
	ev["recurringEventId"] = series
	ev["originalStartTime"] = gOriginal(original)
	return ev
}

// TestCalendarImport_ReusedUIDOnFullRead: a full read in which a new event id
// carries the iCalUID of a row the listing no longer holds imports the new
// event (issue #596).
func TestCalendarImport_ReusedUIDOnFullRead(t *testing.T) {
	runImportEnv(t, func(e *importEnv) {
		e.fake.PutEvent("primary", gEvent("old", "same@example.test", "Old", "2026-03-02T09:00:00+01:00", "2026-03-02T10:00:00+01:00"))
		e.sync()
		e.expect("first import", "Old")
		e.fake.DeleteEvent("primary", "old")
		e.fake.PurgeDeleted()
		e.fake.PutEvent("primary", gEvent("new", "same@example.test", "New", "2026-03-02T11:00:00+01:00", "2026-03-02T12:00:00+01:00"))
		e.fake.ExpireSyncTokens("")
		e.sync()
		e.expect("after the full read", "New")
	})
}

// TestCalendarImport_InstanceWithoutSeries: instances of a series the account
// does not see are events of their own, follow their changes, and give way to
// the series once it is listed (issue #596).
func TestCalendarImport_InstanceWithoutSeries(t *testing.T) {
	runImportEnv(t, func(e *importEnv) {
		first := gInstance("ser", "20260309T080000Z", "First", "2026-03-09T09:00:00+01:00", "2026-03-09T09:00:00+01:00", "2026-03-09T10:00:00+01:00")
		e.fake.PutEvent("primary", first)
		e.sync()
		e.expect("one instance", "First")
		row := e.imported()[0]
		if row.UID != "ser@google.com" || row.IsRecurring {
			t.Fatalf("instance row uid=%q recurring=%v", row.UID, row.IsRecurring)
		}
		var body map[string]any
		if err := json.Unmarshal(row.JSCalendarJSON, &body); err != nil {
			t.Fatalf("body: %v", err)
		}
		if body["recurrenceId"] != "2026-03-09T09:00:00" {
			t.Fatalf("recurrenceId = %v", body["recurrenceId"])
		}

		e.fake.PutEvent("primary", gInstance("ser", "20260316T080000Z", "Second", "2026-03-16T09:00:00+01:00", "2026-03-16T09:00:00+01:00", "2026-03-16T10:00:00+01:00"))
		e.sync()
		e.expect("two instances", "First", "Second")
		e.fake.PutEvent("primary", gInstance("ser", "20260316T080000Z", "Second moved", "2026-03-16T09:00:00+01:00", "2026-03-16T11:00:00+01:00", "2026-03-16T12:00:00+01:00"))
		e.sync()
		e.expect("instance changed", "First", "Second moved")
		e.fake.ExpireSyncTokens("")
		e.sync()
		e.expect("full read", "First", "Second moved")
		e.fake.CancelInstance("primary", "ser", gOriginal("2026-03-16T09:00:00+01:00"))
		// CancelInstance names the id by the original start in UTC.
		e.sync()
		e.expect("instance cancelled", "First")

		series := gTimed("Series", "2026-03-09T09:00:00+01:00", "2026-03-09T10:00:00+01:00", "RRULE:FREQ=WEEKLY;COUNT=3")
		series["id"], series["iCalUID"] = "ser", "ser@google.com"
		e.fake.PutEvent("primary", series)
		e.sync()
		e.expect("series listed", "Series")
	})
}

// TestCalendarImport_DuplicateGivesBack: an imported copy left out or removed
// because of an own event is imported on the pass after the own event is
// deleted, also by a worker started after the deletion (issue #596).
func TestCalendarImport_DuplicateGivesBack(t *testing.T) {
	runImportEnv(t, func(e *importEnv) {
		own := e.ownEvent("never@example.test")
		e.fake.PutEvent("primary", gEvent("never", "never@example.test", "Never imported", "2026-03-02T09:00:00+01:00", "2026-03-02T10:00:00+01:00"))
		e.fake.PutEvent("primary", gEvent("later", "later@example.test", "Removed later", "2026-03-03T09:00:00+01:00", "2026-03-03T10:00:00+01:00"))
		e.sync()
		e.expect("left out", "Removed later")
		e.deleteOwn(own)
		e.sync()
		e.expect("own copy deleted", "Never imported", "Removed later")

		own = e.ownEvent("later@example.test")
		e.sync()
		e.expect("own copy gained", "Never imported")
		e.deleteOwn(own)
		e.sync()
		e.expect("own copy deleted again", "Never imported", "Removed later")

		own = e.ownEvent("later@example.test")
		e.sync()
		e.deleteOwn(own)
		e.worker = gimport.New(e.opts)
		e.sync()
		e.expect("after a restart", "Never imported", "Removed later")
	})
}

// TestCalendarImport_AllDayExceptions: a moved, a renamed and a cancelled
// occurrence of an all-day series land as overrides of their dates.
func TestCalendarImport_AllDayExceptions(t *testing.T) {
	runImportEnv(t, func(e *importEnv) {
		day := func(d string) map[string]any { return map[string]any{"date": d} }
		allDay := func(summary, start, end string) map[string]any {
			return map[string]any{"summary": summary, "start": day(start), "end": day(end)}
		}
		series := allDay("Holiday", "2026-04-06", "2026-04-07")
		series["recurrence"] = []string{"RRULE:FREQ=WEEKLY;COUNT=4"}
		id := e.fake.PutEvent("primary", series)
		e.fake.PutException("primary", id, day("2026-04-13"), allDay("Moved", "2026-04-14", "2026-04-15"))
		e.fake.CancelInstance("primary", id, day("2026-04-20"))
		check := func(when string, wantKeys ...string) {
			t.Helper()
			rows := e.imported()
			if len(rows) != 1 {
				t.Fatalf("%s: rows = %d", when, len(rows))
			}
			var body struct {
				ShowWithoutTime bool                      `json:"showWithoutTime"`
				Overrides       map[string]map[string]any `json:"recurrenceOverrides"`
			}
			if err := json.Unmarshal(rows[0].JSCalendarJSON, &body); err != nil {
				t.Fatalf("body: %v", err)
			}
			keys := []string{}
			for k := range body.Overrides {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			moved := body.Overrides["2026-04-13T00:00:00"]
			if !body.ShowWithoutTime || !slices.Equal(keys, wantKeys) ||
				moved["title"] != "Moved" || moved["start"] != "2026-04-14T00:00:00" ||
				body.Overrides["2026-04-20T00:00:00"]["excluded"] != true {
				t.Fatalf("%s: %s", when, rows[0].JSCalendarJSON)
			}
		}
		e.sync()
		check("first import", "2026-04-13T00:00:00", "2026-04-20T00:00:00")
		series["id"] = id
		series["summary"] = "Holidays"
		e.fake.PutEvent("primary", series)
		e.sync()
		check("after renaming the series", "2026-04-13T00:00:00", "2026-04-20T00:00:00")
	})
}

// TestCalendarImport_ExceptionOnRDate: an exception on an occurrence an RDATE
// line adds survives a change of its series.
func TestCalendarImport_ExceptionOnRDate(t *testing.T) {
	runImportEnv(t, func(e *importEnv) {
		series := gTimed("Series", "2026-03-09T09:00:00+01:00", "2026-03-09T10:00:00+01:00",
			"RRULE:FREQ=WEEKLY;COUNT=2", "RDATE;TZID=Europe/Berlin:20260401T090000")
		id := e.fake.PutEvent("primary", series)
		e.fake.PutException("primary", id, gOriginal("2026-04-01T09:00:00+02:00"),
			gTimed("Extra", "2026-04-01T11:00:00+02:00", "2026-04-01T12:00:00+02:00"))
		check := func(when string) {
			t.Helper()
			var body struct {
				Overrides map[string]map[string]any `json:"recurrenceOverrides"`
			}
			rows := e.imported()
			if len(rows) != 1 {
				t.Fatalf("%s: rows = %d", when, len(rows))
			}
			if err := json.Unmarshal(rows[0].JSCalendarJSON, &body); err != nil {
				t.Fatalf("body: %v", err)
			}
			if body.Overrides["2026-04-01T09:00:00"]["title"] != "Extra" {
				t.Fatalf("%s: %s", when, rows[0].JSCalendarJSON)
			}
		}
		e.sync()
		check("first import")
		series["id"], series["summary"] = id, "Series renamed"
		e.fake.PutEvent("primary", series)
		e.sync()
		check("after renaming the series")
	})
}

// TestCalendarImport_UntilConversion: an imported series keeps its local
// until through the conversion of stored rows and the full read after it,
// whether an earlier version or this one wrote the row.
func TestCalendarImport_UntilConversion(t *testing.T) {
	runImportEnv(t, func(e *importEnv) {
		e.fake.PutEvent("primary", gTimed("Series", "2026-03-02T09:00:00+01:00", "2026-03-02T10:00:00+01:00",
			"RRULE:FREQ=DAILY;UNTIL=20260304T080000Z"))
		const local, utc = `"until":"2026-03-04T09:00:00"`, `"until":"2026-03-04T08:00:00"`
		convertAndRead := func(when string) {
			t.Helper()
			if err := calendars.BackfillRecurrenceUntil(e.ctx, e.st, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
				t.Fatalf("%s: backfill: %v", when, err)
			}
			e.worker = gimport.New(e.opts)
			e.sync()
			if body := string(e.imported()[0].JSCalendarJSON); !strings.Contains(body, local) {
				t.Fatalf("%s: %s", when, body)
			}
		}
		e.sync()
		row := e.imported()[0]
		if !strings.Contains(string(row.JSCalendarJSON), local) {
			t.Fatalf("first import: %s", row.JSCalendarJSON)
		}
		// The row as the earlier version stored it: UTC clock, no marker.
		row.JSCalendarJSON = []byte(strings.NewReplacer(local, utc, `"netzhansa.com:untilClock":true,`, ``).
			Replace(string(row.JSCalendarJSON)))
		if err := e.st.Meta().UpdateCalendarEvent(e.ctx, row); err != nil {
			t.Fatalf("UpdateCalendarEvent: %v", err)
		}
		convertAndRead("row of the earlier version")
	})
}
