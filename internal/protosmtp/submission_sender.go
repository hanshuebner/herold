package protosmtp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hanshuebner/herold/internal/auth/sendpolicy"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
)

// maxReplyAddrBytes bounds an address quoted in a reply line, so the
// line stays within the RFC 5321 §4.5.3.1.5 limit of 512 octets.
const maxReplyAddrBytes = 254

// isSubmission reports whether the session runs on a submission
// listener.
func (sess *session) isSubmission() bool {
	return sess.mode == SubmissionSTARTTLS || sess.mode == SubmissionImplicitTLS
}

// signedInOwns returns the ownership rule of the signed-in user
// (REQ-FLOW-41).
func (sess *session) signedInOwns() sendpolicy.OwnerFunc {
	return func(ctx context.Context, addr string) (sendpolicy.Decision, error) {
		meta := sess.srv.store.Meta()
		p, err := meta.GetPrincipalByID(ctx, sess.authPrincipal)
		if err != nil {
			return sendpolicy.Decision{}, err
		}
		return sendpolicy.CheckSignedIn(ctx, meta, p, addr)
	}
}

// checkSender applies the sender ownership rule to addr. On refusal or
// store failure it writes the reply and returns false. code is the
// permanent reply code for a refusal; what names the place addr was
// found.
func (sess *session) checkSender(addr, code, what string) bool {
	dec, err := sess.signedInOwns()(sess.ctx, strings.ToLower(addr))
	if err != nil {
		sess.replySenderCheckFailed(err)
		return false
	}
	if dec.Allowed {
		return true
	}
	sess.refuseSender(addr, code, what, dec.Reason)
	return false
}

func (sess *session) replySenderCheckFailed(err error) {
	sess.log.ErrorContext(sess.ctx, "smtp submission: sender ownership check failed",
		slog.String("activity", observe.ActivitySystem),
		slog.String("err", err.Error()))
	sess.writeReply("451 4.3.0 sender check failed, try again later")
}

// refuseSender records the refusal of addr and writes the reply.
func (sess *session) refuseSender(addr, code, what string, reason sendpolicy.Reason) {
	ctx := sess.ctx
	meta := sess.srv.store.Meta()
	observe.RegisterSendPolicyMetrics()
	observe.SendForbiddenFromTotal.WithLabelValues(string(sendpolicy.SourceSMTP)).Inc()
	observe.SMTPMessagesRejectedTotal.WithLabelValues(sess.mode.String(), "policy").Inc()
	_ = meta.AppendAuditLog(ctx, store.AuditLogEntry{
		At:         sess.srv.clk.Now(),
		ActorKind:  store.ActorPrincipal,
		ActorID:    strconv.FormatUint(uint64(sess.authPrincipal), 10),
		Action:     "mail.send.forbidden_from",
		Subject:    addr,
		RemoteAddr: sess.remoteIP,
		Outcome:    store.OutcomeFailure,
		Message:    "from address not owned by principal",
		Metadata:   map[string]string{"from": addr, "source": string(sendpolicy.SourceSMTP), "reason": string(reason)},
	})
	sess.log.WarnContext(ctx, "smtp submission: sender refused",
		slog.String("activity", observe.ActivityUser),
		slog.String("from", addr),
		slog.String("where", what),
		slog.Uint64("principal_id", uint64(sess.authPrincipal)))
	sess.writeReply(fmt.Sprintf("%s 5.7.1 %s <%s> is not your address; add it as a verified identity or ask your administrator for an alias",
		code, what, replySafe(addr)))
}

// checkFromHeader applies the From header rule to raw, the message as
// received. On refusal it writes the reply and returns false.
func (sess *session) checkFromHeader(raw []byte) bool {
	refusal, err := sendpolicy.CheckHeaderFrom(sess.ctx, raw, sess.signedInOwns())
	var he *sendpolicy.HeaderError
	switch {
	case errors.As(err, &he):
		observe.SMTPMessagesRejectedTotal.WithLabelValues(sess.mode.String(), "policy").Inc()
		sess.log.WarnContext(sess.ctx, "smtp submission: message refused",
			slog.String("activity", observe.ActivityUser),
			slog.String("reason", he.Reason),
			slog.Uint64("principal_id", uint64(sess.authPrincipal)))
		sess.writeReply("550 5.6.0 " + he.Reason)
		return false
	case err != nil:
		sess.replySenderCheckFailed(err)
		return false
	case refusal != nil:
		sess.refuseSender(refusal.Address, "550", "From header address", refusal.Reason)
		return false
	}
	return true
}

// replySafe renders a client-supplied address for a reply line: control
// characters become "?" and the length is bounded at a rune boundary.
func replySafe(addr string) string {
	addr = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, addr)
	if len(addr) > maxReplyAddrBytes {
		cut := maxReplyAddrBytes
		for cut > 0 && !utf8.RuneStart(addr[cut]) {
			cut--
		}
		addr = addr[:cut]
	}
	return addr
}
