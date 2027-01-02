package protoadmin

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

// handleMessageResearch serves GET /api/v1/admin/message-research.
//
// The endpoint is a retrospective per-message tracer (REQ-ADM-306). It joins
// four sources and returns a flat timeline sorted newest-first:
//
//   - "sent": one entry per EmailSubmission, with every envelope recipient
//     and its outcome; the copy in Sent and the queue rows of the
//     submission appear in this entry only (message_research_sent.go).
//   - "received": messages accepted and stored, with envelope, the owning
//     principal (principal_id and its resolved principal_email, re #226),
//     the recorded-at-ingest delivery disposition (store.MessageDeliveryDisposition,
//     re #143 -- immutable, never recomputed from current mailbox state),
//     the message's current mailbox/Junk membership (live state, for
//     "where is it now"), and spam verdict. No body content is ever
//     returned.
//   - "smtp_event": SMTP-time accept/reject/defer entries from system_events.
//     These cover messages that were rejected before storage.
//   - "send_outcome": outbound queue entries from the queue table. Beyond
//     the sender/recipient/domain-scope filters applied directly to the
//     queue table, a "send_outcome" entry also surfaces when its
//     message_id column (re #235) matches a "received" entry this same
//     search found: an alias-forward relay row's mail_from/rcpt_to are
//     SRS-rewritten and no longer contain the original sender/recipient
//     address as a substring, so this Message-ID join is what lets a
//     sender/recipient search reach a relayed message's outbound leg.
//
// Operator scope (REQ-ADM-307): super-admins see everything; domain-scoped
// operators see only messages whose local participant's domain is in their
// managed set (for "sent", the sender domain); callers with an unresolvable scope receive an empty result.
//
// Audit-logged per REQ-ADM-300.
//
// Query parameters:
//
//	sender       — substring match on envelope From (case-insensitive)
//	recipient    — substring match on envelope To (case-insensitive)
//	message_id   — exact match on Message-ID header (case-insensitive)
//	date_from    — RFC3339 lower bound on event time (inclusive)
//	date_to      — RFC3339 upper bound on event time (exclusive)
//	limit        — page size (default 100, max 1000); a page also carries
//	               every further entry sharing its oldest instant
//	before_us    — keyset cursor: Unix microseconds; return entries older than this
func (s *Server) handleMessageResearch(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}

	scope := ResolveOperatorScope(r.Context(), s.store.Meta(), caller)

	q := r.URL.Query()

	// Parse limit.
	limit := 100
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeProblem(w, r, http.StatusBadRequest, "invalid_limit",
				"limit must be a positive integer", raw)
			return
		}
		if n > 1000 {
			n = 1000
		}
		limit = n
	}

	// Parse before_us cursor.
	var beforeUS int64
	if raw := q.Get("before_us"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			writeProblem(w, r, http.StatusBadRequest, "invalid_cursor",
				"before_us must be a positive integer (Unix microseconds)", raw)
			return
		}
		beforeUS = n
	}

	// Parse date range.
	var dateFrom, dateTo time.Time
	if raw := q.Get("date_from"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeProblem(w, r, http.StatusBadRequest, "invalid_param",
				"date_from must be RFC3339", raw)
			return
		}
		dateFrom = t
	}
	if raw := q.Get("date_to"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeProblem(w, r, http.StatusBadRequest, "invalid_param",
				"date_to must be RFC3339", raw)
			return
		}
		dateTo = t
	}

	sender := q.Get("sender")
	recipient := q.Get("recipient")
	messageID := q.Get("message_id")

	// Resolve domain filters per REQ-ADM-307.
	// nil Domains = super-admin (unrestricted).
	// non-nil empty = fail-closed (no results).
	var msgDomains []string    // for SearchAdminMessages
	var evtDomains []string    // for ListSystemEvents
	var senderDomains []string // for ListQueueItems
	if !scope.SuperAdmin {
		msgDomains = scope.Domains // may be nil (fail-closed below) or []string{...}
		evtDomains = scope.Domains
		senderDomains = scope.Domains
		if scope.Domains == nil {
			// No admin: treat as empty (fail-closed).
			msgDomains = []string{}
			evtDomains = []string{}
			senderDomains = []string{}
		}
	}

	timeline, next, err := s.researchTimeline(r.Context(), researchQuery{
		sender: sender, recipient: recipient, messageID: messageID,
		dateFrom: dateFrom, dateTo: dateTo, beforeUS: beforeUS,
		msgDomains: msgDomains, evtDomains: evtDomains, senderDomains: senderDomains,
		limit: limit,
	})
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	items := make([]map[string]any, len(timeline))
	for i, e := range timeline {
		items[i] = e.data
	}

	// Audit-log the read access (REQ-ADM-300).
	s.appendAudit(r.Context(),
		"admin.message_research.read", "",
		store.OutcomeSuccess, "message research query",
		map[string]string{
			"sender":    sender,
			"recipient": recipient,
		})

	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"next":  next,
	})
}

