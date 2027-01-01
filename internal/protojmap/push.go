package protojmap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/signin"
	"github.com/hanshuebner/herold/internal/store"
)

// stateChangeEvent is the SSE payload defined by RFC 8620 §7.1
// (StateChange object). The "@type" discriminator and the "changed"
// map (accountId -> typeStates) form the spec-mandated shape; we never
// elide either because clients dispatch on the @type tag.
type stateChangeEvent struct {
	Type    string                   `json:"@type"`
	Changed map[Id]map[string]string `json:"changed"`
}

// changeFeedPoller decouples the EventSource handler from the change
// feed. Production wiring uses store.Metadata.ReadChangeFeed; tests
// substitute a poller that fires whenever a ChangeFeedSignal channel
// is closed/sent on, so they do not need to drive a real polling
// loop.
type changeFeedPoller func(ctx context.Context, pid store.PrincipalID, fromSeq store.ChangeSeq, max int) ([]store.StateChange, error)

// handleEventSource is GET /jmap/eventsource (RFC 8620 §7.3). The
// server emits SSE events of "@type": "StateChange" whenever a change
// in one of the requested types lands on the per-principal feed.
//
// Query params:
//
//	types=Mailbox,Email   — comma-separated JMAP type names; empty/"*"
//	                         means "every registered type"
//	closeafter=state      — close the connection after the first
//	                         StateChange event
//	ping=N                — heartbeat interval in seconds (default
//	                         from Options.PushPingInterval)
//
// Concurrency: one goroutine per session feeds the SSE writer; both
// the HTTP request context and the server's Close() cancel it. We
// register no per-server background loop — every push session is
// owned by the request goroutine.
func (s *Server) handleEventSource(w http.ResponseWriter, r *http.Request) {
	p, ok := PrincipalFromContext(r.Context())
	if !ok {
		WriteJMAPError(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteJMAPError(w, http.StatusInternalServerError,
			"serverFail", "streaming unsupported")
		return
	}
	q := r.URL.Query()
	types := parseEventSourceTypes(q.Get("types"))
	closeAfterState := q.Get("closeafter") == "state"
	ping := s.opts.PushPingInterval
	if v := q.Get("ping"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			ping = time.Duration(n) * time.Second
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	log := loggerFromContext(r.Context(), s.log)
	log.Info("eventsource.open",
		"activity", "user",
		"principal_id", uint64(p.ID),
		"types", q.Get("types"),
		"closeafter", q.Get("closeafter"),
	)

	// The stream ends with the account's sign-ins (re #642).
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	mark, _ := ctx.Value(ctxKeySignInMark).(uint64) // set by requireAuth
	hold := signin.New(ctx, s.store.Meta(), s.clk, p.ID, mark, cancel)
	defer hold.Release()

	poll := changeFeedPoller(s.store.Meta().ReadChangeFeed)
	if err := s.runEventSource(ctx, log, w, flusher, p, types, closeAfterState, ping, poll); err != nil {
		if !errors.Is(err, context.Canceled) {
			log.Debug("eventsource.exit",
				"activity", "user",
				"err", err,
				"principal_id", uint64(p.ID),
			)
		}
	}
	log.Info("eventsource.close",
		"activity", "user",
		"principal_id", uint64(p.ID),
	)
}

// runEventSource is the core push loop. Split out from handleEventSource
// so unit tests drive it with a synthetic ResponseWriter and a mock
// poller. The loop terminates when ctx is done, the underlying writer
// errors, or closeAfterState fires.
func (s *Server) runEventSource(
	ctx context.Context,
	log *slog.Logger,
	w http.ResponseWriter,
	flusher http.Flusher,
	p store.Principal,
	types map[string]struct{},
	closeAfterState bool,
	ping time.Duration,
	poll changeFeedPoller,
) error {
	// pollInterval is how often we ask the change feed for new
	// entries when no signal source is wired. The fakestore is in-
	// memory so this is the only available cadence for now; the
	// production storesqlite/storepg implementation can layer a
	// LISTEN/NOTIFY-style trigger over the same reader.
	const pollInterval = 100 * time.Millisecond

	// Prime cursor to the current max seq across all kinds for this
	// principal so we do not re-walk the entire historical change feed
	// on connect. The client already has authoritative state via the
	// /Foo/get and /Foo/changes calls it issues against the same JMAP
	// session; replaying old changes here just produces a sustained
	// burst of StateChange events (one per coalesce window per 256-row
	// batch) that the client answers with /changes calls. On a freshly
	// imported mailbox that historical feed is 100k+ rows long. We
	// best-effort the priming: if the lookup fails we fall back to 0
	// and accept the noise rather than refusing the subscription.
	var cursor store.ChangeSeq
	if seq, err := s.store.Meta().GetMaxChangeSeqForPrincipal(ctx, p.ID); err == nil {
		cursor = seq
	} else {
		log.Warn("eventsource.prime_cursor_failed",
			"activity", "internal",
			"err", err,
			"principal_id", uint64(p.ID),
		)
	}

	// lastPushedState holds, per JMAP type name, the state string most
	// recently sent to THIS subscription (RFC 8620 §7.1: "changed" lists
	// only the types whose state changed since the last StateChange this
	// subscription received). It starts empty so the first push below
	// reports every subscribed type regardless of its value; a
	// reconnecting client starts a fresh runEventSource call and
	// therefore a fresh empty map, which is why the first push after
	// every connect still carries the full set.
	lastPushedState := map[string]string{}

	// Emit one initial StateChange immediately after priming so the
	// client has authoritative current state for every subscribed type
	// without having to wait for the next change. This also closes the
	// race in which a change lands between the client's last /Foo/get
	// and the server priming its cursor — the initial event re-asserts
	// state, the client compares against its cache, and refetches only
	// if they differ. closeafter=state is satisfied by this event.
	if ev, full, err := s.buildStateChange(ctx, p, types, lastPushedState); err == nil {
		if err := writeSSEStateChange(w, ev); err != nil {
			return err
		}
		flusher.Flush()
		lastPushedState = full
		if closeAfterState {
			return nil
		}
	} else {
		log.Warn("eventsource.initial_state_failed",
			"activity", "internal",
			"err", err,
			"principal_id", uint64(p.ID),
		)
	}

	pendingChanged := false
	// flushTimer starts as a nil channel so select skips it; a real
	// timer is created on the first matched change via s.clk.After
	// with PushCoalesceWindow.
	var flushTimer <-chan time.Time

	pollTimer := s.clk.After(pollInterval)
	pingTimer := s.clk.After(ping)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-pollTimer:
			pollTimer = s.clk.After(pollInterval)
			changes, err := poll(ctx, p.ID, cursor, 256)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return err
				}
				log.Warn("eventsource.read_failed",
					"activity", "internal",
					"err", err,
					"principal_id", uint64(p.ID),
				)
				continue
			}
			// Per REQ-EXTIMG-BG-INTERNAL-12: only arm the flush timer
			// when a polled change is user-visible (a kind the
			// subscription cares about AND cause = 'user'). A polling
			// cycle that sees only cause = 'background' rows
			// (extimg internalize-worker, REQ-EXTIMG-BG-INTERNAL-15)
			// advances the cursor silently -- no SSE event, no
			// /changes round-trip on the SPA. The production poller
			// already filters cause = 'user' at the SQL layer; this
			// loop-side guard is defence-in-depth and the seam tests
			// drive against (a synthetic poller can surface
			// background rows and we still suppress the flush). The
			// InternalizeStatus type is treated as user-visible: it
			// is the dedicated push channel introduced by
			// REQ-EXTIMG-BG-INTERNAL-22 and is not pollable from the
			// change feed (it has no EntityKind row), so it surfaces
			// only via the row-based jmap_states snapshot in
			// collectStateMap.
			matchedUserVisible := false
			for _, c := range changes {
				if c.Seq > cursor {
					cursor = c.Seq
				}
				if matchesEventSourceType(types, c.Kind) {
					if c.Cause == "" || c.Cause == store.ChangeCauseUser {
						matchedUserVisible = true
					}
				}
			}
			if matchedUserVisible && !pendingChanged {
				pendingChanged = true
				flushTimer = s.clk.After(s.opts.PushCoalesceWindow)
			}
		case <-flushTimer:
			flushTimer = nil
			if !pendingChanged {
				continue
			}
			pendingChanged = false
			ev, full, err := s.buildStateChange(ctx, p, types, lastPushedState)
			if err != nil {
				log.Warn("eventsource.state_failed",
					"activity", "internal",
					"err", err,
					"principal_id", uint64(p.ID),
				)
				continue
			}
			lastPushedState = full
			if len(ev.Changed[AccountIDForPrincipal(p.ID)]) == 0 {
				// Every subscribed type's state matches what this
				// subscription was last sent (RFC 8620 §7.1: "changed"
				// lists only types whose state changed). The polling
				// cycle that armed this flush saw a change-feed row for
				// a type we are not subscribed to, or re-derived the
				// same value; either way there is nothing to report.
				continue
			}
			if err := writeSSEStateChange(w, ev); err != nil {
				return err
			}
			flusher.Flush()
			if closeAfterState {
				return nil
			}
		case <-pingTimer:
			pingTimer = s.clk.After(ping)
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return err
			}
			flusher.Flush()
			log.Debug("eventsource.ping",
				"activity", "poll",
				"principal_id", uint64(p.ID),
			)
		}
	}
}

