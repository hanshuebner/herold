// Package sendpolicy provides the REQ-SEND-12 / REQ-FLOW-41 from-address
// ownership predicate shared by all three send surfaces:
//
//   - inbound SMTP submission listener (internal/protosmtp)
//   - HTTP send API (internal/protosend)
//   - JMAP EmailSubmission/set (internal/protojmap/mail/emailsubmission)
//
// The predicate is stateless given its inputs; callers provide the resolved
// store.Principal and the (optional) store.APIKey that authenticated the
// request.  The package has no circular-import risk: it imports only
// internal/store, internal/mailparse and the standard library.
package sendpolicy

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hanshuebner/herold/internal/store"
)

// Source labels the send surface for audit-log and metric purposes.
// The vocabulary is closed so metric label cardinality stays bounded.
type Source string

const (
	// SourceSMTP is the SMTP submission listener path.
	SourceSMTP Source = "smtp"
	// SourceHTTP is the HTTP send API path (POST /api/v1/mail/send*).
	SourceHTTP Source = "http"
	// SourceJMAP is the JMAP EmailSubmission/set path.
	SourceJMAP Source = "jmap"
)

// Reason classifies a denial for structured logging and metrics.
type Reason string

const (
	// ReasonNotOwned means the from address belongs to no local address
	// owned by the principal (not canonical, not any alias).
	ReasonNotOwned Reason = "not_owned"
	// ReasonKeyAddressConstraint means the API key's allowed_from_addresses
	// list was set and the from address is not in it.
	ReasonKeyAddressConstraint Reason = "key_address_constraint"
	// ReasonKeyDomainConstraint means the API key's allowed_from_domains
	// list was set and the from domain is not in it.
	ReasonKeyDomainConstraint Reason = "key_domain_constraint"
)

// Decision is the result of CheckFrom.
type Decision struct {
	// Allowed reports whether the from address may be used.
	Allowed bool
	// Reason is set when Allowed == false.
	Reason Reason
}

// Checker resolves the store queries required by CheckFrom. The narrow
// interface enables a simple stub in tests.
type Checker interface {
	// PrincipalOwnsAddress reports whether addr (lowercased addr-spec)
	// is the principal's canonical address, resolves via an alias to
	// that principal, or names one of the principal's verified JMAP
	// identities.  Callers must lower-case addr before calling.
	PrincipalOwnsAddress(ctx context.Context, p store.Principal, addr string) (bool, error)
}

// StoreChecker implements Checker against a real store.Metadata.
type StoreChecker struct {
	Meta store.Metadata
}

// PrincipalOwnsAddress checks the canonical email first (for a
// sub-account, only with a verified identity for it), then the alias
// table, then the principal's verified JMAP identities (REQ-IDENT-01).
// All lookups are case-insensitive (addr must already be lower-cased by
// the caller).
func (c StoreChecker) PrincipalOwnsAddress(ctx context.Context, p store.Principal, addr string) (bool, error) {
	if strings.EqualFold(p.CanonicalEmail, addr) {
		// A sub-account's canonical address comes from an Identity and
		// counts as owned while a verified Identity proves it.
		if p.Kind == store.PrincipalKindSubAccount {
			verified, err := store.SubAccountAddressVerified(ctx, c.Meta, p)
			if err != nil {
				return false, fmt.Errorf("sendpolicy: sub-account identity lookup: %w", err)
			}
			return verified, nil
		}
		return true, nil
	}
	local, domain, ok := splitAddr(addr)
	if !ok {
		return false, nil
	}
	pid, err := c.Meta.ResolveAlias(ctx, local, domain)
	if err == nil {
		return pid == p.ID, nil
	}
	if !isNotFound(err) {
		return false, fmt.Errorf("sendpolicy: alias lookup: %w", err)
	}

	// No alias row: an address on a verified identity of this principal
	// is owned too, so a user's own external-submission identity (issue
	// #342) does not require an alias-row workaround. An identity whose
	// verification never completed (VerifiedAtUs == 0) is not ownership
	// yet.
	identities, err := c.Meta.ListJMAPIdentities(ctx, p.ID)
	if err != nil {
		return false, fmt.Errorf("sendpolicy: identity lookup: %w", err)
	}
	for _, id := range identities {
		if id.VerifiedAtUs != 0 && strings.EqualFold(id.Email, addr) {
			return true, nil
		}
	}
	return false, nil
}

