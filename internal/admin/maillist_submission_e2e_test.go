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
