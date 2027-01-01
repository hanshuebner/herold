package storepg

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hanshuebner/herold/internal/store"
)

// externalAccountQueries returns the statement reading (principal_id,
// refused_since_us) of the account and the one writing refused_since_us, with
// the arguments that key the row.
func externalAccountQueries(ref store.ExternalAccountRef) (read, write string, key []any, err error) {
	switch ref.Kind {
	case store.ExternalAccountCalendar:
		return `SELECT principal_id, refused_since_us FROM calendar_grants WHERE principal_id = $1 AND provider = $2 FOR UPDATE`,
			`UPDATE calendar_grants SET refused_since_us = $1 WHERE principal_id = $2 AND provider = $3`,
			[]any{int64(ref.PrincipalID), ref.ID}, nil
	case store.ExternalAccountSMTP:
		return `SELECT i.principal_id, s.refused_since_us FROM identity_submission s
			  JOIN jmap_identities i ON i.id = s.identity_id WHERE s.identity_id = $1 FOR UPDATE OF s`,
			`UPDATE identity_submission SET refused_since_us = $1 WHERE identity_id = $2`,
			[]any{ref.ID}, nil
	case store.ExternalAccountIMAP:
		return `SELECT principal_id, refused_since_us FROM imapimport_account WHERE id = $1 FOR UPDATE`,
			`UPDATE imapimport_account SET refused_since_us = $1 WHERE id = $2`,
			[]any{ref.ID}, nil
	}
	return "", "", nil, fmt.Errorf("%w: external account kind %q", store.ErrInvalidArgument, ref.Kind)
}

// setExternalRefusedTx records or clears the refusal of one account inside tx.
// Only a transition writes: a repeated refusal keeps the first time. A missing
// account is a no-op.
func setExternalRefusedTx(ctx context.Context, tx pgx.Tx, ref store.ExternalAccountRef, refused bool, now time.Time) (bool, error) {
	read, write, key, err := externalAccountQueries(ref)
	if err != nil {
		return false, err
	}
	// A disabled import attempts no sign-in: an attempt that ends after it
	// was disabled leaves no refusal.
	if refused && ref.Kind == store.ExternalAccountIMAP {
		read = strings.Replace(read, "WHERE id = $1", "WHERE id = $1 AND state <> 'disabled'", 1)
	}
	var pid, since int64
	if err := tx.QueryRow(ctx, read, key...).Scan(&pid, &since); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, mapErr(err)
	}
	if (since != 0) == refused {
		return false, nil
	}
	var next int64
	if refused {
		next = usMicros(now)
	}
	if _, err := tx.Exec(ctx, write, append([]any{next}, key...)...); err != nil {
		return false, mapErr(err)
	}
	op, entityID := store.ChangeOpUpdated, uint64(0)
	if refused {
		op, entityID = store.ChangeOpCreated, ref.ChangeEntityID()
	}
	return true, bumpExternalAccountStateTx(ctx, tx, store.PrincipalID(pid), entityID, op, now)
}

// externalStatePrincipalTx returns the principal that signs in for the
// external accounts of pid: the parent of a sub-principal, which cannot sign in
// itself (REQ-SUBACCT-02), and pid otherwise.
func externalStatePrincipalTx(ctx context.Context, tx pgx.Tx, pid store.PrincipalID) (store.PrincipalID, error) {
	var owner int64
	if err := tx.QueryRow(ctx,
		`SELECT COALESCE(parent_principal_id, id) FROM principals WHERE id = $1`,
		int64(pid)).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return pid, nil
		}
		return 0, mapErr(err)
	}
	return store.PrincipalID(owner), nil
}

