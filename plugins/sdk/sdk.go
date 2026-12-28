package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	plug "github.com/hanshuebner/herold/internal/plugin"
)

// Manifest is the plugin self-description returned by the initialize RPC.
// It is a convenience type layered over plug.Manifest so plugin authors do
// not have to learn the supervisor-side package.
type Manifest struct {
	Name                  string
	Version               string
	Type                  plug.PluginType
	Lifecycle             plug.Lifecycle
	MaxConcurrentRequests int
	ABIVersion            int
	Capabilities          []string
	OptionsSchema         map[string]plug.OptionSchema
	ShutdownGraceSec      int
	HealthIntervalSec     int
	// Supports advertises optional method-set extensions the plugin
	// implements beyond the type's mandatory contract. The only token
	// recognised today is "resolve_rcpt" (REQ-DIR-RCPT-01).
	Supports []string
	// Temperature is the pinned sampling temperature (Wave 4.1,
	// REQ-FILT-12). A spam-type plugin MUST set this to PinnedTemperature
	// (a pointer to 0) or the supervisor refuses to start it.
	Temperature *float64
}

// PinnedTemperature is temperature 0, the only value the supervisor
// accepts from a spam-type plugin's manifest (REQ-FILT-12). Plugin authors
// set Manifest.Temperature = sdk.PinnedTemperature().
func PinnedTemperature() *float64 {
	z := 0.0
	return &z
}

func (m Manifest) toProtocol() plug.Manifest {
	abi := m.ABIVersion
	if abi == 0 {
		abi = plug.ABIVersion
	}
	return plug.Manifest{
		Name:                  m.Name,
		Version:               m.Version,
		ABIVersion:            abi,
		Type:                  m.Type,
		Lifecycle:             m.Lifecycle,
		Capabilities:          m.Capabilities,
		OptionsSchema:         m.OptionsSchema,
		MaxConcurrentRequests: m.MaxConcurrentRequests,
		ShutdownGraceSec:      m.ShutdownGraceSec,
		HealthIntervalSec:     m.HealthIntervalSec,
		Supports:              m.Supports,
		Temperature:           m.Temperature,
	}
}

// Handler is the minimum surface every plugin exposes. Kind-specific
// plugins additionally implement one of the sub-interfaces below (for
// example DNSHandler). Custom plugins may implement CustomHandler to
// dispatch arbitrary type-specific methods — see herold-echo for the
// canonical example.
type Handler interface {
	OnConfigure(ctx context.Context, opts map[string]any) error
	OnHealth(ctx context.Context) error
	OnShutdown(ctx context.Context) error
}

// DNSHandler corresponds to the dns.* methods in docs/design/server/requirements/11-plugins.md.
type DNSHandler interface {
	DNSPresent(ctx context.Context, in DNSPresentParams) (DNSPresentResult, error)
	DNSCleanup(ctx context.Context, in DNSCleanupParams) error
	DNSList(ctx context.Context, in DNSListParams) ([]DNSRecord, error)
	DNSReplace(ctx context.Context, in DNSPresentParams) (DNSPresentResult, error)
}

// SpamHandler corresponds to the spam.* methods. Retained for one release
// (issue #304 Decision 3) alongside ClassifierHandler: the supervisor
// still accepts plugin type "spam" and treats it as a classifier that
// never returns a category.
type SpamHandler interface {
	SpamClassify(ctx context.Context, in SpamClassifyParams) (SpamClassifyResult, error)
	SpamHealth(ctx context.Context) (SpamHealthResult, error)
}

// ClassifierHandler corresponds to the mail.classify method (plugin type
// "classifier", REQ-FILT-13, Wave 4.3). One call answers both the spam
// verdict and the category, replacing SpamHandler.SpamClassify and
// internal/categorise's direct HTTP call.
type ClassifierHandler interface {
	MailClassify(ctx context.Context, in MailClassifyParams) (MailClassifyResult, error)
}

// EventsHandler corresponds to the events.* methods.
type EventsHandler interface {
	EventsSubscribe(ctx context.Context, in EventsSubscribeParams) (EventsSubscribeResult, error)
	EventsPublish(ctx context.Context, in EventsPublishParams) (EventsPublishResult, error)
	EventsHealth(ctx context.Context) (EventsHealthResult, error)
}

// DirectoryHandler corresponds to the directory.* methods.
type DirectoryHandler interface {
	DirectoryLookup(ctx context.Context, in DirectoryLookupParams) (DirectoryLookupResult, error)
	DirectoryAuthenticate(ctx context.Context, in DirectoryAuthenticateParams) (DirectoryAuthenticateResult, error)
	DirectoryListAliases(ctx context.Context, in DirectoryListAliasesParams) ([]string, error)
}

