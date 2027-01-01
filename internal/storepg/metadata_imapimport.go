package storepg

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hanshuebner/herold/internal/store"
)

// This file implements the IMAP-import store methods (issue #25,
// REQ-IMAP-IMP-02, -15..19, -34, -42, -70, -74) for the Postgres backend.
// Schema commentary lives in migrations/0057_imap_import.sql.

const imapImportAccountSelectColsPG = `
	id, identity_id, principal_id, account_name, host, port, tls_mode,
	username, auth_method, backfill_floor_date,
	credential_ct, state, last_success_at, last_error,
	delete_propagates, provenance_mailbox_id, debug_log,
	excluded_folders_json, own_addresses_json, learned_addresses_json,
	addresses_learned_at, created_at, updated_at, refused_since_us, oauth_provider, errored_migrating`

// imapImportMessageStateSelectColsPG is shared by every message_state
// read site so the copied_message_id column (migration 0104, issue
// #227) stays in sync across them.
const imapImportMessageStateSelectColsPG = `
	account_id, upstream_folder, upstream_uid,
	herold_message_id, herold_mailbox_id, last_synced_flags, copied_message_id,
	mapped_mailbox_id, upstream_message_id, upstream_size`

func scanIMAPImportAccountPG(row pgx.Row) (store.IMAPImportAccount, error) {
	var (
		id, accountName, host, tlsMode, username, authMethod, state, lastError string
		identityID                                                             *string
		pid, port                                                              int64
		backfillFloorUs, lastSuccessUs                                         *int64
		credentialCT                                                           []byte
		deletePropagates                                                       bool
		provenanceMailboxID                                                    *int64
		debugLog                                                               bool
		excludedFoldersJSON, ownAddressesJSON                                  string
		learnedAddressesJSON                                                   *string
		addressesLearnedAtUs                                                   *int64
		createdUs, updatedUs                                                   int64
		refusedUs                                                              int64
		oauthProvider                                                          string
		erroredMigrating                                                       bool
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
	excludedFolders, err := decodeExcludedFoldersPG(excludedFoldersJSON)
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	ownAddresses, err := decodeExcludedFoldersPG(ownAddressesJSON)
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	var learnedAddresses []string
	if learnedAddressesJSON != nil {
		learnedAddresses, err = decodeExcludedFoldersPG(*learnedAddressesJSON)
		if err != nil {
			return store.IMAPImportAccount{}, err
		}
		if learnedAddresses == nil {
			// A non-NULL learned_addresses_json means the learning pass
			// ran (see AddressesLearnedAt below); keep the distinction
			// between "ran, found nothing" and "never ran" visible on
			// LearnedAddresses itself rather than collapsing both to nil.
			learnedAddresses = []string{}
		}
	}
	acc := store.IMAPImportAccount{
		ID:                  id,
		IdentityID:          strDeref(identityID),
		ProvenanceMailboxID: store.MailboxID(int64Deref(provenanceMailboxID)),
		PrincipalID:         store.PrincipalID(pid),
		AccountName:         accountName,
		Host:                host,
		Port:                int(port),
		TLSMode:             store.IMAPImportTLSMode(tlsMode),
		Username:            username,
		AuthMethod:          store.IMAPImportAuthMethod(authMethod),
		CredentialCT:        nilSafeBytes(credentialCT),
		OAuthProvider:       oauthProvider,
		ErroredMigrating:    erroredMigrating,
		State:               store.IMAPImportAccountState(state),
		LastError:           lastError,
		DeletePropagates:    deletePropagates,
		DebugLog:            debugLog,
		ExcludedFolders:     excludedFolders,
		OwnAddresses:        ownAddresses,
		LearnedAddresses:    learnedAddresses,
		CreatedAt:           fromMicros(createdUs),
		UpdatedAt:           fromMicros(updatedUs),
	}
	if refusedUs != 0 {
		acc.RefusedSince = fromMicros(refusedUs)
	}
	if backfillFloorUs != nil {
		t := fromMicros(*backfillFloorUs)
		acc.BackfillFloorDate = &t
	}
	if lastSuccessUs != nil {
		t := fromMicros(*lastSuccessUs)
		acc.LastSuccessAt = &t
	}
	if addressesLearnedAtUs != nil {
		t := fromMicros(*addressesLearnedAtUs)
		acc.AddressesLearnedAt = &t
	}
	return acc, nil
}

// decodeExcludedFoldersPG parses the excluded_folders_json column. An empty
// string (should not occur; the column default is "[]") decodes to nil.
func decodeExcludedFoldersPG(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("storepg: decode excluded_folders_json: %w", err)
	}
	return out, nil
}

