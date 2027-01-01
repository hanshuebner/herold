package admin

// ses_adapters.go provides the glue between the admin server's subsystems
// and the sesinbound package (Phase 3 Wave 3.2, REQ-HOOK-SES-01..07).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hanshuebner/herold/internal/maillist"
	"github.com/hanshuebner/herold/internal/protosmtp"
	"github.com/hanshuebner/herold/internal/queue"
	"github.com/hanshuebner/herold/internal/sesinbound"
	"github.com/hanshuebner/herold/internal/store"
)

// sesPipelineAdapter implements sesinbound.Pipeline. Posts to mailing
// lists go to the outbound queue, whose loopback deliverer expands them;
// other recipients are resolved to local principal IDs and passed to
// protosmtp.Server.IngestBytes.
type sesPipelineAdapter struct {
	smtp  localIngester
	meta  store.Metadata
	queue maillist.Submitter
}

// HandOffLists implements sesinbound.Pipeline (REQ-MLIST-13). The queued
// row carries no submitting principal, so the posting policy judges the
// post by its own DKIM/DMARC, and it asks for no delivery status
// notices, as the envelope sender is unverified.
func (a *sesPipelineAdapter) HandOffLists(ctx context.Context, req sesinbound.IngestMsg) ([]string, error) {
	var rest []string
	var lists []store.MailingList
	seen := map[store.MailingListID]bool{}
	for _, addr := range req.EnvelopeTo {
		ml, isList, err := maillist.ListForAddress(ctx, a.meta, addr)
		if err != nil {
			return nil, fmt.Errorf("ses_inbound: %w", err)
		}
		switch {
		case !isList:
			rest = append(rest, addr)
		case !seen[ml.ID]:
			seen[ml.ID] = true
			lists = append(lists, ml)
		}
	}
	var errs []error
	for _, ml := range lists {
		_, err := a.queue.Submit(ctx, queue.Submission{
			MailFrom:       req.MailFrom,
			Recipients:     []string{ml.PostingAddress},
			Body:           bytes.NewReader(req.Body),
			DSNNotify:      store.DSNNotifyNever,
			IdempotencyKey: fmt.Sprintf("ses-%s-list-%d", req.MessageID, ml.ID),
		})
		if err != nil && !errors.Is(err, queue.ErrConflict) {
			errs = append(errs, fmt.Errorf("ses_inbound: queue post to %s: %w", ml.PostingAddress, err))
		}
	}
	return rest, errors.Join(errs...)
}

// Ingest implements sesinbound.Pipeline.
func (a *sesPipelineAdapter) Ingest(ctx context.Context, req sesinbound.IngestMsg) error {
	var rcpts []protosmtp.IngestRecipient
	for _, addr := range req.EnvelopeTo {
		localPart, domain := splitEmailAddr(addr)
		if localPart == "" {
			continue
		}
		pid, err := a.meta.ResolveAlias(ctx, localPart, domain)
		if err == nil {
			rcpts = append(rcpts, protosmtp.IngestRecipient{
				Addr:        addr,
				PrincipalID: pid,
			})
			continue
		}
		p, err := a.meta.GetPrincipalByEmail(ctx, addr)
		if err == nil {
			rcpts = append(rcpts, protosmtp.IngestRecipient{
				Addr:        addr,
				PrincipalID: p.ID,
			})
		}
		// Non-local addresses are silently skipped; SES delivers only
		// messages for domains this herold instance owns.
	}
	if len(rcpts) == 0 {
		return fmt.Errorf("ses_inbound: no local recipients found in %v", req.EnvelopeTo)
	}
	return a.smtp.IngestBytes(ctx, protosmtp.IngestRequest{
		Body:         req.Body,
		MailFrom:     req.MailFrom,
		SourceIP:     req.SourceIP,
		Recipients:   rcpts,
		IngestSource: "ses_inbound",
	})
}

var _ sesinbound.Pipeline = (*sesPipelineAdapter)(nil)

// sesSeenStore adapts store.Metadata to sesinbound.SeenStore.
type sesSeenStore struct {
	meta store.Metadata
}

func (s *sesSeenStore) IsSESSeen(ctx context.Context, messageID string) (bool, error) {
	return s.meta.IsSESSeen(ctx, messageID)
}

func (s *sesSeenStore) InsertSESSeen(ctx context.Context, messageID string, seenAt time.Time) error {
	return s.meta.InsertSESSeen(ctx, messageID, seenAt)
}

func (s *sesSeenStore) GCOldSESSeen(ctx context.Context, cutoff time.Time) error {
	return s.meta.GCOldSESSeen(ctx, cutoff)
}

var _ sesinbound.SeenStore = (*sesSeenStore)(nil)

// splitEmailAddr splits "local@domain" into (localPart, domain).
// Returns ("", "") on a malformed address.
func splitEmailAddr(addr string) (localPart, domain string) {
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == '@' {
			return addr[:i], addr[i+1:]
		}
	}
	return "", ""
}
