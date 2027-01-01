package protosend_test

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
)

// The send API accepts a raw message only when it carries exactly one From
// field whose every address the caller owns (REQ-FLOW-41, re #633).
func TestSendRaw_HeaderFrom(t *testing.T) {
	const tail = "To: bob@dest.test\r\nSubject: hi\r\n\r\nbody.\r\n"
	for _, tc := range []struct {
		name    string
		header  string
		status  int
		address string
	}{
		{"own", "From: Alice <alice@example.test>\r\n", http.StatusOK, ""},
		{"foreign", "From: ceo@example.test\r\n", http.StatusForbidden, "ceo@example.test"},
		{"several addresses", "From: alice@example.test, ceo@example.test\r\n", http.StatusForbidden, "ceo@example.test"},
		{"group", "From: team: alice@example.test, ceo@example.test;\r\n", http.StatusForbidden, "ceo@example.test"},
		{"two fields", "From: alice@example.test\r\nFrom: ceo@example.test\r\n", http.StatusBadRequest, ""},
		{"space before colon", "From: alice@example.test\r\nFrom : ceo@example.test\r\n", http.StatusBadRequest, ""},
		{"no field", "", http.StatusBadRequest, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSendHarness(t)
			res, buf := h.doRequest("POST", "/api/v1/mail/send-raw", h.apiKey, map[string]any{
				"destinations": []string{"bob@dest.test"},
				"rawMessage":   base64.StdEncoding.EncodeToString([]byte(tc.header + tail)),
			})
			if res.StatusCode != tc.status {
				t.Fatalf("status=%d want %d body=%s", res.StatusCode, tc.status, buf)
			}
			if !strings.Contains(string(buf), tc.address) {
				t.Fatalf("refusal does not name %q: %s", tc.address, buf)
			}
			want := 0
			if tc.status == http.StatusOK {
				want = 1
			}
			if got := len(h.q.Calls()); got != want {
				t.Fatalf("queue submits=%d want %d", got, want)
			}
		})
	}
}

// The structured form writes From from source alone.
func TestSend_HeaderFromComesFromSource(t *testing.T) {
	h := newSendHarness(t)
	res, buf := h.doRequest("POST", "/api/v1/mail/send", h.apiKey, map[string]any{
		"source":      "alice@example.test",
		"destination": map[string]any{"toAddresses": []string{"bob@dest.test"}},
		"message": map[string]any{
			"subject": "hi",
			"body": map[string]any{
				"text":    "x",
				"headers": map[string]string{"from": "ceo@example.test", "FROM": "ceo@example.test"},
			},
		},
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.StatusCode, buf)
	}
	if body := string(h.q.Bodies()[0]); strings.Contains(body, "ceo@example.test") {
		t.Fatalf("caller header replaced From: %s", body)
	}
}