// ResolveRcptHandler is the optional RCPT-time directory hook
// (REQ-DIR-RCPT-01..12). Plugins that implement it MUST also list
// "resolve_rcpt" in the manifest's supports[] field; the supervisor
// invokes the method only when the manifest declares it.
type ResolveRcptHandler interface {
	ResolveRcpt(ctx context.Context, in ResolveRcptRequest) (ResolveRcptResponse, error)
}

// ResolveRcptRequest is the payload sent by the supervisor at SMTP
// RCPT TO time. Per REQ-DIR-RCPT-12 the hook is inbound-only; the
// supervisor never calls it for submission RCPTs.
type ResolveRcptRequest struct {
	Envelope  ResolveRcptEnvelope `json:"envelope"`
	Recipient string              `json:"recipient"`
	Context   ResolveRcptContext  `json:"context"`
}

// ResolveRcptEnvelope carries the in-flight envelope state available
// pre-DATA. AuthResults summarises SPF/DKIM/DMARC where they are
// already known (typically only SPF survives pre-DATA; DKIM/DMARC
// land after the body); plugins should not assume any field is set.
type ResolveRcptEnvelope struct {
	MailFrom    string `json:"mail_from"`
	HeloDomain  string `json:"helo_domain,omitempty"`
	SourceIP    string `json:"source_ip"`
	Listener    string `json:"listener"`
	AuthResults string `json:"auth_results,omitempty"`
}

// ResolveRcptContext carries supervisor-provided correlation IDs the
// plugin may include in metric / log emissions.
type ResolveRcptContext struct {
	PluginName string `json:"plugin_name"`
	RequestID  string `json:"request_id"`
}

// ResolveRcptResponse is the plugin's per-RCPT verdict. Action is one
// of "accept", "reject", "defer", "fallthrough"; codes default per
// REQ-DIR-RCPT-07 (5.1.1 for reject, 4.5.1 for defer) when omitted.
type ResolveRcptResponse struct {
	Action      string  `json:"action"`
	Reason      string  `json:"reason,omitempty"`
	Code        string  `json:"code,omitempty"`
	PrincipalID *uint64 `json:"principal_id,omitempty"`
	RouteTag    string  `json:"route_tag,omitempty"`
}

// SupportsResolveRcpt is the manifest token a directory plugin lists
// in supports[] to advertise the RCPT-time hook.
const SupportsResolveRcpt = "resolve_rcpt"

// DeliveryHandler corresponds to the delivery.* methods.
type DeliveryHandler interface {
	DeliveryPre(ctx context.Context, in DeliveryPreParams) (DeliveryPreResult, error)
	DeliveryPost(ctx context.Context, in DeliveryPostParams) error
}

// CalendarHandler corresponds to the calendar.* methods (plugin type
// "calendar"). Handlers report failures the server acts on by returning a
// *KindError (see NewKindError); any other error is sent as an internal
// error without a data.kind.
type CalendarHandler interface {
	CalendarUpsertEvent(ctx context.Context, in CalendarUpsertEventParams) (CalendarUpsertEventResult, error)
	CalendarDeleteEvent(ctx context.Context, in CalendarDeleteEventParams) error
	CalendarListCalendars(ctx context.Context, in CalendarListCalendarsParams) (CalendarListCalendarsResult, error)
	CalendarListChanges(ctx context.Context, in CalendarListChangesParams) (CalendarListChangesResult, error)
}

// Calendar param / result types are shared with the server-side typed client.
type (
	CalendarUpsertEventParams = plug.CalendarUpsertEventParams
	CalendarUpsertEventResult = plug.CalendarUpsertEventResult
	CalendarDeleteEventParams = plug.CalendarDeleteEventParams

	CalendarListCalendarsParams = plug.CalendarListCalendarsParams
	CalendarListCalendarsResult = plug.CalendarListCalendarsResult
	CalendarInfo                = plug.CalendarInfo
	CalendarListChangesParams   = plug.CalendarListChangesParams
	CalendarListChangesResult   = plug.CalendarListChangesResult
	CalendarChange              = plug.CalendarChange
	CalendarEventTime           = plug.CalendarEventTime
)

// Calendar error kinds carried in the JSON-RPC error's data.kind.
const (
	KindUnauthorized = plug.CalendarKindUnauthorized
	KindNotFound     = plug.CalendarKindNotFound
	KindTransient    = plug.CalendarKindTransient
	KindInvalid      = plug.CalendarKindInvalid

	KindSyncTokenExpired = plug.CalendarKindSyncTokenExpired
)

// KindError is a handler error that the SDK reports with a structured
// data.kind member, so the server can branch on the failure class.
type KindError struct {
	Kind string
	Msg  string
}

