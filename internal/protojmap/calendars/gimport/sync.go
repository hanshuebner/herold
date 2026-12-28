package gimport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"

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
// needs the user; every other error is worth a retry. The error text is
// recorded on the imported calendars.
func (s *Supervisor) SyncOnce(ctx context.Context, pid store.PrincipalID) error {
	err := s.syncGrant(ctx, pid)
	if err == nil || ctx.Err() != nil {
		return err
	}
	msg := err.Error()
	if stopsWorker(err) {
		msg = reconnectMessage
	}
	if errors.Is(err, plugin.ErrCalendarUnauthorized) {
		s.refused(ctx, pid, err)
	}
	s.recordError(ctx, pid, msg)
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
	token, err := s.opts.Tokens.AccessToken(ctx, pid, s.opts.Provider)
	if err != nil {
		return err
	}
	if err := s.syncCalendarList(ctx, pid, token); err != nil {
		return err
	}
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
			continue
		}
		err := s.syncCalendar(ctx, token, c)
		switch {
		case err == nil:
		case errors.Is(err, plugin.ErrCalendarNotFound), errors.Is(err, plugin.ErrCalendarInvalid):
			// The failure is this calendar's own; the others still sync.
			s.opts.Logger.WarnContext(ctx, "gimport: calendar not readable",
				slog.Uint64("calendar_id", uint64(c.ID)), slog.Any("err", err))
			s.recordCalendarError(ctx, c, err.Error())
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
// token. An expired token restarts with a full read.
func (s *Supervisor) syncCalendar(ctx context.Context, token string, c store.Calendar) error {
	params := plugin.CalendarListChangesParams{
		AccessToken: token,
		CalendarID:  c.Import.RemoteCalendarID,
		SyncToken:   c.Import.SyncToken,
	}
	res, err := s.opts.Calendar.ListChanges(ctx, params)
	if errors.Is(err, plugin.ErrCalendarSyncTokenExpired) {
		params.SyncToken = ""
		res, err = s.opts.Calendar.ListChanges(ctx, params)
	}
	if err != nil {
		return err
	}
	if err := s.apply(ctx, c, res.Events, params.SyncToken == ""); err != nil {
		return err
	}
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
			if err := s.remove(ctx, c, ch.RemoteEventID); err != nil {
				return err
			}
		default:
			masters[ch.RemoteEventID] = ch
			note(ch.RemoteEventID)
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
	if !full {
		return nil
	}
	stored, err := s.events(ctx, c.ID)
	if err != nil {
		return err
	}
	for _, ev := range stored {
		if _, ok := masters[ev.RemoteEventID]; !ok {
			if err := s.delete(ctx, c.PrincipalID, ev.ID); err != nil {
				return err
			}
		}
	}
	return nil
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
		return nil
	}
	skip := func(err error) error {
		s.opts.Logger.WarnContext(ctx, "gimport: event skipped",
			slog.Uint64("calendar_id", uint64(c.ID)),
			slog.String("remote_event_id", remoteID), slog.Any("err", err))
		return nil
	}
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
		dup, err := s.duplicate(ctx, c.PrincipalID, remoteID, cur.master.UID)
		if err != nil {
			return err
		}
		if dup {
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
	row.PrincipalID = c.PrincipalID
	row.CalendarID = c.ID
	row.RemoteEventID = remoteID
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
		return skip(err)
	case err != nil:
		return fmt.Errorf("gimport: write event: %w", err)
	}
	return s.bump(ctx, c.PrincipalID)
}

// duplicate reports whether the principal already has the event: Herold wrote
// it to the provider, or one of the principal's own calendars holds its
// iCalUID.
func (s *Supervisor) duplicate(ctx context.Context, pid store.PrincipalID, remoteID, uid string) (bool, error) {
	meta := s.opts.Store.Meta()
	_, err := meta.GetCalendarEventLinkByRemoteID(ctx, pid, s.opts.Provider, remoteID)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	if uid == "" {
		return false, nil
	}
	rows, err := meta.ListCalendarEvents(ctx, store.CalendarEventFilter{PrincipalID: &pid, UID: &uid})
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
			dup, err := s.duplicate(ctx, pid, ev.RemoteEventID, ev.UID)
			if err != nil {
				return err
			}
			if dup {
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
