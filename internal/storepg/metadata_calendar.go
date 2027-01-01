package storepg

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hanshuebner/herold/internal/store"
)

// This file implements store.Metadata's calendar provider methods
// (OAuth client, per-principal grants, event links; issue #574,
// migration 0123).

func validCalendarGrantStatus(s string) bool {
	return s == store.CalendarGrantStatusActive || s == store.CalendarGrantStatusNeedsConsent
}

// sealedBytes keeps a nil ciphertext as an empty value for the NOT NULL
// BYTEA column.
func sealedBytes(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}

func calendarPrincipalExists(ctx context.Context, tx pgx.Tx, pid store.PrincipalID) error {
	var one int64
	if err := tx.QueryRow(ctx, `SELECT 1 FROM principals WHERE id = $1`, int64(pid)).Scan(&one); err != nil {
		return mapErr(err)
	}
	return nil
}

func (m *metadata) UpsertCalendarOAuthClient(ctx context.Context, c store.CalendarOAuthClient) error {
	if c.Provider == "" {
		return fmt.Errorf("%w: calendar oauth client provider is required", store.ErrInvalidArgument)
	}
	nowUs := usMicros(m.s.clock.Now().UTC())
	return m.runTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO calendar_oauth_clients
			  (provider, client_id, client_secret_sealed, auth_url, token_url,
			   revoke_url, scope, created_at_us, updated_at_us)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (provider) DO UPDATE SET
			  client_id = excluded.client_id,
			  client_secret_sealed = excluded.client_secret_sealed,
			  auth_url = excluded.auth_url,
			  token_url = excluded.token_url,
			  revoke_url = excluded.revoke_url,
			  scope = excluded.scope,
			  updated_at_us = excluded.updated_at_us`,
			c.Provider, c.ClientID, sealedBytes(c.ClientSecretSealed), c.AuthURL,
			c.TokenURL, c.RevokeURL, c.Scope, nowUs, nowUs)
		return mapErr(err)
	})
}

func (m *metadata) GetCalendarOAuthClient(ctx context.Context, provider string) (store.CalendarOAuthClient, error) {
	var (
		c                    store.CalendarOAuthClient
		createdUs, updatedUs int64
	)
	err := m.s.pool.QueryRow(ctx, `
		SELECT provider, client_id, client_secret_sealed, auth_url, token_url,
		       revoke_url, scope, created_at_us, updated_at_us
		  FROM calendar_oauth_clients WHERE provider = $1`, provider).
		Scan(&c.Provider, &c.ClientID, &c.ClientSecretSealed, &c.AuthURL,
			&c.TokenURL, &c.RevokeURL, &c.Scope, &createdUs, &updatedUs)
	if err != nil {
		return store.CalendarOAuthClient{}, mapErr(err)
	}
	c.CreatedAt = fromMicros(createdUs)
	c.UpdatedAt = fromMicros(updatedUs)
	return c, nil
}

func (m *metadata) DeleteCalendarOAuthClient(ctx context.Context, provider string) error {
	return m.runTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`DELETE FROM calendar_oauth_clients WHERE provider = $1`, provider)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

const calendarGrantCols = `principal_id, provider, refresh_token_sealed, status,
	scope, account_email, connected_at_us, updated_at_us, last_error, refused_since_us`

func scanCalendarGrant(row rowLike) (store.CalendarGrant, error) {
	var (
		g                      store.CalendarGrant
		pid                    int64
		connectedUs, updatedUs int64
		refusedUs              int64
	)
	if err := row.Scan(&pid, &g.Provider, &g.RefreshTokenSealed, &g.Status,
		&g.Scope, &g.AccountEmail, &connectedUs, &updatedUs, &g.LastError, &refusedUs); err != nil {
		return store.CalendarGrant{}, mapErr(err)
	}
	g.PrincipalID = store.PrincipalID(pid)
	g.ConnectedAt = fromMicros(connectedUs)
	g.UpdatedAt = fromMicros(updatedUs)
	if refusedUs != 0 {
		g.RefusedSince = fromMicros(refusedUs)
	}
	return g, nil
}

func (m *metadata) UpsertCalendarGrant(ctx context.Context, g store.CalendarGrant) error {
	if g.Provider == "" {
		return fmt.Errorf("%w: calendar grant provider is required", store.ErrInvalidArgument)
	}
	if g.Status == "" {
		g.Status = store.CalendarGrantStatusActive
	}
	if !validCalendarGrantStatus(g.Status) {
		return fmt.Errorf("%w: calendar grant status %q", store.ErrInvalidArgument, g.Status)
	}
	nowUs := usMicros(m.s.clock.Now().UTC())
	return m.runTx(ctx, func(tx pgx.Tx) error {
		if err := calendarPrincipalExists(ctx, tx, g.PrincipalID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO calendar_grants
			  (principal_id, provider, refresh_token_sealed, status, scope,
			   account_email, connected_at_us, updated_at_us, last_error)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (principal_id, provider) DO UPDATE SET
			  refresh_token_sealed = excluded.refresh_token_sealed,
			  status = excluded.status,
			  scope = excluded.scope,
			  account_email = excluded.account_email,
			  connected_at_us = excluded.connected_at_us,
			  updated_at_us = excluded.updated_at_us,
			  last_error = excluded.last_error`,
			int64(g.PrincipalID), g.Provider, sealedBytes(g.RefreshTokenSealed),
			g.Status, g.Scope, g.AccountEmail, nowUs, nowUs, g.LastError)
		return mapErr(err)
	})
}

