package admin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/mailauth"
	"github.com/hanshuebner/herold/internal/mailauth/keymgmt"
	"github.com/hanshuebner/herold/internal/maildkim"
	"github.com/hanshuebner/herold/internal/maillist"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/protosmtp"
	"github.com/hanshuebner/herold/internal/queue"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/sysconfig"
)

// buildDKIMSigner returns a queue.Signer backed by the operator's DKIM
// key store. Returns (nil, nil) when no signer can be constructed; the
// queue tolerates a nil Signer and logs a warn for any Submission with
// Sign=true. A non-nil error indicates a misconfiguration the caller
// should surface.
//
// The queue.Signer interface (SignStream) is satisfied by *maildkim.Signer
// directly so no adapter is required.
func buildDKIMSigner(st store.Store, logger *slog.Logger, clk clock.Clock) (queue.Signer, error) {
	if st == nil {
		return nil, errors.New("admin: buildDKIMSigner: nil store")
	}
	mgr := keymgmt.NewManager(st.Meta(), logger.With("subsystem", "dkim-keymgmt"), clk, nil)
	return maildkim.NewSigner(mgr, logger.With("subsystem", "dkim-signer"), clk), nil
}

// outboundDeliverer adapts *protosmtp.Client (which implements its own
// Deliver method against protosmtp.DeliveryRequest) to queue.Deliverer
// (which calls Deliver against queue.DeliveryRequest). The adapter is a
// pure shape translator: it re-keys the recipient field and copies the
// outcome status verbatim.
//
// Lives in admin (not protosmtp) because the queue's interface is
// queue-internal and protosmtp deliberately does not import queue
// (the queue depends on protosmtp at runtime, the reverse is forbidden
// by package layering — see internal/queue/types.go and
// internal/protosmtp/outbound.go).
type outboundDeliverer struct {
	client *protosmtp.Client
}

// Deliver implements queue.Deliverer.
func (d outboundDeliverer) Deliver(ctx context.Context, req queue.DeliveryRequest) (queue.DeliveryOutcome, error) {
	if d.client == nil {
		return queue.DeliveryOutcome{
			Status: queue.DeliveryStatusTransient,
			Detail: "outbound SMTP client unavailable",
		}, errors.New("admin: outboundDeliverer: nil client")
	}
	out, err := d.client.Deliver(ctx, protosmtp.DeliveryRequest{
		MailFrom:   req.MailFrom,
		RcptTo:     req.Recipient,
		Message:    req.Message,
		REQUIRETLS: req.REQUIRETLS,
	})
	mapped := queue.DeliveryOutcome{
		Code:         out.SMTPCode,
		EnhancedCode: out.EnhancedCode,
		Detail:       out.Diagnostic,

		RecipientRejected: out.RecipientRejected,
	}
	switch out.Status {
	case protosmtp.DeliverySuccess:
		mapped.Status = queue.DeliveryStatusSuccess
	case protosmtp.DeliveryPermanent:
		mapped.Status = queue.DeliveryStatusPermanent
	case protosmtp.DeliveryTransient:
		mapped.Status = queue.DeliveryStatusTransient
	default:
		// DeliveryUnknown — treat as transient; the queue translates a
		// nil-error transient into a reschedule which is the safest
		// recovery path.
		mapped.Status = queue.DeliveryStatusTransient
		if mapped.Detail == "" {
			mapped.Detail = "deliverer returned unknown status"
		}
	}
	return mapped, err
}

// listPoster is the slice of *protosmtp.Server that hands a queued post
// to the mailing-list expander.
type listPoster interface {
	PostToList(ctx context.Context, post protosmtp.ListPost) (maillist.ExpandResult, error)
}

// localIngester is the slice of *protosmtp.Server that loopbackDeliverer
// depends on, defined as an interface so tests can substitute a stub
// without spinning up the full SMTP server.
type localIngester interface {
	IngestBytes(ctx context.Context, req protosmtp.IngestRequest) error
}

// loopbackDeliverer wraps an outbound queue.Deliverer with a local-
// domain short-circuit: when the recipient's domain is hosted by this
// herold instance (Domain.IsLocal == true) and resolves to a known
// principal, the message is delivered into the local store via
// protosmtp.Server.IngestBytes instead of dialled out via SMTP. This
// keeps "send to a principal on this server" working in test
// deployments where example.local has no real MX, and in production
// where users on the same domain message one another without bouncing
// the body through the public internet.
//
// Non-local domains fall through to the wrapped outbound deliverer. A
// list posting address goes to the list expander. A
// list bounce address goes to the list's bounce processor. A hosted
// address that is an external-target alias goes to the outbound
// deliverer with the alias target as recipient; any other unknown hosted
// address fails permanently.
type loopbackDeliverer struct {
	inner queue.Deliverer
	smtp  localIngester
	meta  store.Metadata
	dir   addressResolver
	clk   clock.Clock
	log   *slog.Logger
	// bounces is the processor inbound SMTP hands list bounces to.
	bounces protosmtp.MailingListBounceProcessor
	// lists expands posts to hosted lists.
	lists listPoster
}

