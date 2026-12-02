package email_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/protojmap/mail/email"
	"github.com/hanshuebner/herold/internal/protojmap/mail/mailbox"
	"github.com/hanshuebner/herold/internal/protojmap/mail/thread"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storepg"
	"github.com/hanshuebner/herold/internal/testharness"
)

type fixture struct {
	srv      *testharness.Server
	pid      store.PrincipalID
	inbox    store.Mailbox
	client   *http.Client
	baseURL  string
	apiKey   string
	registry *protojmap.CapabilityRegistry
}

func setupFixture(t *testing.T) *fixture {
	t.Helper()
	// Use a real on-disk SQLite store rather than the fakestore default,
	// so the email tests exercise the production schema and primitive
	// semantics (move-preserves-seen, M:N membership transitions, …).
	// Fakestore drifts from the SQL backends in subtle ways and silently
	// hid this regression for months; the email package is too close to
	// the persistence layer to tolerate that.
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	st := email.OpenSQLiteStore(t, clk)
	return setupFixtureWithStore(t, st, clk, "alice@example.test")
}

// setupFixturePostgres is setupFixture's Postgres counterpart: same
// fixture wiring, opened against HEROLD_PG_DSN instead of an on-disk
// SQLite file. Skips the test when HEROLD_PG_DSN is unset or the
// connection cannot be established, so tests that use it run as a
// no-op locally without a running Postgres and as a real parity check
// in CI's storepg leg. Unlike setupFixture, the principal's canonical
// email is unique per call (nanosecond-suffixed): storepg.Open connects
// to a persistent database rather than a fresh per-test file, so a fixed
// address would collide with a still-registered principal left behind
// by an earlier run against the same database.
func setupFixturePostgres(t *testing.T) *fixture {
	t.Helper()
	dsn := os.Getenv("HEROLD_PG_DSN")
	if dsn == "" {
		t.Skip("HEROLD_PG_DSN not set; skipping Postgres leg")
	}
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	st, err := storepg.Open(context.Background(), dsn, t.TempDir(), nil, clk)
	if err != nil {
		t.Skipf("storepg.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	canonicalEmail := fmt.Sprintf("alice-%d@example.test", time.Now().UnixNano())
	return setupFixtureWithStore(t, st, clk, canonicalEmail)
}

// setupFixtureWithStore is setupFixture's backend-agnostic body: it wires
// the JMAP registry + listener on top of a pre-opened store.Store, so the
// same fixture logic runs unchanged against SQLite (setupFixture) or
// Postgres (setupFixturePostgres), letting store-agnostic query.go logic
// bugs (e.g. re #207) be pinned on both backends. The caller owns st's
// lifecycle (open + t.Cleanup(Close)).
func setupFixtureWithStore(t *testing.T, st store.Store, clk clock.Clock, canonicalEmail string) *fixture {
	t.Helper()
	srv, _ := testharness.Start(t, testharness.Options{
		Store:     st,
		Clock:     clk,
		Listeners: []testharness.ListenerSpec{{Name: "jmap", Protocol: "jmap"}},
	})

	ctx := context.Background()
	p, err := srv.Store.Meta().InsertPrincipal(ctx, store.Principal{
		Kind:           store.PrincipalKindUser,
		CanonicalEmail: canonicalEmail,
	})
	if err != nil {
		t.Fatalf("InsertPrincipal: %v", err)
	}
	plaintext := "hk_test_alice_" + fmt.Sprintf("%d", p.ID)
	hash := protoadmin.HashAPIKey(plaintext)
	if _, err := srv.Store.Meta().InsertAPIKey(ctx, store.APIKey{
		PrincipalID: p.ID,
		Hash:        hash,
		Name:        "test",
	}); err != nil {
		t.Fatalf("InsertAPIKey: %v", err)
	}
	inbox, err := srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: p.ID,
		Name:        "INBOX",
		Attributes:  store.MailboxAttrInbox,
	})
	if err != nil {
		t.Fatalf("InsertMailbox: %v", err)
	}

	dir := directory.New(srv.Store.Meta(), srv.Logger, srv.Clock, nil)
	jmapServ := protojmap.NewServer(srv.Store, dir, nil, srv.Logger, srv.Clock, protojmap.Options{DefaultMethodDeadline: testharness.JMAPTestMethodDeadline})
	mailbox.Register(jmapServ.Registry(), srv.Store, srv.Logger, srv.Clock)
	email.Register(jmapServ.Registry(), srv.Store, srv.Logger, srv.Clock)
	thread.Register(jmapServ.Registry(), srv.Store, srv.Logger, srv.Clock)
	// Drain background goroutines before the store closes. Registered after
	// the st.Close() cleanup so it runs first (t.Cleanup is LIFO), preventing
	// background SQLite part-index writes from racing t.TempDir RemoveAll.
	t.Cleanup(func() { email.WaitBackgroundWrites(jmapServ.Registry()) })

	if err := srv.AttachJMAP("jmap", jmapServ, protojmap.ListenerModePlain); err != nil {
		t.Fatalf("AttachJMAP: %v", err)
	}
	client, base := srv.DialJMAPByName(ctx, "jmap")
	return &fixture{srv: srv, pid: p.ID, inbox: inbox, client: client, baseURL: base, apiKey: plaintext, registry: jmapServ.Registry()}
}

func (f *fixture) invoke(t *testing.T, method string, args any, using ...protojmap.CapabilityID) (string, json.RawMessage) {
	t.Helper()
	if len(using) == 0 {
		using = []protojmap.CapabilityID{protojmap.CapabilityCore, protojmap.CapabilityMail}
	}
	argsBytes, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	body := map[string]any{
		"using":       using,
		"methodCalls": []any{[]any{method, json.RawMessage(argsBytes), "c0"}},
	}
	bodyBytes, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, f.baseURL+"/jmap", bytes.NewReader(bodyBytes))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+f.apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, respBody)
	}
	var envelope struct {
		MethodResponses []protojmap.Invocation `json:"methodResponses"`
	}
	if err := json.Unmarshal(respBody, &envelope); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, respBody)
	}
	if len(envelope.MethodResponses) != 1 {
		t.Fatalf("got %d method responses, want 1: %s", len(envelope.MethodResponses), respBody)
	}
	return envelope.MethodResponses[0].Name, envelope.MethodResponses[0].Args
}

// putBlob inserts body into the blob store and returns the BlobRef.
func (f *fixture) putBlob(t *testing.T, body string) store.BlobRef {
	t.Helper()
	ref, err := f.srv.Store.Blobs().Put(context.Background(), strings.NewReader(body))
	if err != nil {
		t.Fatalf("Blobs.Put: %v", err)
	}
	return ref
}

// insertMessage stores a message in the inbox via the store directly.
// Used by tests that exercise the read path without driving Email/set.
func (f *fixture) insertMessage(t *testing.T, body, subject, from, to string, kw []string, ftsText string) store.Message {
	t.Helper()
	ref := f.putBlob(t, body)
	now := f.srv.Clock.Now()
	msg := store.Message{
		InternalDate: now,
		ReceivedAt:   now,
		Size:         ref.Size,
		Blob:         ref,
		Envelope: store.Envelope{
			Subject: subject,
			From:    from,
			To:      to,
			Date:    now,
		},
	}
	uid, modseq, err := f.srv.Store.Meta().InsertMessage(context.Background(), msg, []store.MessageMailbox{{MailboxID: f.inbox.ID, Keywords: kw}})
	if err != nil {
		t.Fatalf("InsertMessage: %v", err)
	}
	msg.UID = uid
	msg.ModSeq = modseq
	msg.ID = mostRecentMessageID(t, f)
	if ftsText != "" {
		if err := f.srv.Store.FTS().IndexMessage(context.Background(), msg, ftsText); err != nil {
			t.Fatalf("FTS index: %v", err)
		}
	}
	return msg
}

// mostRecentMessageID returns the latest EntityKindEmail/Created
// MessageID for the principal.
func mostRecentMessageID(t *testing.T, f *fixture) store.MessageID {
	t.Helper()
	feed, err := f.srv.Store.Meta().ReadChangeFeed(context.Background(), f.pid, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed: %v", err)
	}
	var last store.MessageID
	for _, e := range feed {
		if e.Kind == store.EntityKindEmail && e.Op == store.ChangeOpCreated {
			last = store.MessageID(e.EntityID)
		}
	}
	if last == 0 {
		t.Fatalf("no email created in feed")
	}
	return last
}

// -- tests --------------------------------------------------------

func TestEmail_Get_Envelope_Properties(t *testing.T) {
	f := setupFixture(t)
	body := "From: sender@example.test\r\nTo: rcpt@example.test\r\nSubject: Hi\r\n\r\nbody"
	m := f.insertMessage(t, body, "Hi", "sender@example.test", "rcpt@example.test", nil, "")

	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{fmt.Sprintf("%d", m.ID)},
	})
	var resp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.List) != 1 {
		t.Fatalf("got %d messages, want 1: %s", len(resp.List), raw)
	}
	got := resp.List[0]
	if got["subject"] != "Hi" {
		t.Errorf("subject = %v, want Hi", got["subject"])
	}
	if got["size"] == nil {
		t.Errorf("size missing")
	}
	from, ok := got["from"].([]any)
	if !ok || len(from) == 0 {
		t.Errorf("from missing or wrong shape: %v", got["from"])
	}
}

func TestEmail_Get_BodyValues_TruncatedAt(t *testing.T) {
	f := setupFixture(t)
	long := strings.Repeat("abcdefghij", 100) // 1000 chars
	body := "From: x@example.test\r\nTo: y@example.test\r\nSubject: long\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + long
	m := f.insertMessage(t, body, "long", "x@example.test", "y@example.test", nil, "")

	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId":           protojmap.AccountIDForPrincipal(f.pid),
		"ids":                 []string{fmt.Sprintf("%d", m.ID)},
		"fetchTextBodyValues": true,
		"maxBodyValueBytes":   50,
	})
	var resp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.List) != 1 {
		t.Fatalf("got %d, want 1: %s", len(resp.List), raw)
	}
	bodyValues, _ := resp.List[0]["bodyValues"].(map[string]any)
	if len(bodyValues) == 0 {
		t.Fatalf("bodyValues empty: %s", raw)
	}
	for _, v := range bodyValues {
		bv := v.(map[string]any)
		val, _ := bv["value"].(string)
		if len(val) > 50 {
			t.Errorf("value len %d > 50 (truncation not applied)", len(val))
		}
		if !bv["isTruncated"].(bool) {
			t.Errorf("isTruncated false on a clearly-truncated body")
		}
	}
}

func TestEmail_Set_Create_FromBlob(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: hello\r\n\r\nhello world"
	ref := f.putBlob(t, body)

	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"create": map[string]any{
			"new1": map[string]any{
				"blobId":     ref.Hash,
				"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
				"keywords":   map[string]bool{"$seen": true},
			},
		},
	})
	var resp struct {
		Created    map[string]map[string]any `json:"created"`
		NotCreated map[string]any            `json:"notCreated"`
		NewState   string                    `json:"newState"`
		OldState   string                    `json:"oldState"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.Created) != 1 {
		t.Fatalf("created=%v notCreated=%v", resp.Created, resp.NotCreated)
	}
	if resp.NewState == resp.OldState {
		t.Errorf("state did not advance: old=%q new=%q", resp.OldState, resp.NewState)
	}
	// Verify the message landed in the store.
	feed, _ := f.srv.Store.Meta().ReadChangeFeed(context.Background(), f.pid, 0, 1000)
	var emailCreated int
	for _, e := range feed {
		if e.Kind == store.EntityKindEmail && e.Op == store.ChangeOpCreated {
			emailCreated++
		}
	}
	if emailCreated != 1 {
		t.Errorf("expected 1 email-created entry, got %d", emailCreated)
	}
}

func TestEmail_Set_Update_Keywords(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: hi\r\n\r\nhi"
	m := f.insertMessage(t, body, "hi", "a@example.test", "b@example.test", nil, "")

	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", m.ID): map[string]any{
				"keywords/$seen": true,
			},
		},
	})
	var resp struct {
		Updated    map[string]any `json:"updated"`
		NotUpdated map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.Updated) != 1 {
		t.Fatalf("updated=%v notUpdated=%v", resp.Updated, resp.NotUpdated)
	}
	got, _ := f.srv.Store.Meta().GetMessage(context.Background(), m.ID)
	if got.Flags&store.MessageFlagSeen == 0 {
		t.Fatalf("$seen flag not applied: flags=%v", got.Flags)
	}
}

func TestEmail_Query_TextPredicate_BackedByFTS(t *testing.T) {
	f := setupFixture(t)
	f.insertMessage(t,
		"From: a@example.test\r\nTo: b@example.test\r\nSubject: payment reminder\r\n\r\nPlease pay the attached invoice promptly.",
		"payment reminder", "a@example.test", "b@example.test", nil,
		"Please pay the attached invoice promptly.")
	matchID := mostRecentMessageID(t, f)
	f.insertMessage(t,
		"From: a@example.test\r\nTo: b@example.test\r\nSubject: kittens\r\n\r\ncute pictures",
		"kittens", "a@example.test", "b@example.test", nil,
		"cute pictures")

	_, raw := f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter":    map[string]any{"body": "invoice"},
	})
	var resp struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	want := fmt.Sprintf("%d", matchID)
	if len(resp.IDs) != 1 || resp.IDs[0] != want {
		t.Fatalf("ids=%v want [%s] (raw=%s)", resp.IDs, want, raw)
	}
}

// TestEmail_Query_AllMailWithContact_UnionOfAddresses is the JMAP-layer
// acceptance test for the herold #198 "all mail with this person" flow:
// the suite's ContactsDetailView.svelte builds an OR filter across a
// contact's several e-mail addresses (allMailUrl joins them with
// " OR "; the client query parser turns that into a JMAP
// {operator:"OR", conditions:[{text:addr1}, ...]} filter). The result
// must be the union of mail from every one of the contact's addresses
// -- not just the first, which is what the maintainer's round-2
// verification found broken -- and must exclude an unrelated sender who
// merely shares the contact's first name (the round-2 over-match this
// ticket already fixed, pinned here so a future regression can't
// reintroduce it alongside the union fix).
func TestEmail_Query_AllMailWithContact_UnionOfAddresses(t *testing.T) {
	f := setupFixture(t)

	addrs := []string{
		"andreasrosenthal9@gmail.com",
		"andreas.rosenthal@lamberti.at",
		"rosenthal@deepick.eu",
	}

	// One message from each of the contact's three addresses.
	var wantIDs []string
	for i, addr := range addrs {
		m := f.insertMessage(t,
			fmt.Sprintf("From: %s\r\nTo: alice@example.test\r\nSubject: msg %d\r\n\r\nbody %d", addr, i, i),
			fmt.Sprintf("msg %d", i), addr, "alice@example.test", nil, "")
		wantIDs = append(wantIDs, fmt.Sprintf("%d", m.ID))
	}

	// An unrelated sender sharing only the contact's first name
	// ("Andreas") -- must not appear in the result.
	f.insertMessage(t,
		"From: Andreas Unrelated <andreas.unrelated@example.test>\r\nTo: alice@example.test\r\nSubject: hi\r\n\r\nhi there",
		"hi", "Andreas Unrelated <andreas.unrelated@example.test>", "alice@example.test", nil, "")

	conditions := make([]map[string]any, len(addrs))
	for i, addr := range addrs {
		conditions[i] = map[string]any{"text": addr}
	}
	_, raw := f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter": map[string]any{
			"operator":   "OR",
			"conditions": conditions,
		},
	})
	var resp struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	gotSet := map[string]bool{}
	for _, id := range resp.IDs {
		gotSet[id] = true
	}
	for _, want := range wantIDs {
		if !gotSet[want] {
			t.Errorf("missing message %s (mail from one of the contact's own addresses) in results: %v (raw=%s)", want, resp.IDs, raw)
		}
	}
	if len(resp.IDs) != len(wantIDs) {
		t.Errorf("want exactly the %d messages from the contact's addresses (no more, no less), got %d: %v (raw=%s)", len(wantIDs), len(resp.IDs), resp.IDs, raw)
	}
}

// TestEmail_Get_NilIDs_Refused asserts that Email/get with ids: null
// returns a method-level error per REQ-PERF-INDEX-04. The wire type is
// requestTooLarge (RFC 8621-canonical); the internal kind classifier
// is unindexedScan so the request is counted on
// herold_request_unindexed_refused_total. The check here is on the
// wire shape only; the metric is exercised in protojmap-level tests.
func TestEmail_Get_NilIDs_Refused(t *testing.T) {
	f := setupFixture(t)
	name, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       nil,
	})
	if name != "error" {
		t.Fatalf("expected method-level error, got %q (raw=%s)", name, raw)
	}
	var got struct {
		Type        string `json:"type"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if got.Type != "requestTooLarge" {
		t.Fatalf("type = %q, want requestTooLarge (raw=%s)", got.Type, raw)
	}
}

// TestEmail_Query_HasKeyword_FastPath exercises the SQL pushdown for
// hasKeyword and notKeyword filters (issue #104). Before the pushdown
// the suite's "Important" tab fell through to the slow path's
// listPrincipalMessages, which loaded every message owned by the
// principal and filtered in Go — fatal at 278k+ rows. The fast path
// must return the matching ids for both a custom keyword and a system
// flag without changing the wire-form Email/query result.
func TestEmail_Query_HasKeyword_FastPath(t *testing.T) {
	f := setupFixture(t)

	// Three messages: one with $important, one with $seen, one plain.
	important := f.insertMessage(t,
		"From: a@example.test\r\nTo: b@example.test\r\nSubject: imp\r\n\r\nbody",
		"imp", "a@example.test", "b@example.test", []string{"$important"}, "")
	seen := f.insertMessage(t,
		"From: a@example.test\r\nTo: b@example.test\r\nSubject: seen\r\n\r\nbody",
		"seen", "a@example.test", "b@example.test", nil, "")
	plain := f.insertMessage(t,
		"From: a@example.test\r\nTo: b@example.test\r\nSubject: plain\r\n\r\nbody",
		"plain", "a@example.test", "b@example.test", nil, "")

	// Apply $seen via UpdateMessageFlags so the system-flag bitmask
	// path is exercised end to end.
	if _, err := f.srv.Store.Meta().UpdateMessageFlags(context.Background(),
		seen.ID, f.inbox.ID, store.MessageFlagSeen, 0, nil, nil, 0); err != nil {
		t.Fatalf("set $seen: %v", err)
	}

	// hasKeyword "$important" — only the $important-tagged row.
	_, raw := f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter":    map[string]any{"hasKeyword": "$important"},
	})
	var resp struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal hasKeyword: %v: %s", err, raw)
	}
	want := fmt.Sprintf("%d", important.ID)
	if len(resp.IDs) != 1 || resp.IDs[0] != want {
		t.Fatalf("hasKeyword $important ids = %v, want [%s] (raw=%s)", resp.IDs, want, raw)
	}

	// hasKeyword "$seen" — only the row whose system flag bit is set.
	_, raw = f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter":    map[string]any{"hasKeyword": "$seen"},
	})
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal hasKeyword $seen: %v: %s", err, raw)
	}
	want = fmt.Sprintf("%d", seen.ID)
	if len(resp.IDs) != 1 || resp.IDs[0] != want {
		t.Fatalf("hasKeyword $seen ids = %v, want [%s] (raw=%s)", resp.IDs, want, raw)
	}

	// notKeyword "$important" — every row that is NOT tagged.
	_, raw = f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter":    map[string]any{"notKeyword": "$important"},
	})
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal notKeyword: %v: %s", err, raw)
	}
	if len(resp.IDs) != 2 {
		t.Fatalf("notKeyword $important len(ids) = %d, want 2 (raw=%s)", len(resp.IDs), raw)
	}
	importantStr := fmt.Sprintf("%d", important.ID)
	for _, id := range resp.IDs {
		if id == importantStr {
			t.Fatalf("notKeyword $important returned $important id %s (raw=%s)", id, raw)
		}
	}
	_ = plain // referenced for clarity that the third row exists in the fixture
}

// TestEmail_Query_AndOfBeforeAndInMailboxOtherThan_FastPath verifies
// REQ-PERF-INDEX-10: the wire shape produced by the SPA's
// `applyTrashJunkExclusion` (`{operator: AND, conditions: [{before},
// {inMailboxOtherThan}]}`) must engage the same SQL fast path as the
// flat shape `{before, inMailboxOtherThan}` and complete well within
// the standard 1 s deadline. Reported 2026-05-10: against admin's
// 278k-message corpus, the wrapped shape used to drop to the slow
// `listPrincipalMessages` path and trip the deadline.
func TestEmail_Query_AndOfBeforeAndInMailboxOtherThan_FastPath(t *testing.T) {
	f := setupFixture(t)
	ctx := context.Background()

	trash, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Trash",
		Attributes:  store.MailboxAttrTrash,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Trash: %v", err)
	}
	junk, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Junk",
		Attributes:  store.MailboxAttrJunk,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Junk: %v", err)
	}

	// Two messages in the inbox at distinct receivedAt timestamps so
	// `before:` actually discriminates. The fixture clock starts at
	// 2026-01-01; we insert "old" at clock-now, then advance one year
	// and insert "new". A `before:2026-06-01` cutoff filters in only
	// the old message.
	oldBody := "From: a@example.test\r\nTo: b@example.test\r\nSubject: old\r\n\r\nbody"
	old := f.insertMessage(t, oldBody, "old", "a@example.test", "b@example.test", nil, "")
	f.srv.Advance(365 * 24 * time.Hour)
	newBody := "From: a@example.test\r\nTo: b@example.test\r\nSubject: new\r\n\r\nbody"
	_ = f.insertMessage(t, newBody, "new", "a@example.test", "b@example.test", nil, "")

	cutoff := "2026-06-01T00:00:00Z"
	args := map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter": map[string]any{
			"operator": "AND",
			"conditions": []any{
				map[string]any{"before": cutoff},
				map[string]any{"inMailboxOtherThan": []string{
					fmt.Sprintf("%d", trash.ID),
					fmt.Sprintf("%d", junk.ID),
				}},
			},
		},
	}

	start := time.Now()
	_, raw := f.invoke(t, "Email/query", args)
	elapsed := time.Since(start)

	// REQ-PERF-DEADLINE-01: 1 s budget. The fast-path SQL plan against
	// two rows on an in-process SQLite store must complete in well
	// under that on any plausible hardware, but be generous to keep
	// the assertion stable on slow CI runners.
	if elapsed > 1*time.Second {
		t.Fatalf("AND-shaped Email/query took %v, want <1s (fast path not engaged?)", elapsed)
	}

	var resp struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	want := fmt.Sprintf("%d", old.ID)
	if len(resp.IDs) != 1 || resp.IDs[0] != want {
		t.Fatalf("AND-shape ids = %v, want [%s] (raw=%s)", resp.IDs, want, raw)
	}

	// Cross-check: the equivalent flat shape returns the same ids,
	// so the AND-flatten path is genuinely equivalent — not a parallel
	// implementation that drifts.
	flatArgs := map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter": map[string]any{
			"before": cutoff,
			"inMailboxOtherThan": []string{
				fmt.Sprintf("%d", trash.ID),
				fmt.Sprintf("%d", junk.ID),
			},
		},
	}
	_, flatRaw := f.invoke(t, "Email/query", flatArgs)
	var flatResp struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(flatRaw, &flatResp); err != nil {
		t.Fatalf("unmarshal flat: %v: %s", err, flatRaw)
	}
	if len(flatResp.IDs) != len(resp.IDs) || (len(flatResp.IDs) > 0 && flatResp.IDs[0] != resp.IDs[0]) {
		t.Fatalf("AND-shape and flat-shape ids differ: AND=%v flat=%v", resp.IDs, flatResp.IDs)
	}
}

