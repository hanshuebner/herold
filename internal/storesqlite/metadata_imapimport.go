package storesqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

// This file implements the IMAP-import store methods (issue #25,
// REQ-IMAP-IMP-02, -15..19, -34, -42, -70, -74) for the SQLite backend.
// Schema commentary lives in migrations/0057_imap_import.sql.

const imapImportAccountSelectCols = `
	id, identity_id, principal_id, account_name, host, port, tls_mode,
	username, auth_method, backfill_floor_date,
	credential_ct, state, last_success_at, last_error,
	delete_propagates, provenance_mailbox_id, debug_log,
	excluded_folders_json, own_addresses_json, learned_addresses_json,
	addresses_learned_at, created_at, updated_at, refused_since_us, oauth_provider, errored_migrating`

// imapImportMessageStateSelectCols is shared by every message_state read
// site so the copied_message_id column (migration 0104, issue #227)
// stays in sync across them.
const imapImportMessageStateSelectCols = `
	account_id, upstream_folder, upstream_uid,
	herold_message_id, herold_mailbox_id, last_synced_flags, copied_message_id,
	mapped_mailbox_id, upstream_message_id, upstream_size`

func scanIMAPImportAccount(row rowLike) (store.IMAPImportAccount, error) {
	var (
		id, accountName, host, tlsMode, username, authMethod, state, lastError string
		identityID                                                             sql.NullString
		pid, port                                                              int64
		backfillFloorUs, lastSuccessUs                                         sql.NullInt64
		credentialCT                                                           []byte
		deletePropagates                                                       int64
		provenanceMailboxID                                                    sql.NullInt64
		debugLog                                                               int64
		excludedFoldersJSON, ownAddressesJSON                                  string
		learnedAddressesJSON                                                   sql.NullString
		addressesLearnedAtUs                                                   sql.NullInt64
		createdUs, updatedUs                                                   int64
		refusedUs                                                              int64
		oauthProvider                                                          string
		erroredMigrating                                                       int64
	)
	err := row.Scan(
		&id, &identityID, &pid, &accountName, &host, &port, &tlsMode,
		&username, &authMethod, &backfillFloorUs,
		&credentialCT, &state, &lastSuccessUs, &lastError,
		&deletePropagates, &provenanceMailboxID, &debugLog,
		&excludedFoldersJSON, &ownAddressesJSON, &learnedAddressesJSON,
		&addressesLearnedAtUs, &createdUs, &updatedUs, &refusedUs, &oauthProvider, &erroredMigrating,
	)
	if err != nil {
		return store.IMAPImportAccount{}, mapErr(err)
	}
	excludedFolders, err := decodeExcludedFolders(excludedFoldersJSON)
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	ownAddresses, err := decodeExcludedFolders(ownAddressesJSON)
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	var learnedAddresses []string
	if learnedAddressesJSON.Valid {
		learnedAddresses, err = decodeExcludedFolders(learnedAddressesJSON.String)
		if err != nil {
			return store.IMAPImportAccount{}, err
		}
		if learnedAddresses == nil {
			// decodeExcludedFolders returns nil for "" and for "[]"
			// alike; a non-NULL learned_addresses_json column means the
			// learning pass ran (see AddressesLearnedAt below), so an
			// empty result must stay a non-nil empty slice, not nil,
			// or callers could not tell "ran, found nothing" apart from
			// "never ran" by inspecting LearnedAddresses alone.
			learnedAddresses = []string{}
		}
	}
	acc := store.IMAPImportAccount{
		ID:                  id,
		IdentityID:          identityID.String,
		ProvenanceMailboxID: store.MailboxID(provenanceMailboxID.Int64),
		PrincipalID:         store.PrincipalID(pid),
		AccountName:         accountName,
		Host:                host,
		Port:                int(port),
		TLSMode:             store.IMAPImportTLSMode(tlsMode),
		Username:            username,
		AuthMethod:          store.IMAPImportAuthMethod(authMethod),
		CredentialCT:        nullableBytes(credentialCT),
		OAuthProvider:       oauthProvider,
		ErroredMigrating:    erroredMigrating != 0,
		State:               store.IMAPImportAccountState(state),
		LastError:           lastError,
		DeletePropagates:    deletePropagates != 0,
		DebugLog:            debugLog != 0,
		ExcludedFolders:     excludedFolders,
		OwnAddresses:        ownAddresses,
		LearnedAddresses:    learnedAddresses,
		CreatedAt:           fromMicros(createdUs),
		UpdatedAt:           fromMicros(updatedUs),
	}
	if refusedUs != 0 {
		acc.RefusedSince = fromMicros(refusedUs)
	}
	if backfillFloorUs.Valid {
		t := fromMicros(backfillFloorUs.Int64)
		acc.BackfillFloorDate = &t
	}
	if lastSuccessUs.Valid {
		t := fromMicros(lastSuccessUs.Int64)
		acc.LastSuccessAt = &t
	}
	if addressesLearnedAtUs.Valid {
		t := fromMicros(addressesLearnedAtUs.Int64)
		acc.AddressesLearnedAt = &t
	}
	return acc, nil
}

