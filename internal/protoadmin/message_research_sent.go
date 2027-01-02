package protoadmin

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/submissionstate"
)

// researchEntry is one timeline entry of message research.
type researchEntry struct {
	at   time.Time
	data map[string]any
}

// pageResearch sorts the entries newest first and cuts one page. floor, when
// set, is the oldest instant every source has been read to. The cursor is a
// timestamp, so entries sharing one instant stay on one page.
func pageResearch(timeline []researchEntry, limit int, floor time.Time) ([]researchEntry, *string) {
	if !floor.IsZero() {
		timeline = slices.DeleteFunc(timeline, func(e researchEntry) bool { return e.at.Before(floor) })
	}
	sort.SliceStable(timeline, func(i, j int) bool { return timeline[i].at.After(timeline[j].at) })
	cursor := func(us int64) *string {
		tok := strconv.FormatInt(us, 10)
		return &tok
	}
	us := func(i int) int64 { return timeline[i].at.UnixMicro() }
	if len(timeline) <= limit {
		if floor.IsZero() {
			return timeline, nil
		}
		return timeline, cursor(floor.UnixMicro())
	}
	boundary := us(limit - 1)
	if us(limit) != boundary {
		return timeline[:limit], cursor(boundary)
	}
	first := sort.Search(len(timeline), func(i int) bool { return us(i) <= boundary })
	if first > 0 {
		return timeline[:first], cursor(boundary + 1)
	}
	end := sort.Search(len(timeline), func(i int) bool { return us(i) < boundary })
	return timeline[:end], cursor(boundary)
}

type principalEmailCache struct {
	s      *Server
	emails map[store.PrincipalID]string
}

func (c *principalEmailCache) get(ctx context.Context, pid store.PrincipalID) string {
	if email, ok := c.emails[pid]; ok {
		return email
	}
	email := ""
	if p, err := c.s.store.Meta().GetPrincipalByID(ctx, pid); err == nil {
		email = p.CanonicalEmail
	}
	c.emails[pid] = email
	return email
}

// envelopeJSON renders a message envelope with the address headers decoded
// (RFC 2047). The Subject is never part of it (REQ-ADM-306).
func envelopeJSON(env store.Envelope) map[string]any {
	out := map[string]any{
		"from":        mailparse.DecodeHeader(env.From),
		"to":          mailparse.DecodeHeader(env.To),
		"cc":          mailparse.DecodeHeader(env.Cc),
		"bcc":         mailparse.DecodeHeader(env.Bcc),
		"reply_to":    mailparse.DecodeHeader(env.ReplyTo),
		"message_id":  env.MessageID,
		"in_reply_to": env.InReplyTo,
		"references":  env.References,
	}
	if !env.Date.IsZero() {
		out["date"] = env.Date.UTC().Format(time.RFC3339)
	}
	return out
}

func mailboxesJSON(mbs []store.AdminMessageMailbox) []map[string]any {
	out := make([]map[string]any, len(mbs))
	for i, mb := range mbs {
		out[i] = map[string]any{"name": mb.Name, "is_junk": mb.IsJunk}
	}
	return out
}

type sentQuery struct {
	sender, recipient, messageID string
	dateFrom, dateTo             time.Time
	beforeUS                     int64
	// domains is the operator's sender-domain scope: nil = unrestricted,
	// empty = nothing (REQ-ADM-307).
	domains []string
	limit   int
}

const sentBatch = 500

// searchSent returns up to q.limit "sent" entries, newest first. The
// submissions are walked along their creation time and filtered here, where
// the stored envelope, the queue rows and the copy are read together.
func (s *Server) searchSent(ctx context.Context, q sentQuery) ([]researchEntry, error) {
	if q.domains != nil && len(q.domains) == 0 {
		return nil, nil
	}
	emails := &principalEmailCache{s: s, emails: map[store.PrincipalID]string{}}
	filter := store.AdminSubmissionFilter{
		DateFrom: q.dateFrom, DateTo: q.dateTo, BeforeUs: q.beforeUS, Limit: sentBatch,
	}
	// An unfiltered first page needs no more rows than it returns.
	if q.sender == "" && q.recipient == "" && q.messageID == "" && q.domains == nil {
		filter.Limit = min(q.limit, sentBatch)
	}
	var out []researchEntry
	for {
		rows, err := s.store.Meta().ListAdminSubmissions(ctx, filter)
		if err != nil {
			return nil, err
		}
		items, err := s.submissionQueueItems(ctx, rows)
		if err != nil {
			return nil, err
		}
		copies, err := s.submissionCopies(ctx, rows)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			d := submissionstate.Describe(row, items[row.EnvelopeID])
			hit, hasCopy := copies[row.EmailID]
			if hasCopy && hit.PrincipalID != row.PrincipalID {
				hit, hasCopy = store.AdminMessageHit{}, false
			}
			if !q.matches(d, hit.Envelope) {
				continue
			}
			out = append(out, sentEntry(row, d, hit, hasCopy, emails.get(ctx, row.PrincipalID)))
			if len(out) == q.limit {
				return out, nil
			}
		}
		if len(rows) < filter.Limit {
			return out, nil
		}
		last := rows[len(rows)-1]
		filter.BeforeUs, filter.BeforeID = last.CreatedAtUs, last.ID
	}
}

