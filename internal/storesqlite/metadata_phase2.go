package storesqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/aclcodec"
	"github.com/hanshuebner/herold/internal/store"
)

// This file implements the Phase 2 store.Metadata methods (queue,
// DKIM keys, ACME, webhooks, DMARC, mailbox ACL, JMAP states,
// TLS-RPT) against the SQLite backend. The Phase 1 methods live in
// metadata.go alongside the original implementation; the split keeps
// diff review readable. Helpers shared with metadata.go (mapErr,
// runTx, usMicros, fromMicros) come from the same package.

// -- queue ------------------------------------------------------------

// scanQueueItem reads a row produced by a queue SELECT into a
// QueueItem. The scan order MUST match the column order used by the
// callers that build the SELECT.
func scanQueueItem(row rowLike) (store.QueueItem, error) {
	var (
		id, principalID                       sql.NullInt64
		state                                 int64
		attempts                              int64
		lastAttemptUs, nextAttemptUs          int64
		dsnFlags, dsnRet                      int64
		createdUs                             int64
		mailFrom, rcptTo, envID, bodyHash     string
		headersHash, lastErr, dsnEnvID, orcpt string
		idemp                                 sql.NullString
		headerOverlay                         string
		messageID                             string
		authLocal                             int64
		interactive                           int64
	)
	err := row.Scan(&id, &principalID, &mailFrom, &rcptTo, &envID,
		&bodyHash, &headersHash, &state, &attempts, &lastAttemptUs,
		&nextAttemptUs, &lastErr, &dsnFlags, &dsnRet, &dsnEnvID, &orcpt,
		&idemp, &createdUs, &headerOverlay, &messageID, &authLocal, &interactive)
	if err != nil {
		return store.QueueItem{}, mapErr(err)
	}
	q := store.QueueItem{
		ID:              store.QueueItemID(id.Int64),
		MailFrom:        mailFrom,
		RcptTo:          rcptTo,
		EnvelopeID:      store.EnvelopeID(envID),
		BodyBlobHash:    bodyHash,
		HeadersBlobHash: headersHash,
		State:           store.QueueState(state),
		Attempts:        int32(attempts),
		LastAttemptAt:   fromMicros(lastAttemptUs),
		NextAttemptAt:   fromMicros(nextAttemptUs),
		LastError:       lastErr,
		DSNNotify:       store.DSNNotifyFlags(dsnFlags),
		DSNRet:          store.DSNRet(dsnRet),
		DSNEnvID:        dsnEnvID,
		DSNOrcpt:        orcpt,
		CreatedAt:       fromMicros(createdUs),
		HeaderOverlay:   headerOverlay,
		MessageID:       messageID,

		AuthenticatedLocal:    authLocal != 0,
		InteractiveSubmission: interactive != 0,
	}
	if principalID.Valid {
		q.PrincipalID = store.PrincipalID(principalID.Int64)
	}
	if idemp.Valid {
		q.IdempotencyKey = idemp.String
	}
	return q, nil
}

const queueSelectColumns = `
	id, principal_id, mail_from, rcpt_to, envelope_id,
	body_blob_hash, headers_blob_hash, state, attempts, last_attempt_at_us,
	next_attempt_at_us, last_error, dsn_notify_flags, dsn_ret, dsn_envid,
	dsn_orcpt, idempotency_key, created_at_us, header_overlay, message_id, authenticated_local, interactive_submission`

func (m *metadata) EnqueueMessage(ctx context.Context, item store.QueueItem) (store.QueueItemID, error) {
	now := m.s.clock.Now().UTC()
	if item.CreatedAt.IsZero() {
		item.CreatedAt = now
	}
	if item.NextAttemptAt.IsZero() {
		item.NextAttemptAt = now
	}
	if item.State == store.QueueStateUnknown {
		item.State = store.QueueStateQueued
	}
	var id int64
	var pid any
	if item.PrincipalID != 0 {
		pid = int64(item.PrincipalID)
	}
	var idemp any
	if item.IdempotencyKey != "" {
		idemp = item.IdempotencyKey
	}
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		// Idempotency dedupe: when a row with the same key exists,
		// surface ErrConflict carrying the existing id.
		if item.IdempotencyKey != "" {
			var prior int64
			err := tx.QueryRowContext(ctx,
				`SELECT id FROM queue WHERE idempotency_key = ?`,
				item.IdempotencyKey).Scan(&prior)
			if err == nil {
				id = prior
				return fmt.Errorf("queue idempotency key %q: %w", item.IdempotencyKey, store.ErrConflict)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return mapErr(err)
			}
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO queue (principal_id, mail_from, rcpt_to, envelope_id,
			  body_blob_hash, headers_blob_hash, state, attempts, last_attempt_at_us,
			  next_attempt_at_us, last_error, dsn_notify_flags, dsn_ret, dsn_envid,
			  dsn_orcpt, idempotency_key, created_at_us, header_overlay, message_id, authenticated_local, interactive_submission)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			pid, store.NormalizeEnvelopeAddress(item.MailFrom), store.NormalizeEnvelopeAddress(item.RcptTo),
			string(item.EnvelopeID), item.BodyBlobHash, item.HeadersBlobHash,
			int64(item.State), int64(item.Attempts), usMicros(item.LastAttemptAt),
			usMicros(item.NextAttemptAt), item.LastError,
			int64(item.DSNNotify), int64(item.DSNRet), item.DSNEnvID, item.DSNOrcpt,
			idemp, usMicros(item.CreatedAt), item.HeaderOverlay, item.MessageID,
			boolToInt64(item.AuthenticatedLocal), boolToInt64(item.InteractiveSubmission))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("storesqlite: last insert id: %w", err)
		}
		id = n
		// Increment body blob refcount.
		if item.BodyBlobHash != "" {
			if err := incRef(ctx, tx, item.BodyBlobHash, 0, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		// Idempotency-conflict path: id is already populated.
		if errors.Is(err, store.ErrConflict) && item.IdempotencyKey != "" {
			return store.QueueItemID(id), err
		}
		return 0, err
	}
	return store.QueueItemID(id), nil
}

