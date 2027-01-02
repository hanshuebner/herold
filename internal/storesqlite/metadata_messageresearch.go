package storesqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/hanshuebner/herold/internal/store"
)

// This file implements store.Metadata.SearchAdminMessages for the SQLite
// backend (REQ-ADM-306, re #143).
//
// The query joins messages, principals (for domain scope), and
// llm_classifications (LEFT JOIN for spam verdict). Every mailbox a
// returned message currently sits in is fetched in a second, batched
// query (loadAdminMessageMailboxes) and used to derive
// AdminMessageHit.Mailboxes / MailboxName / IsJunk (maintainer finding
// #1, 2026-09-09: a message can sit in several mailboxes at once, and a
// single name/flag pair misrepresents that). No body content or subject
// text is ever returned. The MailboxAttrJunk bit value (16) is the iota
// ordinal from store.MailboxAttrJunk in types.go.

const mailboxAttrJunkBit = 16 // store.MailboxAttrJunk = 1 << 4

// sentCopyExcluded leaves out the copy of a submitted message. A message
// that delivery stored stays, also when a submission names it.
const sentCopyExcluded = `NOT (m.ingest_source <> 'smtp' AND m.delivery_disposition = ''
	AND EXISTS (SELECT 1 FROM jmap_email_submissions s
	             WHERE s.email_id = m.id AND s.principal_id = m.principal_id))`

func (m *metadata) SearchAdminMessages(ctx context.Context, filter store.AdminMessageFilter) ([]store.AdminMessageHit, error) {
	// Fail closed: non-nil empty Domains means no access (REQ-ADM-307).
	if filter.Domains != nil && len(filter.Domains) == 0 {
		return nil, nil
	}

	limit := filter.Limit
	switch {
	case limit <= 0:
		limit = 100
	case limit > 1000:
		limit = 1000
	}

	var conds []string
	var args []any

	if filter.BeforeReceivedUs != 0 {
		conds = append(conds, "m.received_at_us < ?")
		args = append(args, filter.BeforeReceivedUs)
	}
	if !filter.DateFrom.IsZero() {
		conds = append(conds, "m.received_at_us >= ?")
		args = append(args, usMicros(filter.DateFrom))
	}
	if !filter.DateTo.IsZero() {
		conds = append(conds, "m.received_at_us < ?")
		args = append(args, usMicros(filter.DateTo))
	}
	if filter.Sender != "" {
		conds = append(conds, "lower(m.env_from) LIKE lower('%'||?||'%')")
		args = append(args, filter.Sender)
	}
	if filter.Recipient != "" {
		conds = append(conds, "lower(m.env_to) LIKE lower('%'||?||'%')")
		args = append(args, filter.Recipient)
	}
	if filter.MessageID != "" {
		conds = append(conds, "lower(m.env_message_id) = lower(?)")
		args = append(args, filter.MessageID)
	}
	if filter.ReferencesMessageID != "" {
		// Both env_in_reply_to and env_references store their Message-ID
		// tokens angle-bracketed (mailparse.splitMessageIDs keeps the
		// brackets; envelopeFromParsed only re-joins, never strips), and
		// either header can carry more than one token, so both sides use
		// the same bracketed-substring match.
		conds = append(conds, "(lower(m.env_in_reply_to) LIKE lower('%<'||?||'>%') OR lower(m.env_references) LIKE lower('%<'||?||'>%'))")
		args = append(args, filter.ReferencesMessageID, filter.ReferencesMessageID)
	}
	if len(filter.IDs) > 0 {
		ids := make([]string, len(filter.IDs))
		for i, id := range filter.IDs {
			ids[i] = "?"
			args = append(args, int64(id))
		}
		conds = append(conds, "m.id IN ("+strings.Join(ids, ",")+")")
	}
	if filter.ExcludeSentCopies {
		conds = append(conds, sentCopyExcluded)
	}
	if len(filter.Domains) > 0 {
		placeholders := make([]string, len(filter.Domains))
		for i, d := range filter.Domains {
			placeholders[i] = "?"
			args = append(args, strings.ToLower(d))
		}
		conds = append(conds,
			"lower(substr(p.canonical_email, instr(p.canonical_email, '@') + 1)) IN ("+
				strings.Join(placeholders, ",")+")")
	}

	var where string
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	args = append(args, limit)

	q := `
		SELECT
		    m.id,
		    m.principal_id,
		    m.received_at_us,
		    m.env_from,
		    m.env_to,
		    m.env_cc,
		    m.env_bcc,
		    m.env_reply_to,
		    m.env_message_id,
		    m.env_in_reply_to,
		    m.env_references,
		    m.env_date_us,
		    lc.spam_verdict,
		    lc.spam_confidence,
		    lc.spam_reason,
		    m.delivery_disposition,
		    m.ingest_source,
		    m.ingest_source_ref
		FROM messages m
		JOIN principals p ON p.id = m.principal_id
		LEFT JOIN llm_classifications lc ON lc.message_id = m.id` +
		where + `
		ORDER BY m.received_at_us DESC, m.id DESC
		LIMIT ?`

	rows, err := m.s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("storesqlite: SearchAdminMessages: %w", mapErr(err))
	}
	defer rows.Close()

	var out []store.AdminMessageHit
	for rows.Next() {
		hit, err := scanAdminMessageHit(rows)
		if err != nil {
			return nil, fmt.Errorf("storesqlite: SearchAdminMessages scan: %w", err)
		}
		out = append(out, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storesqlite: SearchAdminMessages rows: %w", mapErr(err))
	}

	if err := m.loadAdminMessageMailboxes(ctx, out); err != nil {
		return nil, fmt.Errorf("storesqlite: SearchAdminMessages mailboxes: %w", err)
	}
	return out, nil
}

