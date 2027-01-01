package admin

// Bounces herold's own queue composes for refused mailing-list copies
// (re #606), driven through admin.StartServer: inbound SMTP, list fan-out,
// the outbound queue, the loopback deliverer and the list bounce processor,
// on both backends.

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/mailauth/keymgmt"
	"github.com/hanshuebner/herold/internal/store"
)

// listBounceCase is one list post whose only copy fails.
type listBounceCase struct {
	member, refused string
	// reply is the smart host's refusal; empty means 550 5.1.1.
	reply string
	// noDKIMKey makes the queue's signer fail the copy.
	noDKIMKey bool
	// scored says the failure counts against the member.
	scored bool
}

func runMailingListQueueBounce(t *testing.T, backend string, c listBounceCase) {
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
	sink := newScriptedSink(t, c.refused, "")
	sink.rcptReply = c.reply
	host, port, err := net.SplitHostPort(sink.ln.Addr().String())
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	extra := "[server.secrets]\ndata_key_ref = \"$HEROLD_TEST_LIST_BOUNCE_KEY\"\n" +
		"[server.smart_host]\nenabled = true\nhost = \"" + host + "\"\nport = " + port +
		"\ntls_mode = \"none\"\nauth_method = \"none\"\nfallback_policy = \"smart_host_only\"\ntls_verify_mode = \"insecure_skip_verify\"\n"
	h := startClassifyMatrixServer(t, backend, pgDSN, extra, 0)

	ctx := context.Background()
	st := h.openVerifyStore(t)
	t.Cleanup(func() { _ = st.Close() })
	mgr := keymgmt.NewManager(st.Meta(), discardLogger(), clock.NewReal(), nil)
	if !c.noDKIMKey {
		if _, err := mgr.GenerateKey(ctx, h.domain, store.DKIMAlgorithmRSASHA256); err != nil {
			t.Fatalf("GenerateKey: %v", err)
		}
	}
	if _, err := st.Meta().InsertAlias(ctx, store.Alias{
		LocalPart: "fwd", Domain: h.domain, TargetAddress: "target@example.net",
	}); err != nil {
		t.Fatalf("InsertAlias: %v", err)
	}
	owner, err := st.Meta().GetPrincipalByEmail(ctx, "alice@"+h.domain)
	if err != nil {
		t.Fatalf("GetPrincipalByEmail: %v", err)
	}
	group, err := st.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindGroup, CanonicalEmail: "news@" + h.domain,
	})
	if err != nil {
		t.Fatalf("InsertPrincipal: %v", err)
	}
	ml, err := st.Meta().InsertMailingList(ctx, store.MailingList{
		PrincipalID: group.ID, PostingAddress: "news@" + h.domain, OwnerID: owner.ID,
	})
	if err != nil {
		t.Fatalf("InsertMailingList: %v", err)
	}
	member, err := st.Meta().AddMailingListMember(ctx, store.MailingListMember{
		ListID: ml.ID, ExternalAddress: &c.member,
		State: store.MailingListMemberActive, DeliveryMode: store.MailingListDeliveryEach,
	})
	if err != nil {
		t.Fatalf("AddMailingListMember: %v", err)
	}

	msg := "From: poster@example.org\r\nTo: news@" + h.domain + "\r\nSubject: post\r\n" +
		"Message-ID: <list-bounce-e2e@example.org>\r\n\r\nbody"
	if r := srsSMTPSend(t, h.smtpAddr, "poster@example.org", "news@"+h.domain, msg); r != "" {
		t.Fatalf("post refused: %s", r)
	}

	// The copy fails and the queue's notice for it is consumed.
	var rows []store.QueueItem
	deadline := time.Now().Add(30 * time.Second)
	for {
		if rows, err = st.Meta().ListQueueItems(ctx, store.QueueFilter{}); err != nil {
			t.Fatalf("ListQueueItems: %v", err)
		}
		var noticeDone bool
		for _, r := range rows {
			noticeDone = noticeDone || strings.Contains(r.RcptTo, "+bounce-") && r.State == store.QueueStateDone
		}
		if noticeDone {
			break
		}
		if time.Now().After(deadline) {
			for _, r := range rows {
				t.Logf("row rcpt=%s state=%s err=%q", r.RcptTo, r.State, r.LastError)
			}
			t.Fatalf("the failure notice was not delivered")
		}
		time.Sleep(50 * time.Millisecond)
	}
	var copyFailed bool
	for _, r := range rows {
		copyFailed = copyFailed || r.RcptTo == c.member && r.State == store.QueueStateFailed
	}
	if !copyFailed {
		t.Errorf("the list copy did not fail: %+v", rows)
	}
	m, err := st.Meta().GetMailingListMember(ctx, member.ID)
	if err != nil {
		t.Fatalf("GetMailingListMember: %v", err)
	}
	if c.scored {
		if m.LastBounceAt == nil || m.BounceScore <= 0 {
			t.Errorf("no bounce recorded for the member: %+v", m)
		}
	} else if m.LastBounceAt != nil || m.BounceScore != 0 || m.State != store.MailingListMemberActive {
		t.Errorf("member scored: score=%v state=%v", m.BounceScore, m.State)
	}
}

func TestMailingListQueueBounce(t *testing.T) {
	const ext, target = "member@example.net", "target@example.net"
	for name, c := range map[string]listBounceCase{
		"external_member": {member: ext, refused: ext, scored: true},
		"alias_member":    {member: "fwd@test.local", refused: target, scored: true},
		"relay_refusal":   {member: ext, refused: ext, reply: "554 5.7.1 relay access denied"},
		"signer_failure":  {member: ext, noDKIMKey: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Run("sqlite", func(t *testing.T) { runMailingListQueueBounce(t, "sqlite", c) })
			t.Run("postgres", func(t *testing.T) { runMailingListQueueBounce(t, "postgres", c) })
		})
	}
}