// decodeExcludedFolders parses the excluded_folders_json column. An empty
// string (should not occur; the column default is "[]") decodes to nil.
func decodeExcludedFolders(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("storesqlite: decode excluded_folders_json: %w", err)
	}
	return out, nil
}

// encodeExcludedFolders serialises an excluded-folders list for storage.
// A nil/empty slice encodes to "[]" so the column is never NULL.
func encodeExcludedFolders(folders []string) (string, error) {
	if len(folders) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(folders)
	if err != nil {
		return "", fmt.Errorf("storesqlite: encode excluded_folders_json: %w", err)
	}
	return string(b), nil
}

func (m *metadata) CreateIMAPImportAccount(ctx context.Context, create store.IMAPImportAccountCreate) (store.IMAPImportAccount, error) {
	if err := store.ValidateIMAPImportCredentialCT(create.CredentialCT); err != nil {
		return store.IMAPImportAccount{}, err
	}
	id, err := newOpaqueID(m.s.randReader)
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	now := m.s.clock.Now().UTC()
	nowUs := usMicros(now)
	state := create.State
	if state == "" {
		state = store.IMAPImportAccountStateEnabled
	}
	var deletePropagates int64
	if create.DeletePropagates {
		deletePropagates = 1
	}
	excludedFoldersJSON, err := encodeExcludedFolders(create.ExcludedFolders)
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	ownAddressesJSON, err := encodeExcludedFolders(create.OwnAddresses)
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	err = m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO imapimport_account
			  (id, identity_id, principal_id, account_name, host, port, tls_mode,
			   username, auth_method, backfill_floor_date,
			   credential_ct, state, last_success_at, last_error,
			   delete_propagates, excluded_folders_json, own_addresses_json,
			   created_at, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,NULL,'',?,?,?,?,?)`,
			id, nullStringOrNil(create.IdentityID), int64(create.PrincipalID),
			create.AccountName, create.Host, create.Port,
			string(create.TLSMode), create.Username, string(create.AuthMethod),
			nullOrMicros(ptrTimeOrZero(create.BackfillFloorDate)),
			create.CredentialCT, string(state),
			deletePropagates, excludedFoldersJSON, ownAddressesJSON, nowUs, nowUs,
		)
		return mapErr(err)
	})
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	acc := store.IMAPImportAccount{
		ID:                id,
		IdentityID:        create.IdentityID,
		PrincipalID:       create.PrincipalID,
		AccountName:       create.AccountName,
		Host:              create.Host,
		Port:              create.Port,
		TLSMode:           create.TLSMode,
		Username:          create.Username,
		AuthMethod:        create.AuthMethod,
		BackfillFloorDate: create.BackfillFloorDate,
		ExcludedFolders:   create.ExcludedFolders,
		OwnAddresses:      create.OwnAddresses,
		CredentialCT:      create.CredentialCT,
		State:             state,
		LastError:         "",
		DeletePropagates:  create.DeletePropagates,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	return acc, nil
}

func (m *metadata) UpdateIMAPImportAccount(ctx context.Context, update store.IMAPImportAccountUpdate) (store.IMAPImportAccount, error) {
	if err := store.ValidateIMAPImportCredentialCT(update.CredentialCT); err != nil {
		return store.IMAPImportAccount{}, err
	}
	now := m.s.clock.Now().UTC()
	nowUs := usMicros(now)
	var deletePropagates int64
	if update.DeletePropagates {
		deletePropagates = 1
	}
	excludedFoldersJSON, err := encodeExcludedFolders(update.ExcludedFolders)
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	ownAddressesJSON, err := encodeExcludedFolders(update.OwnAddresses)
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	err = m.runTx(ctx, func(tx *sql.Tx) error {
		// Build args in query column order so positional ? placeholders align.
		args := []any{
			nullStringOrNil(update.IdentityID),
			update.AccountName, update.Host, update.Port,
			string(update.TLSMode), update.Username, string(update.AuthMethod),
			nullOrMicros(ptrTimeOrZero(update.BackfillFloorDate)),
			excludedFoldersJSON, ownAddressesJSON,
			// oauth_provider: host and auth method, see the query.
			update.Host, string(update.AuthMethod),
		}
		var credExpr string
		if len(update.CredentialCT) > 0 {
			credExpr = "credential_ct = ?,"
			args = append(args, update.CredentialCT)
		}
		// debug_log: only update when the field is explicitly set.
		var debugLogExpr string
		if update.DebugLog != nil {
			var v int64
			if *update.DebugLog {
				v = 1
			}
			debugLogExpr = "debug_log = ?,"
			args = append(args, v)
		}
		args = append(args,
			string(update.State), deletePropagates, nowUs, string(update.State),
			update.ID, int64(update.PrincipalID),
		)
		res, err := tx.ExecContext(ctx, `
			UPDATE imapimport_account SET
			  identity_id = ?,
			  account_name = ?, host = ?, port = ?, tls_mode = ?,
			  username = ?, auth_method = ?,
			  backfill_floor_date = ?,
			  excluded_folders_json = ?, own_addresses_json = ?,
			  -- A new upstream host or a static credential detaches the row
			  -- from the consent client that issued its token. The
			  -- right-hand side reads the row's previous values.
			  oauth_provider = CASE WHEN host = ? AND ? = 'xoauth2' THEN oauth_provider ELSE '' END,
			  `+credExpr+debugLogExpr+`
			  state = ?, delete_propagates = ?, updated_at = ?,
			  errored_migrating = (errored_migrating <> 0 AND ? = 'errored')
			WHERE id = ? AND principal_id = ?`,
			args...,
		)
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: UpdateIMAPImportAccount rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return forgetDisabledIMAPRefusalTx(ctx, tx, update.ID, update.State, now)
	})
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	return m.GetIMAPImportAccount(ctx, update.ID)
}

func (m *metadata) GetIMAPImportAccount(ctx context.Context, id string) (store.IMAPImportAccount, error) {
	row := m.s.db.QueryRowContext(ctx,
		`SELECT `+imapImportAccountSelectCols+`
		   FROM imapimport_account WHERE id = ?`, id)
	return scanIMAPImportAccount(row)
}

func (m *metadata) ListIMAPImportAccountsByPrincipal(ctx context.Context, principalID store.PrincipalID) ([]store.IMAPImportAccount, error) {
	rows, err := m.s.db.QueryContext(ctx,
		`SELECT `+imapImportAccountSelectCols+`
		   FROM imapimport_account WHERE principal_id = ?
		   ORDER BY created_at ASC`,
		int64(principalID))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	return scanIMAPImportAccountRows(rows)
}

func (m *metadata) ListEnabledIMAPImportAccounts(ctx context.Context) ([]store.IMAPImportAccount, error) {
	rows, err := m.s.db.QueryContext(ctx,
		`SELECT `+imapImportAccountSelectCols+`
		   FROM imapimport_account WHERE state IN ('enabled','migrating')
		   ORDER BY created_at ASC`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	return scanIMAPImportAccountRows(rows)
}

func scanIMAPImportAccountRows(rows *sql.Rows) ([]store.IMAPImportAccount, error) {
	var out []store.IMAPImportAccount
	for rows.Next() {
		acc, err := scanIMAPImportAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, acc)
	}
	return out, rows.Err()
}

func (m *metadata) DeleteIMAPImportAccount(ctx context.Context, principalID store.PrincipalID, id string) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		// The refusal is keyed by id alone, so check the owner first.
		var owner int64
		if err := tx.QueryRowContext(ctx, `SELECT principal_id FROM imapimport_account WHERE id = ?`, id).Scan(&owner); err != nil {
			return mapErr(err)
		}
		if owner != int64(principalID) {
			return store.ErrNotFound
		}
		if err := forgetExternalRefusedTx(ctx, tx,
			store.ExternalAccountRef{Kind: store.ExternalAccountIMAP, ID: id},
			m.s.clock.Now().UTC()); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			`DELETE FROM imapimport_account WHERE id = ? AND principal_id = ?`,
			id, int64(principalID))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: DeleteIMAPImportAccount rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) SetIMAPImportAccountState(ctx context.Context, id string, state store.IMAPImportAccountState, lastError string, lastSuccessAt *time.Time) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		now := m.s.clock.Now().UTC()
		var lastSuccessUs any
		if lastSuccessAt != nil && !lastSuccessAt.IsZero() {
			lastSuccessUs = usMicros(*lastSuccessAt)
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE imapimport_account SET
			  state = ?, last_error = ?,
			  errored_migrating = CASE WHEN ? <> 'errored' THEN 0
			                           WHEN state = 'migrating' THEN 1
			                           WHEN state = 'errored' THEN errored_migrating
			                           ELSE 0 END,
			  last_success_at = COALESCE(?, last_success_at),
			  updated_at = ?
			WHERE id = ?`,
			string(state), lastError, string(state), lastSuccessUs, usMicros(now), id)
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: SetIMAPImportAccountState rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return forgetDisabledIMAPRefusalTx(ctx, tx, id, state, now)
	})
}

