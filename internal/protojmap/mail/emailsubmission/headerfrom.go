package emailsubmission

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/hanshuebner/herold/internal/auth/sendpolicy"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
)

// ownerRule returns the ownership rule of a submission in p's account,
// including the address limits of the API key that authenticated the
// request (REQ-SEND-12 / REQ-FLOW-41).
func (h *handlerSet) ownerRule(ctx context.Context, p store.Principal) sendpolicy.OwnerFunc {
	var key *store.APIKey
	if k, ok := protojmap.APIKeyFromContext(ctx); ok {
		key = &k
	}
	return func(ctx context.Context, addr string) (sendpolicy.Decision, error) {
		return sendpolicy.CheckFrom(ctx, sendpolicy.StoreChecker{Meta: h.store.Meta()}, p, key, addr)
	}
}

// auditForbiddenFrom records a refused sender address.
func (h *handlerSet) auditForbiddenFrom(ctx context.Context, p store.Principal, addr string, reason sendpolicy.Reason) {
	observe.SendForbiddenFromTotal.WithLabelValues(string(sendpolicy.SourceJMAP)).Inc()
	_ = h.store.Meta().AppendAuditLog(ctx, store.AuditLogEntry{
		ActorKind: store.ActorPrincipal,
		ActorID:   strconv.FormatUint(uint64(p.ID), 10),
		Action:    "mail.send.forbidden_from",
		Subject:   addr,
		Outcome:   store.OutcomeFailure,
		Message:   "from address not owned by principal",
		Metadata:  map[string]string{"from": addr, "source": string(sendpolicy.SourceJMAP), "reason": string(reason)},
	})
}

// checkHeaderFrom applies the From header rule to the stored message msg
// and returns its From addresses. A message without one readable From
// field is invalidEmail; a From address p may not use is forbiddenFrom.
func (h *handlerSet) checkHeaderFrom(ctx context.Context, p store.Principal, msg store.Message, owns sendpolicy.OwnerFunc) ([]string, *setError) {
	fail := func(err error) ([]string, *setError) {
		var he *sendpolicy.HeaderError
		if errors.As(err, &he) {
			return nil, &setError{Type: "invalidEmail", Description: he.Reason,
				Properties: []string{"emailId"}}
		}
		return nil, &setError{Type: "serverFail",
			Description: fmt.Sprintf("From header check: %s", err)}
	}
	rc, err := h.store.Blobs().Get(ctx, msg.Blob.Hash)
	if err != nil {
		return nil, &setError{Type: "serverFail", Description: fmt.Sprintf("blob read: %s", err)}
	}
	defer rc.Close()
	header, err := sendpolicy.ReadHeaderBlock(rc)
	if err != nil {
		return fail(err)
	}
	refusal, err := sendpolicy.CheckHeaderFrom(ctx, header, owns)
	if err != nil {
		return fail(err)
	}
	if refusal != nil {
		h.auditForbiddenFrom(ctx, p, refusal.Address, refusal.Reason)
		return nil, &setError{
			Type: "forbiddenFrom",
			Description: fmt.Sprintf("From header address %q is not owned by the authenticated principal; "+
				"add it as a verified identity or ask your administrator for an alias", refusal.Address),
			Properties:  []string{"emailId"},
			FromAddress: refusal.Address,
		}
	}
	addrs, err := sendpolicy.FromAddresses(header)
	if err != nil {
		return fail(err)
	}
	return addrs, nil
}