// NewKindError returns a *KindError of the given kind (one of the Kind*
// constants).
func NewKindError(kind, format string, args ...any) *KindError {
	return &KindError{Kind: kind, Msg: fmt.Sprintf(format, args...)}
}

func (e *KindError) Error() string { return e.Kind + ": " + e.Msg }

// CustomHandler lets a plugin declare arbitrary type-specific methods
// beyond the fixed per-type RPCs. Return (nil, ErrMethodNotFound) for
// methods the plugin does not recognise; the SDK translates that into a
// JSON-RPC method-not-found error on the wire.
type CustomHandler interface {
	HandleCustom(ctx context.Context, method string, params json.RawMessage) (any, error)
}

// ErrMethodNotFound is the sentinel a CustomHandler returns for unknown
// methods. The SDK maps it to JSON-RPC code ErrCodeMethodNotFound.
var ErrMethodNotFound = errors.New("sdk: method not found")

// Param / result types. One per RPC method.

// DNSPresentParams carries a zone record to create or upsert.
type DNSPresentParams struct {
	Zone       string `json:"zone"`
	RecordType string `json:"record_type"`
	Name       string `json:"name"`
	Value      string `json:"value"`
	TTL        int    `json:"ttl"`
}

// DNSPresentResult carries the opaque id used for later cleanup.
type DNSPresentResult struct {
	ID string `json:"id"`
}

// DNSCleanupParams targets a previously-created record.
type DNSCleanupParams struct {
	ID string `json:"id"`
}

// DNSListParams is the filter for the list RPC.
type DNSListParams struct {
	Zone       string `json:"zone"`
	RecordType string `json:"record_type"`
	Name       string `json:"name,omitempty"`
}

// DNSRecord is one entry returned by the list RPC.
type DNSRecord struct {
	ID    string `json:"id"`
	Value string `json:"value"`
	TTL   int    `json:"ttl"`
}

// SpamClassifyParams is the payload for spam.classify. The shape
// mirrors internal/spam.Request field-for-field (flat keys, same JSON
// tags) so the supervisor and plugin agree on the wire format without
// a translation layer. Keeping it flat reads better in the LLM prompt
// than a nested envelope/headers map would.
type SpamClassifyParams struct {
	From            []string `json:"from"`
	To              []string `json:"to"`
	Cc              []string `json:"cc,omitempty"`
	Subject         string   `json:"subject"`
	ReplyTo         string   `json:"reply_to,omitempty"`
	ReturnPath      string   `json:"return_path,omitempty"`
	ReceivedDate    string   `json:"received_date,omitempty"`
	ListID          string   `json:"list_id,omitempty"`
	ListUnsubscribe string   `json:"list_unsubscribe,omitempty"`
	Precedence      string   `json:"precedence,omitempty"`
	AutoSubmitted   string   `json:"auto_submitted,omitempty"`
	AuthResults     string   `json:"auth_results,omitempty"`
	// SPF, DKIM, and DMARC each carry one of "pass", "fail", or "none"
	// per method (re #385), mirroring internal/spam.Request field-for-
	// field. "none" means herold has no opinion -- not evaluated, or
	// evaluated with nothing found -- and must never be read as a
	// failure.
	SPF        string `json:"spf"`
	DKIM       string `json:"dkim"`
	DMARC      string `json:"dmarc"`
	FromDomain string `json:"from_domain,omitempty"`
	// AuthSummary states the DMARC outcome as a natural-language,
	// authoritative fact -- e.g. "Sender identity is verified:
	// DMARC-aligned pass for example.com" -- rather than leaving the
	// plugin to infer identity from the bare pass/fail/none tokens
	// (re #383). Empty when DMARC is "none".
	AuthSummary string `json:"auth_summary,omitempty"`
	// LocalSubmission is true when the message was submitted to herold
	// by an authenticated principal of this server (or generated by the
	// server itself) and delivered to a local recipient without
	// crossing the public internet. SPF/DKIM/DMARC are not evaluated
	// for such a message (they read "none"); the sender's identity is
	// established by the submission login, so the absence of a DMARC
	// pass is not evidence of a forged sender.
	LocalSubmission bool   `json:"local_submission,omitempty"`
	BodyExcerpt     string `json:"body_excerpt"`
	// OwnAddresses lists the lower-cased addresses that belong to the
	// principal the message was classified for -- the canonical email,
	// aliases, verified Identity primaries and aliases, and configured
	// IMAP-import account addresses (re #386). A To/Cc address appearing
	// here is one the principal actually receives at, never a scraped
	// address or one "not one the owner uses": that heuristic must not
	// fire against an address listed here. Empty when the message had
	// no local recipient to resolve one for.
	OwnAddresses []string `json:"own_addresses,omitempty"`
	// RecipientNotOwn is true when no To/Cc address is in OwnAddresses
	// (re #396, second round): mirrors internal/spam.Request field-for-
	// field. A conforming plugin adds "recipient_not_own" to its own
	// SpamSignals/HamSignals response when this is true, deterministically
	// -- the server's decisive-signal resolution then does not depend on
	// the model noticing the fact itself.
	RecipientNotOwn bool `json:"recipient_not_own,omitempty"`
	// LinkHostMismatch is true when at least one web link in the
	// message's HTML leads to a host whose registrable domain differs
	// from the From domain (re #552): mirrors internal/spam.Request
	// field-for-field. A fact herold has determined, forwarded to the
	// model as an input to its judgement; it is not a decisive signal and
	// a plugin must not turn it into a verdict by itself.
	LinkHostMismatch bool `json:"link_host_mismatch,omitempty"`
	// DeliveryStatus carries the facts the server extracted when the
	// message is a multipart/report; report-type=delivery-status report
	// (RFC 3464, re #513): the enclosed original's curated headers and
	// a text excerpt of it, plus the report's own Action/Status/
	// remote-MTA diagnostic fields -- mirrors
	// internal/spam.DeliveryStatusInfo field-for-field. Nil when the
	// message is not such a report. The server's own decisive-signal
	// resolution for a backscatter report (an enclosed original not
	// sent by the owner) does not depend on a plugin reading this field
	// -- it is provided so a plugin's own reasoning can also judge a
	// bounce by what bounced, rather than by the notice text alone.
	DeliveryStatus *DeliveryStatusParams `json:"delivery_status,omitempty"`
	// TimeoutMs is the caller's remaining time budget for this call, in
	// milliseconds, as of when the server built the request (issue #331).
	// Run's per-request context wiring (extractTimeout) already reads
	// this generically off every RPC's params and bounds the handler's
	// ctx to it before SpamClassify/MailClassify ever runs, so a handler
	// normally just needs ctx.Deadline(); the field is declared here too
	// so the value is visible on the typed params without redecoding the
	// raw JSON. Zero (absent on the wire) when the caller had no
	// deadline.
	TimeoutMs int64 `json:"timeout_ms,omitempty"`
}

