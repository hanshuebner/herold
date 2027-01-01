package admin

// Posts to a hosted list's posting address that travel through the
// outbound queue (re #609), driven through admin.StartServer: send API,
// JMAP, Sieve redirect and alias forwarding, the queue, the loopback
// deliverer and the list expander, on both backends.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/mailauth/keymgmt"
	"github.com/hanshuebner/herold/internal/maillist"
	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/queue"
	"github.com/hanshuebner/herold/internal/store"
)

const (
	listPostExternal = "member@example.net"
	listPostAPIKey   = protoadmin.APIKeyPrefix + "list_post_e2e_key_for_alice_000001"
)

type listPostHarness struct {
	*classifyMatrixHarness
	st   store.Store
	sink *scriptedSink
	bob  store.PrincipalID
}

// startListPostServer boots a server with a smart host, the local users
// alice (holding an API key) and bob, and a DKIM key for the domain.
func startListPostServer(t *testing.T, backend string) *listPostHarness {
	t.Helper()
	if testing.Short() {
		t.Skip("e2e wiring test")
	}
	var pgDSN string
	if backend == "postgres" {
		pgDSN = os.Getenv("HEROLD_PG_DSN")
		if pgDSN == "" {
			t.Skip("HEROLD_PG_DSN not set; skipping Postgres leg")
		}
	}
	t.Setenv("HEROLD_TEST_LIST_BOUNCE_KEY", strings.Repeat("ab", 32))
	sink := newScriptedSink(t, "", "")
	host, port, err := net.SplitHostPort(sink.ln.Addr().String())
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	extra := "[server.secrets]\ndata_key_ref = \"$HEROLD_TEST_LIST_BOUNCE_KEY\"\n" +
		"[server.smart_host]\nenabled = true\nhost = \"" + host + "\"\nport = " + port +
		"\ntls_mode = \"none\"\nauth_method = \"none\"\nfallback_policy = \"smart_host_only\"\ntls_verify_mode = \"insecure_skip_verify\"\n"
	h := &listPostHarness{classifyMatrixHarness: startClassifyMatrixServer(t, backend, pgDSN, extra, 0), sink: sink}

	ctx := context.Background()
	h.st = h.openVerifyStore(t)
	t.Cleanup(func() { _ = h.st.Close() })
	mgr := keymgmt.NewManager(h.st.Meta(), discardLogger(), clock.NewReal(), nil)
	if _, err := mgr.GenerateKey(ctx, h.domain, store.DKIMAlgorithmRSASHA256); err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	dir := directory.New(h.st.Meta(), discardLogger(), clock.NewReal(), nil)
	h.bob, err = dir.CreatePrincipal(ctx, "bob@"+h.domain, "correct-horse-staple-battery")
	if err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	if _, err := h.st.Meta().InsertAPIKey(ctx, store.APIKey{
		PrincipalID: h.pid, Hash: protoadmin.HashAPIKey(listPostAPIKey), Name: "e2e",
		CreatedAt: time.Now(), ScopeJSON: `["admin","mail.send","end-user"]`,
	}); err != nil {
		t.Fatalf("InsertAPIKey: %v", err)
	}
	return h
}

func (h *listPostHarness) addr(local string) string { return local + "@" + h.domain }

// addList creates a list owned by owner; members are local or external
// addresses.
func (h *listPostHarness) addList(t *testing.T, local string, owner store.PrincipalID, policy store.MailingListPostingPolicy, members ...string) store.MailingList {
	t.Helper()
	ctx := context.Background()
	group, err := h.st.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindGroup, CanonicalEmail: h.addr(local),
	})
	if err != nil {
		t.Fatalf("InsertPrincipal: %v", err)
	}
	ml, err := h.st.Meta().InsertMailingList(ctx, store.MailingList{
		PrincipalID: group.ID, PostingAddress: h.addr(local), OwnerID: owner, PostingPolicy: policy,
	})
	if err != nil {
		t.Fatalf("InsertMailingList: %v", err)
	}
	for _, m := range members {
		row := store.MailingListMember{
			ListID: ml.ID, State: store.MailingListMemberActive, DeliveryMode: store.MailingListDeliveryEach,
		}
		if m == h.addr("bob") {
			row.PrincipalID = &h.bob
		} else {
			member := m
			row.ExternalAddress = &member
		}
		if _, err := h.st.Meta().AddMailingListMember(ctx, row); err != nil {
			t.Fatalf("AddMailingListMember(%s): %v", m, err)
		}
	}
	return ml
}

