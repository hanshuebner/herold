package protoadmin_test

// The admin app shows a problem's title and detail as they are, so both say
// "account" and name the account by its address (re #625).

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// shownProblem returns the text the admin app renders for a problem body.
func shownProblem(t *testing.T, buf []byte) string {
	t.Helper()
	var p struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(buf, &p); err != nil {
		t.Fatalf("decode problem: %v: %s", err, buf)
	}
	return strings.TrimSuffix(p.Title+": "+p.Detail, ": ")
}

func assertAccountWording(t *testing.T, shown string, want ...string) {
	t.Helper()
	if strings.Contains(shown, "principal") {
		t.Errorf("message says principal: %q", shown)
	}
	for _, w := range want {
		if !strings.Contains(shown, w) {
			t.Errorf("message %q lacks %q", shown, w)
		}
	}
}

func TestAccountWording_DeleteMailingListOwner(t *testing.T) {
	for _, be := range openSubmissionBackends(t) {
		be := be
		t.Run(be.name, func(t *testing.T) {
			e := newMlistTestEnv(t, be, "sa-wording@example.test")
			e.insertLocalDomain(t, "lists.example")
			e.createList(t, "announce@lists.example", "Announce")

			res, buf := e.h.doRequest("DELETE", fmt.Sprintf("/api/v1/principals/%d", e.adminID), e.adminKey, nil)
			if res.StatusCode != http.StatusConflict {
				t.Fatalf("delete list owner: %d: %s", res.StatusCode, buf)
			}
			assertAccountWording(t, shownProblem(t, buf),
				"account sa-wording@example.test owns mailing list(s) announce@lists.example")
		})
	}
}

func TestAccountWording_ListOnAccountAddress(t *testing.T) {
	for _, be := range openSubmissionBackends(t) {
		be := be
		t.Run(be.name, func(t *testing.T) {
			e := newMlistTestEnv(t, be, "sa-taken@example.test")
			e.insertLocalDomain(t, "lists.example")
			e.h.createPrincipal(e.adminKey, "alice@lists.example")

			res, buf := e.h.doRequest("POST", "/api/v1/lists", e.adminKey, map[string]any{
				"posting_address": "alice@lists.example",
				"display_name":    "Alice",
			})
			if res.StatusCode != http.StatusConflict {
				t.Fatalf("list on account address: %d: %s", res.StatusCode, buf)
			}
			assertAccountWording(t, shownProblem(t, buf), `account "alice@lists.example"`)
		})
	}
}
