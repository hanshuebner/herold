package webpush

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/cursors"
	"github.com/hanshuebner/herold/internal/fcm"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/vapid"
)

// Default tunables used when Options leaves a field zero.
const (
	DefaultPollInterval     = 5 * time.Second
	DefaultHTTPTimeout      = 30 * time.Second
	DefaultJWTExpiry        = 12 * time.Hour
	DefaultTTLSeconds       = 24 * 60 * 60 // 1 day; gateways typically permit up to 28 days.
	DefaultBatchSize        = 256
	DefaultMaxAttempts4xx   = 3
	DefaultMaxAttempts5xx   = 5
	DefaultCoalesceWindow   = 30 * time.Second // REQ-PROTO-124
	defaultEventChannelSize = 1024
)

// Options configures Dispatcher. The Required block (Store, VAPID,
// Clock, Logger) must be supplied; the rest fall back to the defaults
// above.
type Options struct {
	Store    store.Store
	VAPID    *vapid.Manager
	Clock    clock.Clock
	Logger   *slog.Logger
	HTTPDoer HTTPDoer

	// FCM is the Firebase Cloud Messaging sender (re #200) the
	// dispatcher hands PushTransportFCM subscriptions to. nil means
	// the FCM transport is unconfigured: matching subscriptions are
	// logged-and-skipped rather than causing an error, mirroring how
	// an unconfigured VAPID manager leaves the Web Push path idle.
	FCM *fcm.Sender

	// Hostname is used to build the default subject claim
	// ("mailto:postmaster@<hostname>") when sysconfig leaves
	// Subject empty.
	Hostname string
	Subject  string

	// PollInterval governs how often the change-feed reader wakes
	// when no work is available. Defaults to DefaultPollInterval.
	PollInterval time.Duration

	// HTTPTimeout caps a single outbound POST. Defaults to
	// DefaultHTTPTimeout.
	HTTPTimeout time.Duration

	// JWTExpiry caps the VAPID JWT exp - iat. Hard-capped at 24h
	// (vapid.MaxJWTExpiry); a higher value is silently lowered.
	JWTExpiry time.Duration

	// RateLimitPerMinute / RateLimitPerDay / CooldownDuration tune
	// the per-subscription rate limiter. Zero falls back to
	// REQ-PROTO-126 defaults (60 / 1000 / 5 min).
	RateLimitPerMinute int
	RateLimitPerDay    int
	CooldownDuration   time.Duration

	// MaxAttempts4xx / MaxAttempts5xx cap retry budgets per
	// subscription. Zero falls back to defaults.
	MaxAttempts4xx int
	MaxAttempts5xx int

	// CoalesceWindow is the per-(subscription, tag) replacement window
	// (REQ-PROTO-124). Defaults to 30 s; zero falls back to default,
	// negative is treated as zero. Sysconfig caps the operator-supplied
	// value at 5 min.
	CoalesceWindow time.Duration

	// CursorKey is the durable change-feed cursor slot. Defaults to
	// "webpush". Tests can override to keep parallel runs isolated.
	CursorKey string
}

// HTTPDoer is the minimal Do interface the dispatcher consumes. The
// stdlib *http.Client implements it; tests inject a fake.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Dispatcher is the change-feed-driven outbound Web Push loop.
// Construct via New; call Run(ctx) inside a server-lifecycle
// errgroup. SendVerificationPing is invoked synchronously from JMAP
// PushSubscription/set { create } handlers (wrapped in a goroutine
// inside the JMAP path so JMAP responses do not block on the gateway).
type Dispatcher struct {
	store    store.Store
	vapid    *vapid.Manager
	fcm      *fcm.Sender
	doer     HTTPDoer
	clock    clock.Clock
	logger   *slog.Logger
	subject  string
	hostname string

	pollInterval   time.Duration
	httpTimeout    time.Duration
	jwtExpiry      time.Duration
	maxAttempts4xx int
	maxAttempts5xx int
	coalesceWindow time.Duration
	cursorKey      string

	rl *rateLimiter

	// dismiss tracks Inbox-presence for the mail-dismiss classifier
	// (re #481, REQ-PUSH-101). See DismissTracker's doc comment.
	dismiss *DismissTracker

	cursor atomic.Uint64

	// notices holds the external-account refusal notices that await
	// delivery. Only tick touches it.
	notices map[noticeKey]*pendingNotice
	// preparations holds the ExternalAccount rows whose notices are still
	// to be read from the store. Only tick touches it.
	preparations map[preparationKey]*pendingNotice

	// retryMu guards the in-flight retry map. attemptState tracks the
	// per-subscription attempt count + next-attempt instant so the
	// dispatcher can honour exponential backoff without persistent
	// state. On retry budget exhaustion the entry is deleted; on
	// successful delivery likewise.
	retryMu sync.Mutex
	attempt map[store.PushSubscriptionID]*subAttempt

	// coalesceMu guards the per-(subscription, tag) replacement state
	// map. REQ-PROTO-124: when an event arrives for a (sub, tag) whose
	// last push was within coalesceWindow ago, we defer the new push
	// and let it replace any earlier deferred push for the same tag.
	// On timer fire the latest pending payload goes out.
	coalesceMu sync.Mutex
	coalesce   map[store.PushSubscriptionID]map[string]*coalesceState

	// subsActive holds the most recently observed total subscription
	// count, exported via the herold_webpush_subscriptions_active
	// gauge.
	subsActive atomic.Int64

	running atomic.Bool

	// kickCh nudges the Run loop awake — used by SendVerificationPing
	// so a freshly created subscription gets its ping in the next
	// tick rather than after a full PollInterval.
	kickCh chan struct{}
}

// subAttempt is the per-subscription in-memory retry tracker.
type subAttempt struct {
	count        int
	nextAttempt  time.Time
	last5xxClass bool
}

// coalesceState is the per-(subscription, tag) replacement tracker.
// REQ-PROTO-124: within a coalesceWindow, the latest event's payload
// replaces any pending deferred push for the same tag (latest-wins);
// once the window elapses the deferred push fires with that latest
// payload. lastSentAt records the most recent successful (or attempted
// — see deliver) outbound POST so the next event can decide whether to
// send immediately or defer.
//
// Note on aggregation: the spec example "3 new messages on Re: Project X"
// hints at a per-thread unread-count summary. As a v1 simplification we
// take the latest-wins shape here — the deferred push reflects the most
// recent event's payload, not an aggregate. Suite SPAs render the
// newest message in place of "3 messages"; aggregated counts wait for a
// follow-up wave that adds a per-thread unread-count source on the
// store side.
type coalesceState struct {
	lastSentAt     time.Time
	pendingPayload []byte
	pendingURGency string
	pendingTimer   clock.Timer
}