func (h *listPostHarness) message(to, msgID string) string {
	return "From: " + h.addr("alice") + "\r\nTo: " + to + "\r\nSubject: post\r\n" +
		"Message-ID: <" + msgID + "@test.local>\r\n\r\nlist body\r\n"
}

// submit sends a message from alice to rcpt over the named route.
func (h *listPostHarness) submit(t *testing.T, route, rcpt string) {
	t.Helper()
	msg := h.message(rcpt, route)
	switch route {
	case "send_api":
		body, _ := json.Marshal(map[string]any{
			"destinations": []string{rcpt},
			"rawMessage":   base64.StdEncoding.EncodeToString([]byte(msg)),
		})
		req, err := http.NewRequest(http.MethodPost,
			"http://"+h.publicAddr+"/api/v1/mail/send-raw", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+listPostAPIKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("send-raw: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			raw, _ := io.ReadAll(resp.Body)
			t.Fatalf("send-raw: status=%d body=%s", resp.StatusCode, raw)
		}
	case "jmap":
		acct := jmapAccountID(t, h.publicAddr, listPostAPIKey)
		sent := jmapFindMailboxByRole(t, h.publicAddr, listPostAPIKey, acct, "sent")
		blob := jmapUploadBlob(t, h.publicAddr, listPostAPIKey, acct, []byte(msg))
		var imported struct {
			Created map[string]struct {
				ID string `json:"id"`
			} `json:"created"`
		}
		raw := jmapCall(t, h.publicAddr, listPostAPIKey, "Email/import", map[string]any{
			"accountId": acct,
			"emails": map[string]any{"m": map[string]any{
				"blobId": blob, "mailboxIds": map[string]bool{sent: true},
			}},
		})
		if err := json.Unmarshal(raw, &imported); err != nil || imported.Created["m"].ID == "" {
			t.Fatalf("Email/import: %v %s", err, raw)
		}
		submitViaJMAP(t, h.publicAddr, listPostAPIKey, acct, "default", imported.Created["m"].ID)
	default:
		t.Fatalf("route %q", route)
	}
}

// settle waits until the queue has no row left to attempt and stays so.
// A mail loop keeps producing rows and trips the row limit.
func (h *listPostHarness) settle(t *testing.T) []store.QueueItem {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	last, quiet := -1, 0
	for {
		rows, err := h.st.Meta().ListQueueItems(context.Background(), store.QueueFilter{})
		if err != nil {
			t.Fatalf("ListQueueItems: %v", err)
		}
		idle := len(rows) > 0
		for _, r := range rows {
			idle = idle && (r.State == store.QueueStateDone || r.State == store.QueueStateFailed)
		}
		if idle && len(rows) == last {
			quiet++
		} else {
			quiet = 0
		}
		last = len(rows)
		if quiet >= 10 {
			return rows
		}
		if len(rows) > 40 || time.Now().After(deadline) {
			t.Fatalf("queue did not settle: %d rows", len(rows))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// mail returns the raw messages in all mailboxes of pid, Sent excluded.
func (h *listPostHarness) mail(t *testing.T, pid store.PrincipalID) []string {
	t.Helper()
	ctx := context.Background()
	mbs, err := h.st.Meta().ListMailboxes(ctx, pid)
	if err != nil {
		t.Fatalf("ListMailboxes: %v", err)
	}
	var out []string
	for _, mb := range mbs {
		if mb.Attributes&store.MailboxAttrSent != 0 {
			continue
		}
		msgs, err := h.st.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 20, WithEnvelope: true})
		if err != nil {
			t.Fatalf("ListMessages: %v", err)
		}
		for _, m := range msgs {
			rc, err := h.st.Blobs().Get(ctx, m.Blob.Hash)
			if err != nil {
				t.Fatalf("Blobs.Get: %v", err)
			}
			raw, err := io.ReadAll(rc)
			_ = rc.Close()
			if err != nil {
				t.Fatalf("read blob: %v", err)
			}
			out = append(out, string(raw))
		}
	}
	return out
}

func (h *listPostHarness) sinkCopies(rcpt string) []sinkTxn {
	h.sink.mu.Lock()
	defer h.sink.mu.Unlock()
	var out []sinkTxn
	for _, x := range h.sink.txns {
		if x.to == rcpt {
			out = append(out, x)
		}
	}
	return out
}

// assertFannedOut checks one copy for the external and the local member
// and nothing for the group principal.
func (h *listPostHarness) assertFannedOut(t *testing.T, ml store.MailingList) {
	t.Helper()
	copies := h.sinkCopies(listPostExternal)
	if len(copies) != 1 {
		t.Fatalf("external member copies = %d, want 1", len(copies))
	}
	if !strings.HasPrefix(copies[0].from, "news+bounce-") {
		t.Errorf("MAIL FROM = %q, want the member's bounce address", copies[0].from)
	}
	for _, header := range []string{"List-ID:", "List-Post: <mailto:" + ml.PostingAddress + ">"} {
		if !strings.Contains(copies[0].data, header) {
			t.Errorf("external copy lacks %q", header)
		}
	}
	local := h.mail(t, h.bob)
	if len(local) != 1 || !strings.Contains(local[0], "List-ID:") {
		t.Errorf("local member messages = %d, want 1 list copy", len(local))
	}
	if got := h.mail(t, ml.PrincipalID); len(got) != 0 {
		t.Errorf("group principal messages = %d, want 0", len(got))
	}
}

func forListPostBackends(t *testing.T, fn func(t *testing.T, backend string)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) { fn(t, "sqlite") })
	t.Run("postgres", func(t *testing.T) { fn(t, "postgres") })
}

