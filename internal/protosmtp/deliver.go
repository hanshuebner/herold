package protosmtp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/mail"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/categorise"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/extimg"
	"github.com/hanshuebner/herold/internal/mailauth"
	"github.com/hanshuebner/herold/internal/maildkim"
	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/queue"
	"github.com/hanshuebner/herold/internal/sieve"
	"github.com/hanshuebner/herold/internal/spam"
	"github.com/hanshuebner/herold/internal/spamlog"
	"github.com/hanshuebner/herold/internal/srs"
	"github.com/hanshuebner/herold/internal/store"
)

// finishMessage is called by DATA / BDAT LAST. spill is the open spill
// file whose contents are the CRLF-normalised message body (no
// dot-stuffing). It runs the delivery pipeline and emits the final 250
// or transient/perm error reply. The spill file is NOT closed here; the
// envelope's resetEnvelope handles cleanup on every exit path.
func (sess *session) finishMessage(spill *os.File) {
	// The account's sign-ins may have ended while the body arrived.
	if !sess.signIn.Valid(sess.ctx) {
		sess.writeReply("454 4.7.0 your sign-in ended")
		return
	}
	ctx := sess.ctx

	// DKIM/ARC/SPF/DMARC verification: stream from the seekable spill file.
	// runMailAuth seeks the file itself before each verifier call so the body
	// is never loaded into RAM for the verify path (REQ-STORE-19 Phase 2b).
	authResults, _ := sess.runMailAuth(ctx, spill)

	// Read a bounded slice from the spill for the stages that still need a
	// []byte: mailparse.Parse, attpol, spam classification, and the non-extimg
	// final blob assembly. The verify path above is done; seek back to 0.
	// (REQ-STORE-19 Phase 2b eliminated the full-body read for auth; Phase 2c
	// eliminated the enmime round-trip for extimg. mailparse.Parse still
	// buffers internally, so this ReadAll remains until Phase 3.)
	if _, err := spill.Seek(0, io.SeekStart); err != nil {
		sess.log.ErrorContext(ctx, "smtp data: spill seek",
			slog.String("activity", observe.ActivitySystem),
			slog.String("err", err.Error()))
		sess.writeReply("451 4.3.0 temporary storage failure")
		sess.resetEnvelope()
		return
	}
	body, err := io.ReadAll(io.LimitReader(spill, sess.srv.opts.MaxMessageSize+1))
	if err != nil {
		sess.log.ErrorContext(ctx, "smtp data: spill read",
			slog.String("activity", observe.ActivitySystem),
			slog.String("err", err.Error()))
		sess.writeReply("451 4.3.0 temporary storage failure")
		sess.resetEnvelope()
		return
	}
	// Spam classification.
	msg, perr := mailparse.Parse(bytes.NewReader(body), mailparse.NewParseOptions())
	if perr != nil {
		sess.log.InfoContext(ctx, "smtp data: parse failed",
			slog.String("activity", observe.ActivitySystem),
			slog.String("err", perr.Error()))
		observe.SMTPMessagesRejectedTotal.WithLabelValues(sess.mode.String(), "policy").Inc()
		sess.writeReply("554 5.6.0 message parse failed: " + perr.Error())
		sess.resetEnvelope()
		return
	}

	// REQ-FLOW-41 / REQ-FLOW-42: a submitted message names only
	// addresses of the signed-in user in From. DATA and BDAT both end
	// here, ahead of anything that stores or queues the message.
	if sess.isSubmission() && !sess.checkFromHeader(body) {
		sess.resetEnvelope()
		return
	}

	// Read before the attachment policy check, which drops refusing
	// recipients from the envelope: a mixed envelope stays mixed
	// (REQ-FLOW-111).
	forwardOnly := sess.externalAliasOnlyEnvelope()

	// REQ-FLOW-ATTPOL-01: header-only inbound attachment policy check.
	// Inspects the parsed top-level MIME structure between DATA accept
	// and 250 OK; refuses with 552 5.3.4 when ANY recipient has
	// inbound_attachment_policy = reject_at_data AND the top-level
	// shape carries an attachment.
	if sess.applyAttPolHeaderCheck(ctx, msg, body) {
		// All recipients refused at the message-wide level: reply
		// 552, drop, and return.
		sess.resetEnvelope()
		return
	}

	clsAttempt := sess.classify(ctx, msg, authResults)
	classification := clsAttempt.Classification
	ownAddresses := clsAttempt.OwnAddresses
	listenerLabel := sess.mode.String()
	// Track inbound DATA bytes (best-effort; counts the body bytes the
	// session received, not framing or commands).
	observe.SMTPDataBytesTotal.WithLabelValues(listenerLabel, "in").Add(float64(len(body)))
	// Refuse ahead of external-image rewriting and the blob write, so a
	// refused message leaves nothing behind. Every other verdict,
	// including a classifier failure, is forwarded (REQ-FLOW-112).
	sess.spamDelivery = spamlog.Delivery{}
	sess.spamOverride = ""
	sess.spamAttempted = clsAttempt.Attempted
	if forwardOnly && classification.Verdict == spam.Spam {
		sess.refuseSpamForward(ctx, msg, classification)
		sess.spamDelivery.Refused = true
		sess.recordSpamOutcome(ctx, msg, classification)
		sess.resetEnvelope()
		return
	}
	// Stamp the spam verdict onto authResults so the renderer surfaces
	// it as an "x-herold-spam=<verdict>" method on the
	// Authentication-Results header (RFC 8601 §2.7 experimental method
	// prefix). Operators inspecting the stored message can therefore see
	// what the classifier decided. We only attach a SpamResult when the
	// classifier was wired up — a Verdict of Unclassified with no engine
	// name indicates "did not run" and is omitted.
	if sess.mode == RelayIn && sess.srv.spam != nil {
		authResults.Spam = &mailauth.SpamResult{
			Verdict: classification.Verdict.String(),
			Score:   classification.Score,
			Engine:  sess.srv.spamPlug,
		}
	}
	// Re-render with the spam method token included.
	authStr := ""
	if sess.mode == RelayIn {
		authStr = renderAuthResults(sess.srv.opts.AuthservID, authResults)
		authResults.Raw = authStr
	}

	// REQ-EXTIMG-02: external-image internalization. Inbound only —
	// outbound submission keeps body-fidelity to the recipient's MX.
	// On any rewrite failure we keep the original bytes (REQ-EXTIMG-61).
	//
	// Phase 2c (REQ-STORE-17/19): InternalizeReader replaces the old
	// enmime ReadEnvelope+Builder round-trip. The assembled message is
	// built once (headerPfx + body) and passed to InternalizeReader as
	// an io.ReaderAt. The streaming output is piped into Blobs().Put via
	// a TeeReader so finalBytes is captured without a second blob read.
	// This eliminates the assembleStoredBytes full copy and the enmime
	// decode+re-encode cycle for attachments (REQ-STORE-17/19).
	finalBytes := body
	if sess.mode == RelayIn && sess.srv.extImg.Mode == extimg.ModeInternalize {
		headerPfx := buildHeaderPrefix(sess.renderReceived(), authStr)
		assembled := append(headerPfx, body...) // one alloc; replaces assembleStoredBytes
		assembledRA := bytes.NewReader(assembled)
		msg2, perr2 := extimg.ParseForRewrite(assembledRA, int64(len(assembled)))
		if perr2 == nil {
			verdict := dkimVerdictFromAuth(authResults.DKIM)
			outReader, sum, ierr := extimg.InternalizeReader(
				ctx, assembledRA, int64(len(assembled)), msg2, sess.srv.extImg, verdict)
			if ierr == nil && sum.Modified {
				// Pipe the streaming rewrite into the blob store while
				// capturing the output bytes via TeeReader so finalBytes
				// is available for downstream stages without a second read.
				var rewrittenBuf bytes.Buffer
				blobRef, err := sess.srv.store.Blobs().Put(ctx, io.TeeReader(outReader, &rewrittenBuf))
				if err != nil {
					sess.log.ErrorContext(ctx, "smtp data: blob put (extimg) failed",
						slog.String("activity", observe.ActivitySystem),
						slog.String("err", err.Error()))
					sess.writeReply("451 4.3.0 temporary storage failure")
					sess.resetEnvelope()
					return
				}
				rewritten := rewrittenBuf.Bytes()
				// Re-parse from the rewritten bytes so deliverOne / Sieve
				// see the updated message structure (new blob is the source).
				if msg3, perr3 := mailparse.Parse(bytes.NewReader(rewritten), mailparse.NewParseOptions()); perr3 == nil {
					msg = msg3
				}
				finalBytes = rewritten
				sess.logExtImgOutcome(ctx, sum, ierr)
				sess.stashRetainedFailedImages(ctx, sum, verdict)
				sess.finishMessageWithBlob(ctx, finalBytes, blobRef, msg, authResults, classification, ownAddresses)
				return
			}
			sess.logExtImgOutcome(ctx, sum, ierr)
		}
	}

	// Persist the blob by streaming: write the Received +
	// Authentication-Results header prefix, then stream the spill body,
	// into Blobs().Put via an io.MultiReader. This eliminates the
	// assembleStoredBytes full second copy (REQ-STORE-18). The blob
	// hash is computed in-pass during this single streaming write.
	headerPrefix := buildHeaderPrefix(sess.renderReceived(), authStr)
	if _, err := spill.Seek(0, io.SeekStart); err != nil {
		sess.log.ErrorContext(ctx, "smtp data: spill seek for put",
			slog.String("activity", observe.ActivitySystem),
			slog.String("err", err.Error()))
		sess.writeReply("451 4.3.0 temporary storage failure")
		sess.resetEnvelope()
		return
	}
	blobReader := io.MultiReader(bytes.NewReader(headerPrefix), spill)
	blobRef, err := sess.srv.store.Blobs().Put(ctx, blobReader)
	if err != nil {
		sess.log.ErrorContext(ctx, "smtp data: blob put failed",
			slog.String("activity", observe.ActivitySystem),
			slog.String("err", err.Error()))
		sess.writeReply("451 4.3.0 temporary storage failure")
		sess.resetEnvelope()
		return
	}
	// Reconstruct finalBytes for the pipeline stages that still need
	// a []byte in Phase 1.
	finalBytes = append(headerPrefix, body...)
	sess.finishMessageWithBlob(ctx, finalBytes, blobRef, msg, authResults, classification, ownAddresses)
}

// buildHeaderPrefix assembles the Received: (and optional
// Authentication-Results:) header bytes that are prepended to the raw
// body before the blob is stored. Separated from assembleStoredBytes so
// the streaming Put path can feed it through an io.MultiReader without
// copying the body a second time.
func buildHeaderPrefix(received, authResults string) []byte {
	var b bytes.Buffer
	b.Grow(len(received) + len(authResults) + 40)
	b.WriteString(received)
	b.WriteString("\r\n")
	if authResults != "" {
		b.WriteString("Authentication-Results: ")
		b.WriteString(authResults)
		b.WriteString("\r\n")
	}
	return b.Bytes()
}