func (m *metadata) SetIMAPImportOAuthCredential(ctx context.Context, principalID store.PrincipalID, id, provider string, credentialCT []byte) error {
	if len(credentialCT) == 0 {
		return fmt.Errorf("%w: empty credential", store.ErrInvalidArgument)
	}
	if err := store.ValidateIMAPImportCredentialCT(credentialCT); err != nil {
		return err
	}
	return m.runTx(ctx, func(tx *sql.Tx) error {
		now := m.s.clock.Now().UTC()
		res, err := tx.ExecContext(ctx, `
			UPDATE imapimport_account SET
			  credential_ct = ?, auth_method = 'xoauth2', oauth_provider = ?,
			  last_error = CASE WHEN state = 'errored' THEN '' ELSE last_error END,
			  state = CASE WHEN state <> 'errored' THEN state
			               WHEN errored_migrating <> 0 THEN 'migrating' ELSE 'enabled' END,
			  errored_migrating = 0,
			  updated_at = ?
			WHERE id = ? AND principal_id = ?`,
			credentialCT, provider, usMicros(now), id, int64(principalID))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: SetIMAPImportOAuthCredential rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		_, err = setExternalRefusedTx(ctx, tx,
			store.ExternalAccountRef{Kind: store.ExternalAccountIMAP, ID: id}, false, now)
		return err
	})
}