func (m *metadata) ClaimDueQueueItems(ctx context.Context, now time.Time, max int) ([]store.QueueItem, error) {
	if max <= 0 {
		max = 100
	}
	var out []store.QueueItem
	nowUs := usMicros(now)
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT `+queueSelectColumns+`
			  FROM queue
			 WHERE state IN (?, ?) AND next_attempt_at_us <= ?
			 ORDER BY next_attempt_at_us ASC, id ASC
			 LIMIT ?`,
			int64(store.QueueStateQueued), int64(store.QueueStateDeferred), nowUs, max)
		if err != nil {
			return mapErr(err)
		}
		defer rows.Close()
		for rows.Next() {
			q, err := scanQueueItem(rows)
			if err != nil {
				return err
			}
			out = append(out, q)
		}
		if err := rows.Err(); err != nil {
			return mapErr(err)
		}
		// Transition each claimed row to inflight in the same tx.
		for i := range out {
			if _, err := tx.ExecContext(ctx, `
				UPDATE queue SET state = ?, last_attempt_at_us = ?
				 WHERE id = ?`,
				int64(store.QueueStateInflight), nowUs, int64(out[i].ID)); err != nil {
				return mapErr(err)
			}
			out[i].State = store.QueueStateInflight
			out[i].LastAttemptAt = now
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (m *metadata) CompleteQueueItem(ctx context.Context, id store.QueueItemID, success bool, errMsg string) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var bodyHash string
		err := tx.QueryRowContext(ctx,
			`SELECT body_blob_hash FROM queue WHERE id = ?`, int64(id)).Scan(&bodyHash)
		if err != nil {
			return mapErr(err)
		}
		newState := store.QueueStateDone
		if !success {
			newState = store.QueueStateFailed
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE queue SET state = ?, last_error = ?, last_attempt_at_us = ?,
			                attempts = attempts + 1
			 WHERE id = ?`,
			int64(newState), errMsg, usMicros(now), int64(id))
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
		if bodyHash != "" {
			if err := decRef(ctx, tx, bodyHash, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func (m *metadata) RescheduleQueueItem(ctx context.Context, id store.QueueItemID, nextAttempt time.Time, errMsg string) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE queue
			   SET state = ?, attempts = attempts + 1,
			       next_attempt_at_us = ?, last_error = ?
			 WHERE id = ?`,
			int64(store.QueueStateDeferred), usMicros(nextAttempt),
			errMsg, int64(id))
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

func (m *metadata) HoldQueueItem(ctx context.Context, id store.QueueItemID) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE queue SET state = ? WHERE id = ?`,
			int64(store.QueueStateHeld), int64(id))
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

func (m *metadata) ReleaseQueueItem(ctx context.Context, id store.QueueItemID) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE queue SET state = ?, next_attempt_at_us = ? WHERE id = ?`,
			int64(store.QueueStateQueued), usMicros(now), int64(id))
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

func (m *metadata) DeleteQueueItem(ctx context.Context, id store.QueueItemID) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var bodyHash string
		err := tx.QueryRowContext(ctx,
			`SELECT body_blob_hash FROM queue WHERE id = ?`, int64(id)).Scan(&bodyHash)
		if err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM queue WHERE id = ?`, int64(id)); err != nil {
			return mapErr(err)
		}
		if bodyHash != "" {
			if err := decRef(ctx, tx, bodyHash, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func (m *metadata) GetQueueItem(ctx context.Context, id store.QueueItemID) (store.QueueItem, error) {
	row := m.s.db.QueryRowContext(ctx,
		`SELECT `+queueSelectColumns+` FROM queue WHERE id = ?`, int64(id))
	return scanQueueItem(row)
}

func (m *metadata) ListQueueItems(ctx context.Context, filter store.QueueFilter) ([]store.QueueItem, error) {
	// Fail closed: non-nil empty SenderDomains means no access (REQ-ADM-307).
	if filter.SenderDomains != nil && len(filter.SenderDomains) == 0 {
		return nil, nil
	}

	limit := filter.Limit
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	var where []string
	var args []any
	if filter.AfterID != 0 {
		// The cursor walks in the direction ORDER BY does: Newest pages
		// toward older rows (id < cursor) since the first page already
		// returned the newest; the default FIFO order pages toward newer
		// rows (id > cursor), as the scheduler poll and Cancel require.
		if filter.Newest {
			where = append(where, "id < ?")
		} else {
			where = append(where, "id > ?")
		}
		args = append(args, int64(filter.AfterID))
	}
	if filter.State != store.QueueStateUnknown {
		where = append(where, "state = ?")
		args = append(args, int64(filter.State))
	}
	if filter.PrincipalID != 0 {
		where = append(where, "principal_id = ?")
		args = append(args, int64(filter.PrincipalID))
	}
	if filter.EnvelopeID != "" {
		where = append(where, "envelope_id = ?")
		args = append(args, string(filter.EnvelopeID))
	}
	if filter.RecipientDomain != "" {
		where = append(where, "instr(rcpt_to, ?) = (length(rcpt_to) - length(?) + 1)")
		dom := "@" + strings.ToLower(filter.RecipientDomain)
		args = append(args, dom, dom)
	}
	if len(filter.SenderDomains) > 0 {
		placeholders := make([]string, len(filter.SenderDomains))
		for i, d := range filter.SenderDomains {
			placeholders[i] = "?"
			args = append(args, strings.ToLower(d))
		}
		where = append(where,
			"lower(substr(mail_from, instr(mail_from, '@') + 1)) IN ("+
				strings.Join(placeholders, ",")+")")
	}
	if filter.MailFromContains != "" {
		where = append(where, "lower(mail_from) LIKE lower('%'||?||'%')")
		args = append(args, filter.MailFromContains)
	}
	if filter.RcptToContains != "" {
		where = append(where, "lower(rcpt_to) LIKE lower('%'||?||'%')")
		args = append(args, filter.RcptToContains)
	}
	if len(filter.MessageIDs) > 0 {
		placeholders := make([]string, len(filter.MessageIDs))
		for i, id := range filter.MessageIDs {
			placeholders[i] = "lower(?)"
			args = append(args, id)
		}
		where = append(where,
			"lower(message_id) IN ("+strings.Join(placeholders, ",")+")")
	}
	if len(filter.EnvelopeIDs) > 0 {
		ids := make([]string, len(filter.EnvelopeIDs))
		for i, id := range filter.EnvelopeIDs {
			args = append(args, string(id))
			ids[i] = "?"
		}
		where = append(where, "envelope_id IN ("+strings.Join(ids, ",")+")")
	}
	if filter.ExcludeSubmitted {
		where = append(where, "NOT EXISTS (SELECT 1 FROM jmap_email_submissions s WHERE s.envelope_id = queue.envelope_id)")
	}
	if !filter.CreatedFrom.IsZero() {
		args = append(args, usMicros(filter.CreatedFrom))
		where = append(where, "created_at_us >= ?")
	}
	if !filter.CreatedBefore.IsZero() {
		args = append(args, usMicros(filter.CreatedBefore))
		where = append(where, "created_at_us < ?")
	}
	if filter.CursorID != 0 {
		where = append(where, "(created_at_us, id) < (?, ?)")
		args = append(args, usMicros(filter.CursorCreated), int64(filter.CursorID))
	}
	q := `SELECT ` + queueSelectColumns + ` FROM queue`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	if filter.ByCreated {
		q += " ORDER BY created_at_us DESC, id DESC LIMIT ?"
	} else if filter.Newest {
		q += " ORDER BY id DESC LIMIT ?"
	} else {
		q += " ORDER BY id ASC LIMIT ?"
	}
	args = append(args, limit)
	rows, err := m.s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.QueueItem
	for rows.Next() {
		q, err := scanQueueItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (m *metadata) CountQueueByState(ctx context.Context) (map[store.QueueState]int, error) {
	rows, err := m.s.db.QueryContext(ctx,
		`SELECT state, COUNT(*) FROM queue GROUP BY state`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := make(map[store.QueueState]int)
	for rows.Next() {
		var state, n int64
		if err := rows.Scan(&state, &n); err != nil {
			return nil, mapErr(err)
		}
		out[store.QueueState(state)] = int(n)
	}
	return out, rows.Err()
}

func (m *metadata) EarliestNextAttempt(ctx context.Context) (time.Time, bool, error) {
	var us sql.NullInt64
	err := m.s.db.QueryRowContext(ctx, `
		SELECT MIN(next_attempt_at_us)
		  FROM queue
		 WHERE state IN (?, ?)`,
		int64(store.QueueStateQueued), int64(store.QueueStateDeferred)).Scan(&us)
	if err != nil {
		return time.Time{}, false, mapErr(err)
	}
	if !us.Valid {
		return time.Time{}, false, nil
	}
	return fromMicros(us.Int64), true, nil
}

// -- DKIM keys --------------------------------------------------------

func (m *metadata) UpsertDKIMKey(ctx context.Context, key store.DKIMKey) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO dkim_keys (domain, selector, algorithm, private_key_pem,
			  public_key_b64, status, created_at_us, rotated_at_us)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(domain, selector) DO UPDATE SET
			  algorithm = excluded.algorithm,
			  private_key_pem = excluded.private_key_pem,
			  public_key_b64 = excluded.public_key_b64,
			  status = excluded.status,
			  rotated_at_us = ?`,
			strings.ToLower(key.Domain), key.Selector, int64(key.Algorithm),
			key.PrivateKeyPEM, key.PublicKeyB64, int64(key.Status),
			usMicros(now), usMicros(now), usMicros(now))
		return mapErr(err)
	})
}

func scanDKIMKey(row rowLike) (store.DKIMKey, error) {
	var (
		id                   int64
		domain, selector     string
		algorithm, status    int64
		privPEM, pubB64      string
		createdUs, rotatedUs int64
	)
	err := row.Scan(&id, &domain, &selector, &algorithm, &privPEM, &pubB64,
		&status, &createdUs, &rotatedUs)
	if err != nil {
		return store.DKIMKey{}, mapErr(err)
	}
	return store.DKIMKey{
		ID:            store.DKIMKeyID(id),
		Domain:        domain,
		Selector:      selector,
		Algorithm:     store.DKIMAlgorithm(algorithm),
		PrivateKeyPEM: privPEM,
		PublicKeyB64:  pubB64,
		Status:        store.DKIMKeyStatus(status),
		CreatedAt:     fromMicros(createdUs),
		RotatedAt:     fromMicros(rotatedUs),
	}, nil
}

func (m *metadata) GetActiveDKIMKey(ctx context.Context, domain string) (store.DKIMKey, error) {
	row := m.s.db.QueryRowContext(ctx, `
		SELECT id, domain, selector, algorithm, private_key_pem, public_key_b64,
		       status, created_at_us, rotated_at_us
		  FROM dkim_keys
		 WHERE domain = ? AND status = ?
		 ORDER BY id DESC LIMIT 1`,
		strings.ToLower(domain), int64(store.DKIMKeyStatusActive))
	return scanDKIMKey(row)
}

func (m *metadata) ListDKIMKeys(ctx context.Context, domain string) ([]store.DKIMKey, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT id, domain, selector, algorithm, private_key_pem, public_key_b64,
		       status, created_at_us, rotated_at_us
		  FROM dkim_keys WHERE domain = ? ORDER BY selector`,
		strings.ToLower(domain))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.DKIMKey
	for rows.Next() {
		k, err := scanDKIMKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (m *metadata) RotateDKIMKey(ctx context.Context, domain, oldSelector string, newKey store.DKIMKey) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		// Retire the old key.
		res, err := tx.ExecContext(ctx, `
			UPDATE dkim_keys
			   SET status = ?, rotated_at_us = ?
			 WHERE domain = ? AND selector = ?`,
			int64(store.DKIMKeyStatusRetiring), usMicros(now),
			strings.ToLower(domain), oldSelector)
		if err != nil {
			return mapErr(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("dkim retire %q/%q: %w", domain, oldSelector, store.ErrNotFound)
		}
		// Insert the new key as active.
		_, err = tx.ExecContext(ctx, `
			INSERT INTO dkim_keys (domain, selector, algorithm, private_key_pem,
			  public_key_b64, status, created_at_us, rotated_at_us)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(domain, selector) DO UPDATE SET
			  algorithm = excluded.algorithm,
			  private_key_pem = excluded.private_key_pem,
			  public_key_b64 = excluded.public_key_b64,
			  status = excluded.status,
			  rotated_at_us = ?`,
			strings.ToLower(newKey.Domain), newKey.Selector, int64(newKey.Algorithm),
			newKey.PrivateKeyPEM, newKey.PublicKeyB64,
			int64(store.DKIMKeyStatusActive), usMicros(now), usMicros(now), usMicros(now))
		return mapErr(err)
	})
}

// -- ACME -------------------------------------------------------------

func (m *metadata) UpsertACMEAccount(ctx context.Context, acc store.ACMEAccount) (store.ACMEAccount, error) {
	now := m.s.clock.Now().UTC()
	if acc.CreatedAt.IsZero() {
		acc.CreatedAt = now
	}
	var id int64
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		// First check whether the row exists.
		err := tx.QueryRowContext(ctx, `
			SELECT id FROM acme_accounts WHERE directory_url = ? AND contact_email = ?`,
			acc.DirectoryURL, strings.ToLower(acc.ContactEmail)).Scan(&id)
		if err == nil {
			_, err = tx.ExecContext(ctx, `
				UPDATE acme_accounts
				   SET account_key_pem = ?, kid = ?
				 WHERE id = ?`, acc.AccountKeyPEM, acc.KID, id)
			return mapErr(err)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return mapErr(err)
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO acme_accounts (directory_url, contact_email,
			  account_key_pem, kid, created_at_us)
			VALUES (?, ?, ?, ?, ?)`,
			acc.DirectoryURL, strings.ToLower(acc.ContactEmail),
			acc.AccountKeyPEM, acc.KID, usMicros(acc.CreatedAt))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("storesqlite: last insert id: %w", err)
		}
		id = n
		return nil
	})
	if err != nil {
		return store.ACMEAccount{}, err
	}
	acc.ID = store.ACMEAccountID(id)
	acc.ContactEmail = strings.ToLower(acc.ContactEmail)
	return acc, nil
}

func scanACMEAccount(row rowLike) (store.ACMEAccount, error) {
	var (
		id                         int64
		directoryURL, contactEmail string
		accountKeyPEM, kid         string
		createdUs                  int64
	)
	err := row.Scan(&id, &directoryURL, &contactEmail, &accountKeyPEM, &kid, &createdUs)
	if err != nil {
		return store.ACMEAccount{}, mapErr(err)
	}
	return store.ACMEAccount{
		ID:            store.ACMEAccountID(id),
		DirectoryURL:  directoryURL,
		ContactEmail:  contactEmail,
		AccountKeyPEM: accountKeyPEM,
		KID:           kid,
		CreatedAt:     fromMicros(createdUs),
	}, nil
}

func (m *metadata) GetACMEAccount(ctx context.Context, directoryURL, contactEmail string) (store.ACMEAccount, error) {
	row := m.s.db.QueryRowContext(ctx, `
		SELECT id, directory_url, contact_email, account_key_pem, kid, created_at_us
		  FROM acme_accounts
		 WHERE directory_url = ? AND contact_email = ?`,
		directoryURL, strings.ToLower(contactEmail))
	return scanACMEAccount(row)
}

func (m *metadata) ListACMEAccounts(ctx context.Context) ([]store.ACMEAccount, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT id, directory_url, contact_email, account_key_pem, kid, created_at_us
		  FROM acme_accounts ORDER BY id ASC`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.ACMEAccount
	for rows.Next() {
		a, err := scanACMEAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (m *metadata) InsertACMEOrder(ctx context.Context, order store.ACMEOrder) (store.ACMEOrder, error) {
	now := m.s.clock.Now().UTC()
	if order.UpdatedAt.IsZero() {
		order.UpdatedAt = now
	}
	hostnamesJSON, err := json.Marshal(order.Hostnames)
	if err != nil {
		return store.ACMEOrder{}, fmt.Errorf("storesqlite: encode acme hostnames: %w", err)
	}
	var id int64
	err = m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO acme_orders (account_id, hostnames_json, status, order_url,
			  finalize_url, certificate_url, challenge_type, updated_at_us, error)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			int64(order.AccountID), string(hostnamesJSON), int64(order.Status),
			order.OrderURL, order.FinalizeURL, order.CertificateURL,
			int64(order.ChallengeType), usMicros(order.UpdatedAt), order.Error)
		if err != nil {
			return mapErr(err)
		}
		n, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("storesqlite: last insert id: %w", err)
		}
		id = n
		return nil
	})
	if err != nil {
		return store.ACMEOrder{}, err
	}
	order.ID = store.ACMEOrderID(id)
	return order, nil
}

func (m *metadata) UpdateACMEOrder(ctx context.Context, order store.ACMEOrder) error {
	now := m.s.clock.Now().UTC()
	hostnamesJSON, err := json.Marshal(order.Hostnames)
	if err != nil {
		return fmt.Errorf("storesqlite: encode acme hostnames: %w", err)
	}
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE acme_orders
			   SET hostnames_json = ?, status = ?, order_url = ?, finalize_url = ?,
			       certificate_url = ?, challenge_type = ?, updated_at_us = ?, error = ?
			 WHERE id = ?`,
			string(hostnamesJSON), int64(order.Status), order.OrderURL,
			order.FinalizeURL, order.CertificateURL, int64(order.ChallengeType),
			usMicros(now), order.Error, int64(order.ID))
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

func scanACMEOrder(row rowLike) (store.ACMEOrder, error) {
	var (
		id, accountID                          int64
		hostnamesJSON                          string
		status, challengeType                  int64
		orderURL, finalizeURL, certURL, errStr string
		updatedUs                              int64
	)
	err := row.Scan(&id, &accountID, &hostnamesJSON, &status, &orderURL,
		&finalizeURL, &certURL, &challengeType, &updatedUs, &errStr)
	if err != nil {
		return store.ACMEOrder{}, mapErr(err)
	}
	var hostnames []string
	if hostnamesJSON != "" {
		if err := json.Unmarshal([]byte(hostnamesJSON), &hostnames); err != nil {
			return store.ACMEOrder{}, fmt.Errorf("storesqlite: decode hostnames: %w", err)
		}
	}
	return store.ACMEOrder{
		ID:             store.ACMEOrderID(id),
		AccountID:      store.ACMEAccountID(accountID),
		Hostnames:      hostnames,
		Status:         store.ACMEOrderStatus(status),
		OrderURL:       orderURL,
		FinalizeURL:    finalizeURL,
		CertificateURL: certURL,
		ChallengeType:  store.ChallengeType(challengeType),
		UpdatedAt:      fromMicros(updatedUs),
		Error:          errStr,
	}, nil
}

func (m *metadata) GetACMEOrder(ctx context.Context, id store.ACMEOrderID) (store.ACMEOrder, error) {
	row := m.s.db.QueryRowContext(ctx, `
		SELECT id, account_id, hostnames_json, status, order_url, finalize_url,
		       certificate_url, challenge_type, updated_at_us, error
		  FROM acme_orders WHERE id = ?`, int64(id))
	return scanACMEOrder(row)
}

func (m *metadata) ListACMEOrdersByStatus(ctx context.Context, status store.ACMEOrderStatus) ([]store.ACMEOrder, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT id, account_id, hostnames_json, status, order_url, finalize_url,
		       certificate_url, challenge_type, updated_at_us, error
		  FROM acme_orders WHERE status = ? ORDER BY updated_at_us ASC, id ASC`,
		int64(status))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.ACMEOrder
	for rows.Next() {
		o, err := scanACMEOrder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (m *metadata) UpsertACMECert(ctx context.Context, cert store.ACMECert) error {
	var orderID any
	if cert.OrderID != 0 {
		orderID = int64(cert.OrderID)
	}
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO acme_certs (hostname, chain_pem, private_key_pem,
			  not_before_us, not_after_us, issuer, order_id)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(hostname) DO UPDATE SET
			  chain_pem = excluded.chain_pem,
			  private_key_pem = excluded.private_key_pem,
			  not_before_us = excluded.not_before_us,
			  not_after_us = excluded.not_after_us,
			  issuer = excluded.issuer,
			  order_id = excluded.order_id`,
			strings.ToLower(cert.Hostname), cert.ChainPEM, cert.PrivateKeyPEM,
			usMicros(cert.NotBefore), usMicros(cert.NotAfter), cert.Issuer, orderID)
		return mapErr(err)
	})
}

func scanACMECert(row rowLike) (store.ACMECert, error) {
	var (
		hostname, chain, key, issuer string
		notBeforeUs, notAfterUs      int64
		orderID                      sql.NullInt64
	)
	err := row.Scan(&hostname, &chain, &key, &notBeforeUs, &notAfterUs, &issuer, &orderID)
	if err != nil {
		return store.ACMECert{}, mapErr(err)
	}
	c := store.ACMECert{
		Hostname:      hostname,
		ChainPEM:      chain,
		PrivateKeyPEM: key,
		NotBefore:     fromMicros(notBeforeUs),
		NotAfter:      fromMicros(notAfterUs),
		Issuer:        issuer,
	}
	if orderID.Valid {
		c.OrderID = store.ACMEOrderID(orderID.Int64)
	}
	return c, nil
}

func (m *metadata) GetACMECert(ctx context.Context, hostname string) (store.ACMECert, error) {
	row := m.s.db.QueryRowContext(ctx, `
		SELECT hostname, chain_pem, private_key_pem, not_before_us, not_after_us,
		       issuer, order_id
		  FROM acme_certs WHERE hostname = ?`, strings.ToLower(hostname))
	return scanACMECert(row)
}

func (m *metadata) ListACMECertsExpiringBefore(ctx context.Context, t time.Time) ([]store.ACMECert, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT hostname, chain_pem, private_key_pem, not_before_us, not_after_us,
		       issuer, order_id
		  FROM acme_certs WHERE not_after_us < ? ORDER BY not_after_us ASC`,
		usMicros(t))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.ACMECert
	for rows.Next() {
		c, err := scanACMECert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// -- webhooks ---------------------------------------------------------

func encodeRetryPolicy(p store.RetryPolicy) (string, error) {
	if (p == store.RetryPolicy{}) {
		return "", nil
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("storesqlite: encode retry policy: %w", err)
	}
	return string(b), nil
}

func decodeRetryPolicy(s string) (store.RetryPolicy, error) {
	if s == "" {
		return store.RetryPolicy{}, nil
	}
	var p store.RetryPolicy
	if err := json.Unmarshal([]byte(s), &p); err != nil {
		return store.RetryPolicy{}, fmt.Errorf("storesqlite: decode retry policy: %w", err)
	}
	return p, nil
}

func (m *metadata) InsertWebhook(ctx context.Context, w store.Webhook) (store.Webhook, error) {
	now := m.s.clock.Now().UTC()
	w.CreatedAt = now
	w.UpdatedAt = now
	rpJSON, err := encodeRetryPolicy(w.RetryPolicy)
	if err != nil {
		return store.Webhook{}, err
	}
	var id int64
	err = m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO webhooks (owner_kind, owner_id, target_url, hmac_secret,
			  delivery_mode, retry_policy_json, active, created_at_us, updated_at_us,
			  target_kind, body_mode, extracted_text_max_bytes, text_required, created_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			int64(w.OwnerKind), w.OwnerID, w.TargetURL, w.HMACSecret,
			int64(w.DeliveryMode), rpJSON, boolToInt(w.Active),
			usMicros(now), usMicros(now),
			int64(w.TargetKind), int64(w.BodyMode), w.ExtractedTextMaxBytes,
			boolToInt(w.TextRequired), int64(w.CreatedBy))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("storesqlite: last insert id: %w", err)
		}
		id = n
		return nil
	})
	if err != nil {
		return store.Webhook{}, err
	}
	w.ID = store.WebhookID(id)
	return w, nil
}

func (m *metadata) UpdateWebhook(ctx context.Context, w store.Webhook) error {
	now := m.s.clock.Now().UTC()
	rpJSON, err := encodeRetryPolicy(w.RetryPolicy)
	if err != nil {
		return err
	}
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE webhooks
			   SET owner_kind = ?, owner_id = ?, target_url = ?, hmac_secret = ?,
			       delivery_mode = ?, retry_policy_json = ?, active = ?, updated_at_us = ?,
			       target_kind = ?, body_mode = ?, extracted_text_max_bytes = ?,
			       text_required = ?, created_by = ?
			 WHERE id = ?`,
			int64(w.OwnerKind), w.OwnerID, w.TargetURL, w.HMACSecret,
			int64(w.DeliveryMode), rpJSON, boolToInt(w.Active),
			usMicros(now),
			int64(w.TargetKind), int64(w.BodyMode), w.ExtractedTextMaxBytes,
			boolToInt(w.TextRequired), int64(w.CreatedBy),
			int64(w.ID))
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

func (m *metadata) DeleteWebhook(ctx context.Context, id store.WebhookID) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`DELETE FROM webhooks WHERE id = ?`, int64(id))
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

func scanWebhook(row rowLike) (store.Webhook, error) {
	var (
		id                              int64
		ownerKind, deliveryMode, active int64
		ownerID, targetURL, rpJSON      string
		hmac                            []byte
		createdUs, updatedUs            int64
		targetKind, bodyMode, txtMax    int64
		textRequired, createdBy         int64
	)
	err := row.Scan(&id, &ownerKind, &ownerID, &targetURL, &hmac,
		&deliveryMode, &rpJSON, &active, &createdUs, &updatedUs,
		&targetKind, &bodyMode, &txtMax, &textRequired, &createdBy)
	if err != nil {
		return store.Webhook{}, mapErr(err)
	}
	rp, err := decodeRetryPolicy(rpJSON)
	if err != nil {
		return store.Webhook{}, err
	}
	return store.Webhook{
		ID:                    store.WebhookID(id),
		OwnerKind:             store.WebhookOwnerKind(ownerKind),
		OwnerID:               ownerID,
		TargetKind:            store.WebhookTargetKind(targetKind),
		TargetURL:             targetURL,
		HMACSecret:            hmac,
		DeliveryMode:          store.DeliveryMode(deliveryMode),
		BodyMode:              store.WebhookBodyMode(bodyMode),
		ExtractedTextMaxBytes: txtMax,
		TextRequired:          textRequired != 0,
		CreatedBy:             store.PrincipalID(createdBy),
		RetryPolicy:           rp,
		Active:                active != 0,
		CreatedAt:             fromMicros(createdUs),
		UpdatedAt:             fromMicros(updatedUs),
	}, nil
}

const webhookSelectColumns = `id, owner_kind, owner_id, target_url, hmac_secret, delivery_mode,
		retry_policy_json, active, created_at_us, updated_at_us,
		target_kind, body_mode, extracted_text_max_bytes, text_required, created_by`

func (m *metadata) GetWebhook(ctx context.Context, id store.WebhookID) (store.Webhook, error) {
	row := m.s.db.QueryRowContext(ctx, `
		SELECT `+webhookSelectColumns+`
		  FROM webhooks WHERE id = ?`, int64(id))
	return scanWebhook(row)
}

func (m *metadata) ListWebhooks(ctx context.Context, kind store.WebhookOwnerKind, ownerID string) ([]store.Webhook, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if kind == store.WebhookOwnerUnknown {
		rows, err = m.s.db.QueryContext(ctx, `
			SELECT `+webhookSelectColumns+`
			  FROM webhooks ORDER BY id ASC`)
	} else {
		rows, err = m.s.db.QueryContext(ctx, `
			SELECT `+webhookSelectColumns+`
			  FROM webhooks WHERE owner_kind = ? AND owner_id = ? ORDER BY id ASC`,
			int64(kind), ownerID)
	}
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Webhook
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (m *metadata) ListActiveWebhooksForDomain(ctx context.Context, domain string) ([]store.Webhook, error) {
	dom := strings.ToLower(domain)
	// Match:
	//   - domain webhooks directly (legacy owner_kind=domain or new
	//     target_kind=domain).
	//   - synthetic-target webhooks (target_kind=synthetic) whose
	//     owner_id matches the recipient domain.  These never have a
	//     legacy owner_kind=domain row, so they sit in the union path.
	//   - principal webhooks whose principal canonical_email's domain
	//     == dom.
	// Synthetic and address kinds are stored with owner_kind=domain
	// (best legacy fallback) so the dispatcher can filter further.
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT `+webhookSelectColumns+`
		  FROM webhooks w
		 WHERE w.active = 1 AND (
		   (w.owner_kind = ? AND lower(w.owner_id) = ?)
		   OR (w.target_kind = ? AND lower(w.owner_id) = ?)
		   OR (w.owner_kind = ? AND w.owner_id IN (
		     SELECT CAST(p.id AS TEXT) FROM principals p
		      WHERE substr(p.canonical_email, instr(p.canonical_email, '@') + 1) = ?))
		 )
		 ORDER BY w.id ASC`,
		int64(store.WebhookOwnerDomain), dom,
		int64(store.WebhookTargetSynthetic), dom,
		int64(store.WebhookOwnerPrincipal), dom)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Webhook
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// -- DMARC ------------------------------------------------------------

func (m *metadata) InsertDMARCReport(ctx context.Context, report store.DMARCReport, drows []store.DMARCRow) (store.DMARCReportID, error) {
	var id int64
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO dmarc_reports_raw (received_at_us, reporter_email, reporter_org,
			  report_id, domain, date_begin_us, date_end_us, xml_blob_hash, parsed_ok,
			  parse_error)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			usMicros(report.ReceivedAt), strings.ToLower(report.ReporterEmail),
			report.ReporterOrg, report.ReportID, strings.ToLower(report.Domain),
			usMicros(report.DateBegin), usMicros(report.DateEnd),
			report.XMLBlobHash, boolToInt(report.ParsedOK), report.ParseError)
		if err != nil {
			return mapErr(err)
		}
		n, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("storesqlite: last insert id: %w", err)
		}
		id = n
		for _, r := range drows {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO dmarc_rows (report_id, source_ip, count, disposition,
				  spf_aligned, dkim_aligned, spf_result, dkim_result, header_from,
				  envelope_from, envelope_to)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, r.SourceIP, r.Count, int64(r.Disposition),
				boolToInt(r.SPFAligned), boolToInt(r.DKIMAligned),
				r.SPFResult, r.DKIMResult, strings.ToLower(r.HeaderFrom),
				strings.ToLower(r.EnvelopeFrom), strings.ToLower(r.EnvelopeTo)); err != nil {
				return mapErr(err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return store.DMARCReportID(id), nil
}

func scanDMARCReport(row rowLike) (store.DMARCReport, error) {
	var (
		id                                           int64
		receivedUs, dateBeginUs, dateEndUs           int64
		reporterEmail, reporterOrg, reportID, domain string
		xmlHash, parseErr                            string
		parsedOK                                     int64
	)
	err := row.Scan(&id, &receivedUs, &reporterEmail, &reporterOrg, &reportID,
		&domain, &dateBeginUs, &dateEndUs, &xmlHash, &parsedOK, &parseErr)
	if err != nil {
		return store.DMARCReport{}, mapErr(err)
	}
	return store.DMARCReport{
		ID:            store.DMARCReportID(id),
		ReceivedAt:    fromMicros(receivedUs),
		ReporterEmail: reporterEmail,
		ReporterOrg:   reporterOrg,
		ReportID:      reportID,
		Domain:        domain,
		DateBegin:     fromMicros(dateBeginUs),
		DateEnd:       fromMicros(dateEndUs),
		XMLBlobHash:   xmlHash,
		ParsedOK:      parsedOK != 0,
		ParseError:    parseErr,
	}, nil
}

func (m *metadata) GetDMARCReport(ctx context.Context, id store.DMARCReportID) (store.DMARCReport, []store.DMARCRow, error) {
	row := m.s.db.QueryRowContext(ctx, `
		SELECT id, received_at_us, reporter_email, reporter_org, report_id, domain,
		       date_begin_us, date_end_us, xml_blob_hash, parsed_ok, parse_error
		  FROM dmarc_reports_raw WHERE id = ?`, int64(id))
	rep, err := scanDMARCReport(row)
	if err != nil {
		return store.DMARCReport{}, nil, err
	}
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT id, report_id, source_ip, count, disposition, spf_aligned,
		       dkim_aligned, spf_result, dkim_result, header_from, envelope_from,
		       envelope_to
		  FROM dmarc_rows WHERE report_id = ? ORDER BY id ASC`, int64(id))
	if err != nil {
		return rep, nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.DMARCRow
	for rows.Next() {
		var (
			rid, repID                      int64
			count                           int64
			disp                            int64
			spfAligned, dkimAligned         int64
			sourceIP, spfResult, dkimResult string
			hdrFrom, envFrom, envTo         string
		)
		if err := rows.Scan(&rid, &repID, &sourceIP, &count, &disp, &spfAligned,
			&dkimAligned, &spfResult, &dkimResult, &hdrFrom, &envFrom, &envTo); err != nil {
			return rep, nil, mapErr(err)
		}
		out = append(out, store.DMARCRow{
			ID:           store.DMARCRowID(rid),
			ReportID:     store.DMARCReportID(repID),
			SourceIP:     sourceIP,
			Count:        count,
			Disposition:  int32(disp),
			SPFAligned:   spfAligned != 0,
			DKIMAligned:  dkimAligned != 0,
			SPFResult:    spfResult,
			DKIMResult:   dkimResult,
			HeaderFrom:   hdrFrom,
			EnvelopeFrom: envFrom,
			EnvelopeTo:   envTo,
		})
	}
	return rep, out, rows.Err()
}

func (m *metadata) ListDMARCReports(ctx context.Context, filter store.DMARCReportFilter) ([]store.DMARCReport, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	var where []string
	var args []any
	if filter.AfterID != 0 {
		where = append(where, "id > ?")
		args = append(args, int64(filter.AfterID))
	}
	if filter.Domain != "" {
		where = append(where, "domain = ?")
		args = append(args, strings.ToLower(filter.Domain))
	}
	if !filter.Since.IsZero() {
		where = append(where, "date_begin_us >= ?")
		args = append(args, usMicros(filter.Since))
	}
	if !filter.Until.IsZero() {
		where = append(where, "date_begin_us < ?")
		args = append(args, usMicros(filter.Until))
	}
	q := `SELECT id, received_at_us, reporter_email, reporter_org, report_id, domain,
	             date_begin_us, date_end_us, xml_blob_hash, parsed_ok, parse_error
	        FROM dmarc_reports_raw`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY id ASC LIMIT ?"
	args = append(args, limit)
	rows, err := m.s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.DMARCReport
	for rows.Next() {
		r, err := scanDMARCReport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (m *metadata) DMARCAggregate(ctx context.Context, domain string, since, until time.Time) ([]store.DMARCAggregateRow, error) {
	q := `SELECT r.header_from, r.disposition,
		       SUM(r.count) AS total,
		       SUM(CASE WHEN r.spf_aligned = 1 THEN r.count ELSE 0 END) AS spf_pass,
		       SUM(CASE WHEN r.dkim_aligned = 1 THEN r.count ELSE 0 END) AS dkim_pass
		  FROM dmarc_rows r
		  JOIN dmarc_reports_raw rep ON rep.id = r.report_id
		 WHERE rep.domain = ?`
	args := []any{strings.ToLower(domain)}
	if !since.IsZero() {
		q += " AND rep.date_begin_us >= ?"
		args = append(args, usMicros(since))
	}
	if !until.IsZero() {
		q += " AND rep.date_begin_us < ?"
		args = append(args, usMicros(until))
	}
	q += " GROUP BY r.header_from, r.disposition ORDER BY r.header_from, r.disposition"
	rows, err := m.s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.DMARCAggregateRow
	for rows.Next() {
		var (
			hf       string
			disp     int64
			total    int64
			spfPass  int64
			dkimPass int64
		)
		if err := rows.Scan(&hf, &disp, &total, &spfPass, &dkimPass); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, store.DMARCAggregateRow{
			HeaderFrom:  hf,
			Disposition: int32(disp),
			Count:       total,
			PassedSPF:   spfPass,
			PassedDKIM:  dkimPass,
		})
	}
	return out, rows.Err()
}

// -- mailbox ACL (epic #210: grant-backed, no mailbox_acl table) -------
//
// Every mailbox ACL row is a `mailbox`-kind grant; mailboxACLSubject /
// mailboxACLPrincipal translate the RFC 4314 "anyone" pseudo-identifier
// to/from GrantSubjectAnyone (subject_id 0, unused for that kind).
//
// Provenance ownership (post-review fix): SETACL / admin-REST own exactly
// the manual rows for a grantee -- GrantProvenanceLocal and
// GrantProvenanceACLMigration (a migrated row not yet touched by an
// explicit re-set). An idp:<provider> row on the SAME (mailbox, grantee) is
// owned by authz.ReconcileIdP (epic #188) and is never read or written by
// SetMailboxACL/RemoveMailboxACL -- reconciliation re-adds it on the next
// login regardless of what an ACL write does, so silently deleting or
// overwriting it here would be non-durable and, worse, deleting it would
// look like a successful revoke while reconciliation quietly restores the
// access. SetMailboxACL collapses however many manual rows exist (at most
// one in practice, but the delete-then-insert is unconditional) into a
// single canonical local row; RemoveMailboxACL/DELETEACL likewise deletes
// only the manual rows. GetMailboxACL coalesces every row for a grantee
// (all provenances, including idp:) into one rendered entry with the OR of
// their rights, matching what authz.ResolveMailboxRights already computes
// for enforcement -- there is one effective-rights answer for a grantee,
// not one per provenance.

// mailboxACLSubject maps the RFC 4314 grantee (nil == "anyone") to the
// grants table's subject_kind/subject_id pair.
func mailboxACLSubject(principalID *store.PrincipalID) (kind string, id int64) {
	if principalID == nil {
		return string(store.GrantSubjectAnyone), 0
	}
	return string(store.GrantSubjectPrincipal), int64(*principalID)
}

// mailboxACLPrincipal is the inverse of mailboxACLSubject: nil for an
// "anyone" row, else the principal id.
func mailboxACLPrincipal(kind string, id int64) *store.PrincipalID {
	if kind == string(store.GrantSubjectAnyone) {
		return nil
	}
	pid := store.PrincipalID(id)
	return &pid
}

func (m *metadata) SetMailboxACL(ctx context.Context, mailboxID store.MailboxID, principalID *store.PrincipalID, rights store.ACLRights, grantedBy store.PrincipalID) error {
	defer m.s.epochs.BumpAccounts()
	now := m.s.clock.Now().UTC()
	subjectKind, subjectID := mailboxACLSubject(principalID)
	resourceID := strconv.FormatUint(uint64(mailboxID), 10)
	return m.runTx(ctx, func(tx *sql.Tx) error {
		// Manual-provenance rows only (see the section doc comment): an
		// idp:<provider> row for this (mailbox, grantee) is untouched.
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM grants
			 WHERE resource_kind = 'mailbox' AND resource_id = ?
			   AND subject_kind = ? AND subject_id = ?
			   AND provenance IN (?, ?)`,
			resourceID, subjectKind, subjectID,
			store.GrantProvenanceLocal, store.GrantProvenanceACLMigration); err != nil {
			return mapErr(err)
		}
		if rights == 0 {
			// Empty rights: no manual row survives, matching RFC 4314
			// §3.1.1 ("if the resulting set of rights is empty, the entry
			// is removed"). Any idp: row for this grantee is unaffected
			// and continues to confer its own rights independently.
			return nil
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO grants (subject_kind, subject_id, resource_kind, resource_id,
			                     level, provenance, granted_by, granted_at_us)
			VALUES (?, ?, 'mailbox', ?, ?, ?, ?, ?)`,
			subjectKind, subjectID, resourceID, aclcodec.Encode(rights), store.GrantProvenanceLocal,
			int64(grantedBy), usMicros(now))
		return mapErr(err)
	})
}

// GetMailboxACLManual returns the OR of only the manual-provenance (local,
// acl-migration) grant rights for principalID on mailboxID, excluding any
// idp:<provider> row. SETACL's incremental +/- form uses this as "current"
// so a delta never bakes an idp:-granted right into the durable manual row
// (see the store.Metadata doc comment).
func (m *metadata) GetMailboxACLManual(ctx context.Context, mailboxID store.MailboxID, principalID *store.PrincipalID) (store.ACLRights, error) {
	subjectKind, subjectID := mailboxACLSubject(principalID)
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT level FROM grants
		 WHERE resource_kind = 'mailbox' AND resource_id = ?
		   AND subject_kind = ? AND subject_id = ?
		   AND provenance IN (?, ?)`,
		strconv.FormatUint(uint64(mailboxID), 10), subjectKind, subjectID,
		store.GrantProvenanceLocal, store.GrantProvenanceACLMigration)
	if err != nil {
		return 0, mapErr(err)
	}
	defer rows.Close()
	var have store.ACLRights
	for rows.Next() {
		var level string
		if err := rows.Scan(&level); err != nil {
			return 0, mapErr(err)
		}
		r, ok := aclcodec.DecodeGrantLevel(store.GrantLevel(level))
		if !ok {
			continue
		}
		have |= r
	}
	return have, rows.Err()
}