func (m *metadata) GetCalendarGrant(ctx context.Context, pid store.PrincipalID, provider string) (store.CalendarGrant, error) {
	return scanCalendarGrant(m.s.pool.QueryRow(ctx,
		`SELECT `+calendarGrantCols+` FROM calendar_grants
		  WHERE principal_id = $1 AND provider = $2`, int64(pid), provider))
}

func (m *metadata) ListCalendarGrants(ctx context.Context, pid store.PrincipalID) ([]store.CalendarGrant, error) {
	rows, err := m.s.pool.Query(ctx,
		`SELECT `+calendarGrantCols+` FROM calendar_grants
		  WHERE principal_id = $1 ORDER BY provider ASC`, int64(pid))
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

func (m *metadata) SetCalendarGrantStatus(ctx context.Context, pid store.PrincipalID, provider, status string) error {
	if !validCalendarGrantStatus(status) {
		return fmt.Errorf("%w: calendar grant status %q", store.ErrInvalidArgument, status)
	}
	nowUs := usMicros(m.s.clock.Now().UTC())
	return m.runTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE calendar_grants SET status = $1, updated_at_us = $2
			 WHERE principal_id = $3 AND provider = $4`,
			status, nowUs, int64(pid), provider)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) SetCalendarGrantError(ctx context.Context, pid store.PrincipalID, provider, message string) error {
	nowUs := usMicros(m.s.clock.Now().UTC())
	return m.runTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE calendar_grants SET last_error = $1, updated_at_us = $2
			 WHERE principal_id = $3 AND provider = $4`,
			message, nowUs, int64(pid), provider)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) DeleteCalendarGrant(ctx context.Context, pid store.PrincipalID, provider string) error {
	return m.runTx(ctx, func(tx pgx.Tx) error {
		if err := forgetExternalRefusedTx(ctx, tx, store.ExternalAccountRef{
			Kind: store.ExternalAccountCalendar, PrincipalID: pid, ID: provider,
		}, m.s.clock.Now().UTC()); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx,
			`DELETE FROM calendar_grants WHERE principal_id = $1 AND provider = $2`,
			int64(pid), provider)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return store.ErrNotFound
		}
		_, err = tx.Exec(ctx,
			`DELETE FROM calendar_event_links WHERE principal_id = $1 AND provider = $2`,
			int64(pid), provider)
		if err != nil {
			return mapErr(err)
		}
		_, err = m.deleteImportedCalendarsTx(ctx, tx, pid, provider)
		return err
	})
}

func (m *metadata) UpsertCalendarEventLink(ctx context.Context, l store.CalendarEventLink) error {
	if l.Provider == "" || l.ICalUID == "" {
		return fmt.Errorf("%w: calendar event link provider and ical_uid are required", store.ErrInvalidArgument)
	}
	nowUs := usMicros(m.s.clock.Now().UTC())
	return m.runTx(ctx, func(tx pgx.Tx) error {
		if err := calendarPrincipalExists(ctx, tx, l.PrincipalID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO calendar_event_links
			  (principal_id, provider, ical_uid, remote_event_id, sequence, response_status, updated_at_us)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (principal_id, provider, ical_uid) DO UPDATE SET
			  remote_event_id = excluded.remote_event_id,
			  sequence = excluded.sequence,
			  response_status = excluded.response_status,
			  updated_at_us = excluded.updated_at_us`,
			int64(l.PrincipalID), l.Provider, l.ICalUID, l.RemoteEventID,
			int64(l.Sequence), l.ResponseStatus, nowUs)
		return mapErr(err)
	})
}

func (m *metadata) GetCalendarEventLink(ctx context.Context, pid store.PrincipalID, provider, icalUID string) (store.CalendarEventLink, error) {
	var (
		l         store.CalendarEventLink
		seq       int64
		updatedUs int64
	)
	err := m.s.pool.QueryRow(ctx, `
		SELECT provider, ical_uid, remote_event_id, sequence, response_status, updated_at_us
		  FROM calendar_event_links
		 WHERE principal_id = $1 AND provider = $2 AND ical_uid = $3`,
		int64(pid), provider, icalUID).
		Scan(&l.Provider, &l.ICalUID, &l.RemoteEventID, &seq, &l.ResponseStatus, &updatedUs)
	if err != nil {
		return store.CalendarEventLink{}, mapErr(err)
	}
	l.PrincipalID = pid
	l.Sequence = int(seq)
	l.UpdatedAt = fromMicros(updatedUs)
	return l, nil
}

func (m *metadata) DeleteCalendarEventLink(ctx context.Context, pid store.PrincipalID, provider, icalUID string) error {
	return m.runTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			DELETE FROM calendar_event_links
			 WHERE principal_id = $1 AND provider = $2 AND ical_uid = $3`,
			int64(pid), provider, icalUID)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}