// New constructs a Dispatcher with the supplied options. The
// returned Dispatcher is inert until Run is called.
func New(opts Options) (*Dispatcher, error) {
	if opts.Store == nil {
		return nil, errors.New("webpush: nil Store")
	}
	if opts.VAPID == nil {
		return nil, errors.New("webpush: nil VAPID manager")
	}
	if opts.Clock == nil {
		opts.Clock = clock.NewReal()
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.HTTPDoer == nil {
		opts.HTTPDoer = &http.Client{Timeout: orDefault(opts.HTTPTimeout, DefaultHTTPTimeout)}
	}
	subj := opts.Subject
	if subj == "" {
		host := opts.Hostname
		if host == "" {
			host = "localhost"
		}
		subj = "mailto:postmaster@" + host
	}
	jwtExp := orDefault(opts.JWTExpiry, DefaultJWTExpiry)
	if jwtExp > vapid.MaxJWTExpiry {
		jwtExp = vapid.MaxJWTExpiry
	}
	max4xx := opts.MaxAttempts4xx
	if max4xx <= 0 {
		max4xx = DefaultMaxAttempts4xx
	}
	max5xx := opts.MaxAttempts5xx
	if max5xx <= 0 {
		max5xx = DefaultMaxAttempts5xx
	}
	cursorKey := opts.CursorKey
	if cursorKey == "" {
		cursorKey = "webpush"
	}
	coalesceWin := opts.CoalesceWindow
	if coalesceWin <= 0 {
		coalesceWin = DefaultCoalesceWindow
	}
	d := &Dispatcher{
		store:          opts.Store,
		vapid:          opts.VAPID,
		fcm:            opts.FCM,
		doer:           opts.HTTPDoer,
		clock:          opts.Clock,
		logger:         opts.Logger,
		subject:        subj,
		hostname:       opts.Hostname,
		pollInterval:   orDefault(opts.PollInterval, DefaultPollInterval),
		httpTimeout:    orDefault(opts.HTTPTimeout, DefaultHTTPTimeout),
		jwtExpiry:      jwtExp,
		maxAttempts4xx: max4xx,
		maxAttempts5xx: max5xx,
		coalesceWindow: coalesceWin,
		cursorKey:      cursorKey,
		rl: newRateLimiter(opts.Clock,
			opts.RateLimitPerMinute, opts.RateLimitPerDay, opts.CooldownDuration),
		dismiss: NewDismissTracker(),
		notices: make(map[noticeKey]*pendingNotice),

		preparations: make(map[preparationKey]*pendingNotice),
		attempt:      make(map[store.PushSubscriptionID]*subAttempt),
		coalesce:     make(map[store.PushSubscriptionID]map[string]*coalesceState),
		kickCh:       make(chan struct{}, 1),
	}
	observe.RegisterWebPushMetrics(
		func() float64 { return float64(d.subsActive.Load()) },
		func() float64 { return float64(d.rl.CooldownsActive()) },
	)
	return d, nil
}

// Run drives the change-feed-poll loop until ctx cancels. Returns
// nil on cancellation; non-nil only on a fatal store error. The loop
// is single-goroutine; a second concurrent Run on the same Dispatcher
// returns an error.
func (d *Dispatcher) Run(ctx context.Context) error {
	if !d.running.CompareAndSwap(false, true) {
		return errors.New("webpush: dispatcher already running")
	}
	defer d.running.Store(false)
	// Final flush on shutdown so the in-memory cursor lands on disk
	// even when the in-loop SetFTSCursor lost its race with ctx
	// cancellation. Uses a fresh, short-deadline ctx so the flush
	// itself is not cancelled the moment it starts.
	defer cursors.ShutdownFlusher{
		Get:       d.cursor.Load,
		Put:       func(ctx context.Context, seq uint64) error { return d.store.Meta().SetFTSCursor(ctx, d.cursorKey, seq) },
		Logger:    d.logger,
		Subsystem: "webpush",
	}.Flush()

	if !d.vapid.Configured() && d.fcm == nil {
		// Neither transport is configured (re #200: FCM is a second,
		// independent delivery backend — a deployment may run FCM-only
		// for a mobile-only rollout, so this guard does not gate on
		// VAPID alone).
		d.logger.LogAttrs(ctx, slog.LevelInfo,
			"webpush: no transport configured (VAPID and FCM both unset); dispatcher idle")
		// Stay alive so the lifecycle errgroup does not see an early
		// return; the operator may load a key later. We just block on
		// ctx.
		<-ctx.Done()
		return nil
	}

	// Cursor hydration.
	if seq, err := d.store.Meta().GetFTSCursor(ctx, d.cursorKey); err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("webpush: load cursor: %w", err)
		}
		return nil
	} else {
		d.cursor.Store(seq)
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		processed, err := d.tick(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil
			}
			d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: tick error",
				slog.String("err", err.Error()))
		}
		if processed >= DefaultBatchSize {
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-d.kickCh:
		case <-d.clock.After(d.pollInterval):
		}
	}
}

// Close is provided for symmetry with other lifecycle workers and so
// the JMAP push handler can call it on shutdown. The dispatcher's
// Run path drains on ctx cancellation; Close additionally cancels any
// pending coalesce timers so a fake- or real-clock fire does not run
// after the lifecycle errgroup has returned.
func (d *Dispatcher) Close(ctx context.Context) error {
	_ = ctx
	d.stopAllCoalesce()
	return nil
}

// tick reads one batch of change-feed entries, fans the relevant
// kinds out to push subscriptions, and returns the number of changes
// inspected so the Run loop can decide whether to drain or sleep.
func (d *Dispatcher) tick(ctx context.Context) (int, error) {
	d.flushNotices(ctx)
	changes, err := d.store.FTS().ReadChangeFeedForFTS(ctx, d.cursor.Load(), DefaultBatchSize)
	if err != nil {
		return 0, fmt.Errorf("webpush: read change feed: %w", err)
	}
	if len(changes) == 0 {
		return 0, nil
	}
	var maxSeq uint64
	for _, c := range changes {
		if c.Kind == store.EntityKindExternalAccount {
			// The cursor is durable past the row before the send, so a
			// restart does not repeat a notice.
			if err := d.store.Meta().SetFTSCursor(ctx, d.cursorKey, c.Seq); err != nil {
				d.persistCursor(ctx, maxSeq)
				return 0, fmt.Errorf("webpush: persist cursor: %w", err)
			}
			d.cursor.Store(c.Seq)
			maxSeq = c.Seq
			d.queuePreparation(stateChangeOf(c))
			d.flushNotices(ctx)
			continue
		}
		if c.Seq > maxSeq {
			maxSeq = c.Seq
		}
		if !isPushable(c.Kind) {
			continue
		}
		d.processChange(ctx, c)
	}
	d.persistCursor(ctx, maxSeq)
	return len(changes), nil
}