// loadAdminMessageMailboxes batch-fetches every mailbox each hit's
// message currently sits in and populates Mailboxes (ordered by name)
// plus the MailboxName/IsJunk compatibility fields derived from it.
func (m *metadata) loadAdminMessageMailboxes(ctx context.Context, hits []store.AdminMessageHit) error {
	if len(hits) == 0 {
		return nil
	}
	placeholders := make([]string, len(hits))
	args := make([]any, len(hits))
	idx := make(map[store.MessageID]int, len(hits))
	for i, h := range hits {
		placeholders[i] = "?"
		args[i] = int64(h.MessageID)
		idx[h.MessageID] = i
	}
	q := `
		SELECT mm.message_id, mb.name, mb.attributes
		  FROM message_mailboxes mm
		  JOIN mailboxes mb ON mb.id = mm.mailbox_id
		 WHERE mm.message_id IN (` + strings.Join(placeholders, ",") + `)
		 ORDER BY mm.message_id, mb.name ASC`
	rows, err := m.s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return mapErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var msgID, attrs int64
		var name string
		if err := rows.Scan(&msgID, &name, &attrs); err != nil {
			return mapErr(err)
		}
		i, ok := idx[store.MessageID(msgID)]
		if !ok {
			continue
		}
		hits[i].Mailboxes = append(hits[i].Mailboxes, store.AdminMessageMailbox{
			Name:   name,
			IsJunk: attrs&mailboxAttrJunkBit != 0,
		})
	}
	if err := rows.Err(); err != nil {
		return mapErr(err)
	}
	for i := range hits {
		for _, mb := range hits[i].Mailboxes {
			if mb.IsJunk {
				hits[i].IsJunk = true
				break
			}
		}
		if len(hits[i].Mailboxes) > 0 {
			hits[i].MailboxName = hits[i].Mailboxes[0].Name
		}
	}
	return nil
}

// scanAdminMessageHit scans one row from the SearchAdminMessages query.
// Subject is never scanned -- SearchAdminMessages does not select
// env_subject (REQ-ADM-306, maintainer finding #4).
func scanAdminMessageHit(row interface {
	Scan(dest ...any) error
}) (store.AdminMessageHit, error) {
	var hit store.AdminMessageHit
	var id, pid, rcvUs, envDateUs int64
	var spamVerdict sql.NullString
	var spamConfidence sql.NullFloat64
	var spamReason sql.NullString
	var envCc, envBcc, envReplyTo, envInReplyTo, envReferences string
	var disposition string
	var ingestSource string
	err := row.Scan(
		&id, &pid, &rcvUs,
		&hit.Envelope.From,
		&hit.Envelope.To,
		&envCc, &envBcc, &envReplyTo,
		&hit.Envelope.MessageID,
		&envInReplyTo, &envReferences,
		&envDateUs,
		&spamVerdict,
		&spamConfidence,
		&spamReason,
		&disposition,
		&ingestSource,
		&hit.IngestSourceRef,
	)
	if err != nil {
		return store.AdminMessageHit{}, mapErr(err)
	}
	hit.MessageID = store.MessageID(id)
	hit.PrincipalID = store.PrincipalID(pid)
	hit.ReceivedAt = fromMicros(rcvUs)
	hit.Envelope.Cc = envCc
	hit.Envelope.Bcc = envBcc
	hit.Envelope.ReplyTo = envReplyTo
	hit.Envelope.InReplyTo = envInReplyTo
	hit.Envelope.References = envReferences
	hit.Envelope.Date = fromMicros(envDateUs)
	hit.Disposition = store.MessageDeliveryDisposition(disposition)
	hit.IngestSource = store.MessageIngestSource(ingestSource)
	if spamVerdict.Valid {
		s := spamVerdict.String
		hit.SpamVerdict = &s
	}
	if spamConfidence.Valid {
		c := spamConfidence.Float64
		hit.SpamConfidence = &c
	}
	if spamReason.Valid {
		r := spamReason.String
		hit.SpamReason = &r
	}
	return hit, nil
}
