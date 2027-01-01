// Package spamlogsql builds the spam-log queries both store backends
// run, so that filtering and domain scoping read the same on SQLite and
// Postgres. The backends execute the queries and scan the rows.
package spamlogsql

import (
	"strconv"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

// Dialect holds what differs between the two backends.
type Dialect struct {
	// Numbered selects $1-style placeholders; otherwise "?".
	Numbered bool
	// ScoreBucket is the expression for the score in whole hundredths.
	ScoreBucket string
	// True is the boolean true literal.
	True string
}

// The two dialects. The score bucket rounds down; the added epsilon
// keeps a score such as 0.29, stored as 0.28999..., in its own bucket.
var (
	SQLite   = Dialect{ScoreBucket: "CAST(l.score * 100 + 0.000001 AS INTEGER)", True: "1"}
	Postgres = Dialect{Numbered: true, ScoreBucket: "CAST(FLOOR(l.score * 100 + 0.000001) AS BIGINT)", True: "TRUE"}
)

// outcome is the reported outcome of a row (store.SpamOutcomeDeliveredSpam).
const outcome = "CASE WHEN l.outcome = 'delivered' AND l.verdict = 'spam' THEN 'delivered_spam' ELSE l.outcome END"

// Columns is the select list of List, in scan order.
const Columns = `l.id, l.at_us, l.source, l.verdict, l.score, ` + outcome + `, l.reason,
 l.delivery_override, l.delivery_cause, l.sender, l.sender_domain, l.subject, l.message_id_header`

// received selects the rows (alias l) of received mail
// (store.SpamLogReceived).
const received = "l.source NOT IN ('submission','loopback')"

type query struct {
	d     Dialect
	conds []string
	args  []any
}

// arg binds v and returns its placeholder.
func (q *query) arg(v any) string {
	q.args = append(q.args, v)
	if q.d.Numbered {
		return "$" + strconv.Itoa(len(q.args))
	}
	return "?"
}

func (q *query) argList(vals []string) string {
	ph := make([]string, len(vals))
	for i, v := range vals {
		ph[i] = q.arg(strings.ToLower(v))
	}
	return "(" + strings.Join(ph, ",") + ")"
}

func (q *query) where() string { return " WHERE " + strings.Join(q.conds, " AND ") }

// scope restricts spam_log rows (alias l) to those with a recipient in
// domains. Placeholders are bound in call order, so callers append the
// condition where it appears in the statement.
func (q *query) scope(domains []string) {
	if domains == nil {
		return
	}
	q.conds = append(q.conds, `EXISTS (SELECT 1 FROM spam_log_recipients s
 WHERE s.log_id = l.id AND s.domain IN `+q.argList(domains)+`)`)
}

// List returns the query for f. The caller must not run it when
// f.Domains is non-nil and empty.
func List(d Dialect, f store.SpamLogFilter) (string, []any) {
	q := &query{d: d, conds: []string{received}}
	from := "spam_log l"
	timeCol, idCol := "l.at_us", "l.id"
	// A recipient address drives the query through the recipient index,
	// so a rare address costs no scan of the log.
	rcpt := strings.ToLower(f.Recipient)
	if rcpt != "" && !strings.HasPrefix(rcpt, "@") {
		from = "spam_log_recipients r JOIN spam_log l ON l.id = r.log_id"
		timeCol, idCol = "r.at_us", "r.log_id"
		q.conds = append(q.conds, "r.address = "+q.arg(rcpt))
		if f.Domains != nil {
			q.conds = append(q.conds, "r.domain IN "+q.argList(f.Domains))
		}
	} else {
		if rcpt != "" {
			cond := `EXISTS (SELECT 1 FROM spam_log_recipients r
 WHERE r.log_id = l.id AND r.domain = ` + q.arg(rcpt[1:])
			if f.Domains != nil {
				cond += " AND r.domain IN " + q.argList(f.Domains)
			}
			q.conds = append(q.conds, cond+")")
		}
		q.scope(f.Domains)
	}
	switch f.Outcome {
	case "":
	case store.SpamOutcomeDeliveredSpam:
		q.conds = append(q.conds, "l.outcome = 'delivered'", "l.verdict = 'spam'")
	case store.SpamOutcomeDelivered:
		q.conds = append(q.conds, "l.outcome = 'delivered'", "l.verdict <> 'spam'")
	default:
		q.conds = append(q.conds, "l.outcome = "+q.arg(string(f.Outcome)))
	}
	if f.Verdict != "" {
		q.conds = append(q.conds, "l.verdict = "+q.arg(f.Verdict))
	}
	if f.SenderDomain != "" {
		q.conds = append(q.conds, "l.sender_domain = "+q.arg(strings.ToLower(f.SenderDomain)))
	}
	if !f.Since.IsZero() {
		q.conds = append(q.conds, timeCol+" >= "+q.arg(f.Since.UnixMicro()))
	}
	if !f.BeforeAt.IsZero() {
		at := f.BeforeAt.UnixMicro()
		// The first term bounds the index range; the second breaks ties.
		q.conds = append(q.conds, timeCol+" <= "+q.arg(at))
		q.conds = append(q.conds, "("+timeCol+" < "+q.arg(at)+" OR "+idCol+" < "+q.arg(f.BeforeID)+")")
	}
	sql := "SELECT " + Columns + " FROM " + from + q.where() +
		" ORDER BY " + timeCol + " DESC, " + idCol + " DESC LIMIT " + q.arg(f.Limit)
	return sql, q.args
}

// Recipients returns the query for the (log_id, address) rows of ids,
// restricted to domains when non-nil.
func Recipients(d Dialect, ids []int64, domains []string) (string, []any) {
	q := &query{d: d}
	ph := make([]string, len(ids))
	for i, id := range ids {
		ph[i] = q.arg(id)
	}
	q.conds = []string{"log_id IN (" + strings.Join(ph, ",") + ")"}
	if domains != nil {
		q.conds = append(q.conds, "domain IN "+q.argList(domains))
	}
	return "SELECT log_id, address FROM spam_log_recipients" + q.where() + " ORDER BY log_id, address", q.args
}

// Oldest returns the row (at_us) of the oldest record, or no row.
func Oldest(d Dialect, f store.SpamStatsFilter) (string, []any) {
	q := &query{d: d, conds: []string{received}}
	q.scope(f.Domains)
	return "SELECT l.at_us FROM spam_log l" + q.where() + " ORDER BY l.at_us LIMIT 1", q.args
}

// Buckets returns rows (bucket number, outcome, count).
func Buckets(d Dialect, f store.SpamStatsFilter) (string, []any) {
	q := &query{d: d}
	q.conds = []string{received, "l.at_us >= " + q.arg(f.Since.UnixMicro())}
	q.scope(f.Domains)
	width := strconv.FormatInt(int64(store.SpamStatsBucket/time.Microsecond), 10)
	return "SELECT l.at_us / " + width + ", " + outcome + ", COUNT(*) FROM spam_log l" +
		q.where() + " GROUP BY 1, 2", q.args
}

// TopSenderDomains returns rows (sender domain, count) of spam.
func TopSenderDomains(d Dialect, f store.SpamStatsFilter) (string, []any) {
	q := &query{d: d}
	q.conds = []string{
		received,
		"l.verdict = " + q.arg(store.SpamVerdictSpam),
		"l.at_us >= " + q.arg(f.Since.UnixMicro()),
		"l.sender_domain <> ''",
	}
	q.scope(f.Domains)
	return "SELECT l.sender_domain, COUNT(*) FROM spam_log l" + q.where() +
		" GROUP BY l.sender_domain ORDER BY 2 DESC, 1 LIMIT " + q.arg(f.Top), q.args
}

// TopRecipients returns rows (address, count) of spam.
func TopRecipients(d Dialect, f store.SpamStatsFilter) (string, []any) {
	q := &query{d: d}
	q.conds = []string{
		"r.is_spam = " + d.True,
		"r.at_us >= " + q.arg(f.Since.UnixMicro()),
		received,
	}
	if f.Domains != nil {
		q.conds = append(q.conds, "r.domain IN "+q.argList(f.Domains))
	}
	return "SELECT r.address, COUNT(*) FROM spam_log_recipients r JOIN spam_log l ON l.id = r.log_id" + q.where() +
		" GROUP BY r.address ORDER BY 2 DESC, 1 LIMIT " + q.arg(f.Top), q.args
}

// Scores returns rows (score in hundredths, count) of spam.
func Scores(d Dialect, f store.SpamStatsFilter) (string, []any) {
	q := &query{d: d}
	q.conds = []string{
		received,
		"l.verdict = " + q.arg(store.SpamVerdictSpam),
		"l.at_us >= " + q.arg(f.Since.UnixMicro()),
		"l.score IS NOT NULL",
	}
	q.scope(f.Domains)
	return "SELECT " + d.ScoreBucket + ", COUNT(*) FROM spam_log l" + q.where() +
		" GROUP BY 1 ORDER BY 1", q.args
}

// Domain returns the lower-cased domain part of addr, or "".
func Domain(addr string) string {
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		return strings.ToLower(addr[i+1:])
	}
	return ""
}