// persistCursor advances the cursor to seq; zero leaves it.
func (d *Dispatcher) persistCursor(ctx context.Context, seq uint64) {
	if seq == 0 {
		return
	}
	d.cursor.Store(seq)
	if err := d.store.Meta().SetFTSCursor(ctx, d.cursorKey, seq); err != nil {
		d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: persist cursor",
			slog.String("err", err.Error()))
	}
}

// isPushable reports whether the change-feed kind is one the 3.8b
// dispatcher fans out. REQ-PROTO-125 enumerates Email / ChatMessage /
// CalendarEvent / ExternalAccount (plus the reaction-on-Email case which surfaces here
// as a regular Email update — see the TODO(3.9-coord) note in
// payload.go).
func isPushable(k store.EntityKind) bool {
	switch k {
	case store.EntityKindEmail,
		store.EntityKindChatMessage,
		store.EntityKindCalendarEvent,
		store.EntityKindExternalAccount:
		return true
	}
	return false
}

// processChange dispatches one change-feed entry to every eligible
// push subscription owned by the affected principal.
func (d *Dispatcher) processChange(ctx context.Context, ch store.FTSChange) {
	subs, err := d.store.Meta().ListPushSubscriptionsByPrincipal(ctx, ch.PrincipalID)
	if err != nil {
		d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: list subscriptions",
			slog.Uint64("principal", uint64(ch.PrincipalID)),
			slog.String("err", err.Error()))
		return
	}
	d.subsActive.Store(int64(len(subs)))

	// Promote the StateChange into the typed shape BuildPayload
	// consumes. (We feed FTSChange's id-set here; the two structs
	// are byte-compatible on the relevant fields.)
	ev := stateChangeOf(ch)

	// Mail-dismiss classification (re #481, REQ-PUSH-101) runs
	// independently of whether the principal currently has any
	// subscriptions: a Created row's only effect here is recording
	// Inbox-arrival in d.dismiss for a later departure to compare
	// against, and that bookkeeping must happen even when nobody is
	// subscribed yet at arrival time.
	dismissReason, dismissEligible := ClassifyDismiss(ctx, d.store, d.dismiss, ev)

	if len(subs) == 0 {
		return
	}

	var payload buildPayloadResult
	haveArrival := false
	if p, err := BuildPayload(ctx, d.store, ev); err != nil {
		if !errors.Is(err, errUnsupportedKind) {
			d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: build payload",
				slog.Uint64("principal", uint64(ch.PrincipalID)),
				slog.String("kind", string(ch.Kind)),
				slog.String("err", err.Error()))
		}
	} else {
		payload = p
		haveArrival = true
	}

	var dismissPayload buildPayloadResult
	if dismissEligible {
		if p, err := buildEmailDismissPayload(ctx, d.store, ev, dismissReason); err != nil {
			d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: build dismiss payload",
				slog.Uint64("principal", uint64(ch.PrincipalID)),
				slog.String("err", err.Error()))
			dismissEligible = false
		} else {
			dismissPayload = p
		}
	}

	if !haveArrival && !dismissEligible {
		return
	}

	// VAPID public key for rotation filtering. PublicKeyB64URL is
	// cheap (cached on the manager); we read it once per change.
	vapidPub, _ := d.vapid.PublicKeyB64URL()

	for _, sub := range subs {
		if !sub.Verified {
			continue
		}
		if !subscriptionMatchesKind(sub, ch.Kind) {
			continue
		}
		if sub.Expires != nil && d.clock.Now().After(*sub.Expires) {
			continue
		}
		// REQ-PROTO-127: evaluate the per-subscription rules. The
		// dispatcher parses NotificationRulesJSON lazily so the
		// JMAP /set path does not pay a parse cost for every push
		// subscription update. Bad JSON is logged-and-skipped: we
		// fall back to DefaultRules so a corrupt blob does not mute
		// the user entirely.
		rules, parseErr := ParseRules(sub.NotificationRulesJSON)
		if parseErr != nil {
			d.logger.LogAttrs(ctx, slog.LevelWarn,
				"webpush: notificationRules parse failed; using defaults",
				slog.Uint64("subscription", uint64(sub.ID)),
				slog.String("err", parseErr.Error()))
			rules = DefaultRules()
		} else if len(rules.WarnUnknownEventTypes) > 0 {
			d.logger.LogAttrs(ctx, slog.LevelWarn,
				"webpush: notificationRules contained unknown event-type keys",
				slog.Uint64("subscription", uint64(sub.ID)),
				slog.Any("keys", rules.WarnUnknownEventTypes))
		}

		if haveArrival {
			decision := Evaluate(ctx, rules, d.store, ev, d.clock.Now())
			if !decision.Allow {
				// dropped_not_arrival / dropped_not_inbox (re #346) get their
				// own outcome label so the metrics explain a mail-push
				// silence; every other rule-denial reason still lumps under
				// the generic dropped_by_rule outcome.
				outcome := "dropped_by_rule"
				switch decision.Reason {
				case ReasonDroppedNotArrival:
					outcome = "dropped_not_arrival"
				case ReasonDroppedNotInbox:
					outcome = "dropped_not_inbox"
				}
				observe.WebPushDeliveriesTotal.WithLabelValues(outcome, string(sub.Transport.Normalized())).Inc()
				d.logger.LogAttrs(ctx, slog.LevelDebug,
					"webpush: dropped by rule",
					slog.Uint64("subscription", uint64(sub.ID)),
					slog.String("reason", decision.Reason),
					slog.String("event_type", decision.EventType),
				)
			} else if vapidStale(vapidPub, sub) {
				// VAPID rotation filter (REQ-PROTO-122 / 3.8c spec
				// resolution): when the subscription's recorded VAPID
				// public key does not match the dispatcher's current
				// key, the browser would refuse the push (it was
				// registered against a different applicationServerKey).
				// Skip + warn-log; the suite SPAs reconcile via the
				// next JMAP session response. Do NOT auto-prune the row.
				observe.WebPushDeliveriesTotal.WithLabelValues("dropped_no_match_vapid", string(sub.Transport.Normalized())).Inc()
				d.logger.LogAttrs(ctx, slog.LevelWarn,
					"webpush: subscription stale; client must re-register",
					slog.Uint64("subscription", uint64(sub.ID)),
					slog.String("registered_vapid_b64url", sub.VAPIDKeyAtRegistration),
				)
			} else {
				d.sendOne(ctx, sub, payload, ch.Kind)
			}
		}

		if dismissEligible {
			// REQ-PUSH-102: a dismiss is exempt from the per-event-type
			// mute map, category filtering, and quiet hours (Evaluate's
			// full reason chain never runs for it) — only the master
			// switch and the same VAPID-staleness check every other
			// push respects apply.
			if !rules.Master {
				observe.WebPushDeliveriesTotal.WithLabelValues("dismiss_muted_master", string(sub.Transport.Normalized())).Inc()
			} else if vapidStale(vapidPub, sub) {
				observe.WebPushDeliveriesTotal.WithLabelValues("dropped_no_match_vapid", string(sub.Transport.Normalized())).Inc()
			} else {
				d.sendDismiss(ctx, sub, dismissPayload)
			}
		}
	}
}

