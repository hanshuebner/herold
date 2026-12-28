package storetest

import (
	"errors"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

// Imported-calendar compliance (issue #594, migration 0126).

const importProvider = store.CalendarProviderGoogle

func mustImportGrant(t *testing.T, s store.Store, email string) store.PrincipalID {
	t.Helper()
	pid := mustInsertPrincipal(t, s, email).ID
	if err := s.Meta().UpsertCalendarGrant(ctxT(t), store.CalendarGrant{
		PrincipalID: pid, Provider: importProvider,
	}); err != nil {
		t.Fatalf("UpsertCalendarGrant: %v", err)
	}
	return pid
}

func importCal(pid store.PrincipalID, remoteID, name string) store.Calendar {
	return store.Calendar{
		PrincipalID:  pid,
		Name:         name,
		IsSubscribed: true,
		IsVisible:    true,
		IsDefault:    true,
		Import: &store.CalendarImport{
			Provider: importProvider, RemoteCalendarID: remoteID, Enabled: true,
		},
	}
}

// calFeed returns the calendar and calendar-event change-feed rows of pid
// after since, plus the new cursor.
func calFeed(t *testing.T, s store.Store, pid store.PrincipalID, since store.ChangeSeq) ([]store.StateChange, store.ChangeSeq) {
	t.Helper()
	rows, err := s.Meta().ReadChangeFeed(ctxT(t), pid, since, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed: %v", err)
	}
	var out []store.StateChange
	for _, r := range rows {
		since = r.Seq
		if r.Kind == store.EntityKindCalendar || r.Kind == store.EntityKindCalendarEvent {
			out = append(out, r)
		}
	}
	return out, since
}

func calStates(t *testing.T, s store.Store, pid store.PrincipalID) (int64, int64) {
	t.Helper()
	st, err := s.Meta().GetJMAPStates(ctxT(t), pid)
	if err != nil {
		t.Fatalf("GetJMAPStates: %v", err)
	}
	return st.Calendar, st.CalendarEvent
}

func testCalendarImport_UpsertAndSync(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	meta := s.Meta()
	pid := mustImportGrant(t, s, "import-a@example.test")

	for _, bad := range []store.Calendar{
		{PrincipalID: pid},
		importCal(pid, "", "x"),
	} {
		if _, err := meta.UpsertImportedCalendar(ctx, bad); !errors.Is(err, store.ErrInvalidArgument) {
			t.Fatalf("Upsert(bad) = %v, want ErrInvalidArgument", err)
		}
	}
	noGrant := mustInsertPrincipal(t, s, "import-nogrant@example.test").ID
	if _, err := meta.UpsertImportedCalendar(ctx, importCal(noGrant, "r1", "x")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Upsert(no grant) = %v, want ErrNotFound", err)
	}
	if _, err := meta.InsertCalendar(ctx, importCal(pid, "r1", "x")); !errors.Is(err, store.ErrInvalidArgument) {
		t.Fatalf("InsertCalendar(with import) = %v, want ErrInvalidArgument", err)
	}

	id, err := meta.UpsertImportedCalendar(ctx, importCal(pid, "r1", "Team"))
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	got, err := meta.GetImportedCalendar(ctx, pid, importProvider, "r1")
	if err != nil {
		t.Fatalf("GetImportedCalendar: %v", err)
	}
	want := store.CalendarImport{Provider: importProvider, RemoteCalendarID: "r1", Enabled: true}
	if got.ID != id || got.Import == nil || *got.Import != want || got.IsDefault || got.Name != "Team" {
		t.Fatalf("imported calendar = %+v import %+v", got, got.Import)
	}
	changes, cursor := calFeed(t, s, pid, 0)
	if len(changes) != 1 || changes[0].Op != store.ChangeOpCreated || changes[0].EntityID != uint64(id) {
		t.Fatalf("create changes = %+v", changes)
	}
	if c, _ := calStates(t, s, pid); c != 1 {
		t.Fatalf("calendar state after create = %d, want 1", c)
	}

	// An unchanged refresh writes nothing; a changed one updates.
	if again, err := meta.UpsertImportedCalendar(ctx, importCal(pid, "r1", "Team")); err != nil || again != id {
		t.Fatalf("Upsert(same) = %d, %v", again, err)
	}
	if changes, _ := calFeed(t, s, pid, cursor); len(changes) != 0 {
		t.Fatalf("unchanged upsert appended %+v", changes)
	}
	color := "#112233"
	ren := importCal(pid, "r1", "Team 2")
	ren.Color = &color
	ren.TimeZoneID = "Europe/Berlin"
	ren.IsVisible = false
	if _, err := meta.UpsertImportedCalendar(ctx, ren); err != nil {
		t.Fatalf("Upsert(changed): %v", err)
	}
	got, _ = meta.GetCalendar(ctx, id)
	if got.Name != "Team 2" || got.Color == nil || *got.Color != color || got.TimeZoneID != "Europe/Berlin" ||
		!got.IsVisible || got.ModSeq != 2 {
		t.Fatalf("after refresh = %+v", got)
	}
	changes, cursor = calFeed(t, s, pid, cursor)
	if len(changes) != 1 || changes[0].Op != store.ChangeOpUpdated {
		t.Fatalf("update changes = %+v", changes)
	}

	// Sync bookkeeping is stored without a change.
	st := store.CalendarSyncState{
		SyncToken:  "tok-1",
		LastSyncAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		LastError:  "slow down",
	}
	if err := meta.UpdateImportedCalendarSync(ctx, id, st); err != nil {
		t.Fatalf("UpdateImportedCalendarSync: %v", err)
	}
	got, _ = meta.GetCalendar(ctx, id)
	if got.Import.SyncToken != st.SyncToken || !got.Import.LastSyncAt.Equal(st.LastSyncAt) ||
		got.Import.LastError != st.LastError || got.ModSeq != 2 {
		t.Fatalf("after sync = %+v import %+v", got, got.Import)
	}
	if changes, _ := calFeed(t, s, pid, cursor); len(changes) != 0 {
		t.Fatalf("sync update appended %+v", changes)
	}
	// A rename keeps the sync state, and UpdateCalendar keeps the source.
	got.Name, got.Import = "Team 3", nil
	if err := meta.UpdateCalendar(ctx, got); err != nil {
		t.Fatalf("UpdateCalendar: %v", err)
	}
	got, _ = meta.GetCalendar(ctx, id)
	if got.Import == nil || got.Import.SyncToken != "tok-1" {
		t.Fatalf("UpdateCalendar changed import: %+v", got.Import)
	}
	_, cursor = calFeed(t, s, pid, cursor)

	// Disable clears the token and holds it empty.
	if err := meta.SetImportedCalendarEnabled(ctx, id, false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	changes, cursor = calFeed(t, s, pid, cursor)
	if len(changes) != 1 || changes[0].Op != store.ChangeOpUpdated {
		t.Fatalf("disable changes = %+v", changes)
	}
	if err := meta.UpdateImportedCalendarSync(ctx, id, st); err != nil {
		t.Fatalf("sync while disabled: %v", err)
	}
	got, _ = meta.GetCalendar(ctx, id)
	if got.Import.Enabled || got.Import.SyncToken != "" {
		t.Fatalf("disabled import = %+v", got.Import)
	}
	// Refresh keeps the user's enabled choice.
	if _, err := meta.UpsertImportedCalendar(ctx, importCal(pid, "r1", "Team 4")); err != nil {
		t.Fatalf("Upsert(disabled): %v", err)
	}
	got, _ = meta.GetCalendar(ctx, id)
	if got.Import.Enabled {
		t.Fatalf("refresh re-enabled the calendar")
	}
	_, cursor = calFeed(t, s, pid, cursor)
	if err := meta.SetImportedCalendarEnabled(ctx, id, false); err != nil {
		t.Fatalf("disable again: %v", err)
	}
	if changes, _ := calFeed(t, s, pid, cursor); len(changes) != 0 {
		t.Fatalf("no-op toggle appended %+v", changes)
	}

	// A calendar owned in Herold is no imported calendar.
	own, err := meta.InsertCalendar(ctx, store.Calendar{PrincipalID: pid, Name: "own"})
	if err != nil {
		t.Fatalf("InsertCalendar: %v", err)
	}
	if err := meta.SetImportedCalendarEnabled(ctx, own, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("toggle own = %v, want ErrNotFound", err)
	}
	if err := meta.UpdateImportedCalendarSync(ctx, own, st); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("sync own = %v, want ErrNotFound", err)
	}
	list, err := meta.ListImportedCalendars(ctx, pid, "")
	if err != nil || len(list) != 1 || list[0].ID != id {
		t.Fatalf("ListImportedCalendars = %+v, %v", list, err)
	}
	if list, err := meta.ListImportedCalendars(ctx, pid, "other"); err != nil || len(list) != 0 {
		t.Fatalf("ListImportedCalendars(other) = %+v, %v", list, err)
	}
}

func testCalendarImport_EventsAndDeletion(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	meta := s.Meta()
	pid := mustImportGrant(t, s, "import-b@example.test")
	other := mustImportGrant(t, s, "import-c@example.test")

	cal := func(p store.PrincipalID, remote string) store.CalendarID {
		t.Helper()
		id, err := meta.UpsertImportedCalendar(ctx, importCal(p, remote, remote))
		if err != nil {
			t.Fatalf("Upsert %s: %v", remote, err)
		}
		return id
	}
	a, b, c := cal(pid, "a"), cal(pid, "b"), cal(pid, "c")
	cal(other, "a")
	own, err := meta.InsertCalendar(ctx, store.Calendar{PrincipalID: pid, Name: "own"})
	if err != nil {
		t.Fatalf("InsertCalendar: %v", err)
	}

	event := func(cid store.CalendarID, uid, remote string) (store.CalendarEventID, error) {
		return meta.InsertCalendarEvent(ctx, store.CalendarEvent{
			CalendarID: cid, PrincipalID: pid, UID: uid, RemoteEventID: remote,
			JSCalendarJSON: []byte("{}"),
		})
	}
	ev, err := event(a, "u1", "g1")
	if err != nil {
		t.Fatalf("event: %v", err)
	}
	if _, err := event(a, "u2", "g1"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate remote id = %v, want ErrConflict", err)
	}
	for _, e := range []struct {
		cal         store.CalendarID
		uid, remote string
	}{{a, "u3", ""}, {a, "u4", ""}, {b, "u1", "g1"}} {
		if _, err := event(e.cal, e.uid, e.remote); err != nil {
			t.Fatalf("event %s: %v", e.uid, err)
		}
	}

	got, err := meta.GetCalendarEventByRemoteID(ctx, a, "g1")
	if err != nil || got.ID != ev || got.RemoteEventID != "g1" {
		t.Fatalf("GetCalendarEventByRemoteID = %+v, %v", got, err)
	}
	for _, remote := range []string{"", "absent"} {
		if _, err := meta.GetCalendarEventByRemoteID(ctx, a, remote); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("GetCalendarEventByRemoteID(%q) = %v, want ErrNotFound", remote, err)
		}
	}
	got.Summary, got.RemoteEventID = "changed", ""
	if err := meta.UpdateCalendarEvent(ctx, got); err != nil {
		t.Fatalf("UpdateCalendarEvent: %v", err)
	}
	if got, err := meta.GetCalendarEvent(ctx, ev); err != nil || got.RemoteEventID != "g1" || got.Summary != "changed" {
		t.Fatalf("after update = %+v, %v", got, err)
	}

	if err := meta.UpsertCalendarEventLink(ctx, store.CalendarEventLink{
		PrincipalID: pid, Provider: importProvider, ICalUID: "l1", RemoteEventID: "g9",
	}); err != nil {
		t.Fatalf("UpsertCalendarEventLink: %v", err)
	}
	if l, err := meta.GetCalendarEventLinkByRemoteID(ctx, pid, importProvider, "g9"); err != nil || l.ICalUID != "l1" {
		t.Fatalf("GetCalendarEventLinkByRemoteID = %+v, %v", l, err)
	}
	if _, err := meta.GetCalendarEventLinkByRemoteID(ctx, other, importProvider, "g9"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("link of another principal = %v, want ErrNotFound", err)
	}

	// Delete one imported calendar.
	_, cursor := calFeed(t, s, pid, 0)
	cs, es := calStates(t, s, pid)
	if err := meta.DeleteImportedCalendar(ctx, pid, importProvider, "b"); err != nil {
		t.Fatalf("DeleteImportedCalendar: %v", err)
	}
	if err := meta.DeleteImportedCalendar(ctx, pid, importProvider, "b"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("delete again = %v, want ErrNotFound", err)
	}
	changes, cursor := calFeed(t, s, pid, cursor)
	if len(changes) != 2 || changes[0].Kind != store.EntityKindCalendarEvent ||
		changes[1].Kind != store.EntityKindCalendar || changes[1].EntityID != uint64(b) ||
		changes[1].Op != store.ChangeOpDestroyed {
		t.Fatalf("delete changes = %+v", changes)
	}
	if cs2, es2 := calStates(t, s, pid); cs2 != cs+1 || es2 != es+1 {
		t.Fatalf("states = %d/%d, want %d/%d", cs2, es2, cs+1, es+1)
	}

	// Delete all of the grant: a (3 events) and c (none).
	if _, err := meta.DeleteImportedCalendars(ctx, pid, ""); !errors.Is(err, store.ErrInvalidArgument) {
		t.Fatalf("DeleteImportedCalendars(empty) = %v", err)
	}
	n, err := meta.DeleteImportedCalendars(ctx, pid, importProvider)
	if err != nil || n != 2 {
		t.Fatalf("DeleteImportedCalendars = %d, %v; want 2", n, err)
	}
	changes, _ = calFeed(t, s, pid, cursor)
	if len(changes) != 5 {
		t.Fatalf("delete-all changes = %+v", changes)
	}
	for _, id := range []store.CalendarID{a, c} {
		if _, err := meta.GetCalendar(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("calendar %d survived: %v", id, err)
		}
	}
	if _, err := meta.GetCalendar(ctx, own); err != nil {
		t.Fatalf("own calendar removed: %v", err)
	}
	if list, err := meta.ListImportedCalendars(ctx, other, importProvider); err != nil || len(list) != 1 {
		t.Fatalf("other principal = %+v, %v", list, err)
	}

	// Removing the grant removes its imported calendars.
	_, cursor = calFeed(t, s, other, 0)
	if err := meta.DeleteCalendarGrant(ctx, other, importProvider); err != nil {
		t.Fatalf("DeleteCalendarGrant: %v", err)
	}
	if list, err := meta.ListImportedCalendars(ctx, other, ""); err != nil || len(list) != 0 {
		t.Fatalf("after grant delete = %+v, %v", list, err)
	}
	if changes, _ := calFeed(t, s, other, cursor); len(changes) != 1 || changes[0].Op != store.ChangeOpDestroyed {
		t.Fatalf("grant delete changes = %+v", changes)
	}
}

func testCalendarImport_ActiveGrants(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	meta := s.Meta()
	a := mustImportGrant(t, s, "import-d@example.test")
	b := mustImportGrant(t, s, "import-e@example.test")
	if err := meta.SetCalendarGrantStatus(ctx, a, importProvider, store.CalendarGrantStatusNeedsConsent); err != nil {
		t.Fatalf("SetCalendarGrantStatus: %v", err)
	}
	got, err := meta.ListActiveCalendarGrants(ctx, importProvider)
	if err != nil || len(got) != 1 || got[0].PrincipalID != b {
		t.Fatalf("ListActiveCalendarGrants = %+v, %v", got, err)
	}
}