// TestEmail_Query_AndOfTwoInMailbox_MatchesMultiMembershipMessage pins
// re #402: a message that is a member of several mailboxes (Gmail-style
// labels) must match an AND of distinct inMailbox conditions naming
// mailboxes it actually belongs to, and must not match an AND naming a
// mailbox it does not belong to. Before the fix, listAccountMessages
// surfaced the message as one store.Message row per mailbox membership,
// each carrying only that row's own MailboxID, so the Go-side matcher
// could never satisfy two different inMailbox conditions on the same
// row and the AND was unsatisfiable.
func TestEmail_Query_AndOfTwoInMailbox_MatchesMultiMembershipMessage(t *testing.T) {
	testEmail_Query_AndOfTwoInMailbox_MatchesMultiMembershipMessage(t, setupFixture(t))
}

// TestEmail_Query_AndOfTwoInMailbox_MatchesMultiMembershipMessage_Postgres
// is the Postgres leg: the fix touches listAccountMessages, which is
// backend-agnostic Go code layered over store.Metadata.ListMessages /
// AddMessageToMailbox, so both backends need direct coverage. Skips
// when HEROLD_PG_DSN is not set.
func TestEmail_Query_AndOfTwoInMailbox_MatchesMultiMembershipMessage_Postgres(t *testing.T) {
	testEmail_Query_AndOfTwoInMailbox_MatchesMultiMembershipMessage(t, setupFixturePostgres(t))
}

func testEmail_Query_AndOfTwoInMailbox_MatchesMultiMembershipMessage(t *testing.T, f *fixture) {
	ctx := context.Background()

	label, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Label",
	})
	if err != nil {
		t.Fatalf("InsertMailbox Label: %v", err)
	}
	junk, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Junk",
		Attributes:  store.MailboxAttrJunk,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Junk: %v", err)
	}
	other, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Other",
	})
	if err != nil {
		t.Fatalf("InsertMailbox Other: %v", err)
	}

	// The message lives in both the label mailbox and Junk, but not in
	// "Other".
	m := f.insertMessage(t,
		"From: a@example.test\r\nTo: b@example.test\r\nSubject: multi\r\n\r\nbody",
		"multi", "a@example.test", "b@example.test", nil, "")
	if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, m.ID, label.ID); err != nil {
		t.Fatalf("AddMessageToMailbox label: %v", err)
	}
	if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, m.ID, junk.ID); err != nil {
		t.Fatalf("AddMessageToMailbox junk: %v", err)
	}
	wantID := fmt.Sprintf("%d", m.ID)

	// A second message that only sits in the label mailbox, to prove
	// the AND(label, junk) case below does not just return "everything
	// in the label mailbox".
	f.insertMessage(t,
		"From: a@example.test\r\nTo: b@example.test\r\nSubject: label-only\r\n\r\nbody",
		"label-only", "a@example.test", "b@example.test", nil, "")
	labelOnlyID := mostRecentMessageID(t, f)
	if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, labelOnlyID, label.ID); err != nil {
		t.Fatalf("AddMessageToMailbox label (label-only msg): %v", err)
	}

	labelJmapID := fmt.Sprintf("%d", label.ID)
	junkJmapID := fmt.Sprintf("%d", junk.ID)
	otherJmapID := fmt.Sprintf("%d", other.ID)

	// AND(inMailbox label, inMailbox junk) matches only the
	// multi-membership message.
	_, raw := f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter": map[string]any{
			"operator": "AND",
			"conditions": []any{
				map[string]any{"inMailbox": labelJmapID},
				map[string]any{"inMailbox": junkJmapID},
			},
		},
	})
	var resp struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal AND(label,junk): %v: %s", err, raw)
	}
	if len(resp.IDs) != 1 || resp.IDs[0] != wantID {
		t.Fatalf("AND(inMailbox label, inMailbox junk) ids = %v, want [%s] (raw=%s)", resp.IDs, wantID, raw)
	}

	// The exact wire shape from the report: AND(inMailbox label,
	// OR(inMailbox junk, inMailbox other)).
	_, raw = f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter": map[string]any{
			"operator": "AND",
			"conditions": []any{
				map[string]any{"inMailbox": labelJmapID},
				map[string]any{
					"operator": "OR",
					"conditions": []any{
						map[string]any{"inMailbox": junkJmapID},
						map[string]any{"inMailbox": otherJmapID},
					},
				},
			},
		},
	})
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal AND(label,OR(junk,other)): %v: %s", err, raw)
	}
	if len(resp.IDs) != 1 || resp.IDs[0] != wantID {
		t.Fatalf("AND(inMailbox label, OR(inMailbox junk, inMailbox other)) ids = %v, want [%s] (raw=%s)", resp.IDs, wantID, raw)
	}

	// AND(inMailbox label, NOT inMailboxOtherThan [label, junk]) matches
	// neither message (re #459): insertMessage always also files a new
	// message in f.inbox, so both m and the label-only message carry a
	// membership -- Inbox -- outside {label, junk}. Per RFC 8621 section
	// 4.4.1, inMailboxOtherThan[label,junk] is therefore true for both
	// ("in at least one Mailbox not in this list"), so its NOT is false
	// and the AND cannot match either message. Before #459 fixed
	// matchConditionWithAttachments to the spec's "at least one other"
	// test, this filter evaluated inMailboxOtherThan as "in none of
	// these", which m and the label-only message both failed (each has
	// a membership in the list) regardless of their Inbox membership --
	// so NOT inverted that failure into a match. The union-merge
	// coverage this block originally pinned (re #402: matching evaluated
	// against the complete mailbox set, not one per-membership row) is
	// still exercised, just with the corrected expected outcome.
	_, raw = f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter": map[string]any{
			"operator": "AND",
			"conditions": []any{
				map[string]any{"inMailbox": labelJmapID},
				map[string]any{
					"operator": "NOT",
					"conditions": []any{
						map[string]any{"inMailboxOtherThan": []string{labelJmapID, junkJmapID}},
					},
				},
			},
		},
	})
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal AND(label,NOT inMailboxOtherThan): %v: %s", err, raw)
	}
	if len(resp.IDs) != 0 {
		t.Fatalf("AND(inMailbox label, NOT inMailboxOtherThan [label, junk]) ids = %v, want [] (raw=%s)", resp.IDs, raw)
	}

	// AND(inMailbox label, inMailbox other) matches nothing: the
	// message is not in "Other".
	_, raw = f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter": map[string]any{
			"operator": "AND",
			"conditions": []any{
				map[string]any{"inMailbox": labelJmapID},
				map[string]any{"inMailbox": otherJmapID},
			},
		},
	})
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal AND(label,other): %v: %s", err, raw)
	}
	if len(resp.IDs) != 0 {
		t.Fatalf("AND(inMailbox label, inMailbox other) ids = %v, want [] (raw=%s)", resp.IDs, raw)
	}
}

// TestEmail_Query_InMailboxOtherThan_MatchesMessageAlsoInExcludedMailbox
// pins re #459: a message filed in both Inbox and Trash must still
// match an `inMailboxOtherThan: [Trash, Junk]` condition, per RFC 8621
// section 4.4.1 ("An Email must be in at least one Mailbox not in this
// list to match the condition"). Before the fix,
// matchConditionWithAttachments rejected a message for being in ANY
// listed mailbox -- "in none of these" rather than "in at least one
// other" -- so this exact message, visible in the Inbox, disappeared
// from every search that excluded Trash. The filter also carries a
// `text` predicate matching all three messages below: `text` is not
// SQL-pushable (fastquery.go's mergeFlatFilterIntoOpts), so the request
// is forced through matchConditionWithAttachments -- the reported
// Android search used the same shape (`{text, inMailboxOtherThan}`) for
// the same reason. A bare `inMailboxOtherThan` filter with no other
// unpushable predicate instead reaches the SQL fast path
// (Metadata.QueryEmailFast), which implements the opposite semantics on
// purpose per #310 and is out of scope here (see the issue comment).
func TestEmail_Query_InMailboxOtherThan_MatchesMessageAlsoInExcludedMailbox(t *testing.T) {
	testEmail_Query_InMailboxOtherThan_MatchesMessageAlsoInExcludedMailbox(t, setupFixture(t))
}

// TestEmail_Query_InMailboxOtherThan_MatchesMessageAlsoInExcludedMailbox_Postgres
// is the Postgres leg: the fix touches matchConditionWithAttachments,
// which is backend-agnostic Go code layered over the store.Message
// union listAccountMessages/loadMessageForPrincipal already produce, so
// both backends need direct coverage. Skips when HEROLD_PG_DSN is not
// set.
func TestEmail_Query_InMailboxOtherThan_MatchesMessageAlsoInExcludedMailbox_Postgres(t *testing.T) {
	testEmail_Query_InMailboxOtherThan_MatchesMessageAlsoInExcludedMailbox(t, setupFixturePostgres(t))
}

func testEmail_Query_InMailboxOtherThan_MatchesMessageAlsoInExcludedMailbox(t *testing.T, f *fixture) {
	ctx := context.Background()

	trash, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Trash",
		Attributes:  store.MailboxAttrTrash,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Trash: %v", err)
	}
	junk, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Junk",
		Attributes:  store.MailboxAttrJunk,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Junk: %v", err)
	}

	// dual: filed in both Inbox (insertMessage's default) and Trash.
	// Must match: it has a membership (Inbox) outside the exclusion list.
	dual := f.insertMessage(t,
		"From: a@example.test\r\nTo: b@example.test\r\nSubject: dual\r\n\r\nbody",
		"dual", "a@example.test", "b@example.test", nil, "quisquam searchterm dual")
	if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, dual.ID, trash.ID); err != nil {
		t.Fatalf("AddMessageToMailbox trash (dual): %v", err)
	}

	// trashOnly: filed in Inbox then removed, leaving only Trash. Must
	// stay excluded: every membership it has is in the exclusion list.
	trashOnly := f.insertMessage(t,
		"From: a@example.test\r\nTo: b@example.test\r\nSubject: trashOnly\r\n\r\nbody",
		"trashOnly", "a@example.test", "b@example.test", nil, "quisquam searchterm trashonly")
	if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, trashOnly.ID, trash.ID); err != nil {
		t.Fatalf("AddMessageToMailbox trash (trashOnly): %v", err)
	}
	if err := f.srv.Store.Meta().RemoveMessageFromMailbox(ctx, trashOnly.ID, f.inbox.ID); err != nil {
		t.Fatalf("RemoveMessageFromMailbox inbox (trashOnly): %v", err)
	}

	// noMailbox: filed in Inbox then removed from it. RemoveMessageFromMailbox
	// deletes the messages row outright once its last membership is gone
	// (storesqlite/storepg both purge on remaining==0), so a message can
	// never persist with zero real mailbox memberships; this exercises
	// that removing the only mailbox leaves nothing for the query to find,
	// which is what "in no mailbox at all is still excluded" reduces to
	// in practice.
	noMailbox := f.insertMessage(t,
		"From: a@example.test\r\nTo: b@example.test\r\nSubject: noMailbox\r\n\r\nbody",
		"noMailbox", "a@example.test", "b@example.test", nil, "quisquam searchterm nomailbox")
	if err := f.srv.Store.Meta().RemoveMessageFromMailbox(ctx, noMailbox.ID, f.inbox.ID); err != nil {
		t.Fatalf("RemoveMessageFromMailbox inbox (noMailbox): %v", err)
	}

	trashJmapID := fmt.Sprintf("%d", trash.ID)
	junkJmapID := fmt.Sprintf("%d", junk.ID)

	_, raw := f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter": map[string]any{
			"text":               "quisquam searchterm",
			"inMailboxOtherThan": []string{trashJmapID, junkJmapID},
		},
	})
	var resp struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	wantID := fmt.Sprintf("%d", dual.ID)
	if len(resp.IDs) != 1 || resp.IDs[0] != wantID {
		t.Fatalf("ids = %v, want [%s] (the Inbox+Trash message; trashOnly %d and noMailbox %d must stay excluded) (raw=%s)",
			resp.IDs, wantID, trashOnly.ID, noMailbox.ID, raw)
	}
}

// TestEmail_Query_KeywordPredicates_AgreeWithEmailGet_AcrossMultiMembership
// pins the re #402 verifier-round follow-up: listAccountMessages'
// merged store.Message must expose the SAME membership's Flags/
// Keywords that Email/get renders (GetMessage's ORDER BY mailbox_id
// tie-break), for a message filed under mailboxes whose insertion
// order (MailboxID) differs from their name order (the order
// ListMailboxes returns them in). "Zeta" is inserted before "Alpha" so
// Zeta gets the lower MailboxID -- the canonical membership -- while
// Alpha sorts first alphabetically; $seen is set on Zeta only. Before
// this fix, listAccountMessages kept whichever membership
// ListMailboxes (ORDER BY name) visited first -- Alpha, which does not
// carry $seen -- so AND(inMailbox alpha, inMailbox zeta, hasKeyword
// $seen) returned nothing even though Email/get reported $seen: true
// for the same message.
func TestEmail_Query_KeywordPredicates_AgreeWithEmailGet_AcrossMultiMembership(t *testing.T) {
	testEmail_Query_KeywordPredicates_AgreeWithEmailGet_AcrossMultiMembership(t, setupFixture(t))
}

// TestEmail_Query_KeywordPredicates_AgreeWithEmailGet_AcrossMultiMembership_Postgres
// is the Postgres leg: the fix touches listAccountMessages, which is
// backend-agnostic Go code layered over store.Metadata, so both
// backends need direct coverage. Skips when HEROLD_PG_DSN is not set.
func TestEmail_Query_KeywordPredicates_AgreeWithEmailGet_AcrossMultiMembership_Postgres(t *testing.T) {
	testEmail_Query_KeywordPredicates_AgreeWithEmailGet_AcrossMultiMembership(t, setupFixturePostgres(t))
}

func testEmail_Query_KeywordPredicates_AgreeWithEmailGet_AcrossMultiMembership(t *testing.T, f *fixture) {
	ctx := context.Background()

	// Insertion order (Zeta, then Alpha) gives Zeta the lower
	// MailboxID; ListMailboxes' ORDER BY name returns Alpha first.
	zeta, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Zeta",
	})
	if err != nil {
		t.Fatalf("InsertMailbox Zeta: %v", err)
	}
	alpha, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Alpha",
	})
	if err != nil {
		t.Fatalf("InsertMailbox Alpha: %v", err)
	}
	if alpha.ID <= zeta.ID {
		t.Fatalf("test precondition broken: want alpha.ID (%d) > zeta.ID (%d)", alpha.ID, zeta.ID)
	}

	// insertMessage always files the new message in f.inbox; add zeta
	// and alpha memberships first, then remove the inbox one (removing
	// a message's only remaining membership deletes the message row),
	// so the message's only mailboxes are zeta and alpha and
	// f.inbox's MailboxID (allocated before zeta/alpha, so necessarily
	// lower) cannot become the tie-break's canonical membership by
	// accident.
	m := f.insertMessage(t,
		"From: a@example.test\r\nTo: b@example.test\r\nSubject: seen-in-canonical\r\n\r\nbody",
		"seen-in-canonical", "a@example.test", "b@example.test", nil, "")
	if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, m.ID, zeta.ID); err != nil {
		t.Fatalf("AddMessageToMailbox zeta: %v", err)
	}
	if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, m.ID, alpha.ID); err != nil {
		t.Fatalf("AddMessageToMailbox alpha: %v", err)
	}
	if err := f.srv.Store.Meta().RemoveMessageFromMailbox(ctx, m.ID, f.inbox.ID); err != nil {
		t.Fatalf("RemoveMessageFromMailbox inbox: %v", err)
	}
	// $seen only on the canonical (lowest-MailboxID) membership.
	if _, err := f.srv.Store.Meta().UpdateMessageFlags(ctx, m.ID, zeta.ID, store.MessageFlagSeen, 0, nil, nil, 0); err != nil {
		t.Fatalf("UpdateMessageFlags zeta: %v", err)
	}
	wantID := fmt.Sprintf("%d", m.ID)

	// A sibling message, not $seen, also filed under both mailboxes
	// (and not inbox, for the same reason as above): pins that the
	// hasKeyword sort below is not vacuously true.
	sibling := f.insertMessage(t,
		"From: a@example.test\r\nTo: b@example.test\r\nSubject: not-seen\r\n\r\nbody",
		"not-seen", "a@example.test", "b@example.test", nil, "")
	if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, sibling.ID, zeta.ID); err != nil {
		t.Fatalf("AddMessageToMailbox zeta (sibling): %v", err)
	}
	if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, sibling.ID, alpha.ID); err != nil {
		t.Fatalf("AddMessageToMailbox alpha (sibling): %v", err)
	}
	if err := f.srv.Store.Meta().RemoveMessageFromMailbox(ctx, sibling.ID, f.inbox.ID); err != nil {
		t.Fatalf("RemoveMessageFromMailbox inbox (sibling): %v", err)
	}
	siblingID := fmt.Sprintf("%d", sibling.ID)

	alphaJmapID := fmt.Sprintf("%d", alpha.ID)
	zetaJmapID := fmt.Sprintf("%d", zeta.ID)

	// Email/get must report $seen: true for m -- the ground truth
	// Email/query's hasKeyword/notKeyword predicates below must agree
	// with.
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{wantID},
		"properties": []string{"keywords"},
	})
	var getResp struct {
		List []struct {
			Keywords map[string]bool `json:"keywords"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &getResp); err != nil {
		t.Fatalf("unmarshal Email/get: %v: %s", err, raw)
	}
	if len(getResp.List) != 1 || !getResp.List[0].Keywords["$seen"] {
		t.Fatalf("Email/get keywords = %v, want $seen=true (raw=%s)", getResp.List, raw)
	}

	// AND(inMailbox alpha, inMailbox zeta, hasKeyword $seen) must match
	// m, agreeing with Email/get.
	_, raw = f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter": map[string]any{
			"operator": "AND",
			"conditions": []any{
				map[string]any{"inMailbox": alphaJmapID},
				map[string]any{"inMailbox": zetaJmapID},
				map[string]any{"hasKeyword": "$seen"},
			},
		},
	})
	var resp struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal AND(alpha,zeta,hasKeyword $seen): %v: %s", err, raw)
	}
	if len(resp.IDs) != 1 || resp.IDs[0] != wantID {
		t.Fatalf("AND(inMailbox alpha, inMailbox zeta, hasKeyword $seen) ids = %v, want [%s] (raw=%s)", resp.IDs, wantID, raw)
	}

	// AND(inMailbox alpha, inMailbox zeta, notKeyword $seen) must
	// exclude m -- it IS $seen per the canonical membership -- and
	// match the sibling instead.
	_, raw = f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter": map[string]any{
			"operator": "AND",
			"conditions": []any{
				map[string]any{"inMailbox": alphaJmapID},
				map[string]any{"inMailbox": zetaJmapID},
				map[string]any{"notKeyword": "$seen"},
			},
		},
	})
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal AND(alpha,zeta,notKeyword $seen): %v: %s", err, raw)
	}
	if len(resp.IDs) != 1 || resp.IDs[0] != siblingID {
		t.Fatalf("AND(inMailbox alpha, inMailbox zeta, notKeyword $seen) ids = %v, want [%s] (raw=%s)", resp.IDs, siblingID, raw)
	}

	// Sorted by hasKeyword $seen descending, m (has $seen) comes before
	// the not-$seen sibling.
	_, raw = f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"filter": map[string]any{
			"operator": "AND",
			"conditions": []any{
				map[string]any{"inMailbox": alphaJmapID},
				map[string]any{"inMailbox": zetaJmapID},
			},
		},
		"sort": []any{
			map[string]any{"property": "hasKeyword", "keyword": "$seen", "isAscending": false},
		},
	})
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal sort by hasKeyword $seen desc: %v: %s", err, raw)
	}
	if len(resp.IDs) != 2 || resp.IDs[0] != wantID || resp.IDs[1] != siblingID {
		t.Fatalf("sort by hasKeyword $seen desc ids = %v, want [%s %s] (raw=%s)", resp.IDs, wantID, siblingID, raw)
	}
}

// TestEmail_Query_ThreadKeywordFilter_Refused asserts that
// someInThreadHaveKeyword and noneInThreadHaveKeyword filters are
// refused with unsupportedFilter per REQ-PERF-INDEX-03.
func TestEmail_Query_ThreadKeywordFilter_Refused(t *testing.T) {
	f := setupFixture(t)
	for _, predicate := range []string{"someInThreadHaveKeyword", "noneInThreadHaveKeyword"} {
		name, raw := f.invoke(t, "Email/query", map[string]any{
			"accountId": protojmap.AccountIDForPrincipal(f.pid),
			"filter":    map[string]any{predicate: "$flagged"},
		})
		if name != "error" {
			t.Fatalf("%s: expected method-level error, got %q (raw=%s)", predicate, name, raw)
		}
		var got struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("%s: unmarshal: %v: %s", predicate, err, raw)
		}
		if got.Type != "unsupportedFilter" {
			t.Fatalf("%s: type = %q, want unsupportedFilter (raw=%s)", predicate, got.Type, raw)
		}
	}
}

// TestEmail_Query_UnsupportedSort_Rejected asserts that a sort naming
// a property the server cannot sort by is rejected with
// unsupportedSort per RFC 8620 section 5.5, rather than silently
// returning results in an arbitrary order (re #474).
func TestEmail_Query_UnsupportedSort_Rejected(t *testing.T) {
	f := setupFixture(t)
	_ = f.insertMessage(t, "From: a@example.test\r\nTo: b@example.test\r\nSubject: s\r\n\r\nbody",
		"s", "a@example.test", "b@example.test", nil, "")

	name, raw := f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"sort": []any{
			map[string]any{"property": "bogusProperty"},
		},
	})
	if name != "error" {
		t.Fatalf("sort on bogusProperty: expected method-level error, got %q (raw=%s)", name, raw)
	}
	var got struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if got.Type != "unsupportedSort" {
		t.Fatalf("type = %q, want unsupportedSort (raw=%s)", got.Type, raw)
	}
}

// TestEmail_Query_SortBySnoozedUntil_PagesInWakeOrder pins the
// server-side sort the Snoozed view (#471) needs to page correctly: a
// query sorted on snoozedUntil returns messages in wake-time order,
// and that order holds across more than one page.
func TestEmail_Query_SortBySnoozedUntil_PagesInWakeOrder(t *testing.T) {
	testEmail_Query_SortBySnoozedUntil_PagesInWakeOrder(t, setupFixture(t))
}

// TestEmail_Query_SortBySnoozedUntil_PagesInWakeOrder_Postgres is the
// Postgres leg: snoozedUntil sorting runs entirely in the Go-side
// comparator over store.Message rows read from Metadata.ListMessages,
// so both backends need direct coverage. Skips when HEROLD_PG_DSN is
// not set.
func TestEmail_Query_SortBySnoozedUntil_PagesInWakeOrder_Postgres(t *testing.T) {
	testEmail_Query_SortBySnoozedUntil_PagesInWakeOrder(t, setupFixturePostgres(t))
}

func testEmail_Query_SortBySnoozedUntil_PagesInWakeOrder(t *testing.T, f *fixture) {
	ctx := context.Background()

	// Three messages, snoozed to wake at three distinct times, inserted
	// in an order that does not match the wake-time order -- a correct
	// sort must actually reorder them, not preserve insertion order.
	wakeOffsets := []time.Duration{3 * time.Hour, 1 * time.Hour, 2 * time.Hour}
	ids := make([]store.MessageID, len(wakeOffsets))
	for i, d := range wakeOffsets {
		body := fmt.Sprintf("From: a@example.test\r\nTo: b@example.test\r\nSubject: m%d\r\n\r\nbody", i)
		msg := f.insertMessage(t, body, fmt.Sprintf("m%d", i), "a@example.test", "b@example.test", nil, "")
		when := f.srv.Clock.Now().Add(d)
		if _, err := f.srv.Store.Meta().SetSnooze(ctx, msg.ID, f.inbox.ID, &when, nil); err != nil {
			t.Fatalf("SetSnooze: %v", err)
		}
		ids[i] = msg.ID
	}
	// Wake-time ascending order is m1 (1h), m2 (2h), m0 (3h).
	wantOrder := []string{
		fmt.Sprintf("%d", ids[1]),
		fmt.Sprintf("%d", ids[2]),
		fmt.Sprintf("%d", ids[0]),
	}

	sortArgs := []any{map[string]any{"property": "snoozedUntil", "isAscending": true}}

	// Page 1: position 0, limit 2 -- the two soonest wake times.
	_, raw := f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"sort":      sortArgs,
		"position":  0,
		"limit":     2,
	})
	var page1 struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(raw, &page1); err != nil {
		t.Fatalf("unmarshal page1: %v: %s", err, raw)
	}
	if len(page1.IDs) != 2 || page1.IDs[0] != wantOrder[0] || page1.IDs[1] != wantOrder[1] {
		t.Fatalf("page1 ids = %v, want %v (raw=%s)", page1.IDs, wantOrder[:2], raw)
	}

	// Page 2: position 2, limit 2 -- the remaining, latest wake time.
	_, raw = f.invoke(t, "Email/query", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"sort":      sortArgs,
		"position":  2,
		"limit":     2,
	})
	var page2 struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(raw, &page2); err != nil {
		t.Fatalf("unmarshal page2: %v: %s", err, raw)
	}
	if len(page2.IDs) != 1 || page2.IDs[0] != wantOrder[2] {
		t.Fatalf("page2 ids = %v, want %v (raw=%s)", page2.IDs, wantOrder[2:], raw)
	}
}

func TestEmail_Changes_FromState(t *testing.T) {
	f := setupFixture(t)
	// Read initial state.
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{},
	})
	var ge struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(raw, &ge)
	startState := ge.State

	// Insert via Email/set so the JMAP state advances in lockstep.
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: hi\r\n\r\nhi"
	ref := f.putBlob(t, body)
	_, setRaw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"create": map[string]any{
			"new1": map[string]any{
				"blobId":     ref.Hash,
				"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
			},
		},
	})
	var sr struct {
		Created map[string]map[string]any `json:"created"`
	}
	_ = json.Unmarshal(setRaw, &sr)
	createdID := sr.Created["new1"]["id"].(string)

	_, raw2 := f.invoke(t, "Email/changes", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"sinceState": startState,
	})
	var resp struct {
		Created []string `json:"created"`
	}
	if err := json.Unmarshal(raw2, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw2)
	}
	found := false
	for _, c := range resp.Created {
		if c == createdID {
			found = true
		}
	}
	if !found {
		t.Fatalf("created %v missing %s (raw=%s)", resp.Created, createdID, raw2)
	}
}

// TestEmail_Changes_Paged_ReachesCurrentState folds a maxChanges-capped
// Email/changes loop over a change set larger than the cap (re #475): a
// trimmed answer must advance newState past sinceState so the next call
// makes progress, and the loop must see every created id exactly once
// before hasMoreChanges goes false.
func TestEmail_Changes_Paged_ReachesCurrentState(t *testing.T) {
	testEmail_Changes_Paged_ReachesCurrentState(t, setupFixture(t))
}

func TestEmail_Changes_Paged_ReachesCurrentState_Postgres(t *testing.T) {
	testEmail_Changes_Paged_ReachesCurrentState(t, setupFixturePostgres(t))
}

func testEmail_Changes_Paged_ReachesCurrentState(t *testing.T, f *fixture) {
	t.Helper()
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{},
	})
	var ge struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(raw, &ge); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	state := ge.State

	const n = 7
	want := map[string]bool{}
	for i := 0; i < n; i++ {
		body := fmt.Sprintf("From: a@example.test\r\nTo: b@example.test\r\nSubject: p%d\r\n\r\nbody %d", i, i)
		msg := f.insertMessage(t, body, fmt.Sprintf("p%d", i), "a@example.test", "b@example.test", nil, "")
		want[strconv.FormatUint(uint64(msg.ID), 10)] = true
	}

	const maxChanges = 2
	seen := map[string]bool{}
	for calls := 0; ; calls++ {
		if calls > n+2 {
			t.Fatalf("did not converge after %d calls; seen=%d of %d", calls, len(seen), n)
		}
		_, raw := f.invoke(t, "Email/changes", map[string]any{
			"accountId":  protojmap.AccountIDForPrincipal(f.pid),
			"sinceState": state,
			"maxChanges": maxChanges,
		})
		var resp struct {
			NewState       string   `json:"newState"`
			HasMoreChanges bool     `json:"hasMoreChanges"`
			Created        []string `json:"created"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatalf("unmarshal: %v: %s", err, raw)
		}
		if len(resp.Created) > maxChanges {
			t.Fatalf("created=%v exceeds maxChanges=%d", resp.Created, maxChanges)
		}
		if resp.HasMoreChanges && resp.NewState == state {
			t.Fatalf("newState %q == sinceState with hasMoreChanges=true; the loop cannot progress", state)
		}
		for _, c := range resp.Created {
			if seen[c] {
				t.Fatalf("id %s reported twice across the fold", c)
			}
			seen[c] = true
		}
		state = resp.NewState
		if !resp.HasMoreChanges {
			break
		}
	}
	if len(seen) != n {
		t.Fatalf("saw %d ids across the fold, want %d: %v", len(seen), n, seen)
	}
	for id := range want {
		if !seen[id] {
			t.Fatalf("id %s never reported by any Email/changes page", id)
		}
	}
}