// vapidStale reports whether sub was registered against a VAPID public
// key that no longer matches the dispatcher's current key (REQ-PROTO-122).
func vapidStale(currentPub string, sub store.PushSubscription) bool {
	return currentPub != "" && sub.VAPIDKeyAtRegistration != "" &&
		sub.VAPIDKeyAtRegistration != currentPub
}

// subscriptionMatchesKind returns true when sub.Types is empty (subscribe
// to everything) or contains the JMAP datatype name corresponding to k.
func subscriptionMatchesKind(sub store.PushSubscription, k store.EntityKind) bool {
	if len(sub.Types) == 0 {
		return true
	}
	jmapName := jmapTypeName(k)
	for _, t := range sub.Types {
		if t == jmapName {
			return true
		}
	}
	return false
}

// jmapTypeName maps an internal store.EntityKind to the JMAP datatype
// name advertised on the wire (e.g. EntityKindEmail -> "Email"). The
// JMAP spec uses CamelCase type names; herold's internal kinds are
// snake_case strings.
func jmapTypeName(k store.EntityKind) string {
	switch k {
	case store.EntityKindEmail:
		return "Email"
	case store.EntityKindMailbox:
		return "Mailbox"
	case store.EntityKindChatMessage:
		return "ChatMessage"
	case store.EntityKindCalendarEvent:
		return "CalendarEvent"
	case store.EntityKindCalendar:
		return "Calendar"
	case store.EntityKindAddressBook:
		return "AddressBook"
	case store.EntityKindContact:
		return "Contact"
	case store.EntityKindEmailSubmission:
		return "EmailSubmission"
	case store.EntityKindIdentity:
		return "Identity"
	case store.EntityKindPushSubscription:
		return "PushSubscription"
	case store.EntityKindExternalAccount:
		return "ExternalAccount"
	}
	return string(k)
}

// sendOne applies the retry backoff and the rate limit to one (subscription,
// payload) pair of an arrival push and makes one attempt. A failure is logged
// and counted in metrics and stays with the subscription, so the Run loop goes
// on. External-account notices take attemptNotice.
func (d *Dispatcher) sendOne(
	ctx context.Context,
	sub store.PushSubscription,
	payload buildPayloadResult,
	kind store.EntityKind,
) {
	if d.retryBackoffActive(sub.ID) {
		return
	}

	switch out, entered := d.rl.Allow(sub.ID); out {
	case rateOK:
	case rateBucketExhausted:
		observe.WebPushDeliveriesTotal.WithLabelValues("rate_limited", string(sub.Transport.Normalized())).Inc()
		return
	case rateDailyExhausted:
		observe.WebPushDeliveriesTotal.WithLabelValues("rate_limited", string(sub.Transport.Normalized())).Inc()
		return
	case rateCooldown:
		observe.WebPushDeliveriesTotal.WithLabelValues("cooldown", string(sub.Transport.Normalized())).Inc()
		if entered {
			d.logger.LogAttrs(ctx, slog.LevelWarn,
				"webpush: subscription entered cooldown (sustained excess)",
				slog.Uint64("principal", uint64(sub.PrincipalID)),
				slog.Uint64("subscription", uint64(sub.ID)),
				slog.String("kind", string(kind)),
			)
		}
		return
	}

	d.sendPayload(ctx, sub, payload, urgencyForKind(kind))
}

// sendDismiss delivers a mail-dismiss payload (re #481, REQ-PUSH-102).
//
// It bypasses the per-subscription rate limiter deliberately: the
// limiter exists to cap sustained arrival volume (REQ-PROTO-126), and
// counting a dismissal against the same bucket would let a burst of
// arrivals starve the very dismissal that tells the device an earlier
// notification is stale. The retry-backoff check still applies —
// backing off from an endpoint that is currently failing protects the
// gateway regardless of push kind — and delivery still goes through
// the shared per-email coalescing window so several qualifying
// transitions on the same message collapse to one push.
func (d *Dispatcher) sendDismiss(ctx context.Context, sub store.PushSubscription, payload buildPayloadResult) {
	if d.retryBackoffActive(sub.ID) {
		return
	}
	d.sendPayload(ctx, sub, payload, urgencyForKind(store.EntityKindEmail))
}

// retryBackoffActive reports whether id is inside a pending retry
// backoff window (a recent 5xx or bounded 4xx failure): if we recently
// logged a failure for this subscription and the backoff window
// hasn't elapsed, the caller should skip this fan-out. The retry-on-
// elapse path is driven by the next Run tick, so a busy feed
// automatically retries when the timer expires.
func (d *Dispatcher) retryBackoffActive(id store.PushSubscriptionID) bool {
	d.retryMu.Lock()
	at := d.attempt[id]
	d.retryMu.Unlock()
	return at != nil && d.clock.Now().Before(at.nextAttempt)
}

// sendPayload runs the shared coalesce-or-deliver tail once a caller
// has cleared its own pre-send gates (rate limit for an arrival,
// nothing further for a dismiss).
func (d *Dispatcher) sendPayload(ctx context.Context, sub store.PushSubscription, payload buildPayloadResult, urgency string) {
	if payload.CoalesceTag == "" {
		// No tag => no coalescing window applies. Push immediately.
		d.dispatchDeliver(ctx, sub, payload.JSON, payload.CoalesceTag, urgency, false)
		return
	}
	if d.tryCoalesce(ctx, sub, payload.JSON, payload.CoalesceTag, urgency) {
		// Deferred: a pending timer will fire the push when the
		// window elapses. Nothing more to do on this code path.
		return
	}
	// Window elapsed (or first event for this tag): emit now and
	// record lastSentAt so subsequent events within the window
	// defer.
	d.dispatchDeliver(ctx, sub, payload.JSON, payload.CoalesceTag, urgency, false)
}