// DeliveryStatusParams mirrors internal/spam.DeliveryStatusInfo
// field-for-field (re #513): the facts extracted from a
// multipart/report; report-type=delivery-status message (RFC 3464).
type DeliveryStatusParams struct {
	EnclosedFrom       string `json:"enclosed_from,omitempty"`
	EnclosedReturnPath string `json:"enclosed_return_path,omitempty"`
	EnclosedTo         string `json:"enclosed_to,omitempty"`
	EnclosedSubject    string `json:"enclosed_subject,omitempty"`
	EnclosedDate       string `json:"enclosed_date,omitempty"`
	EnclosedExcerpt    string `json:"enclosed_excerpt,omitempty"`
	Action             string `json:"action,omitempty"`
	Status             string `json:"status,omitempty"`
	Diagnostic         string `json:"diagnostic,omitempty"`
}

// SpamClassifyResult is the verdict for one message.
type SpamClassifyResult struct {
	Verdict    string  `json:"verdict"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason,omitempty"`
	// SpamSignals and HamSignals are the model-identified traits arguing
	// for and against a spam verdict respectively (re #396): short names
	// such as "unsolicited_bulk_marketing" or "passing_authentication".
	// Optional -- a json_object/none response_format model that omits
	// them leaves both nil; only json_schema mode requires the model to
	// always populate them. internal/spam.Classifier uses a non-empty
	// SpamSignals alongside a "ham" Verdict to flag the record
	// inconsistent (the verdict must follow from the signals the model
	// itself named).
	SpamSignals []string `json:"spam_signals,omitempty"`
	HamSignals  []string `json:"ham_signals,omitempty"`
}

// SpamHealthResult is the shape spam.health returns.
type SpamHealthResult struct {
	OK         bool  `json:"ok"`
	LatencyMsP int64 `json:"latency_ms_p50,omitempty"`
}

// MailClassifyContext carries what the operator granted a classifier
// plugin for one mail.classify call (REQ-FILT-210, ADR-0002): who the
// message is for, where it is headed, the principal's own policy prose,
// and the category vocabulary the plugin may pick from. A category named
// outside Categories is ignored and logged by the server (REQ-FILT-230).
type MailClassifyContext struct {
	// Principal is an opaque identifier (the recipient principal's
	// numeric id, as a string) a plugin may use as a state-scoping key.
	// Empty when the message has no local recipient.
	Principal string `json:"principal,omitempty"`
	// RecipientDomain is the domain part of the recipient address.
	RecipientDomain string `json:"recipient_domain,omitempty"`
	// Prompt is the principal's own categorisation policy in their own
	// words (REQ-FILT-211), with any operator guardrail prepended
	// (REQ-FILT-67). Empty when categorisation is disabled for this
	// principal or no local recipient was found.
	Prompt string `json:"prompt,omitempty"`
	// Categories is the principal's stored category set (REQ-FILT-210).
	// Empty when categorisation is disabled.
	Categories []MailClassifyCategory `json:"categories,omitempty"`
}

