// Package adminreach decides what an admin may act on (REQ-ADM-307). A
// super-admin acts on everything. A domain operator acts on
//
//   - the objects of the domains it operates (aliases, lists, webhooks,
//     queue items, policies), and
//   - the accounts whose addresses are all in those domains and that hold
//     no right the operator lacks, their sub-accounts included.
//
// The admin API applies it to requests, and the webhook dispatcher to the
// mail an operator's webhook may receive.
package adminreach

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/authz"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/store"
)

// IsSuperAdmin reports whether p administers the whole server.
func IsSuperAdmin(p store.Principal) bool {
	return p.Flags.Has(store.PrincipalFlagAdmin) && p.Flags.Has(store.PrincipalFlagSuperAdmin)
}

// Reach is what one account may act on as an admin. It reads the store as it
// decides, so it serves one request or one delivery.
type Reach struct {
	meta    store.Metadata
	now     time.Time
	caller  store.Principal
	all     bool
	domains []string
	// aliasDomains maps an account to the domains of its unexpired
	// aliases; loaded on first use.
	aliasDomains map[store.PrincipalID][]string
}

// New returns the reach of caller. An account that is no admin, or whose
// rights cannot be read, reaches itself only.
func New(ctx context.Context, meta store.Metadata, now time.Time, caller store.Principal) *Reach {
	r := &Reach{meta: meta, now: now, caller: caller}
	if !caller.Flags.Has(store.PrincipalFlagAdmin) || caller.Flags.Has(store.PrincipalFlagDisabled) {
		return r
	}
	lvl, err := authz.Resolve(ctx, meta, caller, authz.Resource{Kind: store.GrantResourceServer})
	if err != nil {
		return r
	}
	if lvl == store.GrantLevelSuperadmin {
		r.all = true
		return r
	}
	if domains, err := authz.OperatorDomains(ctx, meta, caller); err == nil {
		r.domains = domains
	}
	return r
}

// All reports whether the caller acts on everything.
func (r *Reach) All() bool { return r.all }

// Domains returns the domains an operator administers; empty for a
// super-admin.
func (r *Reach) Domains() []string { return append([]string{}, r.domains...) }

// Domain reports whether the caller administers name.
func (r *Reach) Domain(name string) bool {
	if r.all {
		return true
	}
	for _, d := range r.domains {
		if strings.EqualFold(d, name) {
			return true
		}
	}
	return false
}