// dispatchDeliver routes to the transport-specific delivery path and
// reports whether the attempt failed in a way a later one may overcome (a
// network error or 5xx, and 429 when retry429 is set). It is the
// (re #200, #236). Every subscription reaches here having already
// passed the shared rule-evaluation, rate-limit, and coalescing gates
// in sendOne / flushCoalesced — only the low-level "how do I actually
// reach this device" step differs across transports.
//
// PushTransportUnifiedPush (re #236) reuses `deliver` -- the same
// RFC 8030/8291 encrypt + POST + retry/backoff + coalesce +
// unregister-on-410/404 path Web Push uses -- with the VAPID
// `Authorization` header suppressed at post() time. That header is
// the only wire difference between the two transports, so there is no
// separate deliverUnifiedPush to keep in sync.
func (d *Dispatcher) dispatchDeliver(
	ctx context.Context,
	sub store.PushSubscription,
	payload []byte,
	coalesceTag, urgency string,
	retry429 bool,
) (retryable bool) {
	switch sub.Transport.Normalized() {
	case store.PushTransportFCM:
		return d.deliverFCM(ctx, sub, payload, coalesceTag, urgency, retry429)
	case store.PushTransportUnifiedPush:
		return d.deliver(ctx, sub, payload, coalesceTag, urgency, true, retry429)
	case store.PushTransportWebPush:
		return d.deliver(ctx, sub, payload, coalesceTag, urgency, false, retry429)
	default:
		// An unrecognised transport value is a logged rejection, never
		// a silent Web Push delivery (re #236) -- a row whose transport
		// the JMAP /set handler never validated must not receive a
		// VAPID-authenticated POST as if it were an ordinary Web Push
		// endpoint.
		d.logger.LogAttrs(ctx, slog.LevelWarn,
			"webpush: unrecognised push transport; dropping delivery",
			slog.Uint64("subscription", uint64(sub.ID)),
			slog.String("transport", string(sub.Transport)))
		observe.WebPushDeliveriesTotal.WithLabelValues("rejected", "unknown").Inc()
		return false
	}
}

// androidPriorityForUrgency maps the RFC 8030 §5.3 Urgency value the
// dispatcher already computes once per event (urgencyForKind) onto
// FCM HTTP v1's AndroidConfig.priority, so a single urgency signal
// drives wire-level priority on both transports (re #200
// priority-mapping follow-up). "high" urgency (currently: chat
// messages) maps to FCM's HIGH priority so the message is delivered
// promptly even through Doze/App Standby; everything else (mail,
// calendar) stays at FCM's NORMAL priority, matching Web Push's
// "normal" Urgency header for the same event classes.
func androidPriorityForUrgency(urgency string) string {
	if urgency == "high" {
		return fcm.PriorityHigh
	}
	return fcm.PriorityNormal
}

// tryCoalesce inspects the per-(sub, tag) state and either defers the
// push (returning true) or returns false to let the caller emit
// immediately. Side effect: when returning false the caller is expected
// to call deliver, which records lastSentAt via markSentAt. When
// returning true tryCoalesce has already cancelled any prior pending
// timer and scheduled a fresh one with the supplied payload.
//
// Replacement semantics: a second event arriving within the window
// REPLACES the first event's payload — not a sum. The deferred push
// reflects the most recent event only. Rationale + future-aggregation
// note in coalesceState's doc comment.
func (d *Dispatcher) tryCoalesce(
	ctx context.Context,
	sub store.PushSubscription,
	payload []byte,
	tag, urgency string,
) bool {
	d.coalesceMu.Lock()
	subStates, ok := d.coalesce[sub.ID]
	if !ok {
		subStates = make(map[string]*coalesceState)
		d.coalesce[sub.ID] = subStates
	}
	st := subStates[tag]
	now := d.clock.Now()
	if st == nil {
		// First event for this (sub, tag): no deferral; the caller
		// emits now. We record the slot so the next event can decide.
		subStates[tag] = &coalesceState{}
		d.coalesceMu.Unlock()
		return false
	}
	if st.lastSentAt.IsZero() || now.Sub(st.lastSentAt) >= d.coalesceWindow {
		// Window elapsed since the last successful send. Drop any
		// pending state (a timer that has not yet fired is cancelled
		// before we let the caller emit fresh). Caller emits now.
		if st.pendingTimer != nil {
			st.pendingTimer.Stop()
		}
		st.pendingTimer = nil
		st.pendingPayload = nil
		st.pendingURGency = ""
		d.coalesceMu.Unlock()
		return false
	}
	// Within window: defer, replacing any prior pending payload.
	if st.pendingTimer != nil {
		st.pendingTimer.Stop()
	}
	st.pendingPayload = append([]byte(nil), payload...)
	st.pendingURGency = urgency
	delay := d.coalesceWindow - now.Sub(st.lastSentAt)
	if delay < 0 {
		delay = 0
	}
	subID := sub.ID
	st.pendingTimer = d.clock.AfterFunc(delay, func() {
		d.flushCoalesced(ctx, sub, tag, subID)
	})
	d.coalesceMu.Unlock()
	return true
}

// flushCoalesced fires the deferred push for (subID, tag). Reads the
// pending payload + urgency under the mutex, clears the pending slot,
// and updates lastSentAt to now so the NEXT event starts a fresh
// window. The send itself happens outside the mutex so deliver's HTTP
// path does not block other coalesce decisions.
func (d *Dispatcher) flushCoalesced(
	ctx context.Context,
	sub store.PushSubscription,
	tag string,
	subID store.PushSubscriptionID,
) {
	d.coalesceMu.Lock()
	subStates, ok := d.coalesce[subID]
	if !ok {
		d.coalesceMu.Unlock()
		return
	}
	st := subStates[tag]
	if st == nil || st.pendingPayload == nil {
		d.coalesceMu.Unlock()
		return
	}
	payload := st.pendingPayload
	urgency := st.pendingURGency
	st.pendingPayload = nil
	st.pendingURGency = ""
	st.pendingTimer = nil
	st.lastSentAt = d.clock.Now()
	d.coalesceMu.Unlock()
	d.dispatchDeliver(ctx, sub, payload, tag, urgency, false)
}

// markCoalesceSent records a successful (or attempted) send for
// (sub.ID, tag) so the next event in the window defers. Called from
// deliver's success / 5xx-retry paths; on 410/404 we drop the slot
// instead via dropCoalesce.
func (d *Dispatcher) markCoalesceSent(id store.PushSubscriptionID, tag string) {
	if tag == "" {
		return
	}
	d.coalesceMu.Lock()
	defer d.coalesceMu.Unlock()
	subStates, ok := d.coalesce[id]
	if !ok {
		subStates = make(map[string]*coalesceState)
		d.coalesce[id] = subStates
	}
	st := subStates[tag]
	if st == nil {
		st = &coalesceState{}
		subStates[tag] = st
	}
	st.lastSentAt = d.clock.Now()
}

// dropCoalesce removes all coalesce state for sub.ID, cancelling any
// pending timers. Called when the subscription is destroyed (410/404).
func (d *Dispatcher) dropCoalesce(id store.PushSubscriptionID) {
	d.coalesceMu.Lock()
	defer d.coalesceMu.Unlock()
	subStates, ok := d.coalesce[id]
	if !ok {
		return
	}
	for _, st := range subStates {
		if st.pendingTimer != nil {
			st.pendingTimer.Stop()
		}
	}
	delete(d.coalesce, id)
}

