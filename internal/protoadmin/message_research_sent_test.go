package protoadmin_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

type sentFixture struct {
	t        *testing.T
	h        *harness
	adminKey string
	alice    store.Principal
	sent     store.Mailbox
	inbox    store.Mailbox
	base     time.Time
}

type sentItem map[string]any

func newSentFixture(t *testing.T) *sentFixture {
	t.Helper()
	h := newHarness(t)
	ctx := context.Background()
	key, aliceID, _ := seedResearchFixture(t, h)
	alice, err := h.h.Store.Meta().GetPrincipalByID(ctx, store.PrincipalID(aliceID))
	if err != nil {
		t.Fatalf("GetPrincipalByID: %v", err)
	}
	f := &sentFixture{t: t, h: h, adminKey: key, alice: alice, base: time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)}
	mbs, err := h.h.Store.Meta().ListMailboxes(ctx, alice.ID)
	if err != nil {
		t.Fatalf("ListMailboxes: %v", err)
	}
	for _, mb := range mbs {
		switch mb.Name {
		case "Sent":
			f.sent = mb
		case "INBOX":
			f.inbox = mb
		}
	}
	if f.sent.ID == 0 {
		t.Fatalf("no Sent mailbox: %v", mbs)
	}
	return f
}

// fileCopy files the Sent copy of a submitted message.
func (f *sentFixture) fileCopy(msgID string, at time.Time, env store.Envelope) store.MessageID {
	f.t.Helper()
	ctx := context.Background()
	s := f.h.h.Store
	ref, err := s.Blobs().Put(ctx, strings.NewReader("copy "+msgID))
	if err != nil {
		f.t.Fatalf("Put: %v", err)
	}
	env.MessageID = msgID
	env.Subject = "secret subject"
	if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: f.alice.ID, Blob: ref, Size: ref.Size, ReceivedAt: at, InternalDate: at,
		Envelope: env, IngestSource: store.IngestSourceJMAPImport,
	}, []store.MessageMailbox{{MailboxID: f.sent.ID}}); err != nil {
		f.t.Fatalf("InsertMessage: %v", err)
	}
	hits, err := s.Meta().SearchAdminMessages(ctx, store.AdminMessageFilter{MessageID: msgID})
	if err != nil || len(hits) == 0 {
		f.t.Fatalf("SearchAdminMessages: %v", err)
	}
	return hits[0].MessageID
}

func (f *sentFixture) submission(id string, at time.Time, email store.MessageID, external bool, undo string, props map[string]any) {
	f.t.Helper()
	var raw []byte
	if props != nil {
		raw, _ = json.Marshal(props)
	}
	if err := f.h.h.Store.Meta().InsertEmailSubmission(context.Background(), store.EmailSubmissionRow{
		ID: id, EnvelopeID: store.EnvelopeID(id), PrincipalID: f.alice.ID, EmailID: email,
		CreatedAtUs: at.UnixMicro(), SendAtUs: at.UnixMicro(), UndoStatus: undo,
		External: external, Properties: raw,
	}); err != nil {
		f.t.Fatalf("InsertEmailSubmission: %v", err)
	}
}

func (f *sentFixture) queue(env, rcpt, msgID string, at time.Time, state store.QueueState, lastErr string) {
	f.t.Helper()
	ctx := context.Background()
	ref, err := f.h.h.Store.Blobs().Put(ctx, strings.NewReader("queued "+env+rcpt))
	if err != nil {
		f.t.Fatalf("Put: %v", err)
	}
	if _, err := f.h.h.Store.Meta().EnqueueMessage(ctx, store.QueueItem{
		PrincipalID: f.alice.ID, MailFrom: "alice@alpha.test", RcptTo: rcpt,
		EnvelopeID: store.EnvelopeID(env), BodyBlobHash: ref.Hash, State: state, LastError: lastErr,
		MessageID: msgID, CreatedAt: at, NextAttemptAt: at, InteractiveSubmission: true,
	}); err != nil {
		f.t.Fatalf("EnqueueMessage: %v", err)
	}
}

