package protoadmin

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/submissionstate"
)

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
	for chunk := range slices.Chunk(ids, researchBatch) {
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

// senderOf returns the envelope sender of a submission, from the copy's
// From header for a row that records none.
func senderOf(d submissionstate.Detail, env store.Envelope) string {
	if d.MailFrom != "" {
		return d.MailFrom
	}
	return bareAddress(env.From)
}

// bareAddress returns the address of a header value without the display name.
func bareAddress(header string) string {
	if i := strings.LastIndexByte(header, '<'); i >= 0 {
		if j := strings.IndexByte(header[i:], '>'); j > 0 {
			return header[i+1 : i+j]
		}
	}
	return strings.TrimSpace(header)
}

// admitted reports whether the sender-domain scope includes the "sent" entry
// of a submission (REQ-ADM-307): nil = unrestricted.
func admitted(domains []string, d submissionstate.Detail, env store.Envelope) bool {
	if domains == nil {
		return true
	}
	from := senderOf(d, env)
	domain := from[strings.LastIndexByte(from, '@')+1:]
	return slices.ContainsFunc(domains, func(m string) bool { return strings.EqualFold(m, domain) })
}

func (q researchQuery) matchesSent(d submissionstate.Detail, env store.Envelope) bool {
	contains := func(s, sub string) bool {
		return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
	}
	if !admitted(q.senderDomains, d, env) {
		return false
	}
	if q.sender != "" && !contains(senderOf(d, env), q.sender) && !contains(mailparse.DecodeHeader(env.From), q.sender) {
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
	mailFrom := senderOf(d, env)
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
		if rc.Reason != "" {
			out["reason"] = rc.Reason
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
