package webpush

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/mail"
	"strings"
	"unicode/utf8"

	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/store"
)

// PayloadCapBytes is the per-field byte cap for free-text payload
// fields per REQ-PROTO-125 (subject, preview, chat text). The cap is
// expressed in bytes (not runes) so the encoded payload size is
// bounded; we use UTF-8-safe truncation (truncateUTF8) so we never
// emit a partial code point.
const PayloadCapBytes = 80

// buildPayloadResult is the (bytes, coalesce-tag) pair the dispatcher
// hands forward. The coalesce-tag is empty in 3.8b — Wave 3.8c will
// populate it with a stable per-thread / per-conversation key so
// REQ-PROTO-124 coalescing can replace stacked notifications.
type buildPayloadResult struct {
	JSON         []byte
	CoalesceTag  string
	OriginatorID uint64
}

// BuildPayload constructs the privacy-capped JSON payload the
// dispatcher will encrypt and POST to the push endpoint, plus a
// coalesce-tag the dispatcher uses to replace stacked notifications
// per REQ-PROTO-124. Per REQ-PROTO-125 the payload never carries full
// message bodies — subjects + 80-char previews for mail, 80-char
// excerpts (or [image] / [reaction] markers) for chat, structured
// fields only for calendar.
//
// The dispatcher consults notificationRules (rules.go) before calling
// BuildPayload; events the rule denies never reach this path.
func BuildPayload(ctx context.Context, st store.Store, ev store.StateChange) (buildPayloadResult, error) {
	switch ev.Kind {
	case store.EntityKindEmail:
		return buildEmailPayload(ctx, st, ev)
	case store.EntityKindChatMessage:
		return buildChatPayload(ctx, st, ev)
	case store.EntityKindCalendarEvent:
		return buildCalendarEventPayload(ctx, st, ev)
	case store.EntityKindExternalAccount:
		return buildExternalAccountPayload(ctx, st, ev)
	default:
		return buildPayloadResult{}, errUnsupportedKind
	}
}

// errUnsupportedKind is returned when the change-feed event's Kind is
// outside the set of push-eligible types. The dispatcher treats this
// as "skip" — not every state-change kind warrants a push (mailbox
// renames, identity edits, address-book churn). Email, ChatMessage,
// CalendarEvent and ExternalAccount fan out to push subscribers.
var errUnsupportedKind = errors.New("webpush: event kind not push-eligible")

// stateChangeBase carries the RFC 8620 §7.3 StateChange discriminator
// fields embedded into every push payload. Kept as a separate struct so
// each per-kind payload (email, chat, calendar) embeds exactly the same
// envelope shape: clients dispatch on AtType and resolve the changed
// states through Changed; everything else on the parent struct is
// herold-specific preview metadata that suite uses to render OS
// notifications without a follow-up /get round-trip.
type stateChangeBase struct {
	AtType  string                       `json:"@type"`
	Changed map[string]map[string]string `json:"changed"`
}

// newStateChangeBase builds the JMAP StateChange envelope for a given
// principal + datatype + state value. Format mirrors
// internal/protojmap/push.go (the EventSource path).
func newStateChangeBase(pid store.PrincipalID, jmapTypeName, state string) stateChangeBase {
	return stateChangeBase{
		AtType: "StateChange",
		Changed: map[string]map[string]string{
			fmt.Sprintf("a%d", pid): {jmapTypeName: state},
		},
	}
}

// stateValueForKind derives the state-string the StateChange envelope
// carries. For change-feed-derived kinds (Email, ChatMessage,
// CalendarEvent) we surface ev.Seq — every change feed entry has a
// monotonically-rising sequence so this is sufficient to invalidate a
// client's cached state. Mirrors the EventSource derivation in
// internal/protojmap/push.go (collectStateMap).
func stateValueForKind(ev store.StateChange) string {
	return fmt.Sprintf("%d", ev.Seq)
}