// buildStateChange assembles a single StateChange payload using the
// same per-type state-derivation rules each JMAP datatype applies for
// its own /get and /changes responses. For Email / Mailbox / Thread
// that means the maximum change-feed seq for the corresponding entity
// kind (so a delivery into the inbox bumps the state without anybody
// having to call IncrementJMAPState); for Identity / EmailSubmission /
// VacationResponse it is still the per-kind counter on the
// jmap_states row, since those datatypes mutate exclusively through
// JMAP /set and the row is the authoritative source.
//
// Mismatching the data side here is the canonical "new mail arrives
// but the inbox does not refresh" failure: clients early-return when
// the pushed state string equals the one they already cached.
//
// last is the full per-type state map most recently sent to this
// subscription (empty on the first call of a connection). Per RFC 8620
// §7.1 the returned event's "changed" map carries only the types whose
// state differs from last — a type whose value did not move since the
// last push to this subscription must not be reported again, even
// though it is still computed here (so the caller can compare it on
// the next call). full is the complete newly-derived map the caller
// should remember as "last" for its next comparison.
func (s *Server) buildStateChange(ctx context.Context, p store.Principal, types map[string]struct{}, last map[string]string) (ev stateChangeEvent, full map[string]string, err error) {
	full, err = s.collectStateMap(ctx, p, types)
	if err != nil {
		return stateChangeEvent{}, nil, err
	}
	changed := make(map[string]string, len(full))
	for typeName, state := range full {
		if lastState, ok := last[typeName]; !ok || lastState != state {
			changed[typeName] = state
		}
	}
	return stateChangeEvent{
		Type: "StateChange",
		Changed: map[Id]map[string]string{
			AccountIDForPrincipal(p.ID): changed,
		},
	}, full, nil
}