func (m *metadata) GetMailboxACL(ctx context.Context, mailboxID store.MailboxID) ([]store.MailboxACL, error) {
	// Anyone rows first, then per-principal rows in ascending subject id
	// (matching the pre-#210 mailbox_acl ordering), then ascending grant id
	// so multiple provenance rows for the same grantee are coalesced in a
	// stable order below.
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT id, subject_kind, subject_id, level, granted_by, granted_at_us
		  FROM grants
		 WHERE resource_kind = 'mailbox' AND resource_id = ?
		 ORDER BY (subject_kind = 'anyone') DESC, subject_id ASC, id ASC`,
		strconv.FormatUint(uint64(mailboxID), 10))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	type subjectKey struct {
		kind string
		id   int64
	}
	order := make([]subjectKey, 0)
	byKey := make(map[subjectKey]*store.MailboxACL)
	for rows.Next() {
		var (
			id, subjectID, grantedAtUs int64
			subjectKind, level         string
			grantedBy                  sql.NullInt64
		)
		if err := rows.Scan(&id, &subjectKind, &subjectID, &level, &grantedBy, &grantedAtUs); err != nil {
			return nil, mapErr(err)
		}
		rights, ok := aclcodec.DecodeGrantLevel(store.GrantLevel(level))
		if !ok {
			continue
		}
		k := subjectKey{subjectKind, subjectID}
		acl, seen := byKey[k]
		if !seen {
			// First row for this grantee (rows are ordered ascending by id)
			// supplies the display metadata (id/granted_by/created_at);
			// Rights accumulates the OR of every provenance row below --
			// one coalesced entry per grantee, matching what
			// authz.ResolveMailboxRights computes for enforcement.
			na := store.MailboxACL{
				ID:          store.MailboxACLID(id),
				MailboxID:   mailboxID,
				PrincipalID: mailboxACLPrincipal(subjectKind, subjectID),
				CreatedAt:   fromMicros(grantedAtUs),
			}
			if grantedBy.Valid {
				na.GrantedBy = store.PrincipalID(grantedBy.Int64)
			}
			byKey[k] = &na
			order = append(order, k)
			acl = &na
		}
		acl.Rights |= rights
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	out := make([]store.MailboxACL, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	return out, nil
}

func (m *metadata) ListMailboxesAccessibleBy(ctx context.Context, pid store.PrincipalID) ([]store.Mailbox, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT resource_id, level FROM grants
		 WHERE resource_kind = 'mailbox'
		   AND ((subject_kind = 'principal' AND subject_id = ?) OR subject_kind = 'anyone')`,
		int64(pid))
	if err != nil {
		return nil, mapErr(err)
	}
	var ids []int64
	for rows.Next() {
		var resourceID, level string
		if err := rows.Scan(&resourceID, &level); err != nil {
			rows.Close()
			return nil, mapErr(err)
		}
		rights, ok := aclcodec.DecodeGrantLevel(store.GrantLevel(level))
		if !ok || rights&store.ACLRightLookup == 0 {
			continue
		}
		id, perr := strconv.ParseInt(resourceID, 10, 64)
		if perr != nil {
			continue
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, mapErr(err)
	}
	rows.Close()
	if len(ids) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	q := `SELECT id, principal_id, parent_id, name, attributes,
	             uidvalidity, uidnext, highest_modseq, created_at_us,
	             updated_at_us, color_hex, sort_order, disposition, priority
	        FROM mailboxes WHERE id IN (` + strings.Join(placeholders, ",") + `)
	       ORDER BY name ASC`
	mbRows, err := m.s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer mbRows.Close()
	var out []store.Mailbox
	for mbRows.Next() {
		mb, err := scanMailbox(mbRows)
		if err != nil {
			return nil, err
		}
		out = append(out, mb)
	}
	return out, mbRows.Err()
}

