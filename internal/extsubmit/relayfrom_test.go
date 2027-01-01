package extsubmit_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/store"
)

// A held submission whose message now names another author is abandoned
// without a redelivery (REQ-FLOW-41, re #633).
func TestRetryer_ChangedFromIsNotRelayed(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, header string
		submits      int
	}{
		{"same", "From: A <SENDER@example.com>\r\n\r\n", 1},
		{"changed", "From: ceo@example.com\r\n\r\n", 0},
		{"added", "From: sender@example.com, ceo@example.com\r\n\r\n", 0},
		{"second field", "From: sender@example.com\r\nFrom: ceo@example.com\r\n\r\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := makeHeldRow("sub-1", "ident-1", now.Add(72*time.Hour))
			row.Properties, _ = json.Marshal(map[string]any{
				"rcptTo":    []string{"recipient@example.com"},
				"mailFrom":  "sender@example.com",
				"extState":  "auth-failed",
				"fromAddrs": []string{"sender@example.com"},
			})
			meta := &stubRetryMeta{rows: []store.EmailSubmissionRow{row}}
			sub := &stubSubmitter{outcomes: []extsubmit.Outcome{{State: extsubmit.OutcomeOK}}}
			r := makeRetryer(meta, &stubBlobGetter{data: []byte(tc.header)}, sub, now, 72*time.Hour)
			r.RetryForIdentity(context.Background(), "ident-1")
			if sub.calls != tc.submits {
				t.Fatalf("submit calls=%d want %d", sub.calls, tc.submits)
			}
			if len(meta.updates) != 1 || meta.updates[0].undoStatus != "final" {
				t.Fatalf("row not concluded: %+v", meta.updates)
			}
		})
	}
}
