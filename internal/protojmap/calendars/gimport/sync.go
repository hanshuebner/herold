package gimport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"

	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/imip"
	"github.com/hanshuebner/herold/internal/store"
)

// pageLimit is the page size of the store's event listing.
const pageLimit = 1000

// freeBusyRole is the access role that shows busy times only; such a calendar
// has no events to mirror.
const freeBusyRole = "freeBusyReader"

var colorRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// reconnectMessage is the LastError of a grant the provider refuses.
const reconnectMessage = "access to the Google account was refused; connect it again"

// SyncOnce runs one import cycle of the principal's grant: the calendar list,
// then the changes of every enabled calendar; a disabled one is emptied. The
// enabled flags are read from the store on every cycle. An error wrapping
// imip.ErrNoCalendarGrant or plugin.ErrCalendarUnauthorized means the grant
// needs the user; every other error is worth a retry. A sentence naming the
// failure is recorded on the imported calendars; a cycle that met a plugin not
// ready records nothing.
func (s *Supervisor) SyncOnce(ctx context.Context, pid store.PrincipalID) error {
	err := s.syncGrant(ctx, pid)
	if err == nil || ctx.Err() != nil {
		return err
	}
	if errors.Is(err, plugin.ErrCalendarUnauthorized) {
		s.refused(ctx, pid, err)
	}
	if !errors.Is(err, plugin.ErrCalendarNotReady) {
		s.recordError(ctx, pid, calendarErrorMessage(err))
	}
	return err
}

func stopsWorker(err error) bool {
	return errors.Is(err, imip.ErrNoCalendarGrant) || errors.Is(err, plugin.ErrCalendarUnauthorized)
}

// refused marks the grant as needing consent and audits the refusal.
func (s *Supervisor) refused(ctx context.Context, pid store.PrincipalID, cause error) {
	email := ""
	if g, err := s.opts.Store.Meta().GetCalendarGrant(ctx, pid, s.opts.Provider); err == nil {
		email = g.AccountEmail
	}
	if err := s.opts.Tokens.MarkNeedsConsent(ctx, pid, s.opts.Provider); err != nil {
		s.opts.Logger.WarnContext(ctx, "gimport: mark grant needs-consent", slog.Any("err", err))
	}
	err := s.opts.Store.Meta().AppendAuditLog(ctx, store.AuditLogEntry{
		At:        s.opts.Clock.Now(),
		ActorKind: store.ActorSystem,
		ActorID:   "system",
		Action:    "calendar.grant.needs_consent",
		Subject:   fmt.Sprintf("principal:%d", pid),
		Outcome:   store.OutcomeFailure,
		Message:   "provider refused the access token of " + email,
		Metadata:  map[string]string{"provider": s.opts.Provider, "email": email, "detail": cause.Error(), "source": "import"},
	})
	if err != nil {
		s.opts.Logger.WarnContext(ctx, "gimport: append audit log", slog.Any("err", err))
	}
}

func (s *Supervisor) recordError(ctx context.Context, pid store.PrincipalID, msg string) {
	cals, err := s.opts.Store.Meta().ListImportedCalendars(ctx, pid, s.opts.Provider)
	if err != nil {
		s.opts.Logger.WarnContext(ctx, "gimport: list imported calendars", slog.Any("err", err))
		return
	}
	for _, c := range cals {
		if c.Import.Enabled {
			s.recordCalendarError(ctx, c, msg)
		}
	}
}

func (s *Supervisor) recordCalendarError(ctx context.Context, c store.Calendar, msg string) {
	err := s.opts.Store.Meta().UpdateImportedCalendarSync(ctx, c.ID, store.CalendarSyncState{
		SyncToken:  c.Import.SyncToken,
		LastSyncAt: c.Import.LastSyncAt,
		LastError:  msg,
	})
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.opts.Logger.WarnContext(ctx, "gimport: record sync error", slog.Any("err", err))
	}
}