func (m *metadata) RemoveMailboxACL(ctx context.Context, mailboxID store.MailboxID, principalID *store.PrincipalID) error {
	defer m.s.epochs.BumpAccounts()
	subjectKind, subjectID := mailboxACLSubject(principalID)
	resourceID := strconv.FormatUint(uint64(mailboxID), 10)
	return m.runTx(ctx, func(tx *sql.Tx) error {
		// Manual-provenance rows only (see the section doc comment): an
		// idp:<provider> row for this grantee is left intact. ErrNotFound
		// when no manual row existed, even if an idp: row is present --
		// there was nothing for DELETEACL/admin-REST to remove.
		res, err := tx.ExecContext(ctx, `
			DELETE FROM grants
			 WHERE resource_kind = 'mailbox' AND resource_id = ?
			   AND subject_kind = ? AND subject_id = ?
			   AND provenance IN (?, ?)`,
			resourceID, subjectKind, subjectID,
			store.GrantProvenanceLocal, store.GrantProvenanceACLMigration)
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

// CountMailboxRefs reports the row counts RepointMailboxRefs would rewrite
// for id (re #509, `herold diag merge-mailbox --dry-run`).
func (m *metadata) CountMailboxRefs(ctx context.Context, id store.MailboxID) (store.MailboxRefCounts, error) {
	var out store.MailboxRefCounts
	mbID := int64(id)
	queries := []struct {
		dst  *int
		sql  string
		args []any
	}{
		{&out.WakeDestinations, `SELECT COUNT(*) FROM message_mailboxes WHERE wake_mailbox_id = ?`, []any{mbID}},
		{&out.PretrashSnapshots, `SELECT COUNT(*) FROM email_pretrash_mailboxes WHERE mailbox_id = ?`, []any{mbID}},
		{&out.ImportMessageState, `SELECT COUNT(*) FROM imapimport_message_state WHERE herold_mailbox_id = ? OR mapped_mailbox_id = ?`, []any{mbID, mbID}},
		{&out.ImportProvenance, `SELECT COUNT(*) FROM imapimport_account WHERE provenance_mailbox_id = ?`, []any{mbID}},
		{&out.MailingListArchives, `SELECT COUNT(*) FROM mailing_list WHERE archive_mailbox_id = ?`, []any{mbID}},
	}
	for _, q := range queries {
		if err := m.s.db.QueryRowContext(ctx, q.sql, q.args...).Scan(q.dst); err != nil {
			return store.MailboxRefCounts{}, mapErr(err)
		}
	}
	return out, nil
}

// RepointMailboxRefs rewrites every row CountMailboxRefs counts for fromID
// so it references toID instead (re #509, `herold diag merge-mailbox`).
// email_pretrash_mailboxes has a (email_id, mailbox_id) primary key, so a
// row already present for (email_id, toID) would conflict with a rewritten
// (email_id, fromID) row; such a fromID row is dropped instead of rewritten
// since the restore snapshot it would have replayed is already covered by
// the toID row.
func (m *metadata) RepointMailboxRefs(ctx context.Context, fromID, toID store.MailboxID) error {
	from, to := int64(fromID), int64(toID)
	return m.runTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE message_mailboxes SET wake_mailbox_id = ? WHERE wake_mailbox_id = ?`,
			to, from); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM email_pretrash_mailboxes
			 WHERE mailbox_id = ? AND email_id IN (
			   SELECT email_id FROM email_pretrash_mailboxes WHERE mailbox_id = ?
			 )`, from, to); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE email_pretrash_mailboxes SET mailbox_id = ? WHERE mailbox_id = ?`,
			to, from); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE imapimport_message_state SET herold_mailbox_id = ? WHERE herold_mailbox_id = ?`,
			to, from); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE imapimport_message_state SET mapped_mailbox_id = ? WHERE mapped_mailbox_id = ?`,
			to, from); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE imapimport_account SET provenance_mailbox_id = ? WHERE provenance_mailbox_id = ?`,
			to, from); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE mailing_list SET archive_mailbox_id = ? WHERE archive_mailbox_id = ?`,
			to, from); err != nil {
			return mapErr(err)
		}
		return nil
	})
}

// -- JMAP states ------------------------------------------------------

func (m *metadata) GetJMAPStates(ctx context.Context, pid store.PrincipalID) (store.JMAPStates, error) {
	now := m.s.clock.Now().UTC()
	var out store.JMAPStates
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		// Lazy create.
		_, err := tx.ExecContext(ctx, `
			INSERT INTO jmap_states (principal_id, updated_at_us)
			VALUES (?, ?)
			ON CONFLICT(principal_id) DO NOTHING`,
			int64(pid), usMicros(now))
		if err != nil {
			return mapErr(err)
		}
		row := tx.QueryRowContext(ctx, `
			SELECT principal_id, mailbox_state, email_state, thread_state,
			       identity_state, email_submission_state, vacation_response_state,
			       sieve_state, address_book_state, contact_state,
			       calendar_state, calendar_event_state,
			       conversation_state, message_chat_state, membership_state,
			       push_subscription_state, shortcut_coach_state,
			       category_settings_state, managed_rule_state,
			       seen_address_state,
			       internalize_status_state,
			       file_share_state,
			       imap_import_state,
			       email_bulk_job_state,
			       external_account_state,
			       updated_at_us
			  FROM jmap_states WHERE principal_id = ?`, int64(pid))
		var (
			ppid, mb, em, th, ide, es, vr, sv, ab, ct, cal, ce int64
			conv, msgChat, memb                                int64
			pushSub, coach, catSettings, managedRule           int64
			seenAddr, internalizeStatus, fileShare, imapImport int64
			emailBulkJob                                       int64
			externalAccount                                    int64
			updatedUs                                          int64
		)
		if err := row.Scan(&ppid, &mb, &em, &th, &ide, &es, &vr, &sv, &ab, &ct, &cal, &ce,
			&conv, &msgChat, &memb, &pushSub, &coach, &catSettings, &managedRule,
			&seenAddr, &internalizeStatus, &fileShare, &imapImport, &emailBulkJob, &externalAccount, &updatedUs); err != nil {
			return mapErr(err)
		}
		out = store.JMAPStates{
			PrincipalID:       store.PrincipalID(ppid),
			Mailbox:           mb,
			Email:             em,
			Thread:            th,
			Identity:          ide,
			EmailSubmission:   es,
			VacationResponse:  vr,
			Sieve:             sv,
			AddressBook:       ab,
			Contact:           ct,
			Calendar:          cal,
			CalendarEvent:     ce,
			Conversation:      conv,
			ChatMessage:       msgChat,
			Membership:        memb,
			PushSubscription:  pushSub,
			ShortcutCoach:     coach,
			CategorySettings:  catSettings,
			ManagedRule:       managedRule,
			SeenAddress:       seenAddr,
			InternalizeStatus: internalizeStatus,
			FileShare:         fileShare,
			IMAPImport:        imapImport,
			EmailBulkJob:      emailBulkJob,
			ExternalAccount:   externalAccount,
			UpdatedAt:         fromMicros(updatedUs),
		}
		return nil
	})
	if err != nil {
		return store.JMAPStates{}, err
	}
	return out, nil
}

func (m *metadata) IncrementJMAPState(ctx context.Context, pid store.PrincipalID, kind store.JMAPStateKind) (int64, error) {
	col, err := jmapStateColumn(kind)
	if err != nil {
		return 0, err
	}
	now := m.s.clock.Now().UTC()
	var newVal int64
	err = m.runTx(ctx, func(tx *sql.Tx) error {
		// Lazy create.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO jmap_states (principal_id, updated_at_us)
			VALUES (?, ?)
			ON CONFLICT(principal_id) DO NOTHING`,
			int64(pid), usMicros(now)); err != nil {
			return mapErr(err)
		}
		// SQLite supports column-name binding only for values, not
		// identifiers; the column is from a closed enum so direct
		// concatenation is safe.
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
			UPDATE jmap_states SET %s = %s + 1, updated_at_us = ?
			 WHERE principal_id = ?`, col, col),
			usMicros(now), int64(pid)); err != nil {
			return mapErr(err)
		}
		return tx.QueryRowContext(ctx, fmt.Sprintf(`
			SELECT %s FROM jmap_states WHERE principal_id = ?`, col),
			int64(pid)).Scan(&newVal)
	})
	if err != nil {
		return 0, err
	}
	return newVal, nil
}

func jmapStateColumn(kind store.JMAPStateKind) (string, error) {
	switch kind {
	case store.JMAPStateKindMailbox:
		return "mailbox_state", nil
	case store.JMAPStateKindEmail:
		return "email_state", nil
	case store.JMAPStateKindThread:
		return "thread_state", nil
	case store.JMAPStateKindIdentity:
		return "identity_state", nil
	case store.JMAPStateKindEmailSubmission:
		return "email_submission_state", nil
	case store.JMAPStateKindVacationResponse:
		return "vacation_response_state", nil
	case store.JMAPStateKindSieve:
		return "sieve_state", nil
	case store.JMAPStateKindAddressBook:
		return "address_book_state", nil
	case store.JMAPStateKindContact:
		return "contact_state", nil
	case store.JMAPStateKindCalendar:
		return "calendar_state", nil
	case store.JMAPStateKindCalendarEvent:
		return "calendar_event_state", nil
	case store.JMAPStateKindConversation:
		return "conversation_state", nil
	case store.JMAPStateKindChatMessage:
		return "message_chat_state", nil
	case store.JMAPStateKindMembership:
		return "membership_state", nil
	case store.JMAPStateKindPushSubscription:
		return "push_subscription_state", nil
	case store.JMAPStateKindShortcutCoach:
		return "shortcut_coach_state", nil
	case store.JMAPStateKindCategorySettings:
		return "category_settings_state", nil
	case store.JMAPStateKindManagedRule:
		return "managed_rule_state", nil
	case store.JMAPStateKindSeenAddress:
		return "seen_address_state", nil
	case store.JMAPStateKindInternalizeStatus:
		return "internalize_status_state", nil
	case store.JMAPStateKindFileShare:
		return "file_share_state", nil
	case store.JMAPStateKindIMAPImport:
		return "imap_import_state", nil
	case store.JMAPStateKindEmailBulkJob:
		return "email_bulk_job_state", nil
	case store.JMAPStateKindExternalAccount:
		return "external_account_state", nil
	default:
		return "", fmt.Errorf("storesqlite: unknown JMAPStateKind %d", kind)
	}
}

// -- TLS-RPT ----------------------------------------------------------

func (m *metadata) AppendTLSRPTFailure(ctx context.Context, f store.TLSRPTFailure) error {
	if f.RecordedAt.IsZero() {
		f.RecordedAt = m.s.clock.Now().UTC()
	}
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO tlsrpt_failures (recorded_at_us, policy_domain,
			  receiving_mta_hostname, failure_type, failure_code, failure_detail_json)
			VALUES (?, ?, ?, ?, ?, ?)`,
			usMicros(f.RecordedAt), strings.ToLower(f.PolicyDomain),
			f.ReceivingMTAHostname, int64(f.FailureType), f.FailureCode,
			f.FailureDetailJSON)
		return mapErr(err)
	})
}

