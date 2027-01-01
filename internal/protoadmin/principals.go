package protoadmin

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/hanshuebner/herold/internal/adminreach"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
)

// writeAdminGrantProblemTOTPEnrollmentRequired writes a 409 problem
// detail with totp_enrollment_required=true and an enroll_url scoped
// to the target principal. Used by handlePatchPrincipal when a caller
// tries to add the admin flag to a principal that has no second factor
// (REQ-AUTH-44, issue #12 slice 5).
func writeAdminGrantProblemTOTPEnrollmentRequired(w http.ResponseWriter, _ *http.Request, targetID store.PrincipalID) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":                     "about:blank",
		"title":                    "TOTP enrollment required on grant target",
		"status":                   http.StatusConflict,
		"detail":                   "The target account must enroll TOTP, or be linked to a provider that counts as a second factor, before being granted the admin role.",
		"totp_enrollment_required": true,
		"enroll_url":               fmt.Sprintf("/api/v1/principals/%d/totp/enroll", targetID),
	})
}

// generateRandomPassword returns a 20-character base64url password
// (15 random bytes encoded without padding -- 20 ASCII characters,
// ~120 bits of entropy). Used by handleCreatePrincipal when the
// caller asks the server to mint a password (issue #115); the same
// shape as the bootstrap CLI's helper in internal/admin.
func generateRandomPassword() (string, error) {
	var b [15]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// parsePID reads the {pid} path parameter and returns it as a
// PrincipalID. On failure the caller returns immediately after the
// 400 problem is written.
func parsePID(w http.ResponseWriter, r *http.Request) (store.PrincipalID, bool) {
	raw := r.PathValue("pid")
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || n == 0 {
		writeProblem(w, r, http.StatusBadRequest, "invalid_id",
			"invalid account id", raw)
		return 0, false
	}
	return store.PrincipalID(n), true
}

// createPrincipalRequest is the POST /principals body. Exactly one of
// Password or RandomPassword must be supplied: an explicit password
// from the operator, or a server-generated random password returned
// in the response (issue #115).
type createPrincipalRequest struct {
	Email          string   `json:"email"`
	Password       string   `json:"password,omitempty"`
	RandomPassword bool     `json:"random_password,omitempty"`
	DisplayName    string   `json:"display_name,omitempty"`
	QuotaBytes     int64    `json:"quota_bytes,omitempty"`
	Flags          []string `json:"flags,omitempty"`
}

// createPrincipalResponse wraps the principal DTO with the
// server-generated password, if one was generated. The field is
// returned only when RandomPassword was set on the request, so a
// PATCH or GET never carries it. JSON struct embedding flattens the
// principalDTO fields alongside generated_password.
type createPrincipalResponse struct {
	principalDTO
	GeneratedPassword string `json:"generated_password,omitempty"`
	// TOTPEnrollmentRequired and Notice are set when the request asked
	// for the admin role, which the account does not have yet.
	TOTPEnrollmentRequired bool   `json:"totp_enrollment_required,omitempty"`
	Notice                 string `json:"notice,omitempty"`
}

func (s *Server) handleListPrincipals(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	after := store.PrincipalID(0)
	if raw := r.URL.Query().Get("after"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			writeProblem(w, r, http.StatusBadRequest, "invalid_cursor",
				"cursor is not an account id", raw)
			return
		}
		after = store.PrincipalID(n)
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeProblem(w, r, http.StatusBadRequest, "invalid_limit",
				"limit must be a positive integer", raw)
			return
		}
		if n > 1000 {
			n = 1000
		}
		limit = n
	}
	rows, err := s.principalsInReach(r.Context(), s.reachOf(r.Context(), caller), after, limit)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	items := make([]principalDTO, 0, len(rows))
	for _, p := range rows {
		items = append(items, toPrincipalDTO(p))
	}
	var next *string
	if len(rows) == limit && len(rows) > 0 {
		tok := strconv.FormatUint(uint64(rows[len(rows)-1].ID), 10)
		next = &tok
	}
	writeJSON(w, http.StatusOK, pageDTO[principalDTO]{Items: items, Next: next})
}

