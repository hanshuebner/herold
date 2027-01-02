package emailsubmission

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/queue"
	"github.com/hanshuebner/herold/internal/store"
)

// AbandonNotifier returns the extsubmit.Retryer.Notify function: a submission
// the Retryer gives up on reaches the sender's Inbox as the same delivery
// status notification a refused relay attempt produces (REQ-AUTH-EXT-SUBMIT-09).
func AbandonNotifier(st store.Store, clk clock.Clock) func(context.Context, store.PrincipalID, string, string, []extsubmit.RecipientOutcome) ([]string, error) {
	h := &handlerSet{store: st, clk: clk}
	return func(ctx context.Context, pid store.PrincipalID, mailFrom, submissionID string, failed []extsubmit.RecipientOutcome) ([]string, error) {
		return h.deliverFailureNotices(ctx, store.Principal{ID: pid}, mailFrom, submissionID, failed)
	}
}

// setRecipientOutcomes records each recipient's result and marks the notice
// as pending when one of them is refused.
func setRecipientOutcomes(p *externalSubmissionProperties, outcomes []extsubmit.RecipientOutcome) {
	if len(outcomes) == 0 {
		return
	}
	p.RecipientOutcomes = make(map[string]externalRecipientOutcome, len(outcomes))
	for _, ro := range outcomes {
		p.RecipientOutcomes[ro.Rcpt] = externalRecipientOutcome{Accepted: ro.Accepted, Reply: ro.Reply, Category: ro.Category}
		if !ro.Accepted {
			p.NoticePending = true
		}
	}
}

// finishRelayNotice delivers the notice of a recorded result and releases the
// row. On failure the row stays pending for the retry loop.
func (h *handlerSet) finishRelayNotice(ctx context.Context, pid store.PrincipalID, submissionID string, props externalSubmissionProperties) {
	var failed []extsubmit.RecipientOutcome
	for _, rcpt := range props.RcptTo {
		if ro, ok := props.RecipientOutcomes[rcpt]; ok && !ro.Accepted {
			failed = append(failed, extsubmit.RecipientOutcome{Rcpt: rcpt, Category: ro.Category, Reply: ro.Reply})
		}
	}
	blobIDs, err := h.deliverFailureNotices(ctx, store.Principal{ID: pid}, props.MailFrom, submissionID, failed)
	if err != nil {
		slog.WarnContext(ctx, "emailsubmission: ext relay: notify sender",
			"submission_id", submissionID, "principal_id", pid, "err", err)
		return
	}
	props.NoticePending = false
	props.DSNBlobIDs = blobIDs
	propsJSON, _ := json.Marshal(props)
	if err := h.store.Meta().UpdateEmailSubmissionHeld(ctx, submissionID, false, string(undoStatusFinal), propsJSON); err != nil {
		slog.ErrorContext(ctx, "emailsubmission: ext relay: record notice",
			"submission_id", submissionID, "err", err)
		return
	}
	if _, err := h.store.Meta().IncrementJMAPState(ctx, pid, store.JMAPStateKindEmailSubmission); err != nil {
		slog.WarnContext(ctx, "emailsubmission: ext relay: bump jmap state",
			"submission_id", submissionID, "err", err)
	}
}

// dueDeferral delays the next dispatch attempt of a due relay.
type dueDeferral struct {
	next  time.Time
	delay time.Duration
}

// maxDueDelay caps the doubling delay between dispatch attempts.
const maxDueDelay = 5 * time.Minute

// dispatchDueExternalRelay claims one due row and launches its relay. Returns
// true iff this call took the row off the due list. A row whose submission
// config or message is gone is failed. On any other error it stays due and is
// retried with a growing delay, until the hold window after sendAt has passed.
func (h *handlerSet) dispatchDueExternalRelay(ctx context.Context, row store.EmailSubmissionRow, now time.Time) bool {
	if v, ok := h.dueDeferrals.Load(row.ID); ok && now.Before(v.(dueDeferral).next) {
		return false
	}
	var props externalSubmissionProperties
	if len(row.Properties) > 0 {
		_ = json.Unmarshal(row.Properties, &props)
	}

	cfg, err := h.externalRouter.SubmissionConfig(ctx, row.PrincipalID, row.IdentityID)
	if errors.Is(err, store.ErrNotFound) {
		return h.failDueExternalRelay(ctx, row, props, "delivery abandoned: "+extsubmit.ConfigRemovedReason, now)
	}
	if err != nil {
		return h.deferDueExternalRelay(ctx, row, props, now, fmt.Errorf("get submission config: %w", err))
	}
	body, err := h.loadRelayBody(ctx, row.EmailID)
	if errors.Is(err, errRelayBodyGone) {
		return h.failDueExternalRelay(ctx, row, props, "delivery abandoned: the message is no longer available", now)
	}
	if err != nil {
		return h.deferDueExternalRelay(ctx, row, props, now, err)
	}

	// During shutdown the row stays due for the next process.
	attempt, done, ok := h.attempts.Begin(ctx, row.ID)
	if !ok {
		return false
	}
	// The claim marks the attempt in the same write, and races destroy.
	marked := props
	marked.Attempting = true
	markedJSON, _ := json.Marshal(marked)
	claimed, err := h.store.Meta().ConcludeExternalRelay(ctx, row.ID, true, row.UndoStatus, markedJSON)
	if err != nil {
		done()
		return h.deferDueExternalRelay(ctx, row, props, now, fmt.Errorf("claim: %w", err))
	}
	h.dueDeferrals.Delete(row.ID)
	if !claimed {
		done()
		// Lost the race to a concurrent destroy (or another scheduler
		// tick); the row is either canceled or already being relayed.
		return false
	}

	p := store.Principal{ID: row.PrincipalID}
	h.goBackground(func() {
		defer done()
		h.relayExternal(attempt, p, body, cfg, props.MailFrom, props.RcptTo, props.FromAddrs, row.ID)
	})
	return true
}