// addressResolver is the slice of *directory.Directory loopbackDeliverer
// uses; carved out as an interface for the same testability reason as
// localIngester.
type addressResolver interface {
	ResolveAddress(ctx context.Context, local, domain string) (directory.PrincipalID, error)
	ResolveExternalAlias(ctx context.Context, local, domain string) (string, error)
}

// Deliver implements queue.Deliverer.
func (d loopbackDeliverer) Deliver(ctx context.Context, req queue.DeliveryRequest) (queue.DeliveryOutcome, error) {
	if d.smtp == nil || d.meta == nil || d.dir == nil {
		return d.inner.Deliver(ctx, req)
	}
	res, rerr := resolveQueuedRecipient(ctx, d.meta, d.dir, d.clk, req.Recipient)
	if rerr != nil {
		// A transient store error reschedules.
		return queue.DeliveryOutcome{
			Status: queue.DeliveryStatusTransient,
			Detail: rerr.Error(),
		}, nil
	}
	switch res.kind {
	case recipientExternal:
		if res.viaAlias {
			return d.forwardAlias(ctx, req, res.addr)
		}
		// res.addr differs from the recipient when an SRS return-path
		// was decoded.
		req.Recipient = res.addr
		return d.inner.Deliver(ctx, req)
	case recipientUndeliverable:
		// A permanent failure lets the queue emit a bounce DSN.
		return queue.DeliveryOutcome{
			Status: queue.DeliveryStatusPermanent,
			Detail: res.detail,
		}, nil
	case recipientListBounce:
		return d.processListBounce(ctx, req, res)
	case recipientList:
		return d.postToList(ctx, req, res)
	}
	pid := res.pid
	if d.log != nil {
		d.log.InfoContext(ctx, "queue: loopback delivery",
			slog.String("activity", observe.ActivitySystem),
			slog.String("recipient", req.Recipient),
			slog.String("mail_from", req.MailFrom))
	}
	// IngestRequest.Body is []byte; materialise the streamed message here.
	// The loopback path delivers to a local principal over an in-process
	// call, so the body is always bounded by the server's inbound message
	// size limit. A future phase may give IngestBytes a streaming API.
	msgBytes, rerr := io.ReadAll(req.Message)
	if rerr != nil {
		return queue.DeliveryOutcome{
			Status: queue.DeliveryStatusTransient,
			Detail: "loopback: read message: " + rerr.Error(),
		}, rerr
	}
	if err := d.smtp.IngestBytes(ctx, protosmtp.IngestRequest{
		Body:         msgBytes,
		MailFrom:     req.MailFrom,
		SourceIP:     "127.0.0.1",
		IngestSource: "loopback",
		// Only a queue row that an authenticated principal submitted or
		// the server composed is ingested as a local submission; a
		// forwarded or list-expanded copy carries externally received
		// bytes and keeps the inbound mail-auth evaluation.
		LocalSubmission: req.AuthenticatedLocal,
		Recipients: []protosmtp.IngestRecipient{{
			Addr:        res.addr,
			PrincipalID: pid,
			// Mail a user sends to themselves interactively (JMAP
			// EmailSubmission, SMTP submission) arrives read; send-API
			// and server-generated mail arrives unread.
			SentBySelf: req.InteractiveSubmission && req.PrincipalID != 0 && req.PrincipalID == pid,
		}},
	}); err != nil {
		return queue.DeliveryOutcome{
			Status: queue.DeliveryStatusTransient,
			Detail: "loopback ingest failed: " + err.Error(),
		}, err
	}
	return queue.DeliveryOutcome{Status: queue.DeliveryStatusSuccess}, nil
}