func (m *metadata) ListTLSRPTFailures(ctx context.Context, policyDomain string, since, until time.Time) ([]store.TLSRPTFailure, error) {
	q := `SELECT id, recorded_at_us, policy_domain, receiving_mta_hostname,
		       failure_type, failure_code, failure_detail_json
		  FROM tlsrpt_failures
		 WHERE policy_domain = ?`
	args := []any{strings.ToLower(policyDomain)}
	if !since.IsZero() {
		q += " AND recorded_at_us >= ?"
		args = append(args, usMicros(since))
	}
	if !until.IsZero() {
		q += " AND recorded_at_us < ?"
		args = append(args, usMicros(until))
	}
	q += " ORDER BY recorded_at_us ASC, id ASC"
	rows, err := m.s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.TLSRPTFailure
	for rows.Next() {
		var (
			id, recordedUs, fType int64
			pd, mta, code, detail string
		)
		if err := rows.Scan(&id, &recordedUs, &pd, &mta, &fType, &code, &detail); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, store.TLSRPTFailure{
			ID:                   store.TLSRPTFailureID(id),
			RecordedAt:           fromMicros(recordedUs),
			PolicyDomain:         pd,
			ReceivingMTAHostname: mta,
			FailureType:          store.TLSRPTFailureType(fType),
			FailureCode:          code,
			FailureDetailJSON:    detail,
		})
	}
	return out, rows.Err()
}

// -- JMAP EmailSubmission --------------------------------------------

func scanEmailSubmission(row rowLike) (store.EmailSubmissionRow, error) {
	var (
		id, envID, identityID, threadID, undoStatus string
		principalID, emailID                        int64
		sendAtUs, createdAtUs                       int64
		props                                       []byte
		external                                    int64
		heldForReauth                               int64
		holdDeadlineUs                              sql.NullInt64
		relayHeld                                   int64
	)
	err := row.Scan(&id, &envID, &principalID, &identityID, &emailID,
		&threadID, &sendAtUs, &createdAtUs, &undoStatus, &props, &external,
		&heldForReauth, &holdDeadlineUs, &relayHeld)
	if err != nil {
		return store.EmailSubmissionRow{}, mapErr(err)
	}
	r := store.EmailSubmissionRow{
		ID:            id,
		EnvelopeID:    store.EnvelopeID(envID),
		PrincipalID:   store.PrincipalID(principalID),
		IdentityID:    identityID,
		EmailID:       store.MessageID(emailID),
		ThreadID:      threadID,
		SendAtUs:      sendAtUs,
		CreatedAtUs:   createdAtUs,
		UndoStatus:    undoStatus,
		Properties:    props,
		External:      external != 0,
		HeldForReauth: heldForReauth != 0,
		RelayHeld:     relayHeld != 0,
	}
	if holdDeadlineUs.Valid {
		r.HoldDeadlineUs = holdDeadlineUs.Int64
	}
	return r, nil
}

const emailSubmissionSelectColumns = `
	id, envelope_id, principal_id, identity_id, email_id, thread_id,
	send_at_us, created_at_us, undo_status, properties, external,
	held_for_reauth, hold_deadline_us, relay_held`

func (m *metadata) InsertEmailSubmission(ctx context.Context, row store.EmailSubmissionRow) error {
	if row.ID == "" {
		return fmt.Errorf("storesqlite: InsertEmailSubmission: empty id")
	}
	now := m.s.clock.Now().UTC()
	if row.CreatedAtUs == 0 {
		row.CreatedAtUs = usMicros(now)
	}
	if row.SendAtUs == 0 {
		row.SendAtUs = row.CreatedAtUs
	}
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var existing string
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM jmap_email_submissions WHERE id = ?`, row.ID).Scan(&existing)
		if err == nil {
			return fmt.Errorf("email submission %q: %w", row.ID, store.ErrConflict)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return mapErr(err)
		}
		props := row.Properties
		if props == nil {
			props = []byte{}
		}
		extVal := int64(0)
		if row.External {
			extVal = 1
		}
		heldVal := int64(0)
		if row.HeldForReauth {
			heldVal = 1
		}
		var holdDeadlineArg any
		if row.HoldDeadlineUs != 0 {
			holdDeadlineArg = row.HoldDeadlineUs
		}
		relayHeldVal := int64(0)
		if row.RelayHeld {
			relayHeldVal = 1
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO jmap_email_submissions
			  (id, envelope_id, principal_id, identity_id, email_id, thread_id,
			   send_at_us, created_at_us, undo_status, properties, external,
			   held_for_reauth, hold_deadline_us, relay_held)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			row.ID, string(row.EnvelopeID), int64(row.PrincipalID),
			row.IdentityID, int64(row.EmailID), row.ThreadID,
			row.SendAtUs, row.CreatedAtUs, row.UndoStatus, props, extVal,
			heldVal, holdDeadlineArg, relayHeldVal)
		return mapErr(err)
	})
}

func (m *metadata) GetEmailSubmission(ctx context.Context, id string) (store.EmailSubmissionRow, error) {
	row := m.s.db.QueryRowContext(ctx,
		`SELECT `+emailSubmissionSelectColumns+` FROM jmap_email_submissions WHERE id = ?`, id)
	return scanEmailSubmission(row)
}

func (m *metadata) ListEmailSubmissions(ctx context.Context, principal store.PrincipalID, filter store.EmailSubmissionFilter) ([]store.EmailSubmissionRow, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	where := []string{"principal_id = ?"}
	args := []any{int64(principal)}
	if filter.AfterID != "" {
		where = append(where, "id > ?")
		args = append(args, filter.AfterID)
	}
	if len(filter.IdentityIDs) > 0 {
		ph := make([]string, len(filter.IdentityIDs))
		for i, v := range filter.IdentityIDs {
			ph[i] = "?"
			args = append(args, v)
		}
		where = append(where, "identity_id IN ("+strings.Join(ph, ",")+")")
	}
	if len(filter.EmailIDs) > 0 {
		ph := make([]string, len(filter.EmailIDs))
		for i, v := range filter.EmailIDs {
			ph[i] = "?"
			args = append(args, int64(v))
		}
		where = append(where, "email_id IN ("+strings.Join(ph, ",")+")")
	}
	if len(filter.ThreadIDs) > 0 {
		ph := make([]string, len(filter.ThreadIDs))
		for i, v := range filter.ThreadIDs {
			ph[i] = "?"
			args = append(args, v)
		}
		where = append(where, "thread_id IN ("+strings.Join(ph, ",")+")")
	}
	if filter.UndoStatus != "" {
		where = append(where, "undo_status = ?")
		args = append(args, filter.UndoStatus)
	}
	if filter.AfterUs != 0 {
		where = append(where, "send_at_us > ?")
		args = append(args, filter.AfterUs)
	}
	if filter.BeforeUs != 0 {
		where = append(where, "send_at_us < ?")
		args = append(args, filter.BeforeUs)
	}
	q := `SELECT ` + emailSubmissionSelectColumns + ` FROM jmap_email_submissions`
	q += " WHERE " + strings.Join(where, " AND ")
	q += " ORDER BY send_at_us ASC, id ASC LIMIT ?"
	args = append(args, limit)
	rows, err := m.s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.EmailSubmissionRow
	for rows.Next() {
		r, err := scanEmailSubmission(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (m *metadata) UpdateEmailSubmissionUndoStatus(ctx context.Context, id, undoStatus string) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE jmap_email_submissions SET undo_status = ? WHERE id = ?`,
			undoStatus, id)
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

func (m *metadata) DeleteEmailSubmission(ctx context.Context, id string) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`DELETE FROM jmap_email_submissions WHERE id = ?`, id)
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

func (m *metadata) ListEmailSubmissionsHeldForReauth(ctx context.Context, identityID string) ([]store.EmailSubmissionRow, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT `+emailSubmissionSelectColumns+`
		  FROM jmap_email_submissions
		 WHERE held_for_reauth = 1 AND identity_id = ?
		 ORDER BY send_at_us ASC, id ASC`,
		identityID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.EmailSubmissionRow
	for rows.Next() {
		r, err := scanEmailSubmission(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (m *metadata) UpdateEmailSubmissionHeld(ctx context.Context, id string, heldForReauth bool, undoStatus string, properties []byte) error {
	heldVal := int64(0)
	if heldForReauth {
		heldVal = 1
	}
	if properties == nil {
		properties = []byte{}
	}
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE jmap_email_submissions
			   SET held_for_reauth = ?, undo_status = ?, properties = ?
			 WHERE id = ?`,
			heldVal, undoStatus, properties, id)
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

func (m *metadata) ListDueExternalRelays(ctx context.Context, before time.Time) ([]store.EmailSubmissionRow, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT `+emailSubmissionSelectColumns+`
		  FROM jmap_email_submissions
		 WHERE external = 1 AND relay_held = 1 AND send_at_us <= ?
		 ORDER BY send_at_us ASC, id ASC`,
		usMicros(before))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.EmailSubmissionRow
	for rows.Next() {
		r, err := scanEmailSubmission(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (m *metadata) ListUnmarkedExternalRelays(ctx context.Context) ([]store.EmailSubmissionRow, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT `+emailSubmissionSelectColumns+`
		  FROM jmap_email_submissions
		 WHERE external = 1 AND relay_held = 0 AND held_for_reauth = 0 AND undo_status = 'pending'
		 ORDER BY send_at_us ASC, id ASC`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.EmailSubmissionRow
	for rows.Next() {
		r, err := scanEmailSubmission(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (m *metadata) ClaimExternalRelay(ctx context.Context, id string) (bool, error) {
	var ok bool
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE jmap_email_submissions
			   SET relay_held = 0
			 WHERE id = ? AND relay_held = 1`,
			id)
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		ok = n > 0
		return nil
	})
	return ok, err
}

func (m *metadata) CancelExternalRelay(ctx context.Context, id string) (bool, error) {
	var ok bool
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE jmap_email_submissions
			   SET relay_held = 0, undo_status = 'canceled'
			 WHERE id = ? AND relay_held = 1`,
			id)
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		ok = n > 0
		return nil
	})
	return ok, err
}

