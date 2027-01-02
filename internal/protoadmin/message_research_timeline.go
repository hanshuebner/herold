package protoadmin

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/submissionstate"
)

// researchEntry is one timeline entry of message research. key, when set,
// identifies an entry that two sources can both return.
type researchEntry struct {
	at   time.Time
	key  string
	data map[string]any
}

// researchSource returns the next batch of one source, newest first, and
// whether the source is exhausted. A batch is bounded; filtering can leave it
// empty.
type researchSource func(ctx context.Context) (batch []researchEntry, done bool, err error)

type researchQuery struct {
	sender, recipient, messageID string
	dateFrom, dateTo             time.Time
	beforeUS                     int64
	// The operator scope of each source (REQ-ADM-307): nil = unrestricted,
	// empty = nothing.
	msgDomains, evtDomains, senderDomains []string
	limit                                 int
}

const researchBatch = 500

func (q researchQuery) batch() int {
	return min(max(q.limit+1, 50), researchBatch)
}

// upper is the exclusive upper bound of the page: the cursor or date_to.
func (q researchQuery) upper() time.Time {
	u := q.dateTo
	if q.beforeUS != 0 {
		if c := time.UnixMicro(q.beforeUS); u.IsZero() || c.Before(u) {
			u = c
		}
	}
	return u
}

