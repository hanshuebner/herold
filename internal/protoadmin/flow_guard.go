package protoadmin

import (
	"context"
	"net/http"

	"github.com/hanshuebner/herold/internal/auth/apikey"
	"github.com/hanshuebner/herold/internal/signin"
	"github.com/hanshuebner/herold/internal/store"
)

// flowEndedReason is the audit message of a flow refused by that check.
const flowEndedReason = "the sign-in that started the flow ended"

// flowStarter returns the check a flow makes before it stores its result:
// the session or key that started it is still valid, and the sign-ins of
// its account have not ended since (re #642). The callback routes carry no
// credential of their own, so the check travels with the pending state.
func (s *Server) flowStarter(r *http.Request) func(context.Context) bool {
	meta, clk := s.store.Meta(), s.clk
	caller, _ := principalFrom(r.Context())
	hold := signin.New(r.Context(), meta, clk, caller.ID, signin.Mark(meta), nil)
	keyID, byKey := r.Context().Value(ctxKeyAuthAPIKeyID).(store.APIKeyID)
	var sessionID string
	if !byKey {
		sessionID = s.sessionIDFromRequest(r)
	}
	sessionRows := s.opts.Session.IdleTTL > 0
	return func(ctx context.Context) bool {
		if !hold.ValidNow(ctx) {
			return false
		}
		if byKey {
			return apikey.Live(ctx, meta, clk.Now(), keyID, caller.ID)
		}
		// Sessions have a row when the idle gate is on; logout and
		// revocation remove or tombstone it.
		if !sessionRows {
			return true
		}
		row, err := meta.GetSession(ctx, sessionID)
		return err == nil && !row.Tombstoned
	}
}
