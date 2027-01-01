package protosmtp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/extimg"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/protosmtp"
	"github.com/hanshuebner/herold/internal/srs"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storesqlite"
)

// Tests for re #597: the relay listener refuses spam at DATA when every
// envelope recipient is an external-target alias.

const (
	spamVerdictJSON = `{"verdict":"spam","score":0.97}`
	refusalReply    = "550 5.7.1 message refused as spam"
)

// blobCounter counts the blobs written through a store.
type blobCounter struct {
	store.Blobs
	puts *atomic.Int32
}

func (b blobCounter) Put(ctx context.Context, r io.Reader) (store.BlobRef, error) {
	b.puts.Add(1)
	return b.Blobs.Put(ctx, r)
}

type blobCountingStore struct {
	store.Store
	puts atomic.Int32
}

func (s *blobCountingStore) Blobs() store.Blobs {
	return blobCounter{Blobs: s.Store.Blobs(), puts: &s.puts}
}

// classifyRecorder keeps the parameters of every classifier call.
type classifyRecorder struct {
	mu    sync.Mutex
	calls []classifyParams
}

type classifyParams struct {
	OwnAddresses         []string `json:"own_addresses"`
	RecipientNotOwn      bool     `json:"recipient_not_own"`
	OwnAddressesComplete bool     `json:"own_addresses_complete"`
}

func (r *classifyRecorder) single(t *testing.T) classifyParams {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) != 1 {
		t.Fatalf("classifier calls = %d, want 1", len(r.calls))
	}
	return r.calls[0]
}

type extSpamFixture struct {
	*fixture
	q     *fakeSubmissionQueue
	blobs *blobCountingStore
	cls   *classifyRecorder
}

// newExtSpamFixture builds a server with an external-target alias
// sales@example.test and a classifier answering verdict (or failing with
// clsErr).
func newExtSpamFixture(t *testing.T, st store.Store, fo fixtureOpts, verdict string, clsErr error) *extSpamFixture {
	t.Helper()
	blobs := &blobCountingStore{Store: st}
	fo.store = blobs
	f := &extSpamFixture{
		fixture: newFixture(t, fo),
		q:       &fakeSubmissionQueue{},
		blobs:   blobs,
		cls:     &classifyRecorder{},
	}
	f.srv.SetSubmissionQueue(f.q)
	f.spamPlug.Handle("spam.classify", func(_ context.Context, raw json.RawMessage) (json.RawMessage, error) {
		var p classifyParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		f.cls.mu.Lock()
		f.cls.calls = append(f.cls.calls, p)
		f.cls.mu.Unlock()
		if clsErr != nil {
			return nil, clsErr
		}
		return json.RawMessage(verdict), nil
	})
	f.addExternalAlias(t, "sales", "sales@external.example")
	return f
}

func (f *extSpamFixture) addExternalAlias(t *testing.T, local, target string) {
	t.Helper()
	if _, err := f.ha.Store.Meta().InsertAlias(context.Background(), store.Alias{
		LocalPart:     local,
		Domain:        "example.test",
		TargetAddress: target,
	}); err != nil {
		t.Fatalf("InsertAlias: %v", err)
	}
}

// transact runs one mail transaction up to the reply that ends DATA and
// returns that reply.
func transact(t *testing.T, cli *smtpClient, mailFrom string, rcpts []string, headers string) (int, string) {
	t.Helper()
	cli.send(t, "MAIL FROM:<"+mailFrom+">")
	mustOK(t, cli, 250)
	for _, r := range rcpts {
		cli.send(t, "RCPT TO:<"+r+">")
		mustOK(t, cli, 250)
	}
	cli.send(t, "DATA")
	mustOK(t, cli, 354)
	cli.sendRaw(t, []byte(headers+"Subject: offer\r\n\r\nBody text.\r\n.\r\n"))
	return cli.readReply(t)
}

// relay opens a session, runs one transaction and returns the DATA reply.
func (f *extSpamFixture) relay(t *testing.T, rcpts []string, headers string) (int, string) {
	t.Helper()
	cli, closeFn := f.dial(t)
	defer closeFn()
	mustOK(t, cli, 220)
	cli.send(t, "EHLO client.example.test")
	mustOK(t, cli, 250)
	return transact(t, cli, "customer@sender.test", rcpts, headers)
}

func salesHeaders() string {
	return "From: customer@sender.test\r\nTo: sales@example.test\r\n" +
		"Message-ID: <ext-spam-1@sender.test>\r\n"
}

func rejectedSpamCount() float64 {
	return testutil.ToFloat64(observe.SMTPMessagesRejectedTotal.WithLabelValues("relay_in", "spam"))
}

