package protosmtp_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/protosmtp"
	"github.com/hanshuebner/herold/internal/store"
)

// A retargeted alias routes the next inbound message to the new target
// (re #624): account, then external address, then account again.

func TestAliasRetarget_NextMessage_SQLite(t *testing.T) {
	testAliasRetargetNextMessage(t, func(*testing.T) store.Store { return nil })
}

func TestAliasRetarget_NextMessage_Postgres(t *testing.T) {
	testAliasRetargetNextMessage(t, newPGStoreFactory)
}

func testAliasRetargetNextMessage(t *testing.T, storeFactory func(*testing.T) store.Store) {
	f := newFixture(t, fixtureOpts{mode: protosmtp.RelayIn, store: storeFactory(t)})
	q := &fakeSubmissionQueue{envID: "env-alias-retarget"}
	f.srv.SetSubmissionQueue(q)
	ctx := context.Background()

	alias, err := f.ha.Store.Meta().InsertAlias(ctx, store.Alias{
		LocalPart: "team", Domain: "example.test", TargetPrincipal: f.principal,
	})
	if err != nil {
		t.Fatalf("InsertAlias: %v", err)
	}

	send := func(n int) {
		t.Helper()
		cli, closeFn := f.dial(t)
		defer closeFn()
		mustOK(t, cli, 220)
		cli.send(t, "EHLO client.example.test")
		mustOK(t, cli, 250)
		cli.send(t, "MAIL FROM:<customer@sender.test>")
		mustOK(t, cli, 250)
		cli.send(t, "RCPT TO:<team@example.test>")
		mustOK(t, cli, 250)
		cli.send(t, "DATA")
		mustOK(t, cli, 354)
		cli.sendRaw(t, []byte(fmt.Sprintf("From: customer@sender.test\r\nTo: team@example.test\r\n"+
			"Subject: message %d\r\nMessage-ID: <retarget-%d@sender.test>\r\n\r\nBody %d.\r\n.\r\n", n, n, n)))
		mustOK(t, cli, 250)
		cli.send(t, "QUIT")
		mustOK(t, cli, 221)
	}
	inbox := func() int {
		t.Helper()
		mbs, err := f.ha.Store.Meta().ListMailboxes(ctx, f.principal)
		if err != nil {
			t.Fatalf("ListMailboxes: %v", err)
		}
		for _, mb := range mbs {
			if strings.EqualFold(mb.Name, "INBOX") {
				msgs, err := f.ha.Store.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 10})
				if err != nil {
					t.Fatalf("ListMessages: %v", err)
				}
				return len(msgs)
			}
		}
		return 0
	}
	check := func(wantInbox, wantForwarded int) {
		t.Helper()
		if got := inbox(); got != wantInbox {
			t.Fatalf("INBOX messages = %d, want %d", got, wantInbox)
		}
		if got := len(q.Calls()); got != wantForwarded {
			t.Fatalf("forwarded messages = %d, want %d", got, wantForwarded)
		}
	}

	send(1)
	check(1, 0)

	alias.TargetPrincipal, alias.TargetAddress = 0, "team@external.example"
	if _, err := f.ha.Store.Meta().UpdateAlias(ctx, alias); err != nil {
		t.Fatalf("UpdateAlias(external): %v", err)
	}
	send(2)
	check(1, 1)
	if rcpts := q.Calls()[0].Recipients; len(rcpts) != 1 || rcpts[0] != "team@external.example" {
		t.Fatalf("Recipients = %v, want [team@external.example]", rcpts)
	}

	alias.TargetPrincipal, alias.TargetAddress = f.principal, ""
	if _, err := f.ha.Store.Meta().UpdateAlias(ctx, alias); err != nil {
		t.Fatalf("UpdateAlias(account): %v", err)
	}
	send(3)
	check(2, 1)
}