func (m *metadata) SetIMAPImportProvenanceMailbox(ctx context.Context, id string, mailboxID store.MailboxID) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE imapimport_account SET provenance_mailbox_id = ?, updated_at = ?
			   WHERE id = ?`,
			int64(mailboxID), usMicros(m.s.clock.Now().UTC()), id)
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: SetIMAPImportProvenanceMailbox rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

// SetIMAPImportLearnedAddresses implements store.Metadata (re #396, third
// round). Always writes both learned_addresses_json (never NULL once
// written, even for an empty result) and addresses_learned_at, so a
// caller cannot distinguish "learning ran, found nothing" from "learning
// never ran" -- see store.IMAPImportAccount.OwnAddressesComplete.
func (m *metadata) SetIMAPImportLearnedAddresses(ctx context.Context, id string, addresses []string) error {
	learnedJSON, err := encodeExcludedFolders(dedupeSortedAddresses(addresses))
	if err != nil {
		return err
	}
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE imapimport_account
			   SET learned_addresses_json = ?, addresses_learned_at = ?, updated_at = ?
			 WHERE id = ?`,
			learnedJSON, usMicros(m.s.clock.Now().UTC()), usMicros(m.s.clock.Now().UTC()), id)
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: SetIMAPImportLearnedAddresses rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) ListIMAPImportMessageStatesByAccount(ctx context.Context, accountID string) ([]store.IMAPImportMessageState, error) {
	rows, err := m.s.db.QueryContext(ctx,
		`SELECT `+imapImportMessageStateSelectCols+`
		   FROM imapimport_message_state WHERE account_id = ?`,
		accountID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	return scanIMAPImportMessageStateRows(rows)
}

func (m *metadata) CountIMAPImportMessagesByAccount(ctx context.Context, accountID string) (int64, error) {
	var n int64
	err := m.s.db.QueryRowContext(ctx,
		`SELECT COUNT(DISTINCT herold_message_id) FROM imapimport_message_state WHERE account_id = ?`,
		accountID).Scan(&n)
	if err != nil {
		return 0, mapErr(err)
	}
	return n, nil
}

func (m *metadata) ListIMAPImportMessageStatesByMessage(ctx context.Context, heroldMessageID store.MessageID) ([]store.IMAPImportMessageState, error) {
	rows, err := m.s.db.QueryContext(ctx,
		`SELECT `+imapImportMessageStateSelectCols+`
		   FROM imapimport_message_state WHERE herold_message_id = ?`,
		int64(heroldMessageID))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	return scanIMAPImportMessageStateRows(rows)
}

func scanIMAPImportMessageStateRows(rows *sql.Rows) ([]store.IMAPImportMessageState, error) {
	var out []store.IMAPImportMessageState
	for rows.Next() {
		s, err := scanIMAPImportMessageState(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// -- folder map -----------------------------------------------------------

func (m *metadata) GetIMAPImportFolderMap(ctx context.Context, accountID string) ([]store.IMAPImportFolderMapEntry, error) {
	rows, err := m.s.db.QueryContext(ctx,
		`SELECT account_id, upstream_folder, herold_mailbox_name
		   FROM imapimport_folder_map WHERE account_id = ?
		   ORDER BY upstream_folder ASC`,
		accountID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.IMAPImportFolderMapEntry
	for rows.Next() {
		var e store.IMAPImportFolderMapEntry
		if err := rows.Scan(&e.AccountID, &e.UpstreamFolder, &e.HeroldMailboxName); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (m *metadata) SetIMAPImportFolderMap(ctx context.Context, accountID string, entries []store.IMAPImportFolderMapEntry) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM imapimport_folder_map WHERE account_id = ?`, accountID); err != nil {
			return mapErr(err)
		}
		for _, e := range entries {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO imapimport_folder_map (account_id, upstream_folder, herold_mailbox_name)
				 VALUES (?, ?, ?)`,
				accountID, e.UpstreamFolder, e.HeroldMailboxName); err != nil {
				return mapErr(err)
			}
		}
		return nil
	})
}

// -- folder cursor --------------------------------------------------------

func (m *metadata) GetIMAPImportFolderCursor(ctx context.Context, accountID, upstreamFolder string) (store.IMAPImportFolderCursor, bool, error) {
	row := m.s.db.QueryRowContext(ctx,
		`SELECT account_id, upstream_folder, uidvalidity, uidnext,
		        low_water_uid, high_water_uid, highest_modseq
		   FROM imapimport_folder_cursor
		  WHERE account_id = ? AND upstream_folder = ?`,
		accountID, upstreamFolder)
	c, err := scanIMAPImportFolderCursor(row)
	if err == store.ErrNotFound {
		return store.IMAPImportFolderCursor{}, false, nil
	}
	if err != nil {
		return store.IMAPImportFolderCursor{}, false, err
	}
	return c, true, nil
}

func scanIMAPImportFolderCursor(row rowLike) (store.IMAPImportFolderCursor, error) {
	var (
		accountID, upstreamFolder   string
		uidvalidity, uidnext        int64
		lowWater, highWater, modseq int64
	)
	err := row.Scan(&accountID, &upstreamFolder,
		&uidvalidity, &uidnext, &lowWater, &highWater, &modseq)
	if err != nil {
		return store.IMAPImportFolderCursor{}, mapErr(err)
	}
	return store.IMAPImportFolderCursor{
		AccountID:      accountID,
		UpstreamFolder: upstreamFolder,
		UIDValidity:    uint64(uidvalidity),
		UIDNext:        uint64(uidnext),
		LowWaterUID:    uint64(lowWater),
		HighWaterUID:   uint64(highWater),
		HighestModSeq:  uint64(modseq),
	}, nil
}

func (m *metadata) UpsertIMAPImportFolderCursor(ctx context.Context, cursor store.IMAPImportFolderCursor) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO imapimport_folder_cursor
			  (account_id, upstream_folder, uidvalidity, uidnext,
			   low_water_uid, high_water_uid, highest_modseq)
			VALUES (?,?,?,?,?,?,?)
			ON CONFLICT(account_id, upstream_folder) DO UPDATE SET
			  uidvalidity     = excluded.uidvalidity,
			  uidnext         = excluded.uidnext,
			  low_water_uid   = excluded.low_water_uid,
			  high_water_uid  = excluded.high_water_uid,
			  highest_modseq  = excluded.highest_modseq`,
			cursor.AccountID, cursor.UpstreamFolder,
			int64(cursor.UIDValidity), int64(cursor.UIDNext),
			int64(cursor.LowWaterUID), int64(cursor.HighWaterUID),
			int64(cursor.HighestModSeq),
		)
		return mapErr(err)
	})
}

func (m *metadata) DeleteIMAPImportFolderCursor(ctx context.Context, accountID, upstreamFolder string) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`DELETE FROM imapimport_folder_cursor
			  WHERE account_id = ? AND upstream_folder = ?`,
			accountID, upstreamFolder)
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: DeleteIMAPImportFolderCursor rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

// -- message state --------------------------------------------------------

func (m *metadata) GetIMAPImportMessageState(ctx context.Context, accountID, upstreamFolder string, upstreamUID uint32) (store.IMAPImportMessageState, bool, error) {
	row := m.s.db.QueryRowContext(ctx,
		`SELECT `+imapImportMessageStateSelectCols+`
		   FROM imapimport_message_state
		  WHERE account_id = ? AND upstream_folder = ? AND upstream_uid = ?`,
		accountID, upstreamFolder, int64(upstreamUID))
	s, err := scanIMAPImportMessageState(row)
	if err == store.ErrNotFound {
		return store.IMAPImportMessageState{}, false, nil
	}
	if err != nil {
		return store.IMAPImportMessageState{}, false, err
	}
	return s, true, nil
}

func (m *metadata) GetIMAPImportMessageStateByMessage(ctx context.Context, accountID string, heroldMessageID store.MessageID) (store.IMAPImportMessageState, bool, error) {
	row := m.s.db.QueryRowContext(ctx,
		`SELECT `+imapImportMessageStateSelectCols+`
		   FROM imapimport_message_state
		  WHERE account_id = ? AND herold_message_id = ?`,
		accountID, int64(heroldMessageID))
	s, err := scanIMAPImportMessageState(row)
	if err == store.ErrNotFound {
		return store.IMAPImportMessageState{}, false, nil
	}
	if err != nil {
		return store.IMAPImportMessageState{}, false, err
	}
	return s, true, nil
}

func scanIMAPImportMessageState(row rowLike) (store.IMAPImportMessageState, error) {
	var (
		accountID, upstreamFolder string
		upstreamUID               int64
		heroldMessageID           int64
		heroldMailboxID           int64
		lastSyncedFlags           int32
		copiedMessageID           int64
		mappedMailboxID           int64
		upstreamMessageID         string
		upstreamSize              int64
	)
	err := row.Scan(&accountID, &upstreamFolder, &upstreamUID,
		&heroldMessageID, &heroldMailboxID, &lastSyncedFlags, &copiedMessageID,
		&mappedMailboxID, &upstreamMessageID, &upstreamSize)
	if err != nil {
		return store.IMAPImportMessageState{}, mapErr(err)
	}
	return store.IMAPImportMessageState{
		AccountID:       accountID,
		UpstreamFolder:  upstreamFolder,
		UpstreamUID:     uint32(upstreamUID),
		HeroldMessageID: store.MessageID(heroldMessageID),
		HeroldMailboxID: store.MailboxID(heroldMailboxID),
		LastSyncedFlags: store.IMAPImportSyncedFlags(lastSyncedFlags),
		CopiedMessageID: store.MessageID(copiedMessageID),
		MappedMailboxID: store.MailboxID(mappedMailboxID),

		UpstreamMessageID: upstreamMessageID,
		UpstreamSize:      upstreamSize,
	}, nil
}

func (m *metadata) UpsertIMAPImportMessageState(ctx context.Context, state store.IMAPImportMessageState) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO imapimport_message_state
			  (account_id, upstream_folder, upstream_uid,
			   herold_message_id, herold_mailbox_id, last_synced_flags,
			   mapped_mailbox_id, upstream_message_id, upstream_size)
			VALUES (?,?,?,?,?,?,?,?,?)
			ON CONFLICT(account_id, upstream_folder, upstream_uid) DO UPDATE SET
			  herold_message_id = excluded.herold_message_id,
			  herold_mailbox_id = excluded.herold_mailbox_id,
			  last_synced_flags = excluded.last_synced_flags,
			  mapped_mailbox_id = excluded.mapped_mailbox_id,
			  upstream_message_id = excluded.upstream_message_id,
			  upstream_size = excluded.upstream_size`,
			state.AccountID, state.UpstreamFolder, int64(state.UpstreamUID),
			int64(state.HeroldMessageID), int64(state.HeroldMailboxID),
			int32(state.LastSyncedFlags), int64(state.MappedMailboxID),
			state.UpstreamMessageID, state.UpstreamSize,
		)
		return mapErr(err)
	})
}

