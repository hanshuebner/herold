package storesqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/store/spamlogsql"
)

func (m *metadata) InsertSpamLog(ctx context.Context, e store.SpamLogEntry, mergeSince time.Time) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		id, outcome, verdict := int64(0), string(e.Outcome), e.Verdict
		var existing string
		if !mergeSince.IsZero() && e.MessageID != "" {
			err := tx.QueryRowContext(ctx, `
				SELECT id, outcome, verdict FROM spam_log
				 WHERE message_id_header = ? AND at_us >= ? AND source = ?
				   AND sender = ? AND subject = ?
				 ORDER BY at_us DESC LIMIT 1`,
				e.MessageID, usMicros(mergeSince), e.Source, e.Sender, e.Subject).
				Scan(&id, &existing, &verdict)
			if errors.Is(err, sql.ErrNoRows) {
				id, verdict = 0, e.Verdict
			} else if err != nil {
				return fmt.Errorf("storesqlite: InsertSpamLog: lookup: %w", mapErr(err))
			}
		}
		switch {
		case id == 0:
			if err := tx.QueryRowContext(ctx, `
				INSERT INTO spam_log (at_us, source, verdict, score, outcome, reason,
				  delivery_override, sender, sender_domain, subject, message_id_header)
				VALUES (?,?,?,?,?,?,?,?,?,?,?) RETURNING id`,
				usMicros(e.At), e.Source, e.Verdict, e.Score, outcome, e.Reason,
				e.DeliveryOverride, e.Sender, e.SenderDomain, e.Subject, e.MessageID).
				Scan(&id); err != nil {
				return fmt.Errorf("storesqlite: InsertSpamLog: %w", mapErr(err))
			}
		case e.Outcome.Rank() > store.SpamOutcome(existing).Rank():
			verdict = e.Verdict
			if _, err := tx.ExecContext(ctx, `
				UPDATE spam_log SET verdict = ?, score = ?, outcome = ?,
				       reason = ?, delivery_override = ? WHERE id = ?`,
				e.Verdict, e.Score, outcome, e.Reason, e.DeliveryOverride, id); err != nil {
				return fmt.Errorf("storesqlite: InsertSpamLog: merge: %w", mapErr(err))
			}
			if _, err := tx.ExecContext(ctx,
				`UPDATE spam_log_recipients SET is_spam = ? WHERE log_id = ?`,
				verdict == store.SpamVerdictSpam, id); err != nil {
				return fmt.Errorf("storesqlite: InsertSpamLog: merge recipients: %w", mapErr(err))
			}
		}
		for _, rcpt := range e.Recipients {
			// A merged record keeps its own time on every recipient row.
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO spam_log_recipients (log_id, address, domain, at_us, is_spam)
				SELECT id, ?, ?, at_us, ? FROM spam_log WHERE id = ?
				ON CONFLICT (log_id, address) DO NOTHING`,
				rcpt, spamlogsql.Domain(rcpt), verdict == store.SpamVerdictSpam, id); err != nil {
				return fmt.Errorf("storesqlite: InsertSpamLog: recipient: %w", mapErr(err))
			}
		}
		return nil
	})
}

func (m *metadata) ListSpamLog(ctx context.Context, f store.SpamLogFilter) ([]store.SpamLogEntry, error) {
	if f.Domains != nil && len(f.Domains) == 0 {
		return nil, nil
	}
	if f.Limit <= 0 || f.Limit > 1001 {
		f.Limit = 100
	}
	q, args := spamlogsql.List(spamlogsql.SQLite, f)
	rows, err := m.s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("storesqlite: ListSpamLog: %w", mapErr(err))
	}
	defer rows.Close()
	var out []store.SpamLogEntry
	index := map[int64]int{}
	var ids []int64
	for rows.Next() {
		var e store.SpamLogEntry
		var atUs int64
		var outcome string
		if err := rows.Scan(&e.ID, &atUs, &e.Source, &e.Verdict, &e.Score, &outcome, &e.Reason,
			&e.DeliveryOverride, &e.Sender, &e.SenderDomain, &e.Subject, &e.MessageID); err != nil {
			return nil, fmt.Errorf("storesqlite: ListSpamLog: scan: %w", mapErr(err))
		}
		e.At, e.Outcome = fromMicros(atUs), store.SpamOutcome(outcome)
		index[e.ID] = len(out)
		ids = append(ids, e.ID)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storesqlite: ListSpamLog: %w", mapErr(err))
	}
	if len(ids) == 0 {
		return out, nil
	}
	q, args = spamlogsql.Recipients(spamlogsql.SQLite, ids, f.Domains)
	rrows, err := m.s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("storesqlite: ListSpamLog: recipients: %w", mapErr(err))
	}
	defer rrows.Close()
	for rrows.Next() {
		var id int64
		var addr string
		if err := rrows.Scan(&id, &addr); err != nil {
			return nil, fmt.Errorf("storesqlite: ListSpamLog: scan recipient: %w", mapErr(err))
		}
		i := index[id]
		out[i].Recipients = append(out[i].Recipients, addr)
	}
	return out, mapErr(rrows.Err())
}

func (m *metadata) SpamLogStats(ctx context.Context, f store.SpamStatsFilter) (store.SpamStats, error) {
	var out store.SpamStats
	if f.Domains != nil && len(f.Domains) == 0 {
		return out, nil
	}
	if f.Top <= 0 {
		f.Top = 10
	}
	each := func(q string, args []any, scan func(func(...any) error) error) error {
		rows, err := m.s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return fmt.Errorf("storesqlite: SpamLogStats: %w", mapErr(err))
		}
		defer rows.Close()
		for rows.Next() {
			if err := scan(rows.Scan); err != nil {
				return fmt.Errorf("storesqlite: SpamLogStats: scan: %w", mapErr(err))
			}
		}
		return mapErr(rows.Err())
	}
	d := spamlogsql.SQLite
	q, args := spamlogsql.Buckets(d, f)
	if err := each(q, args, func(scan func(...any) error) error {
		var bucket int64
		var outcome string
		var n int
		if err := scan(&bucket, &outcome, &n); err != nil {
			return err
		}
		out.Buckets = append(out.Buckets, store.SpamBucketCount{
			Start:   fromMicros(bucket * int64(store.SpamStatsBucket/time.Microsecond)),
			Outcome: store.SpamOutcome(outcome),
			Count:   n,
		})
		return nil
	}); err != nil {
		return out, err
	}
	names := func(q string, args []any, dst *[]store.SpamNameCount) error {
		return each(q, args, func(scan func(...any) error) error {
			var c store.SpamNameCount
			if err := scan(&c.Name, &c.Count); err != nil {
				return err
			}
			*dst = append(*dst, c)
			return nil
		})
	}
	q, args = spamlogsql.TopSenderDomains(d, f)
	if err := names(q, args, &out.TopSenderDomains); err != nil {
		return out, err
	}
	q, args = spamlogsql.TopRecipients(d, f)
	if err := names(q, args, &out.TopRecipients); err != nil {
		return out, err
	}
	q, args = spamlogsql.Scores(d, f)
	err := each(q, args, func(scan func(...any) error) error {
		var c store.SpamScoreCount
		if err := scan(&c.Hundredths, &c.Count); err != nil {
			return err
		}
		out.Scores = append(out.Scores, c)
		return nil
	})
	return out, err
}

func (m *metadata) DeleteSpamLogBefore(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	if limit <= 0 {
		limit = 1000
	}
	var n int
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			DELETE FROM spam_log WHERE id IN (
			  SELECT id FROM spam_log WHERE at_us < ? ORDER BY at_us LIMIT ?)`,
			usMicros(cutoff), limit)
		if err != nil {
			return fmt.Errorf("storesqlite: DeleteSpamLogBefore: %w", mapErr(err))
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: DeleteSpamLogBefore: rows affected: %w", err)
		}
		n = int(rows)
		return nil
	})
	return n, err
}