// deferDueExternalRelay schedules the next attempt for a row that could not be
// dispatched, and fails it once the hold window after sendAt has passed.
func (h *handlerSet) deferDueExternalRelay(ctx context.Context, row store.EmailSubmissionRow, props externalSubmissionProperties, now time.Time, cause error) bool {
	if !now.Before(extsubmit.Deadline(row, holdWindowDefault)) {
		return h.failDueExternalRelay(ctx, row, props,
			fmt.Sprintf("delivery abandoned: the message could not be sent within %s", holdWindowDefault), now)
	}
	h.backOffDueRelay(row.ID, now)
	slog.WarnContext(ctx, "emailsubmission: scheduled ext relay: deferred",
		"submission_id", row.ID, "err", cause)
	return false
}

func (h *handlerSet) backOffDueRelay(id string, now time.Time) {
	delay := time.Second
	if v, ok := h.dueDeferrals.Load(id); ok {
		delay = min(2*v.(dueDeferral).delay, maxDueDelay)
	}
	h.dueDeferrals.Store(id, dueDeferral{next: now.Add(delay), delay: delay})
}

// failDueExternalRelay ends a due row as failed and tells the sender. Claiming
// the row and recording the failure are one write, so a concurrent cancel
// either wins or is refused.
func (h *handlerSet) failDueExternalRelay(ctx context.Context, row store.EmailSubmissionRow, props externalSubmissionProperties, diag string, now time.Time) bool {
	props.ExtState = string(extsubmit.OutcomePermanent)
	props.ExtDiag = diag
	failed := make([]extsubmit.RecipientOutcome, 0, len(props.RcptTo))
	for _, rcpt := range props.RcptTo {
		failed = append(failed, extsubmit.RecipientOutcome{Rcpt: rcpt, Category: extsubmit.OutcomePermanent, Reply: diag})
	}
	setRecipientOutcomes(&props, failed)
	propsJSON, _ := json.Marshal(props)
	claimed, err := h.store.Meta().ConcludeExternalRelay(ctx, row.ID, props.NoticePending, string(undoStatusFinal), propsJSON)
	if err != nil {
		h.backOffDueRelay(row.ID, now)
		slog.ErrorContext(ctx, "emailsubmission: scheduled ext relay: fail row",
			"submission_id", row.ID, "err", err)
		return false
	}
	h.dueDeferrals.Delete(row.ID)
	if !claimed {
		return false
	}
	slog.InfoContext(ctx, "emailsubmission: scheduled ext relay: abandoned",
		"submission_id", row.ID, "reason", diag)
	if _, err := h.store.Meta().IncrementJMAPState(ctx, row.PrincipalID, store.JMAPStateKindEmailSubmission); err != nil {
		slog.WarnContext(ctx, "emailsubmission: ext relay: bump jmap state after fail",
			"submission_id", row.ID, "err", err)
	}
	if props.NoticePending {
		h.finishRelayNotice(ctx, row.PrincipalID, row.ID, props)
	}
	return true
}

// noticeMu makes the look-up-then-insert of a notice one step for the relay
// paths and the retry loop.
var noticeMu sync.Mutex

// failureNoticeMessageID is the Message-ID (without angle brackets) of the
// notice about rcpt for submissionID. It is a function of the two, so a notice
// already in the store is found again.
func failureNoticeMessageID(submissionID, rcpt, domain string) string {
	sum := sha256.Sum256([]byte(submissionID + "\x00" + rcpt))
	return "external-failure." + hex.EncodeToString(sum[:16]) + "@" + domain
}