func TestEmail_Import_FromUploadedBlob(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: import-me\r\n\r\nimport body"
	ref := f.putBlob(t, body)
	receivedAt := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC).Format(time.RFC3339)

	_, raw := f.invoke(t, "Email/import", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"emails": map[string]any{
			"new1": map[string]any{
				"blobId":     ref.Hash,
				"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
				"keywords":   map[string]bool{"$flagged": true},
				"receivedAt": receivedAt,
			},
		},
	})
	var resp struct {
		Created    map[string]map[string]any `json:"created"`
		NotCreated map[string]any            `json:"notCreated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.Created) != 1 {
		t.Fatalf("created=%v notCreated=%v", resp.Created, resp.NotCreated)
	}
	mid, _ := resp.Created["new1"]["id"].(string)
	if mid == "" {
		t.Fatalf("created id missing: %v", resp.Created)
	}

	// re #143 (maintainer finding #2): an Email/import create records
	// store.IngestSourceJMAPImport on the stored message.
	midU, err := strconv.ParseUint(mid, 10, 64)
	if err != nil {
		t.Fatalf("parse email id %q: %v", mid, err)
	}
	stored, err := f.srv.Store.Meta().GetMessage(context.Background(), store.MessageID(midU))
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if stored.IngestSource != store.IngestSourceJMAPImport {
		t.Errorf("IngestSource = %q; want %q", stored.IngestSource, store.IngestSourceJMAPImport)
	}
}

// TestEmail_Import_ThreeMessageChain_StableThread reproduces the
// out-of-order Email/import threading bug surfaced by jmaptest on
// CI run 26329115049: a 3-message chain (starter <- reply1 <-
// reply2) imported in one Email/import batch could land each
// message in a different thread because relinkThreads ran in Go
// map iteration order, and a single pass missed the transitive
// link when the leaf was processed before the middle. The fix
// loops relinkThreads to a fixed point.
//
// The test runs the import many times to cover the random map-
// iteration order (Go randomises map ranges on every invocation,
// and a 3-element map produces 6 possible orders; ~50% of those
// triggered the bug in single-pass relink).
func TestEmail_Import_ThreeMessageChain_StableThread(t *testing.T) {
	const iters = 30
	// One fixture serves all iterations; each iteration imports a chain with
	// its own Message-IDs and subject so the chains stay independent threads.
	f := setupFixture(t)
	for i := 0; i < iters; i++ {
		t.Run(fmt.Sprintf("iter-%d", i), func(t *testing.T) {
			receivedAt := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC).Format(time.RFC3339)

			starter := "From: a@example.test\r\n" +
				"To: b@example.test\r\n" +
				"Subject: Project Alpha\r\n" +
				"Message-ID: <chain-001-ITER@test>\r\n" +
				"Date: Tue, 01 Apr 2026 10:00:00 +0000\r\n" +
				"\r\nstarter body"
			reply1 := "From: b@example.test\r\n" +
				"To: a@example.test\r\n" +
				"Subject: Re: Project Alpha\r\n" +
				"Message-ID: <chain-002-ITER@test>\r\n" +
				"In-Reply-To: <chain-001-ITER@test>\r\n" +
				"References: <chain-001-ITER@test>\r\n" +
				"Date: Tue, 01 Apr 2026 11:00:00 +0000\r\n" +
				"\r\nfirst reply"
			reply2 := "From: a@example.test\r\n" +
				"To: b@example.test\r\n" +
				"Subject: Re: Project Alpha\r\n" +
				"Message-ID: <chain-003-ITER@test>\r\n" +
				"In-Reply-To: <chain-002-ITER@test>\r\n" +
				"References: <chain-001-ITER@test> <chain-002-ITER@test>\r\n" +
				"Date: Tue, 01 Apr 2026 12:00:00 +0000\r\n" +
				"\r\nsecond reply"
			iter := strconv.Itoa(i)
			starter = strings.ReplaceAll(starter, "ITER", iter)
			reply1 = strings.ReplaceAll(reply1, "ITER", iter)
			reply2 = strings.ReplaceAll(reply2, "ITER", iter)

			refStarter := f.putBlob(t, starter)
			refReply1 := f.putBlob(t, reply1)
			refReply2 := f.putBlob(t, reply2)

			_, raw := f.invoke(t, "Email/import", map[string]any{
				"accountId": protojmap.AccountIDForPrincipal(f.pid),
				"emails": map[string]any{
					"starter": map[string]any{
						"blobId":     refStarter.Hash,
						"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
						"keywords":   map[string]bool{},
						"receivedAt": receivedAt,
					},
					"reply1": map[string]any{
						"blobId":     refReply1.Hash,
						"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
						"keywords":   map[string]bool{},
						"receivedAt": receivedAt,
					},
					"reply2": map[string]any{
						"blobId":     refReply2.Hash,
						"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
						"keywords":   map[string]bool{},
						"receivedAt": receivedAt,
					},
				},
			})
			var resp struct {
				Created map[string]map[string]any `json:"created"`
			}
			if err := json.Unmarshal(raw, &resp); err != nil {
				t.Fatalf("unmarshal: %v: %s", err, raw)
			}
			if len(resp.Created) != 3 {
				t.Fatalf("expected 3 created, got %d: %v", len(resp.Created), resp.Created)
			}
			ids := []string{}
			byKey := map[string]string{}
			for _, key := range []string{"starter", "reply1", "reply2"} {
				m, ok := resp.Created[key]
				if !ok {
					t.Fatalf("missing %q in created: %v", key, resp.Created)
				}
				idStr, _ := m["id"].(string)
				if idStr == "" {
					t.Fatalf("%s: no id in created entry: %v", key, m)
				}
				ids = append(ids, idStr)
				byKey[key] = idStr
			}
			// Query Email/get for the canonical post-import (post-relink)
			// threadId. The import response carries the pre-relink value
			// which differs while relinkThreads is still converging; the
			// jmaptest suite (and any real client) reads threadId here.
			_, gotRaw := f.invoke(t, "Email/get", map[string]any{
				"accountId":  protojmap.AccountIDForPrincipal(f.pid),
				"ids":        ids,
				"properties": []string{"threadId"},
			})
			var got struct {
				List []struct {
					ID       string `json:"id"`
					ThreadID string `json:"threadId"`
				} `json:"list"`
			}
			if err := json.Unmarshal(gotRaw, &got); err != nil {
				t.Fatalf("unmarshal Email/get: %v: %s", err, gotRaw)
			}
			threadByID := make(map[string]string, len(got.List))
			for _, e := range got.List {
				threadByID[e.ID] = e.ThreadID
			}
			starterTID := threadByID[byKey["starter"]]
			if starterTID == "" {
				t.Fatalf("starter has no threadId: %v", threadByID)
			}
			if got := threadByID[byKey["reply1"]]; got != starterTID {
				t.Errorf("reply1 threadId = %s, want %s (starter)", got, starterTID)
			}
			if got := threadByID[byKey["reply2"]]; got != starterTID {
				t.Errorf("reply2 threadId = %s, want %s (starter)", got, starterTID)
			}
		})
	}
}

func TestEmail_Parse_HeadersWithoutImport(t *testing.T) {
	f := setupFixture(t)
	body := "From: parsed@example.test\r\nTo: rx@example.test\r\nSubject: parse-me\r\nMessage-ID: <msg-1@example.test>\r\nMIME-Version: 1.0\r\nContent-Type: text/plain\r\n\r\nhello"
	ref := f.putBlob(t, body)

	_, raw := f.invoke(t, "Email/parse", map[string]any{
		"accountId":           protojmap.AccountIDForPrincipal(f.pid),
		"blobIds":             []string{ref.Hash},
		"fetchTextBodyValues": true,
		"maxBodyValueBytes":   1000,
	})
	var resp struct {
		Parsed      map[string]map[string]any `json:"parsed"`
		NotParsable []string                  `json:"notParsable"`
		NotFound    []string                  `json:"notFound"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.Parsed) != 1 {
		t.Fatalf("parsed=%v notParsable=%v notFound=%v", resp.Parsed, resp.NotParsable, resp.NotFound)
	}
	got := resp.Parsed[ref.Hash]
	if got["subject"] != "parse-me" {
		t.Errorf("subject = %v, want parse-me", got["subject"])
	}
	// Confirm no message row was created (Email/parse must not persist).
	feed, _ := f.srv.Store.Meta().ReadChangeFeed(context.Background(), f.pid, 0, 100)
	for _, e := range feed {
		if e.Kind == store.EntityKindEmail && e.Op == store.ChangeOpCreated {
			t.Errorf("Email/parse persisted a message: feed=%+v", feed)
		}
	}
}

// -- REQ-PROTO-49 JMAP snooze ----------------------------------------

func messageHasSnoozeKeyword(t *testing.T, f *fixture, id store.MessageID) bool {
	t.Helper()
	m, err := f.srv.Store.Meta().GetMessage(context.Background(), id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	for _, k := range m.Keywords {
		if k == "$snoozed" {
			return true
		}
	}
	return false
}

func messageSnoozedUntil(t *testing.T, f *fixture, id store.MessageID) *time.Time {
	t.Helper()
	m, err := f.srv.Store.Meta().GetMessage(context.Background(), id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	return m.SnoozedUntil
}

func TestSnoozeCapability_IsAdvertised(t *testing.T) {
	f := setupFixture(t)
	// The Mail register sets CapabilityMailSnooze; the test
	// fixture only registers email + mailbox handlers, so we
	// register the capability descriptor manually here to mirror
	// what mail.Register does (the per-test fixture skips that
	// helper to avoid a circular-package dep).
	dir := directory.New(f.srv.Store.Meta(), f.srv.Logger, f.srv.Clock, nil)
	js := protojmap.NewServer(f.srv.Store, dir, nil, f.srv.Logger, f.srv.Clock, protojmap.Options{DefaultMethodDeadline: testharness.JMAPTestMethodDeadline})
	mailbox.Register(js.Registry(), f.srv.Store, f.srv.Logger, f.srv.Clock)
	email.Register(js.Registry(), f.srv.Store, f.srv.Logger, f.srv.Clock)
	js.Registry().RegisterCapabilityDescriptor(protojmap.CapabilityMailSnooze, struct{}{})
	if !js.Registry().HasCapability(protojmap.CapabilityMailSnooze) {
		t.Fatalf("snooze capability not advertised")
	}
}

func TestEmailGet_RendersSnoozedUntil(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: snoozed\r\n\r\nbody"
	m := f.insertMessage(t, body, "snoozed", "a@example.test", "b@example.test", nil, "")
	t1 := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := f.srv.Store.Meta().SetSnooze(context.Background(), m.ID, f.inbox.ID, &t1, nil); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{fmt.Sprintf("%d", m.ID)},
	})
	var resp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.List) != 1 {
		t.Fatalf("got %d messages, want 1: %s", len(resp.List), raw)
	}
	got, ok := resp.List[0]["snoozedUntil"].(string)
	if !ok {
		t.Fatalf("snoozedUntil missing or not a string: %v", resp.List[0]["snoozedUntil"])
	}
	if got != "2030-01-02T03:04:05Z" {
		t.Errorf("snoozedUntil = %q, want 2030-01-02T03:04:05Z", got)
	}
}

func TestEmailSet_SetsSnoozedAtomically(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: hi\r\n\r\nhi"
	m := f.insertMessage(t, body, "hi", "a@example.test", "b@example.test", nil, "")
	wakeAt := "2030-06-01T12:00:00Z"
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", m.ID): map[string]any{
				"snoozedUntil": wakeAt,
			},
		},
	})
	var resp struct {
		Updated    map[string]any            `json:"updated"`
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.NotUpdated) != 0 {
		t.Fatalf("notUpdated = %v", resp.NotUpdated)
	}
	if !messageHasSnoozeKeyword(t, f, m.ID) {
		t.Errorf("$snoozed keyword not set after Email/set with snoozedUntil")
	}
	got := messageSnoozedUntil(t, f, m.ID)
	if got == nil {
		t.Fatalf("SnoozedUntil nil after set")
	}
	want, _ := time.Parse(time.RFC3339, wakeAt)
	if !got.Equal(want) {
		t.Errorf("SnoozedUntil = %v, want %v", got, want)
	}
}

func TestEmailSet_ClearsSnoozedAtomically(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: clear\r\n\r\nbody"
	m := f.insertMessage(t, body, "clear", "a@example.test", "b@example.test", nil, "")
	t1 := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := f.srv.Store.Meta().SetSnooze(context.Background(), m.ID, f.inbox.ID, &t1, nil); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", m.ID): map[string]any{
				"snoozedUntil": nil,
			},
		},
	})
	var resp struct {
		Updated    map[string]any            `json:"updated"`
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.NotUpdated) != 0 {
		t.Fatalf("notUpdated = %v", resp.NotUpdated)
	}
	if messageHasSnoozeKeyword(t, f, m.ID) {
		t.Errorf("$snoozed keyword still set after clear")
	}
	if got := messageSnoozedUntil(t, f, m.ID); got != nil {
		t.Errorf("SnoozedUntil = %v, want nil", got)
	}
}

// -- issue #274 (2026-09-22 update): the reminder-ending rule --------
//
// A reminder ends in exactly two ways: its wake time falls due, or the
// reader cancels it deliberately. Nothing incidental -- a label change,
// a mailbox move, a flag change -- may clear it. The tests below drive
// each of those operations against a snoozed message through the JMAP
// surface and assert the reminder (snoozedUntil, "$snoozed", and the
// chosen wake destination) survives unchanged.

func TestEmailSet_KeywordsReplace_DoesNotClearSnooze(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: label\r\n\r\nbody"
	m := f.insertMessage(t, body, "label", "a@example.test", "b@example.test", nil, "")
	archive, err := f.srv.Store.Meta().InsertMailbox(context.Background(), store.Mailbox{
		PrincipalID: f.pid, Name: "Archive",
	})
	if err != nil {
		t.Fatalf("InsertMailbox(Archive): %v", err)
	}
	t1 := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := f.srv.Store.Meta().SetSnooze(context.Background(), m.ID, f.inbox.ID, &t1, &archive.ID); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	// A structural "keywords" replace as an unrelated label-management
	// client would send it: it names the keywords the client itself
	// tracks and simply does not mention "$snoozed", which it neither
	// knows nor manages. That omission must not read as "clear it".
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", m.ID): map[string]any{
				"keywords": map[string]bool{"$seen": true, "work": true},
			},
		},
	})
	var resp struct {
		Updated    map[string]any            `json:"updated"`
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.NotUpdated) != 0 {
		t.Fatalf("notUpdated = %v", resp.NotUpdated)
	}
	if !messageHasSnoozeKeyword(t, f, m.ID) {
		t.Errorf("$snoozed keyword cleared by an unrelated keywords replace")
	}
	if got := messageSnoozedUntil(t, f, m.ID); got == nil || !got.Equal(t1) {
		t.Errorf("SnoozedUntil = %v, want %v (unchanged)", got, t1)
	}
	if got := messageWakeMailboxID(t, f, m.ID, f.inbox.ID); got == nil || *got != archive.ID {
		t.Errorf("WakeMailboxID = %v, want %d (unchanged)", got, archive.ID)
	}
	// The label itself still landed.
	gm, err := f.srv.Store.Meta().GetMessage(context.Background(), m.ID)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	foundWork := false
	for _, k := range gm.Keywords {
		if strings.EqualFold(k, "work") {
			foundWork = true
		}
	}
	if !foundWork {
		t.Errorf("keywords = %v, want \"work\" to have been added", gm.Keywords)
	}
}

func TestEmailSet_MailboxMove_PreservesSnoozeAndWakeDestination(t *testing.T) {
	f := setupFixture(t)
	sent, err := f.srv.Store.Meta().InsertMailbox(context.Background(), store.Mailbox{
		PrincipalID: f.pid, Name: "Sent",
	})
	if err != nil {
		t.Fatalf("InsertMailbox(Sent): %v", err)
	}
	archive, err := f.srv.Store.Meta().InsertMailbox(context.Background(), store.Mailbox{
		PrincipalID: f.pid, Name: "Archive",
	})
	if err != nil {
		t.Fatalf("InsertMailbox(Archive): %v", err)
	}
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: moved\r\n\r\nbody"
	ref := f.putBlob(t, body)
	if _, _, err := f.srv.Store.Meta().InsertMessage(context.Background(),
		store.Message{PrincipalID: f.pid, Blob: ref, Size: ref.Size},
		[]store.MessageMailbox{{MailboxID: sent.ID}}); err != nil {
		t.Fatalf("InsertMessage: %v", err)
	}
	msgID := mostRecentMessageID(t, f)
	t1 := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := f.srv.Store.Meta().SetSnooze(context.Background(), msgID, sent.ID, &t1, &f.inbox.ID); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	// A single-add + single-remove mailboxIds replace is the JMAP move
	// path (store.MoveMessage) -- moving the message to Archive must
	// carry the reminder and its chosen wake destination across.
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", msgID): map[string]any{
				"mailboxIds": map[string]bool{fmt.Sprintf("%d", archive.ID): true},
			},
		},
	})
	var resp struct {
		Updated    map[string]any            `json:"updated"`
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.NotUpdated) != 0 {
		t.Fatalf("notUpdated = %v", resp.NotUpdated)
	}
	if !messageHasSnoozeKeyword(t, f, msgID) {
		t.Errorf("$snoozed keyword cleared by a mailbox move")
	}
	if got := messageSnoozedUntil(t, f, msgID); got == nil || !got.Equal(t1) {
		t.Errorf("SnoozedUntil = %v, want %v (unchanged)", got, t1)
	}
	if got := messageWakeMailboxID(t, f, msgID, archive.ID); got == nil || *got != f.inbox.ID {
		t.Errorf("WakeMailboxID after move = %v, want %d (unchanged)", got, f.inbox.ID)
	}
}

