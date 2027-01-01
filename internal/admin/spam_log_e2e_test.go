package admin

// spam_log_e2e_test.go is the acceptance test for issue #626: the real
// admin.StartServer with a classifierfixture child process receives ham,
// spam for an account, spam for an alias with an external target, a
// message whose classifier call fails, and a locally submitted message to
// two accounts; the admin API's figures and log then show each once with
// its outcome. Deleting a delivered message and correcting a verdict
// leave them unchanged.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/textproto"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/store"
)

func TestSpamLog_E2E_SQLite(t *testing.T) { runSpamLogE2E(t, "sqlite") }

func TestSpamLog_E2E_Postgres(t *testing.T) {
	if os.Getenv("HEROLD_PG_DSN") == "" {
		t.Skip("HEROLD_PG_DSN not set")
	}
	runSpamLogE2E(t, "postgres")
}

// spamLogSend runs one relay-in transaction and returns the code of the
// reply that ends DATA.
func spamLogSend(t *testing.T, addr, subject string, rcpts ...string) int {
	t.Helper()
	c, err := textproto.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial smtp: %v", err)
	}
	defer c.Close()
	expect := func(code int) {
		t.Helper()
		if _, msg, err := c.ReadResponse(code); err != nil {
			t.Fatalf("smtp: %v %s", err, msg)
		}
	}
	cmd := func(code int, line string) {
		t.Helper()
		if err := c.PrintfLine("%s", line); err != nil {
			t.Fatalf("smtp write: %v", err)
		}
		expect(code)
	}
	expect(220)
	cmd(250, "EHLO sender.external")
	cmd(250, "MAIL FROM:<bounce@external.example>")
	for _, r := range rcpts {
		cmd(250, "RCPT TO:<"+r+">")
	}
	cmd(354, "DATA")
	w := c.DotWriter()
	_, _ = io.WriteString(w, "From: Bob <bob@external.example>\r\nTo: "+rcpts[0]+"\r\n"+
		"Subject: "+subject+"\r\nMessage-ID: <"+strconv.FormatInt(time.Now().UnixNano(), 36)+"@external.example>\r\n"+
		"\r\nbody\r\n")
	if err := w.Close(); err != nil {
		t.Fatalf("smtp data: %v", err)
	}
	code, _, err := c.ReadResponse(0)
	if err != nil && code == 0 {
		t.Fatalf("smtp DATA reply: %v", err)
	}
	// The record is written before the session reads the next command.
	cmd(221, "QUIT")
	return code
}

type spamLogStatsResp struct {
	Totals       map[string]int `json:"totals"`
	RefusedShare float64        `json:"refused_share"`
	PerDay       []struct {
		Date       string `json:"date"`
		Classified int    `json:"classified"`
	} `json:"per_day"`
	TopSenderDomains []struct {
		Domain string `json:"domain"`
		Count  int    `json:"count"`
	} `json:"top_sender_domains"`
	TopRecipients []struct {
		Address string `json:"address"`
		Count   int    `json:"count"`
	} `json:"top_recipients"`
	ScoreDistribution []struct {
		Score float64 `json:"score"`
		Count int     `json:"count"`
	} `json:"score_distribution"`
}

type spamLogPageResp struct {
	Items []struct {
		Source     string   `json:"source"`
		Verdict    string   `json:"verdict"`
		Score      *float64 `json:"score"`
		Outcome    string   `json:"outcome"`
		Reason     string   `json:"reason"`
		Sender     string   `json:"sender"`
		Recipients []string `json:"recipients"`
		Subject    string   `json:"subject"`
		MessageID  string   `json:"message_id"`
	} `json:"items"`
	Next *string `json:"next"`
}

func spamLogGet(t *testing.T, h *classifyMatrixHarness, key, path string, out any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, "http://"+h.adminAddr+path, nil)
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	body, _ := readAllAndClose(resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, resp.StatusCode, body)
	}
	if err := json.Unmarshal([]byte(body), out); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