// encodeExcludedFoldersPG serialises an excluded-folders list for storage.
// A nil/empty slice encodes to "[]" so the column is never NULL.
func encodeExcludedFoldersPG(folders []string) (string, error) {
	if len(folders) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(folders)
	if err != nil {
		return "", fmt.Errorf("storepg: encode excluded_folders_json: %w", err)
	}
	return string(b), nil
}

func (m *metadata) CreateIMAPImportAccount(ctx context.Context, create store.IMAPImportAccountCreate) (store.IMAPImportAccount, error) {
	if err := store.ValidateIMAPImportCredentialCT(create.CredentialCT); err != nil {
		return store.IMAPImportAccount{}, err
	}
	id, err := newOpaqueIDPG(m.s.randReader)
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	now := m.s.clock.Now().UTC()
	nowUs := usMicros(now)
	state := create.State
	if state == "" {
		state = store.IMAPImportAccountStateEnabled
	}
	excludedFoldersJSON, err := encodeExcludedFoldersPG(create.ExcludedFolders)
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	ownAddressesJSON, err := encodeExcludedFoldersPG(create.OwnAddresses)
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	err = m.runTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO imapimport_account
			  (id, identity_id, principal_id, account_name, host, port, tls_mode,
			   username, auth_method, backfill_floor_date,
			   credential_ct, state, last_success_at, last_error,
			   delete_propagates, excluded_folders_json, own_addresses_json,
			   created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,NULL,'',$13,$14,$15,$16,$17)`,
			id, nullStringOrNilPG(create.IdentityID), int64(create.PrincipalID),
			create.AccountName, create.Host, create.Port,
			string(create.TLSMode), create.Username, string(create.AuthMethod),
			nullOrMicrosPG(create.BackfillFloorDate),
			create.CredentialCT, string(state),
			create.DeletePropagates, excludedFoldersJSON, ownAddressesJSON, nowUs, nowUs,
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

	excludedFoldersJSON, err := encodeExcludedFoldersPG(update.ExcludedFolders)
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	ownAddressesJSON, err := encodeExcludedFoldersPG(update.OwnAddresses)
	if err != nil {
		return store.IMAPImportAccount{}, err
	}
	err = m.runTx(ctx, func(tx pgx.Tx) error {
		// Build the query dynamically: always-present columns first, then
		// optional columns (credential_ct, debug_log) appended only when
		// the caller supplied them so existing values are preserved.
		args := []any{
			update.AccountName, update.Host, update.Port,
			string(update.TLSMode), update.Username, string(update.AuthMethod),
			nullOrMicrosPG(update.BackfillFloorDate),
			string(update.State), update.DeletePropagates, nowUs,
			nullStringOrNilPG(update.IdentityID),
			excludedFoldersJSON, ownAddressesJSON,
		}
		// $1..$7 are the always-present non-credential columns, $8=state,
		// $9=delete_propagates, $10=updated_at, $11=identity_id,
		// $12=excluded_folders_json, $13=own_addresses_json.
		setParts := `
			  account_name = $1, host = $2, port = $3, tls_mode = $4,
			  username = $5, auth_method = $6,
			  backfill_floor_date = $7,
			  state = $8, delete_propagates = $9, updated_at = $10,
			  identity_id = $11, excluded_folders_json = $12,
			  own_addresses_json = $13,
			  errored_migrating = (errored_migrating AND $8::text = 'errored')`
		n := 13 // count of args so far
		// A new upstream host or a static credential detaches the row from
		// the consent client that issued its token. The right-hand side
		// reads the row's previous values.
		setParts += ", oauth_provider = CASE WHEN host = $2 AND $6::text = 'xoauth2' THEN oauth_provider ELSE '' END"
		if len(update.CredentialCT) > 0 {
			n++
			setParts += fmt.Sprintf(", credential_ct = $%d", n)
			args = append(args, update.CredentialCT)
		}
		if update.DebugLog != nil {
			n++
			setParts += fmt.Sprintf(", debug_log = $%d", n)
			args = append(args, *update.DebugLog)
		}
		n++ // WHERE id
		idParam := fmt.Sprintf("$%d", n)
		args = append(args, update.ID)
		n++ // WHERE principal_id
		pidParam := fmt.Sprintf("$%d", n)
		args = append(args, int64(update.PrincipalID))

		query := "UPDATE imapimport_account SET " + setParts +
			" WHERE id = " + idParam + " AND principal_id = " + pidParam
		res, err := tx.Exec(ctx, query, args...)
		if err != nil {
			return mapErr(err)
		}
		if res.RowsAffected() == 0 {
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
	row := m.s.pool.QueryRow(ctx,
		`SELECT `+imapImportAccountSelectColsPG+`
		   FROM imapimport_account WHERE id = $1`, id)
	return scanIMAPImportAccountPG(row)
}

func (m *metadata) ListIMAPImportAccountsByPrincipal(ctx context.Context, principalID store.PrincipalID) ([]store.IMAPImportAccount, error) {
	rows, err := m.s.pool.Query(ctx,
		`SELECT `+imapImportAccountSelectColsPG+`
		   FROM imapimport_account WHERE principal_id = $1
		   ORDER BY created_at ASC`,
		int64(principalID))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	return collectIMAPImportAccountRowsPG(rows)
}

func (m *metadata) ListEnabledIMAPImportAccounts(ctx context.Context) ([]store.IMAPImportAccount, error) {
	rows, err := m.s.pool.Query(ctx,
		`SELECT `+imapImportAccountSelectColsPG+`
		   FROM imapimport_account WHERE state IN ('enabled','migrating')
		   ORDER BY created_at ASC`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	return collectIMAPImportAccountRowsPG(rows)
}

func collectIMAPImportAccountRowsPG(rows pgx.Rows) ([]store.IMAPImportAccount, error) {
	var out []store.IMAPImportAccount
	for rows.Next() {
		acc, err := scanIMAPImportAccountPG(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, acc)
	}
	return out, rows.Err()
}

func (m *metadata) DeleteIMAPImportAccount(ctx context.Context, principalID store.PrincipalID, id string) error {
	return m.runTx(ctx, func(tx pgx.Tx) error {
		// The refusal is keyed by id alone, so check the owner first.
		var owner int64
		if err := tx.QueryRow(ctx, `SELECT principal_id FROM imapimport_account WHERE id = $1`, id).Scan(&owner); err != nil {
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
		tag, err := tx.Exec(ctx,
			`DELETE FROM imapimport_account WHERE id = $1 AND principal_id = $2`,
			id, int64(principalID))
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) SetIMAPImportAccountState(ctx context.Context, id string, state store.IMAPImportAccountState, lastError string, lastSuccessAt *time.Time) error {
	return m.runTx(ctx, func(tx pgx.Tx) error {
		now := m.s.clock.Now().UTC()
		tag, err := tx.Exec(ctx, `
			UPDATE imapimport_account SET
			  state = $1, last_error = $2,
			  errored_migrating = CASE WHEN $1::text <> 'errored' THEN FALSE
			                           WHEN state = 'migrating' THEN TRUE
			                           WHEN state = 'errored' THEN errored_migrating
			                           ELSE FALSE END,
			  last_success_at = COALESCE($3, last_success_at),
			  updated_at = $4
			WHERE id = $5`,
			string(state), lastError,
			nullOrMicrosPG(lastSuccessAt),
			usMicros(now), id)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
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
	return m.runTx(ctx, func(tx pgx.Tx) error {
		now := m.s.clock.Now().UTC()
		tag, err := tx.Exec(ctx, `
			UPDATE imapimport_account SET
			  credential_ct = $1, auth_method = 'xoauth2', oauth_provider = $2,
			  last_error = CASE WHEN state = 'errored' THEN '' ELSE last_error END,
			  state = CASE WHEN state <> 'errored' THEN state
			               WHEN errored_migrating THEN 'migrating' ELSE 'enabled' END,
			  errored_migrating = FALSE,
			  updated_at = $3
			WHERE id = $4 AND principal_id = $5`,
			credentialCT, provider, usMicros(now), id, int64(principalID))
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return store.ErrNotFound
		}
		_, err = setExternalRefusedTx(ctx, tx,
			store.ExternalAccountRef{Kind: store.ExternalAccountIMAP, ID: id}, false, now)
		return err
	})
}

func (m *metadata) SetIMAPImportProvenanceMailbox(ctx context.Context, id string, mailboxID store.MailboxID) error {
	return m.runTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE imapimport_account SET provenance_mailbox_id = $1, updated_at = $2
			   WHERE id = $3`,
			int64(mailboxID), usMicros(m.s.clock.Now().UTC()), id)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

