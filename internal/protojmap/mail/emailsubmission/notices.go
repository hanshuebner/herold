package emailsubmission

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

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

// injectExternalRelayDSNs is deliverFailureNotices for the first relay
// attempt, which records its outcome once: a notice that cannot be delivered
// is logged, and the submission's deliveryStatus carries the failure
// (re #511).
func (h *handlerSet) injectExternalRelayDSNs(
	ctx context.Context,
	p store.Principal,
	mailFrom string,
	submissionID string,
	failed []extsubmit.RecipientOutcome,
) []string {
	blobIDs, err := h.deliverFailureNotices(ctx, p, mailFrom, submissionID, failed)
	if err != nil {
		slog.ErrorContext(ctx, "emailsubmission: ext relay: deliver dsn",
			"submission_id", submissionID, "principal_id", p.ID, "err", err)
	}
	return blobIDs
}

// failureNoticeMessageID is the Message-ID (without angle brackets) of the
// notice about rcpt for submissionID. It is a function of the two, so a notice
// already in the store is found again.
func failureNoticeMessageID(submissionID, rcpt, domain string) string {
	sum := sha256.Sum256([]byte(submissionID + "\x00" + rcpt))
	return "external-failure." + hex.EncodeToString(sum[:16]) + "@" + domain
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
