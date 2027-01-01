package protosmtp_test

import (
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/protosmtp"
	"github.com/hanshuebner/herold/internal/store"
)

// senderBackends runs fn against SQLite and, when HEROLD_PG_DSN is set,
// Postgres.
func senderBackends(t *testing.T, fn func(t *testing.T, st store.Store)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) { fn(t, nil) })
	t.Run("postgres", func(t *testing.T) { fn(t, pgStoreFactory(t)) })
}

// senderFixture is a submission listener with alice signed in on each
// session, plus the address rows the ownership rule distinguishes.
func senderFixture(t *testing.T, st store.Store, mode protosmtp.ListenerMode) (*fixture, *fakeSubmissionQueue) {
	t.Helper()
	f := newFixture(t, fixtureOpts{mode: mode, store: st})
	q := &fakeSubmissionQueue{}
	f.srv.SetSubmissionQueue(q)
	ctx := context.Background()
	meta := f.ha.Store.Meta()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("setup: %v", err)
		}
	}
	bob, err := meta.InsertPrincipal(ctx, store.Principal{Kind: store.PrincipalKindUser, CanonicalEmail: "bob@example.test"})
	must(err)
	sub, err := meta.InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindSubAccount, CanonicalEmail: "shop@example.test", ParentPrincipalID: f.principal,
	})
	must(err)
	_, err = meta.InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindSubAccount, CanonicalEmail: "unproven@example.test", ParentPrincipalID: f.principal,
	})
	must(err)
	for _, a := range []store.Alias{
		{LocalPart: "sales", Domain: "example.test", TargetPrincipal: f.principal},
		{LocalPart: "büro", Domain: "example.test", TargetPrincipal: f.principal},
		{LocalPart: "robert", Domain: "example.test", TargetPrincipal: bob.ID},
		{LocalPart: "*", Domain: "example.test", TargetPrincipal: f.principal},
	} {
		_, err := meta.InsertAlias(ctx, a)
		must(err)
	}
	for _, id := range []store.JMAPIdentity{
		{ID: "ok", PrincipalID: f.principal, Email: "alice@foreign.example", VerifiedAtUs: 1, MayDelete: true},
		{ID: "pending", PrincipalID: f.principal, Email: "pending@foreign.example", MayDelete: true},
		{ID: "sub", PrincipalID: sub.ID, Email: "shop@example.test", VerifiedAtUs: 1, MayDelete: true},
	} {
		must(meta.InsertJMAPIdentity(ctx, id))
	}
	return f, q
}

// senderSession signs alice in on the fixture's submission listener.
func senderSession(t *testing.T, f *fixture) (*smtpClient, func()) {
	t.Helper()
	if f.mode == protosmtp.SubmissionSTARTTLS {
		return authPlainOnSubmission(t, f)
	}
	cli, closeFn := f.dial(t)
	mustOK(t, cli, 220)
	cli.send(t, "EHLO client.example.test")
	mustOK(t, cli, 250)
	cli.send(t, "AUTH PLAIN "+base64.StdEncoding.EncodeToString([]byte("\x00alice@example.test\x00"+f.password)))
	mustOK(t, cli, 235)
	return cli, closeFn
}

// submit runs one transaction to its final reply. It returns the MAIL
// reply when that refuses the sender.
func submit(t *testing.T, cli *smtpClient, mailFrom, headers string, bdat bool) (int, string) {
	t.Helper()
	cli.send(t, "RSET")
	mustOK(t, cli, 250)
	cli.send(t, "MAIL FROM:<"+mailFrom+">")
	if code, text := cli.readReply(t); code != 250 {
		return code, text
	}
	cli.send(t, "RCPT TO:<carol@remote.example>")
	mustOK(t, cli, 250)
	body := headers + "To: carol@remote.example\r\nSubject: x\r\n\r\nhello\r\n"
	if bdat {
		cli.send(t, "BDAT "+strconv.Itoa(len(body))+" LAST")
		cli.sendRaw(t, []byte(body))
	} else {
		cli.send(t, "DATA")
		mustOK(t, cli, 354)
		cli.sendRaw(t, []byte(body+".\r\n"))
	}
	return cli.readReply(t)
}