func (f *sentFixture) get(key string, params url.Values) ([]sentItem, *string) {
	f.t.Helper()
	res, buf := f.h.doRequest("GET", "/api/v1/admin/message-research?"+params.Encode(), key, nil)
	if res.StatusCode != http.StatusOK {
		f.t.Fatalf("GET: %d: %s", res.StatusCode, buf)
	}
	if strings.Contains(string(buf), "secret subject") {
		f.t.Fatalf("response carries a subject: %s", buf)
	}
	var out struct {
		Items []sentItem `json:"items"`
		Next  *string    `json:"next"`
	}
	if err := json.Unmarshal(buf, &out); err != nil {
		f.t.Fatalf("decode: %v", err)
	}
	return out.Items, out.Next
}

func (f *sentFixture) sentOnly(params url.Values) []sentItem {
	f.t.Helper()
	all, _ := f.get(f.adminKey, params)
	var out []sentItem
	for _, e := range all {
		if e["source"] == "sent" {
			out = append(out, e)
		}
	}
	return out
}

// one returns the single entry of msgID.
func (f *sentFixture) one(msgID, source string) sentItem {
	f.t.Helper()
	all, _ := f.get(f.adminKey, url.Values{"message_id": {msgID}})
	var items []sentItem
	for _, e := range all {
		env, _ := e["envelope"].(map[string]any)
		if e["message_id"] == msgID || env["message_id"] == msgID {
			items = append(items, e)
		}
	}
	if len(items) != 1 || items[0]["source"] != source {
		f.t.Fatalf("%s: want one %q entry, got %v", msgID, source, items)
	}
	js, _ := json.Marshal(items[0])
	f.t.Logf("SAMPLE %s: %s", msgID, js)
	return items[0]
}

func statuses(e sentItem) string {
	var out []string
	for _, r := range e["recipients"].([]any) {
		m := r.(map[string]any)
		out = append(out, fmt.Sprintf("%v=%v", m["address"], m["status"]))
	}
	return strings.Join(out, " ")
}

func TestMessageResearch_Sent_ThisServer(t *testing.T) {
	f := newSentFixture(t)
	copyID := f.fileCopy("local@alpha.test", f.base, store.Envelope{
		From: "=?utf-8?q?Hans_H=C3=BCbner?= <alice@alpha.test>", To: "a@remote.example", Bcc: "b@remote.example",
	})
	f.submission("env-local", f.base, copyID, false, "pending", map[string]any{
		"mailFrom": "alice@alpha.test", "rcptTo": []string{"a@remote.example", "b@remote.example"},
		"messageId": "local@alpha.test",
	})
	f.queue("env-local", "a@remote.example", "local@alpha.test", f.base, store.QueueStateDone, "")
	f.queue("env-local", "b@remote.example", "local@alpha.test", f.base, store.QueueStateDeferred, "451 later")

	e := f.one("local@alpha.test", "sent")
	if got := statuses(e); got != "a@remote.example=accepted b@remote.example=waiting" {
		t.Errorf("recipients = %s", got)
	}
	if e["route"].(map[string]any)["kind"] != "local" || e["mail_from"] != "alice@alpha.test" {
		t.Errorf("route/mail_from: %v", e)
	}
	if got := e["envelope"].(map[string]any)["from"]; got != "Hans H\u00fcbner <alice@alpha.test>" {
		t.Errorf("from = %q", got)
	}
	if mbs := e["mailboxes"].([]any); mbs[0].(map[string]any)["name"] != "Sent" {
		t.Errorf("mailboxes = %v", mbs)
	}
	// Bcc recipients are searchable.
	if items := f.sentOnly(url.Values{"recipient": {"b@remote"}}); len(items) != 1 {
		t.Errorf("recipient search: %v", items)
	}
}

func TestMessageResearch_Sent_ExternalServer(t *testing.T) {
	f := newSentFixture(t)
	copyID := f.fileCopy("ext@alpha.test", f.base, store.Envelope{From: "alice@alpha.test", To: "a@remote.example"})
	f.submission("ext:1", f.base, copyID, true, "final", map[string]any{
		"mailFrom": "alice@alpha.test", "rcptTo": []string{"a@remote.example"}, "extState": "ok",
		"submitHost": "smtp.example.net", "messageId": "ext@alpha.test",
		"recipientOutcomes": map[string]any{"a@remote.example": map[string]any{"accepted": true, "reply": "250 OK id=1"}},
	})
	e := f.one("ext@alpha.test", "sent")
	route := e["route"].(map[string]any)
	if route["kind"] != "external" || route["host"] != "smtp.example.net" {
		t.Errorf("route = %v", route)
	}
	if got := statuses(e); got != "a@remote.example=accepted" {
		t.Errorf("recipients = %s", got)
	}
}

