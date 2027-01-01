package admin

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/maillist"
	"github.com/hanshuebner/herold/internal/srs"
	"github.com/hanshuebner/herold/internal/store"
)

// maxAliasHops bounds how many external-target aliases and SRS layers one
// queued recipient is followed through (REQ-FLOW-100).
const maxAliasHops = 10

// recipientKind says where a queued recipient is delivered.
type recipientKind int

const (
	// recipientExternal is an address outside the hosted domains.
	recipientExternal recipientKind = iota
	// recipientPrincipal is a mailbox on this server.
	recipientPrincipal
	// recipientUndeliverable is a hosted address that leads nowhere.
	recipientUndeliverable
	// recipientListBounce is the VERP bounce address of a hosted list.
	recipientListBounce
	// recipientList is the posting address of a hosted list.
	recipientList
)

// queuedRecipient is the resolution of one queued forward-path.
type queuedRecipient struct {
	kind recipientKind
	// addr is the address delivery goes to: the recipient itself, the
	// last external-alias target followed, or the sender an SRS
	// return-path encodes.
	addr string
	// pid is set for recipientPrincipal.
	pid directory.PrincipalID
	// viaAlias says at least one external-target alias was followed.
	viaAlias bool
	// detail describes a recipientUndeliverable result.
	detail string
	// list is set for recipientList and recipientListBounce, token for
	// the latter; the token is unverified.
	list  store.MailingList
	token string
}

// resolveQueuedRecipient resolves rcpt the way inbound RCPT TO does: a
// list bounce or posting address first, then a principal or internal alias, then an
// SRS return-path (the failure
// notice for a forwarded message is addressed to one), then an
// external-target alias. A target or decoded sender in a hosted domain is
// resolved again, up to maxAliasHops. A non-nil error is a transient
// lookup failure.
func resolveQueuedRecipient(ctx context.Context, meta store.Metadata, dir addressResolver, clk clock.Clock, rcpt string) (queuedRecipient, error) {
	res := queuedRecipient{addr: rcpt}
	seen := make(map[string]bool)
	for hops := 0; ; hops++ {
		rawLocal, dom := splitEmailAddr(res.addr)
		local, dom := strings.ToLower(rawLocal), strings.ToLower(dom)
		if dom == "" {
			res.kind = recipientExternal
			return res, nil
		}
		domRow, err := meta.GetDomain(ctx, dom)
		if errors.Is(err, store.ErrNotFound) || (err == nil && !domRow.IsLocal) {
			res.kind = recipientExternal
			return res, nil
		}
		if err != nil {
			return res, fmt.Errorf("domain lookup: %w", err)
		}
		ml, token, err := maillist.LookupBounceAddress(ctx, meta, rawLocal, dom)
		if err == nil {
			res.kind, res.list, res.token = recipientListBounce, ml, token
			return res, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return res, fmt.Errorf("mailing-list lookup: %w", err)
		}
		// The posting address comes ahead of the directory, which would
		// resolve it to the list's group principal (REQ-MLIST-10).
		ml, err = meta.GetMailingListByPostingAddress(ctx, local+"@"+dom)
		if err == nil {
			res.kind, res.list = recipientList, ml
			return res, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return res, fmt.Errorf("mailing-list lookup: %w", err)
		}
		pid, err := dir.ResolveAddress(ctx, local, dom)
		if err == nil {
			// An alias or catch-all to a list's group principal is the
			// list (REQ-MLIST-10).
			ml, isList, lerr := maillist.ListOfPrincipal(ctx, meta, pid)
			if lerr != nil {
				return res, lerr
			}
			if isList {
				res.kind, res.list = recipientList, ml
				return res, nil
			}
			res.kind, res.pid = recipientPrincipal, pid
			return res, nil
		}
		if !errors.Is(err, directory.ErrNotFound) {
			return res, fmt.Errorf("directory lookup: %w", err)
		}
		if srs.IsSRSAddress(rawLocal) {
			_, secrets, err := srs.Secrets(ctx, meta, rand.Reader)
			if err != nil {
				return res, fmt.Errorf("srs secrets: %w", err)
			}
			decLocal, decDomain, err := srs.Decode(secrets, clk.Now(), srs.MaxAgeDefault, rawLocal)
			if err != nil || hops >= maxAliasHops {
				res.kind, res.detail = recipientUndeliverable, "no such recipient on this server"
				return res, nil
			}
			res.addr = decLocal + "@" + decDomain
			continue
		}
		target, err := dir.ResolveExternalAlias(ctx, local, dom)
		if errors.Is(err, directory.ErrNotFound) {
			res.kind, res.detail = recipientUndeliverable, "no such recipient on this server"
			return res, nil
		}
		if err != nil {
			return res, fmt.Errorf("directory lookup: %w", err)
		}
		key := local + "@" + dom
		if seen[key] || hops >= maxAliasHops {
			res.kind, res.detail = recipientUndeliverable, "alias loop or chain too long on this server"
			return res, nil
		}
		seen[key] = true
		res.addr, res.viaAlias = target, true
	}
}

// forwardingMailFrom returns the reverse-path for a queued message that
// an external-target alias of aliasDomain sends on. The null sender and
// addresses in hosted domains (a local submitter, a list bounce address,
// an SRS address from a Sieve redirect) pass SPF at the target and
// receive their own bounces, so they stay. Any other sender is
// SRS-rewritten into aliasDomain.
func forwardingMailFrom(ctx context.Context, meta store.Metadata, clk clock.Clock, mailFrom, aliasDomain string) (string, error) {
	local, dom := splitEmailAddr(mailFrom)
	if dom == "" {
		return mailFrom, nil
	}
	domRow, err := meta.GetDomain(ctx, strings.ToLower(dom))
	if err == nil && domRow.IsLocal {
		return mailFrom, nil
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", fmt.Errorf("domain lookup: %w", err)
	}
	secret, _, err := srs.Secrets(ctx, meta, rand.Reader)
	if err != nil {
		return "", fmt.Errorf("srs secrets: %w", err)
	}
	return srs.Wrap(secret, clk.Now(), local, dom) + "@" + strings.ToLower(aliasDomain), nil
}