func (m *metadata) ConcludeExternalRelay(ctx context.Context, id string, heldForReauth bool, undoStatus string, properties []byte) (bool, error) {
	heldVal := int64(0)
	if heldForReauth {
		heldVal = 1
	}
	if properties == nil {
		properties = []byte{}
	}
	var ok bool
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE jmap_email_submissions
			   SET relay_held = 0, held_for_reauth = ?, undo_status = ?, properties = ?
			 WHERE id = ? AND relay_held = 1`,
			heldVal, undoStatus, properties, id)
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		ok = n > 0
		return nil
	})
	return ok, err
}

// -- JMAP Identity overlay -------------------------------------------

func scanJMAPIdentity(row rowLike) (store.JMAPIdentity, error) {
	var (
		id, name, email, textSig, htmlSig string
		principalID                       int64
		replyTo, bcc                      []byte
		mayDelete                         int64
		createdAtUs, updatedAtUs          int64
		signature                         sql.NullString
		avatarBlobHash                    sql.NullString
		avatarBlobSize                    sql.NullInt64
		xfaceEnabled                      int64
		verifiedAtUs                      sql.NullInt64
		verificationTokenHash             []byte
		verificationCodeHash              []byte
		verificationTokenExpiresAtUs      sql.NullInt64
		isDefault                         int64
	)
	err := row.Scan(&id, &principalID, &name, &email, &replyTo, &bcc,
		&textSig, &htmlSig, &mayDelete, &createdAtUs, &updatedAtUs, &signature,
		&avatarBlobHash, &avatarBlobSize, &xfaceEnabled,
		&verifiedAtUs, &verificationTokenHash, &verificationCodeHash,
		&verificationTokenExpiresAtUs, &isDefault)
	if err != nil {
		return store.JMAPIdentity{}, mapErr(err)
	}
	out := store.JMAPIdentity{
		ID:                    id,
		PrincipalID:           store.PrincipalID(principalID),
		Name:                  name,
		Email:                 email,
		ReplyToJSON:           replyTo,
		BccJSON:               bcc,
		TextSignature:         textSig,
		HTMLSignature:         htmlSig,
		MayDelete:             mayDelete != 0,
		CreatedAtUs:           createdAtUs,
		UpdatedAtUs:           updatedAtUs,
		XFaceEnabled:          xfaceEnabled != 0,
		VerificationTokenHash: nullableBytes(verificationTokenHash),
		VerificationCodeHash:  nullableBytes(verificationCodeHash),
		IsDefault:             isDefault != 0,
	}
	if signature.Valid {
		v := signature.String
		out.Signature = &v
	}
	if avatarBlobHash.Valid {
		out.AvatarBlobHash = avatarBlobHash.String
	}
	if avatarBlobSize.Valid {
		out.AvatarBlobSize = avatarBlobSize.Int64
	}
	if verifiedAtUs.Valid {
		out.VerifiedAtUs = verifiedAtUs.Int64
	}
	if verificationTokenExpiresAtUs.Valid {
		out.VerificationTokenExpiresAtUs = verificationTokenExpiresAtUs.Int64
	}
	return out, nil
}

const jmapIdentitySelectColumns = `
	id, principal_id, name, email, reply_to_json, bcc_json,
	text_signature, html_signature, may_delete, created_at_us, updated_at_us,
	signature, avatar_blob_hash, avatar_blob_size, xface_enabled,
	verified_at_us, verification_token_hash, verification_code_hash,
	verification_token_expires_at_us, is_default`

// attachJMAPIdentityAliases populates id.Aliases from
// jmap_identity_aliases in position order (REQ-IDENT-01, re #387).
// Called after every scan of a jmap_identities row so Get, List, and
// the verification lookups all round-trip the alias list.
func (m *metadata) attachJMAPIdentityAliases(ctx context.Context, id *store.JMAPIdentity) error {
	rows, err := m.s.db.QueryContext(ctx,
		`SELECT address FROM jmap_identity_aliases WHERE identity_id = ? ORDER BY position ASC`,
		id.ID)
	if err != nil {
		return mapErr(err)
	}
	defer rows.Close()
	var aliases []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return mapErr(err)
		}
		aliases = append(aliases, a)
	}
	if err := rows.Err(); err != nil {
		return mapErr(err)
	}
	id.Aliases = aliases
	return nil
}

// validateJMAPIdentityAliases checks candidate aliases against email
// and every other identity owned by principalID (REQ-IDENT-01, re
// #387), returning the trimmed alias list to write on success:
//   - each alias must be ValidateEmailAddressSyntax-valid;
//   - no two aliases may be the same address (case-insensitive);
//   - no alias may equal email itself;
//   - no alias may equal another identity's primary address;
//   - no alias may equal another identity's existing alias;
//   - email itself may not already be registered as another
//     identity's existing alias (the reverse of the same invariant).
//
// selfID excludes the identity being written from the "another
// identity" checks; passing the id of a row that does not exist yet
// (the Insert path) is harmless since nothing can reference it. Runs
// inside tx so the checks are consistent with the write that follows.
func validateJMAPIdentityAliases(ctx context.Context, tx *sql.Tx, principalID store.PrincipalID, selfID, email string, aliases []string) ([]string, error) {
	emailLower := strings.ToLower(strings.TrimSpace(email))
	seen := make(map[string]struct{}, len(aliases))
	normalized := make([]string, 0, len(aliases))
	for _, a := range aliases {
		a = strings.TrimSpace(a)
		if err := store.ValidateEmailAddressSyntax(a); err != nil {
			return nil, err
		}
		lower := strings.ToLower(a)
		if _, dup := seen[lower]; dup {
			return nil, fmt.Errorf("%w: alias %q listed more than once", store.ErrIdentityAliasConflict, a)
		}
		seen[lower] = struct{}{}
		if lower == emailLower {
			return nil, fmt.Errorf("%w: alias %q is this identity's own primary address", store.ErrIdentityAliasConflict, a)
		}
		normalized = append(normalized, a)
	}

	emailRows, err := tx.QueryContext(ctx,
		`SELECT id, email FROM jmap_identities WHERE principal_id = ? AND id != ?`,
		int64(principalID), selfID)
	if err != nil {
		return nil, mapErr(err)
	}
	otherEmails := make(map[string]string)
	for emailRows.Next() {
		var otherID, otherEmail string
		if err := emailRows.Scan(&otherID, &otherEmail); err != nil {
			emailRows.Close()
			return nil, mapErr(err)
		}
		otherEmails[strings.ToLower(otherEmail)] = otherID
	}
	if err := emailRows.Err(); err != nil {
		emailRows.Close()
		return nil, mapErr(err)
	}
	emailRows.Close()
	for _, a := range normalized {
		if otherID, ok := otherEmails[strings.ToLower(a)]; ok {
			return nil, fmt.Errorf("%w: alias %q is identity %s's primary address", store.ErrIdentityAliasConflict, a, otherID)
		}
	}

	aliasRows, err := tx.QueryContext(ctx,
		`SELECT identity_id, address FROM jmap_identity_aliases WHERE principal_id = ? AND identity_id != ?`,
		int64(principalID), selfID)
	if err != nil {
		return nil, mapErr(err)
	}
	otherAliases := make(map[string]string)
	for aliasRows.Next() {
		var otherID, addr string
		if err := aliasRows.Scan(&otherID, &addr); err != nil {
			aliasRows.Close()
			return nil, mapErr(err)
		}
		otherAliases[strings.ToLower(addr)] = otherID
	}
	if err := aliasRows.Err(); err != nil {
		aliasRows.Close()
		return nil, mapErr(err)
	}
	aliasRows.Close()
	for _, a := range normalized {
		if otherID, ok := otherAliases[strings.ToLower(a)]; ok {
			return nil, fmt.Errorf("%w: alias %q already claimed by identity %s", store.ErrIdentityAliasConflict, a, otherID)
		}
	}
	if otherID, ok := otherAliases[emailLower]; ok {
		return nil, fmt.Errorf("%w: primary address %q is already claimed as identity %s's alias", store.ErrIdentityAliasConflict, email, otherID)
	}

	return normalized, nil
}

// insertJMAPIdentityAliases writes aliases for identityID in order
// (position 0..n-1). Callers run this after validateJMAPIdentityAliases
// inside the same transaction.
func insertJMAPIdentityAliases(ctx context.Context, tx *sql.Tx, principalID store.PrincipalID, identityID string, aliases []string) error {
	for i, a := range aliases {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO jmap_identity_aliases (identity_id, principal_id, address, position) VALUES (?, ?, ?, ?)`,
			identityID, int64(principalID), a, i); err != nil {
			return mapErr(err)
		}
	}
	return nil
}

func (m *metadata) InsertJMAPIdentity(ctx context.Context, row store.JMAPIdentity) error {
	if row.ID == "" {
		return fmt.Errorf("storesqlite: InsertJMAPIdentity: empty id")
	}
	now := m.s.clock.Now().UTC()
	if row.CreatedAtUs == 0 {
		row.CreatedAtUs = usMicros(now)
	}
	if row.UpdatedAtUs == 0 {
		row.UpdatedAtUs = row.CreatedAtUs
	}
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var existing string
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM jmap_identities WHERE id = ?`, row.ID).Scan(&existing)
		if err == nil {
			return fmt.Errorf("jmap identity %q: %w", row.ID, store.ErrConflict)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return mapErr(err)
		}
		aliases, err := validateJMAPIdentityAliases(ctx, tx, row.PrincipalID, row.ID, row.Email, row.Aliases)
		if err != nil {
			return err
		}
		replyTo := row.ReplyToJSON
		if replyTo == nil {
			replyTo = []byte{}
		}
		bcc := row.BccJSON
		if bcc == nil {
			bcc = []byte{}
		}
		var sig any
		if row.Signature != nil {
			sig = *row.Signature
		}
		var avatarHash any
		if row.AvatarBlobHash != "" {
			avatarHash = row.AvatarBlobHash
		}
		var verifiedAt any
		if row.VerifiedAtUs != 0 {
			verifiedAt = row.VerifiedAtUs
		}
		var tokenHashArg any
		if len(row.VerificationTokenHash) != 0 {
			tokenHashArg = row.VerificationTokenHash
		}
		var codeHashArg any
		if len(row.VerificationCodeHash) != 0 {
			codeHashArg = row.VerificationCodeHash
		}
		var tokenExpArg any
		if row.VerificationTokenExpiresAtUs != 0 {
			tokenExpArg = row.VerificationTokenExpiresAtUs
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO jmap_identities
			  (id, principal_id, name, email, reply_to_json, bcc_json,
			   text_signature, html_signature, may_delete, created_at_us, updated_at_us,
			   signature, avatar_blob_hash, avatar_blob_size, xface_enabled,
			   verified_at_us, verification_token_hash, verification_code_hash,
			   verification_token_expires_at_us, is_default)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			row.ID, int64(row.PrincipalID), row.Name, row.Email,
			replyTo, bcc, row.TextSignature, row.HTMLSignature,
			boolToInt(row.MayDelete), row.CreatedAtUs, row.UpdatedAtUs, sig,
			avatarHash, row.AvatarBlobSize, boolToInt(row.XFaceEnabled),
			verifiedAt, tokenHashArg, codeHashArg, tokenExpArg,
			boolToInt(row.IsDefault))
		if err != nil {
			return mapErr(err)
		}
		return insertJMAPIdentityAliases(ctx, tx, row.PrincipalID, row.ID, aliases)
	})
}

func (m *metadata) GetJMAPIdentity(ctx context.Context, id string) (store.JMAPIdentity, error) {
	row := m.s.db.QueryRowContext(ctx,
		`SELECT `+jmapIdentitySelectColumns+` FROM jmap_identities WHERE id = ?`, id)
	out, err := scanJMAPIdentity(row)
	if err != nil {
		return store.JMAPIdentity{}, err
	}
	if err := m.attachJMAPIdentityAliases(ctx, &out); err != nil {
		return store.JMAPIdentity{}, err
	}
	return out, nil
}

func (m *metadata) ListJMAPIdentities(ctx context.Context, principal store.PrincipalID) ([]store.JMAPIdentity, error) {
	rows, err := m.s.db.QueryContext(ctx,
		`SELECT `+jmapIdentitySelectColumns+`
		   FROM jmap_identities WHERE principal_id = ?
		  ORDER BY created_at_us ASC, id ASC`,
		int64(principal))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.JMAPIdentity
	for rows.Next() {
		r, err := scanJMAPIdentity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := m.attachJMAPIdentityAliases(ctx, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (m *metadata) UpdateJMAPIdentity(ctx context.Context, row store.JMAPIdentity) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var principalID int64
		var email string
		err := tx.QueryRowContext(ctx,
			`SELECT principal_id, email FROM jmap_identities WHERE id = ?`, row.ID).
			Scan(&principalID, &email)
		if errors.Is(err, sql.ErrNoRows) {
			return store.ErrNotFound
		}
		if err != nil {
			return mapErr(err)
		}
		aliases, err := validateJMAPIdentityAliases(ctx, tx, store.PrincipalID(principalID), row.ID, email, row.Aliases)
		if err != nil {
			return err
		}
		replyTo := row.ReplyToJSON
		if replyTo == nil {
			replyTo = []byte{}
		}
		bcc := row.BccJSON
		if bcc == nil {
			bcc = []byte{}
		}
		var sig any
		if row.Signature != nil {
			sig = *row.Signature
		}
		var avatarHash any
		if row.AvatarBlobHash != "" {
			avatarHash = row.AvatarBlobHash
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE jmap_identities
			   SET name = ?, reply_to_json = ?, bcc_json = ?,
			       text_signature = ?, html_signature = ?, signature = ?,
			       avatar_blob_hash = ?, avatar_blob_size = ?,
			       xface_enabled = ?, updated_at_us = ?
			 WHERE id = ?`,
			row.Name, replyTo, bcc,
			row.TextSignature, row.HTMLSignature, sig,
			avatarHash, row.AvatarBlobSize,
			boolToInt(row.XFaceEnabled), usMicros(now), row.ID)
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
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM jmap_identity_aliases WHERE identity_id = ?`, row.ID); err != nil {
			return mapErr(err)
		}
		return insertJMAPIdentityAliases(ctx, tx, store.PrincipalID(principalID), row.ID, aliases)
	})
}

func (m *metadata) DeleteJMAPIdentity(ctx context.Context, id string) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		// The cascade removes the identity's external submission and the IMAP
		// imports bound to it; a refused one advances the state (re #607).
		now := m.s.clock.Now().UTC()
		if err := forgetExternalRefusedTx(ctx, tx,
			store.ExternalAccountRef{Kind: store.ExternalAccountSMTP, ID: id}, now); err != nil {
			return err
		}
		if err := forgetIdentityImportRefusalsTx(ctx, tx, now,
			`SELECT id FROM imapimport_account WHERE identity_id = ?`, id); err != nil {
			return err
		}
		// jmap_identity_aliases rows are removed by the ON DELETE
		// CASCADE foreign key (REQ-IDENT-01, re #387); no explicit
		// DELETE is needed here.
		res, err := tx.ExecContext(ctx,
			`DELETE FROM jmap_identities WHERE id = ?`, id)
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

// PrincipalOwnsIdentityAlias reports whether addr matches an alias
// (never the primary address) of some identity owned by principalID
// (REQ-IDENT-01, re #387). Matching is case-insensitive.
func (m *metadata) PrincipalOwnsIdentityAlias(ctx context.Context, principalID store.PrincipalID, addr string) (string, bool, error) {
	var identityID string
	err := m.s.db.QueryRowContext(ctx,
		`SELECT identity_id FROM jmap_identity_aliases
		  WHERE principal_id = ? AND lower(address) = lower(?)
		  LIMIT 1`,
		int64(principalID), addr).Scan(&identityID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, mapErr(err)
	}
	return identityID, true, nil
}

// SetDefaultJMAPIdentity enforces the single-default invariant
// (REQ-IDENT-70): one transaction clears is_default on every row owned
// by principalID, then sets it on the chosen overlay row. The
// synthesised default's wire id ("default") leaves every row cleared,
// which makes the synthesised default the principal's default.
func (m *metadata) SetDefaultJMAPIdentity(ctx context.Context, principalID store.PrincipalID, identityID string) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		if identityID != "default" {
			var ownerID int64
			err := tx.QueryRowContext(ctx,
				`SELECT principal_id FROM jmap_identities WHERE id = ?`,
				identityID).Scan(&ownerID)
			if errors.Is(err, sql.ErrNoRows) {
				return store.ErrNotFound
			}
			if err != nil {
				return mapErr(err)
			}
			if store.PrincipalID(ownerID) != principalID {
				return store.ErrNotFound
			}
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE jmap_identities SET is_default = 0 WHERE principal_id = ?`,
			int64(principalID)); err != nil {
			return mapErr(err)
		}
		if identityID == "default" {
			return nil
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE jmap_identities SET is_default = 1 WHERE id = ?`,
			identityID)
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

// -- LLM categorisation (REQ-FILT-200..221) --------------------------

// defaultCategorySet matches the documented Gmail-style seed
// (REQ-FILT-201/210). Kept here instead of the categorise package so
// the store can seed the row on first read without pulling a
// higher-level dependency.
var defaultCategorySet = []store.CategoryDef{
	{Name: "primary", Description: "Personal correspondence and important messages from people you know."},
	{Name: "social", Description: "Messages from social networks and dating sites."},
	{Name: "promotions", Description: "Marketing emails, offers, deals, newsletters."},
	{Name: "updates", Description: "Receipts, confirmations, statements, account notices."},
	{Name: "forums", Description: "Mailing-list digests, online community discussions."},
}

// defaultCategorisationPrompt is the seeded system prompt (REQ-FILT-211).
// The prompt is the single source of truth for the category vocabulary;
// the LLM enumerates categories in every response (REQ-FILT-215).
// Must stay in sync with categorise.DefaultPrompt in internal/categorise/prompt.go.
const defaultCategorisationPrompt = `You are an email-categorisation assistant. Classify the message into one of the following categories:

- primary: Direct correspondence and important messages from people you know, plus anything that does not fit the categories below.
- social: Notifications and messages from social networks, dating sites, and messaging apps.
- promotions: Marketing emails, deals, offers, coupons, and newsletters from retailers or services.
- updates: Automated notifications — receipts, statements, confirmations, package tracking, and account alerts.
- forums: Mailing-list discussions, online community threads, and group digests.

Respond ONLY with a JSON object of the shape {"categories":["primary","social","promotions","updates","forums"],"assigned":"<name>"} where:
- "categories" lists every category defined above (always all five, in the order listed).
- "assigned" is the single category name that best fits this message, or null if no category fits.
Do not include any other text.`

func (m *metadata) GetCategorisationConfig(ctx context.Context, pid store.PrincipalID) (store.CategorisationConfig, error) {
	cfg, found, err := m.readCategorisationRow(ctx, pid)
	if err != nil {
		return store.CategorisationConfig{}, err
	}
	if found {
		return cfg, nil
	}
	// Seed the defaults. The seed write is best-effort: a backend
	// error here returns the in-memory defaults so the pipeline can
	// run on stock configuration.
	seed := store.CategorisationConfig{
		PrincipalID: pid,
		Prompt:      defaultCategorisationPrompt,
		CategorySet: append([]store.CategoryDef(nil), defaultCategorySet...),
		TimeoutSec:  5,
		Enabled:     true,
	}
	_ = m.UpdateCategorisationConfig(ctx, seed)
	cfg2, found2, err := m.readCategorisationRow(ctx, pid)
	if err != nil || !found2 {
		seed.UpdatedAtUs = usMicros(m.s.clock.Now().UTC())
		return seed, nil
	}
	return cfg2, nil
}

// readCategorisationRow returns the row for pid; the bool reports
// whether a row was found. A backend error is reported separately;
// "row absent" is not an error.
func (m *metadata) readCategorisationRow(ctx context.Context, pid store.PrincipalID) (store.CategorisationConfig, bool, error) {
	var (
		prompt                string
		guardrail             string
		categorySetJSON       []byte
		derivedCategoriesJSON sql.NullString
		derivedEpoch          int64
		senderRulesJSON       sql.NullString
		endpointURL           sql.NullString
		model                 sql.NullString
		apiKeyEnv             sql.NullString
		timeoutSec            int64
		enabled               int64
		updatedAtUs           int64
	)
	err := m.s.db.QueryRowContext(ctx, `
		SELECT prompt, guardrail, category_set_json, derived_categories_json,
		       derived_categories_epoch, sender_rules_json,
		       endpoint_url, model, api_key_env,
		       timeout_sec, enabled, updated_at_us
		  FROM jmap_categorisation_config
		 WHERE principal_id = ?`, int64(pid)).Scan(
		&prompt, &guardrail, &categorySetJSON, &derivedCategoriesJSON,
		&derivedEpoch, &senderRulesJSON,
		&endpointURL, &model, &apiKeyEnv,
		&timeoutSec, &enabled, &updatedAtUs)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.CategorisationConfig{}, false, nil
		}
		return store.CategorisationConfig{}, false, mapErr(err)
	}
	cfg := store.CategorisationConfig{
		PrincipalID:            pid,
		Prompt:                 prompt,
		Guardrail:              guardrail,
		TimeoutSec:             int(timeoutSec),
		Enabled:                enabled != 0,
		UpdatedAtUs:            updatedAtUs,
		DerivedCategoriesEpoch: derivedEpoch,
	}
	if len(categorySetJSON) > 0 {
		if err := json.Unmarshal(categorySetJSON, &cfg.CategorySet); err != nil {
			return store.CategorisationConfig{}, false, fmt.Errorf("storesqlite: decode category_set_json: %w", err)
		}
	}
	if derivedCategoriesJSON.Valid && derivedCategoriesJSON.String != "" {
		if err := json.Unmarshal([]byte(derivedCategoriesJSON.String), &cfg.DerivedCategories); err != nil {
			return store.CategorisationConfig{}, false, fmt.Errorf("storesqlite: decode derived_categories_json: %w", err)
		}
	}
	if senderRulesJSON.Valid && senderRulesJSON.String != "" {
		if err := json.Unmarshal([]byte(senderRulesJSON.String), &cfg.SenderRules); err != nil {
			return store.CategorisationConfig{}, false, fmt.Errorf("storesqlite: decode sender_rules_json: %w", err)
		}
	}
	if endpointURL.Valid {
		v := endpointURL.String
		cfg.Endpoint = &v
	}
	if model.Valid {
		v := model.String
		cfg.Model = &v
	}
	if apiKeyEnv.Valid {
		v := apiKeyEnv.String
		cfg.APIKeyEnv = &v
	}
	return cfg, true, nil
}

func (m *metadata) UpdateCategorisationConfig(ctx context.Context, cfg store.CategorisationConfig) error {
	now := m.s.clock.Now().UTC()
	if cfg.CategorySet == nil {
		cfg.CategorySet = []store.CategoryDef{}
	}
	js, err := json.Marshal(cfg.CategorySet)
	if err != nil {
		return fmt.Errorf("storesqlite: encode category_set_json: %w", err)
	}
	timeoutSec := cfg.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 5
	}
	return m.runTx(ctx, func(tx *sql.Tx) error {
		// When the caller updates the prompt, clear derived_categories_json
		// so the next classifier call refills it (REQ-FILT-217), and bump
		// the epoch so any in-flight classifier call with the old epoch
		// cannot overwrite the NULL via SetDerivedCategories.
		var storedPrompt sql.NullString
		var storedEpoch int64
		_ = tx.QueryRowContext(ctx,
			`SELECT prompt, derived_categories_epoch FROM jmap_categorisation_config WHERE principal_id = ?`,
			int64(cfg.PrincipalID)).Scan(&storedPrompt, &storedEpoch)
		promptChanged := !storedPrompt.Valid || storedPrompt.String != cfg.Prompt
		// Only persist the caller-supplied DerivedCategories when the prompt
		// has NOT changed; a prompt change always wins and clears them.
		var derivedJSON any
		newEpoch := storedEpoch
		if promptChanged {
			// Increment the epoch so SetDerivedCategories calls that read
			// the previous epoch become no-ops.
			newEpoch = storedEpoch + 1
		} else if len(cfg.DerivedCategories) > 0 {
			b, jerr := json.Marshal(cfg.DerivedCategories)
			if jerr != nil {
				return fmt.Errorf("storesqlite: encode derived_categories_json: %w", jerr)
			}
			derivedJSON = string(b)
		}
		// derivedJSON is nil → SQL NULL (clears the column).
		var rulesJSON any
		if len(cfg.SenderRules) > 0 {
			b, jerr := json.Marshal(cfg.SenderRules)
			if jerr != nil {
				return fmt.Errorf("storesqlite: encode sender_rules_json: %w", jerr)
			}
			rulesJSON = string(b)
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO jmap_categorisation_config
			  (principal_id, prompt, guardrail, category_set_json, derived_categories_json,
			   derived_categories_epoch, sender_rules_json,
			   endpoint_url, model, api_key_env, timeout_sec, enabled, updated_at_us)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(principal_id) DO UPDATE SET
			  prompt = excluded.prompt,
			  guardrail = excluded.guardrail,
			  category_set_json = excluded.category_set_json,
			  derived_categories_json = excluded.derived_categories_json,
			  derived_categories_epoch = excluded.derived_categories_epoch,
			  sender_rules_json = excluded.sender_rules_json,
			  endpoint_url = excluded.endpoint_url,
			  model = excluded.model,
			  api_key_env = excluded.api_key_env,
			  timeout_sec = excluded.timeout_sec,
			  enabled = excluded.enabled,
			  updated_at_us = excluded.updated_at_us`,
			int64(cfg.PrincipalID), cfg.Prompt, cfg.Guardrail, js, derivedJSON,
			newEpoch, rulesJSON,
			nullStringPtr(cfg.Endpoint), nullStringPtr(cfg.Model), nullStringPtr(cfg.APIKeyEnv),
			int64(timeoutSec), boolToInt(cfg.Enabled), usMicros(now))
		return mapErr(err)
	})
}