func (f *extSpamFixture) assertRefused(t *testing.T, code int, text string) {
	t.Helper()
	if code != 550 || text != refusalReply {
		t.Errorf("DATA reply = %q, want %q", text, refusalReply)
	}
	if calls := f.q.Calls(); len(calls) != 0 {
		t.Errorf("queue.Submit calls = %d, want 0", len(calls))
	}
	if n := f.blobs.puts.Load(); n != 0 {
		t.Errorf("blob puts = %d, want 0", n)
	}
}

func (f *extSpamFixture) assertForwarded(t *testing.T, code int, text string) {
	t.Helper()
	if code != 250 {
		t.Fatalf("DATA reply = %q, want 250", text)
	}
	calls := f.q.Calls()
	if len(calls) != 1 || !slices.Equal(calls[0].Recipients, []string{"sales@external.example"}) {
		t.Errorf("queue.Submit calls = %+v, want one forward to sales@external.example", calls)
	}
}

func junkCount(t *testing.T, f *extSpamFixture) int {
	t.Helper()
	ctx := context.Background()
	mb, err := f.ha.Store.Meta().GetMailboxByName(ctx, f.principal, "Junk")
	if err != nil {
		t.Fatalf("GetMailboxByName(Junk): %v", err)
	}
	msgs, err := f.ha.Store.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 5})
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	return len(msgs)
}