// finishMessageWithBlob runs the per-recipient delivery pipeline after
// the blob has been persisted. Split out from finishMessage so the
// extimg-rewrite path and the normal streaming path share one
// implementation.
func (sess *session) finishMessageWithBlob(
	ctx context.Context,
	finalBytes []byte,
	blobRef store.BlobRef,
	msg mailparse.Message,
	authResults mailauth.AuthResults,
	classification spam.Classification,
	ownAddresses []string,
) {

	// Deliver per recipient.
	var anyOK bool
	var messageID string
	if id := msg.Envelope.MessageID; id != "" {
		messageID = id
	}
	for _, rc := range sess.envelope.rcpts {
		if rc.mailingListBounce != nil {
			// REQ-MLIST-50..52, issue #184: this recipient matched a
			// hosted list's VERP bounce-address shape. No local mailbox
			// insert, no list expansion, no forwarding -- the accepted
			// message (expected to be a DSN) is handed to the bounce
			// processor, which verifies the token and classifies the
			// failure.
			sess.expandMailingListBounce(ctx, rc, finalBytes)
			sess.spamDelivery.AddCause(store.SpamCauseMailingList)
			anyOK = true
			continue
		}
		if rc.mailingList != nil {
			// REQ-MLIST-10..12/20..24/30..32, issue #183: this recipient
			// is a hosted mailing list's posting_address. Expansion is
			// its own path -- no local mailbox insert, no per-recipient
			// Sieve, no reaction/tagged-address handling -- since the
			// list rewrites the message per member copy and re-injects
			// each copy through the normal outbound queue (member
			// principals loop back through inbound delivery again via
			// the queue's loopback deliverer, where their own Sieve
			// applies to their own copy).
			sess.expandMailingList(ctx, rc, msg, finalBytes, authResults)
			sess.spamDelivery.AddCause(store.SpamCauseMailingList)
			anyOK = true
			continue
		}
		if rc.synthetic {
			// REQ-DIR-RCPT-07: synthetic recipient. Skip mailbox insert,
			// per-recipient Sieve, and (unless opted in) spam
			// classification. The message lands on the inbound webhook
			// path only.
			//
			// REQ-FLOW-ATTPOL-02: synthetic recipients still get the
			// post-acceptance walker so a webhook intake configured
			// for reject_at_data refuses nested attachments before
			// the dispatcher would otherwise hand them off. Synthetic
			// recipients' policy resolves through the recipient's
			// domain row (the matched webhook target's configured
			// domain); a future per-webhook-target attpol field
			// (REQ-HOOK-02 follow-up) can override per-synthetic-
			// target by writing a per-recipient row keyed on rc.addr.
			if sess.applyAttPolPostAcceptance(ctx, rc, msg, finalBytes) {
				anyOK = true
				continue
			}
			sess.auditAttPolPassed(ctx, rc, msg)
			sess.dispatchSynthetic(ctx, rc, msg, finalBytes, blobRef)
			sess.spamDelivery.AddCause(store.SpamCauseWebhook)
			anyOK = true
			continue
		}
		if rc.principalID == 0 {
			if rc.externalForward != "" {
				// re #181: local@domain resolved to an alias with an
				// external target at RCPT time. Forward through the
				// same outbound-queue substrate #63 wired for Sieve
				// redirect; no local mailbox delivery applies (there is
				// no owning principal).
				if ok := sess.queueForward(ctx, rc, rc.externalForward, finalBytes, "alias_external"); ok {
					sess.spamDelivery.Forwarded = true
					anyOK = true
				}
				continue
			}
			if rc.srsBounceTo != "" {
				// re #204: the recipient was a valid SRS return-path that
				// decoded to an original sender outside this deployment
				// (typically an RFC 3464 DSN bounce reaching us because we
				// SRS-rewrote the return-path when we forwarded the
				// original message). Relay it there via the same
				// outbound-queue substrate; queueForward leaves a null
				// MAIL FROM (this inbound message's own envelope sender,
				// which a DSN always carries as "<>") unchanged rather
				// than SRS-wrapping it again.
				if ok := sess.queueForward(ctx, rc, rc.srsBounceTo, finalBytes, "srs_bounce"); ok {
					sess.spamDelivery.Forwarded = true
					anyOK = true
				}
				continue
			}
			// Submission listener: non-local recipient is the normal
			// outbound case (Wave 3.1.6). Authenticated MUA-clients
			// hand off to the outbound queue here; the queue worker
			// dials the smart-host / MX. Inbound listener: non-local
			// recipient should have been refused at RCPT TO time, so
			// reaching this branch is a defensive log + continue.
			switch sess.mode {
			case SubmissionSTARTTLS, SubmissionImplicitTLS:
				if ok := sess.queueOutboundFromSubmission(ctx, rc, msg, finalBytes); ok {
					sess.spamDelivery.Forwarded = true
					anyOK = true
				}
			default:
				sess.log.WarnContext(ctx, "phase1_rcpt_leak: non-local recipient on inbound listener slipped past RCPT TO",
					slog.String("activity", observe.ActivityInternal),
					slog.String("recipient", rc.addr),
					slog.String("mode", sess.mode.String()))
				_ = sess.srv.store.Meta().AppendAuditLog(ctx, store.AuditLogEntry{
					At:         sess.srv.clk.Now(),
					ActorKind:  store.ActorSystem,
					ActorID:    "smtp",
					Action:     "smtp.phase1_rcpt_leak",
					Subject:    "recipient:" + rc.addr,
					RemoteAddr: sess.remoteIP,
					Outcome:    store.OutcomeFailure,
					Message:    "non-local recipient on inbound listener slipped past RCPT TO",
					Metadata: map[string]string{
						"session_id": sess.sessID,
						"mode":       sess.mode.String(),
					},
				})
			}
			continue
		}
		// REQ-FLOW-ATTPOL-02: post-acceptance MIME walker. If the
		// recipient's policy is reject_at_data and the deep walker
		// catches an attachment that the header-only check missed
		// (e.g. nested under multipart/alternative), enqueue a
		// bounce DSN to the original sender and skip delivery for
		// this recipient. The message-wide DATA accept stands.
		if sess.applyAttPolPostAcceptance(ctx, rc, msg, finalBytes) {
			anyOK = true
			continue
		}
		// A submission-listener client sending to its own principal
		// delivers locally right here; that mail arrives read.
		if (sess.mode == SubmissionSTARTTLS || sess.mode == SubmissionImplicitTLS) &&
			sess.authenticated && rc.principalID != 0 && rc.principalID == sess.authPrincipal {
			rc.sentBySelf = true
		}
		ok, derr := sess.deliverOne(ctx, rc, finalBytes, blobRef, msg, authResults, classification, ownAddresses)
		if derr != nil {
			sess.log.ErrorContext(ctx, "smtp delivery failed",
				slog.String("activity", observe.ActivitySystem),
				slog.String("recipient", rc.addr),
				slog.String("err", derr.Error()))
		}
		if ok {
			// Audit "passed" outcome for recipients with
			// reject_at_data set whose message survived both the
			// header-only check and the deep walker.
			sess.auditAttPolPassed(ctx, rc, msg)
			anyOK = true
		}
	}
	// Record the accept in the system events ring-buffer (REQ-ADM-304).
	// Derive domain from the first local recipient for REQ-ADM-307 scoping.
	var acceptDomain string
	rcptAddrs := make([]string, 0, len(sess.envelope.rcpts))
	for _, rc := range sess.envelope.rcpts {
		rcptAddrs = append(rcptAddrs, rc.addr)
		if acceptDomain == "" && rc.domain != "" {
			acceptDomain = rc.domain
		}
	}
	auditTimer := observe.StartStoreOp("append_audit")
	_ = sess.srv.store.Meta().AppendSystemEvent(ctx, store.SystemEvent{
		At:         sess.srv.clk.Now(),
		ActorID:    "smtp",
		Action:     "smtp.accept",
		Subject:    "message:" + blobRef.Hash,
		RemoteAddr: sess.remoteIP,
		Outcome:    store.OutcomeSuccess,
		Message:    fmt.Sprintf("session=%s recipients=%d size=%d", sess.sessID, len(sess.envelope.rcpts), len(finalBytes)),
		Domain:     acceptDomain,
		Metadata: map[string]string{
			"hostname":  sess.srv.opts.Hostname,
			"authserv":  sess.srv.opts.AuthservID,
			"mode":      sess.mode.String(),
			"auth":      boolStr(sess.authenticated),
			"spam":      classification.Verdict.String(),
			"mail_from": sess.envelope.mailFrom,
			// re #143 (maintainer finding #3): the envelope recipients,
			// so message research can render sender and recipients on
			// the smtp.accept entry instead of just the blob reference.
			"rcpt_to": strings.Join(rcptAddrs, ","),
		},
	})
	auditTimer.Done()
	if !anyOK {
		// Every recipient failed. Emit a transient error so the remote
		// can retry; this is rare in practice (store crash) but keeps
		// the contract "no silent drops".
		sess.writeReply("451 4.3.0 delivery failed for every recipient")
		sess.resetEnvelope()
		return
	}
	reply := "250 2.6.0 message accepted"
	if messageID != "" {
		reply = fmt.Sprintf("250 2.6.0 %s accepted", messageID)
	}
	observe.SMTPMessagesAcceptedTotal.WithLabelValues(sess.mode.String()).Inc()
	// Per REQ-OPS-86d: DATA accepted on submission → user/info;
	// relay/inbound → system/info.
	dataActivity := observe.ActivitySystem
	if sess.mode == SubmissionSTARTTLS || sess.mode == SubmissionImplicitTLS {
		dataActivity = observe.ActivityUser
	}
	sess.log.InfoContext(ctx, "smtp data accepted",
		slog.String("activity", dataActivity),
		slog.String("message_id", messageID),
		slog.Int("size_bytes", len(finalBytes)),
		slog.Int("recipients", len(sess.envelope.rcpts)),
		slog.Uint64("principal_id", uint64(sess.authPrincipal)))
	sess.writeReply(reply)
	sess.recordSpamOutcome(ctx, msg, classification)
	sess.resetEnvelope()
}

// recordSpamOutcome writes the spam-log record of the classified message
// of the current transaction (REQ-FILT-150). The reply is flushed first,
// so the write adds nothing to the time the sender waits for it. The spill
// file is removed before the flush: once the sender has the reply, nothing
// of the message is left in the temp directory. Nothing is recorded when
// no classifier call was made.
func (sess *session) recordSpamOutcome(ctx context.Context, msg mailparse.Message, classification spam.Classification) {
	if !sess.spamAttempted {
		return
	}
	sess.releaseSpill()
	if sess.writer != nil {
		// A flush failure surfaces on the session's next flush.
		_ = sess.writer.Flush()
	}
	source := "smtp"
	if sess.mode == SubmissionSTARTTLS || sess.mode == SubmissionImplicitTLS {
		source = "submission"
	}
	rcpts := make([]string, len(sess.envelope.rcpts))
	for i, rc := range sess.envelope.rcpts {
		rcpts[i] = rc.addr
	}
	if classification.DeliveryOverride == "" {
		classification.DeliveryOverride = sess.spamOverride
	}
	spamlog.Record(ctx, sess.srv.store.Meta(), sess.log, sess.srv.clk.Now(), spamlog.Message{
		Source:     source,
		Class:      classification,
		Delivery:   sess.spamDelivery,
		Parsed:     msg,
		MailFrom:   sess.envelope.mailFrom,
		Recipients: rcpts,
	})
}