func (m *metadata) EnsureIMAPImportMessageState(ctx context.Context, state store.IMAPImportMessageState) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO imapimport_message_state
			  (account_id, upstream_folder, upstream_uid, herold_message_id, herold_mailbox_id, last_synced_flags, mapped_mailbox_id, upstream_message_id, upstream_size)
			VALUES (?,?,?,?,?,?,?,?,?)
			ON CONFLICT(account_id, upstream_folder, upstream_uid) DO UPDATE SET
			  herold_message_id = excluded.herold_message_id,
			  herold_mailbox_id = excluded.herold_mailbox_id,
			  last_synced_flags = excluded.last_synced_flags,
			  mapped_mailbox_id = excluded.mapped_mailbox_id,
			  upstream_message_id = excluded.upstream_message_id,
			  upstream_size = excluded.upstream_size
			WHERE imapimport_message_state.herold_message_id <> excluded.herold_message_id`,
			state.AccountID, state.UpstreamFolder, int64(state.UpstreamUID),
			int64(state.HeroldMessageID), int64(state.HeroldMailboxID),
			int32(state.LastSyncedFlags), int64(state.MappedMailboxID),
			state.UpstreamMessageID, state.UpstreamSize,
		)
		return mapErr(err)
	})
}

func (m *metadata) ListIMAPImportMessageStatesByFolder(ctx context.Context, accountID, upstreamFolder string) ([]store.IMAPImportMessageState, error) {
	rows, err := m.s.db.QueryContext(ctx,
		`SELECT `+imapImportMessageStateSelectCols+`
		   FROM imapimport_message_state WHERE account_id = ? AND upstream_folder = ?`,
		accountID, upstreamFolder)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	return scanIMAPImportMessageStateRows(rows)
}

func (m *metadata) SetIMAPImportMessageStateIdentity(ctx context.Context, accountID, upstreamFolder string, upstreamUID uint32, heroldMessageID store.MessageID, upstreamMessageID string, upstreamSize int64) (bool, error) {
	var applied bool
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE imapimport_message_state
			    SET upstream_message_id = ?, upstream_size = ?
			  WHERE account_id = ? AND upstream_folder = ? AND upstream_uid = ?
			    AND herold_message_id = ?
			    AND upstream_message_id = '' AND upstream_size = 0`,
			upstreamMessageID, upstreamSize,
			accountID, upstreamFolder, int64(upstreamUID), int64(heroldMessageID))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: SetIMAPImportMessageStateIdentity rows affected: %w", err)
		}
		applied = n > 0
		return nil
	})
	return applied, err
}

