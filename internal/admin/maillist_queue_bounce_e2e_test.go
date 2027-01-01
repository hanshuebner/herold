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

func runMailingListQueueBounce(t *testing.T, backend, memberAddr, refused string) {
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
	sink := newScriptedSink(t, refused, "")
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
	if _, err := mgr.GenerateKey(ctx, h.domain, store.DKIMAlgorithmRSASHA256); err != nil {
		t.Fatalf("GenerateKey: %v", err)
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
		ListID: ml.ID, ExternalAddress: &memberAddr,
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

	// The copy is refused by the smart host; the notice the queue composes
	// for it is scored against the member.
	deadline := time.Now().Add(30 * time.Second)
	for {
		m, err := st.Meta().GetMailingListMember(ctx, member.ID)
		if err != nil {
			t.Fatalf("GetMailingListMember: %v", err)
		}
		if m.LastBounceAt != nil && m.BounceScore > 0 {
			break
		}
		if time.Now().After(deadline) {
			rows, _ := st.Meta().ListQueueItems(ctx, store.QueueFilter{})
			for _, r := range rows {
				t.Logf("row rcpt=%s state=%s err=%q", r.RcptTo, r.State, r.LastError)
			}
			t.Fatalf("no bounce recorded for the member")
		}
		time.Sleep(50 * time.Millisecond)
	}
	rows, err := st.Meta().ListQueueItems(ctx, store.QueueFilter{})
	if err != nil {
		t.Fatalf("ListQueueItems: %v", err)
	}
	var copyRefused bool
	for _, r := range rows {
		copyRefused = copyRefused || r.RcptTo == memberAddr && strings.Contains(r.LastError, "no such user")
	}
	if !copyRefused {
		t.Errorf("the list copy was not refused by the smart host: %+v", rows)
	}
}

func TestMailingListQueueBounce(t *testing.T) {
	for name, c := range map[string]struct{ member, refused string }{
		"external_member": {"member@example.net", "member@example.net"},
		"alias_member":    {"fwd@test.local", "target@example.net"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Run("sqlite", func(t *testing.T) { runMailingListQueueBounce(t, "sqlite", c.member, c.refused) })
			t.Run("postgres", func(t *testing.T) { runMailingListQueueBounce(t, "postgres", c.member, c.refused) })
		})
	}
}