func runSpamLogE2E(t *testing.T, backend string) {
	if testing.Short() {
		t.Skip("e2e wiring test")
	}
	fixturePath := buildClassifierFixture(t)
	t.Setenv("HEROLD_TEST_CLASSIFY_BY_SUBJECT", "1")
	var pgDSN string
	if backend == "postgres" {
		pgDSN = os.Getenv("HEROLD_PG_DSN")
	}
	h := startClassifyMatrixServer(t, backend, pgDSN, classifierPluginTOML(fixturePath, "classifier"), 0)
	alice, bob, sales := "alice@"+h.domain, "bob@"+h.domain, "sales@"+h.domain

	ctx := context.Background()
	st := h.openVerifyStore(t)
	defer func() { _ = st.Close() }()
	dir := directory.New(st.Meta(), discardLogger(), clock.NewReal(), nil)
	if _, err := dir.CreatePrincipal(ctx, bob, "correct-horse-staple-battery"); err != nil {
		t.Fatalf("create bob: %v", err)
	}
	if _, err := st.Meta().InsertAlias(ctx, store.Alias{
		LocalPart: "sales", Domain: h.domain, TargetAddress: "sales@external.example",
	}); err != nil {
		t.Fatalf("InsertAlias: %v", err)
	}
	p, err := st.Meta().GetPrincipalByID(ctx, h.pid)
	if err != nil {
		t.Fatalf("get alice: %v", err)
	}
	p.Flags |= store.PrincipalFlagAdmin | store.PrincipalFlagSuperAdmin
	if err := st.Meta().UpdatePrincipal(ctx, p); err != nil {
		t.Fatalf("make alice admin: %v", err)
	}
	apiKey := insertE2EAPIKey(t, st, h.pid)

	for _, m := range []struct {
		subject string
		rcpt    string
		want    int
	}{
		{"ham", alice, 250},
		{"[spam] account", alice, 250},
		{"[spam] alias", sales, 550},
		{"[fail] outage", alice, 250},
	} {
		if got := spamLogSend(t, h.smtpAddr, m.subject, m.rcpt); got != m.want {
			t.Fatalf("%q to %s: DATA reply %d, want %d", m.subject, m.rcpt, got, m.want)
		}
	}
	// One submission to two accounts: the loopback delivers each copy
	// separately and the log holds one record.
	raw := "From: " + alice + "\r\nTo: " + bob + ", " + alice + "\r\nSubject: local pair\r\n" +
		"Message-ID: <local-pair@test.local>\r\n\r\nbody\r\n"
	body, _ := json.Marshal(map[string]any{
		"destinations": []string{bob, alice},
		"rawMessage":   base64.StdEncoding.EncodeToString([]byte(raw)),
	})
	req, _ := http.NewRequest(http.MethodPost, "http://"+h.publicAddr+"/api/v1/mail/send-raw", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("send-raw: %v", err)
	}
	if rb, _ := readAllAndClose(resp); resp.StatusCode >= 300 {
		t.Fatalf("send-raw: %d %s", resp.StatusCode, rb)
	}

	var page spamLogPageResp
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		spamLogGet(t, h, apiKey, "/api/v1/admin/spam-log", &page)
		if len(page.Items) == 5 && len(page.Items[0].Recipients) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("log did not settle at five records: %+v", page.Items)
		}
	}

	type row struct{ verdict, outcome, sender, rcpts string }
	got := map[string]row{}
	for _, it := range page.Items {
		got[it.Subject] = row{it.Verdict, it.Outcome, it.Sender, strings.Join(it.Recipients, ",")}
		if it.MessageID == "" {
			t.Errorf("%q: empty message_id", it.Subject)
		}
		switch it.Subject {
		case "[spam] alias":
			if it.Score == nil || *it.Score != 0.97 || it.Reason != "scripted spam" {
				t.Errorf("refused record = %+v", it)
			}
		case "[fail] outage":
			if it.Score != nil || it.Reason == "" {
				t.Errorf("failed record = %+v", it)
			}
		}
	}
	ext := "bob@external.example"
	want := map[string]row{
		"ham":            {"ham", "delivered", ext, alice},
		"[spam] account": {"spam", "junk", ext, alice},
		"[spam] alias":   {"spam", "refused", ext, sales},
		"[fail] outage":  {"unclassified", "not_classified", ext, alice},
		"local pair":     {"ham", "delivered", alice, alice + "," + bob},
	}
	for subject, w := range want {
		if got[subject] != w {
			t.Errorf("record %q = %+v, want %+v", subject, got[subject], w)
		}
	}

	wantTotals := map[string]int{
		"classified": 5, "refused": 1, "junk": 1, "delivered": 2,
		"forwarded": 0, "discarded": 0, "not_classified": 1,
	}
	checkStats := func(when string) {
		t.Helper()
		for _, days := range []int{7, 30} {
			var s spamLogStatsResp
			spamLogGet(t, h, apiKey, "/api/v1/admin/spam-log/stats?tz=Europe/Berlin&days="+strconv.Itoa(days), &s)
			for k, v := range wantTotals {
				if s.Totals[k] != v {
					t.Errorf("%s: totals[%s] = %d, want %d", when, k, s.Totals[k], v)
				}
			}
			if len(s.PerDay) != days {
				t.Fatalf("%s: per_day has %d entries, want %d", when, len(s.PerDay), days)
			}
			sum := 0
			for _, d := range s.PerDay {
				sum += d.Classified
			}
			if sum != 5 || s.RefusedShare != 0.2 {
				t.Errorf("%s: per_day sum %d, refused_share %v", when, sum, s.RefusedShare)
			}
			if len(s.TopSenderDomains) != 1 || s.TopSenderDomains[0].Domain != "external.example" || s.TopSenderDomains[0].Count != 2 {
				t.Errorf("%s: top sender domains = %+v", when, s.TopSenderDomains)
			}
			var rcpts []string
			for _, r := range s.TopRecipients {
				rcpts = append(rcpts, r.Address)
			}
			if !slices.Equal(rcpts, []string{alice, sales}) {
				t.Errorf("%s: top recipients = %+v", when, s.TopRecipients)
			}
			if len(s.ScoreDistribution) != 1 || s.ScoreDistribution[0].Score != 0.97 || s.ScoreDistribution[0].Count != 2 {
				t.Errorf("%s: score distribution = %+v", when, s.ScoreDistribution)
			}
		}
	}
	checkStats("after delivery")

	// Delete the message filed to Junk, and report another as spam.
	junk, err := st.Meta().GetMailboxByName(ctx, h.pid, "Junk")
	if err != nil {
		t.Fatalf("Junk: %v", err)
	}
	msgs, err := st.Meta().ListMessages(ctx, junk.ID, store.MessageFilter{Limit: 10})
	if err != nil || len(msgs) != 1 {
		t.Fatalf("Junk holds %d messages (%v), want 1", len(msgs), err)
	}
	fb, _ := http.NewRequest(http.MethodPost, "http://"+h.publicAddr+"/api/v1/spam-feedback",
		strings.NewReader(`{"emailId":"`+strconv.FormatUint(uint64(msgs[0].ID), 10)+`","kind":"ham"}`))
	fb.Header.Set("Content-Type", "application/json")
	fb.Header.Set("Authorization", "Bearer "+apiKey)
	fbResp, err := http.DefaultClient.Do(fb)
	if err != nil {
		t.Fatalf("spam-feedback: %v", err)
	}
	if rb, _ := readAllAndClose(fbResp); fbResp.StatusCode != http.StatusNoContent {
		t.Fatalf("spam-feedback: %d %s", fbResp.StatusCode, rb)
	}
	if err := st.Meta().ExpungeMessages(ctx, junk.ID, []store.MessageID{msgs[0].ID}); err != nil {
		t.Fatalf("ExpungeMessages: %v", err)
	}
	checkStats("after feedback and deletion")
}