func TestEmailSet_RejectsKeywordOnlyWithoutDate(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: rej\r\n\r\nbody"
	m := f.insertMessage(t, body, "rej", "a@example.test", "b@example.test", nil, "")
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", m.ID): map[string]any{
				"keywords/$snoozed": true,
			},
		},
	})
	var resp struct {
		Updated    map[string]any            `json:"updated"`
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	key := fmt.Sprintf("%d", m.ID)
	if _, ok := resp.NotUpdated[key]; !ok {
		t.Fatalf("expected NotUpdated entry for %s, got: %s", key, raw)
	}
	if got, _ := resp.NotUpdated[key]["type"].(string); got != "invalidProperties" {
		t.Errorf("error type = %q, want invalidProperties", got)
	}
	// And no side-effects: keyword + column unchanged.
	if messageHasSnoozeKeyword(t, f, m.ID) {
		t.Errorf("$snoozed keyword set despite rejection")
	}
}

// messageWakeMailboxID returns the WakeMailboxID recorded for m's
// message_mailboxes row (issue #274).
func messageWakeMailboxID(t *testing.T, f *fixture, id store.MessageID, mailboxID store.MailboxID) *store.MailboxID {
	t.Helper()
	m, err := f.srv.Store.Meta().GetMessage(context.Background(), id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	for _, mm := range m.Mailboxes {
		if mm.MailboxID == mailboxID {
			return mm.WakeMailboxID
		}
	}
	return nil
}

func TestEmailGet_RendersSnoozeWakeMailboxID(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: snoozed\r\n\r\nbody"
	m := f.insertMessage(t, body, "snoozed", "a@example.test", "b@example.test", nil, "")
	archive, err := f.srv.Store.Meta().InsertMailbox(context.Background(), store.Mailbox{
		PrincipalID: f.pid, Name: "Archive",
	})
	if err != nil {
		t.Fatalf("InsertMailbox(Archive): %v", err)
	}
	t1 := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := f.srv.Store.Meta().SetSnooze(context.Background(), m.ID, f.inbox.ID, &t1, &archive.ID); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{fmt.Sprintf("%d", m.ID)},
	})
	var resp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.List) != 1 {
		t.Fatalf("got %d messages, want 1: %s", len(resp.List), raw)
	}
	got, ok := resp.List[0]["snoozeWakeMailboxId"].(string)
	if !ok {
		t.Fatalf("snoozeWakeMailboxId missing or not a string: %v", resp.List[0]["snoozeWakeMailboxId"])
	}
	if got != fmt.Sprintf("%d", archive.ID) {
		t.Errorf("snoozeWakeMailboxId = %q, want %d", got, archive.ID)
	}
}

func TestEmailGet_SnoozeWakeMailboxID_NullWhenNotSnoozed(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: not-snoozed\r\n\r\nbody"
	m := f.insertMessage(t, body, "not-snoozed", "a@example.test", "b@example.test", nil, "")
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{fmt.Sprintf("%d", m.ID)},
	})
	var resp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.List) != 1 {
		t.Fatalf("got %d messages, want 1: %s", len(resp.List), raw)
	}
	if got := resp.List[0]["snoozeWakeMailboxId"]; got != nil {
		t.Errorf("snoozeWakeMailboxId = %v, want null", got)
	}
}

// -- issue #469: JMAP wake marker (snoozeWokeAt / snoozeWokeFor) -----

func TestEmailGet_SnoozeWakeMarker_NullWhenNeverSnoozed(t *testing.T) {
	testEmailGet_SnoozeWakeMarker_NullWhenNeverSnoozed(t, setupFixture(t))
}

func TestEmailGet_SnoozeWakeMarker_NullWhenNeverSnoozed_Postgres(t *testing.T) {
	testEmailGet_SnoozeWakeMarker_NullWhenNeverSnoozed(t, setupFixturePostgres(t))
}

func testEmailGet_SnoozeWakeMarker_NullWhenNeverSnoozed(t *testing.T, f *fixture) {
	t.Helper()
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: never-snoozed\r\n\r\nbody"
	m := f.insertMessage(t, body, "never-snoozed", "a@example.test", "b@example.test", nil, "")
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{fmt.Sprintf("%d", m.ID)},
	})
	var resp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.List) != 1 {
		t.Fatalf("got %d messages, want 1: %s", len(resp.List), raw)
	}
	if got := resp.List[0]["snoozeWokeAt"]; got != nil {
		t.Errorf("snoozeWokeAt = %v, want null", got)
	}
	if got := resp.List[0]["snoozeWokeFor"]; got != nil {
		t.Errorf("snoozeWokeFor = %v, want null", got)
	}
}

// testEmailWakeMarkerFixture inserts a message, snoozes it to due, and
// releases it through Metadata.ReleaseSnooze exactly as the wake-up
// worker would -- driving the wire contract from the store side that
// #274's worker actually calls, rather than duplicating the worker's
// own release tests here.
func testEmailWakeMarkerFixture(t *testing.T, f *fixture, subject string, due time.Time) store.Message {
	t.Helper()
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: " + subject + "\r\n\r\nbody"
	m := f.insertMessage(t, body, subject, "a@example.test", "b@example.test", nil, "")
	if _, err := f.srv.Store.Meta().SetSnooze(context.Background(), m.ID, f.inbox.ID, &due, nil); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	if _, err := f.srv.Store.Meta().ReleaseSnooze(context.Background(), m.ID, f.inbox.ID); err != nil {
		t.Fatalf("ReleaseSnooze: %v", err)
	}
	return m
}

func TestEmailGet_RendersSnoozeWakeMarker(t *testing.T) {
	testEmailGet_RendersSnoozeWakeMarker(t, setupFixture(t))
}

func TestEmailGet_RendersSnoozeWakeMarker_Postgres(t *testing.T) {
	testEmailGet_RendersSnoozeWakeMarker(t, setupFixturePostgres(t))
}

func testEmailGet_RendersSnoozeWakeMarker(t *testing.T, f *fixture) {
	t.Helper()
	due := time.Date(2030, 4, 5, 6, 7, 8, 0, time.UTC)
	m := testEmailWakeMarkerFixture(t, f, "woke", due)

	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{fmt.Sprintf("%d", m.ID)},
	})
	var resp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.List) != 1 {
		t.Fatalf("got %d messages, want 1: %s", len(resp.List), raw)
	}
	wokeFor, ok := resp.List[0]["snoozeWokeFor"].(string)
	if !ok {
		t.Fatalf("snoozeWokeFor missing or not a string: %v", resp.List[0]["snoozeWokeFor"])
	}
	if wokeFor != due.UTC().Format("2006-01-02T15:04:05Z") {
		t.Errorf("snoozeWokeFor = %q, want %q", wokeFor, due.UTC().Format("2006-01-02T15:04:05Z"))
	}
	if _, ok := resp.List[0]["snoozeWokeAt"].(string); !ok {
		t.Fatalf("snoozeWokeAt missing or not a string: %v", resp.List[0]["snoozeWokeAt"])
	}
}

func TestEmail_Changes_ReportsSnoozeWake(t *testing.T) {
	testEmail_Changes_ReportsSnoozeWake(t, setupFixture(t))
}

func TestEmail_Changes_ReportsSnoozeWake_Postgres(t *testing.T) {
	testEmail_Changes_ReportsSnoozeWake(t, setupFixturePostgres(t))
}

func testEmail_Changes_ReportsSnoozeWake(t *testing.T, f *fixture) {
	t.Helper()
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: wake-changes\r\n\r\nbody"
	m := f.insertMessage(t, body, "wake-changes", "a@example.test", "b@example.test", nil, "")
	due := time.Date(2030, 4, 5, 6, 7, 8, 0, time.UTC)
	if _, err := f.srv.Store.Meta().SetSnooze(context.Background(), m.ID, f.inbox.ID, &due, nil); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}

	_, ge := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{},
	})
	var geResp struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(ge, &geResp)

	if _, err := f.srv.Store.Meta().ReleaseSnooze(context.Background(), m.ID, f.inbox.ID); err != nil {
		t.Fatalf("ReleaseSnooze: %v", err)
	}

	assertEmailChangeReportsUpdate(t, f, geResp.State, fmt.Sprintf("%d", m.ID))
}

func TestEmail_Changes_ReportsSeenClearsSnoozeWake(t *testing.T) {
	testEmail_Changes_ReportsSeenClearsSnoozeWake(t, setupFixture(t))
}

func TestEmail_Changes_ReportsSeenClearsSnoozeWake_Postgres(t *testing.T) {
	testEmail_Changes_ReportsSeenClearsSnoozeWake(t, setupFixturePostgres(t))
}

func testEmail_Changes_ReportsSeenClearsSnoozeWake(t *testing.T, f *fixture) {
	t.Helper()
	due := time.Date(2030, 4, 5, 6, 7, 8, 0, time.UTC)
	m := testEmailWakeMarkerFixture(t, f, "seen-clears-wake", due)

	_, ge := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{},
	})
	var geResp struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(ge, &geResp)

	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", m.ID): map[string]any{
				"keywords": map[string]bool{"$seen": true},
			},
		},
	})
	var sr struct {
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &sr); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(sr.NotUpdated) != 0 {
		t.Fatalf("notUpdated = %v", sr.NotUpdated)
	}

	assertEmailChangeReportsUpdate(t, f, geResp.State, fmt.Sprintf("%d", m.ID))

	_, getRaw := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{fmt.Sprintf("%d", m.ID)},
	})
	var getResp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(getRaw, &getResp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, getRaw)
	}
	if got := getResp.List[0]["snoozeWokeAt"]; got != nil {
		t.Errorf("snoozeWokeAt = %v after $seen, want null", got)
	}
	if got := getResp.List[0]["snoozeWokeFor"]; got != nil {
		t.Errorf("snoozeWokeFor = %v after $seen, want null", got)
	}
}

func TestEmail_Changes_ReportsResnoozeClearsSnoozeWake(t *testing.T) {
	testEmail_Changes_ReportsResnoozeClearsSnoozeWake(t, setupFixture(t))
}

func TestEmail_Changes_ReportsResnoozeClearsSnoozeWake_Postgres(t *testing.T) {
	testEmail_Changes_ReportsResnoozeClearsSnoozeWake(t, setupFixturePostgres(t))
}

func testEmail_Changes_ReportsResnoozeClearsSnoozeWake(t *testing.T, f *fixture) {
	t.Helper()
	due := time.Date(2030, 4, 5, 6, 7, 8, 0, time.UTC)
	m := testEmailWakeMarkerFixture(t, f, "resnooze-clears-wake", due)

	_, ge := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{},
	})
	var geResp struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(ge, &geResp)

	due2 := "2030-06-01T12:00:00Z"
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", m.ID): map[string]any{
				"snoozedUntil": due2,
			},
		},
	})
	var sr struct {
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &sr); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(sr.NotUpdated) != 0 {
		t.Fatalf("notUpdated = %v", sr.NotUpdated)
	}

	assertEmailChangeReportsUpdate(t, f, geResp.State, fmt.Sprintf("%d", m.ID))

	_, getRaw := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{fmt.Sprintf("%d", m.ID)},
	})
	var getResp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(getRaw, &getResp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, getRaw)
	}
	if got := getResp.List[0]["snoozeWokeAt"]; got != nil {
		t.Errorf("snoozeWokeAt = %v after resnooze, want null", got)
	}
	if got := getResp.List[0]["snoozeWokeFor"]; got != nil {
		t.Errorf("snoozeWokeFor = %v after resnooze, want null", got)
	}
}

// assertEmailChangeReportsUpdate asserts that Email/changes since
// sinceState reports wantID among either Created or Updated -- a fresh
// create-and-immediately-snooze fixture's first observable change may
// still be folded into Created rather than Updated depending on
// state-cursor granularity, so both are accepted.
func assertEmailChangeReportsUpdate(t *testing.T, f *fixture, sinceState, wantID string) {
	t.Helper()
	_, raw := f.invoke(t, "Email/changes", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"sinceState": sinceState,
	})
	var resp struct {
		Created []string `json:"created"`
		Updated []string `json:"updated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	for _, c := range resp.Created {
		if c == wantID {
			return
		}
	}
	for _, u := range resp.Updated {
		if u == wantID {
			return
		}
	}
	t.Fatalf("Email/changes since %s reports neither created nor updated for %s (raw=%s)", sinceState, wantID, raw)
}

func TestEmailSet_SnoozeWithExplicitWakeDestination(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: hi\r\n\r\nhi"
	m := f.insertMessage(t, body, "hi", "a@example.test", "b@example.test", nil, "")
	archive, err := f.srv.Store.Meta().InsertMailbox(context.Background(), store.Mailbox{
		PrincipalID: f.pid, Name: "Archive",
	})
	if err != nil {
		t.Fatalf("InsertMailbox(Archive): %v", err)
	}
	wakeAt := "2030-06-01T12:00:00Z"
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", m.ID): map[string]any{
				"snoozedUntil":        wakeAt,
				"snoozeWakeMailboxId": fmt.Sprintf("%d", archive.ID),
			},
		},
	})
	var resp struct {
		Updated    map[string]any            `json:"updated"`
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.NotUpdated) != 0 {
		t.Fatalf("notUpdated = %v", resp.NotUpdated)
	}
	got := messageWakeMailboxID(t, f, m.ID, f.inbox.ID)
	if got == nil || *got != archive.ID {
		t.Errorf("WakeMailboxID = %v, want %d", got, archive.ID)
	}
}

func TestEmailSet_SnoozeWithoutWakeDestination_DefaultsToInbox(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: hi\r\n\r\nhi"
	m := f.insertMessage(t, body, "hi", "a@example.test", "b@example.test", nil, "")
	wakeAt := "2030-06-01T12:00:00Z"
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", m.ID): map[string]any{
				"snoozedUntil": wakeAt,
			},
		},
	})
	var resp struct {
		Updated    map[string]any            `json:"updated"`
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.NotUpdated) != 0 {
		t.Fatalf("notUpdated = %v", resp.NotUpdated)
	}
	got := messageWakeMailboxID(t, f, m.ID, f.inbox.ID)
	if got == nil || *got != f.inbox.ID {
		t.Errorf("WakeMailboxID = %v, want Inbox (%d)", got, f.inbox.ID)
	}
}

func TestEmailSet_SnoozeWakeMailboxID_RejectsForeignMailbox(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: hi\r\n\r\nhi"
	m := f.insertMessage(t, body, "hi", "a@example.test", "b@example.test", nil, "")
	// A mailbox that exists in the same store but belongs to a
	// different principal: "outside the account" per issue #274's
	// validation rule.
	other, err := f.srv.Store.Meta().InsertPrincipal(context.Background(), store.Principal{
		Kind:           store.PrincipalKindUser,
		CanonicalEmail: "other-owner@example.test",
	})
	if err != nil {
		t.Fatalf("InsertPrincipal(other): %v", err)
	}
	foreignMB, err := f.srv.Store.Meta().InsertMailbox(context.Background(), store.Mailbox{
		PrincipalID: other.ID, Name: "INBOX", Attributes: store.MailboxAttrInbox,
	})
	if err != nil {
		t.Fatalf("InsertMailbox(foreign): %v", err)
	}
	wakeAt := "2030-06-01T12:00:00Z"
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", m.ID): map[string]any{
				"snoozedUntil":        wakeAt,
				"snoozeWakeMailboxId": fmt.Sprintf("%d", foreignMB.ID),
			},
		},
	})
	var resp struct {
		Updated    map[string]any            `json:"updated"`
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	key := fmt.Sprintf("%d", m.ID)
	serr, ok := resp.NotUpdated[key]
	if !ok {
		t.Fatalf("expected NotUpdated entry for %s, got: %s", key, raw)
	}
	if got, _ := serr["type"].(string); got != "invalidProperties" {
		t.Errorf("error type = %q, want invalidProperties", got)
	}
	if messageHasSnoozeKeyword(t, f, m.ID) {
		t.Errorf("$snoozed keyword set despite rejection")
	}
}

func TestEmailSet_SnoozeWakeMailboxID_RejectsWithoutFreshSnooze(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: hi\r\n\r\nhi"
	m := f.insertMessage(t, body, "hi", "a@example.test", "b@example.test", nil, "")
	t1 := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := f.srv.Store.Meta().SetSnooze(context.Background(), m.ID, f.inbox.ID, &t1, nil); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	archive, err := f.srv.Store.Meta().InsertMailbox(context.Background(), store.Mailbox{
		PrincipalID: f.pid, Name: "Archive",
	})
	if err != nil {
		t.Fatalf("InsertMailbox(Archive): %v", err)
	}
	// snoozeWakeMailboxId supplied while the snooze is already in force
	// (snoozedUntil is NOT part of this patch): rejected.
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", m.ID): map[string]any{
				"snoozeWakeMailboxId": fmt.Sprintf("%d", archive.ID),
			},
		},
	})
	var resp struct {
		Updated    map[string]any            `json:"updated"`
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	key := fmt.Sprintf("%d", m.ID)
	serr, ok := resp.NotUpdated[key]
	if !ok {
		t.Fatalf("expected NotUpdated entry for %s, got: %s", key, raw)
	}
	if got, _ := serr["type"].(string); got != "invalidProperties" {
		t.Errorf("error type = %q, want invalidProperties", got)
	}
	// The pre-existing snooze must be left untouched by the rejection.
	got := messageWakeMailboxID(t, f, m.ID, f.inbox.ID)
	if got != nil {
		t.Errorf("WakeMailboxID = %v, want nil (unchanged)", got)
	}
}

func TestEmailSet_SnoozeWakeMailboxID_RejectsWithNoSnoozeAtAll(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: hi\r\n\r\nhi"
	m := f.insertMessage(t, body, "hi", "a@example.test", "b@example.test", nil, "")
	archive, err := f.srv.Store.Meta().InsertMailbox(context.Background(), store.Mailbox{
		PrincipalID: f.pid, Name: "Archive",
	})
	if err != nil {
		t.Fatalf("InsertMailbox(Archive): %v", err)
	}
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", m.ID): map[string]any{
				"snoozeWakeMailboxId": fmt.Sprintf("%d", archive.ID),
			},
		},
	})
	var resp struct {
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	key := fmt.Sprintf("%d", m.ID)
	serr, ok := resp.NotUpdated[key]
	if !ok {
		t.Fatalf("expected NotUpdated entry for %s, got: %s", key, raw)
	}
	if got, _ := serr["type"].(string); got != "invalidProperties" {
		t.Errorf("error type = %q, want invalidProperties", got)
	}
}

func TestEmail_Set_Create_SnoozeWithExplicitWakeDestination(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: hello\r\n\r\nhello world"
	ref := f.putBlob(t, body)
	archive, err := f.srv.Store.Meta().InsertMailbox(context.Background(), store.Mailbox{
		PrincipalID: f.pid, Name: "Archive",
	})
	if err != nil {
		t.Fatalf("InsertMailbox(Archive): %v", err)
	}
	wakeAt := "2030-06-01T12:00:00Z"
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"create": map[string]any{
			"new1": map[string]any{
				"blobId":              ref.Hash,
				"mailboxIds":          map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
				"snoozedUntil":        wakeAt,
				"snoozeWakeMailboxId": fmt.Sprintf("%d", archive.ID),
			},
		},
	})
	var resp struct {
		Created    map[string]map[string]any `json:"created"`
		NotCreated map[string]any            `json:"notCreated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.Created) != 1 {
		t.Fatalf("created=%v notCreated=%v", resp.Created, resp.NotCreated)
	}
	id := mostRecentMessageID(t, f)
	got := messageWakeMailboxID(t, f, id, f.inbox.ID)
	if got == nil || *got != archive.ID {
		t.Errorf("WakeMailboxID = %v, want %d", got, archive.ID)
	}
}

func TestEmail_Set_Create_SnoozeWithoutWakeDestination_DefaultsToInbox(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: hello\r\n\r\nhello world"
	ref := f.putBlob(t, body)
	wakeAt := "2030-06-01T12:00:00Z"
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"create": map[string]any{
			"new1": map[string]any{
				"blobId":       ref.Hash,
				"mailboxIds":   map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
				"snoozedUntil": wakeAt,
			},
		},
	})
	var resp struct {
		Created    map[string]map[string]any `json:"created"`
		NotCreated map[string]any            `json:"notCreated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.Created) != 1 {
		t.Fatalf("created=%v notCreated=%v", resp.Created, resp.NotCreated)
	}
	id := mostRecentMessageID(t, f)
	got := messageWakeMailboxID(t, f, id, f.inbox.ID)
	if got == nil || *got != f.inbox.ID {
		t.Errorf("WakeMailboxID = %v, want Inbox (%d)", got, f.inbox.ID)
	}
}

func TestEmail_Set_Create_SnoozeWakeMailboxID_RejectsWithoutSnooze(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: hello\r\n\r\nhello world"
	ref := f.putBlob(t, body)
	archive, err := f.srv.Store.Meta().InsertMailbox(context.Background(), store.Mailbox{
		PrincipalID: f.pid, Name: "Archive",
	})
	if err != nil {
		t.Fatalf("InsertMailbox(Archive): %v", err)
	}
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"create": map[string]any{
			"new1": map[string]any{
				"blobId":              ref.Hash,
				"mailboxIds":          map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
				"snoozeWakeMailboxId": fmt.Sprintf("%d", archive.ID),
			},
		},
	})
	var resp struct {
		Created    map[string]map[string]any `json:"created"`
		NotCreated map[string]map[string]any `json:"notCreated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.Created) != 0 {
		t.Fatalf("expected create to be rejected, got created=%v", resp.Created)
	}
	serr, ok := resp.NotCreated["new1"]
	if !ok {
		t.Fatalf("expected notCreated entry, got: %s", raw)
	}
	if got, _ := serr["type"].(string); got != "invalidProperties" {
		t.Errorf("error type = %q, want invalidProperties", got)
	}
}

func TestEmailSet_ClearKeywordAlsoClearsDate(t *testing.T) {
	f := setupFixture(t)
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: kc\r\n\r\nbody"
	m := f.insertMessage(t, body, "kc", "a@example.test", "b@example.test", nil, "")
	t1 := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := f.srv.Store.Meta().SetSnooze(context.Background(), m.ID, f.inbox.ID, &t1, nil); err != nil {
		t.Fatalf("SetSnooze: %v", err)
	}
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", m.ID): map[string]any{
				"keywords/$snoozed": false,
			},
		},
	})
	var resp struct {
		Updated    map[string]any            `json:"updated"`
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.NotUpdated) != 0 {
		t.Fatalf("notUpdated = %v", resp.NotUpdated)
	}
	if messageHasSnoozeKeyword(t, f, m.ID) {
		t.Errorf("$snoozed keyword still present after clear")
	}
	if got := messageSnoozedUntil(t, f, m.ID); got != nil {
		t.Errorf("SnoozedUntil = %v, want nil after keyword clear", got)
	}
}