// SetDerivedCategories updates only the derived_categories_json column for
// pid (REQ-FILT-217). The row must already exist (seeded by
// GetCategorisationConfig). A non-existent row is a no-op (the next
// GetCategorisationConfig call will seed it and the categoriser will refill
// DerivedCategories on the following delivery).
//
// expectedEpoch guards against stale writes: the UPDATE only proceeds when
// the stored derived_categories_epoch matches expectedEpoch. Returns true
// when the row was updated, false when the epoch guard rejected the write
// (prompt changed under us — normal, not an error).
//
// When the row is updated, the same transaction ensures a label mailbox
// exists for every entry in cats (issue #406, ADR-0004): "a category is a
// label" only holds once the categoriser's derived set actually has a
// backing Mailbox to carry a disposition and priority. An existing
// mailbox of that name is adopted untouched — its disposition and
// priority (whether left at the default or since changed by the user)
// are never rewritten by a recompute. A newly created label defaults to
// MailboxDispositionPinned with the next dense priority rank, appended
// after the principal's existing ranked labels. A category absent from a
// later cats slice is not touched here — its label and disposition stay
// exactly as they are.
func (m *metadata) SetDerivedCategories(ctx context.Context, pid store.PrincipalID, categories []string, expectedEpoch int64) (bool, error) {
	cats := sanitiseDerivedCategories(categories)
	var derivedJSON any
	if len(cats) > 0 {
		b, err := json.Marshal(cats)
		if err != nil {
			return false, fmt.Errorf("storesqlite: encode derived_categories_json: %w", err)
		}
		derivedJSON = string(b)
	}
	var updated bool
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE jmap_categorisation_config
			    SET derived_categories_json = ?
			  WHERE principal_id = ?
			    AND derived_categories_epoch = ?`,
			derivedJSON, int64(pid), expectedEpoch)
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		updated = n > 0
		if !updated {
			return nil
		}
		return ensureCategoryLabelMailboxes(ctx, tx, m.s.clock.Now().UTC(), m.s.randReader, pid, cats)
	})
	return updated, err
}

// ensureCategoryLabelMailboxes ensures a label mailbox exists for every
// name in cats, in the same transaction as the derived_categories_json
// write that names them (issue #406). Names already backed by a mailbox
// (any disposition, any priority — adopted from a prior recompute or
// hand-created by the user) are left untouched. A name with no mailbox
// yet gets one created with MailboxDispositionPinned and the next dense
// priority rank after the principal's current ranked labels, in cats
// order, so the standard set's tabs come up pinned and densely ordered
// the first time a principal's mail is categorised.
func ensureCategoryLabelMailboxes(ctx context.Context, tx *sql.Tx, now time.Time, randReader io.Reader, pid store.PrincipalID, cats []string) error {
	if len(cats) == 0 {
		return nil
	}
	var nextRank int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM mailboxes WHERE principal_id = ? AND priority IS NOT NULL`,
		int64(pid)).Scan(&nextRank); err != nil {
		return mapErr(err)
	}
	seen := make(map[string]bool, len(cats))
	for _, name := range cats {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		var exists int64
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM mailboxes WHERE principal_id = ? AND name = ?`,
			int64(pid), name).Scan(&exists); err != nil {
			return mapErr(err)
		}
		if exists > 0 {
			continue
		}
		uidValidity := newUIDValidity(now, randReader)
		res, err := tx.ExecContext(ctx, `
			INSERT INTO mailboxes (principal_id, parent_id, name, attributes, uidvalidity,
			  uidnext, highest_modseq, created_at_us, updated_at_us, color_hex, sort_order,
			  disposition, priority)
			VALUES (?, 0, ?, 0, ?, 1, 0, ?, ?, NULL, 0, ?, ?)`,
			int64(pid), name, int64(uidValidity), usMicros(now), usMicros(now),
			string(store.MailboxDispositionPinned), nextRank)
		if err != nil {
			return fmt.Errorf("storesqlite: category label mailbox %q: %w", name, mapErr(err))
		}
		id, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("storesqlite: last insert id: %w", err)
		}
		if err := appendStateChange(ctx, tx, pid, store.EntityKindMailbox, uint64(id), 0,
			store.ChangeOpCreated, now); err != nil {
			return err
		}
		nextRank++
	}
	return nil
}

// EnsureCategoryLabelMailboxes runs ensureCategoryLabelMailboxes in its own
// transaction, independent of any derived_categories_json write (issue
// #406). See store.Metadata.EnsureCategoryLabelMailboxes for the contract:
// this is the heal path callers run on every classification, changed or
// not, so a principal whose persisted derived-categories row pre-dates the
// label-mailbox feature still gets its mailboxes on the next classified
// message rather than only on the next change.
//
// The steady state -- every derived category already has a label
// mailbox -- is checked with a plain read on m.s.db first, outside any
// transaction. Only when that read finds a missing name does this open
// the write transaction (runTx, the global writer mutex, BEGIN
// IMMEDIATE), so the common case of a classifier repeatedly returning
// the same category set costs one read per message, not one write
// transaction.
func (m *metadata) EnsureCategoryLabelMailboxes(ctx context.Context, pid store.PrincipalID, categories []string) error {
	cats := sanitiseDerivedCategories(categories)
	if len(cats) == 0 {
		return nil
	}
	complete, err := categoryLabelMailboxesComplete(ctx, m.s.db, pid, cats)
	if err != nil {
		return err
	}
	if complete {
		return nil
	}
	return m.runTx(ctx, func(tx *sql.Tx) error {
		return ensureCategoryLabelMailboxes(ctx, tx, m.s.clock.Now().UTC(), m.s.randReader, pid, cats)
	})
}

// categoryLabelMailboxesComplete reports whether every name in cats
// already has a backing mailbox for pid, via a plain read on q (either
// *sql.DB or *sql.Tx). It is the read-only fast path EnsureCategoryLabel
// Mailboxes uses to skip opening a write transaction when there is
// nothing to create.
func categoryLabelMailboxesComplete(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, pid store.PrincipalID, cats []string) (bool, error) {
	want := make(map[string]bool, len(cats))
	for _, name := range cats {
		if name != "" {
			want[name] = true
		}
	}
	if len(want) == 0 {
		return true, nil
	}
	placeholders := make([]string, 0, len(want))
	args := make([]any, 0, len(want)+1)
	args = append(args, int64(pid))
	for name := range want {
		placeholders = append(placeholders, "?")
		args = append(args, name)
	}
	rows, err := q.QueryContext(ctx,
		`SELECT name FROM mailboxes WHERE principal_id = ? AND name IN (`+strings.Join(placeholders, ",")+`)`,
		args...)
	if err != nil {
		return false, mapErr(err)
	}
	defer rows.Close()
	found := 0
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, mapErr(err)
		}
		if want[name] {
			found++
		}
	}
	if err := rows.Err(); err != nil {
		return false, mapErr(err)
	}
	return found == len(want), nil
}

// sanitiseDerivedCategories enforces the per-entry and total bounds defined
// by store.MaxDerivedCategoryEntries and store.MaxDerivedCategoryNameBytes.
// Names are already lowercase ASCII when they arrive from the categoriser;
// this function provides a last-resort defence.
func sanitiseDerivedCategories(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, name := range in {
		if len(out) >= store.MaxDerivedCategoryEntries {
			break
		}
		if len(name) > store.MaxDerivedCategoryNameBytes {
			name = name[:store.MaxDerivedCategoryNameBytes]
		}
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}

// -- LLM classification records (REQ-FILT-66 / REQ-FILT-216) ----------

// SetLLMClassification persists rec and, when rec carries a category
// assignment, best-effort ensures the principal's derived category set
// (and its backing label mailboxes, issue #406) reflects the
// principal's configured category vocabulary. This is the hook for the
// live mail.classify plugin delivery path (internal/protosmtp, the
// IMAP-import adapter, and the admin spam-reclassify/apply-verdicts
// batch tools): none of those callers make the direct
// SetDerivedCategories call internal/categorise's HTTP-LLM flow makes,
// so without this hook a category assigned by the plugin path would
// never get a backing Mailbox. See ensureDerivedCategoryFromAssignment.
func (m *metadata) SetLLMClassification(ctx context.Context, rec store.LLMClassificationRecord) error {
	spamSignalsJSON, err := marshalOptStringList(rec.SpamSignals)
	if err != nil {
		return fmt.Errorf("storesqlite: encode spam_signals_json: %w", err)
	}
	hamSignalsJSON, err := marshalOptStringList(rec.HamSignals)
	if err != nil {
		return fmt.Errorf("storesqlite: encode spam_ham_signals_json: %w", err)
	}
	err = m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO llm_classifications
			  (message_id, principal_id,
			   spam_verdict, spam_confidence, spam_reason,
			   spam_prompt_applied, spam_model, spam_classified_at_us,
			   delivery_override,
			   spam_signals_json, spam_ham_signals_json, spam_inconsistent,
			   spam_model_verdict, spam_decisive_signal_match,
			   category_assigned, category_prompt_applied,
			   category_model, category_classified_at_us)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(message_id) DO UPDATE SET
			  spam_verdict             = COALESCE(excluded.spam_verdict, spam_verdict),
			  spam_confidence          = COALESCE(excluded.spam_confidence, spam_confidence),
			  spam_reason              = COALESCE(excluded.spam_reason, spam_reason),
			  spam_prompt_applied      = COALESCE(excluded.spam_prompt_applied, spam_prompt_applied),
			  spam_model               = COALESCE(excluded.spam_model, spam_model),
			  spam_classified_at_us    = COALESCE(excluded.spam_classified_at_us, spam_classified_at_us),
			  delivery_override        = COALESCE(excluded.delivery_override, delivery_override),
			  spam_signals_json        = COALESCE(excluded.spam_signals_json, spam_signals_json),
			  spam_ham_signals_json    = COALESCE(excluded.spam_ham_signals_json, spam_ham_signals_json),
			  spam_inconsistent        = COALESCE(excluded.spam_inconsistent, spam_inconsistent),
			  spam_model_verdict       = COALESCE(excluded.spam_model_verdict, spam_model_verdict),
			  spam_decisive_signal_match = COALESCE(excluded.spam_decisive_signal_match, spam_decisive_signal_match),
			  category_assigned        = COALESCE(excluded.category_assigned, category_assigned),
			  category_prompt_applied  = COALESCE(excluded.category_prompt_applied, category_prompt_applied),
			  category_model           = COALESCE(excluded.category_model, category_model),
			  category_classified_at_us = COALESCE(excluded.category_classified_at_us, category_classified_at_us)`,
			int64(rec.MessageID), int64(rec.PrincipalID),
			rec.SpamVerdict, rec.SpamConfidence, rec.SpamReason,
			rec.SpamPromptApplied, rec.SpamModel, optTimeToUs(rec.SpamClassifiedAt),
			rec.SpamDeliveryOverride,
			spamSignalsJSON, hamSignalsJSON, optBoolToInt64(rec.SpamInconsistent),
			rec.SpamModelVerdict, rec.SpamDecisiveSignalMatch,
			rec.CategoryAssigned, rec.CategoryPromptApplied,
			rec.CategoryModel, optTimeToUs(rec.CategoryClassifiedAt))
		return mapErr(err)
	})
	if err != nil {
		return err
	}
	if rec.CategoryAssigned != nil && *rec.CategoryAssigned != "" {
		m.ensureDerivedCategoryFromAssignment(ctx, rec.PrincipalID, *rec.CategoryAssigned)
	}
	return nil
}