func (m *metadata) SetIMAPImportMessageStateFlags(ctx context.Context, accountID, upstreamFolder string, upstreamUID uint32, heroldMessageID store.MessageID, flags store.IMAPImportSyncedFlags) (bool, error) {
	var applied bool
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE imapimport_message_state
			    SET last_synced_flags = ?
			  WHERE account_id = ? AND upstream_folder = ? AND upstream_uid = ?
			    AND herold_message_id = ?`,
			int32(flags), accountID, upstreamFolder, int64(upstreamUID), int64(heroldMessageID))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: SetIMAPImportMessageStateFlags rows affected: %w", err)
		}
		applied = n > 0
		return nil
	})
	return applied, err
}

func (m *metadata) MoveIMAPImportMessageStatePlacement(ctx context.Context, accountID, upstreamFolder string, upstreamUID uint32, heroldMessageID store.MessageID, fromMailboxID, toMailboxID, mappedIfUnset store.MailboxID, addFlags store.IMAPImportSyncedFlags) (bool, error) {
	var applied bool
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE imapimport_message_state
			    SET herold_mailbox_id = ?,
			        mapped_mailbox_id = CASE WHEN mapped_mailbox_id = 0 THEN ? ELSE mapped_mailbox_id END,
			        last_synced_flags = last_synced_flags | ?
			  WHERE account_id = ? AND upstream_folder = ? AND upstream_uid = ?
			    AND herold_message_id = ? AND herold_mailbox_id = ?`,
			int64(toMailboxID), int64(mappedIfUnset), int32(addFlags),
			accountID, upstreamFolder, int64(upstreamUID), int64(heroldMessageID), int64(fromMailboxID))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: MoveIMAPImportMessageStatePlacement rows affected: %w", err)
		}
		applied = n > 0
		return nil
	})
	return applied, err
}