// submissionQueueItems returns the queue rows of the queued submissions in
// rows, per envelope in id order.
func (s *Server) submissionQueueItems(ctx context.Context, rows []store.EmailSubmissionRow) (map[store.EnvelopeID][]store.QueueItem, error) {
	var ids []store.EnvelopeID
	for _, row := range rows {
		if !row.External {
			ids = append(ids, row.EnvelopeID)
		}
	}
	out := map[store.EnvelopeID][]store.QueueItem{}
	for chunk := range slices.Chunk(ids, sentBatch) {
		filter := store.QueueFilter{EnvelopeIDs: chunk}
		for {
			items, err := s.store.Meta().ListQueueItems(ctx, filter)
			if err != nil {
				return nil, err
			}
			for _, it := range items {
				out[it.EnvelopeID] = append(out[it.EnvelopeID], it)
			}
			if len(items) < 1000 {
				break
			}
			filter.AfterID = items[len(items)-1].ID
		}
	}
	return out, nil
}

// submissionCopies returns the stored messages the submissions name.
func (s *Server) submissionCopies(ctx context.Context, rows []store.EmailSubmissionRow) (map[store.MessageID]store.AdminMessageHit, error) {
	var ids []store.MessageID
	for _, row := range rows {
		if row.EmailID != 0 {
			ids = append(ids, row.EmailID)
		}
	}
	out := map[store.MessageID]store.AdminMessageHit{}
	if len(ids) == 0 {
		return out, nil
	}
	hits, err := s.store.Meta().SearchAdminMessages(ctx, store.AdminMessageFilter{IDs: ids, Limit: len(ids)})
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	for _, h := range hits {
		out[h.MessageID] = h
	}
	return out, nil
}

func (q sentQuery) matches(d submissionstate.Detail, env store.Envelope) bool {
	contains := func(s, sub string) bool {
		return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
	}
	mailFrom := d.MailFrom
	if mailFrom == "" {
		mailFrom = mailparse.DecodeHeader(env.From)
	}
	if q.domains != nil {
		addr := strings.TrimSuffix(mailFrom, ">")
		domain := addr[strings.LastIndexByte(addr, '@')+1:]
		if !slices.ContainsFunc(q.domains, func(m string) bool { return strings.EqualFold(m, domain) }) {
			return false
		}
	}
	if q.sender != "" && !contains(d.MailFrom, q.sender) && !contains(mailparse.DecodeHeader(env.From), q.sender) {
		return false
	}
	if q.recipient != "" {
		found := slices.ContainsFunc(d.Recipients, func(r submissionstate.Recipient) bool {
			return contains(r.Address, q.recipient)
		})
		// A submission without a recorded envelope matches its headers.
		if !found && len(d.Recipients) == 0 {
			found = contains(mailparse.DecodeHeader(env.To+", "+env.Cc+", "+env.Bcc), q.recipient)
		}
		if !found {
			return false
		}
	}
	if q.messageID != "" {
		want := mailparse.NormalizeMessageID(q.messageID)
		if !strings.EqualFold(d.MessageID, want) && !strings.EqualFold(env.MessageID, want) {
			return false
		}
	}
	return true
}

func sentEntry(row store.EmailSubmissionRow, d submissionstate.Detail, hit store.AdminMessageHit, hasCopy bool, email string) researchEntry {
	at := time.UnixMicro(row.CreatedAtUs).UTC()
	env := hit.Envelope
	messageID := d.MessageID
	if messageID == "" {
		messageID = env.MessageID
	}
	if !hasCopy {
		env.MessageID = messageID
	}
	mailFrom := d.MailFrom
	if mailFrom == "" {
		mailFrom = mailparse.DecodeHeader(env.From)
	}
	route := map[string]any{"kind": "local"}
	if row.External {
		route["kind"] = "external"
		if d.Host != "" {
			route["host"] = d.Host
		}
	}
	recipients := make([]map[string]any, len(d.Recipients))
	for i, rc := range d.Recipients {
		out := map[string]any{"address": rc.Address, "status": rc.Status}
		if rc.Reply != "" {
			out["reply"] = rc.Reply
		}
		if it := rc.QueueItem; it != nil {
			out["queue_id"] = uint64(it.ID)
			out["attempts"] = it.Attempts
			if !it.LastAttemptAt.IsZero() {
				out["last_attempt_at"] = it.LastAttemptAt.UTC().Format(time.RFC3339)
			}
		}
		recipients[i] = out
	}
	e := map[string]any{
		"source":          "sent",
		"at":              at.Format(time.RFC3339Nano),
		"principal_id":    uint64(row.PrincipalID),
		"principal_email": email,
		"message_id":      messageID,
		"envelope_id":     string(row.EnvelopeID),
		"mail_from":       mailFrom,
		"envelope":        envelopeJSON(env),
		"route":           route,
		"recipients":      recipients,
	}
	if hasCopy && len(hit.Mailboxes) > 0 {
		e["mailboxes"] = mailboxesJSON(hit.Mailboxes)
	}
	return researchEntry{at: at, data: e}
}