func TestMessageResearch_Sent_Refused(t *testing.T) {
	f := newSentFixture(t)
	// A row from before host recording, with a mixed outcome.
	f.submission("ext:2", f.base, 0, true, "final", map[string]any{
		"mailFrom": "alice@alpha.test", "rcptTo": []string{"ok@remote.example", "no@remote.example"},
		"extState": "permanent", "messageId": "mixed@alpha.test",
		"recipientOutcomes": map[string]any{
			"ok@remote.example": map[string]any{"accepted": true},
			"no@remote.example": map[string]any{"accepted": false, "reply": "550 5.1.1 no such user"},
		},
	})
	e := f.one("mixed@alpha.test", "sent")
	if got := statuses(e); got != "ok@remote.example=accepted no@remote.example=refused" {
		t.Errorf("recipients = %s", got)
	}
	if e["recipients"].([]any)[1].(map[string]any)["reply"] != "550 5.1.1 no such user" {
		t.Errorf("reply missing: %v", e)
	}
	if _, ok := e["route"].(map[string]any)["host"]; ok {
		t.Errorf("host must be left out: %v", e["route"])
	}
	if _, ok := e["mailboxes"]; ok {
		t.Errorf("mailboxes without a copy: %v", e)
	}
}

func TestMessageResearch_Sent_Received(t *testing.T) {
	f := newSentFixture(t)
	e := f.one("research-test-msg-1@outside.test", "received")
	if e["envelope"].(map[string]any)["to"] != "alice@alpha.test" {
		t.Errorf("envelope: %v", e)
	}
}

func TestMessageResearch_Sent_PurgedScheduledCanceled(t *testing.T) {
	f := newSentFixture(t)
	env := map[string]any{"mailFrom": "alice@alpha.test", "rcptTo": []string{"a@remote.example"}}
	with := func(id string) map[string]any {
		return map[string]any{"mailFrom": env["mailFrom"], "rcptTo": env["rcptTo"], "messageId": id}
	}
	f.submission("env-purged", f.base, 0, false, "final", with("purged@alpha.test"))
	f.submission("ext:sched", f.base.Add(time.Second), 0, true, "pending", with("sched@alpha.test"))
	f.submission("ext:cancel", f.base.Add(2*time.Second), 0, true, "canceled", with("cancel@alpha.test"))
	f.submission("env-held", f.base.Add(3*time.Second), 0, false, "canceled", with("held@alpha.test"))
	f.queue("env-held", "a@remote.example", "held@alpha.test", f.base.Add(3*time.Second), store.QueueStateHeld, "")
	// A queued submission from before the envelope was recorded.
	copyID := f.fileCopy("old@alpha.test", f.base, store.Envelope{From: "alice@alpha.test", To: "a@remote.example"})
	f.submission("env-old", f.base.Add(4*time.Second), copyID, false, "final", nil)

	for id, want := range map[string]string{
		"purged@alpha.test": "a@remote.example=unknown",
		"sched@alpha.test":  "a@remote.example=waiting",
		"cancel@alpha.test": "a@remote.example=canceled",
		"held@alpha.test":   "a@remote.example=canceled",
	} {
		if got := statuses(f.one(id, "sent")); got != want {
			t.Errorf("%s: recipients = %s, want %s", id, got, want)
		}
	}
	old := f.one("old@alpha.test", "sent")
	if got := statuses(old); got != "" || old["mail_from"] != "alice@alpha.test" {
		t.Errorf("old row: %v", old)
	}
	if items := f.sentOnly(url.Values{"recipient": {"a@remote.example"}}); len(items) != 5 {
		t.Errorf("recipient search: got %d entries, want 5", len(items))
	}
}