// isMessageTraceSystemEvent reports whether a system_events Action identifies
// a genuine per-message SMTP/delivery decision, as opposed to a connection-
// lifecycle or subsystem-operational event with no envelope, sender, or
// recipient to match a per-message search on (re #214). Message research
// (REQ-ADM-306) is an allowlist rather than a blocklist: system_events is a
// shared ring-buffer fed by several subsystems, and a blocklist keyed on one
// known-bad prefix silently leaks every other non-message action a future
// AppendSystemEvent caller introduces.
//
// The allowlist was derived by enumerating every production AppendSystemEvent
// call site:
//
//   - internal/protosmtp/deliver.go: "smtp.accept" (Subject "message:<hash>"),
//     "smtp.synthetic_accept" (Subject "recipient:<addr>", carries message_id
//     in Metadata when parseable).
//   - internal/protosmtp/ingest.go: "<source>.accept" (Subject
//     "message:<hash>"; source is the IngestSource label -- "ingest",
//     "loopback", "ses_inbound" -- so the literal actions are "ingest.accept",
//     "loopback.accept", "ses_inbound.accept").
//   - internal/protosmtp/deliver_attpol.go: "smtp.attpol", the per-recipient
//     attachment-policy outcome (Subject "recipient:<addr>").
//   - internal/directory/resolve_rcpt.go: "smtp.rcpt.resolve", the SMTP-time
//     accept/reject/defer decision for one recipient (Subject
//     "rcpt:<addr>") -- this is what covers messages rejected before
//     storage; the verdict is carried in Message/Metadata, not the Action.
//   - internal/sesinbound/sesinbound.go: "ses_inbound_received" (Subject
//     "message:<id>").
//
// Excluded as not per-message:
//
//   - internal/imapimport/worker.go's emitDebugEvent: all actions are
//     prefixed "imapimport." (idle.entered/woke, dial.connected/closed,
//     sync.round.failed/completed, noop.tick); Subject is
//     "imapimport:<account-id>", tied to a connection, not a message.
//   - internal/protowebhook/delivery.go: "hook.dispatch.dropped_no_text";
//     Subject is "webhook:<id>", a webhook-dispatch operational outcome, not
//     an SMTP/delivery decision on the message itself.
//
// (internal/protosmtp/deliver.go's "smtp.phase1_rcpt_leak" and
// "smtp.inbound_submission_queued" go to AppendAuditLog, not
// AppendSystemEvent, so they can never reach ListSystemEvents and need no
// entry here.)
func isMessageTraceSystemEvent(action string) bool {
	switch action {
	case "smtp.accept", "smtp.synthetic_accept", "smtp.attpol",
		"smtp.rcpt.resolve", "ses_inbound_received":
		return true
	}
	return strings.HasSuffix(action, ".accept")
}