// principalsInReach returns up to limit accounts after the cursor that the
// caller of reach may act on.
func (s *Server) principalsInReach(ctx context.Context, reach *adminreach.Reach, after store.PrincipalID, limit int) ([]store.Principal, error) {
	if reach.All() {
		return s.store.Meta().ListPrincipals(ctx, after, limit)
	}
	const page = 500
	var out []store.Principal
	for {
		rows, err := s.store.Meta().ListPrincipals(ctx, after, page)
		if err != nil {
			return nil, err
		}
		for _, p := range rows {
			ok, err := reach.Account(ctx, p.ID)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			if out = append(out, p); len(out) == limit {
				return out, nil
			}
		}
		if len(rows) < page {
			return out, nil
		}
		after = rows[len(rows)-1].ID
	}
}

func (s *Server) handleCreatePrincipal(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	var req createPrincipalRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.Email == "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed",
			"email is required", "")
		return
	}
	if req.Password != "" && req.RandomPassword {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed",
			"password and random_password are mutually exclusive", "")
		return
	}
	if req.Password == "" && !req.RandomPassword {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed",
			"one of password or random_password is required", "")
		return
	}
	if !validDisplayName(w, r, req.DisplayName) {
		return
	}
	password := req.Password
	var generated string
	if req.RandomPassword {
		pw, err := generateRandomPassword()
		if err != nil {
			writeProblem(w, r, http.StatusInternalServerError, "internal_error",
				"generate password: "+err.Error(), "")
			return
		}
		password = pw
		generated = pw
	}
	flags, ok := principalFlagsFromStrings(req.Flags)
	if !ok {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed",
			"unknown flag", "")
		return
	}
	// An operator creates accounts on its domains; creating operators is
	// the super-admin's (REQ-ADM-307).
	// The new account takes the mail of its address, so the address is
	// checked like any other account's.
	if !s.requireAddressReach(w, r, caller, req.Email) {
		return
	}
	// A new account has no second factor, so it is created without the
	// admin role and gets it by a later grant (REQ-AUTH-44).
	adminPending := flags.Has(store.PrincipalFlagAdmin)
	if adminPending {
		if !requireSuperAdmin(w, r, caller) {
			return
		}
		flags &^= store.PrincipalFlagAdmin
	}
	pid, err := s.dir.CreatePrincipal(r.Context(), req.Email, password)
	if err != nil {
		s.writeDirectoryError(w, r, err)
		return
	}
	// Apply optional fields (quota, display name, flags) via a follow-up
	// UpdatePrincipal so the directory layer stays narrow.
	p, err := s.store.Meta().GetPrincipalByID(r.Context(), pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	p.DisplayName = req.DisplayName
	p.QuotaBytes = req.QuotaBytes
	p.Flags |= flags
	if err := s.store.Meta().UpdatePrincipal(r.Context(), p); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	// Mailbox provisioning lives in directory.CreatePrincipal so every
	// principal-creation entry point (admin REST, bootstrap CLI, future
	// OIDC autoprovision) gets the same default set without duplicating
	// the logic. REQ-ADM-MAILBOX-INIT.
	// An operator that creates an account chooses how it signs in.
	s.noteOperatorAccess(r, caller, p.ID)
	s.appendAudit(r.Context(), "principal.create",
		fmt.Sprintf("principal:%d", p.ID),
		store.OutcomeSuccess, "", map[string]string{"email": p.CanonicalEmail})
	w.Header().Set("Location", fmt.Sprintf("/api/v1/principals/%d", p.ID))
	resp := createPrincipalResponse{
		principalDTO:      toPrincipalDTO(p),
		GeneratedPassword: generated,
	}
	if adminPending {
		resp.TOTPEnrollmentRequired = true
		resp.Notice = adminPendingNotice
	}
	writeJSON(w, http.StatusCreated, resp)
}