// Account reports whether the caller may act on the account pid: its own,
// or one whose addresses are all in the caller's domains and that holds no
// right the caller lacks. A sub-account is reached through its parent
// (REQ-SUBACCT-01), whose addresses and rights include those of every
// sub-account. An unknown account is out of reach.
func (r *Reach) Account(ctx context.Context, pid store.PrincipalID) (bool, error) {
	if r.all || pid == r.caller.ID {
		return true, nil
	}
	target, err := r.meta.GetPrincipalByID(ctx, pid)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if target.IsSubAccount() {
		return r.Account(ctx, target.ParentPrincipalID)
	}
	if IsSuperAdmin(target) || !r.Domain(domainOf(target.CanonicalEmail)) {
		return false, nil
	}
	if ok, err := r.holds(ctx, target.ID); err != nil || !ok {
		return false, err
	}
	subs, err := r.meta.ListSubPrincipals(ctx, target.ID)
	if err != nil {
		return false, err
	}
	for _, sub := range subs {
		// A sub-account's own address counts when this server hosts its
		// domain; an address hosted elsewhere belongs to no operator.
		d := domainOf(sub.CanonicalEmail)
		if !r.Domain(d) {
			hosted, err := r.hosted(ctx, d)
			if err != nil || hosted {
				return false, err
			}
		}
		if ok, err := r.holds(ctx, sub.ID); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// holds reports whether the aliases and rights of the account pid all lie
// within the caller's.
func (r *Reach) holds(ctx context.Context, pid store.PrincipalID) (bool, error) {
	if err := r.loadAliases(ctx); err != nil {
		return false, err
	}
	for _, d := range r.aliasDomains[pid] {
		if !r.Domain(d) {
			return false, nil
		}
	}
	return r.holdsRightsOf(ctx, pid)
}

func (r *Reach) hosted(ctx context.Context, domain string) (bool, error) {
	d, err := r.meta.GetDomain(ctx, domain)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return d.IsLocal, nil
}

// holdsRightsOf reports whether the caller holds every administrative
// right granted to pid. Mailbox grants share mail and are not among them.
func (r *Reach) holdsRightsOf(ctx context.Context, pid store.PrincipalID) (bool, error) {
	grants, err := r.meta.ListGrantsForPrincipal(ctx, pid)
	if err != nil {
		return false, err
	}
	for _, g := range grants {
		switch g.ResourceKind {
		case store.GrantResourceServer:
			return false, nil
		case store.GrantResourceDomain:
			held, err := authz.Resolve(ctx, r.meta, r.caller,
				authz.Resource{Kind: g.ResourceKind, ID: g.ResourceID})
			if err != nil {
				return false, err
			}
			if !authz.AtLeast(g.ResourceKind, held, g.Level) {
				return false, nil
			}
		case store.GrantResourceList:
			id, err := strconv.ParseUint(g.ResourceID, 10, 64)
			if err != nil {
				return false, nil
			}
			l, err := r.meta.GetMailingList(ctx, store.MailingListID(id))
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return false, err
			}
			if !r.Domain(l.Domain) {
				return false, nil
			}
		}
	}
	return true, nil
}

func (r *Reach) loadAliases(ctx context.Context) error {
	if r.aliasDomains != nil {
		return nil
	}
	rows, err := r.meta.ListAliases(ctx, "")
	if err != nil {
		return err
	}
	r.aliasDomains = make(map[store.PrincipalID][]string)
	for _, al := range rows {
		if al.TargetPrincipal == 0 || (al.ExpiresAt != nil && !al.ExpiresAt.After(r.now)) {
			continue
		}
		r.aliasDomains[al.TargetPrincipal] = append(r.aliasDomains[al.TargetPrincipal], al.Domain)
	}
	return nil
}

// Address reports whether the caller may act on the mail address addr: it
// is in a domain of the caller, and every account that mail for it reaches
// is within reach. The address is read as account creation reads it, and
// looked up as delivery does: the account or alias of the address; failing
// that, that of the address without its +tag, and the domain's catch-all.
// A catch-all ("*") takes mail of any address of its domain, plus addresses
// included, so it takes reach over every account that has one there.
func (r *Reach) Address(ctx context.Context, addr string) (bool, error) {
	if r.all {
		return true, nil
	}
	canon, err := directory.CanonicalEmail(addr)
	if err != nil {
		canon = strings.ToLower(strings.TrimSpace(addr))
	}
	at := strings.LastIndexByte(canon, '@')
	if at < 0 || !r.Domain(canon[at+1:]) {
		return false, nil
	}
	local, domain := canon[:at], canon[at+1:]
	if local == "*" {
		return r.everyAddressOf(ctx, domain)
	}
	pid, found, err := r.holder(ctx, local, domain)
	if err != nil {
		return false, err
	}
	if found {
		return r.Account(ctx, pid)
	}
	others := []string{"*"}
	if base, _, tagged := strings.Cut(local, "+"); tagged && base != "" {
		others = append(others, base)
	}
	for _, other := range others {
		pid, found, err := r.holder(ctx, other, domain)
		if err != nil {
			return false, err
		}
		if found {
			if ok, err := r.Account(ctx, pid); err != nil || !ok {
				return false, err
			}
		}
	}
	return true, nil
}

// holder returns the account of local@domain, by its own address or alias.
func (r *Reach) holder(ctx context.Context, local, domain string) (store.PrincipalID, bool, error) {
	p, err := r.meta.GetPrincipalByEmail(ctx, local+"@"+domain)
	if err == nil {
		return p.ID, true, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return 0, false, err
	}
	pid, err := r.meta.ResolveAlias(ctx, local, domain)
	if errors.Is(err, store.ErrNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return pid, true, nil
}

// everyAddressOf reports whether every account with an address in domain is
// within reach.
func (r *Reach) everyAddressOf(ctx context.Context, domain string) (bool, error) {
	if err := r.loadAliases(ctx); err != nil {
		return false, err
	}
	var holders []store.PrincipalID
	for pid, domains := range r.aliasDomains {
		for _, d := range domains {
			if strings.EqualFold(d, domain) {
				holders = append(holders, pid)
				break
			}
		}
	}
	const page = 500
	var after store.PrincipalID
	for {
		rows, err := r.meta.ListPrincipals(ctx, after, page)
		if err != nil {
			return false, err
		}
		for _, p := range rows {
			if domainOf(p.CanonicalEmail) == domain {
				holders = append(holders, p.ID)
			}
			after = p.ID
		}
		if len(rows) < page {
			break
		}
	}
	for _, pid := range holders {
		if ok, err := r.Account(ctx, pid); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// Webhook reports whether the caller may administer h.
func (r *Reach) Webhook(ctx context.Context, h store.Webhook) (bool, error) {
	if r.all {
		return true, nil
	}
	if h.OwnerKind == store.WebhookOwnerPrincipal {
		pid, err := strconv.ParseUint(h.OwnerID, 10, 64)
		if err != nil {
			return r.Address(ctx, h.OwnerID)
		}
		return r.Account(ctx, store.PrincipalID(pid))
	}
	if strings.Contains(h.OwnerID, "@") {
		return r.Address(ctx, h.OwnerID)
	}
	return r.Domain(h.OwnerID), nil
}

func domainOf(addr string) string {
	_, d, _ := strings.Cut(addr, "@")
	return strings.ToLower(d)
}