func TestMailingListPost_Delivered(t *testing.T) {
	for _, route := range []string{"send_api", "jmap"} {
		t.Run(route, func(t *testing.T) {
			forListPostBackends(t, func(t *testing.T, backend string) {
				h := startListPostServer(t, backend)
				// alice is a non-owner member: the policy admits her by
				// her authenticated identity.
				ml := h.addList(t, "news", h.bob, store.MailingListPostingMembersOnly,
					listPostExternal, h.addr("bob"), h.addr("alice"))
				h.submit(t, route, ml.PostingAddress)
				h.settle(t)
				h.assertFannedOut(t, ml)
			})
		})
	}
}

func TestMailingListPost_Refused(t *testing.T) {
	for _, route := range []string{"send_api", "jmap"} {
		for _, policy := range []store.MailingListPostingPolicy{
			store.MailingListPostingMembersOnly, store.MailingListPostingAnnounceOnly,
		} {
			t.Run(route+"/"+string(policy), func(t *testing.T) {
				forListPostBackends(t, func(t *testing.T, backend string) {
					h := startListPostServer(t, backend)
					ml := h.addList(t, "news", h.bob, policy, listPostExternal, h.addr("bob"))
					h.submit(t, route, ml.PostingAddress)
					h.settle(t)
					if n := len(h.sinkCopies(listPostExternal)); n != 0 {
						t.Errorf("external member copies = %d, want 0", n)
					}
					if n := len(h.mail(t, h.bob)); n != 0 {
						t.Errorf("local member messages = %d, want 0", n)
					}
					notices := h.mail(t, h.pid)
					if len(notices) != 1 || !strings.Contains(notices[0], "posting policy of "+ml.PostingAddress) {
						t.Errorf("sender messages = %q, want one failure notice naming the posting policy", notices)
					}
				})
			})
		}
	}
}