// adminPendingNotice answers a request to create an admin.
const adminPendingNotice = "The account was created without the admin role. " +
	"Its owner enrols TOTP, or links a provider that counts as a second factor; then grant the admin role."

func (s *Server) handleGetPrincipal(w http.ResponseWriter, r *http.Request) {
	pid, ok := parsePID(w, r)
	if !ok {
		return
	}
	caller, _ := principalFrom(r.Context())
	if !requireSelfOrAdmin(w, r, caller, pid) {
		return
	}
	p, err := s.store.Meta().GetPrincipalByID(r.Context(), pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toPrincipalDTO(p))
}

// patchPrincipalRequest is the partial-update body. Pointer-typed
// fields let a caller distinguish "not present" from "set to zero".
type patchPrincipalRequest struct {
	DisplayName          *string   `json:"display_name,omitempty"`
	QuotaBytes           *int64    `json:"quota_bytes,omitempty"`
	Flags                *[]string `json:"flags,omitempty"`
	SeenAddressesEnabled *bool     `json:"seen_addresses_enabled,omitempty"`
	// SuperAdmin grants or removes the super-admin right; only a
	// super-admin sends it. The flags list leaves the right as it is.
	SuperAdmin *bool `json:"super_admin,omitempty"`
	// ResetAccess confirms the access reset that a gain in rights of an
	// account with operator access takes (rights_gain.go).
	ResetAccess *resetAccessRequest `json:"reset_access,omitempty"`
}

func (s *Server) handlePatchPrincipal(w http.ResponseWriter, r *http.Request) {
	pid, ok := parsePID(w, r)
	if !ok {
		return
	}
	caller, _ := principalFrom(r.Context())
	if !requireSelfOrAdmin(w, r, caller, pid) {
		return
	}
	var req patchPrincipalRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.DisplayName != nil && !validDisplayName(w, r, *req.DisplayName) {
		return
	}
	// Quota and flags are admin operations, on the caller's own account too
	// (REQ-AUTH-74).
	if (req.QuotaBytes != nil || req.Flags != nil || req.SuperAdmin != nil) && caller.Flags.Has(store.PrincipalFlagAdmin) &&
		!s.requireAdminElevation(w, r, caller) {
		return
	}
	p, purgeSeenAddresses, problem, err := s.writePrincipalPatch(r.Context(), caller, pid, req)
	switch {
	case err != nil:
		s.writeStoreError(w, r, err)
		return
	case problem != nil:
		problem(w, r)
		return
	}
	if purgeSeenAddresses {
		if _, err := s.store.Meta().PurgeSeenAddressesByPrincipal(r.Context(), pid); err != nil {
			// Non-fatal: log but don't fail the request. The flag is
			// already persisted; stale rows will not be seeded again.
			s.logger.WarnContext(r.Context(), "seen_addresses: purge failed",
				"activity", observe.ActivityInternal,
				"principal_id", pid, "err", err)
		}
	}
	s.appendAudit(r.Context(), "principal.update",
		fmt.Sprintf("principal:%d", p.ID),
		store.OutcomeSuccess, "", nil)
	writeJSON(w, http.StatusOK, toPrincipalDTO(p))
}