type emailPayload struct {
	stateChangeBase
	// Kind is the SW dispatch key consumed by buildNotificationOptions in sw.js.
	// Value is always "mail" for email events. The legacy field "type" is kept
	// alongside for external JMAP clients that may consume the herold-specific
	// preview envelope.
	Kind string `json:"kind"`
	Type string `json:"type"`
	// From is the sender's decoded display name (RFC 2047 encoded words
	// resolved), falling back to the bare address when the header
	// carries no display name (re #347). Never the raw From header.
	From string `json:"from,omitempty"`
	// FromAddress is the sender's bare email address, carried alongside
	// From so a client can resolve an avatar without re-parsing From.
	FromAddress string `json:"fromAddress,omitempty"`
	// Body is the OS notification body text (= email subject). SW reads
	// payload.body to populate the notification body field; Subject is kept as a
	// legacy alias.
	Body    string `json:"body,omitempty"`
	Subject string `json:"subject,omitempty"`
	Preview string `json:"preview,omitempty"`
	Mailbox string `json:"mailbox,omitempty"`
	// EmailID is the JMAP email ID used by the SW's Archive and Mark-Read action
	// handlers (jmapEmailSetArchive / jmapEmailSetSeen). MsgID is kept as a
	// legacy alias.
	EmailID string `json:"emailId,omitempty"`
	MsgID   string `json:"msgid,omitempty"`
	// ThreadID is the JMAP thread ID used by the SW to navigate to the specific
	// thread when the notification body is clicked.
	ThreadID string `json:"threadId,omitempty"`
	// InboxMailboxID is the JMAP mailbox ID of the inbox containing this message.
	// The SW's Archive action issues Email/set {mailboxIds/<inboxMailboxId>: null}
	// to remove the message from the inbox.
	InboxMailboxID string `json:"inboxMailboxId,omitempty"`
}

func buildEmailPayload(ctx context.Context, st store.Store, ev store.StateChange) (buildPayloadResult, error) {
	if ev.Op != store.ChangeOpCreated && ev.Op != store.ChangeOpUpdated {
		return buildPayloadResult{}, errUnsupportedKind
	}
	msgID := store.MessageID(ev.EntityID)
	msg, err := st.Meta().GetMessage(ctx, msgID)
	if err != nil {
		return buildPayloadResult{}, fmt.Errorf("webpush: get email %d: %w", msgID, err)
	}
	// The mailbox this state change pertains to is named by the event's
	// ParentEntityID (set at append time to the exact mailbox the
	// change was recorded for), not by msg.MailboxID: that convenience
	// field resolves to whichever membership has the lowest MailboxID
	// across the whole message, which need not be the membership this
	// event is about (re #472). Every EntityKindEmail change-feed row's
	// ParentEntityID is a real mailbox id (storesqlite/storepg never
	// write it zero for this kind); GetMailboxByID below already
	// tolerates a mailbox that cannot be found by falling back to an
	// empty name, so no separate zero-check is needed here.
	mailboxID := store.MailboxID(ev.ParentEntityID)
	mbox, err := st.Meta().GetMailboxByID(ctx, mailboxID)
	if err != nil {
		// A missing mailbox is not fatal — the message row carries
		// enough envelope data on its own.
		mbox = store.Mailbox{Name: ""}
	}
	subj := truncateUTF8(msg.Envelope.Subject, PayloadCapBytes)
	msgIDStr := fmt.Sprintf("%d", msg.ID)
	fromName, fromAddr := firstAddress(msg.Envelope.From)
	out := emailPayload{
		stateChangeBase: newStateChangeBase(ev.PrincipalID, "Email", stateValueForKind(ev)),
		Kind:            "mail",
		Type:            "email",
		From:            truncateUTF8(fromName, PayloadCapBytes),
		FromAddress:     fromAddr,
		Body:            subj,
		Subject:         subj,
		Mailbox:         mbox.Name,
		EmailID:         msgIDStr,
		MsgID:           msgIDStr,
	}
	// ThreadID is the JMAP thread-id in wire form, matching threadIDForMessage()
	// in internal/protojmap/mail/email/render.go and renderThreadID() in
	// internal/protojmap/mail/thread/methods.go: always "t<n>".
	//
	// Without the "t" prefix, the SPA's loadThread() call sends
	// Thread/get {ids: ["42"]}, the server responds with {id: "t42"},
	// find((t) => t.id === "42") fails, and the thread panel errors
	// silently — the user sees the inbox instead of the notification message.
	//
	// We always emit threadId (even for unthreaded messages where
	// ThreadID==0) so the SW can navigate directly to the thread. For
	// unthreaded messages, JMAP treats the email as its own thread with
	// key "t<emailID>", matching threadIDForMessage's ThreadID==0 branch.
	if msg.ThreadID != 0 {
		out.ThreadID = fmt.Sprintf("t%d", msg.ThreadID)
	} else {
		out.ThreadID = fmt.Sprintf("t%d", msg.ID)
	}
	if mailboxID != 0 {
		out.InboxMailboxID = fmt.Sprintf("%d", mailboxID)
	}
	// REQ-PROTO-125 / Wave 3.8c spec resolution: build the 80-byte
	// preview by re-walking the blob inline via mailparse. This is the
	// cheap path now that the FTS extractor doubles as the preview
	// source. We tolerate every error class (blob fetch miss, parse
	// failure, no plain-text origin) by silently omitting `preview`
	// from the payload — push delivery never blocks on preview
	// extraction.
	if preview := emailPreview(ctx, st, msg); preview != "" {
		out.Preview = truncateUTF8(preview, PayloadCapBytes)
	}

	js, err := json.Marshal(out)
	if err != nil {
		return buildPayloadResult{}, fmt.Errorf("webpush: marshal email payload: %w", err)
	}
	// Coalesce-tag: stable per-thread key so 3.8c can replace
	// stacked notifications for the same thread. We compute it now
	// but leave the dispatcher's HTTP `Topic` header empty in 3.8b;
	// the caller threads the tag through to 3.8c untouched.
	tag := ""
	if msg.ThreadID != 0 {
		tag = fmt.Sprintf("email/%d", msg.ThreadID)
	}
	return buildPayloadResult{JSON: js, CoalesceTag: tag, OriginatorID: uint64(msg.ID)}, nil
}