func TestMailingListPost_Moderated(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ml := h.addList(t, "news", h.bob, store.MailingListPostingModerated, listPostExternal)
		h.submit(t, "send_api", ml.PostingAddress)
		h.settle(t)
		held, err := h.st.Meta().ListMailingListHeldPosts(context.Background(), store.MailingListHeldPostFilter{ListID: ml.ID})
		if err != nil {
			t.Fatalf("ListMailingListHeldPosts: %v", err)
		}
		if len(held) != 1 || len(h.sinkCopies(listPostExternal)) != 0 {
			t.Errorf("held = %d, copies = %d, want 1 held and 0 copies", len(held), len(h.sinkCopies(listPostExternal)))
		}
	})
}

func TestMailingListPost_ThroughAlias(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ml := h.addList(t, "news", h.bob, store.MailingListPostingMembersOnly,
			listPostExternal, h.addr("bob"), h.addr("alice"))
		if _, err := h.st.Meta().InsertAlias(context.Background(), store.Alias{
			LocalPart: "staff", Domain: h.domain, TargetAddress: ml.PostingAddress,
		}); err != nil {
			t.Fatalf("InsertAlias: %v", err)
		}
		h.submit(t, "send_api", h.addr("staff"))
		h.settle(t)
		h.assertFannedOut(t, ml)
	})
}

// A stranger's unsigned message that claims a member's From address gains
// nothing by reaching the list through an alias forward.
func TestMailingListPost_RelayedForgeryRefused(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ml := h.addList(t, "news", h.bob, store.MailingListPostingMembersOnly,
			listPostExternal, h.addr("alice"))
		if _, err := h.st.Meta().InsertAlias(context.Background(), store.Alias{
			LocalPart: "staff", Domain: h.domain, TargetAddress: ml.PostingAddress,
		}); err != nil {
			t.Fatalf("InsertAlias: %v", err)
		}
		msg := strings.TrimSuffix(h.message(h.addr("staff"), "forged"), "\r\n")
		if r := srsSMTPSend(t, h.smtpAddr, "stranger@example.org", h.addr("staff"), msg); r != "" {
			t.Fatalf("post refused: %s", r)
		}
		h.settle(t)
		if n := len(h.sinkCopies(listPostExternal)); n != 0 {
			t.Errorf("external member copies = %d, want 0", n)
		}
	})
}

// Two lists that are members of each other: the other list drops a
// fan-out copy (REQ-MLIST-31).
func TestMailingListPost_ListMemberOfList(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal, h.addr("other"))
		h.addList(t, "other", h.bob, store.MailingListPostingOpen, "second@example.net", h.addr("news"))
		h.submit(t, "send_api", h.addr("news"))
		h.settle(t)
		if n := len(h.sinkCopies(listPostExternal)); n != 1 {
			t.Errorf("first list member copies = %d, want 1", n)
		}
		if n := len(h.sinkCopies("second@example.net")); n != 0 {
			t.Errorf("inner list member copies = %d, want 0", n)
		}
	})
}

// A member whose Sieve script redirects to the list does not loop.
func TestMailingListPost_SieveRedirect(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ml := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal, h.addr("bob"))
		if err := h.st.Meta().SetSieveScript(context.Background(), h.bob,
			`redirect "`+ml.PostingAddress+`";`); err != nil {
			t.Fatalf("SetSieveScript: %v", err)
		}
		h.submit(t, "send_api", h.addr("bob"))
		h.settle(t)
		if n := len(h.sinkCopies(listPostExternal)); n != 1 {
			t.Errorf("external member copies = %d, want 1", n)
		}
		if got := h.mail(t, ml.PrincipalID); len(got) != 0 {
			t.Errorf("group principal messages = %d, want 0", len(got))
		}
	})
}

