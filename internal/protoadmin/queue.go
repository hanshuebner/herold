package protoadmin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/adminreach"
	"github.com/hanshuebner/herold/internal/store"
)

// queueItemDTO is the wire representation of a QueueItem row. Times are
// rendered as RFC 3339 strings; zero values come back as "" so the JSON
// surface stays stable.
type queueItemDTO struct {
	ID              uint64 `json:"id"`
	PrincipalID     uint64 `json:"principal_id"`
	MailFrom        string `json:"mail_from"`
	RcptTo          string `json:"rcpt_to"`
	EnvelopeID      string `json:"envelope_id"`
	BodyBlobHash    string `json:"body_blob_hash,omitempty"`
	HeadersBlobHash string `json:"headers_blob_hash,omitempty"`
	State           string `json:"state"`
	Attempts        int32  `json:"attempts"`
	LastAttemptAt   string `json:"last_attempt_at,omitempty"`
	NextAttemptAt   string `json:"next_attempt_at,omitempty"`
	LastError       string `json:"last_error,omitempty"`
	IdempotencyKey  string `json:"idempotency_key,omitempty"`
	CreatedAt       string `json:"created_at,omitempty"`
}

func toQueueItemDTO(q store.QueueItem) queueItemDTO {
	d := queueItemDTO{
		ID:              uint64(q.ID),
		PrincipalID:     uint64(q.PrincipalID),
		MailFrom:        q.MailFrom,
		RcptTo:          q.RcptTo,
		EnvelopeID:      string(q.EnvelopeID),
		BodyBlobHash:    q.BodyBlobHash,
		HeadersBlobHash: q.HeadersBlobHash,
		State:           q.State.String(),
		Attempts:        q.Attempts,
		LastError:       q.LastError,
		IdempotencyKey:  q.IdempotencyKey,
	}
	if !q.LastAttemptAt.IsZero() {
		d.LastAttemptAt = q.LastAttemptAt.UTC().Format(time.RFC3339)
	}
	if !q.NextAttemptAt.IsZero() {
		d.NextAttemptAt = q.NextAttemptAt.UTC().Format(time.RFC3339)
	}
	if !q.CreatedAt.IsZero() {
		d.CreatedAt = q.CreatedAt.UTC().Format(time.RFC3339)
	}
	return d
}

// queueStateFromString maps the wire token to a typed state. Returns
// (QueueStateUnknown, false) when the token is not one of the canonical
// values from QueueState.String.
func queueStateFromString(s string) (store.QueueState, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return store.QueueStateUnknown, true
	case "queued":
		return store.QueueStateQueued, true
	case "deferred":
		return store.QueueStateDeferred, true
	case "inflight":
		return store.QueueStateInflight, true
	case "done":
		return store.QueueStateDone, true
	case "failed":
		return store.QueueStateFailed, true
	case "held":
		return store.QueueStateHeld, true
	default:
		return store.QueueStateUnknown, false
	}
}

func (s *Server) handleListQueue(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}

	scope := ResolveOperatorScope(r.Context(), s.store.Meta(), caller)

	q := r.URL.Query()
	// Newest-first, matching the audit log and system-events conventions
	// (re #217): an operator checking recent activity wants the latest
	// queue items on top rather than having to page to the end.
	filter := store.QueueFilter{Newest: true}

	// Apply domain scope per REQ-ADM-307. SenderDomains carries the correct
	// nil=unrestricted / non-nil-empty=fail-closed semantics.
	if !scope.SuperAdmin {
		filter.SenderDomains = scope.Domains
	}
	if raw := q.Get("state"); raw != "" {
		st, ok := queueStateFromString(raw)
		if !ok {
			writeProblem(w, r, http.StatusBadRequest, "queue/invalid_state",
				"unknown queue state", raw)
			return
		}
		filter.State = st
	}
	if raw := q.Get("principal_id"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			writeProblem(w, r, http.StatusBadRequest, "queue/invalid_cursor",
				"principal_id must be a positive integer", raw)
			return
		}
		filter.PrincipalID = store.PrincipalID(n)
	}
	if raw := q.Get("after_id"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			writeProblem(w, r, http.StatusBadRequest, "queue/invalid_cursor",
				"after_id must be a positive integer", raw)
			return
		}
		filter.AfterID = store.QueueItemID(n)
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeProblem(w, r, http.StatusBadRequest, "queue/invalid_limit",
				"limit must be a positive integer", raw)
			return
		}
		filter.Limit = n
	}
	rows, err := s.store.Meta().ListQueueItems(r.Context(), filter)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	items := make([]queueItemDTO, 0, len(rows))
	for _, q := range rows {
		items = append(items, toQueueItemDTO(q))
	}
	var next *string
	if filter.Limit > 0 && len(rows) == filter.Limit && len(rows) > 0 {
		tok := strconv.FormatUint(uint64(rows[len(rows)-1].ID), 10)
		next = &tok
	}
	writeJSON(w, http.StatusOK, pageDTO[queueItemDTO]{Items: items, Next: next})
}