// deliverOne handles the per-recipient filter + persist path.
// Returns (ok, err) — ok indicates the recipient's message reached a
// mailbox or was intentionally discarded / redirected. err carries a
// non-fatal diagnostic for the log.
func (sess *session) deliverOne(
	ctx context.Context,
	rc rcptEntry,
	finalBytes []byte,
	blobRef store.BlobRef,
	msg mailparse.Message,
	authResults mailauth.AuthResults,
	classification spam.Classification,
	ownAddresses []string,
) (bool, error) {
	// REQ-TAG-20 step 2: evaluate the tagged-address filter BEFORE
	// Sieve. The effect (extra mailbox, suppress-implicit-keep,
	// mark-seen) is folded into the Sieve outcome below so a later
	// Sieve action (fileinto, discard, setflag) can still augment or
	// override the filing decision per REQ-TAG-22.
	tagEffect, tagHit := sess.resolveTaggedAddress(ctx, rc)

	// Run sieve.
	outcome, serr := sess.runSieve(ctx, rc, msg, authResults, classification)
	if serr != nil {
		// Per REQ-FLOW-22: fatal sieve error on a user script MUST NOT
		// lose the message; fall back to keep-to-Inbox.
		sess.log.WarnContext(ctx, "sieve evaluation failed; falling back to INBOX",
			slog.String("activity", observe.ActivitySystem),
			slog.String("recipient", rc.addr),
			slog.String("err", serr.Error()))
		outcome = sieve.Outcome{ImplicitKeep: true}
	}
	// REQ-TAG-30 / REQ-TAG-31: the tag filter's "suppress implicit
	// keep" is applied to the Sieve outcome before target resolution.
	// resolveSieveTargets then honours ActionFileInto et al on top, so
	// a Sieve `fileinto "Inbox"` still puts the message in Inbox per
	// REQ-TAG-31 last sentence.
	if tagHit {
		outcome = tagEffect.applyTaggedFilterPreSieve(outcome)
	}
	// REQ-FILT-02a / REQ-FLT-16 (issue #382): attribute a spam/suspect
	// verdict to the never-spam managed rule responsible, when one
	// matches, for the transparency record (REQ-FILT-66) below. This is
	// independent of the routing decision made by resolveSieveTargets
	// just below: that decision already reflects the rule's compiled
	// Sieve guard (compile_managed.go's neverSpamGuardBlock, an explicit
	// `keep` on ${spam.verdict}) via outcome.ImplicitKeep/Actions. The
	// lookup here only names the rule for display; it never changes
	// where the message lands.
	if rc.principalID != 0 && (classification.Verdict == spam.Spam || classification.Verdict == spam.Suspect) {
		if rules, rerr := sess.srv.store.Meta().ListManagedRules(ctx, rc.principalID, store.ManagedRuleFilter{}); rerr == nil {
			if label, merr := sieve.NeverSpamOverrideLabel(rules, msg); merr == nil && label != "" {
				classification.DeliveryOverride = label
				sess.spamOverride = label
			}
		}
	}

	// Decide target mailboxes and redirect addresses. REQ-FILT-02: the
	// classifier's verdict picks the default target when Sieve produced
	// no explicit keep/fileinto (ImplicitKeep); implicitKeywords carries
	// the "$Junk" keyword for a suspect verdict staying in INBOX.
	targets, redirectAddrs, discarded, rejected, rejectReason, implicitKeywords := resolveSieveTargets(outcome, classification.Verdict)

	// REQ-TAG-22: a Sieve `discard` still wins. If Sieve discards AND
	// produced no fileinto, the tag-filter's filing is dropped along
	// with the message. Otherwise the tag-filter's label is added to
	// the targets the sieve outcome contributed.
	if tagHit && !(discarded && len(targets) == 0) {
		if !contains(targets, tagEffect.labelName) {
			targets = append(targets, tagEffect.labelName)
		}
	}

	if rejected {
		// RFC 5429 reject: in a relay-in context, emit the message to
		// the operator log only. We do NOT bounce here because Phase 2
		// owns outbound; we instead treat the message as accepted-
		// then-dropped per REQ-FLOW-22 relaxation.
		sess.log.InfoContext(ctx, "sieve reject",
			slog.String("activity", observe.ActivitySystem),
			slog.String("recipient", rc.addr),
			slog.String("reason", rejectReason))
		return true, nil
	}

	// Queue Sieve redirect actions (RFC 5228 §4.2, re #63). Redirect is
	// independent of local delivery; :copy allows both in parallel. Each
	// queueSieveRedirect call returns true when the submission was
	// accepted, false when suppressed (loop guard, no queue, queue error).
	var anyRedirectQueued bool
	for _, addr := range redirectAddrs {
		if sess.queueSieveRedirect(ctx, rc, addr, finalBytes) {
			anyRedirectQueued = true
		}
	}

	if anyRedirectQueued {
		sess.spamDelivery.Forwarded = true
	}

	if discarded && len(targets) == 0 {
		// Discard with no fileinto; redirects already queued above.
		return true, nil
	}
	if len(targets) == 0 {
		if anyRedirectQueued {
			// redirect without :copy consumed the message per RFC 5228
			// §2.10.1 — no local delivery. Redirects already queued.
			return true, nil
		}
		// No redirect was queued (loop guard, no queue wired, or queue
		// error). Fall back to implicit keep so the message is not lost.
		targets = []string{"INBOX"}
	}

	// REQ-PROTO-60..68, REQ-STORE-17/19: apply Sieve editheader (RFC 5293)
	// and mime (RFC 5703 replace / enclose) body mutations before persistence.
	// HasMutations gates the rewrite so a recipient whose Sieve script has no
	// editheader/mime actions skips the per-recipient re-blob and re-parse
	// entirely.
	//
	// The mutation is streaming: ApplyMutations reads from the stored blob
	// (via BlobReader) and writes to a pipe that feeds Blobs().Put directly,
	// so the message body is never held in RAM (REQ-STORE-17/19). For
	// header-only edits (the common editheader case) only the bounded header
	// block is materialised; the body is streamed verbatim from the blob.
	if sieve.HasMutations(outcome) {
		blobSrc, blobOpenErr := sess.srv.store.Blobs().Get(ctx, blobRef.Hash)
		if blobOpenErr != nil {
			sess.log.WarnContext(ctx, "sieve mutation: open blob failed; storing pre-mutation bytes",
				slog.String("activity", observe.ActivitySystem),
				slog.String("recipient", rc.addr),
				slog.String("err", blobOpenErr.Error()))
		} else {
			pr, pw := io.Pipe()
			mutErrCh := make(chan error, 1)
			go func() {
				changed, merr := sieve.ApplyMutations(blobSrc, blobRef.Size, outcome, pw)
				blobSrc.Close()
				if merr != nil {
					pw.CloseWithError(merr)
				} else if !changed {
					// HasMutations was true but ApplyMutations said no change:
					// should not happen, but close cleanly to avoid blocking Put.
					pw.Close()
				} else {
					pw.Close()
				}
				mutErrCh <- merr
			}()

			newRef, blobErr := sess.srv.store.Blobs().Put(ctx, pr)
			pr.Close() // unblocks goroutine if Put returned early
			mutationErr := <-mutErrCh
			if mutationErr != nil {
				sess.log.WarnContext(ctx, "sieve mutation: apply failed; storing pre-mutation bytes",
					slog.String("activity", observe.ActivitySystem),
					slog.String("recipient", rc.addr),
					slog.String("err", mutationErr.Error()))
			} else if blobErr != nil {
				sess.log.WarnContext(ctx, "sieve mutation: re-blob failed; storing pre-mutation bytes",
					slog.String("activity", observe.ActivitySystem),
					slog.String("recipient", rc.addr),
					slog.String("err", blobErr.Error()))
			} else {
				newBlobReader, rerr := sess.srv.store.Blobs().Get(ctx, newRef.Hash)
				if rerr != nil {
					sess.log.WarnContext(ctx, "sieve mutation: open mutated blob failed; storing pre-mutation bytes",
						slog.String("activity", observe.ActivitySystem),
						slog.String("recipient", rc.addr),
						slog.String("err", rerr.Error()))
				} else {
					newMsg, perr := mailparse.Parse(newBlobReader, mailparse.NewParseOptions())
					newBlobReader.Close()
					if perr != nil {
						sess.log.WarnContext(ctx, "sieve mutation: re-parse failed; storing pre-mutation bytes",
							slog.String("activity", observe.ActivitySystem),
							slog.String("recipient", rc.addr),
							slog.String("err", perr.Error()))
					} else {
						blobRef = newRef
						msg = newMsg
					}
				}
			}
		}
	}

	// REQ-FLOW-104..107: try to consume the message as an inbound
	// reaction email.  Runs AFTER spam classification (already in
	// classification) and AFTER sieve (so the junk target is already
	// resolved before this check).  REQ-FLOW-108: spam falls through.
	// The check only runs for local principals (principalID != 0).
	if rc.principalID != 0 {
		if sess.tryConsumeReaction(ctx, rc.principalID, msg, classification) {
			sess.spamDelivery.Delivered = true
			return true, nil
		}
	}

	// Resolve every target mailbox and insert ONE message row whose
	// membership set is the union of the resolved targets (re #363): a
	// managed rule's "apply-label" + "skip-inbox" (or any Sieve script
	// naming several fileinto folders) must produce one message that is
	// a member of every target mailbox, never one message copy per
	// mailbox. docs/design/web/requirements/03-labels.md: "a message is
	// never stored twice".
	messageMailboxes := make([]store.MessageMailbox, 0, len(targets))
	// re #143: record the delivery disposition once, at ingest, from
	// whichever target mailbox carries the Junk attribute -- never
	// recomputed later from live mailbox membership (a subsequent
	// move/refile must not rewrite what message research reports for
	// this delivery).
	disposition := store.DeliveryDispositionInbox
	for _, mbName := range targets {
		mb, err := sess.ensureMailbox(ctx, rc.principalID, mbName)
		if err != nil {
			return false, fmt.Errorf("ensure mailbox %q: %w", mbName, err)
		}
		if mb.Attributes&store.MailboxAttrJunk != 0 {
			disposition = store.DeliveryDispositionJunk
		}
		// Propagate sieve-added flags onto system flags where possible.
		msgFlags := sieveFlagsFromOutcome(outcome)
		// REQ-TAG-30 label_archive_read: OR Seen onto every mailbox
		// membership row. Idempotent with a Sieve setflag "\Seen".
		if tagHit {
			msgFlags |= tagEffect.extraSeenFlag()
		}
		// Mail the principal sent to itself arrives read.
		if rc.sentBySelf {
			msgFlags |= store.MessageFlagSeen
		}
		// REQ-FILT-200: only categorise messages destined for the inbox,
		// after Sieve fileinto. classification.Category is already the
		// fully-resolved value from the single classify() call above --
		// dropped for a spam verdict (ADR-0004), the classifier's
		// category when it gave one, the structural fallback otherwise
		// (ADR-0002) -- so applying it here is a plain keyword add, not
		// a second classifier call. Categorisation NEVER blocks delivery
		// (REQ-FILT-230): a nil/errored classify() already collapsed to
		// Category == "".
		var msgKeywords []string
		if strings.EqualFold(mb.Name, "INBOX") {
			// REQ-FILT-02: the "$Junk" keyword the classifier's suspect
			// verdict earned when it picked the default INBOX target
			// (resolveSieveTargets). Applied only to the INBOX target;
			// an explicit Sieve fileinto elsewhere never carries it.
			msgKeywords = append(msgKeywords, implicitKeywords...)
			if classification.Category != "" {
				msgKeywords = append(msgKeywords, "$category-"+classification.Category)
			}
		}
		messageMailboxes = append(messageMailboxes, store.MessageMailbox{
			MailboxID: mb.ID,
			Flags:     msgFlags,
			Keywords:  msgKeywords,
			// REQ-FLOW-33: record the envelope RCPT TO that produced
			// this delivery, in the canonical lower-cased form
			// (matching directory.canonicalizeEmail). Render-time
			// consumers (REQ-FLOW-34) read this to inject the
			// X-Herold-Recipient header.
			ReceivedTo: strings.ToLower(rc.addr),
		})
	}

	// Dedup against a live message the principal already holds under
	// this delivery's Message-ID (re #496): the IMAP/JMAP importers
	// already fold a re-delivered Message-ID onto the existing row
	// (REQ-IMAP-IMP-30) instead of inserting a second one; SMTP delivery
	// inserted unconditionally, so a message the mirror had already
	// imported became a second live row in the same thread the moment
	// the same mail also arrived by SMTP. handled==true means the
	// delivery was folded onto the existing row and this recipient is
	// done; handled==false falls through to the normal insert below (no
	// Message-ID and no matching blob hash either, matching the
	// import's own no-Message-ID fallback miss).
	if rc.principalID != 0 {
		if handled, derr := sess.dedupOntoExistingMessage(ctx, rc, msg, blobRef, messageMailboxes, classification); derr != nil {
			return false, derr
		} else if handled {
			sess.markFiled(disposition)
			return true, nil
		}
	}

	storeMsg := store.Message{
		PrincipalID:  rc.principalID,
		Size:         blobRef.Size,
		Blob:         blobRef,
		ReceivedAt:   sess.srv.clk.Now(),
		InternalDate: sess.srv.clk.Now(),
		Envelope:     envelopeFromParsed(msg),
		// issue #162: every recipient of this delivery shares the
		// same blob content, so the same retained failed-image
		// state (computed once in finishMessage) applies to each
		// recipient's message row.
		FailedImageCount:          sess.envelope.failedImageCount,
		FailedImageState:          sess.envelope.failedImageState,
		RetryableFailedImageCount: sess.envelope.retryableFailedImageCount,
		FailedImageReason:         sess.envelope.failedImageReason,
		DeliveryDisposition:       disposition,
		// re #143 (maintainer finding #2): live SMTP DATA and the
		// IngestBytes ingest paths (SES inbound, loopback) share
		// this deliverOne call. sess.ingestSourceRef is empty for a
		// live connection and carries the IngestRequest source
		// label for the ingest paths.
		IngestSource:    store.IngestSourceSMTP,
		IngestSourceRef: sess.ingestSourceRef,
	}
	insertTimer := observe.StartStoreOp("insert_message")
	insertedUID, _, ierr := sess.srv.store.Meta().InsertMessage(ctx, storeMsg, messageMailboxes)
	insertTimer.Done()
	if ierr != nil {
		if errors.Is(ierr, store.ErrQuotaExceeded) {
			sess.log.InfoContext(ctx, "delivery over quota",
				slog.String("activity", observe.ActivitySystem),
				slog.String("recipient", rc.addr))
			// REQ-FLOW-11 default behaviour: defer (4.2.2). We
			// already emitted 354; re-emit 452 for the whole
			// message (simpler: return failure).
			return false, ierr
		}
		return false, ierr
	}
	sess.markFiled(disposition)
	// Persist the LLM classification record for transparency (REQ-FILT-66 /
	// REQ-FILT-216 / G14). Only when at least one LLM was invoked, OR
	// (re #326) the invocation was attempted and failed:
	// classification.Reason is non-empty exactly in that case --
	// classifyMessage leaves it empty for the "no plugin configured"
	// no-attempt case, so that (silent, expected) outcome does not
	// grow the table for every message on an install that has no
	// spam plugin at all. The record is fire-and-forget: a failure
	// here is logged but never blocks delivery (REQ-FILT-230 /
	// REQ-FILT-40).
	if rc.principalID != 0 && (classification.Verdict != spam.Unclassified || classification.Category != "" || classification.Reason != "") {
		// re #394: resolve the just-inserted row's store id from
		// (mailbox, UID) -- a unique key -- rather than the
		// Message-ID header, which InsertMessage returns no message
		// id for and which a message may lack or share with another
		// message.
		storeMessageID, midErr := sess.srv.store.Meta().GetMessageIDByMailboxUID(ctx, messageMailboxes[0].MailboxID, insertedUID)
		if midErr != nil {
			sess.log.WarnContext(ctx, "llm-transparency: resolve message id for record",
				slog.String("activity", observe.ActivityInternal),
				slog.String("msg_id_header", storeMsg.Envelope.MessageID),
				slog.String("err", midErr.Error()))
		} else {
			sess.persistLLMRecord(ctx, rc.principalID, storeMessageID, msg, authResults, classification, ownAddresses)
		}
	}

	// Seed-on-receive (REQ-MAIL-11h): record the From address in the
	// principal's SeenAddress history when the sender is not spam,
	// not a mailing list, not an identity or contact of the principal,
	// and the principal has seen_addresses_enabled = true.
	// Synchronous, on the session ctx -- the prior `go ... context.
	// Background()` variant outlived the session, kept SQLite handles
	// open into t.TempDir cleanup, and panicked the test logger when
	// it tried to warn on a closing store (issue #10). The lookup is
	// 3-4 fast SQLite queries and the function returns early when
	// the principal has the feature off, so the per-DATA cost is
	// invisible in practice.
	if rc.principalID != 0 && classification.Verdict != spam.Spam {
		seedFromAddress(ctx, sess.srv.store, sess.srv.log,
			rc.principalID, sess.envelope.mailFrom, msg)
	}
	return true, nil
}