// writePrincipalPatch reads, checks and writes the row of pid under
// secondFactorMu: an admin grant relies on a second factor that no
// concurrent change may remove. It writes no response; problem, when
// non-nil, renders the refusal and nothing was written.
func (s *Server) writePrincipalPatch(ctx context.Context, caller store.Principal, pid store.PrincipalID, req patchPrincipalRequest) (p store.Principal, purgeSeenAddresses bool, problem func(http.ResponseWriter, *http.Request), err error) {
	refuse := func(status int, slug, title string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			writeProblem(w, r, status, slug, title, "")
		}
	}
	s.secondFactorMu.Lock()
	defer s.secondFactorMu.Unlock()
	p, err = s.store.Meta().GetPrincipalByID(ctx, pid)
	if err != nil {
		return p, false, nil, err
	}
	before := p.Flags
	if req.DisplayName != nil {
		p.DisplayName = *req.DisplayName
	}
	if req.QuotaBytes != nil {
		// Only admin may change quota.
		if !caller.Flags.Has(store.PrincipalFlagAdmin) {
			return p, false, refuse(http.StatusForbidden, "forbidden", "only admins may change quota"), nil
		}
		p.QuotaBytes = *req.QuotaBytes
	}
	if req.Flags != nil {
		if !caller.Flags.Has(store.PrincipalFlagAdmin) {
			return p, false, refuse(http.StatusForbidden, "forbidden", "only admins may change flags"), nil
		}
		flags, okFlags := principalFlagsFromStrings(*req.Flags)
		if !okFlags {
			return p, false, refuse(http.StatusBadRequest, "validation_failed", "unknown flag"), nil
		}
		if flags&store.PrincipalFlagAdmin != 0 && !p.Flags.Has(store.PrincipalFlagAdmin) && !isSuperAdmin(caller) {
			return p, false, refuse(http.StatusForbidden, "forbidden", "only a super-admin may grant the admin role"), nil
		}
		// A second factor is mandatory for an admin grant (REQ-AUTH-44,
		// issue #12 slice 5): the admin flag MUST NOT be conferred on a
		// principal that has none, so the grant itself refuses.
		if flags&store.PrincipalFlagAdmin != 0 {
			second, err := s.hasSecondFactor(ctx, p)
			if err != nil {
				return p, false, nil, err
			}
			if !second {
				target := p.ID
				return p, false, func(w http.ResponseWriter, r *http.Request) {
					writeAdminGrantProblemTOTPEnrollmentRequired(w, r, target)
				}, nil
			}
		}
		// Preserve TOTPEnabled and SuperAdmin; clients cannot flip either
		// through this endpoint (TOTP is toggled only by the enroll/
		// confirm/disable flow; SuperAdmin is granted only through the
		// dedicated operator-scope endpoints, REQ-ADM-307, and
		// principalFlagsFromStrings deliberately never sets it from
		// caller-supplied flag names). Without preserving it here, an
		// ordinary flags PATCH that only toggles e.g.
		// ignore_download_limits would silently strip SuperAdmin from an
		// existing super-admin (re #218).
		preserved := p.Flags & (store.PrincipalFlagTOTPEnabled | store.PrincipalFlagSuperAdmin | store.PrincipalFlagOperatorAccess)
		p.Flags = flags | preserved
	}
	if req.SuperAdmin != nil {
		if !isSuperAdmin(caller) {
			return p, false, refuse(http.StatusForbidden, "forbidden", "only a super-admin may change the super-admin right"), nil
		}
		if !*req.SuperAdmin {
			p.Flags &^= store.PrincipalFlagSuperAdmin
		} else {
			// The right includes the admin role, and its second factor
			// (REQ-AUTH-44).
			second, err := s.hasSecondFactor(ctx, p)
			if err != nil {
				return p, false, nil, err
			}
			if !second {
				target := p.ID
				return p, false, func(w http.ResponseWriter, r *http.Request) {
					writeAdminGrantProblemTOTPEnrollmentRequired(w, r, target)
				}, nil
			}
			p.Flags |= store.SuperAdminFlags
		}
	}
	// Removing the admin role removes the super-admin right with it.
	if before.Has(store.PrincipalFlagAdmin) && !p.Flags.Has(store.PrincipalFlagAdmin) {
		p.Flags &^= store.PrincipalFlagSuperAdmin
	}
	// seen_addresses_enabled (REQ-SET-15): any authenticated principal
	// (including self) may flip their own toggle. When flipped to false
	// the server purges all SeenAddress rows for the principal.
	if req.SeenAddressesEnabled != nil {
		if !p.SeenAddressesEnabled && *req.SeenAddressesEnabled {
			// Re-enabling: just flip the flag; history starts fresh.
			p.SeenAddressesEnabled = true
		} else if p.SeenAddressesEnabled && !*req.SeenAddressesEnabled {
			// Disabling: flip and schedule purge after UpdatePrincipal.
			p.SeenAddressesEnabled = false
			purgeSeenAddresses = true
		}
	}
	if p.ID != caller.ID && p.Flags&^before&store.SuperAdminFlags != 0 {
		// The account gains a right from somebody else: its sign-ins end,
		// with an account an operator had access to also what the operator
		// may have set up, all in one transaction (re #634).
		reset := before.Has(store.PrincipalFlagOperatorAccess)
		var removed []removedAccess
		if reset {
			var problem problemFunc
			var err error
			if removed, problem, err = s.prepareAccessReset(ctx, &p, req.ResetAccess); problem != nil || err != nil {
				return p, false, problem, err
			}
		}
		if err := s.store.Meta().GainRights(ctx, store.RightsGain{Principal: p, ResetAccess: reset, Now: s.clk.Now()}); err != nil {
			return p, false, nil, err
		}
		if reset {
			s.auditAccessReset(ctx, p.ID, removed)
		}
		return p, purgeSeenAddresses, nil, nil
	}
	if err := s.store.Meta().UpdatePrincipal(ctx, p); err != nil {
		return p, false, nil, err
	}
	return p, purgeSeenAddresses, nil, nil
}