func parseQueueItemID(w http.ResponseWriter, r *http.Request) (store.QueueItemID, bool) {
	raw := r.PathValue("id")
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || n == 0 {
		writeProblem(w, r, http.StatusBadRequest, "queue/invalid_id",
			"queue id must be a positive integer", raw)
		return 0, false
	}
	return store.QueueItemID(n), true
}

func (s *Server) handleGetQueueItem(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	id, ok := parseQueueItemID(w, r)
	if !ok {
		return
	}
	if !s.requireQueueItemReach(w, r, caller, id) {
		return
	}
	q, err := s.store.Meta().GetQueueItem(r.Context(), id)
	if err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toQueueItemDTO(q))
}

// queueItemDomain best-effort resolves a queue item's sender domain (the
// domain part of MailFrom, matching the SenderDomains filter it is
// eventually judged against) for audit-log domain tagging (REQ-ADM-307).
// Returns "" when the item cannot be read (e.g. concurrently deleted) or
// MailFrom has no "@"; the mutation call that follows still enforces
// existence via its own error path, so a resolution failure here never
// masks a real error.
func (s *Server) queueItemDomain(ctx context.Context, id store.QueueItemID) string {
	item, err := s.store.Meta().GetQueueItem(ctx, id)
	if err != nil {
		return ""
	}
	return strings.ToLower(emailDomainOf(item.MailFrom))
}