// Inbound SMTP expands at DATA and queues only the member copies.
func TestMailingListPost_SMTPExpandsOnce(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ml := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal)
		msg := strings.TrimSuffix(h.message(ml.PostingAddress, "smtp"), "\r\n")
		if r := srsSMTPSend(t, h.smtpAddr, "poster@example.org", ml.PostingAddress, msg); r != "" {
			t.Fatalf("post refused: %s", r)
		}
		for _, r := range h.settle(t) {
			if r.RcptTo == ml.PostingAddress {
				t.Errorf("queue row for the posting address: %+v", r)
			}
		}
		if n := len(h.sinkCopies(listPostExternal)); n != 1 {
			t.Errorf("external member copies = %d, want 1", n)
		}
	})
}

// A queued post whose delivery is attempted again submits each member copy
// once.
func TestMailingListPost_RetrySubmitsOnce(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ml := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal)
		q := queue.New(queue.Options{Store: h.st, Logger: discardLogger(), Clock: clock.NewReal(), Hostname: "mx.test.local"})
		exp := maillist.NewExpander(h.st.Meta(), q, nil, clock.NewReal(), discardLogger())
		raw := []byte(h.message(ml.PostingAddress, "retry"))
		msg, err := mailparse.Parse(bytes.NewReader(raw), mailparse.NewParseOptions())
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		for range 2 {
			if _, err := exp.Expand(context.Background(), maillist.ExpandInput{
				List: ml, Parsed: msg, Raw: raw, IdempotencyPrefix: "mlist-post-env-1",
			}); err != nil {
				t.Fatalf("Expand: %v", err)
			}
		}
		h.settle(t)
		if n := len(h.sinkCopies(listPostExternal)); n != 1 {
			t.Errorf("external member copies = %d, want 1", n)
		}
	})
}