type chatPayload struct {
	stateChangeBase
	// Kind is the SW dispatch key. Value is always "chat" for chat events.
	Kind string `json:"kind"`
	Type string `json:"type"`
	From string `json:"from,omitempty"`
	// Body is the OS notification body text (= message excerpt). SW reads
	// payload.body to populate the notification body field.
	Body string `json:"body,omitempty"`
	// ConversationID is camelCase to match what sw.js reads as payload.conversationId.
	ConversationID string `json:"conversationId,omitempty"`
	// Text is kept as a legacy alias for Body.
	Text string `json:"text,omitempty"`
}

func buildChatPayload(ctx context.Context, st store.Store, ev store.StateChange) (buildPayloadResult, error) {
	if ev.Op != store.ChangeOpCreated && ev.Op != store.ChangeOpUpdated {
		return buildPayloadResult{}, errUnsupportedKind
	}
	id := store.ChatMessageID(ev.EntityID)
	msg, err := st.Meta().GetChatMessage(ctx, id)
	if err != nil {
		return buildPayloadResult{}, fmt.Errorf("webpush: get chat msg %d: %w", id, err)
	}
	if msg.IsSystem {
		// System messages (call.started, joiner notes) do not push.
		return buildPayloadResult{}, errUnsupportedKind
	}
	out := chatPayload{
		stateChangeBase: newStateChangeBase(ev.PrincipalID, "Message", stateValueForKind(ev)),
		Kind:            "chat",
		Type:            "chat",
		ConversationID:  fmt.Sprintf("%d", msg.ConversationID),
	}
	if msg.SenderPrincipalID != nil {
		if p, err := st.Meta().GetPrincipalByID(ctx, *msg.SenderPrincipalID); err == nil {
			from := p.DisplayName
			if from == "" {
				from = p.CanonicalEmail
			}
			out.From = truncateUTF8(from, PayloadCapBytes)
		}
	}
	switch {
	case strings.TrimSpace(msg.BodyText) != "":
		out.Text = truncateUTF8(msg.BodyText, PayloadCapBytes)
	case len(msg.AttachmentsJSON) > 0:
		out.Text = "[image]"
	case len(msg.ReactionsJSON) > 0:
		out.Text = "[reaction]"
	default:
		out.Text = ""
	}
	// Body mirrors Text so sw.js can read payload.body for the OS notification body.
	out.Body = out.Text
	js, err := json.Marshal(out)
	if err != nil {
		return buildPayloadResult{}, fmt.Errorf("webpush: marshal chat payload: %w", err)
	}
	tag := fmt.Sprintf("chat/%d", msg.ConversationID)
	return buildPayloadResult{JSON: js, CoalesceTag: tag, OriginatorID: uint64(msg.ID)}, nil
}

