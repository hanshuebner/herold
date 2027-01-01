package protoadmin

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/hanshuebner/herold/internal/auth"
	"github.com/hanshuebner/herold/internal/store"
)

type createAPIKeyRequest struct {
	Label string `json:"label"`
	// Scope is the closed-enum scope set the key grants
	// (REQ-AUTH-SCOPE-04). Defaults to ["mail.send"] when omitted.
	// Admin scope requires AllowAdminScope == true on the request.
	Scope []string `json:"scope,omitempty"`
	// AllowAdminScope is the explicit acknowledgement required when
	// Scope contains "admin"; the CLI mirror is --allow-admin-scope
	// (REQ-AUTH-SCOPE-04). Cookies are the recommended path for
	// human admin access.
	AllowAdminScope bool `json:"allow_admin_scope,omitempty"`
}

// createAPIKeyResponse is returned exactly once on creation. Future GETs
// against this key do NOT expose the plaintext.
type createAPIKeyResponse struct {
	ID          uint64   `json:"id"`
	PrincipalID uint64   `json:"principal_id"`
	Label       string   `json:"label"`
	Key         string   `json:"key"`
	CreatedAt   string   `json:"created_at"`
	Scope       []string `json:"scope"`
}

// generateAPIKey returns a new plaintext key and its SHA-256 hash.
// The plaintext has the "hk_" prefix so operators can identify leaked
// tokens by substring grep.
func generateAPIKey() (plaintext, hash string, err error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", fmt.Errorf("rand: %w", err)
	}
	plaintext = APIKeyPrefix + base64.RawURLEncoding.EncodeToString(b[:])
	return plaintext, HashAPIKey(plaintext), nil
}

func (s *Server) handleListPrincipalAPIKeys(w http.ResponseWriter, r *http.Request) {
	pid, ok := parsePID(w, r)
	if !ok {
		return
	}
	caller, _ := principalFrom(r.Context())
	// Admin required per spec (GET /principals/{pid}/api-keys is the
	// admin path). Self uses GET /api-keys.
	if !requireAdmin(w, r, caller) {
		return
	}
	rows, err := s.store.Meta().ListAPIKeysByPrincipal(r.Context(), pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	items := make([]apiKeyDTO, 0, len(rows))
	for _, k := range rows {
		items = append(items, toAPIKeyDTO(k))
	}
	writeJSON(w, http.StatusOK, pageDTO[apiKeyDTO]{Items: items, Next: nil})
}

func (s *Server) handleListOwnAPIKeys(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	rows, err := s.store.Meta().ListAPIKeysByPrincipal(r.Context(), caller.ID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	items := make([]apiKeyDTO, 0, len(rows))
	for _, k := range rows {
		items = append(items, toAPIKeyDTO(k))
	}
	writeJSON(w, http.StatusOK, pageDTO[apiKeyDTO]{Items: items, Next: nil})
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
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
	// Self-service path: gate on TOTP step-up when the caller is creating
	// their own key and has TOTP enrolled (REQ-AUTH-78, issue #79).
	// Admin-creating-for-other is not gated here.
	if caller.ID == pid {
		if !s.requireSelfServiceElevation(w, r, caller) {
			return
		}
	}
	var req createAPIKeyRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.Label == "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed",
			"label is required", "")
		return
	}
	scopes, err := resolveAPIKeyScope(req.Scope, req.AllowAdminScope)
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed", err.Error(), "")
		return
	}
	// A key carries no right its creator lacks: admin scope is an
	// admin's to hand out, and a bug-reports key reads the reports of
	// every account (REQ-ADM-324).
	if slices.Contains(scopes, auth.ScopeAdmin) && !requireAdmin(w, r, caller) {
		return
	}
	if slices.Contains(scopes, auth.ScopeBugReports) && !requireSuperAdmin(w, r, caller) {
		return
	}
	// Invariant: resolveAPIKeyScope never returns an empty set (it defaults
	// to [mail.send] for an empty input), but guard here so a refactor
	// cannot accidentally store "[]" in scope_json, which parseAPIKeyScope
	// would read back as ScopeMailSend rather than the intended scope
	// (B-3 defence-in-depth).
	if len(scopes) == 0 {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed",
			"scope must not be empty", "")
		return
	}
	scopeJSON, err := json.Marshal(scopes)
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "internal_error", "failed to encode scope", "")
		return
	}
	var maker store.PrincipalID
	if caller.ID != pid && !isSuperAdmin(caller) {
		maker = caller.ID
	}
	key := store.APIKey{CreatedBy: maker, PrincipalID: pid, Name: req.Label, ScopeJSON: string(scopeJSON)}
	if !s.boundByIssuer(w, r, scopes, &key) {
		return
	}
	plaintext, hash, err := generateAPIKey()
	if err != nil {
		s.loggerFrom(r.Context()).Error("protoadmin.api_key.generate", "err", err)
		writeProblem(w, r, http.StatusInternalServerError, "internal_error",
			"failed to generate key", "")
		return
	}
	key.Hash = hash
	inserted, err := s.store.Meta().InsertAPIKey(r.Context(), key)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.appendAudit(r.Context(), "apikey.create",
		fmt.Sprintf("apikey:%d", inserted.ID),
		store.OutcomeSuccess, "", map[string]string{
			"label":        req.Label,
			"principal_id": strconv.FormatUint(uint64(pid), 10),
			"scope":        string(scopeJSON),
		})
	w.Header().Set("Location", fmt.Sprintf("/api/v1/api-keys/%d", inserted.ID))
	scopeStrs := make([]string, 0, len(scopes))
	for _, sc := range scopes {
		scopeStrs = append(scopeStrs, string(sc))
	}
	writeJSON(w, http.StatusCreated, createAPIKeyResponse{
		ID:          uint64(inserted.ID),
		PrincipalID: uint64(pid),
		Label:       req.Label,
		Key:         plaintext,
		CreatedAt:   inserted.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
		Scope:       scopeStrs,
	})
}