// markFiled notes for the spam log that a copy was stored with disposition.
func (sess *session) markFiled(disposition store.MessageDeliveryDisposition) {
	if disposition == store.DeliveryDispositionJunk {
		sess.spamDelivery.Junk = true
	} else {
		sess.spamDelivery.AddCause(store.SpamCauseFilter)
	}
}

// dedupOntoExistingMessage looks up whether rc.principalID already holds a
// live message for this delivery and, on a hit, folds the delivery onto
// that row: every target mailbox in targets becomes a membership on the
// existing message (idempotent -- a mailbox the existing row already
// belongs to is left alone), each membership's flags and keywords are OR'd
// in (never cleared, so an already-seen or already-labelled copy never
// regresses, and the existing row's thread is untouched since no new row
// is ever created), and the redelivery is recorded in the message-research
// transparency trail (system_events, REQ-ADM-304) even though no new
// messages row is created -- mirroring how the IMAP importer records a
// dedup hit's per-account state despite not inserting one either.
//
// The lookup mirrors imapimport/sync.go's ingestMessage exactly
// (REQ-IMAP-IMP-30): primary dedup by normalised Message-ID, unconditional
// on a hit -- a sender reusing a Message-ID for an unrelated message is
// the same rare collision the import already accepts, so this does not
// guard the hit with a blob-hash comparison (an exact-byte match would
// almost never fire for a real mirror-vs-SMTP pair in any case: SMTP
// delivery always stamps its own Received:/Authentication-Results: prefix
// onto the blob it stores, buildHeaderPrefix, while an IMAP mirror stores
// the upstream's own raw bytes untouched). Only when the message carries
// no Message-ID header at all does this fall back to the blob-hash dedup
// (GetMessageByBlobHash), exactly as the import's own no-Message-ID
// fallback does -- without it a no-Message-ID message redelivered with
// byte-identical content would insert a fresh row every time.
//
// Returns handled=false (the caller performs its normal InsertMessage)
// when neither lookup finds a live row.
func (sess *session) dedupOntoExistingMessage(
	ctx context.Context,
	rc rcptEntry,
	msg mailparse.Message,
	blobRef store.BlobRef,
	targets []store.MessageMailbox,
	classification spam.Classification,
) (handled bool, err error) {
	var existing store.Message
	var lookupErr error
	rawMsgID := msg.Envelope.MessageID
	if rawMsgID != "" {
		normID := mailparse.NormalizeMessageID(rawMsgID)
		existing, lookupErr = sess.srv.store.Meta().GetMessageByMessageIDHeader(ctx, rc.principalID, normID)
	} else {
		existing, lookupErr = sess.srv.store.Meta().GetMessageByBlobHash(ctx, rc.principalID, blobRef.Hash)
	}
	if lookupErr != nil {
		if errors.Is(lookupErr, store.ErrNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("dedup: lookup existing message: %w", lookupErr)
	}

	already := make(map[store.MailboxID]bool, len(existing.Mailboxes))
	for _, mm := range existing.Mailboxes {
		already[mm.MailboxID] = true
	}
	for _, t := range targets {
		if !already[t.MailboxID] {
			if _, _, addErr := sess.srv.store.Meta().AddMessageToMailbox(ctx, existing.ID, t.MailboxID); addErr != nil {
				if !errors.Is(addErr, store.ErrConflict) {
					return false, fmt.Errorf("dedup: AddMessageToMailbox: %w", addErr)
				}
				// ErrConflict: another delivery already added it.
			}
		}
		if t.Flags != 0 || len(t.Keywords) > 0 {
			if _, uerr := sess.srv.store.Meta().UpdateMessageFlags(ctx, existing.ID, t.MailboxID, t.Flags, 0, t.Keywords, nil, 0); uerr != nil {
				sess.log.WarnContext(ctx, "smtp dedup: apply flags/keywords to existing row failed",
					slog.String("activity", observe.ActivitySystem),
					slog.String("recipient", rc.addr),
					slog.Uint64("message_id", uint64(existing.ID)),
					slog.String("err", uerr.Error()))
			}
		}
	}

	// Best-effort: never fail the delivery over the transparency record.
	_ = sess.srv.store.Meta().AppendSystemEvent(ctx, store.SystemEvent{
		At:      sess.srv.clk.Now(),
		ActorID: "smtp",
		Action:  "smtp.deliver.dedup",
		Subject: fmt.Sprintf("message:%d", existing.ID),
		Outcome: store.OutcomeSuccess,
		Message: fmt.Sprintf("recipient=%s existing_ingest=%s existing_ingest_ref=%s", rc.addr, existing.IngestSource, existing.IngestSourceRef),
		Domain:  rc.domain,
		Metadata: map[string]string{
			"spam": classification.Verdict.String(),
		},
	})
	return true, nil
}

// persistLLMRecord stores the LLM classification transparency record for a
// newly-delivered message. It is fire-and-forget: any error is logged at
// warn level but never propagated to the delivery caller.
//
// Wave 4.3 (issue #304): the spam and category sub-records both come from
// the single classification result -- there is no second LLM call to
// carry a distinct "category prompt" or "category model" any more. The
// user-visible category prompt is still read back from
// GetCategorisationConfig for the transparency surface (REQ-FILT-216);
// that is a store read, not a classifier call.
// storeMessageID is the store-assigned id of the row deliverOne just
// inserted, resolved via (mailbox, UID) rather than a Message-ID header
// (issue #394): a message may lack a Message-ID header entirely, or share
// one with another message, and the header lookup this used to do would
// silently drop or misattach the record in either case.
func (sess *session) persistLLMRecord(
	ctx context.Context,
	principalID store.PrincipalID,
	storeMessageID store.MessageID,
	msg mailparse.Message,
	authResults mailauth.AuthResults,
	classification spam.Classification,
	ownAddresses []string,
) {
	rec := store.LLMClassificationRecord{
		MessageID:   storeMessageID,
		PrincipalID: principalID,
	}
	// Spam sub-record. classification.Reason is non-empty for an
	// Unclassified outcome exactly when a classifier invocation was
	// attempted and failed (timeout/plugin-error/unparseable-output, re
	// #326); the caller's gate (deliverOne) already excludes the
	// "no plugin configured, no attempt made" case from reaching here.
	if classification.Verdict != spam.Unclassified || classification.Reason != "" {
		v := classification.Verdict.String()
		rec.SpamVerdict = &v
		// SpamConfidence is left nil for an Unclassified outcome (re
		// #326): the classifier never produced a score, so -1 (the
		// in-memory Classification.Score sentinel for "no score") is
		// not a confidence value worth persisting or rendering.
		if classification.Verdict != spam.Unclassified {
			score := classification.Score
			rec.SpamConfidence = &score
		}
		if classification.Reason != "" {
			reason := classification.Reason
			rec.SpamReason = &reason
		}
		// SpamModel records the configured classifier plugin's name (re
		// #396): sess.srv.spamPlug is only non-empty when this block was
		// reached via an actual attempted call (deliverOne gates on it,
		// classifyMessage only sets Attempted when spamPlug != ""), so it
		// is always the plugin that produced this verdict. The
		// RawResponse check is kept as a defensive override for a future
		// plugin contract that reports its own model name on the wire --
		// no shipped plugin does today, which is exactly why this field
		// was NULL on every live-delivery row before this fix (the
		// reclassify path, internal/admin/spam_reclassify.go's
		// recordReclassifyVerdict, already records pluginName this way).
		if sess.srv.spamPlug != "" {
			engine := sess.srv.spamPlug
			rec.SpamModel = &engine
		}
		if raw := classification.RawResponse; raw != nil {
			if mdl, ok := raw["model"].(string); ok && mdl != "" {
				rec.SpamModel = &mdl
			}
		}
		rec.SpamSignals = spam.OptStringSlice(classification.SpamSignals)
		rec.HamSignals = spam.OptStringSlice(classification.HamSignals)
		inconsistent := classification.Inconsistent
		rec.SpamInconsistent = &inconsistent
		// SpamModelVerdict (re #396, second round) preserves the plugin's
		// own verdict when Classify server-resolved a Ham verdict to
		// Spam/Suspect on a decisive spam signal; nil (untouched) when no
		// resolution happened.
		if classification.ModelVerdict != spam.Unclassified {
			mv := classification.ModelVerdict.String()
			rec.SpamModelVerdict = &mv
			// SpamDecisiveSignalMatch (re #489) names the canonical
			// decisive-signal rule matched after synonym normalization,
			// for the transparency record.
			if classification.DecisiveSignalMatch != "" {
				dm := classification.DecisiveSignalMatch
				rec.SpamDecisiveSignalMatch = &dm
			}
		}
		// Build the user-visible prompt-as-applied from the spam.Request.
		// The spam.Request is the structured context sent to the plugin —
		// this is the content visible to users. The plugin's system prompt
		// is not in herold's scope; SpamPolicy.SystemPromptOverride is
		// the per-account user-editable text returned by LLMTransparency/get.
		req := spam.BuildRequest(msg, &authResults)
		req.OwnAddresses = ownAddresses
		req.RecipientNotOwn = spam.RecipientNotOwn(msg, ownAddresses)
		req.OwnAddressesComplete = true // re #396, third round: see the Classify call site above.
		if b, jerr := req.Canonical(); jerr == nil {
			s := string(b)
			rec.SpamPromptApplied = &s
		}
		t := sess.srv.clk.Now()
		rec.SpamClassifiedAt = &t
		// REQ-FILT-02a / REQ-FLT-16 (issue #382): the never-spam managed
		// rule that kept this verdict out of Junk, when one matched
		// (computed in deliverOne, above).
		if classification.DeliveryOverride != "" {
			ov := classification.DeliveryOverride
			rec.SpamDeliveryOverride = &ov
		}
	}
	// Categorisation sub-record -- from the same classify() call above,
	// not a second one (Wave 4.3).
	if classification.Category != "" {
		cat := classification.Category
		rec.CategoryAssigned = &cat
		if raw := classification.RawResponse; raw != nil {
			if mdl, ok := raw["model"].(string); ok && mdl != "" {
				rec.CategoryModel = &mdl
			}
		}
		if cfg, cerr := sess.srv.store.Meta().GetCategorisationConfig(ctx, principalID); cerr == nil {
			p := cfg.Prompt
			rec.CategoryPromptApplied = &p
		}
		t := sess.srv.clk.Now()
		rec.CategoryClassifiedAt = &t
	}
	if err := sess.srv.store.Meta().SetLLMClassification(ctx, rec); err != nil {
		sess.log.WarnContext(ctx, "llm-transparency: persist classification record",
			slog.String("activity", observe.ActivityInternal),
			slog.Uint64("message_id", uint64(storeMessageID)),
			slog.String("err", err.Error()))
	}
}

// runMailAuth evaluates DKIM/SPF/DMARC/ARC on inbound (relay-in) mail
// and returns both the typed results and the rendered
// Authentication-Results header value (without the header name +
// colon). Submissions skip verification (authenticated + outbound).
//
// spill is the seekable spill file positioned at any offset; runMailAuth
// seeks it to the beginning before each verifier call so each verifier
// gets a fresh full-message stream. The body is never loaded into RAM:
// DKIM and ARC both stream the body through their hash computation,
// and DMARC + SPF need only the header block and the envelope respectively.
func (sess *session) runMailAuth(ctx context.Context, spill *os.File) (mailauth.AuthResults, string) {
	if sess.mode != RelayIn {
		return mailauth.AuthResults{}, ""
	}
	var res mailauth.AuthResults

	// DKIM: stream the full message through go-msgauth's verifier.
	// maildkim.Verify buffers only the header block internally.
	if sess.srv.dkim != nil {
		if _, err := spill.Seek(0, io.SeekStart); err != nil {
			sess.log.WarnContext(ctx, "dkim verify: spill seek",
				slog.String("activity", observe.ActivitySystem),
				slog.String("err", err.Error()))
		} else if dkimRes, err := sess.srv.dkim.Verify(ctx, spill); err == nil {
			res.DKIM = dkimRes
		} else {
			sess.log.WarnContext(ctx, "dkim verify error",
				slog.String("activity", observe.ActivitySystem),
				slog.String("err", err.Error()))
		}
	}

	// SPF: envelope-only check; no message body needed.
	if sess.srv.spf != nil {
		if spfRes, err := sess.srv.spf.Check(ctx, sess.envelope.mailFrom, sess.helo, sess.remoteIP); err == nil {
			res.SPF = spfRes
		} else {
			sess.log.WarnContext(ctx, "spf check error",
				slog.String("activity", observe.ActivitySystem),
				slog.String("err", err.Error()))
		}
	}

	// DMARC: needs only the From: header from the message.
	// Seek once and read only the bounded header block via maildkim's
	// ExtractHeaderBlock; the body is not consumed.
	if sess.srv.dmarc != nil {
		headerFrom := ""
		if _, err := spill.Seek(0, io.SeekStart); err != nil {
			sess.log.WarnContext(ctx, "dmarc: spill seek",
				slog.String("activity", observe.ActivitySystem),
				slog.String("err", err.Error()))
		} else {
			headerFrom = extractHeaderFromReader(spill)
		}
		if dres, err := sess.srv.dmarc.Evaluate(ctx, headerFrom, res.SPF, res.DKIM); err == nil {
			res.DMARC = dres
		} else {
			sess.log.WarnContext(ctx, "dmarc evaluate error",
				slog.String("activity", observe.ActivitySystem),
				slog.String("err", err.Error()))
		}
	}

	// ARC: stream the full message; mailarc.Verify buffers only headers.
	if sess.srv.arc != nil {
		if _, err := spill.Seek(0, io.SeekStart); err != nil {
			sess.log.WarnContext(ctx, "arc verify: spill seek",
				slog.String("activity", observe.ActivitySystem),
				slog.String("err", err.Error()))
		} else if arcRes, err := sess.srv.arc.Verify(ctx, spill); err == nil {
			res.ARC = arcRes
		} else {
			sess.log.WarnContext(ctx, "arc verify error",
				slog.String("activity", observe.ActivitySystem),
				slog.String("err", err.Error()))
		}
	}

	ar := renderAuthResults(sess.srv.opts.AuthservID, res)
	res.Raw = ar
	return res, ar
}

// assembleStoredBytes builds the final message bytes we persist. For
// relay-in we prepend Received + Authentication-Results. For submission
// we prepend Received only; Authentication-Results is meaningless
// there because the message has not been externally authenticated.
func (sess *session) assembleStoredBytes(body []byte, authResults string) []byte {
	var b bytes.Buffer
	b.Grow(len(body) + 512)
	b.WriteString(sess.renderReceived())
	b.WriteString("\r\n")
	if authResults != "" {
		b.WriteString("Authentication-Results: ")
		b.WriteString(authResults)
		b.WriteString("\r\n")
	}
	b.Write(body)
	return b.Bytes()
}

// renderReceived produces the Received: header value for this message.
// It follows REQ-FLOW-20: protocol, encryption status, EHLO, client IP,
// message ID. The line is emitted without the trailing CRLF (caller
// adds one).
//
// Every field that originates from the wire — HELO, remote IP, TLS
// version/cipher, and our own hostname/AuthservID echoed back into
// headers — is run through sanitizeHeaderValue so a malicious peer
// cannot inject CR/LF or other header-shape bytes into the stored
// message. The hostname and TLS labels come from operator config but
// the helper is cheap and applying it uniformly removes the chance of
// a future caller forgetting.
func (sess *session) renderReceived() string {
	proto := "SMTP"
	if sess.isEHLO {
		proto = "ESMTP"
	}
	enc := ""
	if sess.tlsEstablished {
		enc = "S" // ESMTPS
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Received: from %s", sanitizeHeaderValue(sess.helo))
	if sess.remoteIP != "" && sess.remoteIP != "-" {
		fmt.Fprintf(&b, " ([%s])", sanitizeHeaderValue(sess.remoteIP))
	}
	fmt.Fprintf(&b, " by %s with %s%s",
		sanitizeHeaderValue(sess.srv.opts.Hostname),
		sanitizeHeaderValue(proto),
		sanitizeHeaderValue(enc))
	if sess.tlsEstablished {
		fmt.Fprintf(&b, " (%s:%s)",
			sanitizeHeaderValue(tlsVersionName(sess.tlsVersion)),
			sanitizeHeaderValue(tls.CipherSuiteName(sess.tlsCipherSuite)))
	}
	fmt.Fprintf(&b, "; %s", sess.srv.clk.Now().UTC().Format("Mon, 02 Jan 2006 15:04:05 -0700"))
	return b.String()
}

// maxHeaderFieldLen caps any single sanitized field at a sensible
// upper bound. RFC 5322 has no per-field maximum but real-world MUAs
// choke past a few KiB; we cap at 1 KiB which is well clear of the
// longest legitimate HELO domain (255 octets per RFC 5321) and the
// longest reasonable TLS cipher name.
const maxHeaderFieldLen = 1024

// sanitizeHeaderValue makes s safe to embed into a structured header
// (Received:, Authentication-Results:, etc.). Any byte outside the
// printable ASCII safe set [0x20..0x7E] minus the structural bytes
// CR / LF / NUL is replaced with '_'. Output is capped at
// maxHeaderFieldLen so an attacker cannot pad a stored message with a
// gigabyte of HELO bytes.
//
// Policy: this is intentionally aggressive. Mail headers are 7-bit
// US-ASCII per RFC 5322 §2.2; non-ASCII or control bytes in
// operator-rendered fields are either an attacker forging header
// shape or a misconfiguration we surface by mangling the byte. We do
// not attempt RFC 2047 encoded-word emission — this header is
// machine-read by downstream MTAs/log pipelines, not a UI string.
func sanitizeHeaderValue(s string) string {
	if len(s) > maxHeaderFieldLen {
		s = s[:maxHeaderFieldLen]
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c > 0x7E {
			b.WriteByte('_')
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// classify runs the merged spam+category classifier (REQ-FILT-13, Wave
// 4.3) for the whole message, once, using the recipients already
// resolved onto the envelope by RCPT TO. On any error (plugin missing,
// timeout, parse failure) we collapse to Unclassified and continue —
// the filter step is not a gate for accept/reject by itself.
func (sess *session) classify(ctx context.Context, msg mailparse.Message, authResults mailauth.AuthResults) classifyAttempt {
	recipients := make([]recipientRef, len(sess.envelope.rcpts))
	for i, rc := range sess.envelope.rcpts {
		recipients[i] = recipientRef{
			addr:          rc.addr,
			principalID:   rc.principalID,
			externalAlias: sess.mode == RelayIn && rc.externalForward != "",
		}
	}
	return classifyMessage(ctx, sess.srv, msg, &authResults, recipients)
}

// classifyAttempt bundles one classifyMessage call's Classification with
// the plugin-call context the INFO delivery-outcome log line and the
// persisted llm_classifications row need (re #326): whether the
// configured classifier plugin was actually invoked (Attempted), the
// error that invocation returned (nil on success or when no attempt was
// made -- no [[plugin]] of type spam/classifier configured), and how
// long the attempt took. Classification.Verdict alone cannot distinguish
// "no plugin configured" from "plugin invoked and failed": both collapse
// to Unclassified, but only the latter is a fact worth persisting per
// message.
type classifyAttempt struct {
	Classification spam.Classification
	Attempted      bool
	Err            error
	Elapsed        time.Duration
	// OwnAddresses is the same set resolved for the request's
	// own_addresses field (re #386, spam.ResolveOwnAddresses), carried
	// alongside Classification so persistLLMRecord's rebuilt
	// spam.Request for the transparency record matches the one actually
	// sent to the plugin instead of re-resolving (and potentially
	// disagreeing, on a multi-local-recipient message) per recipient.
	OwnAddresses []string
}

// recipientRef is the minimal recipient shape classifyMessage needs to
// resolve the first local recipient's category context. Both the SMTP
// session path (rcptEntry) and the external-ingest path
// (IngestRecipient, ingest.go) convert into this before calling
// classifyMessage.
type recipientRef struct {
	addr        string
	principalID store.PrincipalID
	// externalAlias marks a relay-listener recipient that resolved to an
	// external-target alias.
	externalAlias bool
}

// classifyMessage runs the merged spam+category classifier (REQ-FILT-13,
// Wave 4.3, replacing spam.classify + internal/categorise's direct HTTP
// call) for one message: a single plugin call returns both the spam
// verdict and the category (or, for a legacy TypeSpam plugin per issue
// #304 Decision 3, the verdict only). It is invoked exactly once per
// message on the SMTP DATA path (session.classify) and the external
// -ingest path (IngestBytes); internal/imapimport/spam.go carries the
// IMAP-import path's equivalent.
//
// Multi-recipient simplification: the category context -- the
// principal's own prompt and category set, REQ-FILT-210 -- is built
// from the FIRST local recipient found in recipients. A message
// addressed to several local recipients whose category sets differ
// shares the first recipient's set; REQ-FILT-13 requires the classifier
// invoked once per message, not once per recipient, and there is no way
// to honour that AND a second principal's distinct vocabulary in the
// same call. External-alias recipients add their addresses to the
// own-address set (addExternalAliasOwnAddresses).
func classifyMessage(ctx context.Context, srv *Server, msg mailparse.Message, auth *mailauth.AuthResults, recipients []recipientRef) classifyAttempt {
	var clsCtx spam.ClassifyContext
	var categorisationEnabled bool
	var senderRules []store.SenderCategoryRule
	var ownAddresses []string
	var localResolved bool
	for _, r := range recipients {
		if r.principalID == 0 {
			continue
		}
		clsCtx, categorisationEnabled, senderRules = buildClassifyContext(ctx, srv, r.principalID, r.addr)
		// re #386: same first-local-recipient simplification as the
		// category context above -- one classify call per message, so
		// own_addresses reflects that recipient's own addresses.
		if own, oerr := spam.ResolveOwnAddresses(ctx, srv.store.Meta(), r.principalID, nil); oerr == nil {
			ownAddresses = own
			localResolved = true
		} else {
			srv.log.WarnContext(ctx, "classify: resolve own addresses",
				slog.String("activity", observe.ActivitySystem),
				slog.Uint64("principal_id", uint64(r.principalID)),
				slog.String("err", oerr.Error()))
		}
		break
	}
	ownAddresses, ownComplete := addExternalAliasOwnAddresses(msg, ownAddresses, recipients, localResolved)
	// cls starts as the "no plugin verdict" default and is overwritten by
	// a successful classifier call below. Every exit from here -- no
	// Classifier wired at all, a Classify error (no plugin configured,
	// timeout, crash), or a real verdict -- MUST fall through to the
	// switch below: REQ-FILT-214/ADR-0002 requires the structural
	// fallback categoriser to run whenever the plugin's category is
	// empty OR no classifier plugin is installed, not only on the happy
	// path. Returning early here (the pre-#304-acceptance-matrix
	// behaviour) silently dropped the fallback -- and therefore the tab
	// strip -- for every herold with no spam plugin configured at all.
	cls := spam.Classification{Verdict: spam.Unclassified, Score: -1}
	var attempted bool
	var clsErr error
	var elapsed time.Duration
	if srv.spam != nil && srv.spamPlug != "" {
		attempted = true
		start := time.Now()
		// ownComplete (re #396, third round): a local principal's set
		// from spam.ResolveOwnAddresses is complete; a forward-only
		// message's set is not.
		cls, clsErr = srv.spam.Classify(ctx, msg, auth, srv.spamPlug, clsCtx,
			spam.OwnAddressInfo{Addresses: ownAddresses, Complete: ownComplete})
		elapsed = time.Since(start)
		if clsErr != nil {
			// Classifier.Classify already emits a warn-level
			// "spam classifier error"/"spam classifier timeout" with the
			// plugin name and err before returning; the reason survives
			// on cls.Reason for the INFO summary line below and the
			// persisted record (re #326).
			cls = spam.Classification{Verdict: spam.Unclassified, Score: -1, Reason: cls.Reason}
		}
	} else {
		clsErr = spam.ErrNotConfigured
	}
	logClassifyOutcome(ctx, srv, msg, recipients, cls, attempted, clsErr, elapsed)
	switch {
	case cls.Verdict == spam.Spam:
		// ADR-0004: \Junk is exempt from categorisation even when the
		// plugin returned one.
		cls.Category = ""
	case !categorisationEnabled:
		cls.Category = ""
	case categorise.SenderRuleCategory(senderRules, msg.Envelope.From) != "":
		// A per-sender rule overrides whatever the classifier picked.
		cls.Category = categorise.SenderRuleCategory(senderRules, msg.Envelope.From)
	case cls.Category == "":
		// ADR-0002 structural fallback: runs only where the plugin's
		// category is empty (no plugin at all collapses to the same
		// case, since Category is already "" on that path too).
		cls.Category = spam.StructuralCategory(msg)
	}
	return classifyAttempt{Classification: cls, Attempted: attempted, Err: clsErr, Elapsed: elapsed, OwnAddresses: ownAddresses}
}

// logClassifyOutcome emits the one INFO-level "spam classification
// outcome" line per classified message the ticket requires (re #326):
// unlike internal/spam.Classifier's own DEBUG request/verdict lines and
// WARN error/timeout lines (kept as-is), this line is visible at
// production log level regardless of whether the classifier ran,
// succeeded, or was never configured, so an operator can answer "what
// happened to this message" from the journal alone. msg carries no
// store-assigned MessageID yet at this point in the pipeline (classify
// runs before InsertMessage); the Message-ID header is logged instead as
// the best available correlation key (persistLLMRecord itself resolves
// the store id later from the delivery's mailbox/UID, not this header).
func logClassifyOutcome(ctx context.Context, srv *Server, msg mailparse.Message, recipients []recipientRef, cls spam.Classification, attempted bool, clsErr error, elapsed time.Duration) {
	principals := make([]string, 0, len(recipients))
	for _, r := range recipients {
		if r.principalID != 0 {
			principals = append(principals, strconv.FormatUint(uint64(r.principalID), 10))
		}
	}
	attrs := []any{
		"activity", observe.ActivitySystem,
		"subsystem", "spam",
		"msg_id_header", msg.Envelope.MessageID,
		"principal_ids", strings.Join(principals, ","),
		"verdict", cls.Verdict.String(),
		"score", cls.Score,
		"category", cls.Category,
		"attempted", attempted,
		"elapsed_ms", elapsed.Milliseconds(),
	}
	if cls.Verdict == spam.Unclassified {
		attrs = append(attrs, "reason_class", spam.ReasonClass(clsErr))
		if clsErr != nil {
			attrs = append(attrs, "err", clsErr.Error())
		}
	}
	srv.log.InfoContext(ctx, "spam classification outcome", attrs...)
}

// buildClassifyContext loads principalID's CategorisationConfig
// (REQ-FILT-211) and translates it into the classifier's ClassifyContext
// (REQ-FILT-210). The second return value is false when categorisation
// is disabled for this principal or the config could not be loaded --
// callers use it to suppress both the plugin's category and the
// structural fallback.
func buildClassifyContext(ctx context.Context, srv *Server, principalID store.PrincipalID, addr string) (spam.ClassifyContext, bool, []store.SenderCategoryRule) {
	base := spam.ClassifyContext{
		Principal:       fmt.Sprint(principalID),
		RecipientDomain: domainOfRecipient(addr),
	}
	cfg, err := srv.store.Meta().GetCategorisationConfig(ctx, principalID)
	if err != nil {
		srv.log.WarnContext(ctx, "classify: load categorisation config",
			slog.String("activity", observe.ActivitySystem),
			slog.Uint64("principal_id", uint64(principalID)),
			slog.String("err", err.Error()))
		return base, false, nil
	}
	if !cfg.Enabled {
		return base, false, nil
	}
	prompt := cfg.Prompt
	if cfg.Guardrail != "" {
		prompt = cfg.Guardrail + "\n\n" + prompt
	}
	base.Prompt = prompt
	if len(cfg.CategorySet) > 0 {
		base.Categories = make([]spam.CategoryOption, len(cfg.CategorySet))
		for i, c := range cfg.CategorySet {
			base.Categories[i] = spam.CategoryOption{Name: c.Name, Description: c.Description}
		}
	}
	return base, true, cfg.SenderRules
}

// runSieve loads the recipient's script via
// store.Metadata.GetSieveScript and evaluates it. An absent / empty
// script falls back to the default "keep to Inbox" outcome without
// executing the interpreter.
func (sess *session) runSieve(
	ctx context.Context,
	rc rcptEntry,
	msg mailparse.Message,
	authResults mailauth.AuthResults,
	classification spam.Classification,
) (sieve.Outcome, error) {
	if sess.srv.sieve == nil {
		return sieve.Outcome{ImplicitKeep: true}, nil
	}
	scriptText, err := sess.srv.store.Meta().GetSieveScript(ctx, rc.principalID)
	if err != nil {
		// Failure to load the script reverts to default delivery.
		return sieve.Outcome{ImplicitKeep: true}, err
	}
	if strings.TrimSpace(scriptText) == "" {
		return sieve.Outcome{ImplicitKeep: true}, nil
	}
	script, perr := sieve.Parse([]byte(scriptText))
	if perr != nil {
		return sieve.Outcome{}, fmt.Errorf("parse: %w", perr)
	}
	env := sieve.Environment{
		Recipient:   rc.addr,
		Sender:      sess.envelope.mailFrom,
		Auth:        &authResults,
		SpamScore:   classification.Score,
		SpamVerdict: classification.Verdict.String(),
		Clock:       sess.srv.clk,
	}
	return sess.srv.sieve.Evaluate(ctx, script, msg, env)
}

// resolveSieveTargets flattens a sieve.Outcome into the mailbox-name
// list and redirect addresses the delivery code acts on. discarded is
// true when discard was taken and no fileinto folder was chosen;
// rejected + reason map the Sieve reject action to the operator-visible
// log. redirects contains one entry per ActionRedirect in the outcome;
// each is queued by the caller via queueSieveRedirect (re #63).
//
// REQ-FILT-02 / REQ-FILT-102: when the outcome carries no explicit
// keep/fileinto/discard/reject/redirect action (ImplicitKeep), the
// default target is picked from the classifier's verdict instead of
// unconditionally defaulting to INBOX: spam files into the Junk
// mailbox, suspect stays in INBOX and gets an extra "$Junk" keyword
// (returned via implicitKeywords), ham/unclassified is INBOX as
// before. An explicit Sieve keep or fileinto (ImplicitKeep == false)
// always wins and is unaffected by verdict.
func resolveSieveTargets(out sieve.Outcome, verdict spam.Verdict) (targets []string, redirects []string, discarded, rejected bool, reason string, implicitKeywords []string) {
	if out.ImplicitKeep {
		switch verdict {
		case spam.Spam:
			targets = append(targets, "Junk")
		case spam.Suspect:
			targets = append(targets, "INBOX")
			implicitKeywords = append(implicitKeywords, "$Junk")
		default:
			targets = append(targets, "INBOX")
		}
	}
	for _, a := range out.Actions {
		switch a.Kind {
		case sieve.ActionKeep:
			if !contains(targets, "INBOX") {
				targets = append(targets, "INBOX")
			}
		case sieve.ActionFileInto:
			if a.Mailbox != "" && !contains(targets, a.Mailbox) {
				targets = append(targets, a.Mailbox)
			}
		case sieve.ActionDiscard:
			discarded = true
		case sieve.ActionReject:
			rejected = true
			reason = a.Reason
		case sieve.ActionRedirect:
			if a.Address != "" {
				redirects = append(redirects, a.Address)
			}
		}
	}
	return targets, redirects, discarded, rejected, reason, implicitKeywords
}

// sieveFlagsFromOutcome maps Sieve setflag / addflag actions onto the
// store's MessageFlags bitfield. Keywords stay on the message via
// UpdateMessageFlags in a later pass; Phase 1 wires system flags only.
func sieveFlagsFromOutcome(out sieve.Outcome) store.MessageFlags {
	var f store.MessageFlags
	for _, a := range out.Actions {
		if a.Kind != sieve.ActionAddFlag && a.Kind != sieve.ActionSetFlag {
			continue
		}
		switch strings.ToLower(a.Flag) {
		case "\\seen", "seen":
			f |= store.MessageFlagSeen
		case "\\answered", "answered":
			f |= store.MessageFlagAnswered
		case "\\flagged", "flagged":
			f |= store.MessageFlagFlagged
		case "\\draft", "draft":
			f |= store.MessageFlagDraft
		case "\\deleted", "deleted":
			f |= store.MessageFlagDeleted
		}
	}
	return f
}

// ensureMailbox returns the Mailbox named mbName owned by pid,
// creating it on the fly when absent. Mailbox names map 1:1 to the
// store schema (no hierarchy parsing in Wave 2).
func (sess *session) ensureMailbox(ctx context.Context, pid directory.PrincipalID, mbName string) (store.Mailbox, error) {
	mbs, err := sess.srv.store.Meta().ListMailboxes(ctx, pid)
	if err != nil {
		return store.Mailbox{}, err
	}
	for _, mb := range mbs {
		if strings.EqualFold(mb.Name, mbName) {
			return mb, nil
		}
	}
	attr := store.MailboxAttributes(0)
	switch strings.ToUpper(mbName) {
	case "INBOX":
		attr |= store.MailboxAttrInbox
	case "SENT":
		attr |= store.MailboxAttrSent
	case "DRAFTS":
		attr |= store.MailboxAttrDrafts
	case "TRASH":
		attr |= store.MailboxAttrTrash
	case "JUNK":
		attr |= store.MailboxAttrJunk
	case "ARCHIVE":
		attr |= store.MailboxAttrArchive
	}
	mb, err := sess.srv.store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: pid,
		Name:        mbName,
		Attributes:  attr,
	})
	if err != nil {
		// Race: another delivery may have just inserted the same name.
		if errors.Is(err, store.ErrConflict) {
			mbs, _ = sess.srv.store.Meta().ListMailboxes(ctx, pid)
			for _, mb := range mbs {
				if strings.EqualFold(mb.Name, mbName) {
					return mb, nil
				}
			}
		}
		return store.Mailbox{}, err
	}
	return mb, nil
}

// envelopeFromParsed extracts the cached envelope fields the store
// expects on a Message row.
func envelopeFromParsed(msg mailparse.Message) store.Envelope {
	join := func(addrs []mail.Address) string {
		parts := make([]string, 0, len(addrs))
		for _, a := range addrs {
			parts = append(parts, a.String())
		}
		return strings.Join(parts, ", ")
	}
	// Build the References value: re-bracket the already-normalized IDs
	// so mailparse.ParseReferences can recover them in InsertMessage.
	var refs string
	if len(msg.Envelope.References) > 0 {
		parts := make([]string, len(msg.Envelope.References))
		for i, r := range msg.Envelope.References {
			parts[i] = "<" + r + ">"
		}
		refs = strings.Join(parts, " ")
	}
	return store.Envelope{
		Subject:    msg.Envelope.Subject,
		From:       join(msg.Envelope.From),
		To:         join(msg.Envelope.To),
		Cc:         join(msg.Envelope.Cc),
		Bcc:        join(msg.Envelope.Bcc),
		MessageID:  msg.Envelope.MessageID,
		InReplyTo:  strings.Join(msg.Envelope.InReplyTo, " "),
		References: refs,
	}
}

// renderAuthResults emits the value portion of the
// Authentication-Results header per RFC 8601. authserv-id is the
// server's advertised identity (REQ-FLOW-21).
//
// Every value field that flows from the wire (SPF mailfrom/HELO,
// DKIM header.d / header.s, DMARC header.from) is run through
// sanitizeAuthToken so an attacker-controlled domain cannot inject
// new method tokens or close the header with a CRLF.
func renderAuthResults(authservID string, r mailauth.AuthResults) string {
	var parts []string
	parts = append(parts, sanitizeAuthToken(authservID))
	// SPF.
	if r.SPF.Status != mailauth.AuthUnknown {
		p := fmt.Sprintf("spf=%s", r.SPF.Status.String())
		if r.SPF.From != "" {
			p += fmt.Sprintf(" smtp.mailfrom=%s", sanitizeAuthToken(r.SPF.From))
		} else if r.SPF.HELO != "" {
			p += fmt.Sprintf(" smtp.helo=%s", sanitizeAuthToken(r.SPF.HELO))
		}
		parts = append(parts, p)
	}
	// DKIM — one method entry per signature.
	for _, d := range r.DKIM {
		p := fmt.Sprintf("dkim=%s", d.Status.String())
		if d.Domain != "" {
			p += fmt.Sprintf(" header.d=%s", sanitizeAuthToken(d.Domain))
		}
		if d.Selector != "" {
			p += fmt.Sprintf(" header.s=%s", sanitizeAuthToken(d.Selector))
		}
		parts = append(parts, p)
	}
	// DMARC.
	if r.DMARC.Status != mailauth.AuthUnknown {
		p := fmt.Sprintf("dmarc=%s", r.DMARC.Status.String())
		if r.DMARC.HeaderFrom != "" {
			p += fmt.Sprintf(" header.from=%s", sanitizeAuthToken(r.DMARC.HeaderFrom))
		}
		parts = append(parts, p)
	}
	// ARC.
	if r.ARC.Status != mailauth.AuthUnknown && r.ARC.Status != mailauth.AuthNone {
		parts = append(parts, fmt.Sprintf("arc=%s", r.ARC.Status.String()))
	}
	// Authenticated local submission (RFC 8601 section 2.7.4 "auth"
	// method): the sender logged in to this server, so the inbound
	// verifiers above were not run.
	if r.LocalSubmission {
		parts = append(parts, "auth=pass smtp.auth=local")
	}
	// Spam classifier verdict. Per RFC 8601 §2.7 the "x-" prefix marks
	// this as an experimental method; the rendered header therefore
	// looks like "...; x-herold-spam=spam (score=0.90)".
	// Operators inspecting the stored message can read the verdict
	// directly without reaching into the audit log. A nil Spam pointer
	// or an empty verdict suppresses the token (the classifier did not
	// run).
	if r.Spam != nil && r.Spam.Verdict != "" {
		p := fmt.Sprintf("x-herold-spam=%s", sanitizeAuthToken(r.Spam.Verdict))
		if r.Spam.Score >= 0 {
			p += fmt.Sprintf(" (score=%.2f)", r.Spam.Score)
		}
		if r.Spam.Engine != "" {
			p += fmt.Sprintf(" x-herold-spam-engine=%s", sanitizeAuthToken(r.Spam.Engine))
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "; ")
}

// sanitizeAuthToken makes a value safe to embed in an
// Authentication-Results method/value. We strip whitespace and any
// character that would break the RFC 8601 grammar — semicolon, equals,
// CR, LF, and parenthesis — replacing them with '_'. Unsanitised input
// would let a malicious classifier name forge additional method tokens.
func sanitizeAuthToken(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case ' ', '\t', '\r', '\n', ';', '=', '(', ')', ',', '"', '<', '>', '@', ':', '\\':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// extractHeaderFromReader returns the RFC 5322 From: header value from r by
// reading only the header block (bounded by maildkim.MaxHeaderSize). The body
// is not consumed. A full RFC 5322 parser is not needed here because the DMARC
// evaluator parses the address itself.
func extractHeaderFromReader(r io.Reader) string {
	headerBlock, err := maildkim.ExtractHeaderBlock(r)
	if err != nil || len(headerBlock) == 0 {
		return ""
	}
	return extractHeaderFromBytes(headerBlock)
}

// extractHeaderFrom returns the RFC 5322 From: header value from the
// raw message bytes, or the empty string. Used by paths that already have
// the full message in a []byte (e.g. the extimg rewrite path).
func extractHeaderFrom(raw []byte) string {
	return extractHeaderFromBytes(raw)
}

// extractHeaderFromBytes scans a header block (which may also contain the
// body; the scan stops at the blank line) for the From: field.
func extractHeaderFromBytes(raw []byte) string {
	// Find end of headers.
	end := len(raw)
	if i := bytes.Index(raw, []byte("\r\n\r\n")); i >= 0 {
		end = i
	} else if i := bytes.Index(raw, []byte("\n\n")); i >= 0 {
		end = i
	}
	// Un-fold header section.
	lines := bytes.Split(raw[:end], []byte("\n"))
	var cur bytes.Buffer
	var out []string
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, ln := range lines {
		trimmed := bytes.TrimRight(ln, "\r")
		if len(trimmed) == 0 {
			continue
		}
		if trimmed[0] == ' ' || trimmed[0] == '\t' {
			cur.WriteByte(' ')
			cur.Write(bytes.TrimLeft(trimmed, " \t"))
			continue
		}
		flush()
		cur.Write(trimmed)
	}
	flush()
	for _, line := range out {
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(name), "From") {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// contains reports whether haystack contains needle, case-insensitive.
func contains(haystack []string, needle string) bool {
	for _, h := range haystack {
		if strings.EqualFold(h, needle) {
			return true
		}
	}
	return false
}

// boolStr encodes a bool as "true"/"false" for audit metadata.
func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// dispatchSynthetic hands a synthetic-recipient delivery off to the
// configured WebhookDispatcher (Wave 3.5c-Z, REQ-DIR-RCPT-07 +
// REQ-HOOK-02). When no dispatcher is wired or no subscription matches,
// the recipient is still treated as accepted at the SMTP layer (the
// 250 reply already accommodates partial misconfiguration); the audit
// log carries the operator-visible signal.
func (sess *session) dispatchSynthetic(
	ctx context.Context,
	rc rcptEntry,
	msg mailparse.Message,
	finalBytes []byte,
	blobRef store.BlobRef,
) {
	disp := sess.srv.webhookDisp
	if disp == nil {
		sess.log.WarnContext(ctx, "synthetic recipient accepted but no webhook dispatcher wired",
			slog.String("activity", observe.ActivitySystem),
			slog.String("recipient", rc.addr),
			slog.String("route_tag", rc.routeTag))
		sess.auditSyntheticAccepted(ctx, rc, msg, 0, "no_dispatcher_wired")
		return
	}
	domain := strings.ToLower(strings.TrimSpace(rc.domain))
	hooks := disp.MatchingSyntheticHooks(ctx, domain)
	if len(hooks) == 0 {
		sess.log.InfoContext(ctx, "synthetic recipient accepted but no webhook subscriber",
			slog.String("activity", observe.ActivitySystem),
			slog.String("recipient", rc.addr),
			slog.String("route_tag", rc.routeTag))
		sess.auditSyntheticAccepted(ctx, rc, msg, 0, "no_subscription")
		return
	}
	in := SyntheticDispatch{
		Domain:    domain,
		Recipient: rc.addr,
		MailFrom:  sess.envelope.mailFrom,
		RouteTag:  rc.routeTag,
		BlobHash:  blobRef.Hash,
		Size:      int64(len(finalBytes)),
		Parsed:    msg,
	}
	if err := disp.DispatchSynthetic(ctx, in, hooks); err != nil {
		sess.log.WarnContext(ctx, "synthetic dispatch enqueue failed",
			slog.String("activity", observe.ActivitySystem),
			slog.String("recipient", rc.addr),
			slog.String("err", err.Error()))
		sess.auditSyntheticAccepted(ctx, rc, msg, len(hooks), "dispatch_error")
		return
	}
	sess.log.InfoContext(ctx, "synthetic recipient dispatched to webhooks",
		slog.String("activity", observe.ActivitySystem),
		slog.String("recipient", rc.addr),
		slog.String("route_tag", rc.routeTag),
		slog.Int("subscribers", len(hooks)))
	sess.auditSyntheticAccepted(ctx, rc, msg, len(hooks), "dispatched")
}

// auditSyntheticAccepted writes the REQ-DIR-RCPT-09 audit row for a
// synthetic-recipient acceptance: action=smtp.synthetic_accept, with
// recipient, route_tag, dispatched-to-webhooks count, and the per-
// session decision-source label so an operator can correlate
// connection-time and DATA-time outcomes.
func (sess *session) auditSyntheticAccepted(
	ctx context.Context,
	rc rcptEntry,
	msg mailparse.Message,
	dispatched int,
	outcome string,
) {
	md := map[string]string{
		"recipient":        rc.addr,
		"recipient_domain": strings.ToLower(rc.domain),
		"sender":           sess.envelope.mailFrom,
		"route_tag":        rc.routeTag,
		"decision_source":  rc.decisionSource,
		"dispatched_hooks": fmt.Sprintf("%d", dispatched),
		"dispatch_outcome": outcome,
		"plugin_name":      sess.srv.rcptPluginNm,
		"top_content_type": msg.Body.ContentType,
	}
	if msg.Envelope.MessageID != "" {
		md["message_id"] = msg.Envelope.MessageID
	}
	auditOutcome := store.OutcomeSuccess
	if outcome == "no_dispatcher_wired" || outcome == "dispatch_error" {
		auditOutcome = store.OutcomeFailure
	}
	// Route to system events ring-buffer (REQ-ADM-304).
	if err := sess.srv.store.Meta().AppendSystemEvent(ctx, store.SystemEvent{
		At:         sess.srv.clk.Now(),
		ActorID:    "smtp",
		Action:     "smtp.synthetic_accept",
		Subject:    "recipient:" + rc.addr,
		RemoteAddr: sess.remoteIP,
		Outcome:    auditOutcome,
		Message:    "session=" + sess.sessID,
		Domain:     strings.ToLower(rc.domain),
		Metadata:   md,
	}); err != nil {
		sess.log.WarnContext(ctx, "synthetic system event append failed",
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
	}
}

// queueOutboundFromSubmission enqueues one outbound queue row for an
// authenticated submission-listener RCPT TO that resolved to a non-
// local recipient (Wave 3.1.6). Returns true when the queue accepted
// the row so the per-recipient outcome counts as "ok" for the SMTP
// transaction; false on a queue failure (the SMTP layer surfaces the
// error to other recipients via the loop's `anyOK == false` path).
//
// The submission path mirrors the JMAP EmailSubmission and the HTTP
// send-API queue.Submit shapes (REQ-PROTO-42, REQ-FLOW-63): identical
// fields, identical idempotency-key composition. The DKIM-signing
// domain is derived from MAIL FROM's domain; if the principal lacks a
// signing key for that domain the queue worker logs and sends unsigned
// (the existing queue.Run behaviour).
func (sess *session) queueOutboundFromSubmission(
	ctx context.Context,
	rc rcptEntry,
	msg mailparse.Message,
	finalBytes []byte,
) bool {
	q := sess.srv.subQueue
	if q == nil {
		sess.log.WarnContext(ctx, "submission listener: outbound queue not wired; recipient dropped",
			slog.String("activity", observe.ActivitySystem),
			slog.String("recipient", rc.addr))
		return false
	}
	if !sess.authenticated {
		// Defensive: the cmdMAIL handler already required AUTH on
		// submission listeners. Reaching this branch unauthenticated
		// is a bug.
		sess.log.ErrorContext(ctx, "submission listener: unauthenticated session reached outbound queue path",
			slog.String("activity", observe.ActivityInternal),
			slog.String("recipient", rc.addr))
		return false
	}
	pid := sess.authPrincipal
	signingDomain, _ := domainOfAddress(sess.envelope.mailFrom)
	idemKey := ""
	if mid := msg.Envelope.MessageID; mid != "" {
		idemKey = mid + ":" + rc.addr
	}
	requireTLS := sess.envelope.mailFromParams.requireTLS
	envID, err := q.Submit(ctx, queue.Submission{
		PrincipalID:   &pid,
		MailFrom:      sess.envelope.mailFrom,
		Recipients:    []string{rc.addr},
		Body:          bytes.NewReader(finalBytes),
		Sign:          true,
		SigningDomain: signingDomain,

		// The submission listener required AUTH for this session.
		AuthenticatedLocal:    true,
		InteractiveSubmission: true,
		DSNNotify:             parseDSNNotifyFlags(rc.notify),
		DSNRet:                parseDSNRet(sess.envelope.mailFromParams.ret),
		DSNEnvelopeID:         sess.envelope.mailFromParams.envid,
		IdempotencyKey:        idemKey,
		REQUIRETLS:            requireTLS,
	})
	if err != nil {
		sess.log.WarnContext(ctx, "submission listener: queue.Submit failed",
			slog.String("activity", observe.ActivitySystem),
			slog.String("recipient", rc.addr),
			slog.String("err", err.Error()))
		return false
	}
	sess.log.InfoContext(ctx, "submission listener: outbound queued",
		slog.String("activity", observe.ActivityUser),
		slog.String("recipient", rc.addr),
		slog.String("envelope_id", string(envID)),
		slog.String("signing_domain", signingDomain))
	_ = sess.srv.store.Meta().AppendAuditLog(ctx, store.AuditLogEntry{
		At:         sess.srv.clk.Now(),
		ActorKind:  store.ActorPrincipal,
		ActorID:    fmt.Sprintf("%d", uint64(pid)),
		Action:     "smtp.inbound_submission_queued",
		Subject:    "envelope:" + string(envID),
		RemoteAddr: sess.remoteIP,
		Outcome:    store.OutcomeSuccess,
		Message:    "session=" + sess.sessID,
		Metadata: map[string]string{
			"recipient":      rc.addr,
			"mail_from":      sess.envelope.mailFrom,
			"signing_domain": signingDomain,
			"mode":           sess.mode.String(),
		},
	})
	return true
}

// parseDSNNotifyFlags maps the RCPT NOTIFY parameter token list onto
// the typed store.DSNNotifyFlags bitfield. The token vocabulary is
// RFC 3461 §4.1: NEVER | SUCCESS,FAILURE,DELAY (any subset, comma-sep).
func parseDSNNotifyFlags(notify string) store.DSNNotifyFlags {
	notify = strings.ToUpper(strings.TrimSpace(notify))
	if notify == "" {
		return store.DSNNotifyNone
	}
	if notify == "NEVER" {
		return store.DSNNotifyNever
	}
	var f store.DSNNotifyFlags
	for _, tok := range strings.Split(notify, ",") {
		switch strings.TrimSpace(tok) {
		case "SUCCESS":
			f |= store.DSNNotifySuccess
		case "FAILURE":
			f |= store.DSNNotifyFailure
		case "DELAY":
			f |= store.DSNNotifyDelay
		}
	}
	if f == 0 {
		return store.DSNNotifyNone
	}
	return f
}

// parseDSNRet maps the MAIL FROM RET parameter ("FULL" | "HDRS" | "")
// onto the typed store.DSNRet enumeration.
func parseDSNRet(ret string) store.DSNRet {
	switch strings.ToUpper(strings.TrimSpace(ret)) {
	case "FULL":
		return store.DSNRetFull
	case "HDRS":
		return store.DSNRetHeaders
	default:
		return store.DSNRetUnspecified
	}
}

// maxSieveRedirectHops caps the number of Received: headers a message
// may carry before a Sieve redirect is suppressed. RFC 5321 §6.3
// recommends 100 as the forwarding-loop limit; 25 matches the
// Postfix/Exim practical default and leaves headroom before the hard cap.
const maxSieveRedirectHops = 25

// countReceivedHeaders returns the number of RFC 5322 Received: header
// fields in raw. Only the header block (up to the first blank line) is
// scanned; folded continuation lines (starting with whitespace) are not
// counted. Used by queueSieveRedirect to detect forwarding loops.
func countReceivedHeaders(raw []byte) int {
	end := len(raw)
	if i := bytes.Index(raw, []byte("\r\n\r\n")); i >= 0 {
		end = i
	} else if i := bytes.Index(raw, []byte("\n\n")); i >= 0 {
		end = i
	}
	n := 0
	for _, line := range bytes.Split(raw[:end], []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) == 0 || line[0] == ' ' || line[0] == '\t' {
			continue // blank or folded continuation
		}
		// "Received:" is 9 bytes; EqualFold handles case normalisation.
		if len(line) >= 9 && bytes.EqualFold(line[:9], []byte("received:")) {
			n++
		}
	}
	return n
}

// queueSieveRedirect submits one Sieve redirect target to the outbound
// queue (RFC 5228 §4.2, re #63). It is a thin wrapper over queueForward;
// see that function for the shared mechanics.
func (sess *session) queueSieveRedirect(
	ctx context.Context,
	rc rcptEntry,
	redirectAddr string,
	finalBytes []byte,
) bool {
	return sess.queueForward(ctx, rc, redirectAddr, finalBytes, "sieve_redirect")
}

// queueForward submits one message re-injection to the outbound queue on
// behalf of a forwarding recipient — either a Sieve `redirect` action
// (re #63) or an alias whose target is an external address (re #181).
// Both features ride this one substrate rather than each inventing its
// own queue-submission, loop-guard, and DSN handling. reason labels the
// caller in log lines ("sieve_redirect" | "alias_external").
//
// Returns true when the submission was accepted by the queue, false
// when suppressed (no queue wired, loop guard tripped, or queue error).
// On false the caller may fall back to local mailbox delivery (Sieve
// redirect only — an alias has no mailbox to fall back to) so the
// message is not silently lost.
//
// Return-path handling (issue #204, SRS -- Sender Rewriting Scheme):
// the envelope sender is rewritten to an SRS address in rc.domain (the
// domain of the recipient/alias/mailbox that is forwarding), encoding
// the original MAIL FROM. A non-null original sender that is already
// an SRS address (a message being forwarded a second time) is re-signed
// with SRS1 instead of nested under a second SRS0 layer, so the
// local-part does not grow with every hop. A null sender ("MAIL
// FROM:<>", a bounce being relayed onward) is never wrapped: RFC 5321
// requires bounces to keep the null return-path, and there is nothing
// to encode. See internal/srs's package doc for the address forms and
// the SPF/DMARC-alignment reasoning.
//
// DSN ownership follows the queue's normal handling: the queue emits a
// failure DSN to the (now SRS-rewritten) MAIL FROM when permanent
// delivery failure occurs. A bounce the DESTINATION MTA separately
// sends targets the SRS address directly; internal/protosmtp's RCPT
// resolution (session.go) decodes it back to the original sender and
// relays or delivers it locally.
func (sess *session) queueForward(
	ctx context.Context,
	rc rcptEntry,
	targetAddr string,
	finalBytes []byte,
	reason string,
) bool {
	q := sess.srv.subQueue
	if q == nil {
		sess.log.WarnContext(ctx, "forward: outbound queue not wired; message dropped",
			slog.String("activity", observe.ActivitySystem),
			slog.String("reason", reason),
			slog.String("recipient", rc.addr),
			slog.String("forward_target", targetAddr))
		return false
	}
	// Loop guard: count Received: headers in the stored message. Each hop
	// adds one; when the count reaches maxSieveRedirectHops the chain is
	// suppressed to prevent forwarding loops (RFC 5321 §6.3, re #63/#181).
	if countReceivedHeaders(finalBytes) >= maxSieveRedirectHops {
		sess.log.WarnContext(ctx, "forward: hop limit exceeded; forward suppressed",
			slog.String("activity", observe.ActivitySystem),
			slog.String("reason", reason),
			slog.String("recipient", rc.addr),
			slog.String("forward_target", targetAddr),
			slog.Int("hop_limit", maxSieveRedirectHops))
		return false
	}
	mailFrom := sess.srsRewriteMailFrom(ctx, rc, reason)
	envID, err := q.Submit(ctx, queue.Submission{
		PrincipalID: nil, // forwarding path; no authenticated submitter
		MailFrom:    mailFrom,
		Recipients:  []string{targetAddr},
		Body:        bytes.NewReader(finalBytes),
		Sign:        false, // do not re-sign a forwarded message
		// Externally received bytes: the loopback copy is ingested as
		// inbound mail (AuthenticatedLocal stays false, re #559).
		DSNNotify: store.DSNNotifyFailure, // notify sender on permanent delivery failure
	})
	if err != nil {
		sess.log.WarnContext(ctx, "forward: queue.Submit failed",
			slog.String("activity", observe.ActivitySystem),
			slog.String("reason", reason),
			slog.String("recipient", rc.addr),
			slog.String("forward_target", targetAddr),
			slog.String("err", err.Error()))
		return false
	}
	sess.log.InfoContext(ctx, "forward queued",
		slog.String("activity", observe.ActivitySystem),
		slog.String("reason", reason),
		slog.String("recipient", rc.addr),
		slog.String("forward_target", targetAddr),
		slog.String("envelope_id", string(envID)))
	return true
}

// srsRewriteMailFrom computes the return-path queueForward should submit
// with: the current envelope MAIL FROM, SRS-encoded into rc.domain
// (issue #204). rc.domain is the domain of the alias or mailbox doing
// the forwarding -- always one of this server's own hosted domains, so
// the rewritten address's SPF record already authorizes this server and
// a later bounce to it reaches this server's inbound listener without
// any additional DNS configuration.
//
// A null sender ("MAIL FROM:<>") is returned unchanged: RFC 5321
// requires a relayed bounce to keep the null return-path, and encoding
// an empty address is meaningless. On any secrets-store failure the
// original MAIL FROM is returned unchanged and the error is logged --
// SRS is a best-effort SPF/DMARC improvement, not a delivery
// precondition, so a store hiccup must not block the forward.
func (sess *session) srsRewriteMailFrom(ctx context.Context, rc rcptEntry, reason string) string {
	mailFrom := sess.envelope.mailFrom
	if mailFrom == "" {
		return mailFrom
	}
	curLocal, curDomain, ok := splitAddress(mailFrom)
	if !ok {
		return mailFrom
	}
	signSecret, _, err := srs.Secrets(ctx, sess.srv.store.Meta(), rand.Reader)
	if err != nil {
		sess.log.WarnContext(ctx, "forward: SRS secret load failed; forwarding with return-path unchanged",
			slog.String("activity", observe.ActivitySystem),
			slog.String("reason", reason),
			slog.String("recipient", rc.addr),
			slog.String("err", err.Error()))
		return mailFrom
	}
	newLocal := srs.Wrap(signSecret, sess.srv.clk.Now(), curLocal, curDomain)
	return newLocal + "@" + rc.domain
}

// tlsVersionName returns a readable name for a tls.Version constant.
func tlsVersionName(v uint16) string {
	switch v {
	case tls.VersionTLS13:
		return "TLSv1.3"
	case tls.VersionTLS12:
		return "TLSv1.2"
	case tls.VersionTLS11:
		return "TLSv1.1"
	case tls.VersionTLS10:
		return "TLSv1.0"
	default:
		return "TLS"
	}
}