// researchTimeline merges the sources into one page. The cursor is an instant,
// so a page carries every entry of every source at its oldest instant, and
// may exceed limit.
func (s *Server) researchTimeline(ctx context.Context, q researchQuery) ([]researchEntry, *string, error) {
	emails := &principalEmailCache{s: s, emails: map[store.PrincipalID]string{}}
	queueSources, err := s.queueSources(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	sources := append([]researchSource{
		s.sentSource(q, emails), s.receivedSource(q, emails), s.eventSource(q),
	}, queueSources...)

	var timeline []researchEntry
	seen := map[string]bool{}
	more := false
	for _, next := range sources {
		var got []researchEntry
		for {
			batch, done, err := next(ctx)
			if err != nil {
				return nil, nil, err
			}
			got = append(got, batch...)
			if done {
				break
			}
			// Read past the instant of the limit-th entry.
			if len(got) > q.limit && got[len(got)-1].at.Before(got[q.limit-1].at) {
				more = true
				break
			}
		}
		for _, e := range got {
			if e.key != "" {
				if seen[e.key] {
					continue
				}
				seen[e.key] = true
			}
			timeline = append(timeline, e)
		}
	}
	sort.SliceStable(timeline, func(i, j int) bool { return timeline[i].at.After(timeline[j].at) })
	if len(timeline) > q.limit {
		boundary := timeline[q.limit-1].at
		end := sort.Search(len(timeline), func(i int) bool { return timeline[i].at.Before(boundary) })
		more = more || end < len(timeline)
		timeline = timeline[:end]
	}
	if !more || len(timeline) == 0 {
		return timeline, nil, nil
	}
	tok := strconv.FormatInt(timeline[len(timeline)-1].at.UnixMicro(), 10)
	return timeline, &tok, nil
}

// sentSource walks the submissions of all principals along their creation
// time and filters them here, where the stored envelope, the queue rows and
// the copy are read together.
func (s *Server) sentSource(q researchQuery, emails *principalEmailCache) researchSource {
	filter := store.AdminSubmissionFilter{
		DateFrom: q.dateFrom, DateTo: q.dateTo, BeforeUs: q.beforeUS, Limit: q.batch(),
	}
	return func(ctx context.Context) ([]researchEntry, bool, error) {
		if q.senderDomains != nil && len(q.senderDomains) == 0 {
			return nil, true, nil
		}
		rows, err := s.store.Meta().ListAdminSubmissions(ctx, filter)
		if err != nil {
			return nil, false, err
		}
		items, err := s.submissionQueueItems(ctx, rows)
		if err != nil {
			return nil, false, err
		}
		copies, err := s.submissionCopies(ctx, rows)
		if err != nil {
			return nil, false, err
		}
		var out []researchEntry
		for _, row := range rows {
			d := submissionstate.Describe(row, items[row.EnvelopeID])
			hit, hasCopy := copies[row.EmailID]
			if hasCopy && hit.PrincipalID != row.PrincipalID {
				hit, hasCopy = store.AdminMessageHit{}, false
			}
			if q.matchesSent(d, hit.Envelope) {
				out = append(out, sentEntry(row, d, hit, hasCopy, emails.get(ctx, row.PrincipalID)))
			}
		}
		if len(rows) > 0 {
			filter.BeforeUs, filter.BeforeID = rows[len(rows)-1].CreatedAtUs, rows[len(rows)-1].ID
		}
		return out, len(rows) < filter.Limit, nil
	}
}

func (s *Server) messageFilter(q researchQuery, limit int) store.AdminMessageFilter {
	return store.AdminMessageFilter{
		Sender: q.sender, Recipient: q.recipient, MessageID: q.messageID,
		DateFrom: q.dateFrom, DateTo: q.dateTo, Domains: q.msgDomains, Limit: limit,
	}
}

func (s *Server) receivedSource(q researchQuery, emails *principalEmailCache) researchSource {
	filter := s.messageFilter(q, q.batch())
	filter.BeforeReceivedUs = q.beforeUS
	return func(ctx context.Context) ([]researchEntry, bool, error) {
		msgs, err := s.store.Meta().SearchAdminMessages(ctx, filter)
		if err != nil {
			return nil, false, err
		}
		folded, err := s.foldedCopies(ctx, msgs, q.senderDomains)
		if err != nil {
			return nil, false, err
		}
		var out []researchEntry
		for _, m := range msgs {
			if !folded[m.MessageID] {
				out = append(out, receivedEntry(m, emails.get(ctx, m.PrincipalID)))
			}
		}
		if len(msgs) > 0 {
			last := msgs[len(msgs)-1]
			filter.BeforeReceivedUs, filter.BeforeID = last.ReceivedAt.UnixMicro(), last.MessageID
		}
		return out, len(msgs) < filter.Limit, nil
	}
}

// foldedCopies returns the messages which appear as part of a "sent" entry
// the caller sees. A message that came in from outside keeps its own entry.
func (s *Server) foldedCopies(ctx context.Context, msgs []store.AdminMessageHit, domains []string) (map[store.MessageID]bool, error) {
	local := map[store.MessageID]store.AdminMessageHit{}
	var ids []store.MessageID
	for _, m := range msgs {
		switch m.IngestSource {
		case store.IngestSourceSMTP, store.IngestSourceIMAPImport, store.IngestSourceGmailImport:
			continue
		}
		if m.Disposition != store.DeliveryDispositionUnknown {
			continue
		}
		local[m.MessageID] = m
		ids = append(ids, m.MessageID)
	}
	folded := map[store.MessageID]bool{}
	if len(ids) == 0 {
		return folded, nil
	}
	filter := store.AdminSubmissionFilter{EmailIDs: ids, Limit: researchBatch}
	for {
		rows, err := s.store.Meta().ListAdminSubmissions(ctx, filter)
		if err != nil {
			return nil, err
		}
		items, err := s.submissionQueueItems(ctx, rows)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			m := local[row.EmailID]
			if m.PrincipalID == row.PrincipalID &&
				admitted(domains, submissionstate.Describe(row, items[row.EnvelopeID]), m.Envelope) {
				folded[row.EmailID] = true
			}
		}
		if len(rows) < filter.Limit {
			return folded, nil
		}
		filter.BeforeUs, filter.BeforeID = rows[len(rows)-1].CreatedAtUs, rows[len(rows)-1].ID
	}
}

