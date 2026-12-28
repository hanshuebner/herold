package storesqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

// This file implements store.Metadata's imported-calendar methods (issue
// #594, migration 0126).

// bumpCalendarStatesTx advances the principal's JMAP Calendar state and,
// when events is true, the CalendarEvent state.
func bumpCalendarStatesTx(ctx context.Context, tx *sql.Tx, pid store.PrincipalID, events bool, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO jmap_states (principal_id, updated_at_us)
		VALUES (?, ?) ON CONFLICT (principal_id) DO NOTHING`,
		int64(pid), usMicros(now)); err != nil {
		return mapErr(err)
	}
	eventInc := 0
	if events {
		eventInc = 1
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE jmap_states SET calendar_state = calendar_state + 1,
		  calendar_event_state = calendar_event_state + ?, updated_at_us = ?
		 WHERE principal_id = ?`,
		eventInc, usMicros(now), int64(pid))
	return mapErr(err)
}

func (m *metadata) UpsertImportedCalendar(ctx context.Context, c store.Calendar) (store.CalendarID, error) {
	if c.Import == nil || c.Import.Provider == "" || c.Import.RemoteCalendarID == "" {
		return 0, fmt.Errorf("%w: imported calendar needs a provider and a remote calendar id", store.ErrInvalidArgument)
	}
	now := m.s.clock.Now().UTC()
	var id store.CalendarID
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		var one int64
		if err := tx.QueryRowContext(ctx,
			`SELECT 1 FROM calendar_grants WHERE principal_id = ? AND provider = ?`,
			int64(c.PrincipalID), c.Import.Provider).Scan(&one); err != nil {
			return mapErr(err)
		}
		var color any
		if c.Color != nil {
			color = *c.Color
		}
		cur, err := scanCalendar(tx.QueryRowContext(ctx,
			`SELECT `+calendarSelectColumns+` FROM calendars
			  WHERE principal_id = ? AND import_provider = ? AND import_remote_id = ?
			    AND import_provider <> ''`,
			int64(c.PrincipalID), c.Import.Provider, c.Import.RemoteCalendarID))
		var op store.ChangeOp
		switch {
		case errors.Is(err, store.ErrNotFound):
			res, err := tx.ExecContext(ctx, `
				INSERT INTO calendars (principal_id, name, description, color_hex,
				  sort_order, is_subscribed, is_default, is_visible, time_zone_id,
				  rights_mask, created_at_us, updated_at_us, modseq,
				  import_provider, import_remote_id, import_enabled)
				VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, 1, ?, ?, ?)`,
				int64(c.PrincipalID), c.Name, c.Description, color,
				int64(c.SortOrder), boolToInt(c.IsSubscribed), boolToInt(c.IsVisible),
				c.TimeZoneID, int64(c.RightsMask), usMicros(now), usMicros(now),
				c.Import.Provider, c.Import.RemoteCalendarID, boolToInt(c.Import.Enabled))
			if err != nil {
				return mapErr(err)
			}
			n, err := res.LastInsertId()
			if err != nil {
				return fmt.Errorf("storesqlite: last insert id: %w", err)
			}
			id, op = store.CalendarID(n), store.ChangeOpCreated
		case err != nil:
			return err
		default:
			id, op = cur.ID, store.ChangeOpUpdated
			sameColor := (cur.Color == nil) == (c.Color == nil) &&
				(cur.Color == nil || *cur.Color == *c.Color)
			if sameColor && cur.Name == c.Name && cur.Description == c.Description &&
				cur.TimeZoneID == c.TimeZoneID {
				return nil
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE calendars SET name = ?, description = ?, color_hex = ?,
				  time_zone_id = ?, updated_at_us = ?, modseq = modseq + 1
				 WHERE id = ?`,
				c.Name, c.Description, color, c.TimeZoneID, usMicros(now), int64(id)); err != nil {
				return mapErr(err)
			}
		}
		if err := appendStateChange(ctx, tx, c.PrincipalID,
			store.EntityKindCalendar, uint64(id), 0, op, now); err != nil {
			return err
		}
		return bumpCalendarStatesTx(ctx, tx, c.PrincipalID, false, now)
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (m *metadata) GetImportedCalendar(ctx context.Context, pid store.PrincipalID, provider, remoteCalendarID string) (store.Calendar, error) {
	return scanCalendar(m.s.db.QueryRowContext(ctx,
		`SELECT `+calendarSelectColumns+` FROM calendars
		  WHERE principal_id = ? AND import_provider = ? AND import_remote_id = ?
		    AND import_provider <> ''`,
		int64(pid), provider, remoteCalendarID))
}

func (m *metadata) ListImportedCalendars(ctx context.Context, pid store.PrincipalID, provider string) ([]store.Calendar, error) {
	q := `SELECT ` + calendarSelectColumns + ` FROM calendars
	  WHERE principal_id = ? AND import_provider <> ''`
	args := []any{int64(pid)}
	if provider != "" {
		q += ` AND import_provider = ?`
		args = append(args, provider)
	}
	rows, err := m.s.db.QueryContext(ctx, q+` ORDER BY id ASC`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Calendar
	for rows.Next() {
		c, err := scanCalendar(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (m *metadata) UpdateImportedCalendarSync(ctx context.Context, id store.CalendarID, st store.CalendarSyncState) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE calendars SET
			  import_sync_token = CASE WHEN import_enabled = 1 THEN ? ELSE '' END,
			  import_last_sync_at_us = ?, import_last_error = ?
			 WHERE id = ? AND import_provider <> ''`,
			st.SyncToken, usMicros(st.LastSyncAt), st.LastError, int64(id))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) SetImportedCalendarEnabled(ctx context.Context, id store.CalendarID, enabled bool) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		cur, err := scanCalendar(tx.QueryRowContext(ctx,
			`SELECT `+calendarSelectColumns+` FROM calendars WHERE id = ?`, int64(id)))
		if err != nil {
			return err
		}
		if cur.Import == nil {
			return store.ErrNotFound
		}
		if cur.Import.Enabled == enabled {
			return nil
		}
		token := cur.Import.SyncToken
		if !enabled {
			token = ""
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE calendars SET import_enabled = ?, import_sync_token = ?,
			  updated_at_us = ?, modseq = modseq + 1
			 WHERE id = ?`,
			boolToInt(enabled), token, usMicros(now), int64(id)); err != nil {
			return mapErr(err)
		}
		if err := appendStateChange(ctx, tx, cur.PrincipalID,
			store.EntityKindCalendar, uint64(id), 0, store.ChangeOpUpdated, now); err != nil {
			return err
		}
		return bumpCalendarStatesTx(ctx, tx, cur.PrincipalID, false, now)
	})
}

func (m *metadata) DeleteImportedCalendar(ctx context.Context, pid store.PrincipalID, provider, remoteCalendarID string) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var id int64
		if err := tx.QueryRowContext(ctx, `
			SELECT id FROM calendars
			 WHERE principal_id = ? AND import_provider = ? AND import_remote_id = ?
			   AND import_provider <> ''`,
			int64(pid), provider, remoteCalendarID).Scan(&id); err != nil {
			return mapErr(err)
		}
		events, err := deleteCalendarTx(ctx, tx, int64(pid), store.CalendarID(id), now)
		if err != nil {
			return err
		}
		return bumpCalendarStatesTx(ctx, tx, pid, events > 0, now)
	})
}

func (m *metadata) DeleteImportedCalendars(ctx context.Context, pid store.PrincipalID, provider string) (int, error) {
	if provider == "" {
		return 0, fmt.Errorf("%w: provider is required", store.ErrInvalidArgument)
	}
	var n int
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		var err error
		n, err = m.deleteImportedCalendarsTx(ctx, tx, pid, provider)
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

func (m *metadata) deleteImportedCalendarsTx(ctx context.Context, tx *sql.Tx, pid store.PrincipalID, provider string) (int, error) {
	if provider == "" {
		return 0, nil
	}
	now := m.s.clock.Now().UTC()
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM calendars WHERE principal_id = ? AND import_provider = ?
		  ORDER BY id`, int64(pid), provider)
	if err != nil {
		return 0, mapErr(err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, mapErr(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, mapErr(err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	events := 0
	for _, id := range ids {
		n, err := deleteCalendarTx(ctx, tx, int64(pid), store.CalendarID(id), now)
		if err != nil {
			return 0, err
		}
		events += n
	}
	return len(ids), bumpCalendarStatesTx(ctx, tx, pid, events > 0, now)
}

func (m *metadata) GetCalendarEventByRemoteID(ctx context.Context, calendarID store.CalendarID, remoteEventID string) (store.CalendarEvent, error) {
	return scanCalendarEvent(m.s.db.QueryRowContext(ctx,
		`SELECT `+calendarEventSelectColumns+` FROM calendar_events
		  WHERE calendar_id = ? AND remote_event_id = ? AND remote_event_id <> ''`,
		int64(calendarID), remoteEventID))
}

func (m *metadata) GetCalendarEventLinkByRemoteID(ctx context.Context, pid store.PrincipalID, provider, remoteEventID string) (store.CalendarEventLink, error) {
	var (
		l         store.CalendarEventLink
		seq       int64
		updatedUs int64
	)
	err := m.s.db.QueryRowContext(ctx, `
		SELECT provider, ical_uid, remote_event_id, sequence, response_status, updated_at_us
		  FROM calendar_event_links
		 WHERE principal_id = ? AND provider = ? AND remote_event_id = ?
		   AND remote_event_id <> ''
		 ORDER BY ical_uid LIMIT 1`,
		int64(pid), provider, remoteEventID).
		Scan(&l.Provider, &l.ICalUID, &l.RemoteEventID, &seq, &l.ResponseStatus, &updatedUs)
	if err != nil {
		return store.CalendarEventLink{}, mapErr(err)
	}
	l.PrincipalID = pid
	l.Sequence = int(seq)
	l.UpdatedAt = fromMicros(updatedUs)
	return l, nil
}

func (m *metadata) ListActiveCalendarGrants(ctx context.Context, provider string) ([]store.CalendarGrant, error) {
	rows, err := m.s.db.QueryContext(ctx,
		`SELECT `+calendarGrantCols+` FROM calendar_grants
		  WHERE provider = ? AND status = ? ORDER BY principal_id ASC`,
		provider, store.CalendarGrantStatusActive)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.CalendarGrant
	for rows.Next() {
		g, err := scanCalendarGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}
