package webpush

// externalaccount_delivery.go delivers the refusal notice (REQ-PUSH-110). A
// breakage produces a single notice with no later event to make up for a lost
// one, so each (subscription, account) pair stays queued until the gateway
// takes it, the account is no longer refused, or the attempts are used up. The
// queue lives in memory.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
)

type noticeKey struct {
	sub    store.PushSubscriptionID
	entity uint64
}

// pendingNotice is one refusal notice awaiting delivery to one subscription.
// The payload is built from ev before every attempt, which also establishes
// that the account is still refused since the time ev records.
type pendingNotice struct {
	ev       store.StateChange
	attempts int
	nextAt   time.Time
}

func stateChangeOf(ch store.FTSChange) store.StateChange {
	return store.StateChange{
		Seq:            store.ChangeSeq(ch.Seq),
		PrincipalID:    ch.PrincipalID,
		Kind:           ch.Kind,
		EntityID:       ch.EntityID,
		ParentEntityID: ch.ParentEntityID,
		Op:             ch.Op,
		ProducedAt:     ch.ProducedAt,
	}
}

// prepareNotices reads what an ExternalAccount change-feed row has to send. An
// error is a failed store read; the caller leaves the row unconsumed.
func (d *Dispatcher) prepareNotices(ctx context.Context, ch store.FTSChange) (map[noticeKey]*pendingNotice, error) {
	ev := stateChangeOf(ch)
	if ev.Op != store.ChangeOpCreated {
		return nil, nil
	}
	subs, err := d.store.Meta().ListPushSubscriptionsByPrincipal(ctx, ev.PrincipalID)
	if err != nil {
		return nil, fmt.Errorf("webpush: list subscriptions: %w", err)
	}
	if _, err := BuildPayload(ctx, d.store, ev); errors.Is(err, errUnsupportedKind) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	out := make(map[noticeKey]*pendingNotice, len(subs))
	for _, sub := range subs {
		out[noticeKey{sub.ID, ev.EntityID}] = &pendingNotice{ev: ev}
	}
	return out, nil
}

// queueNotices adds notices; a newer breakage of an account replaces the
// notice still queued for an earlier one.
func (d *Dispatcher) queueNotices(notices map[noticeKey]*pendingNotice) {
	for k, n := range notices {
		d.notices[k] = n
	}
}

// flushNotices attempts every queued notice that is due.
func (d *Dispatcher) flushNotices(ctx context.Context) {
	for k, n := range d.notices {
		if d.clock.Now().Before(n.nextAt) {
			continue
		}
		if d.attemptNotice(ctx, k.sub, n) {
			delete(d.notices, k)
		}
	}
}

// attemptNotice tries to deliver n and reports whether it leaves the queue.
// The notice is exempt from the per-subscription rate limit; it waits out a
// retry backoff and the coalescing window of its tag.
func (d *Dispatcher) attemptNotice(ctx context.Context, id store.PushSubscriptionID, n *pendingNotice) (done bool) {
	subs, err := d.store.Meta().ListPushSubscriptionsByPrincipal(ctx, n.ev.PrincipalID)
	if err != nil {
		d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: list subscriptions",
			slog.Uint64("principal", uint64(n.ev.PrincipalID)),
			slog.String("err", err.Error()))
		return false
	}
	i := slices.IndexFunc(subs, func(s store.PushSubscription) bool { return s.ID == id })
	if i < 0 {
		return true
	}
	sub := subs[i]
	now := d.clock.Now()
	if !sub.Verified || !subscriptionMatchesKind(sub, n.ev.Kind) ||
		(sub.Expires != nil && now.After(*sub.Expires)) {
		return true
	}
	payload, err := BuildPayload(ctx, d.store, n.ev)
	if errors.Is(err, errUnsupportedKind) {
		return true
	}
	if err != nil {
		d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: build payload",
			slog.Uint64("principal", uint64(n.ev.PrincipalID)),
			slog.String("err", err.Error()))
		return false
	}
	rules, err := ParseRules(sub.NotificationRulesJSON)
	if err != nil {
		d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: notificationRules parse failed; using defaults",
			slog.Uint64("subscription", uint64(sub.ID)),
			slog.String("err", err.Error()))
		rules = DefaultRules()
	}
	transport := string(sub.Transport.Normalized())
	if decision := Evaluate(ctx, rules, d.store, n.ev, now); !decision.Allow {
		observe.WebPushDeliveriesTotal.WithLabelValues("dropped_by_rule", transport).Inc()
		return true
	}
	if vapidPub, _ := d.vapid.PublicKeyB64URL(); vapidStale(vapidPub, sub) {
		observe.WebPushDeliveriesTotal.WithLabelValues("dropped_no_match_vapid", transport).Inc()
		return true
	}
	if until, ok := d.retryBackoffUntil(sub.ID); ok {
		n.nextAt = until
		return false
	}
	if until, ok := d.coalescedUntil(sub.ID, payload.CoalesceTag); ok {
		n.nextAt = until
		return false
	}
	if !d.dispatchDeliver(ctx, sub, payload.JSON, payload.CoalesceTag, urgencyForKind(n.ev.Kind), true) {
		return true
	}
	n.attempts++
	if n.attempts >= d.maxAttempts5xx {
		d.logger.LogAttrs(ctx, slog.LevelWarn, "webpush: external account notice undelivered",
			slog.Uint64("subscription", uint64(sub.ID)),
			slog.Int("attempts", n.attempts))
		return true
	}
	n.nextAt = d.clock.Now().Add(backoffDelay(n.attempts))
	return false
}

// retryBackoffUntil returns the end of id's pending retry backoff, if any.
func (d *Dispatcher) retryBackoffUntil(id store.PushSubscriptionID) (time.Time, bool) {
	d.retryMu.Lock()
	defer d.retryMu.Unlock()
	at := d.attempt[id]
	if at == nil || !d.clock.Now().Before(at.nextAttempt) {
		return time.Time{}, false
	}
	return at.nextAttempt, true
}

// coalescedUntil returns the end of the coalescing window of (id, tag), if the
// last send for it is inside the window.
func (d *Dispatcher) coalescedUntil(id store.PushSubscriptionID, tag string) (time.Time, bool) {
	d.coalesceMu.Lock()
	defer d.coalesceMu.Unlock()
	st := d.coalesce[id][tag]
	if st == nil || st.lastSentAt.IsZero() {
		return time.Time{}, false
	}
	until := st.lastSentAt.Add(d.coalesceWindow)
	return until, d.clock.Now().Before(until)
}