func (s *Supervisor) syncGrant(ctx context.Context, pid store.PrincipalID) error {
	if s.opts.Calendar == nil {
		return s.failGrant(ctx, pid, msgNoConnector, errNoConnector)
	}
	token, err := s.opts.Tokens.AccessToken(ctx, pid, s.opts.Provider)
	if err != nil {
		return s.failGrant(ctx, pid, tokenErrorMessage(err), err)
	}
	if err := s.giveBack(ctx, pid); err != nil {
		return err
	}
	if err := s.syncCalendarList(ctx, pid, token); err != nil {
		return s.failGrant(ctx, pid, listErrorMessage(err), err)
	}
	s.setGrantError(ctx, pid, "")
	cals, err := s.opts.Store.Meta().ListImportedCalendars(ctx, pid, s.opts.Provider)
	if err != nil {
		return err
	}
	for _, c := range cals {
		if !c.Import.Enabled {
			// The user switched this calendar off; re-enabling it reads it
			// in full.
			if err := s.clear(ctx, c); err != nil {
				return err
			}
			s.forget(c.ID)
			continue
		}
		err := s.syncCalendar(ctx, token, c)
		switch {
		case err == nil:
		case errors.Is(err, plugin.ErrCalendarNotFound), errors.Is(err, plugin.ErrCalendarInvalid):
			// The failure is this calendar's own; the others still sync.
			s.opts.Logger.WarnContext(ctx, "gimport: calendar not readable",
				slog.Uint64("calendar_id", uint64(c.ID)), slog.Any("err", err))
			s.recordCalendarError(ctx, c, calendarErrorMessage(err))
		default:
			return err
		}
	}
	return s.dedupe(ctx, pid)
}

// clear removes every event of a calendar.
func (s *Supervisor) clear(ctx context.Context, c store.Calendar) error {
	events, err := s.events(ctx, c.ID)
	if err != nil {
		return err
	}
	for _, ev := range events {
		if err := s.delete(ctx, c.PrincipalID, ev.ID); err != nil {
			return err
		}
	}
	return nil
}

// syncCalendarList makes the imported calendars match the account's list.
func (s *Supervisor) syncCalendarList(ctx context.Context, pid store.PrincipalID, token string) error {
	infos, err := s.opts.Calendar.ListCalendars(ctx, plugin.CalendarListCalendarsParams{AccessToken: token})
	if err != nil {
		return err
	}
	meta := s.opts.Store.Meta()
	wanted := map[string]bool{}
	for _, in := range infos {
		if in.ID == "" || in.Deleted || in.AccessRole == freeBusyRole {
			continue
		}
		wanted[in.ID] = true
		c := store.Calendar{
			PrincipalID:  pid,
			Name:         in.Summary,
			Description:  in.Description,
			TimeZoneID:   in.TimeZone,
			IsSubscribed: true,
			IsVisible:    true,
			Import: &store.CalendarImport{
				Provider:         s.opts.Provider,
				RemoteCalendarID: in.ID,
				Enabled:          true,
			},
		}
		if c.Name == "" {
			c.Name = in.ID
		}
		if colorRe.MatchString(in.Color) {
			color := in.Color
			c.Color = &color
		}
		if _, err := meta.UpsertImportedCalendar(ctx, c); err != nil {
			return fmt.Errorf("gimport: upsert calendar: %w", err)
		}
	}
	have, err := meta.ListImportedCalendars(ctx, pid, s.opts.Provider)
	if err != nil {
		return err
	}
	for _, c := range have {
		if wanted[c.Import.RemoteCalendarID] {
			continue
		}
		err := meta.DeleteImportedCalendar(ctx, pid, s.opts.Provider, c.Import.RemoteCalendarID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("gimport: delete calendar: %w", err)
		}
	}
	return nil
}