func receivedEntry(m store.AdminMessageHit, email string) researchEntry {
	mailboxes := mailboxesJSON(m.Mailboxes)
	e := map[string]any{
		"source":          "received",
		"at":              m.ReceivedAt.UTC().Format(time.RFC3339Nano),
		"principal_id":    uint64(m.PrincipalID),
		"principal_email": email,
		// ingest_source / ingest_source_ref record which write path
		// produced this row (re #143, maintainer finding #2): "smtp",
		// "imap-import" (ref = the import account name),
		// "jmap-import", "imap-append", "imap-copy",
		// "mailing-list-archive" (ref = the list address), or
		// "gmail-import". "" means not recorded (row predates
		// migration 0105, or the write path has not been updated).
		"ingest_source":     string(m.IngestSource),
		"ingest_source_ref": m.IngestSourceRef,
		// disposition is the recorded-at-ingest fact (re #143): what
		// the SMTP ingest path decided when the message was
		// accepted, immutable regardless of later moves. "" means
		// not recorded (row predates migration 0090, or was written
		// by a non-SMTP-ingest path); rendered as-is, never inferred.
		"disposition": string(m.Disposition),
		// mailbox_name / is_junk are LIVE state -- the message's
		// CURRENT mailbox membership, which can differ from
		// disposition after a later move/refile. Kept for "where is
		// it now"; disposition is the "what happened at delivery"
		// field.
		"mailbox_name": m.MailboxName,
		"is_junk":      m.IsJunk,
		// mailboxes lists every mailbox the message currently sits
		// in (re #143, maintainer finding #1): a message can sit in
		// several at once (e.g. an IMAP import's per-account mailbox
		// alongside Archive/Spam copies), and mailbox_name/is_junk
		// alone misrepresent that.
		"mailboxes": mailboxes,
		"envelope":  envelopeJSON(m.Envelope),
	}
	if m.SpamVerdict != nil {
		e["spam_verdict"] = *m.SpamVerdict
	}
	if m.SpamConfidence != nil {
		e["spam_confidence"] = *m.SpamConfidence
	}
	// spam_reason (re #326): the plugin's own explanation for a
	// genuine ham/spam/suspect verdict, or the "<class>: <detail>"
	// string recorded when SpamVerdict is "unclassified" (a
	// classifier error/timeout/unparseable-output/not-configured
	// outcome) -- the operator surface for the ticket's "classifier
	// errors deliver silently" gap.
	if m.SpamReason != nil {
		e["spam_reason"] = *m.SpamReason
	}
	return researchEntry{at: m.ReceivedAt, data: e}
}

// eventSource returns the SMTP-time decisions. Only per-message actions are
// surfaced (re #214).
func (s *Server) eventSource(q researchQuery) researchSource {
	filter := store.SystemEventFilter{
		Domains: q.evtDomains, Since: q.dateFrom, Until: q.upper(), ByTime: true, Limit: q.batch(),
	}
	return func(ctx context.Context) ([]researchEntry, bool, error) {
		evts, err := s.store.Meta().ListSystemEvents(ctx, filter)
		if err != nil {
			return nil, false, err
		}
		var out []researchEntry
		for _, ev := range evts {
			if isMessageTraceSystemEvent(ev.Action) {
				out = append(out, eventEntry(ev))
			}
		}
		if len(evts) > 0 {
			filter.CursorAt, filter.CursorID = evts[len(evts)-1].At, evts[len(evts)-1].ID
		}
		return out, len(evts) < filter.Limit, nil
	}
}

func eventEntry(ev store.SystemEvent) researchEntry {
	e := map[string]any{
		"source":   "smtp_event",
		"at":       ev.At.UTC().Format(time.RFC3339Nano),
		"action":   ev.Action,
		"actor_id": ev.ActorID,
		// ref is the event's subject-of-record: "message:<blob hash>"
		// for smtp.accept / <source>.accept / ses_inbound_received,
		// "recipient:<addr>" for smtp.synthetic_accept / smtp.attpol,
		// "rcpt:<addr>" for smtp.rcpt.resolve. Named "ref", not
		// "subject" (re #143, maintainer finding #3/#4): it is never
		// the email Subject header, and a blob-hash value must not
		// be rendered as a recipient.
		"ref":         ev.Subject,
		"remote_addr": ev.RemoteAddr,
		"outcome":     outcomeStr(ev.Outcome),
		"message":     ev.Message,
		"domain":      ev.Domain,
	}
	if len(ev.Metadata) > 0 {
		e["metadata"] = ev.Metadata
	}
	return researchEntry{at: ev.At, data: e}
}