func newSQLiteStoreFactory(t *testing.T) store.Store {
	st, err := storesqlite.Open(context.Background(), filepath.Join(t.TempDir(), "herold.sqlite"), nil, clock.NewReal())
	if err != nil {
		t.Fatalf("storesqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestAliasExternalSpam_SQLite(t *testing.T) {
	testAliasExternalSpam(t, newSQLiteStoreFactory)
}

func TestAliasExternalSpam_Postgres(t *testing.T) {
	testAliasExternalSpam(t, newPGStoreFactory)
}

func testAliasExternalSpam(t *testing.T, factory func(*testing.T) store.Store) {
	relayIn := fixtureOpts{mode: protosmtp.RelayIn}

	t.Run("spam is refused", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn, spamVerdictJSON, nil)
		before := rejectedSpamCount()
		code, text := f.relay(t, []string{"sales@example.test"}, salesHeaders())
		f.assertRefused(t, code, text)
		if got := rejectedSpamCount() - before; got != 1 {
			t.Errorf("rejected{relay_in,spam} delta = %v, want 1", got)
		}
		entries, err := f.ha.Store.Meta().ListAuditLog(context.Background(),
			store.AuditLogFilter{Action: "smtp.spam_refused", Limit: 10})
		if err != nil {
			t.Fatalf("ListAuditLog: %v", err)
		}
		if len(entries) != 1 {
			t.Fatalf("audit entries = %d, want 1", len(entries))
		}
		e := entries[0]
		if e.Outcome != store.OutcomeFailure || e.Subject != "recipient:sales@example.test" ||
			e.Metadata["mail_from"] != "customer@sender.test" ||
			e.Metadata["rcpt_to"] != "sales@example.test" ||
			e.Metadata["message_id"] != "<ext-spam-1@sender.test>" {
			t.Errorf("audit entry = %+v", e)
		}
	})

	t.Run("spam to two external aliases is refused", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn, spamVerdictJSON, nil)
		f.addExternalAlias(t, "info", "info@external.example")
		code, text := f.relay(t, []string{"sales@example.test", "info@example.test"}, salesHeaders())
		f.assertRefused(t, code, text)
	})

	t.Run("BDAT spam is refused and the session continues", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn, spamVerdictJSON, nil)
		cli, closeFn := f.dial(t)
		defer closeFn()
		mustOK(t, cli, 220)
		cli.send(t, "EHLO client.example.test")
		mustOK(t, cli, 250)
		cli.send(t, "MAIL FROM:<customer@sender.test>")
		mustOK(t, cli, 250)
		cli.send(t, "RCPT TO:<sales@example.test>")
		mustOK(t, cli, 250)
		body := salesHeaders() + "Subject: offer\r\n\r\nBody.\r\n"
		cli.send(t, fmt.Sprintf("BDAT %d LAST", len(body)))
		cli.sendRaw(t, []byte(body))
		code, text := cli.readReply(t)
		f.assertRefused(t, code, text)
		cli.send(t, "MAIL FROM:<customer@sender.test>")
		mustOK(t, cli, 250)
	})

	t.Run("spam is refused ahead of external-image rewriting", func(t *testing.T) {
		fo := relayIn
		fo.extImg = extimg.Config{Mode: extimg.ModeInternalize, RequireHTTPS: true, MaxPerMessageImages: 10}
		f := newExtSpamFixture(t, factory(t), fo, spamVerdictJSON, nil)
		cli, closeFn := f.dial(t)
		defer closeFn()
		mustOK(t, cli, 220)
		cli.send(t, "EHLO client.example.test")
		mustOK(t, cli, 250)
		cli.send(t, "MAIL FROM:<customer@sender.test>")
		mustOK(t, cli, 250)
		cli.send(t, "RCPT TO:<sales@example.test>")
		mustOK(t, cli, 250)
		cli.send(t, "DATA")
		mustOK(t, cli, 354)
		cli.sendRaw(t, []byte(salesHeaders()+
			"MIME-Version: 1.0\r\nContent-Type: text/html\r\n\r\n"+
			"<img src=\"http://images.example/p.png\">\r\n.\r\n"))
		code, text := cli.readReply(t)
		f.assertRefused(t, code, text)
	})

	for _, tc := range []struct {
		name    string
		verdict string
		err     error
	}{
		{name: "suspect is forwarded", verdict: `{"verdict":"suspect","score":0.5}`},
		{name: "classifier failure is forwarded", err: errors.New("boom")},
		{name: "classifier timeout is forwarded", err: context.DeadlineExceeded},
		{name: "unparseable verdict is forwarded", verdict: `{"verdict":"perhaps"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newExtSpamFixture(t, factory(t), relayIn, tc.verdict, tc.err)
			code, text := f.relay(t, []string{"sales@example.test"}, salesHeaders())
			f.assertForwarded(t, code, text)
		})
	}

	t.Run("spam to alias and local principal is accepted", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn, spamVerdictJSON, nil)
		code, text := f.relay(t, []string{"sales@example.test", "alice@example.test"}, salesHeaders())
		f.assertForwarded(t, code, text)
		if n := junkCount(t, f); n != 1 {
			t.Errorf("alice Junk messages = %d, want 1", n)
		}
	})

	t.Run("mixed envelope survives the attachment policy dropping the local recipient", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn, spamVerdictJSON, nil)
		ctx := context.Background()
		if err := f.ha.Store.Meta().SetInboundAttachmentPolicyRecipient(ctx, "alice@example.test",
			store.InboundAttachmentPolicyRow{Policy: store.AttPolicyRejectAtData}); err != nil {
			t.Fatalf("SetInboundAttachmentPolicyRecipient: %v", err)
		}
		cli, closeFn := f.dial(t)
		defer closeFn()
		mustOK(t, cli, 220)
		cli.send(t, "EHLO client.example.test")
		mustOK(t, cli, 250)
		cli.send(t, "MAIL FROM:<customer@sender.test>")
		mustOK(t, cli, 250)
		cli.send(t, "RCPT TO:<sales@example.test>")
		mustOK(t, cli, 250)
		cli.send(t, "RCPT TO:<alice@example.test>")
		mustOK(t, cli, 250)
		cli.send(t, "DATA")
		mustOK(t, cli, 354)
		cli.sendRaw(t, []byte(salesHeaders()+
			"MIME-Version: 1.0\r\nContent-Type: application/pdf\r\n"+
			"Content-Disposition: attachment; filename=a.pdf\r\n\r\nPDF\r\n.\r\n"))
		code, text := cli.readReply(t)
		if code != 250 {
			t.Fatalf("DATA reply = %q, want 250", text)
		}
		var forwarded bool
		for _, c := range f.q.Calls() {
			forwarded = forwarded || slices.Contains(c.Recipients, "sales@external.example")
		}
		if !forwarded {
			t.Errorf("queue.Submit calls = %+v, want a forward to sales@external.example", f.q.Calls())
		}
	})

	t.Run("alias is an own address of a forward-only message", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn, `{"verdict":"ham","score":0.1}`, nil)
		code, text := f.relay(t, []string{"Sales@example.test"}, salesHeaders())
		f.assertForwarded(t, code, text)
		p := f.cls.single(t)
		if !slices.Equal(p.OwnAddresses, []string{"sales@example.test"}) {
			t.Errorf("own_addresses = %v, want [sales@example.test]", p.OwnAddresses)
		}
		if p.RecipientNotOwn {
			t.Errorf("recipient_not_own = true for mail addressed to the alias")
		}
		// The addresses of the remote mailbox are unknown here.
		if p.OwnAddressesComplete {
			t.Errorf("own_addresses_complete = true, want false")
		}
	})

	t.Run("non-ASCII alias is an own address and spam to it is refused", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn, spamVerdictJSON, nil)
		f.addExternalAlias(t, "büro", "buero@external.example")
		cli, closeFn := f.dial(t)
		defer closeFn()
		mustOK(t, cli, 220)
		cli.send(t, "EHLO client.example.test")
		mustOK(t, cli, 250)
		cli.send(t, "MAIL FROM:<jürgen@sender.test> SMTPUTF8")
		mustOK(t, cli, 250)
		cli.send(t, "RCPT TO:<büro@example.test>")
		mustOK(t, cli, 250)
		cli.send(t, "DATA")
		mustOK(t, cli, 354)
		cli.sendRaw(t, []byte("From: jürgen@sender.test\r\nTo: büro@example.test\r\nSubject: Angebot\r\n\r\nText.\r\n.\r\n"))
		code, text := cli.readReply(t)
		f.assertRefused(t, code, text)
		if p := f.cls.single(t); !slices.Equal(p.OwnAddresses, []string{"büro@example.test"}) {
			t.Errorf("own_addresses = %v, want [büro@example.test]", p.OwnAddresses)
		}
	})

	t.Run("list mail through an alias is not refused on the recipient signal", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn,
			`{"verdict":"ham","score":0.1,"spam_signals":["recipient_not_own"]}`, nil)
		code, text := f.relay(t, []string{"sales@example.test"},
			"From: news@lists.example\r\nTo: announce@lists.example\r\n"+
				"List-Id: <announce.lists.example>\r\n")
		f.assertForwarded(t, code, text)
		if p := f.cls.single(t); !p.RecipientNotOwn {
			t.Errorf("recipient_not_own = false, want true for a list address")
		}
	})

	t.Run("alias in To joins the local principal's own addresses", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn, `{"verdict":"ham","score":0.1}`, nil)
		code, text := f.relay(t, []string{"alice@example.test", "sales@example.test"}, salesHeaders())
		f.assertForwarded(t, code, text)
		p := f.cls.single(t)
		if !slices.Equal(p.OwnAddresses, []string{"alice@example.test", "sales@example.test"}) {
			t.Errorf("own_addresses = %v, want alice and sales", p.OwnAddresses)
		}
		if p.RecipientNotOwn || !p.OwnAddressesComplete {
			t.Errorf("params = %+v, want recipient_not_own=false, own_addresses_complete=true", p)
		}
	})

	// The request of a mixed envelope is shown to the local principal in
	// the transparency record, so a blind-copied alias stays out of it.
	t.Run("blind-copied alias is not disclosed to the local principal", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn, `{"verdict":"ham","score":0.1}`, nil)
		code, text := f.relay(t, []string{"alice@example.test", "sales@example.test"},
			"From: customer@sender.test\r\nTo: alice@example.test\r\n")
		f.assertForwarded(t, code, text)
		if p := f.cls.single(t); !slices.Equal(p.OwnAddresses, []string{"alice@example.test"}) {
			t.Errorf("own_addresses = %v, want [alice@example.test]", p.OwnAddresses)
		}
	})

	t.Run("SRS bounce classified as spam is relayed", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn, spamVerdictJSON, nil)
		ctx := context.Background()
		secret, _, err := srs.Secrets(ctx, f.ha.Store.Meta(), strings.NewReader(strings.Repeat("k", 64)))
		if err != nil {
			t.Fatalf("srs.Secrets: %v", err)
		}
		rcpt := srs.Wrap(secret, f.ha.Clock.Now(), "bob", "sender.test") + "@example.test"
		cli, closeFn := f.dial(t)
		defer closeFn()
		mustOK(t, cli, 220)
		cli.send(t, "EHLO client.example.test")
		mustOK(t, cli, 250)
		code, text := transact(t, cli, "", []string{rcpt}, "From: mailer-daemon@external.example\r\n")
		if code != 250 {
			t.Fatalf("DATA reply = %q, want 250", text)
		}
		calls := f.q.Calls()
		if len(calls) != 1 || !slices.Equal(calls[0].Recipients, []string{"bob@sender.test"}) {
			t.Errorf("queue.Submit calls = %+v, want one relay to bob@sender.test", calls)
		}
	})

	t.Run("authenticated submission to the alias is forwarded", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), fixtureOpts{mode: protosmtp.SubmissionSTARTTLS}, spamVerdictJSON, nil)
		cli, closeFn := authPlainOnSubmission(t, f.fixture)
		defer closeFn()
		code, text := transact(t, cli, "alice@example.test", []string{"sales@example.test"},
			"From: alice@example.test\r\nTo: sales@example.test\r\n")
		f.assertForwarded(t, code, text)
		for _, c := range f.cls.calls {
			if slices.Contains(c.OwnAddresses, "sales@example.test") {
				t.Errorf("submission own_addresses = %v, want the alias absent", c.OwnAddresses)
			}
		}
	})
}