func (m *metadata) DeleteIMAPImportMessageState(ctx context.Context, accountID, upstreamFolder string, upstreamUID uint32) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`DELETE FROM imapimport_message_state
			  WHERE account_id = ? AND upstream_folder = ? AND upstream_uid = ?`,
			accountID, upstreamFolder, int64(upstreamUID))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: DeleteIMAPImportMessageState rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

// dedupeSortedAddresses returns addresses deduplicated and sorted, used by
// SetIMAPImportLearnedAddresses (re #396, third round) so a caller that
// merges an incremental sighting into an existing list (or a backfill
// pass that revisits the same header value across several messages)
// never persists a repeated entry.
func dedupeSortedAddresses(addresses []string) []string {
	seen := make(map[string]struct{}, len(addresses))
	out := make([]string, 0, len(addresses))
	for _, a := range addresses {
		if _, ok := seen[a]; ok {
			continue
		}
		seen[a] = struct{}{}
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

// nullStringOrNil returns nil when s is empty (so the column is written as
// SQL NULL) and the string otherwise. Used for the nullable identity_id
// column on imapimport_account.
func nullStringOrNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ptrTimeOrZero returns the time.Time value pointed to by t, or the zero
// value when t is nil. Used by nullOrMicros to encode nullable timestamps.
func ptrTimeOrZero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// forgetDisabledIMAPRefusalTx clears the refusal of an import that state
// disables.
func forgetDisabledIMAPRefusalTx(ctx context.Context, tx *sql.Tx, id string, state store.IMAPImportAccountState, now time.Time) error {
	if state != store.IMAPImportAccountStateDisabled {
		return nil
	}
	return forgetExternalRefusedTx(ctx, tx,
		store.ExternalAccountRef{Kind: store.ExternalAccountIMAP, ID: id}, now)
}