// CheckFrom enforces REQ-SEND-12 / REQ-FLOW-41.
//
// Rules (applied in order; first matching rule decides):
//
//  1. A super-admin is always allowed. Every other account, domain
//     operators included, sends as its own addresses only.
//  2. The from address must resolve to the principal via its canonical
//     email or an alias (ReasonNotOwned on failure).
//  3. If an APIKey is provided and its AllowedFromAddresses list is
//     non-empty, the address must be in that list
//     (ReasonKeyAddressConstraint on failure).
//  4. If an APIKey is provided and its AllowedFromDomains list is
//     non-empty, the from domain must be in that list
//     (ReasonKeyDomainConstraint on failure).
//
// addr must be a bare addr-spec (no display name, no angle brackets),
// already lower-cased by the caller.  key may be nil when the session
// was authenticated by password / SASL rather than a Bearer API key.
//
// An error from the underlying store is returned as-is with Allowed==false
// and Reason=="not_owned" so callers can distinguish a policy denial from
// a transient backend error.
func CheckFrom(ctx context.Context, chk Checker, p store.Principal, key *store.APIKey, addr string) (Decision, error) {
	// Rule 1: super-admins may send as anything local.
	if p.Flags.Has(store.PrincipalFlagAdmin) && p.Flags.Has(store.PrincipalFlagSuperAdmin) {
		return Decision{Allowed: true}, nil
	}

	// Rule 2: principal must own the address.
	owns, err := chk.PrincipalOwnsAddress(ctx, p, addr)
	if err != nil {
		return Decision{Allowed: false, Reason: ReasonNotOwned}, err
	}
	if !owns {
		return Decision{Allowed: false, Reason: ReasonNotOwned}, nil
	}

	if key == nil {
		return Decision{Allowed: true}, nil
	}

	// Rule 3: per-key address allowlist.
	if len(key.AllowedFromAddresses) > 0 {
		found := false
		for _, a := range key.AllowedFromAddresses {
			if strings.EqualFold(a, addr) {
				found = true
				break
			}
		}
		if !found {
			return Decision{Allowed: false, Reason: ReasonKeyAddressConstraint}, nil
		}
	}

	// Rule 4: per-key domain allowlist.
	if len(key.AllowedFromDomains) > 0 {
		_, domain, _ := splitAddr(addr)
		found := false
		for _, d := range key.AllowedFromDomains {
			if strings.EqualFold(d, domain) {
				found = true
				break
			}
		}
		if !found {
			return Decision{Allowed: false, Reason: ReasonKeyDomainConstraint}, nil
		}
	}

	return Decision{Allowed: true}, nil
}

// CheckSignedIn applies CheckFrom to every account the signed-in
// principal reaches: p itself, then each of its sub-accounts
// (REQ-SUBACCT-02 makes the parent's sign-in the way to them). It serves
// surfaces that name no account, such as SMTP submission. addr follows
// CheckFrom's contract.
func CheckSignedIn(ctx context.Context, meta store.Metadata, p store.Principal, addr string) (Decision, error) {
	chk := StoreChecker{Meta: meta}
	dec, err := CheckFrom(ctx, chk, p, nil, addr)
	if err != nil || dec.Allowed {
		return dec, err
	}
	subs, err := meta.ListSubPrincipals(ctx, p.ID)
	if err != nil {
		return dec, fmt.Errorf("sendpolicy: list sub-accounts: %w", err)
	}
	for _, sub := range subs {
		subDec, err := CheckFrom(ctx, chk, sub, nil, addr)
		if err != nil || subDec.Allowed {
			return subDec, err
		}
	}
	return dec, nil
}

// splitAddr splits "local@domain" into its two parts.  Returns ok==false
// when no '@' is present or when either part is empty.
func splitAddr(addr string) (local, domain string, ok bool) {
	at := strings.LastIndexByte(addr, '@')
	if at <= 0 || at == len(addr)-1 {
		return "", "", false
	}
	return addr[:at], addr[at+1:], true
}

// isNotFound returns true when err wraps store.ErrNotFound.
func isNotFound(err error) bool {
	return errors.Is(err, store.ErrNotFound)
}