// stopAllCoalesce cancels every pending coalesce timer. Called from
// Close on dispatcher shutdown so no fake-/real-clock timers fire after
// the lifecycle errgroup has returned.
func (d *Dispatcher) stopAllCoalesce() {
	d.coalesceMu.Lock()
	defer d.coalesceMu.Unlock()
	for _, subStates := range d.coalesce {
		for _, st := range subStates {
			if st.pendingTimer != nil {
				st.pendingTimer.Stop()
				st.pendingTimer = nil
				st.pendingPayload = nil
			}
		}
	}
}

// urgencyForKind picks the RFC 8030 §5.3 Urgency header value per
// event class. Chat and new-mail are both "interactive" tier (re #200:
// maintainer decision to promote new-mail to HIGH); calendar remains
// "normal".
func urgencyForKind(k store.EntityKind) string {
	if k == store.EntityKindChatMessage || k == store.EntityKindEmail {
		return "high"
	}
	return "normal"
}

// SendVerificationPing dispatches the RFC 8620 §7.2 verification
// ping for a freshly created subscription. The JMAP push handler
// fires this asynchronously after PushSubscription/set { create }
// returns, so the JMAP response is not blocked on the push gateway.
//
// Outcome handling:
//   - 201/200/204: success; no further action (the client will echo
//     the verificationCode via /set update to flip Verified).
//   - 410/404: the URL is bad — delete the subscription immediately.
//   - other: log and give up; the next dispatcher pass to this row
//     will fail the same way and the client's UI surfaces "push
//     unconfirmed" until the user re-subscribes.
//
// verificationEnvelope is the RFC 8620 §7.2.2 PushVerification body the
// server posts to the client URL. The client then echoes
// verificationCode back via PushSubscription/set { update } to flip
// Verified.
type verificationBody struct {
	AtType             string `json:"@type"`
	PushSubscriptionID string `json:"pushSubscriptionId"`
	VerificationCode   string `json:"verificationCode"`
}

func verificationEnvelope(sub store.PushSubscription) verificationBody {
	return verificationBody{
		AtType:             "PushVerification",
		PushSubscriptionID: fmt.Sprintf("%d", sub.ID),
		VerificationCode:   sub.VerificationCode,
	}
}

func (d *Dispatcher) SendVerificationPing(ctx context.Context, sub store.PushSubscription) error {
	if sub.Transport.Normalized() == store.PushTransportFCM {
		return d.sendVerificationPingFCM(ctx, sub)
	}
	transport := string(sub.Transport.Normalized())
	// UnifiedPush (re #236) shares this whole path with Web Push --
	// only the VAPID Authorization header is omitted, at post() time.
	suppressAuth := sub.Transport.Normalized() == store.PushTransportUnifiedPush
	if !suppressAuth && !d.vapid.Configured() {
		return vapid.ErrNotConfigured
	}
	// RFC 8620 §7.2.1 PushVerification: a push-subscription record's
	// "keys" property is optional. When the client did not supply Web
	// Push (RFC 8291) keys the server posts the JSON envelope as
	// plaintext; when keys ARE present the body is aes128gcm-encrypted
	// per RFC 8291. The two cases use different Content-Type headers
	// (handled by post()).
	body, err := json.Marshal(verificationEnvelope(sub))
	if err != nil {
		return fmt.Errorf("webpush: marshal verification payload: %w", err)
	}
	encrypted := len(sub.P256DH) > 0 && len(sub.Auth) > 0
	payload := body
	if encrypted {
		payload, err = Encrypt(body, sub.P256DH, sub.Auth, nil)
		if err != nil {
			return fmt.Errorf("webpush: encrypt verification: %w", err)
		}
	}
	resp, err := d.post(ctx, sub, payload, "", "high", encrypted, suppressAuth)
	if err != nil {
		d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: verification ping failed",
			slog.Uint64("subscription", uint64(sub.ID)),
			slog.String("err", err.Error()))
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		observe.WebPushDeliveriesTotal.WithLabelValues("success", transport).Inc()
		return nil
	case resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusNotFound:
		observe.WebPushDeliveriesTotal.WithLabelValues("gone", transport).Inc()
		_ = d.store.Meta().DeletePushSubscription(ctx, sub.ID)
		d.rl.Forget(sub.ID)
		return fmt.Errorf("webpush: gateway returned %d on verification ping; subscription deleted", resp.StatusCode)
	default:
		observe.WebPushDeliveriesTotal.WithLabelValues("rejected", transport).Inc()
		return fmt.Errorf("webpush: gateway returned %d on verification ping", resp.StatusCode)
	}
}

// sendVerificationPingFCM is SendVerificationPing's FCM counterpart
// (re #200): it sends the same RFC 8620 §7.2.2 PushVerification
// envelope through the FCM transport, under a distinct "verification"
// data field so the Android client can tell a verification ping apart
// from a regular payload push. The client still confirms receipt by
// echoing verificationCode via PushSubscription/set { update } exactly
// as the Web Push flow requires — only the outbound leg differs.
func (d *Dispatcher) sendVerificationPingFCM(ctx context.Context, sub store.PushSubscription) error {
	if d.fcm == nil {
		return errors.New("webpush: FCM transport not configured")
	}
	body, err := json.Marshal(verificationEnvelope(sub))
	if err != nil {
		return fmt.Errorf("webpush: marshal verification payload: %w", err)
	}
	status, _, err := d.fcm.Send(ctx, fcm.Message{
		Token: sub.FCMToken,
		Data:  map[string]string{"verification": string(body)},
		// A verification ping is a one-shot handshake the client must
		// see promptly to flip Verified; treat it as high priority the
		// same way Web Push's SendVerificationPing hardcodes "high"
		// Urgency (re #200 priority-mapping follow-up).
		AndroidPriority: fcm.PriorityHigh,
	})
	if err != nil {
		d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: fcm verification ping failed",
			slog.Uint64("subscription", uint64(sub.ID)),
			slog.String("err", err.Error()))
		return err
	}
	switch {
	case status >= 200 && status < 300:
		observe.WebPushDeliveriesTotal.WithLabelValues("fcm_success", "fcm").Inc()
		return nil
	case status == http.StatusNotFound:
		observe.WebPushDeliveriesTotal.WithLabelValues("fcm_gone", "fcm").Inc()
		_ = d.store.Meta().DeletePushSubscription(ctx, sub.ID)
		d.rl.Forget(sub.ID)
		return fmt.Errorf("webpush: fcm returned %d on verification ping; subscription deleted", status)
	default:
		observe.WebPushDeliveriesTotal.WithLabelValues("fcm_rejected", "fcm").Inc()
		return fmt.Errorf("webpush: fcm returned %d on verification ping", status)
	}
}