// collectStateMap returns the typeName -> state-string map for the
// types the EventSource subscription requested. Types not in the
// subscription are skipped; types with no derivation rule are also
// skipped (rather than reporting "0" and lying that nothing changed).
func (s *Server) collectStateMap(ctx context.Context, p store.Principal, types map[string]struct{}) (map[string]string, error) {
	out := make(map[string]string, 6)

	// Change-feed-derived types. We fetch only the ones the
	// subscription cares about; the SQL store implements
	// GetMaxChangeSeqForKind as an indexed MAX() so each call is
	// cheap.
	feedKinds := []struct {
		typeName string
		kind     store.EntityKind
	}{
		{"Mailbox", store.EntityKindMailbox},
		{"Email", store.EntityKindEmail},
		{"Thread", store.EntityKindEmail}, // Threads are derived from Email mutations.
		// Chat datatypes share the same per-principal change feed; the
		// state value reported in the StateChange payload is the max
		// change-feed seq for that EntityKind, mirroring the Email path.
		{"Conversation", store.EntityKindConversation},
		{"Message", store.EntityKindChatMessage},
		{"Membership", store.EntityKindMembership},
	}
	for _, fk := range feedKinds {
		if !matchesEventSourceTypeName(types, fk.typeName) {
			continue
		}
		if _, ok := out[fk.typeName]; ok {
			continue // de-dupe: Email and Thread share the same kind.
		}
		seq, err := s.store.Meta().GetMaxChangeSeqForKind(ctx, p.ID, fk.kind)
		if err != nil {
			return nil, fmt.Errorf("max change seq %s: %w", fk.typeName, err)
		}
		out[fk.typeName] = strconv.FormatUint(uint64(seq), 10)
	}

	// jmap_states-derived types — only fetch the row when at least one
	// row-based subscriber needs it. InternalizeStatus joins this set
	// per REQ-EXTIMG-BG-INTERNAL-22: the extimg internalize-worker
	// bumps jmap_states.internalize_status_state once per processed
	// batch and writes a paired EntityKindInternalizeStatus state_changes
	// row that arms the push flush; the SPA then refreshes the
	// urn:netzhansa:params:jmap:internalize-status session capability.
	// FileShare joins the same row-based set (REQ-SHARE-40): its state
	// counter is bumped on every FileShare/set mutation.
	rowTypes := []string{"Calendar", "CalendarEvent", "Identity", "EmailSubmission", "VacationResponse", "InternalizeStatus", "FileShare", "EmailBulkJob", "ExternalAccount"}
	rowNeeded := false
	for _, t := range rowTypes {
		if matchesEventSourceTypeName(types, t) {
			rowNeeded = true
			break
		}
	}
	if rowNeeded {
		st, err := s.store.Meta().GetJMAPStates(ctx, p.ID)
		if err != nil {
			return nil, fmt.Errorf("get jmap states: %w", err)
		}
		if matchesEventSourceTypeName(types, "Calendar") {
			out["Calendar"] = strconv.FormatInt(st.Calendar, 10)
		}
		if matchesEventSourceTypeName(types, "CalendarEvent") {
			out["CalendarEvent"] = strconv.FormatInt(st.CalendarEvent, 10)
		}
		if matchesEventSourceTypeName(types, "Identity") {
			out["Identity"] = strconv.FormatInt(st.Identity, 10)
		}
		if matchesEventSourceTypeName(types, "EmailSubmission") {
			out["EmailSubmission"] = strconv.FormatInt(st.EmailSubmission, 10)
		}
		if matchesEventSourceTypeName(types, "VacationResponse") {
			out["VacationResponse"] = strconv.FormatInt(st.VacationResponse, 10)
		}
		if matchesEventSourceTypeName(types, "InternalizeStatus") {
			out["InternalizeStatus"] = strconv.FormatInt(st.InternalizeStatus, 10)
		}
		if matchesEventSourceTypeName(types, "FileShare") {
			out["FileShare"] = strconv.FormatInt(st.FileShare, 10)
		}
		if matchesEventSourceTypeName(types, "EmailBulkJob") {
			out["EmailBulkJob"] = strconv.FormatInt(st.EmailBulkJob, 10)
		}
		if matchesEventSourceTypeName(types, "ExternalAccount") {
			out["ExternalAccount"] = strconv.FormatInt(st.ExternalAccount, 10)
		}
	}
	return out, nil
}