// TestEmail_Thread_IngestTimeResolution verifies that when message B is
// imported with an In-Reply-To header pointing at message A's Message-ID,
// Thread/get for B's threadId returns a thread containing both A and B.
//
// This is the end-to-end acceptance test for the ingest-time thread
// resolution introduced alongside migration 0022.
func TestEmail_Thread_IngestTimeResolution(t *testing.T) {
	f := setupFixture(t)
	accountID := protojmap.AccountIDForPrincipal(f.pid)

	// Ingest message A: a standalone original message.
	bodyA := "From: alice@example.test\r\nTo: bob@example.test\r\n" +
		"Subject: Hello\r\nMessage-ID: <thread-test-a@example.test>\r\n\r\nHello"
	refA := f.putBlob(t, bodyA)
	_, rawA := f.invoke(t, "Email/import", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"emails": map[string]any{
			"a": map[string]any{
				"blobId":     refA.Hash,
				"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
			},
		},
	})
	var importA struct {
		Created map[string]struct {
			ID string `json:"id"`
		} `json:"created"`
	}
	if err := json.Unmarshal(rawA, &importA); err != nil {
		t.Fatalf("unmarshal Email/import A: %v %s", err, rawA)
	}
	emailIDA := importA.Created["a"].ID
	if emailIDA == "" {
		t.Fatalf("Email/import A: no id in created: %s", rawA)
	}

	// Ingest message B: a reply to A.
	bodyB := "From: bob@example.test\r\nTo: alice@example.test\r\n" +
		"Subject: Re: Hello\r\nMessage-ID: <thread-test-b@example.test>\r\n" +
		"In-Reply-To: <thread-test-a@example.test>\r\n\r\nHi back"
	refB := f.putBlob(t, bodyB)
	_, rawB := f.invoke(t, "Email/import", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"emails": map[string]any{
			"b": map[string]any{
				"blobId":     refB.Hash,
				"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
			},
		},
	})
	var importB struct {
		Created map[string]struct {
			ID string `json:"id"`
		} `json:"created"`
	}
	if err := json.Unmarshal(rawB, &importB); err != nil {
		t.Fatalf("unmarshal Email/import B: %v %s", err, rawB)
	}
	emailIDB := importB.Created["b"].ID
	if emailIDB == "" {
		t.Fatalf("Email/import B: no id in created: %s", rawB)
	}

	// Fetch B's threadId via Email/get.
	_, rawGet := f.invoke(t, "Email/get", map[string]any{
		"accountId":  accountID,
		"ids":        []string{emailIDB},
		"properties": []string{"threadId"},
	})
	var getResp struct {
		List []struct {
			ID       string `json:"id"`
			ThreadID string `json:"threadId"`
		} `json:"list"`
	}
	if err := json.Unmarshal(rawGet, &getResp); err != nil {
		t.Fatalf("unmarshal Email/get: %v %s", err, rawGet)
	}
	if len(getResp.List) != 1 {
		t.Fatalf("Email/get list len = %d, want 1: %s", len(getResp.List), rawGet)
	}
	threadID := getResp.List[0].ThreadID
	if threadID == "" {
		t.Fatalf("Email/get: B has empty threadId: %s", rawGet)
	}

	// Thread/get with B's threadId must return a thread containing both
	// A and B.
	_, rawThread := f.invoke(t, "Thread/get", map[string]any{
		"accountId": accountID,
		"ids":       []string{threadID},
	})
	var threadResp struct {
		List []struct {
			ID       string   `json:"id"`
			EmailIDs []string `json:"emailIds"`
		} `json:"list"`
		NotFound []string `json:"notFound"`
	}
	if err := json.Unmarshal(rawThread, &threadResp); err != nil {
		t.Fatalf("unmarshal Thread/get: %v %s", err, rawThread)
	}
	if len(threadResp.NotFound) > 0 {
		t.Fatalf("Thread/get: notFound = %v for threadId %q", threadResp.NotFound, threadID)
	}
	if len(threadResp.List) != 1 {
		t.Fatalf("Thread/get: list len = %d, want 1: %s", len(threadResp.List), rawThread)
	}
	emailIDs := threadResp.List[0].EmailIDs
	if len(emailIDs) != 2 {
		t.Fatalf("Thread/get: emailIds = %v, want [A, B] (2 emails): %s",
			emailIDs, rawThread)
	}
	hasA, hasB := false, false
	for _, id := range emailIDs {
		if id == emailIDA {
			hasA = true
		}
		if id == emailIDB {
			hasB = true
		}
	}
	if !hasA || !hasB {
		t.Fatalf("Thread/get: emailIds = %v, want both A=%q and B=%q",
			emailIDs, emailIDA, emailIDB)
	}
}

// -- RFC 8621 §4.6 inline bodyValues creation path ----------------------

// setCreateFromBodyValues is a helper that fires Email/set with the
// inline-body payload and returns the raw set response.
func setCreateFromBodyValues(t *testing.T, f *fixture, payload map[string]any) (created map[string]map[string]any, notCreated map[string]map[string]any) {
	t.Helper()
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"create": map[string]any{
			"draft": payload,
		},
	})
	var resp struct {
		Created    map[string]map[string]any `json:"created"`
		NotCreated map[string]map[string]any `json:"notCreated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal Email/set response: %v: %s", err, raw)
	}
	return resp.Created, resp.NotCreated
}

// getBodyValues retrieves bodyValues for a message via Email/get.
func getBodyValues(t *testing.T, f *fixture, emailID string) (map[string]any, map[string]any) {
	t.Helper()
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId":           protojmap.AccountIDForPrincipal(f.pid),
		"ids":                 []string{emailID},
		"fetchTextBodyValues": true,
		"fetchHTMLBodyValues": true,
		"maxBodyValueBytes":   64 * 1024,
	})
	var resp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal Email/get response: %v: %s", err, raw)
	}
	if len(resp.List) != 1 {
		t.Fatalf("Email/get: got %d entries, want 1: %s", len(resp.List), raw)
	}
	bv, _ := resp.List[0]["bodyValues"].(map[string]any)
	tb, _ := resp.List[0]["textBody"].([]any)
	// Build a map of partId -> bodyValue from the flat bodyValues map,
	// filtered to the partIds listed in textBody.
	textPartIDs := map[string]struct{}{}
	for _, x := range tb {
		if m, ok := x.(map[string]any); ok {
			if pid, ok := m["partId"].(string); ok {
				textPartIDs[pid] = struct{}{}
			}
		}
	}
	textBV := map[string]any{}
	htmlBV := map[string]any{}
	for k, v := range bv {
		if _, ok := textPartIDs[k]; ok {
			textBV[k] = v
		} else {
			htmlBV[k] = v
		}
	}
	return textBV, htmlBV
}

func TestEmailSet_Create_FromBodyValues_TextOnly(t *testing.T) {
	f := setupFixture(t)

	created, notCreated := setCreateFromBodyValues(t, f, map[string]any{
		"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
		"keywords":   map[string]bool{"$draft": true, "$seen": true},
		"from":       []map[string]any{{"name": "Alice", "email": "alice@example.test"}},
		"to":         []map[string]any{{"name": "Bob", "email": "bob@example.test"}},
		"subject":    "Text-only draft",
		"bodyValues": map[string]any{
			"1": map[string]any{"value": "Hello Bob, this is a plain-text draft.", "isTruncated": false, "isEncodingProblem": false},
		},
		"textBody": []map[string]any{
			{"partId": "1", "type": "text/plain", "charset": "utf-8"},
		},
	})

	if len(notCreated) != 0 {
		t.Fatalf("notCreated = %v", notCreated)
	}
	if len(created) != 1 {
		t.Fatalf("created = %v", created)
	}
	emailID, _ := created["draft"]["id"].(string)
	if emailID == "" {
		t.Fatalf("no id in created: %v", created)
	}

	// Confirm body round-trips.
	textBV, _ := getBodyValues(t, f, emailID)
	found := false
	for _, v := range textBV {
		bv := v.(map[string]any)
		if strings.Contains(bv["value"].(string), "plain-text draft") {
			found = true
		}
	}
	if !found {
		t.Errorf("text body value not found in Email/get response; textBV=%v", textBV)
	}
}

func TestEmailSet_Create_FromBodyValues_HtmlOnly(t *testing.T) {
	f := setupFixture(t)

	created, notCreated := setCreateFromBodyValues(t, f, map[string]any{
		"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
		"keywords":   map[string]bool{"$draft": true},
		"from":       []map[string]any{{"name": "Alice", "email": "alice@example.test"}},
		"to":         []map[string]any{{"name": "Bob", "email": "bob@example.test"}},
		"subject":    "HTML draft",
		"bodyValues": map[string]any{
			"2": map[string]any{"value": "<p>Hello from HTML</p>", "isTruncated": false, "isEncodingProblem": false},
		},
		"htmlBody": []map[string]any{
			{"partId": "2", "type": "text/html", "charset": "utf-8"},
		},
	})

	if len(notCreated) != 0 {
		t.Fatalf("notCreated = %v", notCreated)
	}
	if len(created) != 1 {
		t.Fatalf("created = %v", created)
	}
	emailID, _ := created["draft"]["id"].(string)
	if emailID == "" {
		t.Fatalf("no id in created: %v", created)
	}

	// Email/get with fetchHTMLBodyValues should return the HTML content.
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId":           protojmap.AccountIDForPrincipal(f.pid),
		"ids":                 []string{emailID},
		"fetchHTMLBodyValues": true,
		"maxBodyValueBytes":   64 * 1024,
	})
	var getResp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &getResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	bv, _ := getResp.List[0]["bodyValues"].(map[string]any)
	found := false
	for _, v := range bv {
		if m, ok := v.(map[string]any); ok {
			if s, ok := m["value"].(string); ok && strings.Contains(s, "HTML") {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("HTML body value not found; bodyValues=%v", bv)
	}
}

func TestEmailSet_Create_FromBodyValues_Multipart(t *testing.T) {
	f := setupFixture(t)
	textContent := "This is the plain-text part."
	htmlContent := "<p>This is the HTML part.</p>"

	created, notCreated := setCreateFromBodyValues(t, f, map[string]any{
		"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
		"keywords":   map[string]bool{"$draft": true, "$seen": true},
		"from":       []map[string]any{{"name": "Alice", "email": "alice@example.test"}},
		"to":         []map[string]any{{"name": "Bob", "email": "bob@example.test"}},
		"subject":    "Multipart draft",
		"bodyValues": map[string]any{
			"1": map[string]any{"value": textContent, "isTruncated": false, "isEncodingProblem": false},
			"2": map[string]any{"value": htmlContent, "isTruncated": false, "isEncodingProblem": false},
		},
		"textBody": []map[string]any{
			{"partId": "1", "type": "text/plain", "charset": "utf-8"},
		},
		"htmlBody": []map[string]any{
			{"partId": "2", "type": "text/html", "charset": "utf-8"},
		},
	})

	if len(notCreated) != 0 {
		t.Fatalf("notCreated = %v", notCreated)
	}
	if len(created) != 1 {
		t.Fatalf("created = %v", created)
	}
	emailID, _ := created["draft"]["id"].(string)
	if emailID == "" {
		t.Fatalf("no id in created: %v", created)
	}

	// Fetch with both text and html body values.
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId":           protojmap.AccountIDForPrincipal(f.pid),
		"ids":                 []string{emailID},
		"fetchTextBodyValues": true,
		"fetchHTMLBodyValues": true,
		"maxBodyValueBytes":   64 * 1024,
	})
	var getResp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &getResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	item := getResp.List[0]
	bv, _ := item["bodyValues"].(map[string]any)
	if len(bv) < 2 {
		t.Fatalf("expected at least 2 body values (text + html), got %d: %s", len(bv), raw)
	}
	foundText, foundHTML := false, false
	for _, v := range bv {
		if m, ok := v.(map[string]any); ok {
			s, _ := m["value"].(string)
			if strings.Contains(s, "plain-text part") {
				foundText = true
			}
			if strings.Contains(s, "HTML part") {
				foundHTML = true
			}
		}
	}
	if !foundText {
		t.Errorf("text part not found in bodyValues: %v", bv)
	}
	if !foundHTML {
		t.Errorf("HTML part not found in bodyValues: %v", bv)
	}
}

func TestEmailSet_Create_FromBodyValues_WithReplyHeaders(t *testing.T) {
	f := setupFixture(t)

	originalMsgID := "<original-1234@example.test>"
	refMsgID := "<ref-5678@example.test>"

	created, notCreated := setCreateFromBodyValues(t, f, map[string]any{
		"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
		"keywords":   map[string]bool{"$draft": true},
		"from":       []map[string]any{{"name": "Bob", "email": "bob@example.test"}},
		"to":         []map[string]any{{"name": "Alice", "email": "alice@example.test"}},
		"subject":    "Re: Original",
		"inReplyTo":  []string{originalMsgID},
		"references": []string{refMsgID, originalMsgID},
		"bodyValues": map[string]any{
			"1": map[string]any{"value": "Thanks for the original message.", "isTruncated": false, "isEncodingProblem": false},
		},
		"textBody": []map[string]any{
			{"partId": "1", "type": "text/plain", "charset": "utf-8"},
		},
	})

	if len(notCreated) != 0 {
		t.Fatalf("notCreated = %v", notCreated)
	}
	if len(created) != 1 {
		t.Fatalf("created = %v", created)
	}
	emailID, _ := created["draft"]["id"].(string)
	if emailID == "" {
		t.Fatalf("no id in created: %v", created)
	}

	// Fetch the message and verify the envelope carries the reply headers.
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{emailID},
		"properties": []string{"inReplyTo", "references", "subject"},
	})
	var getResp struct {
		List []struct {
			InReplyTo  []string `json:"inReplyTo"`
			References []string `json:"references"`
			Subject    string   `json:"subject"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &getResp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(getResp.List) != 1 {
		t.Fatalf("got %d entries, want 1: %s", len(getResp.List), raw)
	}
	got := getResp.List[0]
	if len(got.InReplyTo) == 0 {
		t.Errorf("inReplyTo empty in Email/get response")
	} else if got.InReplyTo[0] != originalMsgID {
		t.Errorf("inReplyTo[0] = %q, want %q", got.InReplyTo[0], originalMsgID)
	}
	if got.Subject != "Re: Original" {
		t.Errorf("subject = %q, want Re: Original", got.Subject)
	}
}

// TestEmailSet_Create_OversizedBody_EnvelopeAndPlaceholderBody pins the re
// #244 fix: a message whose assembled RFC 5322 body exceeds mailparse's
// MaxSize must still persist a non-empty envelope (From/Subject/MessageID)
// at create time, and Email/get must render a defined, non-empty
// placeholder body instead of silently returning empty sender/body.
//
// The parser is swapped for one with a tiny MaxSize (200 bytes) via
// email.SetParser so the test does not need to synthesize a real 50 MiB
// message; the code path exercised is identical because the parser
// injection point is shared by createEmail and Email/get's render path.
func TestEmailSet_Create_OversizedBody_EnvelopeAndPlaceholderBody(t *testing.T) {
	f := setupFixture(t)

	const tinyMaxSize = 200
	email.SetParser(f.registry, func(r io.Reader) (mailparse.Message, error) {
		opts := mailparse.NewParseOptions()
		opts.MaxSize = tinyMaxSize
		return mailparse.Parse(r, opts)
	})

	// The assembled message (headers + this body) comfortably exceeds
	// tinyMaxSize.
	bigBody := strings.Repeat("padding padding padding padding padding\n", 20)

	created, notCreated := setCreateFromBodyValues(t, f, map[string]any{
		"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
		"keywords":   map[string]bool{"$seen": true},
		"from":       []map[string]any{{"name": "Alice", "email": "alice@example.test"}},
		"to":         []map[string]any{{"name": "Bob", "email": "bob@example.test"}},
		"subject":    "An oversized reply",
		"bodyValues": map[string]any{
			"1": map[string]any{"value": bigBody, "isTruncated": false, "isEncodingProblem": false},
		},
		"textBody": []map[string]any{
			{"partId": "1", "type": "text/plain", "charset": "utf-8"},
		},
	})
	if len(notCreated) != 0 {
		t.Fatalf("notCreated = %v", notCreated)
	}
	if len(created) != 1 {
		t.Fatalf("created = %v", created)
	}
	emailID, _ := created["draft"]["id"].(string)
	if emailID == "" {
		t.Fatalf("no id in created: %v", created)
	}

	// The store's persisted Envelope must not be empty: this is the
	// env_message_id-empty defect from #244's root cause.
	midU, err := strconv.ParseUint(emailID, 10, 64)
	if err != nil {
		t.Fatalf("parse email id %q: %v", emailID, err)
	}
	stored, err := f.srv.Store.Meta().GetMessage(context.Background(), store.MessageID(midU))
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if stored.Envelope.MessageID == "" {
		t.Errorf("OBSERVED BUG: stored Envelope.MessageID is empty for an oversized message")
	}
	if stored.Envelope.From == "" {
		t.Errorf("OBSERVED BUG: stored Envelope.From is empty for an oversized message")
	}
	if stored.Envelope.Subject != "An oversized reply" {
		t.Errorf("stored Envelope.Subject = %q, want %q", stored.Envelope.Subject, "An oversized reply")
	}
	// re #143 (maintainer finding #2): an Email/set create records
	// store.IngestSourceJMAPImport on the stored message.
	if stored.IngestSource != store.IngestSourceJMAPImport {
		t.Errorf("IngestSource = %q; want %q", stored.IngestSource, store.IngestSourceJMAPImport)
	}

	// Email/get must render sender/subject from the (now correct) envelope
	// and a non-empty placeholder body rather than "(no sender)"/"(no body)".
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId":           protojmap.AccountIDForPrincipal(f.pid),
		"ids":                 []string{emailID},
		"fetchTextBodyValues": true,
	})
	var getResp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &getResp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(getResp.List) != 1 {
		t.Fatalf("got %d entries, want 1: %s", len(getResp.List), raw)
	}
	got := getResp.List[0]
	if got["subject"] != "An oversized reply" {
		t.Errorf("subject = %v, want %q", got["subject"], "An oversized reply")
	}
	fromList, _ := got["from"].([]any)
	if len(fromList) == 0 {
		t.Errorf("OBSERVED BUG: from is empty in Email/get response: %v", got)
	}
	bv, _ := got["bodyValues"].(map[string]any)
	if len(bv) == 0 {
		t.Fatalf("OBSERVED BUG: bodyValues empty in Email/get response: %v", got)
	}
	foundPlaceholder := false
	for _, v := range bv {
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		s, _ := m["value"].(string)
		if strings.Contains(s, "exceeds the") && strings.Contains(s, "size limit") {
			foundPlaceholder = true
		}
		if s == "" {
			t.Errorf("OBSERVED BUG: empty body value placeholder: %v", m)
		}
	}
	if !foundPlaceholder {
		t.Errorf("expected a size-limit placeholder body value, got bodyValues=%v", bv)
	}
}

// TestEmailGet_RepairsPreExistingEmptyEnvelope_OversizedMessage pins the
// re #244 gap the fix-verifier surfaced: create-time-only correctness does
// not help a row that was ALREADY persisted with an empty envelope by the
// pre-fix bug (the maintainer's actual reported message). This test starts
// from exactly that state -- a row inserted directly via the store with an
// empty Envelope, deliberately bypassing Email/set create -- and asserts
// that a single Email/get call both (a) renders the correct sender/subject
// in its response and (b) repairs the STORED row, so every later read is
// correct too, not just this one response.
func TestEmailGet_RepairsPreExistingEmptyEnvelope_OversizedMessage(t *testing.T) {
	testEmailGet_RepairsPreExistingEmptyEnvelope_OversizedMessage(t, setupFixture(t))
}

// TestEmailGet_RepairsPreExistingEmptyEnvelope_OversizedMessage_Postgres is
// the Postgres leg: this test is the one exercising the new
// store.Metadata.BackfillMessageEnvelope method added for the re #244
// repair-on-read path, so both backend implementations need direct
// coverage, not just storesqlite's. Skips when HEROLD_PG_DSN is not set.
func TestEmailGet_RepairsPreExistingEmptyEnvelope_OversizedMessage_Postgres(t *testing.T) {
	testEmailGet_RepairsPreExistingEmptyEnvelope_OversizedMessage(t, setupFixturePostgres(t))
}

// testEmailGet_RepairsPreExistingEmptyEnvelope_OversizedMessage is the
// backend-agnostic test body shared by the SQLite and Postgres variants
// above.
func testEmailGet_RepairsPreExistingEmptyEnvelope_OversizedMessage(t *testing.T, f *fixture) {
	const tinyMaxSize = 200
	email.SetParser(f.registry, func(r io.Reader) (mailparse.Message, error) {
		opts := mailparse.NewParseOptions()
		opts.MaxSize = tinyMaxSize
		return mailparse.Parse(r, opts)
	})

	rawBody := "From: Carol <carol@example.test>\r\n" +
		"To: Dave <dave@example.test>\r\n" +
		"Subject: Legacy oversized message\r\n" +
		"Message-ID: <legacy-oversized-1@example.test>\r\n" +
		"\r\n" +
		strings.Repeat("padding padding padding padding padding\n", 20)

	// Simulate a row exactly as the pre-#244 code left it: the blob holds a
	// perfectly good message with valid headers, but the row's cached
	// Envelope was written empty because the create-time parse silently
	// discarded its error. insertMessage writes the row directly via the
	// store, bypassing Email/set entirely, so this is NOT a fresh create.
	m := f.insertMessage(t, rawBody, "" /* subject */, "" /* from */, "dave@example.test", nil, "")

	preRepair, err := f.srv.Store.Meta().GetMessage(context.Background(), m.ID)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if preRepair.Envelope.MessageID != "" || preRepair.Envelope.From != "" || preRepair.Envelope.Subject != "" {
		t.Fatalf("test setup: expected an empty persisted envelope before repair, got %+v", preRepair.Envelope)
	}

	emailID := fmt.Sprintf("%d", m.ID)
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{emailID},
	})
	var getResp struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &getResp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(getResp.List) != 1 {
		t.Fatalf("got %d entries, want 1: %s", len(getResp.List), raw)
	}
	got := getResp.List[0]
	if got["subject"] != "Legacy oversized message" {
		t.Errorf("OBSERVED BUG: response subject = %v, want %q", got["subject"], "Legacy oversized message")
	}
	fromList, _ := got["from"].([]any)
	if len(fromList) == 0 {
		t.Errorf("OBSERVED BUG: response from is empty")
	} else if first, ok := fromList[0].(map[string]any); !ok || first["email"] != "carol@example.test" {
		t.Errorf("response from[0] = %v, want email carol@example.test", fromList)
	}
	msgIDs, _ := got["messageId"].([]any)
	if len(msgIDs) == 0 || msgIDs[0] != "legacy-oversized-1@example.test" {
		t.Errorf("OBSERVED BUG: response messageId = %v, want [legacy-oversized-1@example.test]", msgIDs)
	}

	// The critical assertion: the STORED row must now carry the recovered
	// envelope too, so every subsequent read (this message's thread
	// resolution, IMAP FETCH ENVELOPE, a second Email/get) sees the
	// correction -- not just the one response above.
	postRepair, err := f.srv.Store.Meta().GetMessage(context.Background(), m.ID)
	if err != nil {
		t.Fatalf("GetMessage after repair: %v", err)
	}
	if postRepair.Envelope.MessageID != "legacy-oversized-1@example.test" {
		t.Errorf("OBSERVED BUG: persisted Envelope.MessageID after repair = %q, want %q",
			postRepair.Envelope.MessageID, "legacy-oversized-1@example.test")
	}
	if postRepair.Envelope.From == "" {
		t.Errorf("OBSERVED BUG: persisted Envelope.From after repair is still empty")
	}
	if postRepair.Envelope.Subject != "Legacy oversized message" {
		t.Errorf("persisted Envelope.Subject after repair = %q, want %q",
			postRepair.Envelope.Subject, "Legacy oversized message")
	}
}