// deliver runs the encrypt + POST path for a non-verification push.
// Outcome handling per REQ-PROTO-123 lives here. suppressAuth (re
// #236) omits the VAPID `Authorization` header at post() time -- the
// only wire difference between the Web Push and UnifiedPush
// transports, both of which call deliver unchanged.
func (d *Dispatcher) deliver(
	ctx context.Context,
	sub store.PushSubscription,
	payload []byte,
	coalesceTag string,
	urgency string,
	suppressAuth bool,
	retry429 bool,
) (retryable bool) {
	transport := string(sub.Transport.Normalized())
	// Same keys-optional split as SendVerificationPing: encrypt only
	// when the client provided Web Push (RFC 8291) keys. Without keys
	// the JSON body is posted as plaintext (RFC 8620 §7.2.1).
	encrypted := len(sub.P256DH) > 0 && len(sub.Auth) > 0
	body := payload
	if encrypted {
		var err error
		body, err = Encrypt(payload, sub.P256DH, sub.Auth, nil)
		if err != nil {
			d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: encrypt",
				slog.Uint64("subscription", uint64(sub.ID)),
				slog.String("err", err.Error()))
			observe.WebPushDeliveriesTotal.WithLabelValues("rejected", transport).Inc()
			return false
		}
	}
	startedAt := d.clock.Now()
	resp, err := d.post(ctx, sub, body, coalesceTag, urgency, encrypted, suppressAuth)
	if err != nil {
		d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: post",
			slog.Uint64("subscription", uint64(sub.ID)),
			slog.String("err", err.Error()))
		observe.WebPushDeliveriesTotal.WithLabelValues("rejected", transport).Inc()
		d.scheduleRetry(sub, true)
		return true
	}
	defer resp.Body.Close()
	observe.WebPushDeliverySeconds.Observe(d.clock.Now().Sub(startedAt).Seconds())

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		observe.WebPushDeliveriesTotal.WithLabelValues("success", transport).Inc()
		d.clearRetry(sub.ID)
		d.markCoalesceSent(sub.ID, coalesceTag)
		// Best-effort touch of UpdatedAt by a no-op update; the
		// store does not yet expose a dedicated "touch" method, so
		// we call UpdatePushSubscription with the current row to
		// bump its UpdatedAt. A persistence-layer failure here is
		// not fatal — the success metric has already incremented.
		_ = d.store.Meta().UpdatePushSubscription(ctx, sub)
	case resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusNotFound:
		observe.WebPushDeliveriesTotal.WithLabelValues("gone", transport).Inc()
		_ = d.store.Meta().DeletePushSubscription(ctx, sub.ID)
		d.clearRetry(sub.ID)
		d.dropCoalesce(sub.ID)
		d.rl.Forget(sub.ID)
	case resp.StatusCode >= 500 || (retry429 && resp.StatusCode == http.StatusTooManyRequests):
		observe.WebPushDeliveriesTotal.WithLabelValues("retry", transport).Inc()
		d.scheduleRetry(sub, true)
		return true
	case resp.StatusCode >= 400:
		// 4xx other than 410/404: bounded retry, then destroy.
		exhausted := d.scheduleRetry(sub, false)
		if exhausted {
			observe.WebPushDeliveriesTotal.WithLabelValues("rejected", transport).Inc()
			_ = d.store.Meta().DeletePushSubscription(ctx, sub.ID)
			d.clearRetry(sub.ID)
			d.dropCoalesce(sub.ID)
			d.rl.Forget(sub.ID)
		} else {
			observe.WebPushDeliveriesTotal.WithLabelValues("retry", transport).Inc()
		}
	default:
		// 1xx / 3xx: unexpected. Log and treat as non-success.
		observe.WebPushDeliveriesTotal.WithLabelValues("rejected", transport).Inc()
	}
	return false
}

// deliverFCM sends payload to sub via the FCM HTTP v1 transport
// (re #200). It applies the same outcome handling as deliver (Web
// Push's RFC 8030 POST path) so the shared retry/backoff state in
// d.attempt and the coalesce bookkeeping in d.coalesce behave
// identically regardless of transport — success clears retry state and
// records the coalesce send, "gone" destroys the subscription, 5xx
// retries with the existing backoff schedule, and other 4xx get the
// bounded retry-then-destroy budget.
//
// FCM HTTP v1 status mapping: 200 success; 404 is FCM's UNREGISTERED
// error (the token is stale — app uninstalled or reinstalled with a
// fresh token), the same "gone" handling Web Push applies on 404/410;
// 5xx is transient (UNAVAILABLE/INTERNAL); other 4xx covers
// INVALID_ARGUMENT (400), SENDER_ID_MISMATCH (403), and
// QUOTA_EXCEEDED (429).
//
// The payload carries the same JMAP StateChange envelope BuildPayload
// produces for Web Push, as a single data field: FCM's "data" map is
// string-valued, so there is nothing to flatten beyond that.
//
// urgency (the same value sendOne computed via urgencyForKind for Web
// Push's Urgency header) is mapped to FCM's AndroidConfig.priority by
// androidPriorityForUrgency (re #200 priority-mapping follow-up), so
// time-sensitive event classes wake the device promptly on both
// transports.
func (d *Dispatcher) deliverFCM(
	ctx context.Context,
	sub store.PushSubscription,
	payload []byte,
	coalesceTag, urgency string,
	retry429 bool,
) (retryable bool) {
	if d.fcm == nil {
		d.logger.LogAttrs(ctx, slog.LevelWarn,
			"webpush: FCM transport not configured; dropping FCM subscription's push",
			slog.Uint64("subscription", uint64(sub.ID)))
		observe.WebPushDeliveriesTotal.WithLabelValues("fcm_not_configured", "fcm").Inc()
		return false
	}
	startedAt := d.clock.Now()
	status, body, err := d.fcm.Send(ctx, fcm.Message{
		Token:           sub.FCMToken,
		Data:            map[string]string{"payload": string(payload)},
		AndroidPriority: androidPriorityForUrgency(urgency),
	})
	if err != nil {
		d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: fcm send",
			slog.Uint64("subscription", uint64(sub.ID)),
			slog.String("err", err.Error()))
		observe.WebPushDeliveriesTotal.WithLabelValues("fcm_rejected", "fcm").Inc()
		d.scheduleRetry(sub, true)
		return true
	}
	observe.WebPushDeliverySeconds.Observe(d.clock.Now().Sub(startedAt).Seconds())

	switch {
	case status >= 200 && status < 300:
		observe.WebPushDeliveriesTotal.WithLabelValues("fcm_success", "fcm").Inc()
		d.clearRetry(sub.ID)
		d.markCoalesceSent(sub.ID, coalesceTag)
		_ = d.store.Meta().UpdatePushSubscription(ctx, sub)
	case status == http.StatusNotFound:
		observe.WebPushDeliveriesTotal.WithLabelValues("fcm_gone", "fcm").Inc()
		_ = d.store.Meta().DeletePushSubscription(ctx, sub.ID)
		d.clearRetry(sub.ID)
		d.dropCoalesce(sub.ID)
		d.rl.Forget(sub.ID)
	case status >= 500 || (retry429 && status == http.StatusTooManyRequests):
		observe.WebPushDeliveriesTotal.WithLabelValues("fcm_retry", "fcm").Inc()
		d.scheduleRetry(sub, true)
		return true
	case status >= 400:
		exhausted := d.scheduleRetry(sub, false)
		if exhausted {
			observe.WebPushDeliveriesTotal.WithLabelValues("fcm_rejected", "fcm").Inc()
			_ = d.store.Meta().DeletePushSubscription(ctx, sub.ID)
			d.clearRetry(sub.ID)
			d.dropCoalesce(sub.ID)
			d.rl.Forget(sub.ID)
		} else {
			observe.WebPushDeliveriesTotal.WithLabelValues("fcm_retry", "fcm").Inc()
		}
	default:
		observe.WebPushDeliveriesTotal.WithLabelValues("fcm_rejected", "fcm").Inc()
		d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: fcm unexpected status",
			slog.Uint64("subscription", uint64(sub.ID)),
			slog.Int("status", status),
			slog.String("body", string(body)))
	}
	return false
}

