package protosend_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/storepg"
)

// sendBackends runs fn with a constructor of send harnesses over an empty
// SQLite store and over an emptied Postgres store.
func sendBackends(t *testing.T, fn func(t *testing.T, newHarness func(*testing.T) *sendHarness)) {
	t.Run("sqlite", func(t *testing.T) { fn(t, newSendHarness) })
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("HEROLD_PG_DSN")
		if dsn == "" {
			t.Skip("HEROLD_PG_DSN not set; skipping Postgres leg")
		}
		fn(t, func(t *testing.T) *sendHarness {
			t.Helper()
			clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
			st, err := storepg.Open(context.Background(), dsn, t.TempDir(), nil, clk)
			if err != nil {
				t.Fatalf("storepg.Open: %v", err)
			}
			t.Cleanup(func() { _ = st.Close() })
			tr, ok := st.(interface{ TruncateAll(context.Context) error })
			if !ok {
				t.Fatal("store cannot be truncated")
			}
			if err := tr.TruncateAll(context.Background()); err != nil {
				t.Fatalf("TruncateAll: %v", err)
			}
			return newSendHarnessOn(t, st, clk)
		})
	})
}

// The send API accepts a raw message only when it carries exactly one From
// field whose every address the caller owns (REQ-FLOW-41, re #633).
func TestSendRaw_HeaderFrom(t *testing.T) {
	const tail = "To: bob@dest.test\r\nSubject: hi\r\n\r\nbody.\r\n"
	sendBackends(t, func(t *testing.T, newHarness func(*testing.T) *sendHarness) {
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
				h := newHarness(t)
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
	})
}

// The structured form writes From from source alone.
func TestSend_HeaderFromComesFromSource(t *testing.T) {
	sendBackends(t, func(t *testing.T, newHarness func(*testing.T) *sendHarness) {
		h := newHarness(t)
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
	})
}

// The queued message holds one From, Date and Message-ID field each,
// whether the caller writes a field in the obsolete "Name :" form, leaves
// it empty or leaves it out (REQ-SEND-02).
func TestSendRaw_OneFieldEach(t *testing.T) {
	const (
		from = "From: Alice <alice@example.test>\r\n"
		date = "Date: Thu, 01 Jan 2026 00:00:00 +0000\r\n"
		id   = "Message-ID: <a@example.test>\r\n"
		tail = "To: bob@dest.test\r\nSubject: hi\r\n\r\nDate : in the body\r\n"
	)
	cases := []struct{ name, header string }{
		{"none added", from + date + id},
		{"date and id added", from},
		{"spaced From", "From : Alice <alice@example.test>\r\n" + date + id},
		{"spaced Date", from + "Date : Thu, 01 Jan 2026 00:00:00 +0000\r\n" + id},
		{"spaced Message-ID", from + date + "Message-ID : <a@example.test>\r\n"},
		{"folded after spaced name", "From :\r\n Alice <alice@example.test>\r\n" + date + id},
		{"empty Date", from + "Date:\r\n" + id},
		{"empty Message-ID", from + date + "Message-ID:\r\n"},
		{"bracketed empty Message-ID", from + date + "Message-ID: <>\r\n"},
	}
	sendBackends(t, func(t *testing.T, newHarness func(*testing.T) *sendHarness) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				h := newHarness(t)
				res, buf := h.doRequest("POST", "/api/v1/mail/send-raw", h.apiKey, map[string]any{
					"destinations": []string{"bob@dest.test"},
					"rawMessage":   base64.StdEncoding.EncodeToString([]byte(tc.header + tail)),
				})
				if res.StatusCode != http.StatusOK {
					t.Fatalf("status=%d body=%s", res.StatusCode, buf)
				}
				msg, err := mail.ReadMessage(bytes.NewReader(h.q.Bodies()[0]))
				if err != nil {
					t.Fatalf("read queued message: %v", err)
				}
				count := map[string]int{}
				for name, values := range msg.Header {
					count[strings.ToLower(strings.TrimSpace(name))] += len(values)
					if strings.TrimSpace(name) != name {
						t.Errorf("queued field %q has space before its colon", name)
					}
				}
				for _, name := range []string{"from", "date", "message-id"} {
					if count[name] != 1 {
						t.Errorf("%s fields=%d in %q", name, count[name], h.q.Bodies()[0])
					}
				}
				if !bytes.HasSuffix(h.q.Bodies()[0], []byte("\r\n\r\nDate : in the body\r\n")) {
					t.Errorf("body changed: %q", h.q.Bodies()[0])
				}
			})
		}
	})
}
