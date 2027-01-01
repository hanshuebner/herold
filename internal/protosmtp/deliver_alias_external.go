package protosmtp

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/spam"
	"github.com/hanshuebner/herold/internal/store"
)

// externalAliasOnlyEnvelope reports whether the message arrived on the
// relay listener and every envelope recipient is an external-target
// alias (REQ-FLOW-110). DATA carries one reply for all recipients, so
// only such an envelope can be refused for what would be forwarded.
func (sess *session) externalAliasOnlyEnvelope() bool {
	if sess.mode != RelayIn || len(sess.envelope.rcpts) == 0 {
		return false
	}
	for _, rc := range sess.envelope.rcpts {
		if rc.externalForward == "" {
			return false
		}
	}
	return true
}

// refuseSpamForward answers DATA with 550 for a spam-classified message
// that would only be forwarded to external addresses, so the sending MTA
// notifies the sender and this server relays nothing (REQ-FLOW-110).
func (sess *session) refuseSpamForward(ctx context.Context, msg mailparse.Message, cls spam.Classification) {
	rcpts := make([]string, len(sess.envelope.rcpts))
	for i, rc := range sess.envelope.rcpts {
		rcpts[i] = rc.addr
	}
	rcptTo := strings.Join(rcpts, ",")
	observe.SMTPMessagesRejectedTotal.WithLabelValues(sess.mode.String(), "spam").Inc()
	sess.log.InfoContext(ctx, "smtp data: spam for external-target alias refused",
		slog.String("activity", observe.ActivityAudit),
		slog.String("message_id", msg.Envelope.MessageID),
		slog.String("mail_from", sess.envelope.mailFrom),
		slog.String("rcpt_to", rcptTo),
		slog.Float64("score", cls.Score))
	if err := sess.srv.store.Meta().AppendAuditLog(ctx, store.AuditLogEntry{
		At:         sess.srv.clk.Now(),
		ActorKind:  store.ActorSystem,
		ActorID:    "smtp",
		Action:     "smtp.spam_refused",
		Subject:    "recipient:" + rcpts[0],
		RemoteAddr: sess.remoteIP,
		Outcome:    store.OutcomeFailure,
		Message:    "spam for external-target alias refused at DATA",
		Domain:     domainOfRecipient(rcpts[0]),
		Metadata: map[string]string{
			"session_id": sess.sessID,
			"message_id": msg.Envelope.MessageID,
			"mail_from":  sess.envelope.mailFrom,
			"rcpt_to":    rcptTo,
			"score":      strconv.FormatFloat(cls.Score, 'f', -1, 64),
		},
	}); err != nil {
		sess.log.WarnContext(ctx, "smtp data: audit spam refusal",
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
	}
	sess.writeReply("550 5.7.1 message refused as spam")
}

// addExternalAliasOwnAddresses merges the external-alias recipients into
// the own-address set of one classify call (REQ-FLOW-113). localResolved
// says own holds a local recipient's addresses.
//
// Without a local recipient every alias is added and the set is reported
// incomplete: the remote mailbox's other addresses are unknown here, so
// recipient_not_own stays out of the decisive-signal resolution.
//
// With a local recipient only aliases named in To or Cc are added. The
// classify request appears in that principal's transparency record,
// which must not reveal a blind-copied address.
func addExternalAliasOwnAddresses(msg mailparse.Message, own []string, recipients []recipientRef, localResolved bool) (merged []string, complete bool) {
	visible := make(map[string]bool)
	for _, a := range msg.Envelope.To {
		visible[strings.ToLower(strings.TrimSpace(a.Address))] = true
	}
	for _, a := range msg.Envelope.Cc {
		visible[strings.ToLower(strings.TrimSpace(a.Address))] = true
	}
	merged, complete = own, true
	for _, r := range recipients {
		if !r.externalAlias {
			continue
		}
		if !localResolved {
			complete = false
		}
		addr := strings.ToLower(r.addr)
		if (localResolved && !visible[addr]) || slices.Contains(merged, addr) {
			continue
		}
		merged = append(merged, addr)
	}
	slices.Sort(merged)
	return merged, complete
}
