package protoadmin

// admin_reach.go applies the rule of internal/adminreach to requests.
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
	"fmt"
	"net/http"

	"github.com/hanshuebner/herold/internal/adminreach"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
)

func isSuperAdmin(p store.Principal) bool { return adminreach.IsSuperAdmin(p) }

func (s *Server) reachOf(ctx context.Context, caller store.Principal) *adminreach.Reach {
	return adminreach.New(ctx, s.store.Meta(), s.clk.Now(), caller)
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
	ok, err := s.reachOf(r.Context(), caller).Account(r.Context(), pid)
	return s.admit(w, r, caller, ok, err)
}

func (s *Server) requireDomainReach(w http.ResponseWriter, r *http.Request, caller store.Principal, domain string) bool {
	return s.admit(w, r, caller, s.reachOf(r.Context(), caller).Domain(domain), nil)
}

func (s *Server) requireAddressReach(w http.ResponseWriter, r *http.Request, caller store.Principal, addr string) bool {
	ok, err := s.reachOf(r.Context(), caller).Address(r.Context(), addr)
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

// noteOperatorAccess records that caller, who is no super-admin, changes
// something on the account pid. A later gain in rights of that account then
// resets its access (rights_gain.go). The caller's own account and its
// sub-accounts are left as they are. A failure is logged and left to the
// request that caused it.
func (s *Server) noteOperatorAccess(r *http.Request, caller store.Principal, pid store.PrincipalID) {
	if isSuperAdmin(caller) || pid == caller.ID {
		return
	}
	// The change is made when this runs, so a client that leaves does not
	// cancel the record of it.
	ctx := context.WithoutCancel(r.Context())
	target, err := s.store.Meta().GetPrincipalByID(ctx, pid)
	if errors.Is(err, store.ErrNotFound) {
		return
	}
	if err == nil && target.ParentPrincipalID != caller.ID && !target.Flags.Has(store.PrincipalFlagOperatorAccess) {
		if err = s.store.Meta().MarkOperatorAccess(ctx, pid); err == nil {
			s.appendAudit(ctx, "principal.operator_access", fmt.Sprintf("principal:%d", pid),
				store.OutcomeSuccess, "a domain operator changed the account; its next gain in rights resets its access",
				map[string]string{"request": r.Method + " " + r.URL.Path})
		}
	}
	if err != nil {
		s.loggerFrom(ctx).ErrorContext(ctx, "protoadmin.mark_operator_access",
			"activity", observe.ActivityInternal, "principal_id", pid, "err", err)
	}
}

// markingWriter runs mark once, before the response of a request that was
// not refused (a 4xx status changes nothing).
type markingWriter struct {
	http.ResponseWriter
	mark    func()
	settled bool
}

func (w *markingWriter) settle(status int) {
	if w.settled {
		return
	}
	w.settled = true
	if status < http.StatusBadRequest || status >= http.StatusInternalServerError {
		w.mark()
	}
}

func (w *markingWriter) WriteHeader(status int) {
	w.settle(status)
	w.ResponseWriter.WriteHeader(status)
}

func (w *markingWriter) Write(b []byte) (int, error) {
	w.settle(http.StatusOK)
	return w.ResponseWriter.Write(b)
}

// Unwrap gives http.ResponseController the underlying writer.
func (w *markingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