// processListBounce hands a message for a list bounce address to the
// list's bounce processor, which verifies the token and scores the member
// (REQ-MLIST-50..53). A token it cannot attribute fails permanently.
func (d loopbackDeliverer) processListBounce(ctx context.Context, req queue.DeliveryRequest, res queuedRecipient) (queue.DeliveryOutcome, error) {
	if d.bounces == nil {
		return queue.DeliveryOutcome{
			Status: queue.DeliveryStatusPermanent,
			Detail: "no mailing-list bounce processor",
		}, nil
	}
	raw, err := io.ReadAll(req.Message)
	if err != nil {
		return queue.DeliveryOutcome{
			Status: queue.DeliveryStatusTransient,
			Detail: "list bounce: read message: " + err.Error(),
		}, err
	}
	result, err := d.bounces.ProcessBounce(ctx, maillist.BounceInput{
		List:  res.list,
		Token: res.token,
		Raw:   raw,

		FromQueue: true,
	})
	if err != nil {
		return queue.DeliveryOutcome{
			Status: queue.DeliveryStatusTransient,
			Detail: "list bounce: " + err.Error(),
		}, nil
	}
	if !result.Attributed {
		return queue.DeliveryOutcome{
			Status: queue.DeliveryStatusPermanent,
			Detail: "no such recipient on this server",
		}, nil
	}
	return queue.DeliveryOutcome{Status: queue.DeliveryStatusSuccess}, nil
}

// postToList expands a queued message for a list's posting address
// (REQ-MLIST-13). The poster identity is the authenticated principal of
// the queue row, as on SMTP submission; relayed bytes carry none and are
// judged by their own signatures. A refusal by the posting policy or the
// size limit fails permanently for an authenticated submitter, so the
// queue sends a failure notice. A refused relayed message ends without
// one, as its envelope sender is unverified.
func (d loopbackDeliverer) postToList(ctx context.Context, req queue.DeliveryRequest, res queuedRecipient) (queue.DeliveryOutcome, error) {
	if d.lists == nil {
		return queue.DeliveryOutcome{
			Status: queue.DeliveryStatusTransient,
			Detail: "mailing-list expansion unavailable",
		}, nil
	}
	raw, err := io.ReadAll(req.Message)
	if err != nil {
		return queue.DeliveryOutcome{
			Status: queue.DeliveryStatusTransient,
			Detail: "list post: read message: " + err.Error(),
		}, err
	}
	post := protosmtp.ListPost{
		List:               res.list,
		Raw:                raw,
		MailFrom:           req.MailFrom,
		AuthenticatedLocal: req.AuthenticatedLocal,
		SubmitterID:        req.PrincipalID,
		IdempotencyPrefix:  fmt.Sprintf("mlist-post-%s-%d", req.EnvelopeID, res.list.ID),
	}
	result, err := d.lists.PostToList(ctx, post)
	if err != nil {
		return queue.DeliveryOutcome{
			Status: queue.DeliveryStatusTransient,
			Detail: "list post: " + err.Error(),
		}, nil
	}
	authenticated := req.AuthenticatedLocal && req.PrincipalID != 0
	if !authenticated {
		return queue.DeliveryOutcome{Status: queue.DeliveryStatusSuccess}, nil
	}
	switch result.DropReason {
	case maillist.DropReasonNotMember, maillist.DropReasonNotAnnouncer:
		return queue.DeliveryOutcome{
			Status:       queue.DeliveryStatusPermanent,
			Code:         550,
			EnhancedCode: "5.7.1",
			Detail:       "the posting policy of " + res.list.PostingAddress + " does not admit this sender",
		}, nil
	case maillist.DropReasonOversize:
		return queue.DeliveryOutcome{
			Status:       queue.DeliveryStatusPermanent,
			Code:         552,
			EnhancedCode: "5.3.4",
			Detail:       "message exceeds the size limit of " + res.list.PostingAddress,
		}, nil
	}
	if len(result.NestedRefused) > 0 {
		return queue.DeliveryOutcome{
			Status:       queue.DeliveryStatusPermanent,
			Code:         550,
			EnhancedCode: "5.7.1",
			Detail: "the members of " + res.list.PostingAddress + " have the post; a nested list refused it: the " +
				strings.Join(result.NestedRefused, ", the "),
		}, nil
	}
	// Fanned out, held for moderation, or dropped by a loop guard.
	return queue.DeliveryOutcome{Status: queue.DeliveryStatusSuccess}, nil
}

// forwardAlias sends a queued message to the external target of an alias.
// The message stream, REQUIRETLS and the queue row's DSN parameters are
// those of the alias recipient.
func (d loopbackDeliverer) forwardAlias(ctx context.Context, req queue.DeliveryRequest, target string) (queue.DeliveryOutcome, error) {
	_, aliasDomain := splitEmailAddr(req.Recipient)
	mailFrom, err := forwardingMailFrom(ctx, d.meta, d.clk, req.MailFrom, aliasDomain)
	if err != nil {
		return queue.DeliveryOutcome{
			Status: queue.DeliveryStatusTransient,
			Detail: "alias forward: " + err.Error(),
		}, nil
	}
	if d.log != nil {
		d.log.InfoContext(ctx, "queue: external alias delivery",
			slog.String("activity", observe.ActivitySystem),
			slog.String("recipient", req.Recipient),
			slog.String("forward_target", target),
			slog.String("mail_from", mailFrom))
	}
	req.Recipient, req.MailFrom = target, mailFrom
	return d.inner.Deliver(ctx, req)
}