// TestMessageResearch_Sent_Paging walks every page size over a timeline whose
// copies are filed apart from their submissions and which has shared instants.
func TestMessageResearch_Sent_Paging(t *testing.T) {
	f := newSentFixture(t)
	const n = 7
	for i := range n {
		at := f.base.Add(time.Duration(i) * time.Minute)
		id := fmt.Sprintf("page%d@alpha.test", i)
		// The copy is filed well before or after its submission.
		copyID := f.fileCopy(id, f.base.Add(time.Duration(n-i)*time.Minute+30*time.Second), store.Envelope{From: "alice@alpha.test"})
		env := fmt.Sprintf("env-page%d", i)
		f.submission(env, at, copyID, false, "final", map[string]any{
			"mailFrom": "alice@alpha.test", "rcptTo": []string{"a@remote.example"}, "messageId": id,
		})
		f.queue(env, "a@remote.example", id, at, store.QueueStateDone, "")
		// A relayed leg sharing the instant.
		f.queue(fmt.Sprintf("relay%d", i), "r@remote.example", "", at, store.QueueStateDone, "")
	}
	window := url.Values{"date_from": {f.base.Format(time.RFC3339)}, "date_to": {f.base.Add(time.Hour).Format(time.RFC3339)}}
	key := func(e sentItem) string { return fmt.Sprint(e["source"], e["envelope_id"]) }
	for limit := 1; limit <= 2*n+1; limit++ {
		seen := map[string]int{}
		params := url.Values{"limit": {fmt.Sprint(limit)}}
		for k, v := range window {
			params[k] = v
		}
		last := ""
		for pages := 0; ; pages++ {
			if pages > 3*n {
				t.Fatalf("limit %d: paging does not end", limit)
			}
			items, next := f.get(f.adminKey, params)
			for _, e := range items {
				seen[key(e)]++
				at := e["at"].(string)
				if last != "" && at > last {
					t.Errorf("limit %d: order %s after %s", limit, at, last)
				}
				last = at
			}
			if next == nil {
				break
			}
			params.Set("before_us", *next)
		}
		if len(seen) != 2*n {
			t.Errorf("limit %d: %d distinct entries, want %d: %v", limit, len(seen), 2*n, seen)
		}
		for k, c := range seen {
			if c != 1 || strings.HasPrefix(k, "received") {
				t.Errorf("limit %d: entry %s seen %d times", limit, k, c)
			}
		}
	}
}

func TestMessageResearch_Sent_OperatorScope(t *testing.T) {
	f := newSentFixture(t)
	f.submission("env-a", f.base, 0, false, "final", map[string]any{"mailFrom": "alice@alpha.test", "rcptTo": []string{"x@remote.example"}})
	f.submission("env-b", f.base, 0, true, "final", map[string]any{"mailFrom": "alice@elsewhere.test", "rcptTo": []string{"x@alpha.test"}})
	f.submission("env-none", f.base, 0, false, "final", nil)
	for _, c := range []struct {
		domain string
		want   string
	}{{"alpha.test", "env-a"}, {"beta.test", ""}} {
		opKey := domainOperatorKey(t, f, c.domain)
		items, _ := f.get(opKey, url.Values{})
		var got []string
		for _, e := range items {
			if e["source"] == "sent" {
				got = append(got, e["envelope_id"].(string))
			}
		}
		if strings.Join(got, ",") != c.want {
			t.Errorf("operator of %s sees %v, want %q", c.domain, got, c.want)
		}
	}
}

func domainOperatorKey(t *testing.T, f *sentFixture, domain string) string {
	t.Helper()
	ctx := context.Background()
	opID := f.h.createPrincipal(f.adminKey, "op-"+strings.TrimSuffix(domain, ".test")+"@alpha.test")
	op, err := f.h.h.Store.Meta().GetPrincipalByID(ctx, store.PrincipalID(opID))
	if err != nil {
		t.Fatalf("GetPrincipalByID: %v", err)
	}
	op.Flags = store.PrincipalFlagAdmin
	if err := f.h.h.Store.Meta().UpdatePrincipal(ctx, op); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}
	grantDomainOperator(t, f.h, store.PrincipalID(opID), domain)
	_, key := f.h.createAPIKey(f.adminKey, opID)
	return key
}