// post builds and sends one outbound HTTP request. Unless suppressAuth
// is set it signs a fresh VAPID JWT per request (audience = origin of
// sub.URL) and attaches it as the Authorization header, alongside the
// other RFC 8030 transport headers.
//
// suppressAuth (re #236) is the UnifiedPush transport's one wire
// difference from Web Push: a UnifiedPush distributor endpoint is not
// VAPID-authenticated, so the header must not appear on the wire. No
// JWT is signed in that case either, so a deployment running
// UnifiedPush-only need not provision a VAPID keypair.
func (d *Dispatcher) post(
	ctx context.Context,
	sub store.PushSubscription,
	body []byte,
	coalesceTag, urgency string,
	encrypted bool,
	suppressAuth bool,
) (*http.Response, error) {
	reqCtx, cancel := context.WithTimeout(ctx, d.httpTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, sub.URL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("webpush: new request: %w", err)
	}
	if encrypted {
		// RFC 8291 / 8030 § 5.3: aes128gcm-encrypted Web Push body.
		req.Header.Set("Content-Encoding", "aes128gcm")
		req.Header.Set("Content-Type", "application/octet-stream")
	} else {
		// RFC 8620 §7.2.1: keys-less subscriptions receive plaintext
		// JMAP envelopes (PushVerification / StateChange) as JSON.
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("TTL", fmt.Sprintf("%d", DefaultTTLSeconds))
	req.Header.Set("Urgency", urgency)
	if !suppressAuth {
		audience, err := vapid.AudienceFromEndpoint(sub.URL)
		if err != nil {
			return nil, err
		}
		now := d.clock.Now()
		jwt, err := d.vapid.SignVAPIDJWT(audience, now, now.Add(d.jwtExpiry), d.subject)
		if err != nil {
			return nil, fmt.Errorf("webpush: sign jwt: %w", err)
		}
		pub, err := d.vapid.PublicKeyB64URL()
		if err != nil {
			return nil, fmt.Errorf("webpush: public key: %w", err)
		}
		req.Header.Set("Authorization", fmt.Sprintf("vapid t=%s, k=%s", jwt, pub))
	}
	if coalesceTag != "" {
		// REQ-PROTO-124: the coalesce-tag rides on the RFC 8030 §5.4
		// Topic header so the gateway / browser replaces a prior
		// notification with the same tag instead of stacking. RFC
		// 8030 requires the value to be URL-safe base64; tags built
		// by BuildPayload (e.g. "email/<thread_id>") may contain
		// "/" or other characters outside that set, so sanitiseTopic
		// hashes when needed.
		req.Header.Set("Topic", sanitiseTopic(coalesceTag))
	}
	return d.doer.Do(req)
}

// sanitiseTopic returns tag if it is already URL-safe base64 (RFC 8030
// §5.4 requirement), else returns a sha256 + base64url digest of tag.
// The digest is stable across deliveries so two events sharing a tag
// also share the sanitised Topic value, preserving REQ-PROTO-124's
// replacement semantics.
func sanitiseTopic(tag string) string {
	if isURLSafeBase64(tag) && len(tag) <= 32 {
		return tag
	}
	sum := sha256.Sum256([]byte(tag))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// isURLSafeBase64 reports whether s consists exclusively of URL-safe
// base64 characters (A-Z, a-z, 0-9, '-', '_'). The function is the
// fast-path check sanitiseTopic consults before falling through to a
// hash; an empty string is reported as URL-safe (the caller has
// already dropped empty tags before reaching here).
func isURLSafeBase64(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z':
		case c >= 'a' && c <= 'z':
		case c >= '0' && c <= '9':
		case c == '-' || c == '_':
		default:
			return false
		}
	}
	return true
}

// scheduleRetry records a retry attempt for sub and returns true when
// the retry budget for the relevant class has been exhausted (and the
// caller should destroy the subscription).
//
// is5xx selects the per-class budget: 5xx gets 5 attempts with the
// (1, 4, 16, 64, 256) second backoff; 4xx gets 3 attempts with
// (1, 4, 16). Both schedules use base-4 exponential backoff capped at
// the per-class attempt count.
func (d *Dispatcher) scheduleRetry(sub store.PushSubscription, is5xx bool) (exhausted bool) {
	d.retryMu.Lock()
	defer d.retryMu.Unlock()
	at := d.attempt[sub.ID]
	if at == nil {
		at = &subAttempt{}
		d.attempt[sub.ID] = at
	}
	at.count++
	at.last5xxClass = is5xx
	limit := d.maxAttempts4xx
	if is5xx {
		limit = d.maxAttempts5xx
	}
	if at.count >= limit {
		return true
	}
	at.nextAttempt = d.clock.Now().Add(backoffDelay(at.count))
	return false
}

// backoffDelay is the wait after the count-th failed attempt: 4^(count-1)
// seconds.
func backoffDelay(count int) time.Duration {
	delay := time.Second
	for i := 1; i < count; i++ {
		delay *= 4
	}
	return delay
}

// clearRetry forgets the in-memory retry state for sub. Called on
// success (the next failure starts fresh) and on destroy (no point
// keeping bookkeeping for a row that no longer exists).
func (d *Dispatcher) clearRetry(id store.PushSubscriptionID) {
	d.retryMu.Lock()
	delete(d.attempt, id)
	d.retryMu.Unlock()
}

// Kick wakes the Run loop if it is idle. Exposed so future callers
// (e.g. a 3.8c coalescing flush) can nudge the dispatcher without
// waiting a full PollInterval; today only Run reads kickCh, so the
// channel sees no traffic until 3.8c lands the producer.
func (d *Dispatcher) Kick() {
	select {
	case d.kickCh <- struct{}{}:
	default:
	}
}

func orDefault[T ~int64 | ~int](v, def T) T {
	if v <= 0 {
		return def
	}
	return v
}