// TestEmailSet_Create_ReplyJoinsParentThread verifies that when a reply is
// created via Email/set with inReplyTo pointing at an existing message, the
// create response contains the SAME threadId as the parent (REQ-PROTO-40).
//
// The bug this guards against: insertMessageTx updates thread_id in the DB
// during the insert transaction, but the caller's store.Message struct is not
// updated. Before the fix, createEmail rendered the response from the stale
// struct (ThreadID == 0), producing a fresh threadId instead of the parent's.
func TestEmailSet_Create_ReplyJoinsParentThread(t *testing.T) {
	f := setupFixture(t)
	ctx := context.Background()

	// Insert the parent message with a known Message-ID via the store directly.
	parentMsgID := "<parent-thread-root@example.test>"
	parentBody := "From: bob@example.test\r\nTo: alice@example.test\r\n" +
		"Subject: Hello\r\nMessage-ID: " + parentMsgID + "\r\n\r\nbody"
	parentRef, err := f.srv.Store.Blobs().Put(ctx, strings.NewReader(parentBody))
	if err != nil {
		t.Fatalf("Blobs.Put parent: %v", err)
	}
	now := f.srv.Clock.Now()
	if _, _, err := f.srv.Store.Meta().InsertMessage(ctx, store.Message{
		PrincipalID:  f.pid,
		Blob:         parentRef,
		Size:         parentRef.Size,
		InternalDate: now,
		ReceivedAt:   now,
		Envelope: store.Envelope{
			Subject:   "Hello",
			From:      "bob@example.test",
			To:        "alice@example.test",
			MessageID: parentMsgID,
		},
	}, []store.MessageMailbox{{MailboxID: f.inbox.ID}}); err != nil {
		t.Fatalf("InsertMessage parent: %v", err)
	}
	parentID := mostRecentMessageID(t, f)

	// Get the parent's threadId via Email/get (canonical source of truth).
	_, rawParent := f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{fmt.Sprintf("%d", parentID)},
		"properties": []string{"threadId"},
	})
	var parentGet struct {
		List []struct {
			ThreadID string `json:"threadId"`
		} `json:"list"`
	}
	if err := json.Unmarshal(rawParent, &parentGet); err != nil {
		t.Fatalf("unmarshal parent Email/get: %v: %s", err, rawParent)
	}
	if len(parentGet.List) == 0 {
		t.Fatalf("parent not found via Email/get")
	}
	parentThreadID := parentGet.List[0].ThreadID
	if parentThreadID == "" {
		t.Fatalf("parent threadId is empty")
	}

	// Create a reply via Email/set create (inline path) with inReplyTo
	// pointing at the parent's message-id.
	created, notCreated := setCreateFromBodyValues(t, f, map[string]any{
		"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
		"from":       []map[string]any{{"email": "alice@example.test"}},
		"to":         []map[string]any{{"email": "bob@example.test"}},
		"subject":    "Re: Hello",
		"inReplyTo":  []string{parentMsgID},
		"references": []string{parentMsgID},
		"bodyValues": map[string]any{
			"1": map[string]any{"value": "reply body", "isTruncated": false, "isEncodingProblem": false},
		},
		"textBody": []map[string]any{
			{"partId": "1", "type": "text/plain"},
		},
	})
	if len(notCreated) != 0 {
		t.Fatalf("Email/set notCreated: %v", notCreated)
	}
	if len(created) == 0 {
		t.Fatalf("Email/set created nothing")
	}
	replyCreate := created["draft"]

	// The create RESPONSE must carry the correct threadId (RFC 8621 §4.6).
	// Before the fix this returned the reply's own ID as a fresh thread.
	replyThreadID, _ := replyCreate["threadId"].(string)
	if replyThreadID == "" {
		t.Fatalf("reply create response missing threadId: %v", replyCreate)
	}
	if replyThreadID != parentThreadID {
		t.Errorf("reply create response threadId = %q, want %q (parent thread)", replyThreadID, parentThreadID)
	}

	// Also confirm via Email/get that the stored threadId is consistent.
	replyEmailID, _ := replyCreate["id"].(string)
	_, rawReply := f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{replyEmailID},
		"properties": []string{"threadId"},
	})
	var replyGet struct {
		List []struct {
			ThreadID string `json:"threadId"`
		} `json:"list"`
	}
	if err := json.Unmarshal(rawReply, &replyGet); err != nil {
		t.Fatalf("unmarshal reply Email/get: %v: %s", err, rawReply)
	}
	if len(replyGet.List) == 0 {
		t.Fatalf("reply not found via Email/get")
	}
	if got := replyGet.List[0].ThreadID; got != parentThreadID {
		t.Errorf("reply Email/get threadId = %q, want %q (parent thread)", got, parentThreadID)
	}
}

func TestEmailSet_Create_NoBlobAndNoBody(t *testing.T) {
	f := setupFixture(t)

	created, notCreated := setCreateFromBodyValues(t, f, map[string]any{
		"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
		"keywords":   map[string]bool{"$draft": true},
		// No blobId, no bodyValues, no textBody, no htmlBody.
	})

	if len(created) != 0 {
		t.Fatalf("expected no created entry, got %v", created)
	}
	if len(notCreated) != 1 {
		t.Fatalf("expected 1 notCreated entry, got %v", notCreated)
	}
	entry := notCreated["draft"]
	if errType, _ := entry["type"].(string); errType != "invalidProperties" {
		t.Errorf("error type = %q, want invalidProperties", errType)
	}
	desc, _ := entry["description"].(string)
	if !strings.Contains(desc, "blobId") {
		t.Errorf("error description %q does not mention blobId", desc)
	}
}

// -- hasAttachment regression tests ----------------------------------------

// TestEmailGet_HasAttachment_InlineOnly_False verifies that a multipart/related
// message whose only non-text parts are cid-referenced inline images (all with
// Content-Disposition: inline) yields hasAttachment==false in Email/get. This
// is the regression test for the neni.eml (OpenTable confirmation) repro where
// the paperclip icon appeared even though the message had no downloadable
// attachments.
func TestEmailGet_HasAttachment_InlineOnly_False(t *testing.T) {
	f := setupFixture(t)

	const bnd = "TESTINLINEBND"
	var b strings.Builder
	b.WriteString("From: sender@example.test\r\nTo: rcpt@example.test\r\n")
	b.WriteString("Subject: inline only\r\nMIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/related; boundary=\"" + bnd + "\"\r\n\r\n")
	b.WriteString("--" + bnd + "\r\n")
	b.WriteString("Content-Type: text/html; charset=utf-8\r\n\r\n")
	b.WriteString("<html><body><img src=\"cid:img1@test\"/><img src=\"cid:img2@test\"/></body></html>\r\n")
	b.WriteString("--" + bnd + "\r\n")
	b.WriteString("Content-Type: image/png\r\n")
	b.WriteString("Content-Disposition: inline\r\n")
	b.WriteString("Content-ID: <img1@test>\r\n\r\n")
	b.WriteString("FAKEPNGDATA\r\n")
	b.WriteString("--" + bnd + "\r\n")
	b.WriteString("Content-Type: image/jpeg\r\n")
	b.WriteString("Content-Disposition: inline\r\n")
	b.WriteString("Content-ID: <img2@test>\r\n\r\n")
	b.WriteString("FAKEJPEGDATA\r\n")
	b.WriteString("--" + bnd + "--\r\n")

	m := f.insertMessage(t, b.String(), "inline only", "sender@example.test", "rcpt@example.test", nil, "")

	// First Email/get: goes through the full body-parse path and
	// also persists body meta. attachments is included so the
	// response exercises the full body render (not just precomputed meta).
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{fmt.Sprintf("%d", m.ID)},
		"properties": []string{"hasAttachment", "attachments"},
	})
	var resp struct {
		List []struct {
			HasAttachment bool  `json:"hasAttachment"`
			Attachments   []any `json:"attachments"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.List) != 1 {
		t.Fatalf("want 1 message, got %d: %s", len(resp.List), raw)
	}
	msg := resp.List[0]
	if msg.HasAttachment {
		t.Errorf("hasAttachment = true for inline-only message, want false (raw=%s)", raw)
	}
	// The attachments list still includes the inline images per spec —
	// only hasAttachment changes, not the attachments property itself.
	if len(msg.Attachments) != 2 {
		t.Errorf("attachments = %d, want 2 inline images in list (raw=%s)", len(msg.Attachments), raw)
	}

	// Second Email/get: hasAttachment is now served from the precomputed
	// body-meta (BodyMetaComputed=true after the first call). Verify the
	// persisted value is also false.
	_, raw2 := f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{fmt.Sprintf("%d", m.ID)},
		"properties": []string{"hasAttachment"},
	})
	var resp2 struct {
		List []struct {
			HasAttachment bool `json:"hasAttachment"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw2, &resp2); err != nil {
		t.Fatalf("unmarshal second: %v: %s", err, raw2)
	}
	if len(resp2.List) != 1 {
		t.Fatalf("second: want 1 message, got %d", len(resp2.List))
	}
	if resp2.List[0].HasAttachment {
		t.Errorf("precomputed-meta path: hasAttachment = true, want false (raw=%s)", raw2)
	}
}

// TestEmailGet_HasAttachment_RealAttachment_True verifies that a message
// with an explicit Content-Disposition: attachment part yields
// hasAttachment==true in Email/get.
func TestEmailGet_HasAttachment_RealAttachment_True(t *testing.T) {
	f := setupFixture(t)

	const bnd = "TESTATTBND"
	body := "From: sender@example.test\r\nTo: rcpt@example.test\r\n" +
		"Subject: with attachment\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=\"" + bnd + "\"\r\n\r\n" +
		"--" + bnd + "\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\n" +
		"Here is the attachment.\r\n" +
		"--" + bnd + "\r\n" +
		"Content-Type: application/pdf\r\n" +
		"Content-Disposition: attachment; filename=\"report.pdf\"\r\n\r\n" +
		"FAKEPDFDATA\r\n" +
		"--" + bnd + "--\r\n"

	m := f.insertMessage(t, body, "with attachment", "sender@example.test", "rcpt@example.test", nil, "")

	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{fmt.Sprintf("%d", m.ID)},
		"properties": []string{"hasAttachment"},
	})
	var resp struct {
		List []struct {
			HasAttachment bool `json:"hasAttachment"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.List) != 1 {
		t.Fatalf("want 1 message, got %d: %s", len(resp.List), raw)
	}
	if !resp.List[0].HasAttachment {
		t.Errorf("hasAttachment = false for message with Content-Disposition: attachment, want true (raw=%s)", raw)
	}
}

// TestEmailGet_MailboxIds_MultiMailbox verifies that Email/get returns all
// mailbox memberships in the mailboxIds map (REQ-STORE-36, jmaptest
// email/get-mailbox-ids).
func TestEmailGet_MailboxIds_MultiMailbox(t *testing.T) {
	f := setupFixture(t)
	ctx := context.Background()

	// Create a second mailbox.
	drafts, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Drafts",
		Attributes:  store.MailboxAttrDrafts,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Drafts: %v", err)
	}

	// Insert a message and then add it to the second mailbox.
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: multi\r\n\r\nbody"
	m := f.insertMessage(t, body, "multi", "a@example.test", "b@example.test", nil, "")

	if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, m.ID, drafts.ID); err != nil {
		t.Fatalf("AddMessageToMailbox: %v", err)
	}

	// Email/get should return both mailbox ids.
	emailID := fmt.Sprintf("%d", m.ID)
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{emailID},
		"properties": []string{"mailboxIds"},
	})
	var resp struct {
		List []struct {
			MailboxIDs map[string]bool `json:"mailboxIds"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.List) != 1 {
		t.Fatalf("got %d list entries, want 1: %s", len(resp.List), raw)
	}
	mbIDs := resp.List[0].MailboxIDs
	inboxKey := fmt.Sprintf("%d", f.inbox.ID)
	draftsKey := fmt.Sprintf("%d", drafts.ID)
	if !mbIDs[inboxKey] {
		t.Errorf("INBOX (%s) missing from mailboxIds: %v", inboxKey, mbIDs)
	}
	if !mbIDs[draftsKey] {
		t.Errorf("Drafts (%s) missing from mailboxIds: %v", draftsKey, mbIDs)
	}
	if len(mbIDs) != 2 {
		t.Errorf("expected exactly 2 mailboxIds, got %d: %v", len(mbIDs), mbIDs)
	}
}

// TestEmailSet_Update_AddMailbox verifies that patching mailboxIds with an
// incremental mailboxIds/<id>: true adds the message to that mailbox without
// removing the existing membership (REQ-STORE-36, jmaptest
// email/set-update-add-mailbox).
func TestEmailSet_Update_AddMailbox(t *testing.T) {
	f := setupFixture(t)
	ctx := context.Background()

	drafts, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Drafts",
		Attributes:  store.MailboxAttrDrafts,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Drafts: %v", err)
	}

	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: add-mb\r\n\r\nbody"
	m := f.insertMessage(t, body, "add-mb", "a@example.test", "b@example.test", nil, "")
	emailID := fmt.Sprintf("%d", m.ID)
	draftsKey := fmt.Sprintf("%d", drafts.ID)

	// Patch: add Drafts to this message's mailboxIds.
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			emailID: map[string]any{
				"mailboxIds/" + draftsKey: true,
			},
		},
	})
	var setResp struct {
		Updated    map[string]any `json:"updated"`
		NotUpdated map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &setResp); err != nil {
		t.Fatalf("unmarshal set: %v: %s", err, raw)
	}
	if _, ok := setResp.Updated[emailID]; !ok {
		t.Fatalf("message not updated; notUpdated=%v", setResp.NotUpdated)
	}

	// Verify via Email/get that both mailboxes appear.
	_, raw = f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{emailID},
		"properties": []string{"mailboxIds"},
	})
	var getResp struct {
		List []struct {
			MailboxIDs map[string]bool `json:"mailboxIds"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &getResp); err != nil {
		t.Fatalf("unmarshal get: %v: %s", err, raw)
	}
	if len(getResp.List) != 1 {
		t.Fatalf("got %d list entries, want 1: %s", len(getResp.List), raw)
	}
	mbIDs := getResp.List[0].MailboxIDs
	inboxKey := fmt.Sprintf("%d", f.inbox.ID)
	if !mbIDs[inboxKey] {
		t.Errorf("INBOX missing after add: %v", mbIDs)
	}
	if !mbIDs[draftsKey] {
		t.Errorf("Drafts missing after add: %v", mbIDs)
	}
}

// TestEmailSet_Update_RemoveMailbox verifies that patching mailboxIds/<id>:
// false removes the message from that mailbox while preserving other
// memberships (REQ-STORE-36, jmaptest email/set-update-remove-mailbox).
func TestEmailSet_Update_RemoveMailbox(t *testing.T) {
	f := setupFixture(t)
	ctx := context.Background()

	drafts, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Drafts",
		Attributes:  store.MailboxAttrDrafts,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Drafts: %v", err)
	}

	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: rm-mb\r\n\r\nbody"
	m := f.insertMessage(t, body, "rm-mb", "a@example.test", "b@example.test", nil, "")

	// Add to Drafts first.
	if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, m.ID, drafts.ID); err != nil {
		t.Fatalf("AddMessageToMailbox: %v", err)
	}

	emailID := fmt.Sprintf("%d", m.ID)
	draftsKey := fmt.Sprintf("%d", drafts.ID)

	// Patch: remove Drafts.
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			emailID: map[string]any{
				"mailboxIds/" + draftsKey: false,
			},
		},
	})
	var setResp struct {
		Updated    map[string]any `json:"updated"`
		NotUpdated map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &setResp); err != nil {
		t.Fatalf("unmarshal set: %v: %s", err, raw)
	}
	if _, ok := setResp.Updated[emailID]; !ok {
		t.Fatalf("message not updated; notUpdated=%v", setResp.NotUpdated)
	}

	// Verify INBOX still present and Drafts gone.
	_, raw = f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{emailID},
		"properties": []string{"mailboxIds"},
	})
	var getResp struct {
		List []struct {
			MailboxIDs map[string]bool `json:"mailboxIds"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &getResp); err != nil {
		t.Fatalf("unmarshal get: %v: %s", err, raw)
	}
	if len(getResp.List) != 1 {
		t.Fatalf("got %d list entries, want 1: %s", len(getResp.List), raw)
	}
	mbIDs := getResp.List[0].MailboxIDs
	inboxKey := fmt.Sprintf("%d", f.inbox.ID)
	if !mbIDs[inboxKey] {
		t.Errorf("INBOX missing after Drafts removal: %v", mbIDs)
	}
	if mbIDs[draftsKey] {
		t.Errorf("Drafts still present after removal: %v", mbIDs)
	}
	if len(mbIDs) != 1 {
		t.Errorf("expected exactly 1 mailboxId after removal, got %d: %v", len(mbIDs), mbIDs)
	}
}

// TestEmailSet_Destroy_RemovesFromAllMailboxes verifies that Email/set destroy
// removes a message from every mailbox it belongs to, not just the first one
// (REQ-STORE-33, jmaptest email/set-destroy-removes-from-all-mailboxes).
func TestEmailSet_Destroy_RemovesFromAllMailboxes(t *testing.T) {
	f := setupFixture(t)
	ctx := context.Background()

	drafts, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Drafts",
		Attributes:  store.MailboxAttrDrafts,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Drafts: %v", err)
	}

	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: destroy-all\r\n\r\nbody"
	m := f.insertMessage(t, body, "destroy-all", "a@example.test", "b@example.test", nil, "")

	// Add to Drafts too.
	if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, m.ID, drafts.ID); err != nil {
		t.Fatalf("AddMessageToMailbox: %v", err)
	}

	emailID := fmt.Sprintf("%d", m.ID)

	// Destroy.
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"destroy":   []string{emailID},
	})
	var setResp struct {
		Destroyed    []string       `json:"destroyed"`
		NotDestroyed map[string]any `json:"notDestroyed"`
	}
	if err := json.Unmarshal(raw, &setResp); err != nil {
		t.Fatalf("unmarshal set: %v: %s", err, raw)
	}
	found := false
	for _, d := range setResp.Destroyed {
		if d == emailID {
			found = true
		}
	}
	if !found {
		t.Fatalf("email %s not in destroyed list %v; notDestroyed=%v", emailID, setResp.Destroyed, setResp.NotDestroyed)
	}

	// Verify the message is gone from both mailboxes.
	_, raw = f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{emailID},
		"properties": []string{"id"},
	})
	var getResp struct {
		List     []any    `json:"list"`
		NotFound []string `json:"notFound"`
	}
	if err := json.Unmarshal(raw, &getResp); err != nil {
		t.Fatalf("unmarshal get: %v: %s", err, raw)
	}
	if len(getResp.List) != 0 {
		t.Errorf("message still returned after destroy: %s", raw)
	}
	if len(getResp.NotFound) != 1 || getResp.NotFound[0] != emailID {
		t.Errorf("expected notFound=[%s], got %v: %s", emailID, getResp.NotFound, raw)
	}

	// Verify neither mailbox has the message in the store directly.
	msgs, err := f.srv.Store.Meta().ListMessages(ctx, f.inbox.ID, store.MessageFilter{})
	if err != nil {
		t.Fatalf("ListMessages INBOX: %v", err)
	}
	for _, msg := range msgs {
		if msg.ID == m.ID {
			t.Errorf("message still present in INBOX after destroy")
		}
	}
	msgs, err = f.srv.Store.Meta().ListMessages(ctx, drafts.ID, store.MessageFilter{})
	if err != nil {
		t.Fatalf("ListMessages Drafts: %v", err)
	}
	for _, msg := range msgs {
		if msg.ID == m.ID {
			t.Errorf("message still present in Drafts after destroy")
		}
	}
}

