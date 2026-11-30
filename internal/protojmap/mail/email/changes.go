package email

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
)

// changesRequest is the wire-form Email/changes request.
type changesRequest struct {
	AccountID  jmapID `json:"accountId"`
	SinceState string `json:"sinceState"`
	MaxChanges *int   `json:"maxChanges"`
}

// changesResponse is the wire-form Email/changes response.
type changesResponse struct {
	AccountID         jmapID   `json:"accountId"`
	OldState          string   `json:"oldState"`
	NewState          string   `json:"newState"`
	HasMoreChanges    bool     `json:"hasMoreChanges"`
	Created           []jmapID `json:"created"`
	Updated           []jmapID `json:"updated"`
	Destroyed         []jmapID `json:"destroyed"`
	UpdatedProperties []string `json:"updatedProperties,omitempty"`
}

// changesHandler implements Email/changes.
type changesHandler struct{ h *handlerSet }

func (c *changesHandler) Method() string { return "Email/changes" }

// Execute walks the principal's change feed for email-kind entries
// since the supplied state. Mirrors Mailbox/changes: the state string
// is the max change-feed seq for EntityKindEmail entries, so mutations
// from IMAP STORE / delivery are included without a separate
// bookkeeping pass.
func (c *changesHandler) Execute(ctx context.Context, args json.RawMessage) (any, *protojmap.MethodError) {
	callerPID, merr := principalFromCtx(ctx)
	if merr != nil {
		return nil, merr
	}
	var req changesRequest
	if len(args) > 0 {
		if err := json.Unmarshal(args, &req); err != nil {
			return nil, protojmap.NewMethodError("invalidArguments", err.Error())
		}
	}
	ownerPID, merr := resolveAccount(ctx, c.h.store.Meta(), callerPID, req.AccountID)
	if merr != nil {
		return nil, merr
	}
	since, ok := parseState(req.SinceState)
	if !ok {
		return nil, protojmap.NewMethodError("cannotCalculateChanges", "unparseable sinceState")
	}

	newSeq, err := c.h.store.Meta().GetMaxChangeSeqForKind(ctx, ownerPID, store.EntityKindEmail)
	if err != nil {
		return nil, serverFail(err)
	}
	newState := stateFromSeq(newSeq)

	resp := changesResponse{
		AccountID: req.AccountID,
		OldState:  req.SinceState,
		NewState:  newState,
		Created:   []jmapID{},
		Updated:   []jmapID{},
		Destroyed: []jmapID{},
	}
	if since == newSeq {
		return resp, nil
	}
	if since > newSeq {
		return nil, protojmap.NewMethodError("cannotCalculateChanges", "sinceState is in the future")
	}

	maxChanges := 0
	if req.MaxChanges != nil && *req.MaxChanges > 0 {
		maxChanges = *req.MaxChanges
	}
	createdRaw, updatedRaw, destroyedRaw, vanishedRaw, cutoff, hasMore, ferr := protojmap.WalkChangesBySeqVanished(
		ctx, c.h.store.Meta(), ownerPID, store.EntityKindEmail, since, maxChanges)
	if ferr != nil {
		return nil, serverFail(ferr)
	}
	created := make(map[store.MessageID]struct{}, len(createdRaw))
	for id := range createdRaw {
		created[store.MessageID(id)] = struct{}{}
	}
	updated := make(map[store.MessageID]struct{}, len(updatedRaw))
	for id := range updatedRaw {
		updated[store.MessageID(id)] = struct{}{}
	}
	destroyed := make(map[store.MessageID]struct{}, len(destroyedRaw))
	for id := range destroyedRaw {
		destroyed[store.MessageID(id)] = struct{}{}
	}
	if hasMore {
		resp.HasMoreChanges = true
		resp.NewState = stateFromSeq(cutoff)
	}

	// Cross-account: filter Created/Updated to messages currently
	// visible to the caller (REQ-PROTO-33). Destroyed entries pass
	// through unconditionally so the caller can drop stale ids from
	// its cache (the original mailbox may have been outside the caller
	// before the destroy too, but conservative pass-through keeps the
	// state machine honest).
	keep := func(id store.MessageID) bool {
		m, lerr := loadMessageForPrincipal(ctx, c.h.store.Meta(), callerPID, id)
		if lerr != nil {
			return false
		}
		// Unconditional account guard (not just when callerPID !=
		// ownerPID): loadMessageForPrincipal also grants a sub-account's
		// parent access to the sub-account's mail (REQ-SUBACCT-04), so a
		// caller polling changes on her OWN account must still not see a
		// message that in fact lives in her sub-account, and vice versa.
		return m.PrincipalID == ownerPID
	}
	// A membership removal is journaled as a destroy row even when the
	// message survives in another mailbox. RFC 8620 5.2 reserves
	// "destroyed" for ids that no longer exist, so a message that is
	// still readable is reported as updated and the client re-fetches
	// it rather than deleting its local row. A message created and
	// stripped of one membership inside the window folds to no entry at
	// all; when it still exists it is reported as created, and when it
	// is gone the client never knew it and nothing is reported.
	survives := func(id store.MessageID) bool {
		m, lerr := loadMessageForPrincipal(ctx, c.h.store.Meta(), callerPID, id)
		return lerr == nil && m.PrincipalID == ownerPID
	}
	var createdIDs, updatedIDs, destroyedIDs []store.MessageID
	for id := range created {
		if keep(id) {
			createdIDs = append(createdIDs, id)
		}
	}
	for id := range updated {
		if keep(id) {
			updatedIDs = append(updatedIDs, id)
		}
	}
	for id := range destroyed {
		if survives(id) {
			updatedIDs = append(updatedIDs, id)
		} else {
			destroyedIDs = append(destroyedIDs, id)
		}
	}
	for raw := range vanishedRaw {
		id := store.MessageID(raw)
		if _, ok := created[id]; ok {
			continue
		}
		if _, ok := updated[id]; ok {
			continue
		}
		if _, ok := destroyed[id]; ok {
			continue
		}
		if survives(id) {
			createdIDs = append(createdIDs, id)
		}
	}
	// Sorted so the answer is stable across calls.
	toIDs := func(ids []store.MessageID) []jmapID {
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		out := make([]jmapID, 0, len(ids))
		for _, id := range ids {
			out = append(out, jmapIDFromMessage(id))
		}
		return out
	}
	resp.Created = toIDs(createdIDs)
	resp.Updated = toIDs(updatedIDs)
	resp.Destroyed = toIDs(destroyedIDs)

	return resp, nil
}