type senderCase struct {
	name     string
	mailFrom string
	headers  string
	// want is the final reply code; contains, when set, must appear in
	// the reply text.
	want     int
	contains string
}

func from(addr string) string { return "From: " + addr + "\r\n" }

var senderCases = []senderCase{
	{name: "own", mailFrom: "alice@example.test", headers: from("alice@example.test"), want: 250},
	{name: "case", mailFrom: "Alice@Example.Test", headers: from("ALICE@example.test"), want: 250},
	{name: "alias", mailFrom: "sales@example.test", headers: from("Sales <sales@example.test>"), want: 250},
	{name: "non-ascii alias", mailFrom: "büro@example.test", headers: from("Büro <büro@example.test>"), want: 250},
	{name: "verified identity", mailFrom: "alice@foreign.example", headers: from("alice@foreign.example"), want: 250},
	{name: "sub-account", mailFrom: "shop@example.test", headers: from("shop@example.test"), want: 250},
	{name: "null sender own From", mailFrom: "", headers: from("alice@example.test"), want: 250},
	{name: "two owned From addresses", mailFrom: "alice@example.test", headers: from("alice@example.test, sales@example.test"), want: 250},
	{name: "owned group", mailFrom: "alice@example.test", headers: from("Team: alice@example.test, sales@example.test;"), want: 250},
	{name: "foreign display name", mailFrom: "alice@example.test", headers: from(`"bob@example.test" <alice@example.test>`), want: 250},

	{name: "foreign envelope", mailFrom: "bob@example.test", headers: from("alice@example.test"), want: 553, contains: "bob@example.test"},
	{name: "foreign alias envelope", mailFrom: "robert@example.test", headers: from("alice@example.test"), want: 553},
	{name: "outside envelope", mailFrom: "ceo@bank.example", headers: from("alice@example.test"), want: 553},
	{name: "plus address", mailFrom: "alice+news@example.test", headers: from("alice@example.test"), want: 553},
	{name: "catch-all address", mailFrom: "anything@example.test", headers: from("alice@example.test"), want: 553},
	{name: "unverified identity", mailFrom: "pending@foreign.example", headers: from("alice@example.test"), want: 553},
	{name: "unverified sub-account", mailFrom: "unproven@example.test", headers: from("alice@example.test"), want: 553},

	{name: "foreign From", mailFrom: "alice@example.test", headers: from("Bob <bob@example.test>"), want: 550, contains: "bob@example.test"},
	{name: "null sender foreign From", mailFrom: "", headers: from("bob@example.test"), want: 550},
	{name: "plus From", mailFrom: "alice@example.test", headers: from("alice+x@example.test"), want: 550},
	{name: "one foreign of two", mailFrom: "alice@example.test", headers: from("alice@example.test, bob@example.test"), want: 550},
	{name: "foreign in group", mailFrom: "alice@example.test", headers: from("Team: alice@example.test, bob@example.test;"), want: 550},
	{name: "empty group", mailFrom: "alice@example.test", headers: from("undisclosed:;"), want: 550},
	{name: "no From", mailFrom: "alice@example.test", headers: "", want: 550},
	{name: "unparseable From", mailFrom: "alice@example.test", headers: from("alice@example.test <bob@example.test>"), want: 550},
	{name: "two From fields", mailFrom: "alice@example.test", headers: from("alice@example.test") + from("bob@example.test"), want: 550},
	{name: "space before colon", mailFrom: "alice@example.test", headers: from("alice@example.test") + "From : bob@example.test\r\n", want: 550},
	{name: "encoded words around the address", mailFrom: "alice@example.test",
		headers: from("=?utf-8?q?alice@example.test_(?= <bob@example.test> =?utf-8?q?)?="), want: 550},
	{name: "bare CR", mailFrom: "alice@example.test", headers: from("alice@example.test") + "X-A: y\rFrom: bob@example.test\r\n", want: 550},
	{name: "Sender beside a foreign From", mailFrom: "alice@example.test",
		headers: from("bob@example.test") + "Sender: alice@example.test\r\n", want: 550},
}

