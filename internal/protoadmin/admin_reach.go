package protoadmin

// admin_reach.go decides what an admin may act on (REQ-ADM-307). A
// super-admin acts on everything. A domain operator acts on
//
//   - the objects of the domains it operates (aliases, lists, webhooks,
//     queue items, policies), and
//   - the accounts whose addresses are all in those domains and that hold
//     no right the operator lacks.
//
// Where the rule is applied:
//
//   - a route that names an account as {pid} is checked by requireAuth
//     (gateOtherAccount), whatever its handler does;
//   - server-wide routes are registered with authServer;
//   - every other route checks the object it names, or filters what it
//     lists, with the functions here.
//
// test/e2e/admin_reach_routes_test.go holds every admin route to one of
// these and fails for a route without a decision.
//
// A refusal is the same 403 whether or not the named thing exists.

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/hanshuebner/herold/internal/authz"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
)

// isSuperAdmin reports whether p administers the whole server.
func isSuperAdmin(p store.Principal) bool {
	return p.Flags.Has(store.PrincipalFlagAdmin) && p.Flags.Has(store.PrincipalFlagSuperAdmin)
}

// adminReach is what one admin may act on, as of this request.
type adminReach struct {
	meta   store.Metadata
	now    func() int64
	caller store.Principal
	scope  OperatorScope
	// aliasDomains maps an account to the domains of its unexpired
	// aliases; loaded on first use.
	aliasDomains map[store.PrincipalID][]string
}

func (s *Server) reachOf(ctx context.Context, caller store.Principal) *adminReach {
	return &adminReach{
		meta:   s.store.Meta(),
		now:    func() int64 { return s.clk.Now().UnixMicro() },
		caller: caller,
		scope:  ResolveOperatorScope(ctx, s.store.Meta(), caller),
	}
}

// all reports whether the caller acts on everything.
func (a *adminReach) all() bool { return a.scope.SuperAdmin }

// domain reports whether the caller administers name.
func (a *adminReach) domain(name string) bool {
	if a.all() {
		return true
	}
	for _, d := range a.scope.Domains {
		if strings.EqualFold(d, name) {
			return true
		}
	}
	return false
}

// account reports whether the caller may act on the account pid: its own,
// or one whose addresses are all in the caller's domains and that holds no
// right the caller lacks. An unknown account is out of reach.
func (a *adminReach) account(ctx context.Context, pid store.PrincipalID) (bool, error) {
	if a.all() || pid == a.caller.ID {
		return true, nil
	}
	target, err := a.meta.GetPrincipalByID(ctx, pid)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// A sub-account belongs to its parent (REQ-SUBACCT-01).
	if target.IsSubAccount() {
		return a.account(ctx, target.ParentPrincipalID)
	}
	if isSuperAdmin(target) || !a.domain(emailDomainOf(target.CanonicalEmail)) {
		return false, nil
	}
	if err := a.loadAliases(ctx); err != nil {
		return false, err
	}
	for _, d := range a.aliasDomains[pid] {
		if !a.domain(d) {
			return false, nil
		}
	}
	return a.holdsRightsOf(ctx, pid)
}

// holdsRightsOf reports whether the caller holds every administrative
// right granted to pid. Mailbox grants share mail and are not among them.
func (a *adminReach) holdsRightsOf(ctx context.Context, pid store.PrincipalID) (bool, error) {
	grants, err := a.meta.ListGrantsForPrincipal(ctx, pid)
	if err != nil {
		return false, err
	}
	for _, g := range grants {
		switch g.ResourceKind {
		case store.GrantResourceServer:
			return false, nil
		case store.GrantResourceDomain:
			held, err := authz.Resolve(ctx, a.meta, a.caller,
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
			l, err := a.meta.GetMailingList(ctx, store.MailingListID(id))
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return false, err
			}
			if !a.domain(l.Domain) {
				return false, nil
			}
		}
	}
	return true, nil
}

func (a *adminReach) loadAliases(ctx context.Context) error {
	if a.aliasDomains != nil {
		return nil
	}
	rows, err := a.meta.ListAliases(ctx, "")
	if err != nil {
		return err
	}
	a.aliasDomains = make(map[store.PrincipalID][]string)
	now := a.now()
	for _, al := range rows {
		if al.TargetPrincipal == 0 || (al.ExpiresAt != nil && al.ExpiresAt.UnixMicro() <= now) {
			continue
		}
		a.aliasDomains[al.TargetPrincipal] = append(a.aliasDomains[al.TargetPrincipal], al.Domain)
	}
	return nil
}

// address reports whether the caller may act on the mail address addr: it
// is in a domain of the caller and, when it reaches an account, that
// account is within reach.
func (a *adminReach) address(ctx context.Context, addr string) (bool, error) {
	if a.all() {
		return true, nil
	}
	addr = strings.ToLower(strings.TrimSpace(addr))
	local, domain, ok := strings.Cut(addr, "@")
	if !ok || !a.domain(domain) {
		return false, nil
	}
	var pid store.PrincipalID
	p, err := a.meta.GetPrincipalByEmail(ctx, addr)
	switch {
	case err == nil:
		pid = p.ID
	case errors.Is(err, store.ErrNotFound):
		pid, err = a.meta.ResolveAlias(ctx, local, domain)
		if errors.Is(err, store.ErrNotFound) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
	default:
		return false, err
	}
	return a.account(ctx, pid)
}

// refuseOutOfReach writes the one refusal of this rule (REQ-OPS-86).
func (s *Server) refuseOutOfReach(w http.ResponseWriter, r *http.Request, caller store.Principal) {
	s.loggerFrom(r.Context()).WarnContext(r.Context(), "protoadmin.permission_denied",
		"activity", observe.ActivityAudit,
		"actor_id", caller.ID,
		"method", r.Method,
		"path", r.URL.Path,
		"reason", "outside the caller's administrative rights")
	writeProblem(w, r, http.StatusForbidden, "forbidden",
		"outside your administrative rights", "")
}

// admit writes the refusal or the store error of a reach decision and
// reports whether the request may go on.
func (s *Server) admit(w http.ResponseWriter, r *http.Request, caller store.Principal, ok bool, err error) bool {
	switch {
	case err != nil:
		s.writeStoreError(w, r, err)
		return false
	case !ok:
		s.refuseOutOfReach(w, r, caller)
		return false
	}
	return true
}

func (s *Server) requireAccountReach(w http.ResponseWriter, r *http.Request, caller store.Principal, pid store.PrincipalID) bool {
	ok, err := s.reachOf(r.Context(), caller).account(r.Context(), pid)
	return s.admit(w, r, caller, ok, err)
}

func (s *Server) requireDomainReach(w http.ResponseWriter, r *http.Request, caller store.Principal, domain string) bool {
	return s.admit(w, r, caller, s.reachOf(r.Context(), caller).domain(domain), nil)
}

func (s *Server) requireAddressReach(w http.ResponseWriter, r *http.Request, caller store.Principal, addr string) bool {
	ok, err := s.reachOf(r.Context(), caller).address(r.Context(), addr)
	return s.admit(w, r, caller, ok, err)
}

// requireServerAdmin guards a server-wide route.
func (s *Server) requireServerAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		caller, _ := principalFrom(r.Context())
		if !requireSuperAdmin(w, r, caller) {
			return
		}
		next(w, r)
	}
}
