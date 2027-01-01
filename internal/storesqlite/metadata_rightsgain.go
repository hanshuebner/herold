package storesqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/hanshuebner/herold/internal/store"
)

func (m *metadata) GainRights(ctx context.Context, g store.RightsGain) error {
	defer m.s.epochs.BumpAccounts()
	defer m.s.epochs.BumpSessions()
	now := m.s.clock.Now().UTC()
	pid := g.Principal.ID
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		if err := m.updatePrincipalTx(ctx, tx, g.Principal); err != nil {
			return err
		}
		if gr := g.Grant; gr != nil {
			n := grantDefaults(*gr)
			var grantedBy *int64
			if n.GrantedBy != nil {
				v := int64(*n.GrantedBy)
				grantedBy = &v
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO grants (`+grantColumns+`)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL)
				ON CONFLICT (subject_kind, subject_id, resource_kind, resource_id, provenance)
				DO NOTHING`,
				string(n.SubjectKind), int64(n.SubjectID), string(n.ResourceKind), n.ResourceID,
				string(n.Level), n.Provenance, nullable(grantedBy), usMicros(now)); err != nil {
				return mapErr(err)
			}
		}
		var subs []store.PrincipalID
		if g.ResetAccess {
			rows, err := tx.QueryContext(ctx,
				`SELECT id FROM principals WHERE parent_principal_id = ?`, int64(pid))
			if err != nil {
				return mapErr(err)
			}
			defer rows.Close()
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					return mapErr(err)
				}
				subs = append(subs, store.PrincipalID(id))
			}
			if err := rows.Err(); err != nil {
				return mapErr(err)
			}
		}
		for _, stmt := range store.GainStatements(pid, subs, g.ResetAccess, g.Now) {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("storesqlite: gain of rights: %w", mapErr(err))
			}
		}
		return nil
	})
	if err == nil {
		m.s.signIns.End(pid)
	}
	return err
}

func (m *metadata) MarkOperatorAccess(ctx context.Context, pid store.PrincipalID) error {
	defer m.s.epochs.BumpAccounts()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE principals SET flags = flags | ?
			 WHERE id = (SELECT COALESCE(parent_principal_id, id) FROM principals WHERE id = ?)`,
			int64(store.PrincipalFlagOperatorAccess), int64(pid))
		return mapErr(err)
	})
}

// issuerExists holds InsertAPIKey to the credential that asks for the key.
func issuerExists(ctx context.Context, tx *sql.Tx, k store.APIKey) error {
	var query string
	var arg any
	switch {
	case k.IssuedByKey != 0:
		query, arg = `SELECT COUNT(*) FROM api_keys WHERE id = ?`, int64(k.IssuedByKey)
	case k.IssuedBySession != "":
		query, arg = `SELECT COUNT(*) FROM sessions WHERE session_id = ?`, k.IssuedBySession
	default:
		return nil
	}
	var n int
	if err := tx.QueryRowContext(ctx, query, arg).Scan(&n); err != nil {
		return mapErr(err)
	}
	if n == 0 {
		return fmt.Errorf("the credential asking for the key is gone: %w", store.ErrConflict)
	}
	return nil
}