// TestEmailSet_Create_MultipleMailboxes verifies that Email/set create
// with multiple mailboxIds creates a single message with memberships in
// all specified mailboxes (REQ-STORE-36).
func TestEmailSet_Create_MultipleMailboxes(t *testing.T) {
	f := setupFixture(t)
	ctx := context.Background()

	drafts, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Drafts",
		Attributes:  store.MailboxAttrDrafts,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Drafts: %v", err)
	}

	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: multi-create\r\n\r\nbody"
	ref := f.putBlob(t, body)

	inboxKey := fmt.Sprintf("%d", f.inbox.ID)
	draftsKey := fmt.Sprintf("%d", drafts.ID)

	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"create": map[string]any{
			"new1": map[string]any{
				"blobId": ref.Hash,
				"mailboxIds": map[string]bool{
					inboxKey:  true,
					draftsKey: true,
				},
			},
		},
	})
	var setResp struct {
		Created    map[string]map[string]any `json:"created"`
		NotCreated map[string]any            `json:"notCreated"`
	}
	if err := json.Unmarshal(raw, &setResp); err != nil {
		t.Fatalf("unmarshal set: %v: %s", err, raw)
	}
	if len(setResp.NotCreated) > 0 {
		t.Fatalf("notCreated=%v", setResp.NotCreated)
	}
	if len(setResp.Created) != 1 {
		t.Fatalf("created=%v", setResp.Created)
	}
	emailID, _ := setResp.Created["new1"]["id"].(string)
	if emailID == "" {
		t.Fatalf("no id in created: %v", setResp.Created)
	}

	// Verify both mailboxes appear in Email/get.
	_, raw = f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{emailID},
		"properties": []string{"mailboxIds"},
	})
	var getResp struct {
		List []struct {
			MailboxIDs map[string]bool `json:"mailboxIds"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &getResp); err != nil {
		t.Fatalf("unmarshal get: %v: %s", err, raw)
	}
	if len(getResp.List) != 1 {
		t.Fatalf("got %d list entries, want 1: %s", len(getResp.List), raw)
	}
	mbIDs := getResp.List[0].MailboxIDs
	if !mbIDs[inboxKey] {
		t.Errorf("INBOX missing from created message mailboxIds: %v", mbIDs)
	}
	if !mbIDs[draftsKey] {
		t.Errorf("Drafts missing from created message mailboxIds: %v", mbIDs)
	}
	if len(mbIDs) != 2 {
		t.Errorf("expected 2 mailboxIds, got %d: %v", len(mbIDs), mbIDs)
	}

	// Verify only ONE message row was created (not two).
	feed, err := f.srv.Store.Meta().ReadChangeFeed(ctx, f.pid, 0, 1000)
	if err != nil {
		t.Fatalf("ReadChangeFeed: %v", err)
	}
	var emailCreatedIDs []store.MessageID
	seen := make(map[store.MessageID]bool)
	for _, e := range feed {
		if e.Kind == store.EntityKindEmail && e.Op == store.ChangeOpCreated {
			mid := store.MessageID(e.EntityID)
			if !seen[mid] {
				seen[mid] = true
				emailCreatedIDs = append(emailCreatedIDs, mid)
			}
		}
	}
	if len(emailCreatedIDs) != 1 {
		t.Errorf("expected 1 unique message created, got %d: %v", len(emailCreatedIDs), emailCreatedIDs)
	}
}

// TestEmail_Attachment_BlobDownload_RoundTrip inserts a multipart/mixed
// message with an image attachment, asserts that Email/get returns an
// attachment entry whose blobId is a synthesized "<msgHash>/p<N>" form, then
// fetches that blobId via the JMAP download endpoint and checks the response
// body matches the original attachment bytes.
//
// This is the regression test for the blobNotFound 404 reported in issue #1:
// the download handler must resolve synthetic per-part blobIds by re-parsing
// the message blob rather than forwarding the literal string to the blob store.
func TestEmail_Attachment_BlobDownload_RoundTrip(t *testing.T) {
	f := setupFixture(t)

	// Minimal valid JPEG magic bytes (just enough to look like binary image data).
	imgData := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
	imgB64 := base64.StdEncoding.EncodeToString(imgData)

	msgBody := strings.Join([]string{
		"From: sender@example.test",
		"To: rcpt@example.test",
		"Subject: image attachment test",
		"MIME-Version: 1.0",
		"Content-Type: multipart/mixed; boundary=\"testboundary\"",
		"",
		"--testboundary",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"see attached image",
		"--testboundary",
		"Content-Type: image/jpeg",
		"Content-Disposition: attachment; filename=\"photo.jpg\"",
		"Content-Transfer-Encoding: base64",
		"",
		imgB64,
		"--testboundary--",
	}, "\r\n")

	m := f.insertMessage(t, msgBody, "image attachment test",
		"sender@example.test", "rcpt@example.test", nil, "")

	// Fetch the email with body properties so attachments are populated.
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{fmt.Sprintf("%d", m.ID)},
		"properties": []string{"attachments", "hasAttachment"},
	})

	var resp struct {
		List []struct {
			Attachments []struct {
				BlobID string `json:"blobId"`
				Type   string `json:"type"`
				Name   string `json:"name"`
			} `json:"attachments"`
			HasAttachment bool `json:"hasAttachment"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if len(resp.List) != 1 {
		t.Fatalf("got %d messages, want 1: %s", len(resp.List), raw)
	}
	em := resp.List[0]
	if !em.HasAttachment {
		t.Fatalf("hasAttachment=false, want true (raw=%s)", raw)
	}
	if len(em.Attachments) == 0 {
		t.Fatalf("attachments empty (raw=%s)", raw)
	}

	att := em.Attachments[0]
	if att.BlobID == "" {
		t.Fatalf("attachment blobId empty (raw=%s)", raw)
	}
	// The synthesized blob id must contain a slash and a part suffix.
	if !strings.Contains(att.BlobID, "/p") {
		t.Errorf("attachment blobId %q does not look like a synthesized part id", att.BlobID)
	}

	// Download the part via the JMAP download endpoint.
	// The blobId contains a slash that must be percent-encoded in the URL so
	// it arrives as a single {blobId} path segment to the handler.
	encodedBlobID := strings.ReplaceAll(att.BlobID, "/", "%2F")
	accountID := protojmap.AccountIDForPrincipal(f.pid)
	dlURL := fmt.Sprintf("%s/jmap/download/%s/%s/image%%2Fjpeg/photo.jpg",
		f.baseURL, accountID, encodedBlobID)

	req, err := http.NewRequest(http.MethodGet, dlURL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+f.apiKey)

	dlResp, err := f.client.Do(req)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	defer dlResp.Body.Close()
	dlBody, err := io.ReadAll(dlResp.Body)
	if err != nil {
		t.Fatalf("read download body: %v", err)
	}
	if dlResp.StatusCode != http.StatusOK {
		t.Fatalf("download status = %d, body = %s", dlResp.StatusCode, dlBody)
	}
	if !bytes.Equal(dlBody, imgData) {
		t.Fatalf("downloaded bytes mismatch:\n  got  %v\n  want %v", dlBody, imgData)
	}
}

// TestEmailSet_Create_ForwardAttachment_SyntheticBlobID_RoundTrip is the
// regression test for re #273: forwarding a message copies the parent's
// attachment part into the new compose draft by referencing the parent's
// EmailBodyPart.blobId directly -- and, per TestEmail_Attachment_
// BlobDownload_RoundTrip above, that blobId is always the synthesized
// "<msgHash>/p<N>" per-part form, never a canonical upload-assigned blob
// hash. Email/set create's body assembly must resolve that same form
// (the way the download endpoint already does) rather than passing it
// straight to the blob store and silently dropping the part when the
// lookup fails.
func TestEmailSet_Create_ForwardAttachment_SyntheticBlobID_RoundTrip(t *testing.T) {
	f := setupFixture(t)

	attData := []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nEND:VCALENDAR\r\n")
	attB64 := base64.StdEncoding.EncodeToString(attData)

	// Step 1: a message with a regular (non-inline) attachment arrives, the
	// same shape a delivered "Einladung" invite has in the reported case.
	msgBody := strings.Join([]string{
		"From: sender@example.test",
		"To: rcpt@example.test",
		"Subject: Einladung: Follow up",
		"MIME-Version: 1.0",
		"Content-Type: multipart/mixed; boundary=\"testboundary\"",
		"",
		"--testboundary",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"See the attached calendar invite.",
		"--testboundary",
		"Content-Type: text/calendar",
		"Content-Disposition: attachment; filename=\"invite.ics\"",
		"Content-Transfer-Encoding: base64",
		"",
		attB64,
		"--testboundary--",
	}, "\r\n")
	parent := f.insertMessage(t, msgBody, "Einladung: Follow up",
		"sender@example.test", "rcpt@example.test", nil, "")

	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{fmt.Sprintf("%d", parent.ID)},
		"properties": []string{"attachments"},
	})
	var parentResp struct {
		List []struct {
			Attachments []struct {
				BlobID string `json:"blobId"`
				Type   string `json:"type"`
				Name   string `json:"name"`
				Size   int64  `json:"size"`
			} `json:"attachments"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &parentResp); err != nil {
		t.Fatalf("unmarshal parent Email/get: %v: %s", err, raw)
	}
	if len(parentResp.List) != 1 || len(parentResp.List[0].Attachments) != 1 {
		t.Fatalf("expected 1 message with 1 attachment: %s", raw)
	}
	parentAtt := parentResp.List[0].Attachments[0]
	if !strings.Contains(parentAtt.BlobID, "/p") {
		t.Fatalf("parent attachment blobId %q is not a synthesized part id", parentAtt.BlobID)
	}

	// Step 2: forward -- create a new draft whose bodyStructure/attachments
	// reference the parent's synthetic blobId directly (compose.svelte.ts's
	// forwardAttachmentsFromParent), exactly as the Suite does. No upload,
	// no Blob/copy.
	created, notCreated := setCreateFromBodyValues(t, f, map[string]any{
		"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
		"keywords":   map[string]bool{"$draft": true, "$seen": true},
		"from":       []map[string]any{{"name": "Bob", "email": "bob@example.test"}},
		"to":         []map[string]any{{"name": "Carol", "email": "carol@example.test"}},
		"subject":    "Fwd: Einladung: Follow up",
		"bodyValues": map[string]any{
			"1": map[string]any{"value": "fwd", "isTruncated": false, "isEncodingProblem": false},
			"2": map[string]any{"value": "<p>fwd</p>", "isTruncated": false, "isEncodingProblem": false},
		},
		"textBody": []map[string]any{
			{"partId": "1", "type": "text/plain", "charset": "utf-8"},
		},
		"htmlBody": []map[string]any{
			{"partId": "2", "type": "text/html", "charset": "utf-8"},
		},
		"bodyStructure": map[string]any{
			"type": "multipart/mixed",
			"subParts": []map[string]any{
				{
					"type": "multipart/alternative",
					"subParts": []map[string]any{
						{"partId": "1", "type": "text/plain", "charset": "utf-8"},
						{"partId": "2", "type": "text/html", "charset": "utf-8"},
					},
				},
				{
					"blobId":      parentAtt.BlobID,
					"type":        parentAtt.Type,
					"disposition": "attachment",
					"name":        parentAtt.Name,
					"size":        parentAtt.Size,
				},
			},
		},
		"attachments": []map[string]any{
			{
				"blobId":      parentAtt.BlobID,
				"type":        parentAtt.Type,
				"disposition": "attachment",
				"name":        parentAtt.Name,
				"size":        parentAtt.Size,
			},
		},
		"hasAttachment": true,
	})
	if len(notCreated) != 0 {
		t.Fatalf("notCreated = %v", notCreated)
	}
	if len(created) != 1 {
		t.Fatalf("created = %v", created)
	}
	fwdID, _ := created["draft"]["id"].(string)
	if fwdID == "" {
		t.Fatalf("no id in created: %v", created)
	}

	// Step 3: the forwarded draft must actually carry the attachment --
	// hasAttachment recomputed server-side from the assembled MIME, not
	// just echoed back from the create request.
	_, raw = f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{fwdID},
		"properties": []string{"attachments", "hasAttachment", "blobId"},
	})
	var fwdResp struct {
		List []struct {
			BlobID        string `json:"blobId"`
			HasAttachment bool   `json:"hasAttachment"`
			Attachments   []struct {
				BlobID string `json:"blobId"`
				Type   string `json:"type"`
				Name   string `json:"name"`
				Size   int64  `json:"size"`
			} `json:"attachments"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &fwdResp); err != nil {
		t.Fatalf("unmarshal forward Email/get: %v: %s", err, raw)
	}
	if len(fwdResp.List) != 1 {
		t.Fatalf("got %d messages, want 1: %s", len(fwdResp.List), raw)
	}
	fwd := fwdResp.List[0]
	if !fwd.HasAttachment {
		t.Fatalf("forward hasAttachment=false, want true -- the synthetic-blobId attachment was silently dropped (raw=%s)", raw)
	}
	if len(fwd.Attachments) != 1 {
		t.Fatalf("forward attachments = %v, want 1 entry", fwd.Attachments)
	}
	fwdAtt := fwd.Attachments[0]
	if fwdAtt.Name != "invite.ics" {
		t.Errorf("forward attachment name = %q, want invite.ics", fwdAtt.Name)
	}
	if fwdAtt.Size != int64(len(attData)) {
		t.Errorf("forward attachment size = %d, want %d", fwdAtt.Size, len(attData))
	}

	// Step 4: download the forwarded attachment and check the bytes
	// actually made it into the new message -- not just the metadata.
	encodedBlobID := strings.ReplaceAll(fwdAtt.BlobID, "/", "%2F")
	accountID := protojmap.AccountIDForPrincipal(f.pid)
	dlURL := fmt.Sprintf("%s/jmap/download/%s/%s/text%%2Fcalendar/invite.ics",
		f.baseURL, accountID, encodedBlobID)
	req, err := http.NewRequest(http.MethodGet, dlURL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+f.apiKey)
	dlResp, err := f.client.Do(req)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	defer dlResp.Body.Close()
	dlBody, err := io.ReadAll(dlResp.Body)
	if err != nil {
		t.Fatalf("read download body: %v", err)
	}
	if dlResp.StatusCode != http.StatusOK {
		t.Fatalf("download status = %d, body = %s", dlResp.StatusCode, dlBody)
	}
	if !bytes.Equal(dlBody, attData) {
		t.Fatalf("downloaded forwarded attachment bytes mismatch:\n  got  %v\n  want %v", dlBody, attData)
	}
}

// TestEmailSet_Create_AttachmentNameWithSpaces_RawHeaderBytesAndForward is
// the regression test for issue #512: an outgoing attachment named with
// spaces must be written with a properly quoted Content-Type "name" /
// Content-Disposition "filename" parameter, must round-trip through
// Email/get with the real name and type (not "(unnamed)" /
// application/octet-stream), and must carry that real name through a
// subsequent forward instead of the "attachment" default.
func TestEmailSet_Create_AttachmentNameWithSpaces_RawHeaderBytesAndForward(t *testing.T) {
	testEmailSet_Create_AttachmentNameWithSpaces_RawHeaderBytesAndForward(t, setupFixture(t))
}

// TestEmailSet_Create_AttachmentNameWithSpaces_RawHeaderBytesAndForward_Postgres
// is the Postgres leg: bodybuild.go's mediaParam runs the same
// backend-agnostic Go code layered over store.Blobs/store.Metadata on
// both backends, but the regression was only ever observed through a
// full Email/set -> stored-blob -> Email/get round trip, so both
// backends get direct coverage. Skips when HEROLD_PG_DSN is not set.
func TestEmailSet_Create_AttachmentNameWithSpaces_RawHeaderBytesAndForward_Postgres(t *testing.T) {
	testEmailSet_Create_AttachmentNameWithSpaces_RawHeaderBytesAndForward(t, setupFixturePostgres(t))
}

func testEmailSet_Create_AttachmentNameWithSpaces_RawHeaderBytesAndForward(t *testing.T, f *fixture) {
	const attName = "Offer_ Draft with spaces.pdf"
	pdfData := []byte("%PDF-1.4 fake pdf body for issue #512\n")
	blobID := f.uploadBlob(t, pdfData, "application/pdf")

	created, notCreated := setCreateFromBodyValues(t, f, map[string]any{
		"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
		"keywords":   map[string]bool{"$draft": true, "$seen": true},
		"from":       []map[string]any{{"name": "Alice", "email": "alice@example.test"}},
		"to":         []map[string]any{{"name": "Bob", "email": "bob@example.test"}},
		"subject":    "attachment name with spaces",
		"bodyValues": map[string]any{
			"1": map[string]any{"value": "see attached", "isTruncated": false, "isEncodingProblem": false},
		},
		"textBody": []map[string]any{
			{"partId": "1", "type": "text/plain", "charset": "utf-8"},
		},
		"bodyStructure": map[string]any{
			"type": "multipart/mixed",
			"subParts": []map[string]any{
				{"partId": "1", "type": "text/plain", "charset": "utf-8"},
				{
					"blobId":      blobID,
					"type":        "application/pdf",
					"disposition": "attachment",
					"name":        attName,
				},
			},
		},
		"attachments": []map[string]any{
			{
				"blobId":      blobID,
				"type":        "application/pdf",
				"disposition": "attachment",
				"name":        attName,
			},
		},
		"hasAttachment": true,
	})
	if len(notCreated) != 0 {
		t.Fatalf("notCreated = %v", notCreated)
	}
	if len(created) != 1 {
		t.Fatalf("created = %v", created)
	}
	emailID, _ := created["draft"]["id"].(string)
	if emailID == "" {
		t.Fatalf("no id in created: %v", created)
	}

	// Step 1: the raw stored message bytes must carry a quoted parameter,
	// never the pre-fix unquoted "filename=Offer_ Draft with spaces.pdf"
	// that RFC 2045 section 5.1 forbids and that a compliant parser (and
	// Herold's own mailparse) truncates at the first space.
	midU, err := strconv.ParseUint(emailID, 10, 64)
	if err != nil {
		t.Fatalf("parse email id %q: %v", emailID, err)
	}
	stored, err := f.srv.Store.Meta().GetMessage(context.Background(), store.MessageID(midU))
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	rc, err := f.srv.Store.Blobs().Get(context.Background(), stored.Blob.Hash)
	if err != nil {
		t.Fatalf("Blobs().Get: %v", err)
	}
	rawBytes, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatalf("read raw message blob: %v", err)
	}
	raw := string(rawBytes)
	wantFilenameParam := `filename="Offer_ Draft with spaces.pdf"`
	if !strings.Contains(raw, wantFilenameParam) {
		t.Errorf("raw message does not contain quoted filename param %q (raw=\n%s)", wantFilenameParam, raw)
	}
	wantNameParam := `name="Offer_ Draft with spaces.pdf"`
	if !strings.Contains(raw, wantNameParam) {
		t.Errorf("raw message does not contain quoted name param %q (raw=\n%s)", wantNameParam, raw)
	}
	unquoted := "filename=Offer_ Draft with spaces.pdf"
	if strings.Contains(raw, unquoted) {
		t.Errorf("raw message still contains the unquoted pre-fix header %q (raw=\n%s)", unquoted, raw)
	}

	// Step 2: Email/get must recover the real name and type -- the Suite's
	// thread view binds exactly these two properties for the attachment
	// card (re #512's "(unnamed)" / application/octet-stream symptom).
	_, rawGet := f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{emailID},
		"properties": []string{"attachments", "hasAttachment"},
	})
	var getResp struct {
		List []struct {
			HasAttachment bool `json:"hasAttachment"`
			Attachments   []struct {
				BlobID string `json:"blobId"`
				Type   string `json:"type"`
				Name   string `json:"name"`
			} `json:"attachments"`
		} `json:"list"`
	}
	if err := json.Unmarshal(rawGet, &getResp); err != nil {
		t.Fatalf("unmarshal Email/get: %v: %s", err, rawGet)
	}
	if len(getResp.List) != 1 || len(getResp.List[0].Attachments) != 1 {
		t.Fatalf("expected 1 message with 1 attachment: %s", rawGet)
	}
	got := getResp.List[0].Attachments[0]
	if got.Name != attName {
		t.Errorf("Email/get attachment name = %q, want %q", got.Name, attName)
	}
	if got.Type != "application/pdf" {
		t.Errorf("Email/get attachment type = %q, want application/pdf", got.Type)
	}

	// Step 3: forward -- mirrors compose.svelte.ts's forwardAttachmentsFromParent,
	// which maps the parent's attachments straight through (p.name ?? 'attachment').
	// With the real name now recovered in step 2, the forward must carry it,
	// not fall back to the literal "attachment" the ticket reported.
	fwdCreated, fwdNotCreated := setCreateFromBodyValues(t, f, map[string]any{
		"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
		"keywords":   map[string]bool{"$draft": true, "$seen": true},
		"from":       []map[string]any{{"name": "Bob", "email": "bob@example.test"}},
		"to":         []map[string]any{{"name": "Carol", "email": "carol@example.test"}},
		"subject":    "Fwd: attachment name with spaces",
		"bodyValues": map[string]any{
			"1": map[string]any{"value": "fwd", "isTruncated": false, "isEncodingProblem": false},
		},
		"textBody": []map[string]any{
			{"partId": "1", "type": "text/plain", "charset": "utf-8"},
		},
		"bodyStructure": map[string]any{
			"type": "multipart/mixed",
			"subParts": []map[string]any{
				{"partId": "1", "type": "text/plain", "charset": "utf-8"},
				{
					"blobId":      got.BlobID,
					"type":        got.Type,
					"disposition": "attachment",
					"name":        got.Name,
				},
			},
		},
		"attachments": []map[string]any{
			{
				"blobId":      got.BlobID,
				"type":        got.Type,
				"disposition": "attachment",
				"name":        got.Name,
			},
		},
		"hasAttachment": true,
	})
	if len(fwdNotCreated) != 0 {
		t.Fatalf("forward notCreated = %v", fwdNotCreated)
	}
	if len(fwdCreated) != 1 {
		t.Fatalf("forward created = %v", fwdCreated)
	}
	fwdID, _ := fwdCreated["draft"]["id"].(string)
	if fwdID == "" {
		t.Fatalf("no id in forward created: %v", fwdCreated)
	}

	_, rawFwdGet := f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{fwdID},
		"properties": []string{"attachments", "hasAttachment"},
	})
	var fwdGetResp struct {
		List []struct {
			HasAttachment bool `json:"hasAttachment"`
			Attachments   []struct {
				Type string `json:"type"`
				Name string `json:"name"`
			} `json:"attachments"`
		} `json:"list"`
	}
	if err := json.Unmarshal(rawFwdGet, &fwdGetResp); err != nil {
		t.Fatalf("unmarshal forward Email/get: %v: %s", err, rawFwdGet)
	}
	if len(fwdGetResp.List) != 1 || len(fwdGetResp.List[0].Attachments) != 1 {
		t.Fatalf("expected 1 forwarded message with 1 attachment: %s", rawFwdGet)
	}
	fwdAtt := fwdGetResp.List[0].Attachments[0]
	if fwdAtt.Name != attName {
		t.Errorf("forward attachment name = %q, want %q (not the \"attachment\" default)", fwdAtt.Name, attName)
	}
	if fwdAtt.Type != "application/pdf" {
		t.Errorf("forward attachment type = %q, want application/pdf", fwdAtt.Type)
	}
}