// localityChecker implements queue.LocalRecipientChecker using the
// metadata store and directory to determine whether a given email
// address resolves to a principal on this server.
//
// The check is the resolution loopbackDeliverer performs at deliver time.
// A list bounce or posting address counts as local: its message is consumed here.
// The queue calls it before the DKIM signing step, so that a missing DKIM
// key does not permanently fail delivery to a local recipient (re #43).
// Every recipient that leaves this server -- a foreign domain, or an alias
// leading to an external address -- returns false, keeping the Sign=true
// refuse-unsigned guarantee from re #20.
type localityChecker struct {
	meta store.Metadata
	dir  addressResolver
	clk  clock.Clock
}

// IsLocalRecipient implements queue.LocalRecipientChecker.
func (lc localityChecker) IsLocalRecipient(ctx context.Context, rcpt string) bool {
	if lc.meta == nil || lc.dir == nil {
		return false
	}
	res, err := resolveQueuedRecipient(ctx, lc.meta, lc.dir, lc.clk, rcpt)
	return err == nil && (res.kind == recipientPrincipal || res.kind == recipientListBounce || res.kind == recipientList)
}

// buildOutboundQueue constructs the production *queue.Queue alongside
// the DKIM signer and SMTP-client deliverer. Returns the queue handle
// and a non-nil error on construction failure.
//
// The queue does not start its scheduler on New; the caller registers
// q.Run against the lifecycle errgroup.
//
// reporter is the autodns.Reporter wired for TLS-RPT failure ingestion;
// nil means no TLS-RPT reporting. When non-nil the reporter's Append
// method is called on every outbound TLS failure recorded by the SMTP
// client.
//
// smtpServer + dir, when both non-nil, install the loopback short-
// circuit on the deliverer chain so messages addressed to local
// principals stay on this host instead of being MX-resolved. The same
// pair also activates the locality checker so the queue skips DKIM
// signing for local recipients (re #43). bounces receives messages for
// list bounce addresses.
func buildOutboundQueue(
	cfg *sysconfig.Config,
	st store.Store,
	dir *directory.Directory,
	smtpServer *protosmtp.Server,
	resolver mailauth.Resolver,
	reporter protosmtp.TLSRPTReporter,
	bounces protosmtp.MailingListBounceProcessor,
	logger *slog.Logger,
	clk clock.Clock,
) (*queue.Queue, error) {
	if cfg == nil {
		return nil, errors.New("admin: buildOutboundQueue: nil cfg")
	}
	if st == nil {
		return nil, errors.New("admin: buildOutboundQueue: nil store")
	}
	signer, err := buildDKIMSigner(st, logger, clk)
	if err != nil {
		return nil, fmt.Errorf("admin: build DKIM signer: %w", err)
	}
	client, err := BuildOutboundClient(
		cfg.Server.Hostname,
		cfg,
		resolver,
		nil,      // MTASTSCache: optional, none wired in production today
		reporter, // TLSRPTReporter: wired by the caller
		clk,
		logger.With("subsystem", "smtp-outbound"),
	)
	if err != nil {
		return nil, fmt.Errorf("admin: build outbound smtp client: %w", err)
	}
	var deliverer queue.Deliverer = outboundDeliverer{client: client}
	var localChecker queue.LocalRecipientChecker
	if smtpServer != nil && dir != nil {
		deliverer = loopbackDeliverer{
			inner: deliverer,
			smtp:  smtpServer,
			meta:  st.Meta(),
			dir:   dir,
			clk:   clk,
			log:   logger.With("subsystem", "queue-loopback"),

			bounces: bounces,
			lists:   smtpServer,
		}
		localChecker = localityChecker{
			meta: st.Meta(),
			dir:  dir,
			clk:  clk,
		}
	}
	dsnFrom := "postmaster@" + cfg.Server.Hostname
	q := queue.New(queue.Options{
		Store:                 st,
		Deliverer:             deliverer,
		Signer:                signer,
		LocalRecipientChecker: localChecker,
		Logger:                logger.With("subsystem", "queue"),
		Clock:                 clk,
		Hostname:              cfg.Server.Hostname,
		DSNFromAddress:        dsnFrom,
		ShutdownGrace:         cfg.Server.ShutdownGrace.AsDuration(),
		// Operator-supplied concurrency knobs (0 = queue built-in default).
		Concurrency:       cfg.Server.Queue.Concurrency,
		PerHostMax:        cfg.Server.Queue.PerHostMax,
		DelayDSNThreshold: cfg.Server.Queue.DelayDSNThreshold.AsDuration(),
	})
	return q, nil
}