// MailClassifyCategory is one entry in MailClassifyContext.Categories.
type MailClassifyCategory struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// MailClassifyParams is the payload for mail.classify (plugin type
// "classifier", Wave 4.3). The embedded SpamClassifyParams carries the
// same message projection spam.classify sends; Context adds what a
// classifier needs to also answer the category question in the same
// call.
type MailClassifyParams struct {
	SpamClassifyParams
	Context MailClassifyContext `json:"context"`
}

// MailClassifyResult is the verdict AND category for one message.
// Category is optional (REQ-FILT-230): empty means uncategorised, and
// the server applies its structural fallback categoriser instead.
type MailClassifyResult struct {
	Verdict    string  `json:"verdict"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason,omitempty"`
	Category   string  `json:"category,omitempty"`
	// SpamSignals and HamSignals mirror SpamClassifyResult's fields
	// (re #396): the structured traits the model relied on, alongside
	// the free-text Reason.
	SpamSignals []string `json:"spam_signals,omitempty"`
	HamSignals  []string `json:"ham_signals,omitempty"`
}

// EventsSubscribeParams is sent once at configure time.
type EventsSubscribeParams struct {
	Types  []string       `json:"types"`
	Filter map[string]any `json:"filter,omitempty"`
}

// EventsSubscribeResult carries the subscription ack.
type EventsSubscribeResult struct {
	Ack bool `json:"ack"`
}

// EventsPublishParams is one event delivered via events.publish.
type EventsPublishParams struct {
	Event map[string]any `json:"event"`
}

// EventsPublishResult is the per-event plugin-side receipt.
type EventsPublishResult struct {
	Ack bool `json:"ack"`
}

// EventsHealthResult is the shape events.health returns.
type EventsHealthResult struct {
	OK        bool  `json:"ok"`
	BacklogMs int64 `json:"backlog_ms,omitempty"`
}

// DirectoryLookupParams is the email argument for directory.lookup.
type DirectoryLookupParams struct {
	Email string `json:"email"`
}

// DirectoryLookupResult carries the principal if one was found.
type DirectoryLookupResult struct {
	Principal map[string]any `json:"principal,omitempty"`
}

// DirectoryAuthenticateParams carries a credential.
type DirectoryAuthenticateParams struct {
	Credential map[string]any `json:"credential"`
}