// maxDisplayNameLen bounds an account's display name, in characters.
const maxDisplayNameLen = 256

// validDisplayName writes a 400 and returns false for a display name that
// is too long.
func validDisplayName(w http.ResponseWriter, r *http.Request, name string) bool {
	if utf8.RuneCountInString(name) <= maxDisplayNameLen {
		return true
	}
	writeProblem(w, r, http.StatusBadRequest, "validation_failed",
		fmt.Sprintf("display_name is limited to %d characters", maxDisplayNameLen), "")
	return false
}

func (s *Server) handleDeletePrincipal(w http.ResponseWriter, r *http.Request) {
	pid, ok := parsePID(w, r)
	if !ok {
		return
	}
	caller, _ := principalFrom(r.Context())
	// DELETE is admin-only, even for self-delete (we refuse self-delete
	// to avoid admins accidentally locking themselves out).
	if !requireAdmin(w, r, caller) {
		return
	}
	if err := s.dir.DeletePrincipal(r.Context(), pid); err != nil {
		s.writeDirectoryError(w, r, err)
		return
	}
	s.appendAudit(r.Context(), "principal.delete",
		fmt.Sprintf("principal:%d", pid),
		store.OutcomeSuccess, "", nil)
	w.WriteHeader(http.StatusNoContent)
}

// setPasswordRequest is the PUT /password body.
type setPasswordRequest struct {
	NewPassword     string `json:"new_password"`
	CurrentPassword string `json:"current_password,omitempty"`
}

func (s *Server) handleSetPassword(w http.ResponseWriter, r *http.Request) {
	pid, ok := parsePID(w, r)
	if !ok {
		return
	}
	caller, _ := principalFrom(r.Context())
	if !requireSelfOrAdmin(w, r, caller, pid) {
		return
	}
	if !s.requireNotSubPrincipal(w, r, pid) {
		return
	}
	var req setPasswordRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.NewPassword == "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed",
			"new_password is required", "")
		return
	}
	isSelf := caller.ID == pid
	isAdmin := caller.Flags.Has(store.PrincipalFlagAdmin)
	// Self-service path: gate on TOTP step-up when the caller is changing
	// their own password and has TOTP enrolled (REQ-AUTH-78, issue #79).
	if isSelf {
		if !s.requireSelfServiceElevation(w, r, caller) {
			return
		}
	}
	if isSelf {
		if req.CurrentPassword == "" {
			writeProblem(w, r, http.StatusBadRequest, "validation_failed",
				"current_password is required for self change", "")
			return
		}
		if err := s.dir.UpdatePassword(r.Context(), pid, req.CurrentPassword, req.NewPassword); err != nil {
			s.writeDirectoryError(w, r, err)
			return
		}
	} else if isAdmin {
		// Admin override: hash and store without re-verifying current.
		if err := s.adminSetPassword(r, pid, req.NewPassword); err != nil {
			s.writeDirectoryError(w, r, err)
			return
		}
	} else {
		writeProblem(w, r, http.StatusForbidden, "forbidden",
			"insufficient privileges", "")
		return
	}
	s.appendAudit(r.Context(), "principal.password.change",
		fmt.Sprintf("principal:%d", pid),
		store.OutcomeSuccess, "", nil)
	w.WriteHeader(http.StatusNoContent)
}