// uploadBlob uploads raw bytes to the JMAP upload endpoint and returns the
// server-assigned blobId.
func (f *fixture) uploadBlob(t *testing.T, data []byte, contentType string) string {
	t.Helper()
	accountID := protojmap.AccountIDForPrincipal(f.pid)
	req, err := http.NewRequest(http.MethodPost,
		f.baseURL+"/jmap/upload/"+accountID,
		bytes.NewReader(data))
	if err != nil {
		t.Fatalf("uploadBlob: new request: %v", err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+f.apiKey)
	resp, err := f.client.Do(req)
	if err != nil {
		t.Fatalf("uploadBlob: do: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("uploadBlob: status %d: %s", resp.StatusCode, body)
	}
	var out struct {
		BlobID string `json:"blobId"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("uploadBlob: decode: %v", err)
	}
	if out.BlobID == "" {
		t.Fatalf("uploadBlob: blobId empty")
	}
	return out.BlobID
}

// TestEmailSet_Create_InlineImage_RoundTrip verifies that an Email/set create
// with a multipart/related bodyStructure (containing a multipart/alternative
// body and an inline image with a cid) produces an RFC 5322 message where:
//   - the top-level Content-Type is multipart/related
//   - the inline image part carries a Content-ID matching the sent cid
//   - Email/get returns the image in attachments with disposition="inline"
//     and the matching cid
//
// This is the regression test for defects (4), (5), and (6) from issue #1:
// the missing Cid field, the missing Content-ID header, and the wrong
// multipart type (mixed vs related).
func TestEmailSet_Create_InlineImage_RoundTrip(t *testing.T) {
	f := setupFixture(t)

	// Upload a minimal image blob.
	imgData := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
	blobID := f.uploadBlob(t, imgData, "image/jpeg")

	const cid = "inl-1-abc123@herold.local"
	htmlBody := `<p>Hello</p><img src="cid:` + cid + `"/>`
	textBody := "Hello"

	// Create the email with a multipart/related bodyStructure — the same shape
	// the compose sends for an email with an inline image (issue #1 defect 4-6).
	created, notCreated := setCreateFromBodyValues(t, f, map[string]any{
		"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
		"keywords":   map[string]bool{"$draft": true, "$seen": true},
		"from":       []map[string]any{{"name": "Alice", "email": "alice@example.test"}},
		"to":         []map[string]any{{"name": "Bob", "email": "bob@example.test"}},
		"subject":    "inline image test",
		"bodyValues": map[string]any{
			"1": map[string]any{"value": textBody, "isTruncated": false, "isEncodingProblem": false},
			"2": map[string]any{"value": htmlBody, "isTruncated": false, "isEncodingProblem": false},
		},
		// Direct textBody / htmlBody arrays (the compose sends both).
		"textBody": []map[string]any{
			{"partId": "1", "type": "text/plain", "charset": "utf-8"},
		},
		"htmlBody": []map[string]any{
			{"partId": "2", "type": "text/html", "charset": "utf-8"},
		},
		// bodyStructure: multipart/related wrapping the alternative + inline image.
		"bodyStructure": map[string]any{
			"type": "multipart/related",
			"subParts": []map[string]any{
				{
					"type": "multipart/alternative",
					"subParts": []map[string]any{
						{"partId": "1", "type": "text/plain", "charset": "utf-8"},
						{"partId": "2", "type": "text/html", "charset": "utf-8"},
					},
				},
				{
					"type":        "image/jpeg",
					"blobId":      blobID,
					"name":        "photo.jpg",
					"disposition": "inline",
					"cid":         cid,
				},
			},
		},
		"attachments": []map[string]any{
			{
				"blobId":      blobID,
				"type":        "image/jpeg",
				"name":        "photo.jpg",
				"disposition": "inline",
				"cid":         cid,
			},
		},
		"hasAttachment": true,
	})

	if len(notCreated) != 0 {
		t.Fatalf("notCreated = %v", notCreated)
	}
	if len(created) != 1 {
		t.Fatalf("created = %v", created)
	}
	emailID, _ := created["draft"]["id"].(string)
	if emailID == "" {
		t.Fatalf("no id in created: %v", created)
	}

	// Email/get: the inline image must appear in attachments with
	// disposition=inline and cid matching the sent value.
	_, raw := f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{emailID},
		"properties": []string{"attachments", "hasAttachment", "blobId"},
	})
	var getResp struct {
		List []struct {
			BlobID      string `json:"blobId"`
			HasAtt      bool   `json:"hasAttachment"`
			Attachments []struct {
				Type        string  `json:"type"`
				Disposition *string `json:"disposition"`
				Cid         *string `json:"cid"`
				BlobID      string  `json:"blobId"`
			} `json:"attachments"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &getResp); err != nil {
		t.Fatalf("unmarshal Email/get: %v: %s", err, raw)
	}
	if len(getResp.List) != 1 {
		t.Fatalf("got %d messages, want 1: %s", len(getResp.List), raw)
	}
	em := getResp.List[0]

	// hasAttachment must be false: the only attachment is an inline+CID image,
	// which is body-embedded and not a downloadable file (RFC 8621 fix).
	if em.HasAtt {
		t.Errorf("hasAttachment=true for inline-only message, want false (raw=%s)", raw)
	}
	// The inline image still appears in the attachments list per RFC 8621 §4.1.4.
	if len(em.Attachments) == 0 {
		t.Fatalf("attachments empty after create with inline image (raw=%s)", raw)
	}

	// Find the inline image part.
	var found bool
	for _, att := range em.Attachments {
		if att.Type != "image/jpeg" {
			continue
		}
		found = true
		if att.Disposition == nil || *att.Disposition != "inline" {
			d := "<nil>"
			if att.Disposition != nil {
				d = *att.Disposition
			}
			t.Errorf("inline image disposition = %q, want inline", d)
		}
		if att.Cid == nil || *att.Cid != cid {
			c := "<nil>"
			if att.Cid != nil {
				c = *att.Cid
			}
			t.Errorf("inline image cid = %q, want %q", c, cid)
		}
		if att.BlobID == "" {
			t.Error("inline image blobId is empty")
		}
	}
	if !found {
		t.Errorf("no image/jpeg attachment found in Email/get response; attachments=%v", em.Attachments)
	}

	// Fetch the raw RFC 5322 message and verify the MIME structure:
	//   - top-level Content-Type must be multipart/related (or multipart/mixed
	//     containing a multipart/related)
	//   - the image part must carry a Content-ID header.
	msgBlobID := em.BlobID
	if msgBlobID == "" {
		t.Fatalf("message blobId empty")
	}
	dlURL := fmt.Sprintf("%s/jmap/download/%s/%s/message%%2Frfc822/msg.eml",
		f.baseURL, protojmap.AccountIDForPrincipal(f.pid),
		strings.ReplaceAll(msgBlobID, "/", "%2F"))
	req, err := http.NewRequest(http.MethodGet, dlURL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+f.apiKey)
	dlResp, err := f.client.Do(req)
	if err != nil {
		t.Fatalf("download message: %v", err)
	}
	defer dlResp.Body.Close()
	rawMsg, err := io.ReadAll(dlResp.Body)
	if err != nil {
		t.Fatalf("read msg: %v", err)
	}
	if dlResp.StatusCode != http.StatusOK {
		t.Fatalf("download status = %d: %s", dlResp.StatusCode, rawMsg)
	}

	msgStr := string(rawMsg)
	// The assembled message must be multipart/related at the top level (when
	// inline-only) or contain a multipart/related sub-part (when mixed).
	if !strings.Contains(strings.ToLower(msgStr), "multipart/related") {
		t.Errorf("assembled message does not contain multipart/related; first 1024 bytes:\n%s", msgStr[:min(1024, len(msgStr))])
	}
	// The image part must carry a Content-ID header (Go's MIME library
	// canonicalises the header name as "Content-Id" per RFC 2045 §5 casing
	// rules; accept either form).
	msgLower := strings.ToLower(msgStr)
	if !strings.Contains(msgLower, "content-id:") {
		t.Errorf("assembled message has no Content-Id/Content-ID header; first 1024 bytes:\n%s", msgStr[:min(1024, len(msgStr))])
	}
	if !strings.Contains(msgStr, cid) {
		t.Errorf("assembled message Content-Id does not contain %q; first 1024 bytes:\n%s", cid, msgStr[:min(1024, len(msgStr))])
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// TestEmailSet_Update_RebuildsBody verifies that an Email/set update on a
// $draft message that supplies new bodyValues / bodyStructure rebuilds the
// underlying message blob. Without this rebuild the suite's autosave path
// silently drops every body change made after the first autosave: the
// initial create snapshots the body, subsequent updates only patch keywords
// / mailboxIds, and Send (which is itself an update flipping $draft to
// false) submits the stale body.
//
// Concrete user-visible effect (issue: "two images, only one arrived"):
//
//  1. user opens compose, types text, autosave creates draft (body=text).
//  2. user inserts inline image #1, autosave updates draft.
//  3. user inserts inline image #2, autosave updates draft.
//  4. user clicks Send.
//
// Without body rebuild, the SMTP-submitted body is the step-1 snapshot
// (text only) — both images are missing. The user reports "I sent two
// images" because they observed both inserted in compose; the recipient
// gets neither (or one, when the image was inserted before the first
// autosave fired).
//
// This test fails on the original code and passes after Email/set update
// rebuilds the body when bodyValues / bodyStructure / textBody / htmlBody
// are present in the patch.
func TestEmailSet_Update_RebuildsBody(t *testing.T) {
	f := setupFixture(t)

	// Step 1: create a draft with text-only body.
	created, notCreated := setCreateFromBodyValues(t, f, map[string]any{
		"mailboxIds": map[string]bool{fmt.Sprintf("%d", f.inbox.ID): true},
		"keywords":   map[string]bool{"$draft": true, "$seen": true},
		"from":       []map[string]any{{"name": "Alice", "email": "alice@example.test"}},
		"to":         []map[string]any{{"name": "Bob", "email": "bob@example.test"}},
		"subject":    "before image",
		"bodyValues": map[string]any{
			"1": map[string]any{"value": "Hello Bob, plain text only.", "isTruncated": false, "isEncodingProblem": false},
		},
		"textBody": []map[string]any{
			{"partId": "1", "type": "text/plain", "charset": "utf-8"},
		},
		"hasAttachment": false,
	})
	if len(notCreated) != 0 {
		t.Fatalf("notCreated = %v", notCreated)
	}
	emailID, _ := created["draft"]["id"].(string)
	if emailID == "" {
		t.Fatalf("no id in created: %v", created)
	}

	// Step 2: upload an inline image and update the draft with bodyStructure
	// referencing it. This is the autosave path the suite takes after the
	// user inserts an inline image.
	imgData := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
	blobID := f.uploadBlob(t, imgData, "image/jpeg")
	const cid = "inl-after-update@herold.local"
	htmlBody := `<p><img src="cid:` + cid + `"/></p>`
	textBody := "Plain after image"

	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			emailID: map[string]any{
				"subject": "after image",
				"bodyValues": map[string]any{
					"1": map[string]any{"value": textBody, "isTruncated": false, "isEncodingProblem": false},
					"2": map[string]any{"value": htmlBody, "isTruncated": false, "isEncodingProblem": false},
				},
				"textBody": []map[string]any{
					{"partId": "1", "type": "text/plain", "charset": "utf-8"},
				},
				"htmlBody": []map[string]any{
					{"partId": "2", "type": "text/html", "charset": "utf-8"},
				},
				"bodyStructure": map[string]any{
					"type": "multipart/related",
					"subParts": []map[string]any{
						{
							"type": "multipart/alternative",
							"subParts": []map[string]any{
								{"partId": "1", "type": "text/plain", "charset": "utf-8"},
								{"partId": "2", "type": "text/html", "charset": "utf-8"},
							},
						},
						{
							"type":        "image/jpeg",
							"blobId":      blobID,
							"name":        "after.jpg",
							"disposition": "inline",
							"cid":         cid,
						},
					},
				},
				"hasAttachment": true,
			},
		},
	})
	var setResp struct {
		Updated    map[string]any            `json:"updated"`
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &setResp); err != nil {
		t.Fatalf("unmarshal Email/set response: %v: %s", err, raw)
	}
	if len(setResp.NotUpdated) != 0 {
		t.Fatalf("notUpdated = %v", setResp.NotUpdated)
	}
	if _, ok := setResp.Updated[emailID]; !ok {
		t.Fatalf("expected updated[%s]; got %v", emailID, setResp.Updated)
	}

	// Step 3: Email/get must report the inline image in attachments
	// with disposition=inline and cid matching the cid we sent. Without
	// the body rebuild this fails because the underlying blob is still
	// the step-1 text-only message.
	_, raw = f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{emailID},
		"properties": []string{"attachments", "hasAttachment", "subject"},
	})
	var getResp struct {
		List []struct {
			Subject     string `json:"subject"`
			HasAtt      bool   `json:"hasAttachment"`
			Attachments []struct {
				Type        string  `json:"type"`
				Disposition *string `json:"disposition"`
				Cid         *string `json:"cid"`
			} `json:"attachments"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &getResp); err != nil {
		t.Fatalf("unmarshal Email/get: %v: %s", err, raw)
	}
	if len(getResp.List) != 1 {
		t.Fatalf("got %d messages, want 1: %s", len(getResp.List), raw)
	}
	em := getResp.List[0]
	if em.Subject != "after image" {
		t.Errorf("subject = %q, want %q", em.Subject, "after image")
	}
	// hasAttachment must be false: the only attachment is an inline+CID image.
	if em.HasAtt {
		t.Errorf("hasAttachment=true for inline-only message, want false (raw=%s)", raw)
	}
	var found bool
	for _, att := range em.Attachments {
		if att.Type != "image/jpeg" {
			continue
		}
		if att.Cid == nil || *att.Cid != cid {
			t.Errorf("attachment cid = %v, want %q", att.Cid, cid)
			continue
		}
		if att.Disposition == nil || *att.Disposition != "inline" {
			t.Errorf("attachment disposition = %v, want \"inline\"", att.Disposition)
			continue
		}
		found = true
	}
	if !found {
		t.Errorf("no inline image found in attachments after update; raw=%s", raw)
	}
}

// TestEmailSet_Update_MailboxIds_PreservesSeen is the regression test for
// the move-loses-$seen bug: a message marked $seen in mailbox A whose
// mailboxIds is then replaced with {B: true} via Email/set must retain
// $seen on its B membership. The store has MoveMessage which preserves
// per-membership flags/keywords; the JMAP layer must use it (rather than
// AddMessageToMailbox + RemoveMessageFromMailbox, which inserts the new
// membership with flags=0 and an empty keywords_csv).
func TestEmailSet_Update_MailboxIds_PreservesSeen(t *testing.T) {
	f := setupFixture(t)
	ctx := context.Background()

	archive, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Archive",
		Attributes:  store.MailboxAttrArchive,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Archive: %v", err)
	}

	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: keep-seen\r\n\r\nbody"
	m := f.insertMessage(t, body, "keep-seen", "a@example.test", "b@example.test", nil, "")

	emailID := fmt.Sprintf("%d", m.ID)
	archiveKey := fmt.Sprintf("%d", archive.ID)

	// Step 1: mark $seen in inbox.
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			emailID: map[string]any{"keywords/$seen": true},
		},
	})
	var seenResp struct {
		Updated    map[string]any `json:"updated"`
		NotUpdated map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &seenResp); err != nil {
		t.Fatalf("unmarshal seen-update: %v: %s", err, raw)
	}
	if _, ok := seenResp.Updated[emailID]; !ok {
		t.Fatalf("seen-update not applied: notUpdated=%v", seenResp.NotUpdated)
	}

	// Sanity: the inbox membership now carries the Seen flag.
	got, err := f.srv.Store.Meta().GetMessage(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMessage after seen-set: %v", err)
	}
	var inboxFlags store.MessageFlags
	for _, mm := range got.Mailboxes {
		if mm.MailboxID == f.inbox.ID {
			inboxFlags = mm.Flags
		}
	}
	if inboxFlags&store.MessageFlagSeen == 0 {
		t.Fatalf("precondition: inbox flags=%v, want $seen set", inboxFlags)
	}

	// Step 2: move to Archive by replacing mailboxIds with {archive: true}.
	_, raw = f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			emailID: map[string]any{
				"mailboxIds": map[string]bool{archiveKey: true},
			},
		},
	})
	var moveResp struct {
		Updated    map[string]any `json:"updated"`
		NotUpdated map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &moveResp); err != nil {
		t.Fatalf("unmarshal move: %v: %s", err, raw)
	}
	if _, ok := moveResp.Updated[emailID]; !ok {
		t.Fatalf("move not applied: notUpdated=%v", moveResp.NotUpdated)
	}

	// Step 3: read the message back; the archive membership must carry $seen.
	got, err = f.srv.Store.Meta().GetMessage(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMessage after move: %v", err)
	}
	if len(got.Mailboxes) != 1 {
		t.Fatalf("expected 1 mailbox membership after move, got %d: %+v", len(got.Mailboxes), got.Mailboxes)
	}
	mm := got.Mailboxes[0]
	if mm.MailboxID != archive.ID {
		t.Fatalf("post-move membership in mailbox %d, want archive %d", mm.MailboxID, archive.ID)
	}
	if mm.Flags&store.MessageFlagSeen == 0 {
		t.Fatalf("$seen lost after move: flags=%v (expected MessageFlagSeen set); this is the move-loses-seen regression",
			mm.Flags)
	}

	// Step 4: same assertion via JMAP (Email/get) so the wire-shape is exercised.
	_, raw = f.invoke(t, "Email/get", map[string]any{
		"accountId":  protojmap.AccountIDForPrincipal(f.pid),
		"ids":        []string{emailID},
		"properties": []string{"keywords", "mailboxIds"},
	})
	var getResp struct {
		List []struct {
			MailboxIDs map[string]bool `json:"mailboxIds"`
			Keywords   map[string]bool `json:"keywords"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &getResp); err != nil {
		t.Fatalf("unmarshal Email/get: %v: %s", err, raw)
	}
	if len(getResp.List) != 1 {
		t.Fatalf("Email/get list len=%d, want 1: %s", len(getResp.List), raw)
	}
	if !getResp.List[0].MailboxIDs[archiveKey] {
		t.Errorf("Email/get mailboxIds = %v, want archive %s present", getResp.List[0].MailboxIDs, archiveKey)
	}
	if !getResp.List[0].Keywords["$seen"] {
		t.Errorf("Email/get keywords = %v, want $seen=true after move (regression)", getResp.List[0].Keywords)
	}
}

// TestEmailSet_Update_MailboxMoveAndKeyword_InOnePatch is the issue
// #17 spam-report regression. The Suite's reportSpam() sends a single
// Email/set update with BOTH a full mailboxIds replacement AND a
// keywords/$junk add. Before the refresh-after-applyMailboxDiff fix,
// updateEmail processed the mailbox patch first (moving the message
// from inbox to junk), then called UpdateMessageFlags against the
// stale m.MailboxID (still pointing at inbox), and the now-deleted
// inbox membership row produced ErrNotFound -> setError{notFound},
// which surfaced in the suite as a "notFound" toast.
func TestEmailSet_Update_MailboxMoveAndKeyword_InOnePatch(t *testing.T) {
	f := setupFixture(t)
	ctx := context.Background()

	junk, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Junk",
		Attributes:  store.MailboxAttrJunk,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Junk: %v", err)
	}

	body := "From: spam@example.test\r\nTo: b@example.test\r\nSubject: spam\r\n\r\nbody"
	m := f.insertMessage(t, body, "spam", "spam@example.test", "b@example.test", nil, "")

	emailID := fmt.Sprintf("%d", m.ID)
	junkKey := fmt.Sprintf("%d", junk.ID)

	// One patch combining the full mailbox replacement (inbox -> junk)
	// and a $junk keyword add. This is the exact shape reportSpam()
	// sends.
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			emailID: map[string]any{
				"mailboxIds":     map[string]bool{junkKey: true},
				"keywords/$junk": true,
			},
		},
	})
	var resp struct {
		Updated    map[string]any            `json:"updated"`
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, raw)
	}
	if failure := resp.NotUpdated[emailID]; failure != nil {
		t.Fatalf("update rejected: %v (this is the spam-melden notFound regression)", failure)
	}
	if _, ok := resp.Updated[emailID]; !ok {
		t.Fatalf("update not applied: %s", raw)
	}

	// Verify the post-move state: message lives in junk, with $junk
	// keyword on the new membership.
	got, err := f.srv.Store.Meta().GetMessage(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMessage after move+keyword: %v", err)
	}
	if len(got.Mailboxes) != 1 || got.Mailboxes[0].MailboxID != junk.ID {
		t.Fatalf("post-patch mailboxes = %+v, want exactly junk %d", got.Mailboxes, junk.ID)
	}
	mm := got.Mailboxes[0]
	hasJunk := false
	for _, kw := range mm.Keywords {
		if kw == "$junk" {
			hasJunk = true
			break
		}
	}
	if !hasJunk {
		t.Errorf("$junk keyword missing from junk membership: keywords=%v", mm.Keywords)
	}
}

// TestEmailSet_Update_MailboxIds_PreservesCustomKeywords is the same
// regression check for non-system custom keywords (RFC 5788). A custom
// keyword set on the source membership must survive a move.
func TestEmailSet_Update_MailboxIds_PreservesCustomKeywords(t *testing.T) {
	f := setupFixture(t)
	ctx := context.Background()

	archive, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid,
		Name:        "Archive2",
		Attributes:  store.MailboxAttrArchive,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Archive2: %v", err)
	}

	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: kw-keep\r\n\r\nbody"
	m := f.insertMessage(t, body, "kw-keep", "a@example.test", "b@example.test", []string{"projectx"}, "")

	emailID := fmt.Sprintf("%d", m.ID)
	archiveKey := fmt.Sprintf("%d", archive.ID)

	// Move.
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			emailID: map[string]any{
				"mailboxIds": map[string]bool{archiveKey: true},
			},
		},
	})
	var moveResp struct {
		Updated    map[string]any `json:"updated"`
		NotUpdated map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &moveResp); err != nil {
		t.Fatalf("unmarshal move: %v: %s", err, raw)
	}
	if _, ok := moveResp.Updated[emailID]; !ok {
		t.Fatalf("move not applied: notUpdated=%v", moveResp.NotUpdated)
	}

	got, err := f.srv.Store.Meta().GetMessage(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMessage after move: %v", err)
	}
	if len(got.Mailboxes) != 1 || got.Mailboxes[0].MailboxID != archive.ID {
		t.Fatalf("post-move memberships=%+v, want exactly archive %d", got.Mailboxes, archive.ID)
	}
	var foundKW bool
	for _, kw := range got.Mailboxes[0].Keywords {
		if kw == "projectx" {
			foundKW = true
			break
		}
	}
	if !foundKW {
		t.Fatalf("custom keyword 'projectx' lost after move: keywords=%v (regression)", got.Mailboxes[0].Keywords)
	}
}

// -- issue #494: Mailbox unreadThreads excludes a snoozed member -----

// mailboxUnreadThreads fetches the given mailbox via Mailbox/get and
// returns its unreadThreads field.
func mailboxUnreadThreads(t *testing.T, f *fixture, mailboxID store.MailboxID) int64 {
	t.Helper()
	_, raw := f.invoke(t, "Mailbox/get", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"ids":       []string{fmt.Sprintf("%d", mailboxID)},
	})
	var resp struct {
		List []struct {
			UnreadThreads int64 `json:"unreadThreads"`
		} `json:"list"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal Mailbox/get: %v: %s", err, raw)
	}
	if len(resp.List) != 1 {
		t.Fatalf("got %d mailboxes, want 1: %s", len(resp.List), raw)
	}
	return resp.List[0].UnreadThreads
}

// TestMailboxGet_UnreadThreads_ExcludesSnoozedUntilWake covers issue
// #494: the Inbox's unreadThreads (read by the Suite sidebar badge and
// document title) excludes an unread message while it is snoozed, and
// includes it again once the snooze is released -- so it agrees with
// the category-tab badges, which already exclude a "$snoozed" member
// from their underlying Email/query (#468).
func TestMailboxGet_UnreadThreads_ExcludesSnoozedUntilWake(t *testing.T) {
	f := setupFixture(t)
	ctx := context.Background()

	// One ordinary unread message establishes the baseline.
	f.insertMessage(t, "From: a@example.test\r\nTo: b@example.test\r\nSubject: ordinary\r\n\r\nhi",
		"ordinary", "a@example.test", "b@example.test", nil, "")
	if got := mailboxUnreadThreads(t, f, f.inbox.ID); got != 1 {
		t.Fatalf("unreadThreads before second message = %d, want 1", got)
	}

	// A second unread message: unreadThreads climbs to 2.
	m := f.insertMessage(t, "From: a@example.test\r\nTo: b@example.test\r\nSubject: to-snooze\r\n\r\nhi",
		"to-snooze", "a@example.test", "b@example.test", nil, "")
	if got := mailboxUnreadThreads(t, f, f.inbox.ID); got != 2 {
		t.Fatalf("unreadThreads before snooze = %d, want 2", got)
	}

	// Snooze the second message via Email/set: unreadThreads must drop
	// back to 1, excluding the snoozed-but-unread member.
	wakeAt := "2030-01-01T00:00:00Z"
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(f.pid),
		"update": map[string]any{
			fmt.Sprintf("%d", m.ID): map[string]any{
				"snoozedUntil": wakeAt,
			},
		},
	})
	var setResp struct {
		Updated    map[string]any            `json:"updated"`
		NotUpdated map[string]map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(raw, &setResp); err != nil {
		t.Fatalf("unmarshal Email/set: %v: %s", err, raw)
	}
	if len(setResp.NotUpdated) != 0 {
		t.Fatalf("notUpdated = %v", setResp.NotUpdated)
	}
	if got := mailboxUnreadThreads(t, f, f.inbox.ID); got != 1 {
		t.Fatalf("unreadThreads after snooze = %d, want 1 (snoozed member excluded)", got)
	}

	// Wake: mirror the snooze worker's ReleaseSnooze call directly.
	// unreadThreads must return to 2.
	if _, err := f.srv.Store.Meta().ReleaseSnooze(ctx, m.ID, f.inbox.ID); err != nil {
		t.Fatalf("ReleaseSnooze: %v", err)
	}
	if got := mailboxUnreadThreads(t, f, f.inbox.ID); got != 2 {
		t.Fatalf("unreadThreads after wake = %d, want 2 (member counted again)", got)
	}
}