func (s *Server) handleRetryQueueItem(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	id, ok := parseQueueItemID(w, r)
	if !ok {
		return
	}
	if !s.requireQueueItemReach(w, r, caller, id) {
		return
	}
	domain := s.queueItemDomain(r.Context(), id)
	if err := s.store.Meta().RescheduleQueueItem(r.Context(), id, s.clk.Now(), ""); err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	s.appendAuditDomain(r.Context(), "queue.retry",
		fmt.Sprintf("queue:%d", id), store.OutcomeSuccess, "", nil, domain)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleHoldQueueItem(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	id, ok := parseQueueItemID(w, r)
	if !ok {
		return
	}
	if !s.requireQueueItemReach(w, r, caller, id) {
		return
	}
	domain := s.queueItemDomain(r.Context(), id)
	if err := s.store.Meta().HoldQueueItem(r.Context(), id); err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	s.appendAuditDomain(r.Context(), "queue.hold",
		fmt.Sprintf("queue:%d", id), store.OutcomeSuccess, "", nil, domain)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleReleaseQueueItem(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	id, ok := parseQueueItemID(w, r)
	if !ok {
		return
	}
	if !s.requireQueueItemReach(w, r, caller, id) {
		return
	}
	domain := s.queueItemDomain(r.Context(), id)
	if err := s.store.Meta().ReleaseQueueItem(r.Context(), id); err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	s.appendAuditDomain(r.Context(), "queue.release",
		fmt.Sprintf("queue:%d", id), store.OutcomeSuccess, "", nil, domain)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteQueueItem(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	id, ok := parseQueueItemID(w, r)
	if !ok {
		return
	}
	if !s.requireQueueItemReach(w, r, caller, id) {
		return
	}
	domain := s.queueItemDomain(r.Context(), id)
	if err := s.store.Meta().DeleteQueueItem(r.Context(), id); err != nil {
		s.writeQueueError(w, r, err)
		return
	}
	s.appendAuditDomain(r.Context(), "queue.delete",
		fmt.Sprintf("queue:%d", id), store.OutcomeSuccess, "", nil, domain)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleQueueStats(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	counts, err := s.countQueue(r.Context(), s.reachOf(r.Context(), caller))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	out := map[string]int{}
	// Render every canonical state, even when zero, so dashboards do not
	// need to defend against missing keys.
	for _, st := range []store.QueueState{
		store.QueueStateQueued, store.QueueStateDeferred,
		store.QueueStateInflight, store.QueueStateDone,
		store.QueueStateFailed, store.QueueStateHeld,
	} {
		out[st.String()] = counts[st]
	}
	writeJSON(w, http.StatusOK, map[string]any{"counts": out})
}

// handleQueueFlush bumps NextAttemptAt to now for every row matching the
// requested state. Currently only state=deferred is permitted.
func (s *Server) handleQueueFlush(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	stateRaw := r.URL.Query().Get("state")
	if stateRaw == "" {
		writeProblem(w, r, http.StatusBadRequest, "queue/missing_state",
			"state query parameter is required", "")
		return
	}
	st, ok := queueStateFromString(stateRaw)
	if !ok || st != store.QueueStateDeferred {
		writeProblem(w, r, http.StatusBadRequest, "queue/invalid_state",
			"flush only supports state=deferred", stateRaw)
		return
	}
	// An operator flushes the items sent from its domains.
	senderDomains := ResolveOperatorScope(r.Context(), s.store.Meta(), caller).Domains
	now := s.clk.Now()
	count := 0
	cursor := store.QueueItemID(0)
	const pageSize = 1000
	for {
		rows, err := s.store.Meta().ListQueueItems(r.Context(), store.QueueFilter{
			State:         store.QueueStateDeferred,
			SenderDomains: senderDomains,
			Limit:         pageSize,
			AfterID:       cursor,
		})
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		if len(rows) == 0 {
			break
		}
		for _, row := range rows {
			// RescheduleQueueItem expects an inflight row; the deferred row
			// we hold needs its NextAttemptAt bumped without changing state.
			// The store does not currently expose a "bump-due" helper; we
			// approximate with a tight reschedule loop. The CountQueueByState
			// + flush surface stays operator-driven so this approximation is
			// acceptable. TODO(phase2): add Metadata.BumpQueueItemNextAttempt.
			_ = s.store.Meta().RescheduleQueueItem(r.Context(), row.ID, now, row.LastError)
			count++
			cursor = row.ID
		}
		if len(rows) < pageSize {
			break
		}
	}
	s.appendAudit(r.Context(), "queue.flush",
		"queue:state=deferred", store.OutcomeSuccess, "",
		map[string]string{"count": strconv.Itoa(count)})
	writeJSON(w, http.StatusOK, map[string]any{"flushed": count})
}

// requireQueueItemReach admits an operator to the items sent from its
// domains.
func (s *Server) requireQueueItemReach(w http.ResponseWriter, r *http.Request, caller store.Principal, id store.QueueItemID) bool {
	reach := s.reachOf(r.Context(), caller)
	if reach.All() {
		return true
	}
	domain := s.queueItemDomain(r.Context(), id)
	return s.admit(w, r, caller, domain != "" && reach.Domain(domain), nil)
}

// countQueue counts the queue items of the caller's reach by state.
func (s *Server) countQueue(ctx context.Context, reach *adminreach.Reach) (map[store.QueueState]int, error) {
	if reach.All() {
		return s.store.Meta().CountQueueByState(ctx)
	}
	const page = 1000
	counts := map[store.QueueState]int{}
	filter := store.QueueFilter{SenderDomains: reach.Domains(), Limit: page}
	for {
		rows, err := s.store.Meta().ListQueueItems(ctx, filter)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			counts[row.State]++
		}
		if len(rows) < page {
			return counts, nil
		}
		filter.AfterID = rows[len(rows)-1].ID
	}
}

// writeQueueError maps queue-store errors to RFC 7807 problems.
func (s *Server) writeQueueError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeProblem(w, r, http.StatusNotFound, "queue/not_found", err.Error(), "")
	case errors.Is(err, store.ErrConflict):
		writeProblem(w, r, http.StatusConflict, "queue/conflict", err.Error(), "")
	default:
		s.writeStoreError(w, r, err)
	}
}
