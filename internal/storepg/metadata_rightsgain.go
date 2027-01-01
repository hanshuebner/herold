package storepg

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/hanshuebner/herold/internal/store"
)

func (m *metadata) GainRights(ctx context.Context, g store.RightsGain) error {
	defer m.s.epochs.BumpAccounts()
	defer m.s.epochs.BumpSessions()
	now := m.s.clock.Now().UTC()
	pid := g.Principal.ID
	err := m.runTx(ctx, func(tx pgx.Tx) error {
		// Conflicts with the share lock of issuerExists, so a key asked for
		// meanwhile sees the outcome of this transaction.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM principals WHERE id = $1 FOR UPDATE`, int64(pid)); err != nil {
			return mapErr(err)
		}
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
			if _, err := tx.Exec(ctx, `
				INSERT INTO grants (`+grantColumns+`)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULL)
				ON CONFLICT (subject_kind, subject_id, resource_kind, resource_id, provenance)
				DO NOTHING`,
				string(n.SubjectKind), int64(n.SubjectID), string(n.ResourceKind), n.ResourceID,
				string(n.Level), n.Provenance, grantedBy, usMicros(now)); err != nil {
				return mapErr(err)
			}
		}
		var subs []store.PrincipalID
		if g.ResetAccess {
			rows, err := tx.Query(ctx,
				`SELECT id FROM principals WHERE parent_principal_id = $1`, int64(pid))
			if err != nil {
				return mapErr(err)
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
			if err != nil {
				return mapErr(err)
			}
			for _, id := range ids {
				subs = append(subs, store.PrincipalID(id))
			}
		}
		for _, stmt := range store.GainStatements(pid, subs, g.ResetAccess, g.Now) {
			if _, err := tx.Exec(ctx, stmt); err != nil {
				return fmt.Errorf("storepg: gain of rights: %w", mapErr(err))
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
	return m.runTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE principals SET flags = flags | $1
			 WHERE id = (SELECT COALESCE(parent_principal_id, id) FROM principals WHERE id = $2)`,
			int64(store.PrincipalFlagOperatorAccess), int64(pid))
		return mapErr(err)
	})
}

// issuerExists holds InsertAPIKey to the credential that asks for the key.
func issuerExists(ctx context.Context, tx pgx.Tx, k store.APIKey) error {
	var query string
	var arg any
	switch {
	case k.IssuedByKey != 0:
		query, arg = `SELECT COUNT(*) FROM api_keys WHERE id = $1`, int64(k.IssuedByKey)
	case k.IssuedBySession != "":
		query, arg = `SELECT COUNT(*) FROM sessions WHERE session_id = $1`, k.IssuedBySession
	default:
		return nil
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM principals WHERE id = $1 FOR SHARE`, int64(k.PrincipalID)); err != nil {
		return mapErr(err)
	}
	var n int
	if err := tx.QueryRow(ctx, query, arg).Scan(&n); err != nil {
		return mapErr(err)
	}
	if n == 0 {
		return fmt.Errorf("the credential asking for the key is gone: %w", store.ErrConflict)
	}
	return nil
}