// jmapSubmission calls one JMAP method with the submission capability and
// returns the ids it created, by creation id.
func (h *listPostHarness) jmapSubmission(t *testing.T, method string, args map[string]any) map[string]string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"using": []string{"urn:ietf:params:jmap:core", "urn:ietf:params:jmap:mail",
			"urn:ietf:params:jmap:submission"},
		"methodCalls": []any{[]any{method, args, "c0"}},
	})
	req, err := http.NewRequest(http.MethodPost, "http://"+h.publicAddr+"/jmap", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+listPostAPIKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var env struct {
		MethodResponses [][]json.RawMessage `json:"methodResponses"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || len(env.MethodResponses) != 1 {
		t.Fatalf("%s: %s", method, raw)
	}
	var out struct {
		Created map[string]struct {
			ID string `json:"id"`
		} `json:"created"`
		NotCreated map[string]any `json:"notCreated"`
		NotUpdated map[string]any `json:"notUpdated"`
	}
	if err := json.Unmarshal(env.MethodResponses[0][1], &out); err != nil ||
		len(out.NotCreated)+len(out.NotUpdated) != 0 {
		t.Fatalf("%s: %s", method, raw)
	}
	ids := map[string]string{}
	for k, v := range out.Created {
		ids[k] = v.ID
	}
	return ids
}

// postFromSubAccount has alice separate an identity with address into a
// sub-account and submit a post to ml from that account and address. It
// returns the sub-account.
func (h *listPostHarness) postFromSubAccount(t *testing.T, address string, ml store.MailingList) store.Principal {
	t.Helper()
	ctx := context.Background()
	acct := jmapAccountID(t, h.publicAddr, listPostAPIKey)
	identity := h.jmapSubmission(t, "Identity/set", map[string]any{"accountId": acct,
		"create": map[string]any{"i": map[string]any{"name": "x", "email": address}}})["i"]
	// Stands in for the verification of address, which separating it
	// into an account of its own takes.
	h.settle(t)
	if err := h.st.Meta().MarkIdentityVerified(ctx, identity); err != nil {
		t.Fatalf("MarkIdentityVerified: %v", err)
	}
	h.jmapSubmission(t, "Identity/set", map[string]any{"accountId": acct,
		"update": map[string]any{identity: map[string]any{"separated": true}}})
	sub, err := h.st.Meta().GetPrincipalByEmail(ctx, address)
	if err != nil || !sub.IsSubAccount() {
		t.Fatalf("sub-account for %s: %v %+v", address, err, sub)
	}
	subAcct := string(protojmap.AccountIDForPrincipal(sub.ID))
	sent := jmapFindMailboxByRole(t, h.publicAddr, listPostAPIKey, subAcct, "sent")
	email := h.jmapSubmission(t, "Email/set", map[string]any{"accountId": subAcct,
		"create": map[string]any{"m": map[string]any{
			"mailboxIds": map[string]bool{sent: true},
			"from":       []map[string]string{{"email": address}},
			"to":         []map[string]string{{"email": ml.PostingAddress}},
			"subject":    "from a sub-account",
			"bodyValues": map[string]any{"1": map[string]any{"value": "hi"}},
			"textBody":   []map[string]any{{"partId": "1", "type": "text/plain"}},
		}}})["m"]
	h.jmapSubmission(t, "EmailSubmission/set", map[string]any{"accountId": subAcct,
		"create": map[string]any{"s": map[string]any{"identityId": identity, "emailId": email,
			"envelope": map[string]any{
				"mailFrom": map[string]any{"email": address},
				"rcptTo":   []map[string]any{{"email": ml.PostingAddress}},
			}}}})
	h.settle(t)
	return sub
}

// listCopies counts the fan-out copies the smart host took for rcpt.
func (h *listPostHarness) listCopies(rcpt string) int {
	n := 0
	for _, c := range h.sinkCopies(rcpt) {
		if strings.HasPrefix(c.from, "news+bounce-") {
			n++
		}
	}
	return n
}

// A sub-account named after a member's address lends that address to
// nobody: the poster is the authenticated parent, and an API key of the
// sub-account does not authenticate.
func TestMailingListPost_SubAccountCannotImpersonateMember(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ml := h.addList(t, "news", h.bob, store.MailingListPostingMembersOnly, listPostExternal, h.addr("bob"), h.addr("shared"))
		sub := h.postFromSubAccount(t, h.addr("shared"), ml)
		if n := h.listCopies(listPostExternal); n != 0 {
			t.Errorf("JMAP: list copies = %d, want 0", n)
		}
		key := protoadmin.APIKeyPrefix + "list_post_e2e_key_for_subaccount_0001"
		if _, err := h.st.Meta().InsertAPIKey(context.Background(), store.APIKey{
			PrincipalID: sub.ID, Hash: protoadmin.HashAPIKey(key), Name: "sub",
			CreatedAt: time.Now(), ScopeJSON: `["mail.send"]`,
		}); err != nil {
			t.Fatalf("InsertAPIKey: %v", err)
		}
		// A sub-account has no credentials: its API key does not
		// authenticate, so it submits nothing.
		req, err := http.NewRequest(http.MethodPost,
			"http://"+h.publicAddr+"/api/v1/mail/send-raw", strings.NewReader("{}"))
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("send-raw: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("send-raw with a sub-account key: status = %d, want 401", resp.StatusCode)
		}
		if n := len(h.mail(t, h.bob)); n != 0 {
			t.Errorf("local member messages = %d, want 0", n)
		}
	})
}

// The owner of an announce-only list posts from a sub-account of theirs.
func TestMailingListPost_OwnerPostsFromSubAccount(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ml := h.addList(t, "news", h.pid, store.MailingListPostingAnnounceOnly, listPostExternal)
		h.postFromSubAccount(t, h.addr("shop"), ml)
		if n := h.listCopies(listPostExternal); n != 1 {
			t.Errorf("list copies = %d, want 1", n)
		}
	})
}

// A redirected message with a forged sender is refused without a notice.
func TestMailingListPost_RelayedRefusalSendsNoNotice(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ml := h.addList(t, "news", h.bob, store.MailingListPostingMembersOnly, listPostExternal)
		if err := h.st.Meta().SetSieveScript(context.Background(), h.bob,
			`redirect "`+ml.PostingAddress+`";`); err != nil {
			t.Fatalf("SetSieveScript: %v", err)
		}
		msg := strings.TrimSuffix(h.message(h.addr("bob"), "forged-redirect"), "\r\n")
		if r := srsSMTPSend(t, h.smtpAddr, "victim@example.org", h.addr("bob"), msg); r != "" {
			t.Fatalf("message refused: %s", r)
		}
		h.settle(t)
		h.sink.mu.Lock()
		defer h.sink.mu.Unlock()
		if len(h.sink.txns) != 0 {
			t.Errorf("smart host took %+v, want nothing", h.sink.txns)
		}
	})
}

// Each later post to a list reaches its members.
func TestMailingListPost_TwoPosts(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ml := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal)
		h.submit(t, "send_api", ml.PostingAddress)
		h.settle(t)
		h.submit(t, "jmap", ml.PostingAddress)
		h.settle(t)
		if n := h.listCopies(listPostExternal); n != 2 {
			t.Errorf("list copies = %d, want 2", n)
		}
	})
}

// A posting address needs no DKIM key of the sender: its message is
// consumed here.
func TestMailingListPost_AddressIsLocalRecipient(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ml := h.addList(t, "news", h.bob, store.MailingListPostingOpen)
		lc := localityChecker{
			meta: h.st.Meta(),
			dir:  directory.New(h.st.Meta(), discardLogger(), clock.NewReal(), nil),
			clk:  clock.NewReal(),
		}
		if !lc.IsLocalRecipient(context.Background(), ml.PostingAddress) {
			t.Errorf("IsLocalRecipient(%s) = false", ml.PostingAddress)
		}
	})
}

// A held post whose delivery is attempted again stays one held post, and an
// archived post one archive copy.
func TestMailingListPost_RetryHoldsAndArchivesOnce(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ctx := context.Background()
		held := h.addList(t, "held", h.bob, store.MailingListPostingModerated)
		archived := h.addList(t, "news", h.bob, store.MailingListPostingOpen)
		mb, err := h.st.Meta().InsertMailbox(ctx, store.Mailbox{PrincipalID: archived.PrincipalID, Name: "Archive"})
		if err != nil {
			t.Fatalf("InsertMailbox: %v", err)
		}
		archived.ArchiveMailboxID = &mb.ID
		q := queue.New(queue.Options{Store: h.st, Logger: discardLogger(), Clock: clock.NewReal(), Hostname: "mx.test.local"})
		exp := maillist.NewExpander(h.st.Meta(), q, nil, clock.NewReal(), discardLogger())
		exp.Blobs = h.st.Blobs()
		for _, ml := range []store.MailingList{held, archived} {
			raw := []byte(h.message(ml.PostingAddress, "retry-"+ml.PostingAddress[:4]))
			msg, err := mailparse.Parse(bytes.NewReader(raw), mailparse.NewParseOptions())
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			for range 2 {
				if _, err := exp.Expand(ctx, maillist.ExpandInput{
					List: ml, Parsed: msg, Raw: raw, IdempotencyPrefix: "mlist-post-env-2",
				}); err != nil {
					t.Fatalf("Expand: %v", err)
				}
			}
		}
		posts, err := h.st.Meta().ListMailingListHeldPosts(ctx, store.MailingListHeldPostFilter{ListID: held.ID})
		if err != nil {
			t.Fatalf("ListMailingListHeldPosts: %v", err)
		}
		if len(posts) != 1 {
			t.Errorf("held posts = %d, want 1", len(posts))
		}
		msgs, err := h.st.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
		if err != nil {
			t.Fatalf("ListMessages: %v", err)
		}
		if len(msgs) != 1 {
			t.Errorf("archive copies = %d, want 1", len(msgs))
		}
	})
}
