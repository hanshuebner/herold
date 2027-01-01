package protosmtp

import (
	"bytes"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hanshuebner/herold/internal/auth/sendpolicy"
	"github.com/hanshuebner/herold/internal/mailparse"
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

// checkSender applies the sender ownership rule (REQ-FLOW-41) to addr
// for the signed-in principal. On refusal or store failure it writes the
// reply and returns false. code is the permanent reply code for a
// refusal; what names the place addr was found.
func (sess *session) checkSender(addr, code, what string) bool {
	ctx := sess.ctx
	meta := sess.srv.store.Meta()
	p, err := meta.GetPrincipalByID(ctx, sess.authPrincipal)
	var dec sendpolicy.Decision
	if err == nil {
		dec, err = sendpolicy.CheckSignedIn(ctx, meta, p, strings.ToLower(addr))
	}
	if err != nil {
		sess.log.ErrorContext(ctx, "smtp submission: sender ownership check failed",
			slog.String("activity", observe.ActivitySystem),
			slog.String("err", err.Error()))
		sess.writeReply("451 4.3.0 sender check failed, try again later")
		return false
	}
	if dec.Allowed {
		return true
	}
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
		Metadata:   map[string]string{"from": addr, "source": string(sendpolicy.SourceSMTP), "reason": string(dec.Reason)},
	})
	sess.log.WarnContext(ctx, "smtp submission: sender refused",
		slog.String("activity", observe.ActivityUser),
		slog.String("from", addr),
		slog.String("where", what),
		slog.Uint64("principal_id", uint64(sess.authPrincipal)))
	sess.writeReply(fmt.Sprintf("%s 5.7.1 %s <%s> is not your address; add it as a verified identity or ask your administrator for an alias",
		code, what, replySafe(addr)))
	return false
}

// checkFromHeader requires the message to carry exactly one From field
// whose every address the signed-in user owns. raw is the message as
// received, hdrs its parsed header. On refusal it writes the reply and
// returns false.
func (sess *session) checkFromHeader(raw []byte, hdrs mailparse.Headers) bool {
	refuse := func(reason string) bool {
		observe.SMTPMessagesRejectedTotal.WithLabelValues(sess.mode.String(), "policy").Inc()
		sess.log.WarnContext(sess.ctx, "smtp submission: message refused",
			slog.String("activity", observe.ActivityUser),
			slog.String("reason", reason),
			slog.Uint64("principal_id", uint64(sess.authPrincipal)))
		sess.writeReply("550 5.6.0 " + reason)
		return false
	}
	// A receiver that takes a bare CR for a line end would read header
	// fields this check does not see.
	if headerHasBareCR(raw) {
		return refuse("message header contains a bare CR")
	}
	var fields []string
	for _, key := range hdrs.Keys() {
		// net/textproto keeps "From :" under its own key.
		if strings.EqualFold(strings.TrimSpace(key), "From") {
			fields = append(fields, hdrs.GetAll(key)...)
		}
	}
	if len(fields) != 1 {
		return refuse("message needs exactly one From header field")
	}
	addrs, err := mailparse.ParseAddressListHeader(fields[0])
	if err != nil || len(addrs) == 0 {
		return refuse("From header names no address that can be read")
	}
	for _, a := range addrs {
		if !sess.checkSender(a.Address, "550", "From header address") {
			return false
		}
	}
	return true
}

// headerHasBareCR reports whether a header line of raw holds a CR that
// is not part of its line ending.
func headerHasBareCR(raw []byte) bool {
	for len(raw) > 0 {
		line, rest, _ := bytes.Cut(raw, []byte{'\n'})
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(line) == 0 {
			return false
		}
		if bytes.IndexByte(line, '\r') >= 0 {
			return true
		}
		raw = rest
	}
	return false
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
