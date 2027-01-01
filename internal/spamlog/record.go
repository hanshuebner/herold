package spamlog

import (
	"context"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/spam"
	"github.com/hanshuebner/herold/internal/store"
)

const (
	// writeTimeout bounds one record write.
	writeTimeout = 2 * time.Second
	// mergeWindow is how long the local copies of one submitted message
	// are folded into one record, covering queue retries.
	mergeWindow = 24 * time.Hour

	maxSubjectRunes = 500
	maxReasonRunes  = 1000
	maxFieldRunes   = 320
)

// SourceLoopback is the Source of a message delivered over the queue's
// local loopback, which delivers each recipient separately.
const SourceLoopback = "loopback"

// Delivery describes where the copies of one classified message went.
type Delivery struct {
	Refused   bool
	Junk      bool
	Delivered bool
	Forwarded bool
}

// Outcome derives the message's outcome. A failed classification is
// reported as not classified wherever the message went; otherwise the
// copy the filter acted on hardest decides.
func (d Delivery) Outcome(v spam.Verdict) store.SpamOutcome {
	switch {
	case v == spam.Unclassified:
		return store.SpamOutcomeNotClassified
	case d.Refused:
		return store.SpamOutcomeRefused
	case d.Junk:
		return store.SpamOutcomeJunk
	case d.Delivered:
		return store.SpamOutcomeDelivered
	case d.Forwarded:
		return store.SpamOutcomeForwarded
	default:
		return store.SpamOutcomeDiscarded
	}
}

// Message is one classified message.
type Message struct {
	Source     string
	Class      spam.Classification
	Delivery   Delivery
	Parsed     mailparse.Message
	MailFrom   string
	Recipients []string
}

// Entry builds the log record of m at instant at.
func Entry(m Message, at time.Time) store.SpamLogEntry {
	sender := m.MailFrom
	if from := m.Parsed.Envelope.From; len(from) > 0 && from[0].Address != "" {
		sender = from[0].Address
	}
	sender = clean(strings.ToLower(strings.TrimSpace(sender)), maxFieldRunes)
	e := store.SpamLogEntry{
		At:               at,
		Source:           m.Source,
		Verdict:          m.Class.Verdict.String(),
		Outcome:          m.Delivery.Outcome(m.Class.Verdict),
		Reason:           clean(m.Class.Reason, maxReasonRunes),
		DeliveryOverride: clean(m.Class.DeliveryOverride, maxFieldRunes),
		Sender:           sender,
		Subject:          clean(m.Parsed.Envelope.Subject, maxSubjectRunes),
		MessageID:        clean(m.Parsed.Envelope.MessageID, maxFieldRunes),
	}
	if i := strings.LastIndexByte(sender, '@'); i >= 0 {
		e.SenderDomain = sender[i+1:]
	}
	if m.Class.Verdict != spam.Unclassified && m.Class.Score >= 0 {
		score := min(m.Class.Score, 1)
		e.Score = &score
	}
	seen := map[string]bool{}
	for _, r := range m.Recipients {
		r = clean(strings.ToLower(strings.TrimSpace(r)), maxFieldRunes)
		if r != "" && !seen[r] {
			seen[r] = true
			e.Recipients = append(e.Recipients, r)
		}
	}
	return e
}

// clean makes s storable on both backends (Postgres rejects NUL and
// invalid UTF-8) and caps it at limit runes.
func clean(s string, limit int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\x00", "")
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit])
}

// Record writes the record of m. The write has its own deadline,
// independent of ctx's cancellation, so a session that ends right after
// the reply still records. A failure is logged and dropped.
func Record(ctx context.Context, meta store.Metadata, logger *slog.Logger, at time.Time, m Message) {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	var mergeSince time.Time
	if m.Source == SourceLoopback {
		mergeSince = at.Add(-mergeWindow)
	}
	if err := meta.InsertSpamLog(wctx, Entry(m, at), mergeSince); err != nil {
		logger.WarnContext(ctx, "spam log: write record",
			slog.String("activity", observe.ActivityInternal),
			slog.String("msg_id_header", m.Parsed.Envelope.MessageID),
			slog.String("err", err.Error()))
	}
}