// writeSSEStateChange emits a single SSE event in the wire form
// mandated by RFC 8620 §7.3:
//
//	event: state
//	data: <json>
//	id: <opaque>
//
// followed by a blank line. We omit the id field; clients that
// reconnect supply the Last-Event-ID header which we ignore in v1
// (we treat each connection as a fresh subscription).
func writeSSEStateChange(w http.ResponseWriter, ev stateChangeEvent) error {
	body, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("marshal state change: %w", err)
	}
	if _, err := fmt.Fprintf(w, "event: state\ndata: %s\n\n", body); err != nil {
		return err
	}
	return nil
}

// parseEventSourceTypes parses the ?types= query parameter. An empty
// or "*" value means "every type"; other values are comma-separated
// JMAP type names. Unknown names are accepted and just never match.
func parseEventSourceTypes(raw string) map[string]struct{} {
	out := make(map[string]struct{})
	if raw == "" || raw == "*" {
		return nil // nil means "all types"
	}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out[part] = struct{}{}
	}
	return out
}

// matchesEventSourceType maps a store EntityKind to a JMAP type name
// and reports whether the client subscribed to it.
func matchesEventSourceType(types map[string]struct{}, kind store.EntityKind) bool {
	return matchesEventSourceTypeName(types, entityKindToJMAPType(kind))
}

func matchesEventSourceTypeName(types map[string]struct{}, name string) bool {
	if types == nil { // all types
		return name != ""
	}
	if name == "" {
		return false
	}
	_, ok := types[name]
	return ok
}

// entityKindToJMAPType maps the change-feed EntityKind enum to the
// corresponding JMAP type name. Unknown kinds map to "" so they never
// match any subscription.
func entityKindToJMAPType(k store.EntityKind) string {
	switch k {
	case store.EntityKindMailbox:
		return "Mailbox"
	case store.EntityKindEmail:
		return "Email"
	case store.EntityKindEmailSubmission:
		return "EmailSubmission"
	case store.EntityKindIdentity:
		return "Identity"
	case store.EntityKindVacationResponse:
		return "VacationResponse"
	case store.EntityKindConversation:
		return "Conversation"
	case store.EntityKindChatMessage:
		return "Message"
	case store.EntityKindMembership:
		return "Membership"
	case store.EntityKindCalendar:
		return "Calendar"
	case store.EntityKindCalendarEvent:
		return "CalendarEvent"
	case store.EntityKindInternalizeStatus:
		return "InternalizeStatus"
	case store.EntityKindExternalAccount:
		return "ExternalAccount"
	default:
		return ""
	}
}