type calendarPayload struct {
	stateChangeBase
	// Kind is the SW dispatch key. Value is "calendar-invite" to match the
	// case label in buildNotificationOptions (sw.js).
	Kind string `json:"kind"`
	Type string `json:"type"`
	// EventSummary is the event title consumed by sw.js's title formatter:
	// "${from} invited you to ${eventSummary}". Title is kept as a legacy alias.
	EventSummary string `json:"eventSummary,omitempty"`
	Title        string `json:"title,omitempty"`
	// Body is the OS notification body text (= event title). SW reads payload.body.
	Body     string `json:"body,omitempty"`
	From     string `json:"from,omitempty"`
	Start    string `json:"start,omitempty"`
	End      string `json:"end,omitempty"`
	Location string `json:"location,omitempty"`
	// EventUID is the iCalendar UID consumed by sw.js for the notification tag.
	// UID is kept as a legacy alias.
	EventUID string `json:"eventUID,omitempty"`
	UID      string `json:"uid,omitempty"`
}

func buildCalendarEventPayload(ctx context.Context, st store.Store, ev store.StateChange) (buildPayloadResult, error) {
	if ev.Op != store.ChangeOpCreated && ev.Op != store.ChangeOpUpdated {
		return buildPayloadResult{}, errUnsupportedKind
	}
	id := store.CalendarEventID(ev.EntityID)
	cev, err := st.Meta().GetCalendarEvent(ctx, id)
	if err != nil {
		return buildPayloadResult{}, fmt.Errorf("webpush: get calendar event %d: %w", id, err)
	}
	summary := truncateUTF8(cev.Summary, PayloadCapBytes)
	out := calendarPayload{
		stateChangeBase: newStateChangeBase(ev.PrincipalID, "CalendarEvent", stateValueForKind(ev)),
		Kind:            "calendar-invite",
		Type:            "calendar",
		EventSummary:    summary,
		Title:           summary,
		Body:            summary,
		EventUID:        cev.UID,
		UID:             cev.UID,
		From:            cev.OrganizerEmail,
	}
	if !cev.Start.IsZero() {
		out.Start = cev.Start.UTC().Format("2006-01-02T15:04:05Z")
	}
	if !cev.End.IsZero() {
		out.End = cev.End.UTC().Format("2006-01-02T15:04:05Z")
	}
	// Location is in JSCalendarJSON; per REQ-PROTO-125 we surface
	// "structured fields only", so a best-effort lookup of the
	// JSCalendar `locations[*].name` is permitted but we keep the
	// implementation tiny — extracting a single string out of the
	// raw JSON without an extra dependency is fine, but the field is
	// optional and we do not synthesize a fallback. 3.8c may add a
	// dedicated locations parser when the rules engine consults
	// per-event filtering.
	if loc := extractCalendarLocation(cev.JSCalendarJSON); loc != "" {
		out.Location = truncateUTF8(loc, PayloadCapBytes)
	}
	js, err := json.Marshal(out)
	if err != nil {
		return buildPayloadResult{}, fmt.Errorf("webpush: marshal calendar payload: %w", err)
	}
	tag := fmt.Sprintf("calendar/%s", cev.UID)
	return buildPayloadResult{JSON: js, CoalesceTag: tag, OriginatorID: uint64(cev.ID)}, nil
}

// extractCalendarLocation pulls locations[*].name out of a JSCalendar
// JSON blob. Returns "" when the blob is empty, malformed, or has no
// locations — none of those is an error condition for the push
// builder, so we silently fall through to no-location.
func extractCalendarLocation(blob []byte) string {
	if len(blob) == 0 {
		return ""
	}
	var generic struct {
		Locations map[string]struct {
			Name string `json:"name"`
		} `json:"locations"`
	}
	if err := json.Unmarshal(blob, &generic); err != nil {
		return ""
	}
	for _, loc := range generic.Locations {
		if loc.Name != "" {
			return loc.Name
		}
	}
	return ""
}