// syncCalendar applies the changes of one calendar and stores the new sync
// token. The first read of a calendar by this Supervisor is a full one, as is
// the read after an expired token.
func (s *Supervisor) syncCalendar(ctx context.Context, token string, c store.Calendar) error {
	params := plugin.CalendarListChangesParams{
		AccessToken: token,
		CalendarID:  c.Import.RemoteCalendarID,
		SyncToken:   c.Import.SyncToken,
	}
	if !s.wasRead(c.ID) {
		params.SyncToken = ""
	}
	res, err := s.opts.Calendar.ListChanges(ctx, params)
	if errors.Is(err, plugin.ErrCalendarSyncTokenExpired) {
		params.SyncToken = ""
		res, err = s.opts.Calendar.ListChanges(ctx, params)
	}
	if err != nil {
		return err
	}
	full := params.SyncToken == ""
	if full {
		// The listing names every duplicate anew.
		s.forget(c.ID)
	}
	if err := s.apply(ctx, c, res.Events, full); err != nil {
		return err
	}
	s.markRead(c.ID)
	err = s.opts.Store.Meta().UpdateImportedCalendarSync(ctx, c.ID, store.CalendarSyncState{
		SyncToken:  res.NextSyncToken,
		LastSyncAt: s.opts.Clock.Now(),
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

// apply writes a listing to the calendar. A full listing is the whole content
// of the calendar, so stored events it does not name are removed.
func (s *Supervisor) apply(ctx context.Context, c store.Calendar, changes []plugin.CalendarChange, full bool) error {
	masters := map[string]plugin.CalendarChange{}
	exceptions := map[string][]plugin.CalendarChange{}
	var order []string
	seen := map[string]bool{}
	note := func(id string) {
		if !seen[id] {
			seen[id] = true
			order = append(order, id)
		}
	}
	for _, ch := range changes {
		switch {
		case ch.RecurringEventID != "":
			exceptions[ch.RecurringEventID] = append(exceptions[ch.RecurringEventID], ch)
			note(ch.RecurringEventID)
		case ch.Status == plugin.CalendarEventStatusCancelled:
			delete(masters, ch.RemoteEventID)
			s.unskip(c.ID, ch.RemoteEventID)
			if err := s.remove(ctx, c, ch.RemoteEventID); err != nil {
				return err
			}
		default:
			masters[ch.RemoteEventID] = ch
			note(ch.RemoteEventID)
		}
	}
	if full {
		// Before any write: a stale row may hold the iCalUID of an event
		// the listing names under a new id.
		if err := s.removeStale(ctx, c, masters, exceptions); err != nil {
			return err
		}
	}
	for _, id := range order {
		var master *plugin.CalendarChange
		if m, ok := masters[id]; ok {
			master = &m
		}
		if err := s.applyEvent(ctx, c, id, master, exceptions[id], full); err != nil {
			return err
		}
	}
	return nil
}

// removeStale removes the stored events a full listing no longer holds.
func (s *Supervisor) removeStale(ctx context.Context, c store.Calendar,
	masters map[string]plugin.CalendarChange, exceptions map[string][]plugin.CalendarChange,
) error {
	listed := map[string]bool{}
	for id := range masters {
		listed[id] = true
	}
	for series, exs := range exceptions {
		if _, ok := masters[series]; ok {
			continue
		}
		for _, ex := range exs {
			if ex.Status != plugin.CalendarEventStatusCancelled {
				listed[ex.RemoteEventID] = true
			}
		}
	}
	stored, err := s.events(ctx, c.ID)
	if err != nil {
		return err
	}
	for _, ev := range stored {
		if !listed[ev.RemoteEventID] {
			if err := s.delete(ctx, c.PrincipalID, ev.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// applyInstance writes one occurrence of a series that is neither listed nor
// stored, such as an invitation to a single date, as an event of its own.
func (s *Supervisor) applyInstance(ctx context.Context, c store.Calendar, ch plugin.CalendarChange) error {
	if ch.Status == plugin.CalendarEventStatusCancelled {
		s.unskip(c.ID, ch.RemoteEventID)
		return s.remove(ctx, c, ch.RemoteEventID)
	}
	meta := s.opts.Store.Meta()
	skip := s.skipper(ctx, c, ch.RemoteEventID)
	existing, err := meta.GetCalendarEventByRemoteID(ctx, c.ID, ch.RemoteEventID)
	found := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	ev, err := eventBody(ch)
	if err != nil {
		return skip(err)
	}
	uid := ev.UID
	origin := duplicateKey{remoteIDs: []string{ch.RemoteEventID, ch.RecurringEventID}, uid: uid}
	dup, err := s.duplicate(ctx, c.PrincipalID, origin)
	if err != nil {
		return err
	}
	if dup {
		s.noteSkipped(c.ID, ch.RemoteEventID, origin)
		if found {
			return s.delete(ctx, c.PrincipalID, existing.ID)
		}
		return nil
	}
	body, err := objectOf(&ev)
	if err != nil {
		return skip(err)
	}
	members := map[string]string{seriesIDProperty: ch.RecurringEventID}
	recurrenceID := ""
	if ch.OriginalStart != nil {
		at, err := originalInstant(*ch.OriginalStart)
		if err != nil {
			return skip(err)
		}
		recurrenceID = at.In(ev.Zone()).Format(localDateTime)
		members["recurrenceId"] = recurrenceID
		if ev.TimeZone != "" {
			members["recurrenceIdTimeZone"] = ev.TimeZone
		}
	}
	// Instances of one series share its iCalUID, and a calendar holds a uid
	// once: the further ones are told apart by their recurrence id.
	switch {
	case found:
		uid = existing.UID
	default:
		_, err := meta.GetCalendarEventByUID(ctx, c.ID, uid)
		if err == nil {
			uid += "/" + recurrenceID
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	if uid != ev.UID {
		members["uid"] = uid
		members[seriesUIDProperty] = ev.UID
	}
	for k, v := range members {
		if body[k], err = json.Marshal(v); err != nil {
			return skip(err)
		}
	}
	one, err := newSeries(body)
	if err != nil {
		return skip(err)
	}
	row, err := one.row()
	if err != nil {
		return skip(err)
	}
	return s.write(ctx, c, ch.RemoteEventID, row, existing, found)
}

// dropInstances removes the events standing for single occurrences of the
// series seriesID.
func (s *Supervisor) dropInstances(ctx context.Context, c store.Calendar, seriesID string) error {
	events, err := s.events(ctx, c.ID)
	if err != nil {
		return err
	}
	for _, ev := range events {
		if stringMember(ev, seriesIDProperty) == seriesID {
			if err := s.delete(ctx, c.PrincipalID, ev.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// write inserts or updates the row of a provider event.
func (s *Supervisor) write(ctx context.Context, c store.Calendar, remoteID string,
	row, existing store.CalendarEvent, found bool,
) error {
	row.PrincipalID = c.PrincipalID
	row.CalendarID = c.ID
	row.RemoteEventID = remoteID
	s.unskip(c.ID, remoteID)
	meta := s.opts.Store.Meta()
	var err error
	if found {
		if bytes.Equal(existing.JSCalendarJSON, row.JSCalendarJSON) {
			return nil
		}
		row.ID = existing.ID
		err = meta.UpdateCalendarEvent(ctx, row)
	} else {
		_, err = meta.InsertCalendarEvent(ctx, row)
	}
	switch {
	case errors.Is(err, store.ErrConflict):
		return s.skipper(ctx, c, remoteID)(err)
	case err != nil:
		return fmt.Errorf("gimport: write event: %w", err)
	}
	return s.bump(ctx, c.PrincipalID)
}

// skipper logs a change that cannot be written and lets the cycle go on.
func (s *Supervisor) skipper(ctx context.Context, c store.Calendar, remoteID string) func(error) error {
	return func(err error) error {
		s.opts.Logger.WarnContext(ctx, "gimport: event skipped",
			slog.Uint64("calendar_id", uint64(c.ID)),
			slog.String("remote_event_id", remoteID), slog.Any("err", err))
		return nil
	}
}

// applyEvent writes one event: its new master body when the listing has one,
// and the changed exceptions of a series. A change that cannot be converted is
// logged and skipped, so one event does not stall the calendar.
func (s *Supervisor) applyEvent(ctx context.Context, c store.Calendar, remoteID string,
	master *plugin.CalendarChange, exceptions []plugin.CalendarChange, full bool,
) error {
	meta := s.opts.Store.Meta()
	existing, err := meta.GetCalendarEventByRemoteID(ctx, c.ID, remoteID)
	found := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if master == nil && !found {
		for _, ex := range exceptions {
			if err := s.applyInstance(ctx, c, ex); err != nil {
				return err
			}
		}
		return nil
	}
	skip := s.skipper(ctx, c, remoteID)
	var old, cur *series
	if found {
		body := map[string]json.RawMessage{}
		if err := json.Unmarshal(existing.JSCalendarJSON, &body); err != nil {
			return fmt.Errorf("gimport: stored event: %w", err)
		}
		if old, err = newSeries(body); err != nil {
			return skip(err)
		}
		cur = old
	}
	if master != nil {
		ev, err := eventBody(*master)
		if err != nil {
			return skip(err)
		}
		body, err := objectOf(&ev)
		if err != nil {
			return skip(err)
		}
		if cur, err = newSeries(body); err != nil {
			return skip(err)
		}
		if old != nil && !full {
			if err := cur.keep(old); err != nil {
				return skip(err)
			}
		}
		// An incremental listing may bring a series whose single
		// occurrences are stored; they give way to it.
		if !found && !full && cur.master.IsRecurring() {
			if err := s.dropInstances(ctx, c, remoteID); err != nil {
				return err
			}
		}
		origin := duplicateKey{remoteIDs: []string{remoteID}, uid: cur.master.UID}
		dup, err := s.duplicate(ctx, c.PrincipalID, origin)
		if err != nil {
			return err
		}
		if dup {
			s.noteSkipped(c.ID, remoteID, origin)
			if found {
				return s.delete(ctx, c.PrincipalID, existing.ID)
			}
			return nil
		}
	}
	for _, ex := range exceptions {
		if err := cur.apply(ex); err != nil {
			if serr := skip(err); serr != nil {
				return serr
			}
		}
	}
	row, err := cur.row()
	if err != nil {
		return skip(err)
	}
	return s.write(ctx, c, remoteID, row, existing, found)
}

// duplicateKey is what an event is recognised by: the provider ids Herold may
// have written it under, and its iCalUID.
type duplicateKey struct {
	remoteIDs []string
	uid       string
}

// keyOf reads the duplicateKey of a stored imported event.
func keyOf(ev store.CalendarEvent) duplicateKey {
	k := duplicateKey{remoteIDs: []string{ev.RemoteEventID}, uid: ev.UID}
	if series := stringMember(ev, seriesIDProperty); series != "" {
		k.remoteIDs = append(k.remoteIDs, series)
	}
	if uid := stringMember(ev, seriesUIDProperty); uid != "" {
		k.uid = uid
	}
	return k
}

// stringMember returns the string member name of the event's body, "" when
// there is none.
func stringMember(ev store.CalendarEvent, name string) string {
	var body map[string]json.RawMessage
	var v string
	if json.Unmarshal(ev.JSCalendarJSON, &body) != nil || json.Unmarshal(body[name], &v) != nil {
		return ""
	}
	return v
}

// duplicate reports whether the principal already has the event: Herold wrote
// it to the provider, or one of the principal's own calendars holds its
// iCalUID.
func (s *Supervisor) duplicate(ctx context.Context, pid store.PrincipalID, k duplicateKey) (bool, error) {
	meta := s.opts.Store.Meta()
	for _, id := range k.remoteIDs {
		_, err := meta.GetCalendarEventLinkByRemoteID(ctx, pid, s.opts.Provider, id)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return false, err
		}
	}
	if k.uid == "" {
		return false, nil
	}
	rows, err := meta.ListCalendarEvents(ctx, store.CalendarEventFilter{PrincipalID: &pid, UID: &k.uid})
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		cal, err := meta.GetCalendar(ctx, r.CalendarID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			return false, err
		}
		if cal.Import == nil {
			return true, nil
		}
	}
	return false, nil
}

// giveBack looks, after the principal's calendars or events changed, for events
// left out as duplicates that are no longer duplicates. Their calendar is read
// in full again in this cycle.
func (s *Supervisor) giveBack(ctx context.Context, pid store.PrincipalID) error {
	st, err := s.opts.Store.Meta().GetJMAPStates(ctx, pid)
	if err != nil {
		return err
	}
	now := [2]int64{st.Calendar, st.CalendarEvent}
	s.mu.Lock()
	last, ok := s.givenBack[pid]
	s.mu.Unlock()
	if ok && last == now {
		return nil
	}
	cals, err := s.opts.Store.Meta().ListImportedCalendars(ctx, pid, s.opts.Provider)
	if err != nil {
		return err
	}
	for _, c := range cals {
		s.mu.Lock()
		keys := slices.Collect(maps.Values(s.skipped[c.ID]))
		s.mu.Unlock()
		for _, k := range keys {
			dup, err := s.duplicate(ctx, pid, k)
			if err != nil {
				return err
			}
			if !dup {
				s.mu.Lock()
				delete(s.read, c.ID)
				s.mu.Unlock()
				break
			}
		}
	}
	s.mu.Lock()
	s.givenBack[pid] = now
	s.mu.Unlock()
	return nil
}

func (s *Supervisor) wasRead(id store.CalendarID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.read[id]
}

func (s *Supervisor) markRead(id store.CalendarID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.read[id] = true
}

// forget drops the duplicates noted for a calendar.
func (s *Supervisor) forget(id store.CalendarID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.skipped, id)
}

func (s *Supervisor) noteSkipped(id store.CalendarID, remoteID string, k duplicateKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.skipped[id] == nil {
		s.skipped[id] = map[string]duplicateKey{}
	}
	s.skipped[id][remoteID] = k
}

func (s *Supervisor) unskip(id store.CalendarID, remoteID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.skipped[id], remoteID)
}

// dedupe removes imported events the principal has since gained in an own
// calendar, for example an invitation that arrived by mail after the import.
// It runs when the principal's events changed since the last cycle.
func (s *Supervisor) dedupe(ctx context.Context, pid store.PrincipalID) error {
	st, err := s.opts.Store.Meta().GetJMAPStates(ctx, pid)
	if err != nil {
		return err
	}
	s.mu.Lock()
	last, ok := s.checked[pid]
	s.mu.Unlock()
	if ok && last == st.CalendarEvent {
		return nil
	}
	cals, err := s.opts.Store.Meta().ListImportedCalendars(ctx, pid, s.opts.Provider)
	if err != nil {
		return err
	}
	for _, c := range cals {
		events, err := s.events(ctx, c.ID)
		if err != nil {
			return err
		}
		for _, ev := range events {
			key := keyOf(ev)
			dup, err := s.duplicate(ctx, pid, key)
			if err != nil {
				return err
			}
			if dup {
				s.noteSkipped(c.ID, ev.RemoteEventID, key)
				if err := s.delete(ctx, pid, ev.ID); err != nil {
					return err
				}
			}
		}
	}
	s.mu.Lock()
	s.checked[pid] = st.CalendarEvent
	s.mu.Unlock()
	return nil
}

// events returns every event of a calendar.
func (s *Supervisor) events(ctx context.Context, id store.CalendarID) ([]store.CalendarEvent, error) {
	var all []store.CalendarEvent
	filter := store.CalendarEventFilter{CalendarID: &id, Limit: pageLimit}
	for {
		page, err := s.opts.Store.Meta().ListCalendarEvents(ctx, filter)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < pageLimit {
			return all, nil
		}
		filter.AfterID = page[len(page)-1].ID
	}
}

func (s *Supervisor) remove(ctx context.Context, c store.Calendar, remoteID string) error {
	ev, err := s.opts.Store.Meta().GetCalendarEventByRemoteID(ctx, c.ID, remoteID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.delete(ctx, c.PrincipalID, ev.ID)
}

func (s *Supervisor) delete(ctx context.Context, pid store.PrincipalID, id store.CalendarEventID) error {
	err := s.opts.Store.Meta().DeleteCalendarEvent(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("gimport: delete event: %w", err)
	}
	return s.bump(ctx, pid)
}

func (s *Supervisor) bump(ctx context.Context, pid store.PrincipalID) error {
	if _, err := s.opts.Store.Meta().IncrementJMAPState(ctx, pid, store.JMAPStateKindCalendarEvent); err != nil {
		return fmt.Errorf("gimport: bump event state: %w", err)
	}
	return nil
}
