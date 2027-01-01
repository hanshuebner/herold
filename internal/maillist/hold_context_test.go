package maillist

import (
	"encoding/json"
	"testing"

	"github.com/hanshuebner/herold/internal/mailauth"
)

// A held-post row that stores the authentication verdict alone decodes
// into heldContext, without poster or lists.
func TestHeldContextDecodesStoredVerdict(t *testing.T) {
	stored, err := json.Marshal(mailauth.AuthResults{
		DMARC: mailauth.DMARCResult{Status: mailauth.AuthPass, HeaderFrom: "example.net"},
	})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var hc heldContext
	if err := json.Unmarshal(stored, &hc); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if hc.DMARC.Status != mailauth.AuthPass || hc.DMARC.HeaderFrom != "example.net" {
		t.Errorf("DMARC = %+v", hc.DMARC)
	}
	if hc.Poster != nil || hc.Visited != nil || hc.Delivered != nil {
		t.Errorf("poster %v, visited %v, delivered %v, want none", hc.Poster, hc.Visited, hc.Delivered)
	}
}