// queueSources returns the outbound send outcomes: the rows matching the
// address filters and, for an address search, the rows carrying the
// Message-ID of a matching message (re #235). An alias-forward relay row's
// addresses are SRS-rewritten, so the Message-ID is what reaches it. The
// Message-IDs come from every matching message, so all pages agree.
func (s *Server) queueSources(ctx context.Context, q researchQuery) ([]researchSource, error) {
	base := store.QueueFilter{
		SenderDomains: q.senderDomains, ByCreated: true, ExcludeSubmitted: true,
		CreatedFrom: q.dateFrom, CreatedBefore: q.upper(), Limit: q.batch(),
	}
	main := base
	main.MailFromContains, main.RcptToContains = q.sender, q.recipient
	sources := []researchSource{s.queueSource(main)}
	// Without an address filter the main source already holds every row.
	if q.sender == "" && q.recipient == "" {
		return sources, nil
	}
	ids := map[string]bool{}
	if q.messageID != "" {
		ids[mailparse.NormalizeMessageID(q.messageID)] = true
	}
	filter := s.messageFilter(q, researchBatch)
	for {
		msgs, err := s.store.Meta().SearchAdminMessages(ctx, filter)
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			if m.Envelope.MessageID != "" {
				ids[m.Envelope.MessageID] = true
			}
		}
		if len(msgs) < filter.Limit {
			break
		}
		last := msgs[len(msgs)-1]
		filter.BeforeReceivedUs, filter.BeforeID = last.ReceivedAt.UnixMicro(), last.MessageID
	}
	all := make([]string, 0, len(ids))
	for id := range ids {
		all = append(all, id)
	}
	for chunk := range slices.Chunk(all, researchBatch) {
		f := base
		f.MessageIDs = chunk
		sources = append(sources, s.queueSource(f))
	}
	return sources, nil
}

func (s *Server) queueSource(filter store.QueueFilter) researchSource {
	return func(ctx context.Context) ([]researchEntry, bool, error) {
		items, err := s.store.Meta().ListQueueItems(ctx, filter)
		if err != nil {
			return nil, false, err
		}
		out := make([]researchEntry, len(items))
		for i, qi := range items {
			out[i] = queueEntry(qi)
		}
		if len(items) > 0 {
			filter.CursorCreated, filter.CursorID = items[len(items)-1].CreatedAt, items[len(items)-1].ID
		}
		return out, len(items) < filter.Limit, nil
	}
}

func queueEntry(qi store.QueueItem) researchEntry {
	e := map[string]any{
		"source":      "send_outcome",
		"at":          qi.CreatedAt.UTC().Format(time.RFC3339Nano),
		"queue_id":    uint64(qi.ID),
		"mail_from":   qi.MailFrom,
		"rcpt_to":     qi.RcptTo,
		"envelope_id": string(qi.EnvelopeID),
		"state":       qi.State.String(),
		"attempts":    qi.Attempts,
	}
	if qi.MessageID != "" {
		e["message_id"] = qi.MessageID
	}
	if qi.LastError != "" {
		e["last_error"] = qi.LastError
	}
	if !qi.LastAttemptAt.IsZero() {
		e["last_attempt_at"] = qi.LastAttemptAt.UTC().Format(time.RFC3339)
	}
	return researchEntry{at: qi.CreatedAt, key: "queue:" + strconv.FormatUint(uint64(qi.ID), 10), data: e}
}