// originalOf describes the message of a submission for its failure notices.
func (h *handlerSet) originalOf(ctx context.Context, pid store.PrincipalID, submissionID string) (*queue.DSNOriginal, error) {
	row, err := h.store.Meta().GetEmailSubmission(ctx, submissionID)
	if errors.Is(err, store.ErrNotFound) {
		return &queue.DSNOriginal{Unavailable: true}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up submission: %w", err)
	}
	original := &queue.DSNOriginal{Sent: time.UnixMicro(row.SendAtUs)}
	msg, err := h.store.Meta().GetMessage(ctx, row.EmailID)
	switch {
	case errors.Is(err, store.ErrNotFound) || (err == nil && msg.PrincipalID != pid):
		original.Unavailable = true
	case err != nil:
		return nil, fmt.Errorf("look up message: %w", err)
	default:
		original.Subject = msg.Envelope.Subject
	}
	return original, nil
}

// deliverFailureNotices builds and inserts one RFC 3464 delivery-status
// notification (the same shape queue.BuildDSN produces for a permanent
// local-queue failure) into p's Inbox for every entry in failed, and
// appends one submission.external.failure audit-log entry per notification
// (REQ-AUTH-EXT-SUBMIT-09). A recipient that already has its notification
// gets no second one. It returns the blob hash of every notification, for
// EmailSubmission.dsnBlobIds (RFC 8621 7.1), and an error when any
// recipient is left without one; calling it again delivers the missing ones.
func (h *handlerSet) deliverFailureNotices(
	ctx context.Context,
	p store.Principal,
	mailFrom string,
	submissionID string,
	failed []extsubmit.RecipientOutcome,
) ([]string, error) {
	noticeMu.Lock()
	defer noticeMu.Unlock()
	mailboxes, err := h.store.Meta().ListMailboxes(ctx, p.ID)
	if err != nil {
		return nil, fmt.Errorf("list mailboxes: %w", err)
	}
	inbox := store.ResolveInboxMailbox(mailboxes)
	if inbox == nil {
		return nil, fmt.Errorf("principal %d has no inbox", p.ID)
	}
	domain := domainOf(mailFrom)
	dsnFrom := "postmaster@" + domain
	now := h.clk.Now()
	original, err := h.originalOf(ctx, p.ID, submissionID)
	if err != nil {
		return nil, err
	}
	var blobIDs []string
	var errs []error
	for _, ro := range failed {
		msgID := failureNoticeMessageID(submissionID, ro.Rcpt, domain)
		existing, err := h.store.Meta().GetMessageByMessageIDHeader(ctx, p.ID, msgID)
		if err == nil {
			blobIDs = append(blobIDs, existing.Blob.Hash)
			continue
		}
		if !errors.Is(err, store.ErrNotFound) {
			errs = append(errs, fmt.Errorf("look up dsn: %w", err))
			continue
		}
		dsnBytes, err := queue.BuildDSN(queue.DSNInput{
			Kind:           queue.DSNKindFailure,
			From:           dsnFrom,
			To:             mailFrom,
			FinalRcpt:      ro.Rcpt,
			DiagnosticCode: "smtp; " + ro.Reply,
			StatusCode:     dsnStatusCodeFor(ro.Category),
			MessageID:      "<" + msgID + ">",
			Now:            now,
			Original:       original,
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("build dsn: %w", err))
			continue
		}
		ref, err := h.store.Blobs().Put(ctx, bytes.NewReader(dsnBytes))
		if err != nil {
			errs = append(errs, fmt.Errorf("persist dsn blob: %w", err))
			continue
		}
		dsnMsg := store.Message{
			PrincipalID:  p.ID,
			Blob:         ref,
			Size:         ref.Size,
			ReceivedAt:   now,
			InternalDate: now,
			Envelope: store.Envelope{
				Subject:   "Delivery Status Notification (Failure)",
				From:      dsnFrom,
				To:        mailFrom,
				MessageID: msgID,
			},
		}
		if _, _, err := h.store.Meta().InsertMessage(ctx, dsnMsg, []store.MessageMailbox{{MailboxID: inbox.ID}}); err != nil {
			errs = append(errs, fmt.Errorf("insert dsn message: %w", err))
			continue
		}
		blobIDs = append(blobIDs, ref.Hash)

		_ = h.store.Meta().AppendAuditLog(ctx, store.AuditLogEntry{
			At:        now,
			ActorKind: store.ActorPrincipal,
			ActorID:   strconv.FormatUint(uint64(p.ID), 10),
			Action:    "submission.external.failure",
			Subject:   "envelope:" + submissionID,
			Outcome:   store.OutcomeFailure,
			Message:   fmt.Sprintf("recipient rejected: %s", ro.Reply),
			Metadata: map[string]string{
				"category":       string(ro.Category),
				"correlation_id": submissionID,
				"recipient":      ro.Rcpt,
			},
		})
	}
	return blobIDs, errors.Join(errs...)
}