// emailPreview re-walks msg.Blob through mailparse and returns the
// best-effort plain-text body (REQ-PROTO-125 + Wave 3.8c). Failures —
// blob miss, parse error, no plain-text origin — are debug-logged and
// collapse to "" so the push payload omits the field entirely; we never
// fail a push because the preview could not be built.
//
// The walk is inline (no cache) per the 3.8b reconcile decision; the FTS
// indexer already exercises the same parser on the same bytes, so the
// cost is bounded by message size. The cap on push payloads (REQ-PROTO-125)
// keeps the bytes that actually leave herold to <=80 plus subject /
// envelope chrome.
func emailPreview(ctx context.Context, st store.Store, msg store.Message) string {
	if msg.Blob.Hash == "" {
		return ""
	}
	rc, err := st.Blobs().Get(ctx, msg.Blob.Hash)
	if err != nil {
		slog.Default().LogAttrs(ctx, slog.LevelDebug,
			"webpush: preview blob fetch failed",
			slog.Uint64("message", uint64(msg.ID)),
			slog.String("err", err.Error()))
		return ""
	}
	defer rc.Close()
	body, err := io.ReadAll(rc)
	if err != nil {
		slog.Default().LogAttrs(ctx, slog.LevelDebug,
			"webpush: preview blob read failed",
			slog.Uint64("message", uint64(msg.ID)),
			slog.String("err", err.Error()))
		return ""
	}
	parsed, err := mailparse.Parse(strings.NewReader(string(body)),
		mailparse.NewLenientParseOptions())
	if err != nil {
		slog.Default().LogAttrs(ctx, slog.LevelDebug,
			"webpush: preview parse failed",
			slog.Uint64("message", uint64(msg.ID)),
			slog.String("err", err.Error()))
		return ""
	}
	text, origin := mailparse.ExtractBodyText(parsed)
	if origin == mailparse.BodyTextOriginNone || text == "" {
		return ""
	}
	// Collapse runs of whitespace so the 80-byte preview is dense
	// readable text rather than CRLF-padded headers. ExtractBodyText
	// already strips HTML; here we just normalise whitespace so the
	// truncation cap maximises information density.
	return previewCollapseWhitespace(text)
}

// previewCollapseWhitespace folds runs of whitespace (including
// newlines) into a single space and trims leading/trailing whitespace.
// Mirrors the mail/searchsnippet helper — duplicated here to avoid an
// upward webpush -> protojmap import dependency.
func previewCollapseWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := true
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' || r == '\v' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return strings.TrimSpace(b.String())
}

// firstAddress parses raw (an RFC 5322 address-list header value, e.g.
// store.Envelope.From) and returns the first address's decoded display
// name and bare email address (re #347). RFC 2047 encoded words in the
// display name are resolved by mail.ParseAddressList / mail.ParseAddress
// (net/mail runs a mime.WordDecoder over the phrase internally). name
// falls back to the address when the header carries no display name;
// both return "" when raw is empty or wholly unparseable, leaving the
// caller's payload field omitted rather than showing the raw header.
func firstAddress(raw string) (name, address string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	addrs, err := mail.ParseAddressList(raw)
	if err != nil || len(addrs) == 0 {
		// A single malformed-list address (e.g. a bare unquoted display
		// name with a comma) can still parse as one address; fall back
		// before giving up entirely.
		if a, aErr := mail.ParseAddress(raw); aErr == nil {
			addrs = []*mail.Address{a}
		}
	}
	if len(addrs) == 0 {
		return "", ""
	}
	a := addrs[0]
	name = a.Name
	if name == "" {
		name = a.Address
	}
	return name, a.Address
}

// truncateUTF8 returns s truncated to at most maxBytes bytes, never
// splitting a UTF-8 code point. When s is already short enough the
// original string is returned unchanged.
func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	// Walk back from maxBytes until we land on a UTF-8 boundary
	// (utf8.RuneStart) so we never emit a partial code point.
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
