package protoadmin

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hanshuebner/herold/internal/store"
)

// totpEnrollResponse is the POST /totp/enroll response body.
type totpEnrollResponse struct {
	Secret          string `json:"secret"`
	ProvisioningURI string `json:"provisioning_uri"`
}

func (s *Server) handleTOTPEnroll(w http.ResponseWriter, r *http.Request) {
	pid, ok := parsePID(w, r)
	if !ok {
		return
	}
	caller, _ := principalFrom(r.Context())
	if !requireSelfOrAdmin(w, r, caller, pid) {
		return
	}
	// REQ-SUBACCT-02: "no credential may be set on it" -- refuse to enroll
	// TOTP for a sub-principal id, even for an admin caller.
	if !s.requireNotSubPrincipal(w, r, pid) {
		return
	}
	// An account whose second factor is a provider link adds TOTP only
	// while elevated: enrolling it creates a further way to step up
	// (REQ-AUTH-78).
	if caller.ID == pid && !caller.Flags.Has(store.PrincipalFlagTOTPEnabled) && !s.withOneShotKey(r, caller) {
		if !s.requireSelfServiceElevation(w, r, caller) {
			return
		}
	}
	secret, uri, err := s.dir.EnrollTOTP(r.Context(), pid)
	if err != nil {
		s.writeDirectoryError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, totpEnrollResponse{Secret: secret, ProvisioningURI: uri})
}

type totpConfirmRequest struct {
	Code string `json:"code"`
}

func (s *Server) handleTOTPConfirm(w http.ResponseWriter, r *http.Request) {
	pid, ok := parsePID(w, r)
	if !ok {
		return
	}
	caller, _ := principalFrom(r.Context())
	if !requireSelfOrAdmin(w, r, caller, pid) {
		return
	}
	if caller.ID == pid && !caller.Flags.Has(store.PrincipalFlagTOTPEnabled) && !s.withOneShotKey(r, caller) {
		if !s.requireSelfServiceElevation(w, r, caller) {
			return
		}
	}
	var req totpConfirmRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.Code == "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed",
			"code is required", "")
		return
	}
	if err := s.dir.ConfirmTOTP(r.Context(), pid, req.Code); err != nil {
		s.writeDirectoryError(w, r, err)
		return
	}
	// Consume any one-shot keys owned by this principal.  The bootstrap and
	// recovery paths mint one-shot keys so the operator can reach this
	// endpoint exactly once; after a successful confirm the key must not be
	// reusable (REQ-AUTH-44, re #21).  Failures are logged but do not fail
	// the request: TOTP is already enrolled, so the key's one-shot purpose
	// is fulfilled regardless of whether the cleanup succeeds.
	if _, err := s.store.Meta().DeleteOneShotAPIKeysByPrincipal(r.Context(), pid); err != nil {
		s.loggerFrom(r.Context()).Warn("protoadmin.totp.consume_oneshot_keys",
			"activity", "audit",
			"principal_id", pid,
			"err", err)
	}
	s.appendAudit(r.Context(), "principal.totp.confirm",
		fmt.Sprintf("principal:%d", pid),
		store.OutcomeSuccess, "", nil)
	w.WriteHeader(http.StatusNoContent)
}

type totpDisableRequest struct {
	CurrentPassword string `json:"current_password"`
}

func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	pid, ok := parsePID(w, r)
	if !ok {
		return
	}
	caller, _ := principalFrom(r.Context())
	if !requireSelfOrAdmin(w, r, caller, pid) {
		return
	}
	// Self-service path: gate on TOTP step-up when the caller is disabling
	// their own TOTP and has it enrolled (REQ-AUTH-78, issue #79).
	// Admin-disabling-for-other is not gated here.
	if caller.ID == pid {
		if !s.requireSelfServiceElevation(w, r, caller) {
			return
		}
	}
	var req totpDisableRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.CurrentPassword == "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed",
			"current_password is required", "")
		return
	}
	// Checked before the lock, so that a wrong password costs no other
	// request its turn; DisableTOTP checks it again as it writes.
	if err := s.dir.CheckPassword(r.Context(), pid, req.CurrentPassword); err != nil {
		s.writeDirectoryError(w, r, err)
		return
	}
	if !s.changeSecondFactor(w, r, secondFactorChange{
		action:   "principal.totp.disable",
		subject:  fmt.Sprintf("principal:%d", pid),
		stranded: s.strandedAccount(pid, secondFactorState.onlyTOTP),
		apply: func(ctx context.Context) error {
			return s.dir.DisableTOTP(ctx, pid, req.CurrentPassword)
		},
		writeError: s.writeDirectoryError,
	}) {
		return
	}
	s.appendAudit(r.Context(), "principal.totp.disable",
		fmt.Sprintf("principal:%d", pid),
		store.OutcomeSuccess, "", nil)
	w.WriteHeader(http.StatusNoContent)
}

// withOneShotKey reports whether a one-shot key authenticated the request.
// Only bootstrap and "herold recover" mint such keys, on the server host,
// so that an operator can enrol TOTP for an account that cannot confirm
// otherwise (REQ-AUTH-44).
func (s *Server) withOneShotKey(r *http.Request, caller store.Principal) bool {
	id, ok := authAPIKeyIDFrom(r.Context())
	if !ok {
		return false
	}
	keys, err := s.store.Meta().ListAPIKeysByPrincipal(r.Context(), caller.ID)
	if err != nil {
		return false
	}
	for _, k := range keys {
		if k.ID == id {
			return k.OneShot
		}
	}
	return false
}