// boundByIssuer holds a new key to the credential that asks for it. A key
// made with a key has at most its scopes, its maker and its end (REQ-AUTH-
// SCOPE-04, re #639); the admin scope covers every other one. It writes
// the response of a refusal.
func (s *Server) boundByIssuer(w http.ResponseWriter, r *http.Request, scopes []auth.Scope, key *store.APIKey) bool {
	id, ok := authAPIKeyIDFrom(r.Context())
	if !ok {
		key.IssuedBySession = s.sessionIDFromRequest(r)
		return true
	}
	issuer, err := s.store.Meta().GetAPIKeyByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, r, err)
		return false
	}
	held := parseAPIKeyScope(issuer.ScopeJSON)
	if !held.Has(auth.ScopeAdmin) {
		for _, sc := range scopes {
			if !held.Has(sc) {
				writeProblem(w, r, http.StatusForbidden, "forbidden",
					"a key gets at most the scopes of the key that creates it", "")
				return false
			}
		}
	}
	if issuer.CreatedBy != 0 {
		key.CreatedBy = issuer.CreatedBy
	}
	key.ExpiresAt = issuer.ExpiresAt
	key.IssuedByKey = issuer.ID
	return true
}

// resolveAPIKeyScope validates the operator-supplied scope list per
// REQ-AUTH-SCOPE-04: empty scope falls back to [mail.send]; admin scope
// requires the AllowAdminScope acknowledgement; unknown values are
// rejected.
func resolveAPIKeyScope(raw []string, allowAdmin bool) ([]auth.Scope, error) {
	if len(raw) == 0 {
		return []auth.Scope{auth.ScopeMailSend}, nil
	}
	out := make([]auth.Scope, 0, len(raw))
	seen := make(map[auth.Scope]struct{}, len(raw))
	hasAdmin := false
	for _, r := range raw {
		sc, err := auth.ParseScope(r)
		if err != nil {
			return nil, fmt.Errorf("scope %q: %w", r, err)
		}
		if _, dup := seen[sc]; dup {
			continue
		}
		seen[sc] = struct{}{}
		if sc == auth.ScopeAdmin {
			hasAdmin = true
		}
		out = append(out, sc)
	}
	if hasAdmin && !allowAdmin {
		return nil, errors.New("scope contains admin; set allow_admin_scope=true to acknowledge (cookies recommended for human admin access)")
	}
	// Canonical ordering for deterministic JSON.
	canonical := make([]auth.Scope, 0, len(out))
	for _, c := range auth.AllScopes {
		if _, ok := seen[c]; ok {
			canonical = append(canonical, c)
		}
	}
	return canonical, nil
}

func (s *Server) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	raw := r.PathValue("id")
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || n == 0 {
		writeProblem(w, r, http.StatusBadRequest, "invalid_id",
			"api key id must be a positive integer", raw)
		return
	}
	// Load the key to resolve its owner.
	key, err := s.store.Meta().GetAPIKeyByID(r.Context(), store.APIKeyID(n))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.writeStoreError(w, r, err)
		return
	}
	found := err == nil
	if !found || key.PrincipalID != caller.ID {
		if !caller.Flags.Has(store.PrincipalFlagAdmin) {
			// 404 rather than 403 so non-admins cannot enumerate key ids
			// by probing for 403s.
			writeProblem(w, r, http.StatusNotFound, "not_found",
				"api key not found", "")
			return
		}
		// Another account's key is an admin operation (REQ-AUTH-74),
		// within the admin's reach (REQ-ADM-307). key is zero when there
		// is no such key, which is in a super-admin's reach alone.
		if !s.requireAdminElevation(w, r, caller) || !s.requireAccountReach(w, r, caller, key.PrincipalID) {
			return
		}
	}
	if err := s.store.Meta().DeleteAPIKey(r.Context(), store.APIKeyID(n)); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.appendAudit(r.Context(), "apikey.delete",
		fmt.Sprintf("apikey:%d", n),
		store.OutcomeSuccess, "", nil)
	w.WriteHeader(http.StatusNoContent)
}
