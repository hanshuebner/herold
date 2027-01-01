package protoadmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

// createAliasRequest accepts exactly one of TargetPrincipalID (the
// pre-existing internal-target shape) or TargetAddress, an external
// email address the alias forwards inbound mail to (re #181).
type createAliasRequest struct {
	LocalPart         string     `json:"local"`
	Domain            string     `json:"domain"`
	TargetPrincipalID uint64     `json:"target_principal_id,omitempty"`
	TargetAddress     string     `json:"target_address,omitempty"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
}

func (s *Server) handleListAliases(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	domain := r.URL.Query().Get("domain")
	rows, err := s.store.Meta().ListAliases(r.Context(), domain)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	reach := s.reachOf(r.Context(), caller)
	rows = slices.DeleteFunc(rows, func(a store.Alias) bool { return !reach.Domain(a.Domain) })
	items, err := s.aliasDTOs(r.Context(), rows...)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, pageDTO[aliasDTO]{Items: items, Next: nil})
}

// aliasDTOs renders alias rows, resolving the addresses of all target
// accounts with one store call.
func (s *Server) aliasDTOs(ctx context.Context, rows ...store.Alias) ([]aliasDTO, error) {
	ids := make([]store.PrincipalID, 0, len(rows))
	for _, a := range rows {
		if a.TargetPrincipal != 0 {
			ids = append(ids, a.TargetPrincipal)
		}
	}
	emails, err := s.store.Meta().GetCanonicalEmails(ctx, ids)
	if err != nil {
		return nil, err
	}
	items := make([]aliasDTO, 0, len(rows))
	for _, a := range rows {
		dto := toAliasDTO(a)
		dto.TargetEmail = emails[a.TargetPrincipal]
		items = append(items, dto)
	}
	return items, nil
}

// writeAlias answers with the alias object of one row.
func (s *Server) writeAlias(w http.ResponseWriter, r *http.Request, status int, a store.Alias) {
	items, err := s.aliasDTOs(r.Context(), a)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, status, items[0])
}

// checkAliasTarget validates the one target of an alias being created or
// changed and returns the external address in its stored form. It writes
// the problem response and returns false on refusal.
func (s *Server) checkAliasTarget(w http.ResponseWriter, r *http.Request, pid store.PrincipalID, address string) (string, bool) {
	refuse := func(title string) (string, bool) {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed", title, "")
		return "", false
	}
	if address == "" {
		if _, err := s.store.Meta().GetPrincipalByID(r.Context(), pid); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return refuse("the target account does not exist")
			}
			s.writeStoreError(w, r, err)
			return "", false
		}
		return "", true
	}
	addr, err := mail.ParseAddress(address)
	if err != nil {
		return refuse("target_address is not a valid email address")
	}
	address = strings.ToLower(addr.Address)
	// A target on a domain this deployment serves is an operator mistake
	// (a typo or a not-yet-created account): the outbound queue cannot
	// deliver mail for a local domain to the outside (re #181).
	if _, atDomain, ok := strings.Cut(address, "@"); ok {
		if d, derr := s.store.Meta().GetDomain(r.Context(), atDomain); derr == nil && d.IsLocal {
			return refuse("target_address is on a locally hosted domain; choose an account as the target for a local address")
		}
	}
	return address, true
}

func (s *Server) handleCreateAlias(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	var req createAliasRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	targetAddress := strings.TrimSpace(req.TargetAddress)
	hasPrincipal := req.TargetPrincipalID != 0
	hasAddress := targetAddress != ""
	if req.LocalPart == "" || req.Domain == "" || hasPrincipal == hasAddress {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed",
			"local and domain are required, and exactly one of target_principal_id / target_address must be set", "")
		return
	}
	// An operator creates an alias in its domains, at an address that
	// delivers to no account out of reach, for an account in reach or an
	// external address.
	if !s.requireAddressReach(w, r, caller, req.LocalPart+"@"+req.Domain) {
		return
	}
	if req.TargetPrincipalID != 0 &&
		!s.requireAccountReach(w, r, caller, store.PrincipalID(req.TargetPrincipalID)) {
		return
	}
	targetAddress, ok := s.checkAliasTarget(w, r, store.PrincipalID(req.TargetPrincipalID), targetAddress)
	if !ok {
		return
	}
	a, err := s.store.Meta().InsertAlias(r.Context(), store.Alias{
		LocalPart:       req.LocalPart,
		Domain:          req.Domain,
		TargetPrincipal: store.PrincipalID(req.TargetPrincipalID),
		TargetAddress:   targetAddress,
		ExpiresAt:       req.ExpiresAt,
	})
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	auditMeta := map[string]string{
		"address": a.LocalPart + "@" + a.Domain,
	}
	if a.TargetAddress != "" {
		auditMeta["target_address"] = a.TargetAddress
	} else {
		auditMeta["target_id"] = strconv.FormatUint(uint64(a.TargetPrincipal), 10)
	}
	s.appendAuditDomain(r.Context(), "alias.create",
		fmt.Sprintf("alias:%d", a.ID),
		store.OutcomeSuccess, "", auditMeta, a.Domain)
	w.Header().Set("Location", fmt.Sprintf("/api/v1/aliases/%d", a.ID))
	s.writeAlias(w, r, http.StatusCreated, a)
}

// updateAliasRequest is the PATCH body. Raw messages tell an absent
// field (unchanged) from an explicit null (clears expires_at).
type updateAliasRequest struct {
	LocalPart         json.RawMessage `json:"local"`
	Domain            json.RawMessage `json:"domain"`
	TargetPrincipalID json.RawMessage `json:"target_principal_id"`
	TargetAddress     json.RawMessage `json:"target_address"`
	ExpiresAt         json.RawMessage `json:"expires_at"`
}

func (s *Server) handleUpdateAlias(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	id, ok := parseAliasID(w, r)
	if !ok {
		return
	}
	before, ok := s.aliasInReach(w, r, caller, id)
	if !ok {
		return
	}
	refuse := func(title string) {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed", title, "")
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "invalid_body",
			"request body could not be read", err.Error())
		return
	}
	if len(bytes.TrimSpace(body)) == 0 {
		refuse("nothing to change")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	var req updateAliasRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.LocalPart != nil || req.Domain != nil {
		refuse("local and domain of an alias cannot be changed")
		return
	}
	if req.TargetPrincipalID != nil && req.TargetAddress != nil {
		refuse("set one target: an account or an external address")
		return
	}
	if req.TargetPrincipalID == nil && req.TargetAddress == nil && req.ExpiresAt == nil {
		refuse("nothing to change")
		return
	}

	next := before

	switch {
	case req.TargetPrincipalID != nil:
		var pid uint64
		if err := json.Unmarshal(req.TargetPrincipalID, &pid); err != nil || pid == 0 {
			refuse("target_principal_id must be a positive number")
			return
		}
		if !s.requireAccountReach(w, r, caller, store.PrincipalID(pid)) {
			return
		}
		if _, ok := s.checkAliasTarget(w, r, store.PrincipalID(pid), ""); !ok {
			return
		}
		next.TargetPrincipal, next.TargetAddress = store.PrincipalID(pid), ""
	case req.TargetAddress != nil:
		var address string
		if err := json.Unmarshal(req.TargetAddress, &address); err != nil || strings.TrimSpace(address) == "" {
			refuse("target_address is not a valid email address")
			return
		}
		address, ok := s.checkAliasTarget(w, r, 0, strings.TrimSpace(address))
		if !ok {
			return
		}
		next.TargetPrincipal, next.TargetAddress = 0, address
	}
	if req.ExpiresAt != nil {
		var expires *time.Time
		if err := json.Unmarshal(req.ExpiresAt, &expires); err != nil {
			refuse("expires_at must be an RFC 3339 time or null")
			return
		}
		next.ExpiresAt = expires
	}

	a, err := s.store.Meta().UpdateAlias(r.Context(), next)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	auditMeta := map[string]string{"address": a.LocalPart + "@" + a.Domain}
	addAliasAuditState(auditMeta, "before_", before)
	addAliasAuditState(auditMeta, "after_", a)
	s.appendAuditDomain(r.Context(), "alias.update",
		fmt.Sprintf("alias:%d", a.ID),
		store.OutcomeSuccess, "", auditMeta, a.Domain)
	s.writeAlias(w, r, http.StatusOK, a)
}

// addAliasAuditState records the target and expiry of a under prefix. An
// alias without expiry records an empty expires_at.
func addAliasAuditState(meta map[string]string, prefix string, a store.Alias) {
	if a.TargetAddress != "" {
		meta[prefix+"target_address"] = a.TargetAddress
	} else {
		meta[prefix+"target_id"] = strconv.FormatUint(uint64(a.TargetPrincipal), 10)
	}
	expires := ""
	if a.ExpiresAt != nil {
		expires = a.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	meta[prefix+"expires_at"] = expires
}

func parseAliasID(w http.ResponseWriter, r *http.Request) (store.AliasID, bool) {
	raw := r.PathValue("id")
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || n == 0 {
		writeProblem(w, r, http.StatusBadRequest, "invalid_id",
			"alias id must be a positive integer", raw)
		return 0, false
	}
	return store.AliasID(n), true
}

func (s *Server) handleDeleteAlias(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	id, ok := parseAliasID(w, r)
	if !ok {
		return
	}
	alias, ok := s.aliasInReach(w, r, caller, id)
	if !ok {
		return
	}
	if err := s.store.Meta().DeleteAlias(r.Context(), id); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.appendAuditDomain(r.Context(), "alias.delete",
		fmt.Sprintf("alias:%d", id),
		store.OutcomeSuccess, "", nil, alias.Domain)
	w.WriteHeader(http.StatusNoContent)
}

// aliasByID finds one alias. The store lists aliases only, which suits the
// rare, operator-driven admin paths that call this.
func (s *Server) aliasByID(ctx context.Context, id store.AliasID) (store.Alias, bool, error) {
	rows, err := s.store.Meta().ListAliases(ctx, "")
	if err != nil {
		return store.Alias{}, false, err
	}
	for _, a := range rows {
		if a.ID == id {
			return a, true, nil
		}
	}
	return store.Alias{}, false, nil
}

// aliasInReach loads an alias the caller may administer: one of its
// domains whose target account, if it has one, is in reach, so that mail of
// other accounts is never redirected. It writes the response and returns
// false otherwise.
func (s *Server) aliasInReach(w http.ResponseWriter, r *http.Request, caller store.Principal, id store.AliasID) (store.Alias, bool) {
	a, found, err := s.aliasByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, r, err)
		return a, false
	}
	reach := s.reachOf(r.Context(), caller)
	switch {
	case found && reach.Domain(a.Domain):
		if a.TargetPrincipal == 0 {
			return a, true
		}
		ok, err := reach.Account(r.Context(), a.TargetPrincipal)
		return a, s.admit(w, r, caller, ok, err)
	case reach.All():
		writeProblem(w, r, http.StatusNotFound, "not_found", "alias not found", "")
	default:
		s.refuseOutOfReach(w, r, caller)
	}
	return a, false
}