// DirectoryAuthenticateResult carries the principal id or a refusal reason.
type DirectoryAuthenticateResult struct {
	PrincipalID string `json:"principal_id,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// DirectoryListAliasesParams targets a mailbox.
type DirectoryListAliasesParams struct {
	Email string `json:"email"`
}

// DeliveryPreParams is the synchronous pre-delivery query.
type DeliveryPreParams struct {
	Envelope map[string]any `json:"envelope"`
	Headers  map[string]any `json:"headers"`
}

// DeliveryPreResult carries the gating decision.
type DeliveryPreResult struct {
	Action string `json:"action"`
	Reason string `json:"reason,omitempty"`
}

// DeliveryPostParams is the fire-and-forget post-delivery notice.
type DeliveryPostParams struct {
	Envelope map[string]any `json:"envelope"`
	Headers  map[string]any `json:"headers"`
	Verdict  string         `json:"verdict"`
	Mailbox  string         `json:"mailbox"`
}

// DNS RPC method names.
const (
	MethodDNSPresent = "dns.present"
	MethodDNSCleanup = "dns.cleanup"
	MethodDNSList    = "dns.list"
	MethodDNSReplace = "dns.replace"

	MethodSpamClassify = "spam.classify"
	MethodSpamHealth   = "spam.health"

	MethodMailClassify = "mail.classify"

	MethodEventsSubscribe = "events.subscribe"
	MethodEventsPublish   = "events.publish"
	MethodEventsHealth    = "events.health"

	MethodDirectoryLookup       = "directory.lookup"
	MethodDirectoryAuthenticate = "directory.authenticate"
	MethodDirectoryListAliases  = "directory.list_aliases"
	MethodDirectoryResolveRcpt  = "directory.resolve_rcpt"

	MethodDeliveryPre  = "delivery.pre"
	MethodDeliveryPost = "delivery.post"

	MethodCalendarUpsertEvent = plug.MethodCalendarUpsertEvent
	MethodCalendarDeleteEvent = plug.MethodCalendarDeleteEvent

	MethodCalendarListCalendars = plug.MethodCalendarListCalendars
	MethodCalendarListChanges   = plug.MethodCalendarListChanges
)

// writerMu guards every write to the outbound stream (responses and
// notifications). Plugin code is free to call Logf / Metric / Notify from
// multiple goroutines concurrently.
var (
	writerMu sync.Mutex
	// outWriter is the io.Writer notifications and responses are flushed to.
	// It is settable from tests and otherwise defaults to os.Stdout.
	outWriter io.Writer = os.Stdout
)

// SetOutputWriter replaces the outbound writer. Passing nil resets to
// os.Stdout. Exposed for test harnesses; production plugins never call this.
func SetOutputWriter(w io.Writer) {
	writerMu.Lock()
	defer writerMu.Unlock()
	if w == nil {
		outWriter = os.Stdout
		return
	}
	outWriter = w
}

// SetInputReader replaces the inbound reader. Passing nil resets to
// os.Stdin. Exposed for test harnesses; production plugins never call this.
func SetInputReader(r io.Reader) {
	inputMu.Lock()
	defer inputMu.Unlock()
	if r == nil {
		inReader = os.Stdin
		return
	}
	inReader = r
}

var (
	inputMu  sync.Mutex
	inReader io.Reader = os.Stdin
)

func writeFrame(v any) error {
	buf, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("sdk: marshal frame: %w", err)
	}
	writerMu.Lock()
	defer writerMu.Unlock()
	if _, err := outWriter.Write(buf); err != nil {
		return err
	}
	if _, err := outWriter.Write([]byte{'\n'}); err != nil {
		return err
	}
	if f, ok := outWriter.(interface{ Flush() error }); ok {
		_ = f.Flush()
	}
	return nil
}

// Logf emits a plugin.log notification to the supervisor. Level values
// follow slog conventions: "debug", "info", "warn", "error".
func Logf(level, format string, args ...any) {
	_ = writeFrame(plug.Request{
		JSONRPC: plug.JSONRPCVersion,
		Method:  plug.MethodLog,
		Params:  mustMarshal(plug.LogParams{Level: level, Msg: fmt.Sprintf(format, args...)}),
	})
}

// Metric emits a plugin.metric notification. Kind defaults to "counter".
func Metric(name string, labels map[string]string, value float64) {
	_ = writeFrame(plug.Request{
		JSONRPC: plug.JSONRPCVersion,
		Method:  plug.MethodMetric,
		Params:  mustMarshal(plug.MetricParams{Name: name, Kind: "counter", Value: value, Labels: labels}),
	})
}

// Notify emits a plugin.notify notification.
func Notify(kind string, payload map[string]any) {
	_ = writeFrame(plug.Request{
		JSONRPC: plug.JSONRPCVersion,
		Method:  plug.MethodNotify,
		Params:  mustMarshal(plug.NotifyParams{Type: kind, Payload: payload}),
	})
}

func mustMarshal(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		// Dropping a log frame is strictly better than panicking the plugin.
		return json.RawMessage(`{}`)
	}
	return b
}

// Run is the plugin main() body. It blocks until EOF on stdin, a shutdown
// RPC, or SIGTERM, then returns. Non-nil return values always indicate an
// unrecoverable condition — plugins should log and exit non-zero.
func Run(manifest Manifest, handler Handler) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigCh)

	shutdownCh := make(chan struct{})
	var shutdownOnce sync.Once
	signalShutdown := func() { shutdownOnce.Do(func() { close(shutdownCh) }) }

	// Signal handler goroutine: exits once cancel or shutdownCh is signalled.
	go func() {
		select {
		case <-sigCh:
			signalShutdown()
		case <-shutdownCh:
			return
		case <-ctx.Done():
			return
		}
	}()

	inputMu.Lock()
	in := inReader
	inputMu.Unlock()
	fr := plug.NewFrameReader(in, plug.DefaultMaxFrameBytes)

	for {
		select {
		case <-shutdownCh:
			return runShutdown(handler, manifest)
		default:
		}

		raw, err := fr.ReadFrame()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return runShutdown(handler, manifest)
			}
			return err
		}

		var req plug.Request
		if err := json.Unmarshal(raw, &req); err != nil {
			writeErr(nil, plug.ErrCodeParseError, "parse error: "+err.Error())
			continue
		}

		// Build a per-request context, wiring timeout_ms when present.
		reqCtx := ctx
		var reqCancel context.CancelFunc = func() {}
		if dl, ok := extractTimeout(req.Params); ok {
			reqCtx, reqCancel = context.WithTimeout(ctx, dl)
		}

		switch req.Method {
		case plug.MethodInitialize:
			writeResult(req.ID, plug.InitializeResult{Manifest: manifest.toProtocol()})
		case plug.MethodConfigure:
			var p plug.ConfigureParams
			if err := json.Unmarshal(req.Params, &p); err != nil {
				writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
				break
			}
			if err := handler.OnConfigure(reqCtx, p.Options); err != nil {
				writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
				break
			}
			writeResult(req.ID, plug.ConfigureResult{OK: true})
		case plug.MethodHealth:
			if err := handler.OnHealth(reqCtx); err != nil {
				writeResult(req.ID, plug.HealthResult{OK: false, Reason: err.Error()})
				break
			}
			writeResult(req.ID, plug.HealthResult{OK: true})
		case plug.MethodShutdown:
			writeResult(req.ID, plug.ConfigureResult{OK: true})
			reqCancel()
			signalShutdown()
			return runShutdown(handler, manifest)
		case plug.MethodCancel:
			// Best-effort: ignore for simple handlers. Plugins that need to
			// abort in-flight work observe cancellation via per-request ctx,
			// which needs per-request wiring beyond v1 scope.
		default:
			dispatchTypeSpecific(reqCtx, req, handler)
		}
		reqCancel()
	}
}

func runShutdown(handler Handler, m Manifest) error {
	grace := 10 * time.Second
	if s := os.Getenv("HEROLD_PLUGIN_SHUTDOWN_GRACE"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			grace = d
		}
	} else if m.ShutdownGraceSec > 0 {
		grace = time.Duration(m.ShutdownGraceSec) * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	return handler.OnShutdown(ctx)
}

func dispatchTypeSpecific(ctx context.Context, req plug.Request, handler Handler) {
	switch req.Method {
	case MethodDNSPresent, MethodDNSReplace:
		h, ok := handler.(DNSHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement DNS handler")
			return
		}
		var p DNSPresentParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		var (
			res DNSPresentResult
			err error
		)
		if req.Method == MethodDNSPresent {
			res, err = h.DNSPresent(ctx, p)
		} else {
			res, err = h.DNSReplace(ctx, p)
		}
		if err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, res)
	case MethodDNSCleanup:
		h, ok := handler.(DNSHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement DNS handler")
			return
		}
		var p DNSCleanupParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		if err := h.DNSCleanup(ctx, p); err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, map[string]any{"ok": true})
	case MethodDNSList:
		h, ok := handler.(DNSHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement DNS handler")
			return
		}
		var p DNSListParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		rs, err := h.DNSList(ctx, p)
		if err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, rs)
	case MethodSpamClassify:
		h, ok := handler.(SpamHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement spam handler")
			return
		}
		var p SpamClassifyParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		res, err := h.SpamClassify(ctx, p)
		if err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, res)
	case MethodSpamHealth:
		h, ok := handler.(SpamHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement spam handler")
			return
		}
		res, err := h.SpamHealth(ctx)
		if err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, res)
	case MethodMailClassify:
		h, ok := handler.(ClassifierHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement classifier handler")
			return
		}
		var p MailClassifyParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		res, err := h.MailClassify(ctx, p)
		if err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, res)
	case MethodEventsSubscribe:
		h, ok := handler.(EventsHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement events handler")
			return
		}
		var p EventsSubscribeParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		res, err := h.EventsSubscribe(ctx, p)
		if err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, res)
	case MethodEventsPublish:
		h, ok := handler.(EventsHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement events handler")
			return
		}
		var p EventsPublishParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		res, err := h.EventsPublish(ctx, p)
		if err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, res)
	case MethodEventsHealth:
		h, ok := handler.(EventsHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement events handler")
			return
		}
		res, err := h.EventsHealth(ctx)
		if err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, res)
	case MethodDirectoryLookup:
		h, ok := handler.(DirectoryHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement directory handler")
			return
		}
		var p DirectoryLookupParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		res, err := h.DirectoryLookup(ctx, p)
		if err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, res)
	case MethodDirectoryAuthenticate:
		h, ok := handler.(DirectoryHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement directory handler")
			return
		}
		var p DirectoryAuthenticateParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		res, err := h.DirectoryAuthenticate(ctx, p)
		if err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, res)
	case MethodDirectoryListAliases:
		h, ok := handler.(DirectoryHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement directory handler")
			return
		}
		var p DirectoryListAliasesParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		res, err := h.DirectoryListAliases(ctx, p)
		if err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, res)
	case MethodDirectoryResolveRcpt:
		h, ok := handler.(ResolveRcptHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement resolve_rcpt handler")
			return
		}
		var p ResolveRcptRequest
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		res, err := h.ResolveRcpt(ctx, p)
		if err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, res)
	case MethodDeliveryPre:
		h, ok := handler.(DeliveryHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement delivery handler")
			return
		}
		var p DeliveryPreParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		res, err := h.DeliveryPre(ctx, p)
		if err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, res)
	case MethodDeliveryPost:
		h, ok := handler.(DeliveryHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement delivery handler")
			return
		}
		var p DeliveryPostParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		if err := h.DeliveryPost(ctx, p); err != nil {
			writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
			return
		}
		writeResult(req.ID, map[string]any{"ok": true})
	case MethodCalendarUpsertEvent:
		h, ok := handler.(CalendarHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement calendar handler")
			return
		}
		var p CalendarUpsertEventParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		res, err := h.CalendarUpsertEvent(ctx, p)
		if err != nil {
			writeHandlerErr(req.ID, err)
			return
		}
		writeResult(req.ID, res)
	case MethodCalendarDeleteEvent:
		h, ok := handler.(CalendarHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement calendar handler")
			return
		}
		var p CalendarDeleteEventParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		if err := h.CalendarDeleteEvent(ctx, p); err != nil {
			writeHandlerErr(req.ID, err)
			return
		}
		writeResult(req.ID, map[string]any{})
	case MethodCalendarListCalendars:
		h, ok := handler.(CalendarHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement calendar handler")
			return
		}
		var p CalendarListCalendarsParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		res, err := h.CalendarListCalendars(ctx, p)
		if err != nil {
			writeHandlerErr(req.ID, err)
			return
		}
		writeResult(req.ID, res)
	case MethodCalendarListChanges:
		h, ok := handler.(CalendarHandler)
		if !ok {
			writeErr(req.ID, plug.ErrCodeMethodNotFound, "plugin does not implement calendar handler")
			return
		}
		var p CalendarListChangesParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			writeErr(req.ID, plug.ErrCodeInvalidParams, err.Error())
			return
		}
		res, err := h.CalendarListChanges(ctx, p)
		if err != nil {
			writeHandlerErr(req.ID, err)
			return
		}
		writeResult(req.ID, res)
	default:
		// Arbitrary custom method: defer to CustomHandler if the plugin
		// opts in. Plugins like herold-echo use this for echo.Ping /
		// echo.Sleep without extending the type-specific dispatch above.
		if ch, ok := handler.(CustomHandler); ok {
			res, err := ch.HandleCustom(ctx, req.Method, req.Params)
			if err != nil {
				if errors.Is(err, ErrMethodNotFound) {
					writeErr(req.ID, plug.ErrCodeMethodNotFound, "method not found: "+req.Method)
					return
				}
				writeErr(req.ID, plug.ErrCodeInternalError, err.Error())
				return
			}
			writeResult(req.ID, res)
			return
		}
		writeErr(req.ID, plug.ErrCodeMethodNotFound, "method not found: "+req.Method)
	}
}

// extractTimeout peeks at the params for an optional integer "timeout_ms"
// field. Per-call deadlines are a Herold convention layered on top of
// JSON-RPC so the supervisor and the plugin agree on cancellation time.
func extractTimeout(params json.RawMessage) (time.Duration, bool) {
	if len(params) == 0 {
		return 0, false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(params, &m); err != nil {
		return 0, false
	}
	raw, ok := m["timeout_ms"]
	if !ok {
		return 0, false
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err != nil {
		// Accept strings too, for robustness when callers stringify ints.
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, false
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil || v <= 0 {
			return 0, false
		}
		n = v
	}
	if n <= 0 {
		return 0, false
	}
	return time.Duration(n) * time.Millisecond, true
}

func writeResult(id json.RawMessage, result any) {
	if id == nil {
		return
	}
	raw, err := json.Marshal(result)
	if err != nil {
		writeErr(id, plug.ErrCodeInternalError, err.Error())
		return
	}
	_ = writeFrame(plug.Response{
		JSONRPC: plug.JSONRPCVersion,
		ID:      id,
		Result:  raw,
	})
}

func writeErr(id json.RawMessage, code int, msg string) {
	if id == nil {
		// Notifications do not receive error replies.
		return
	}
	_ = writeFrame(plug.Response{
		JSONRPC: plug.JSONRPCVersion,
		ID:      id,
		Error:   &plug.Error{Code: code, Message: msg},
	})
}

// writeHandlerErr replies with an internal error; a *KindError additionally
// carries its kind in the error's data member.
func writeHandlerErr(id json.RawMessage, err error) {
	if id == nil {
		return
	}
	e := &plug.Error{Code: plug.ErrCodeInternalError, Message: err.Error()}
	var ke *KindError
	if errors.As(err, &ke) {
		e.Message = ke.Msg
		e.Data = mustMarshal(plug.CalendarErrorData{Kind: ke.Kind})
	}
	_ = writeFrame(plug.Response{JSONRPC: plug.JSONRPCVersion, ID: id, Error: e})
}
