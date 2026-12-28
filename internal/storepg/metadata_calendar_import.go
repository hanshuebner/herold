package storepg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hanshuebner/herold/internal/store"
)

// This file implements store.Metadata's imported-calendar methods (issue
// #594, migration 0126).

// bumpCalendarStatesTx advances the principal's JMAP Calendar state and,
// when events is true, the CalendarEvent state.
func bumpCalendarStatesTx(ctx context.Context, tx pgx.Tx, pid store.PrincipalID, events bool, now time.Time) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO jmap_states (principal_id, updated_at_us)
		VALUES ($1, $2) ON CONFLICT (principal_id) DO NOTHING`,
		int64(pid), usMicros(now)); err != nil {
		return mapErr(err)
	}
	eventInc := 0
	if events {
		eventInc = 1
	}
	_, err := tx.Exec(ctx, `
		UPDATE jmap_states SET calendar_state = calendar_state + 1,
		  calendar_event_state = calendar_event_state + $1, updated_at_us = $2
		 WHERE principal_id = $3`,
		eventInc, usMicros(now), int64(pid))
	return mapErr(err)
}

func (m *metadata) UpsertImportedCalendar(ctx context.Context, c store.Calendar) (store.CalendarID, error) {
	if c.Import == nil || c.Import.Provider == "" || c.Import.RemoteCalendarID == "" {
		return 0, fmt.Errorf("%w: imported calendar needs a provider and a remote calendar id", store.ErrInvalidArgument)
	}
	now := m.s.clock.Now().UTC()
	var id store.CalendarID
	err := m.runTx(ctx, func(tx pgx.Tx) error {
		var one int64
		if err := tx.QueryRow(ctx,
			`SELECT 1 FROM calendar_grants WHERE principal_id = $1 AND provider = $2 FOR SHARE`,
			int64(c.PrincipalID), c.Import.Provider).Scan(&one); err != nil {
			return mapErr(err)
		}
		var color any
		if c.Color != nil {
			color = *c.Color
		}
		cur, err := scanCalendarPG(tx.QueryRow(ctx,
			`SELECT `+calendarSelectColumnsPG+` FROM calendars
			  WHERE principal_id = $1 AND import_provider = $2 AND import_remote_id = $3
			    AND import_provider <> ''`,
			int64(c.PrincipalID), c.Import.Provider, c.Import.RemoteCalendarID))
		var op store.ChangeOp
		switch {
		case errors.Is(err, store.ErrNotFound):
			var n int64
			err := tx.QueryRow(ctx, `
				INSERT INTO calendars (principal_id, name, description, color_hex,
				  sort_order, is_subscribed, is_default, is_visible, time_zone_id,
				  rights_mask, created_at_us, updated_at_us, modseq,
				  import_provider, import_remote_id, import_enabled)
				VALUES ($1, $2, $3, $4, $5, $6, FALSE, $7, $8, $9, $10, $11, 1, $12, $13, $14)
				RETURNING id`,
				int64(c.PrincipalID), c.Name, c.Description, color,
				int64(c.SortOrder), c.IsSubscribed, c.IsVisible,
				c.TimeZoneID, int64(c.RightsMask), usMicros(now), usMicros(now),
				c.Import.Provider, c.Import.RemoteCalendarID, c.Import.Enabled).Scan(&n)
			if err != nil {
				return mapErr(err)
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
			if _, err := tx.Exec(ctx, `
				UPDATE calendars SET name = $1, description = $2, color_hex = $3,
				  time_zone_id = $4, updated_at_us = $5, modseq = modseq + 1
				 WHERE id = $6`,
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
	return scanCalendarPG(m.s.pool.QueryRow(ctx,
		`SELECT `+calendarSelectColumnsPG+` FROM calendars
		  WHERE principal_id = $1 AND import_provider = $2 AND import_remote_id = $3
		    AND import_provider <> ''`,
		int64(pid), provider, remoteCalendarID))
}

func (m *metadata) ListImportedCalendars(ctx context.Context, pid store.PrincipalID, provider string) ([]store.Calendar, error) {
	q := `SELECT ` + calendarSelectColumnsPG + ` FROM calendars
	  WHERE principal_id = $1 AND import_provider <> ''`
	args := []any{int64(pid)}
	if provider != "" {
		q += ` AND import_provider = $2`
		args = append(args, provider)
	}
	rows, err := m.s.pool.Query(ctx, q+` ORDER BY id ASC`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Calendar
	for rows.Next() {
		c, err := scanCalendarPG(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (m *metadata) UpdateImportedCalendarSync(ctx context.Context, id store.CalendarID, st store.CalendarSyncState) error {
	return m.runTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE calendars SET
			  import_sync_token = CASE WHEN import_enabled THEN $1 ELSE '' END,
			  import_last_sync_at_us = $2, import_last_error = $3
			 WHERE id = $4 AND import_provider <> ''`,
			st.SyncToken, usMicros(st.LastSyncAt), st.LastError, int64(id))
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) SetImportedCalendarEnabled(ctx context.Context, id store.CalendarID, enabled bool) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx pgx.Tx) error {
		cur, err := scanCalendarPG(tx.QueryRow(ctx,
			`SELECT `+calendarSelectColumnsPG+` FROM calendars WHERE id = $1`, int64(id)))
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
		if _, err := tx.Exec(ctx, `
			UPDATE calendars SET import_enabled = $1, import_sync_token = $2,
			  updated_at_us = $3, modseq = modseq + 1
			 WHERE id = $4`,
			enabled, token, usMicros(now), int64(id)); err != nil {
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
	return m.runTx(ctx, func(tx pgx.Tx) error {
		var id int64
		if err := tx.QueryRow(ctx, `
			SELECT id FROM calendars
			 WHERE principal_id = $1 AND import_provider = $2 AND import_remote_id = $3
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
	err := m.runTx(ctx, func(tx pgx.Tx) error {
		var err error
		n, err = m.deleteImportedCalendarsTx(ctx, tx, pid, provider)
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

func (m *metadata) deleteImportedCalendarsTx(ctx context.Context, tx pgx.Tx, pid store.PrincipalID, provider string) (int, error) {
	if provider == "" {
		return 0, nil
	}
	now := m.s.clock.Now().UTC()
	rows, err := tx.Query(ctx,
		`SELECT id FROM calendars WHERE principal_id = $1 AND import_provider = $2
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
	return scanCalendarEventPG(m.s.pool.QueryRow(ctx,
		`SELECT `+calendarEventSelectColumnsPG+` FROM calendar_events
		  WHERE calendar_id = $1 AND remote_event_id = $2 AND remote_event_id <> ''`,
		int64(calendarID), remoteEventID))
}

func (m *metadata) GetCalendarEventLinkByRemoteID(ctx context.Context, pid store.PrincipalID, provider, remoteEventID string) (store.CalendarEventLink, error) {
	var (
		l         store.CalendarEventLink
		seq       int64
		updatedUs int64
	)
	err := m.s.pool.QueryRow(ctx, `
		SELECT provider, ical_uid, remote_event_id, sequence, response_status, updated_at_us
		  FROM calendar_event_links
		 WHERE principal_id = $1 AND provider = $2 AND remote_event_id = $3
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
	rows, err := m.s.pool.Query(ctx,
		`SELECT `+calendarGrantCols+` FROM calendar_grants
		  WHERE provider = $1 AND status = $2 ORDER BY principal_id ASC`,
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