// bumpExternalAccountStateTx advances the ExternalAccount JMAP state and
// appends the change-feed row that arms the push flush, with the EntityID and
// Op that ExternalAccountRef.ChangeEntityID describes. Both are recorded on
// externalStatePrincipalTx(pid).
func bumpExternalAccountStateTx(ctx context.Context, tx pgx.Tx, pid store.PrincipalID, entityID uint64, op store.ChangeOp, now time.Time) error {
	pid, err := externalStatePrincipalTx(ctx, tx, pid)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO jmap_states (principal_id, external_account_state, updated_at_us)
		VALUES ($1, 1, $2)
		ON CONFLICT (principal_id) DO UPDATE SET
		  external_account_state = jmap_states.external_account_state + 1,
		  updated_at_us = excluded.updated_at_us`,
		int64(pid), usMicros(now)); err != nil {
		return mapErr(err)
	}
	return appendStateChange(ctx, tx, pid, store.EntityKindExternalAccount, entityID, 0, op, now)
}

// forgetExternalRefusedTx clears the refusal of an account that is about to be
// deleted, so its disappearance advances the state.
func forgetExternalRefusedTx(ctx context.Context, tx pgx.Tx, ref store.ExternalAccountRef, now time.Time) error {
	_, err := setExternalRefusedTx(ctx, tx, ref, false, now)
	return err
}

func (m *metadata) SetExternalAccountRefused(ctx context.Context, ref store.ExternalAccountRef, refused bool) (bool, error) {
	var changed bool
	err := m.runTx(ctx, func(tx pgx.Tx) error {
		var err error
		changed, err = setExternalRefusedTx(ctx, tx, ref, refused, m.s.clock.Now().UTC())
		return err
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

// forgetIdentityImportRefusalsTx clears the refusal of the IMAP imports that
// query selects, ahead of a delete that removes them by foreign-key cascade.
func forgetIdentityImportRefusalsTx(ctx context.Context, tx pgx.Tx, now time.Time, query string, arg any) error {
	rows, err := tx.Query(ctx, query, arg)
	if err != nil {
		return mapErr(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return mapErr(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return mapErr(err)
	}
	for _, id := range ids {
		if err := forgetExternalRefusedTx(ctx, tx,
			store.ExternalAccountRef{Kind: store.ExternalAccountIMAP, ID: id}, now); err != nil {
			return err
		}
	}
	return nil
}

// announceRefusedMoveTx advances the ExternalAccount state when a refused
// account is about to move from its owner to newPID: once on each principal
// that externalStatePrincipalTx names, and once when both resolve to the same
// one, as in a move between a parent and its sub-principal.
func announceRefusedMoveTx(ctx context.Context, tx pgx.Tx, ref store.ExternalAccountRef, newPID store.PrincipalID, now time.Time) error {
	read, _, key, err := externalAccountQueries(ref)
	if err != nil {
		return err
	}
	var pid, since int64
	if err := tx.QueryRow(ctx, read, key...).Scan(&pid, &since); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return mapErr(err)
	}
	if since == 0 || store.PrincipalID(pid) == newPID {
		return nil
	}
	if err := bumpExternalAccountStateTx(ctx, tx, store.PrincipalID(pid), 0, store.ChangeOpUpdated, now); err != nil {
		return err
	}
	from, err := externalStatePrincipalTx(ctx, tx, store.PrincipalID(pid))
	if err != nil {
		return err
	}
	to, err := externalStatePrincipalTx(ctx, tx, newPID)
	if err != nil {
		return err
	}
	if from == to {
		return nil
	}
	return bumpExternalAccountStateTx(ctx, tx, newPID, 0, store.ChangeOpUpdated, now)
}

// forgetSubPrincipalRefusalsTx clears the refusals of the external accounts of
// pid when it is a sub-principal about to be deleted, so that their
// disappearance advances the parent's state. The accounts of any other
// principal vanish together with the state that reports them.
func forgetSubPrincipalRefusalsTx(ctx context.Context, tx pgx.Tx, pid store.PrincipalID, now time.Time) error {
	owner, err := externalStatePrincipalTx(ctx, tx, pid)
	if err != nil || owner == pid {
		return err
	}
	if err := forgetIdentityImportRefusalsTx(ctx, tx, now,
		`SELECT id FROM imapimport_account WHERE principal_id = $1`, int64(pid)); err != nil {
		return err
	}
	rows, err := tx.Query(ctx,
		`SELECT s.identity_id FROM identity_submission s
		   JOIN jmap_identities i ON i.id = s.identity_id
		  WHERE i.principal_id = $1`, int64(pid))
	if err != nil {
		return mapErr(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return mapErr(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return mapErr(err)
	}
	rows.Close()
	for _, id := range ids {
		if err := forgetExternalRefusedTx(ctx, tx,
			store.ExternalAccountRef{Kind: store.ExternalAccountSMTP, ID: id}, now); err != nil {
			return err
		}
	}
	return nil
}