// SetIMAPImportLearnedAddresses implements store.Metadata (re #396, third
// round). See storesqlite's implementation for the "never NULL once
// written" contract.
func (m *metadata) SetIMAPImportLearnedAddresses(ctx context.Context, id string, addresses []string) error {
	learnedJSON, err := encodeExcludedFoldersPG(dedupeSortedAddressesPG(addresses))
	if err != nil {
		return err
	}
	return m.runTx(ctx, func(tx pgx.Tx) error {
		now := usMicros(m.s.clock.Now().UTC())
		tag, err := tx.Exec(ctx,
			`UPDATE imapimport_account
			   SET learned_addresses_json = $1, addresses_learned_at = $2, updated_at = $3
			 WHERE id = $4`,
			learnedJSON, now, now, id)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) ListIMAPImportMessageStatesByAccount(ctx context.Context, accountID string) ([]store.IMAPImportMessageState, error) {
	rows, err := m.s.pool.Query(ctx,
		`SELECT `+imapImportMessageStateSelectColsPG+`
		   FROM imapimport_message_state WHERE account_id = $1`,
		accountID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	return collectIMAPImportMessageStateRowsPG(rows)
}

func (m *metadata) CountIMAPImportMessagesByAccount(ctx context.Context, accountID string) (int64, error) {
	var n int64
	err := m.s.pool.QueryRow(ctx,
		`SELECT COUNT(DISTINCT herold_message_id) FROM imapimport_message_state WHERE account_id = $1`,
		accountID).Scan(&n)
	if err != nil {
		return 0, mapErr(err)
	}
	return n, nil
}

func (m *metadata) ListIMAPImportMessageStatesByMessage(ctx context.Context, heroldMessageID store.MessageID) ([]store.IMAPImportMessageState, error) {
	rows, err := m.s.pool.Query(ctx,
		`SELECT `+imapImportMessageStateSelectColsPG+`
		   FROM imapimport_message_state WHERE herold_message_id = $1`,
		int64(heroldMessageID))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	return collectIMAPImportMessageStateRowsPG(rows)
}

func collectIMAPImportMessageStateRowsPG(rows pgx.Rows) ([]store.IMAPImportMessageState, error) {
	var out []store.IMAPImportMessageState
	for rows.Next() {
		s, err := scanIMAPImportMessageStatePG(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// dedupeSortedAddressesPG mirrors storesqlite's dedupeSortedAddresses.
func dedupeSortedAddressesPG(addresses []string) []string {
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

// int64Deref returns 0 when p is nil, otherwise *p.
func int64Deref(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// nullOrMicrosPG returns nil when t is nil or zero, otherwise usMicros(*t).
func nullOrMicrosPG(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return usMicros(*t)
}

// nullStringOrNilPG returns nil when s is empty (written as SQL NULL) and the
// string otherwise. Used for the nullable identity_id column.
func nullStringOrNilPG(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// strDeref returns the empty string when p is nil, otherwise *p. Used to scan
// a nullable TEXT column into a non-pointer store field.
func strDeref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// -- folder map -----------------------------------------------------------

func (m *metadata) GetIMAPImportFolderMap(ctx context.Context, accountID string) ([]store.IMAPImportFolderMapEntry, error) {
	rows, err := m.s.pool.Query(ctx,
		`SELECT account_id, upstream_folder, herold_mailbox_name
		   FROM imapimport_folder_map WHERE account_id = $1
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
	return m.runTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`DELETE FROM imapimport_folder_map WHERE account_id = $1`, accountID); err != nil {
			return mapErr(err)
		}
		for _, e := range entries {
			if _, err := tx.Exec(ctx,
				`INSERT INTO imapimport_folder_map (account_id, upstream_folder, herold_mailbox_name)
				 VALUES ($1, $2, $3)`,
				accountID, e.UpstreamFolder, e.HeroldMailboxName); err != nil {
				return mapErr(err)
			}
		}
		return nil
	})
}

// -- folder cursor --------------------------------------------------------

func (m *metadata) GetIMAPImportFolderCursor(ctx context.Context, accountID, upstreamFolder string) (store.IMAPImportFolderCursor, bool, error) {
	row := m.s.pool.QueryRow(ctx,
		`SELECT account_id, upstream_folder, uidvalidity, uidnext,
		        low_water_uid, high_water_uid, highest_modseq
		   FROM imapimport_folder_cursor
		  WHERE account_id = $1 AND upstream_folder = $2`,
		accountID, upstreamFolder)
	c, err := scanIMAPImportFolderCursorPG(row)
	if err == store.ErrNotFound {
		return store.IMAPImportFolderCursor{}, false, nil
	}
	if err != nil {
		return store.IMAPImportFolderCursor{}, false, err
	}
	return c, true, nil
}

func scanIMAPImportFolderCursorPG(row pgx.Row) (store.IMAPImportFolderCursor, error) {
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
	return m.runTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO imapimport_folder_cursor
			  (account_id, upstream_folder, uidvalidity, uidnext,
			   low_water_uid, high_water_uid, highest_modseq)
			VALUES ($1,$2,$3,$4,$5,$6,$7)
			ON CONFLICT (account_id, upstream_folder) DO UPDATE SET
			  uidvalidity    = EXCLUDED.uidvalidity,
			  uidnext        = EXCLUDED.uidnext,
			  low_water_uid  = EXCLUDED.low_water_uid,
			  high_water_uid = EXCLUDED.high_water_uid,
			  highest_modseq = EXCLUDED.highest_modseq`,
			cursor.AccountID, cursor.UpstreamFolder,
			int64(cursor.UIDValidity), int64(cursor.UIDNext),
			int64(cursor.LowWaterUID), int64(cursor.HighWaterUID),
			int64(cursor.HighestModSeq),
		)
		return mapErr(err)
	})
}

func (m *metadata) DeleteIMAPImportFolderCursor(ctx context.Context, accountID, upstreamFolder string) error {
	return m.runTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`DELETE FROM imapimport_folder_cursor
			  WHERE account_id = $1 AND upstream_folder = $2`,
			accountID, upstreamFolder)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

// -- message state --------------------------------------------------------

func (m *metadata) GetIMAPImportMessageState(ctx context.Context, accountID, upstreamFolder string, upstreamUID uint32) (store.IMAPImportMessageState, bool, error) {
	row := m.s.pool.QueryRow(ctx,
		`SELECT `+imapImportMessageStateSelectColsPG+`
		   FROM imapimport_message_state
		  WHERE account_id = $1 AND upstream_folder = $2 AND upstream_uid = $3`,
		accountID, upstreamFolder, int64(upstreamUID))
	s, err := scanIMAPImportMessageStatePG(row)
	if err == store.ErrNotFound {
		return store.IMAPImportMessageState{}, false, nil
	}
	if err != nil {
		return store.IMAPImportMessageState{}, false, err
	}
	return s, true, nil
}

func (m *metadata) GetIMAPImportMessageStateByMessage(ctx context.Context, accountID string, heroldMessageID store.MessageID) (store.IMAPImportMessageState, bool, error) {
	row := m.s.pool.QueryRow(ctx,
		`SELECT `+imapImportMessageStateSelectColsPG+`
		   FROM imapimport_message_state
		  WHERE account_id = $1 AND herold_message_id = $2`,
		accountID, int64(heroldMessageID))
	s, err := scanIMAPImportMessageStatePG(row)
	if err == store.ErrNotFound {
		return store.IMAPImportMessageState{}, false, nil
	}
	if err != nil {
		return store.IMAPImportMessageState{}, false, err
	}
	return s, true, nil
}

func scanIMAPImportMessageStatePG(row pgx.Row) (store.IMAPImportMessageState, error) {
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
	return m.runTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO imapimport_message_state
			  (account_id, upstream_folder, upstream_uid,
			   herold_message_id, herold_mailbox_id, last_synced_flags,
			   mapped_mailbox_id, upstream_message_id, upstream_size)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
			ON CONFLICT (account_id, upstream_folder, upstream_uid) DO UPDATE SET
			  herold_message_id = EXCLUDED.herold_message_id,
			  herold_mailbox_id = EXCLUDED.herold_mailbox_id,
			  last_synced_flags = EXCLUDED.last_synced_flags,
			  mapped_mailbox_id = EXCLUDED.mapped_mailbox_id,
			  upstream_message_id = EXCLUDED.upstream_message_id,
			  upstream_size = EXCLUDED.upstream_size`,
			state.AccountID, state.UpstreamFolder, int64(state.UpstreamUID),
			int64(state.HeroldMessageID), int64(state.HeroldMailboxID),
			int32(state.LastSyncedFlags), int64(state.MappedMailboxID),
			state.UpstreamMessageID, state.UpstreamSize,
		)
		return mapErr(err)
	})
}

func (m *metadata) EnsureIMAPImportMessageState(ctx context.Context, state store.IMAPImportMessageState) error {
	return m.runTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO imapimport_message_state
			  (account_id, upstream_folder, upstream_uid, herold_message_id, herold_mailbox_id, last_synced_flags, mapped_mailbox_id, upstream_message_id, upstream_size)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
			ON CONFLICT(account_id, upstream_folder, upstream_uid) DO UPDATE SET
			  herold_message_id = EXCLUDED.herold_message_id,
			  herold_mailbox_id = EXCLUDED.herold_mailbox_id,
			  last_synced_flags = EXCLUDED.last_synced_flags,
			  mapped_mailbox_id = EXCLUDED.mapped_mailbox_id,
			  upstream_message_id = EXCLUDED.upstream_message_id,
			  upstream_size = EXCLUDED.upstream_size
			WHERE imapimport_message_state.herold_message_id <> EXCLUDED.herold_message_id`,
			state.AccountID, state.UpstreamFolder, int64(state.UpstreamUID),
			int64(state.HeroldMessageID), int64(state.HeroldMailboxID),
			int32(state.LastSyncedFlags), int64(state.MappedMailboxID),
			state.UpstreamMessageID, state.UpstreamSize,
		)
		return mapErr(err)
	})
}

func (m *metadata) ListIMAPImportMessageStatesByFolder(ctx context.Context, accountID, upstreamFolder string) ([]store.IMAPImportMessageState, error) {
	rows, err := m.s.pool.Query(ctx,
		`SELECT `+imapImportMessageStateSelectColsPG+`
		   FROM imapimport_message_state WHERE account_id = $1 AND upstream_folder = $2`,
		accountID, upstreamFolder)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	return collectIMAPImportMessageStateRowsPG(rows)
}

func (m *metadata) SetIMAPImportMessageStateIdentity(ctx context.Context, accountID, upstreamFolder string, upstreamUID uint32, heroldMessageID store.MessageID, upstreamMessageID string, upstreamSize int64) (bool, error) {
	var applied bool
	err := m.runTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE imapimport_message_state
			    SET upstream_message_id = $1, upstream_size = $2
			  WHERE account_id = $3 AND upstream_folder = $4 AND upstream_uid = $5
			    AND herold_message_id = $6
			    AND upstream_message_id = '' AND upstream_size = 0`,
			upstreamMessageID, upstreamSize,
			accountID, upstreamFolder, int64(upstreamUID), int64(heroldMessageID))
		if err != nil {
			return mapErr(err)
		}
		applied = tag.RowsAffected() > 0
		return nil
	})
	return applied, err
}

func (m *metadata) SetIMAPImportMessageStateFlags(ctx context.Context, accountID, upstreamFolder string, upstreamUID uint32, heroldMessageID store.MessageID, flags store.IMAPImportSyncedFlags) (bool, error) {
	var applied bool
	err := m.runTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE imapimport_message_state
			    SET last_synced_flags = $1
			  WHERE account_id = $2 AND upstream_folder = $3 AND upstream_uid = $4
			    AND herold_message_id = $5`,
			int32(flags), accountID, upstreamFolder, int64(upstreamUID), int64(heroldMessageID))
		if err != nil {
			return mapErr(err)
		}
		applied = tag.RowsAffected() > 0
		return nil
	})
	return applied, err
}

func (m *metadata) MoveIMAPImportMessageStatePlacement(ctx context.Context, accountID, upstreamFolder string, upstreamUID uint32, heroldMessageID store.MessageID, fromMailboxID, toMailboxID, mappedIfUnset store.MailboxID, addFlags store.IMAPImportSyncedFlags) (bool, error) {
	var applied bool
	err := m.runTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE imapimport_message_state
			    SET herold_mailbox_id = $1,
			        mapped_mailbox_id = CASE WHEN mapped_mailbox_id = 0 THEN $2 ELSE mapped_mailbox_id END,
			        last_synced_flags = last_synced_flags | $3
			  WHERE account_id = $4 AND upstream_folder = $5 AND upstream_uid = $6
			    AND herold_message_id = $7 AND herold_mailbox_id = $8`,
			int64(toMailboxID), int64(mappedIfUnset), int32(addFlags),
			accountID, upstreamFolder, int64(upstreamUID), int64(heroldMessageID), int64(fromMailboxID))
		if err != nil {
			return mapErr(err)
		}
		applied = tag.RowsAffected() > 0
		return nil
	})
	return applied, err
}

func (m *metadata) DeleteIMAPImportMessageState(ctx context.Context, accountID, upstreamFolder string, upstreamUID uint32) error {
	return m.runTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`DELETE FROM imapimport_message_state
			  WHERE account_id = $1 AND upstream_folder = $2 AND upstream_uid = $3`,
			accountID, upstreamFolder, int64(upstreamUID))
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

// forgetDisabledIMAPRefusalTx clears the refusal of an import that state
// disables.
func forgetDisabledIMAPRefusalTx(ctx context.Context, tx pgx.Tx, id string, state store.IMAPImportAccountState, now time.Time) error {
	if state != store.IMAPImportAccountStateDisabled {
		return nil
	}
	return forgetExternalRefusedTx(ctx, tx,
		store.ExternalAccountRef{Kind: store.ExternalAccountIMAP, ID: id}, now)
}