func TestSubmission_SenderOwnership(t *testing.T) {
	senderBackends(t, func(t *testing.T, st store.Store) {
		f, q := senderFixture(t, st, protosmtp.SubmissionSTARTTLS)
		for _, tc := range senderCases {
			// One session per case keeps within the command limit.
			cli, closeFn := senderSession(t, f)
			for _, bdat := range []bool{false, true} {
				before := len(q.Calls())
				code, text := submit(t, cli, tc.mailFrom, tc.headers, bdat)
				if code != tc.want || !strings.Contains(text, tc.contains) {
					t.Errorf("%s (bdat=%v): reply %d %q, want %d containing %q", tc.name, bdat, code, text, tc.want, tc.contains)
				}
				if queued := len(q.Calls()) - before; (queued == 1) != (tc.want == 250) {
					t.Errorf("%s (bdat=%v): %d messages queued", tc.name, bdat, queued)
				}
			}
			closeFn()
		}
	})
}

func TestSubmission_SenderOwnershipImplicitTLS(t *testing.T) {
	senderBackends(t, func(t *testing.T, st store.Store) {
		f, q := senderFixture(t, st, protosmtp.SubmissionImplicitTLS)
		cli, closeFn := senderSession(t, f)
		defer closeFn()
		if code, text := submit(t, cli, "alice@example.test", from("alice@example.test"), false); code != 250 {
			t.Fatalf("own: %d %s", code, text)
		}
		if code, text := submit(t, cli, "bob@example.test", from("alice@example.test"), false); code != 553 {
			t.Fatalf("foreign envelope: %d %s", code, text)
		}
		if code, text := submit(t, cli, "alice@example.test", from("bob@example.test"), false); code != 550 {
			t.Fatalf("foreign From: %d %s", code, text)
		}
		if n := len(q.Calls()); n != 1 {
			t.Fatalf("queued = %d, want 1", n)
		}
	})
}

// A super-administrator may send as any address, as on JMAP and the send
// API; a domain operator sends as its own addresses.
func TestSubmission_SenderOwnershipAdmin(t *testing.T) {
	senderBackends(t, func(t *testing.T, st store.Store) {
		f, _ := senderFixture(t, st, protosmtp.SubmissionSTARTTLS)
		ctx := context.Background()
		p, err := f.ha.Store.Meta().GetPrincipalByID(ctx, f.principal)
		if err != nil {
			t.Fatal(err)
		}
		p.Flags |= store.PrincipalFlagAdmin
		if err := f.ha.Store.Meta().UpdatePrincipal(ctx, p); err != nil {
			t.Fatal(err)
		}
		func() {
			cli, closeFn := senderSession(t, f)
			defer closeFn()
			if code, text := submit(t, cli, "ceo@bank.example", from("ceo@bank.example"), false); code != 553 {
				t.Fatalf("domain operator: %d %s", code, text)
			}
		}()
		p.Flags |= store.PrincipalFlagSuperAdmin
		if err := f.ha.Store.Meta().UpdatePrincipal(ctx, p); err != nil {
			t.Fatal(err)
		}
		cli, closeFn := senderSession(t, f)
		defer closeFn()
		if code, text := submit(t, cli, "ceo@bank.example", from("ceo@bank.example"), false); code != 250 {
			t.Fatalf("super-admin: %d %s", code, text)
		}
	})
}

// Relay on port 25 takes any sender.
func TestRelayIn_ForeignSenderUnaffected(t *testing.T) {
	f := newFixture(t, fixtureOpts{mode: protosmtp.RelayIn})
	cli, closeFn := f.dial(t)
	defer closeFn()
	mustOK(t, cli, 220)
	cli.send(t, "EHLO client.example.test")
	mustOK(t, cli, 250)
	cli.send(t, "MAIL FROM:<ceo@bank.example>")
	mustOK(t, cli, 250)
	cli.send(t, "RCPT TO:<alice@example.test>")
	mustOK(t, cli, 250)
	cli.send(t, "DATA")
	mustOK(t, cli, 354)
	cli.sendRaw(t, []byte("Subject: no From\r\n\r\nhi\r\n.\r\n"))
	mustOK(t, cli, 250)
}