// adminSetPassword bypasses the current-password check. The hash comes
// from directory.HashPassword (Argon2id, STANDARDS.md §9).
func (s *Server) adminSetPassword(r *http.Request, pid store.PrincipalID, newPassword string) error {
	if len(newPassword) < directory.MinPasswordLength {
		return directory.ErrWeakPassword
	}
	p, err := s.store.Meta().GetPrincipalByID(r.Context(), pid)
	if err != nil {
		return err
	}
	hash, err := directory.HashPassword(rand.Reader, newPassword)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	p.PasswordHash = hash
	return s.store.Meta().UpdatePrincipal(r.Context(), p)
}

// writeStoreError maps a store error to an HTTP problem response.
func (s *Server) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrLastSuperAdmin):
		writeLastSuperAdmin(w, r)
	case errors.Is(err, store.ErrNotFound):
		writeProblem(w, r, http.StatusNotFound, "not_found", err.Error(), "")
	case errors.Is(err, store.ErrConflict):
		writeProblem(w, r, http.StatusConflict, "conflict", err.Error(), "")
	case errors.Is(err, store.ErrQuotaExceeded):
		writeProblem(w, r, http.StatusInsufficientStorage, "quota_exceeded", err.Error(), "")
	default:
		s.loggerFrom(r.Context()).Error("protoadmin.store_error",
			"activity", observe.ActivityInternal, "err", err)
		writeProblem(w, r, http.StatusInternalServerError, "internal_error",
			"internal server error", "")
	}
}

// writeDirectoryError maps a directory error (which may wrap a store
// error) to an HTTP problem response.
func (s *Server) writeDirectoryError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrLastSuperAdmin):
		writeLastSuperAdmin(w, r)
	case errors.Is(err, directory.ErrNotFound):
		writeProblem(w, r, http.StatusNotFound, "not_found", err.Error(), "")
	case errors.Is(err, directory.ErrConflict):
		writeProblem(w, r, http.StatusConflict, "conflict", err.Error(), "")
	case errors.Is(err, directory.ErrInvalidEmail):
		writeProblem(w, r, http.StatusBadRequest, "invalid_email", err.Error(), "")
	case errors.Is(err, directory.ErrUnknownDomain):
		writeProblem(w, r, http.StatusBadRequest, "unknown_domain", err.Error(), "")
	case errors.Is(err, directory.ErrWeakPassword):
		writeProblem(w, r, http.StatusBadRequest, "weak_password", err.Error(), "")
	case errors.Is(err, directory.ErrUnauthorized):
		writeProblem(w, r, http.StatusUnauthorized, "unauthorized", err.Error(), "")
	case errors.Is(err, directory.ErrRateLimited):
		writeProblem(w, r, http.StatusTooManyRequests, "rate_limited", err.Error(), "")
	case errors.Is(err, directory.ErrTOTPNotEnrolled):
		writeProblem(w, r, http.StatusBadRequest, "totp_not_enrolled", err.Error(), "")
	case errors.Is(err, directory.ErrTOTPAlreadyEnabled):
		writeProblem(w, r, http.StatusConflict, "totp_already_enabled", err.Error(), "")
	default:
		s.writeStoreError(w, r, err)
	}
}

func writeLastSuperAdmin(w http.ResponseWriter, r *http.Request) {
	writeProblem(w, r, http.StatusConflict, "last_super_admin",
		"the last super-admin must remain: make another account super-admin first", "")
}
