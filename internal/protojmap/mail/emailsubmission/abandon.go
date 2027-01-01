package emailsubmission

import (
	"context"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/store"
)

// AbandonNotifier returns the extsubmit.Retryer.Notify function: a submission
// the Retryer gives up on reaches the sender's Inbox as the same delivery
// status notification a refused relay attempt produces (REQ-AUTH-EXT-SUBMIT-09).
func AbandonNotifier(st store.Store, clk clock.Clock) func(context.Context, store.PrincipalID, string, string, []extsubmit.RecipientOutcome) []string {
	h := &handlerSet{store: st, clk: clk}
	return func(ctx context.Context, pid store.PrincipalID, mailFrom, submissionID string, failed []extsubmit.RecipientOutcome) []string {
		return h.injectExternalRelayDSNs(ctx, store.Principal{ID: pid}, mailFrom, submissionID, failed)
	}
}