// ensureDerivedCategoryFromAssignment is the best-effort follow-up
// SetLLMClassification runs when rec carries a category assignment
// (issue #406): it loads the principal's configured category
// vocabulary (CategorisationConfig.CategorySet, falling back to just
// the assigned name when the vocabulary is empty) and always runs the
// label-mailbox heal for that vocabulary via EnsureCategoryLabelMailboxes,
// whether or not it matches the persisted DerivedCategories -- a
// principal whose persisted set already equals the steady-state
// vocabulary (every row written before this heal existed) still gets
// its mailboxes this way. It calls SetDerivedCategories -- which runs
// the same mailbox rule inside the write that also updates
// derived_categories_json -- only when the vocabulary actually differs
// from what is persisted, so an unchanged vocabulary does not bump the
// epoch or rewrite the column for no reason. Errors are swallowed: this
// is supplementary state that self-heals on the next classified
// message, matching the existing best-effort seed write in
// GetCategorisationConfig, and must never turn a successful
// classification-record write into a caller-visible failure. A failed
// heal is still logged at warn level (via m.s.logger, nil-safe) so a
// broken store is visible instead of silently discarded.
func (m *metadata) ensureDerivedCategoryFromAssignment(ctx context.Context, pid store.PrincipalID, assigned string) {
	cfg, err := m.GetCategorisationConfig(ctx, pid)
	if err != nil {
		if m.s.logger != nil {
			m.s.logger.Warn("storesqlite: category label mailbox heal: load config failed",
				"principal_id", int64(pid), "err", err.Error())
		}
		return
	}
	names := make([]string, 0, len(cfg.CategorySet)+1)
	seen := make(map[string]bool, len(cfg.CategorySet)+1)
	for _, c := range cfg.CategorySet {
		if c.Name == "" || seen[c.Name] {
			continue
		}
		seen[c.Name] = true
		names = append(names, c.Name)
	}
	if !seen[assigned] {
		names = append(names, assigned)
	}
	if len(names) == 0 {
		return
	}
	if stringSliceEqualSQ(names, cfg.DerivedCategories) {
		if err := m.EnsureCategoryLabelMailboxes(ctx, pid, names); err != nil && m.s.logger != nil {
			m.s.logger.Warn("storesqlite: category label mailbox heal failed",
				"principal_id", int64(pid), "err", err.Error())
		}
		return
	}
	if _, err := m.SetDerivedCategories(ctx, pid, names, cfg.DerivedCategoriesEpoch); err != nil && m.s.logger != nil {
		m.s.logger.Warn("storesqlite: category label mailbox heal via SetDerivedCategories failed",
			"principal_id", int64(pid), "err", err.Error())
	}
}

// stringSliceEqualSQ reports whether a and b are element-wise equal.
func stringSliceEqualSQ(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// CorrectLLMClassificationVerdict implements store.Metadata (re #396,
// third round repair path): a direct UPDATE, not an upsert, since
// SetLLMClassification's COALESCE-on-NULL semantics can never null a
// previously-set spam_model_verdict back out.
func (m *metadata) CorrectLLMClassificationVerdict(ctx context.Context, msgID store.MessageID, verdict string) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE llm_classifications
			   SET spam_verdict = ?, spam_model_verdict = NULL, spam_decisive_signal_match = NULL
			 WHERE message_id = ?`,
			verdict, int64(msgID))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: CorrectLLMClassificationVerdict rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

// marshalOptStringList JSON-encodes list into a *string for a nullable
// TEXT column, matching the pattern jmap_categorisation_config.derived_
// categories_json already uses: a nil or empty list stores SQL NULL
// (COALESCE in the upsert then leaves any existing value alone) rather
// than the literal "[]", so an unset field never clobbers the other
// backend's or a prior run's data with an ON CONFLICT update.
func marshalOptStringList(list *[]string) (*string, error) {
	if list == nil || len(*list) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(*list)
	if err != nil {
		return nil, err
	}
	s := string(b)
	return &s, nil
}

// optBoolToInt64 converts the SpamInconsistent tri-state (nil = "no spam
// sub-record in this call", non-nil = the determination) into a nullable
// INTEGER bind value, mirroring boolToInt/nullable's pattern elsewhere in
// this package for a *bool store field backed by a nullable column.
func optBoolToInt64(b *bool) any {
	if b == nil {
		return nil
	}
	if *b {
		return int64(1)
	}
	return int64(0)
}

// optInt64ToBool is optBoolToInt64's inverse for a scanned
// sql.NullInt64.
func optInt64ToBool(v sql.NullInt64) *bool {
	if !v.Valid {
		return nil
	}
	b := v.Int64 != 0
	return &b
}

// unmarshalOptStringList decodes a nullable JSON-array-of-string TEXT
// column back into *[]string. Returns (nil, nil) for a NULL/empty column.
func unmarshalOptStringList(s sql.NullString) (*[]string, error) {
	if !s.Valid || s.String == "" {
		return nil, nil
	}
	var list []string
	if err := json.Unmarshal([]byte(s.String), &list); err != nil {
		return nil, err
	}
	return &list, nil
}

func (m *metadata) GetLLMClassification(ctx context.Context, msgID store.MessageID) (store.LLMClassificationRecord, error) {
	recs, err := m.BatchGetLLMClassifications(ctx, []store.MessageID{msgID})
	if err != nil {
		return store.LLMClassificationRecord{}, err
	}
	r, ok := recs[msgID]
	if !ok {
		return store.LLMClassificationRecord{}, store.ErrNotFound
	}
	return r, nil
}

func (m *metadata) BatchGetLLMClassifications(ctx context.Context, msgIDs []store.MessageID) (map[store.MessageID]store.LLMClassificationRecord, error) {
	if len(msgIDs) == 0 {
		return map[store.MessageID]store.LLMClassificationRecord{}, nil
	}
	args := make([]any, len(msgIDs))
	ph := make([]string, len(msgIDs))
	for i, id := range msgIDs {
		args[i] = int64(id)
		ph[i] = "?"
	}
	q := `SELECT message_id, principal_id,
		     spam_verdict, spam_confidence, spam_reason,
		     spam_prompt_applied, spam_model, spam_classified_at_us,
		     delivery_override,
		     spam_signals_json, spam_ham_signals_json, spam_inconsistent,
		     spam_model_verdict, spam_decisive_signal_match,
		     category_assigned, category_prompt_applied,
		     category_model, category_classified_at_us
		  FROM llm_classifications
		 WHERE message_id IN (` + strings.Join(ph, ",") + `)`
	rows, err := m.s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := make(map[store.MessageID]store.LLMClassificationRecord, len(msgIDs))
	for rows.Next() {
		var (
			msgID, pidInt           int64
			spamVerdict             sql.NullString
			spamConfidence          sql.NullFloat64
			spamReason              sql.NullString
			spamPromptApplied       sql.NullString
			spamModel               sql.NullString
			spamClassifiedAtUs      sql.NullInt64
			deliveryOverride        sql.NullString
			spamSignalsJSON         sql.NullString
			spamHamSignalsJSON      sql.NullString
			spamInconsistent        sql.NullInt64
			spamModelVerdict        sql.NullString
			spamDecisiveSignalMatch sql.NullString
			categoryAssigned        sql.NullString
			categoryPromptApplied   sql.NullString
			categoryModel           sql.NullString
			categoryClassifiedAtUs  sql.NullInt64
		)
		if err := rows.Scan(&msgID, &pidInt,
			&spamVerdict, &spamConfidence, &spamReason,
			&spamPromptApplied, &spamModel, &spamClassifiedAtUs,
			&deliveryOverride,
			&spamSignalsJSON, &spamHamSignalsJSON, &spamInconsistent,
			&spamModelVerdict, &spamDecisiveSignalMatch,
			&categoryAssigned, &categoryPromptApplied,
			&categoryModel, &categoryClassifiedAtUs); err != nil {
			return nil, mapErr(err)
		}
		rec := store.LLMClassificationRecord{
			MessageID:   store.MessageID(msgID),
			PrincipalID: store.PrincipalID(pidInt),
		}
		if sl, err := unmarshalOptStringList(spamSignalsJSON); err != nil {
			return nil, fmt.Errorf("storesqlite: decode spam_signals_json for message %d: %w", msgID, err)
		} else {
			rec.SpamSignals = sl
		}
		if sl, err := unmarshalOptStringList(spamHamSignalsJSON); err != nil {
			return nil, fmt.Errorf("storesqlite: decode spam_ham_signals_json for message %d: %w", msgID, err)
		} else {
			rec.HamSignals = sl
		}
		rec.SpamInconsistent = optInt64ToBool(spamInconsistent)
		if spamModelVerdict.Valid {
			v := spamModelVerdict.String
			rec.SpamModelVerdict = &v
		}
		if spamDecisiveSignalMatch.Valid {
			v := spamDecisiveSignalMatch.String
			rec.SpamDecisiveSignalMatch = &v
		}
		if spamVerdict.Valid {
			v := spamVerdict.String
			rec.SpamVerdict = &v
		}
		if spamConfidence.Valid {
			v := spamConfidence.Float64
			rec.SpamConfidence = &v
		}
		if spamReason.Valid {
			v := spamReason.String
			rec.SpamReason = &v
		}
		if spamPromptApplied.Valid {
			v := spamPromptApplied.String
			rec.SpamPromptApplied = &v
		}
		if spamModel.Valid {
			v := spamModel.String
			rec.SpamModel = &v
		}
		if spamClassifiedAtUs.Valid {
			t := fromMicros(spamClassifiedAtUs.Int64)
			rec.SpamClassifiedAt = &t
		}
		if deliveryOverride.Valid {
			v := deliveryOverride.String
			rec.SpamDeliveryOverride = &v
		}
		if categoryAssigned.Valid {
			v := categoryAssigned.String
			rec.CategoryAssigned = &v
		}
		if categoryPromptApplied.Valid {
			v := categoryPromptApplied.String
			rec.CategoryPromptApplied = &v
		}
		if categoryModel.Valid {
			v := categoryModel.String
			rec.CategoryModel = &v
		}
		if categoryClassifiedAtUs.Valid {
			t := fromMicros(categoryClassifiedAtUs.Int64)
			rec.CategoryClassifiedAt = &t
		}
		out[store.MessageID(msgID)] = rec
	}
	return out, mapErr(rows.Err())
}

// optTimeToUs converts an optional *time.Time to a nullable int64 (Unix
// micros) for SQL binding. Nil input → nil (SQL NULL).
func optTimeToUs(t *time.Time) any {
	if t == nil {
		return nil
	}
	return usMicros(*t)
}

// nullStringPtr converts an optional string into a value suitable for
// sql binding: nil pointer → SQL NULL, non-nil → the bare string.
func nullStringPtr(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

// ListAdminSubmissions returns the submissions of all principals, newest
// first (REQ-ADM-306).
func (m *metadata) ListAdminSubmissions(ctx context.Context, filter store.AdminSubmissionFilter) ([]store.EmailSubmissionRow, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	var where []string
	var args []any
	bind := func(v any) string {
		args = append(args, v)
		return "?"
	}
	if !filter.DateFrom.IsZero() {
		where = append(where, "created_at_us >= "+bind(usMicros(filter.DateFrom)))
	}
	if !filter.DateTo.IsZero() {
		where = append(where, "created_at_us < "+bind(usMicros(filter.DateTo)))
	}
	if len(filter.EmailIDs) > 0 {
		ids := make([]string, len(filter.EmailIDs))
		for i, id := range filter.EmailIDs {
			ids[i] = bind(int64(id))
		}
		where = append(where, "email_id IN ("+strings.Join(ids, ",")+")")
	}
	switch {
	case filter.BeforeUs != 0 && filter.BeforeID != "":
		us := bind(filter.BeforeUs)
		where = append(where, "(created_at_us, id) < ("+us+", "+bind(filter.BeforeID)+")")
	case filter.BeforeUs != 0:
		where = append(where, "created_at_us < "+bind(filter.BeforeUs))
	}
	q := `SELECT ` + emailSubmissionSelectColumns + ` FROM jmap_email_submissions`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY created_at_us DESC, id DESC LIMIT " + bind(limit)
	rows, err := m.s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.EmailSubmissionRow
	for rows.Next() {
		r, err := scanEmailSubmission(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
