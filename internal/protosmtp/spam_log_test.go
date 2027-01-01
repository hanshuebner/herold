package protosmtp_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/protosmtp"
	"github.com/hanshuebner/herold/internal/sieve"
	"github.com/hanshuebner/herold/internal/store"
)

// Tests for re #626: every classified transaction leaves one spam-log
// record with the outcome that happened.

// failingSpamLogStore fails every spam-log write.
type failingSpamLogStore struct{ store.Store }

func (s failingSpamLogStore) Meta() store.Metadata { return failingSpamLogMeta{s.Store.Meta()} }

type failingSpamLogMeta struct{ store.Metadata }

func (failingSpamLogMeta) InsertSpamLog(context.Context, store.SpamLogEntry) error {
	return errors.New("spam log unavailable")
}

func spamLog(t *testing.T, f *extSpamFixture) []store.SpamLogEntry {
	t.Helper()
	got, err := f.ha.Store.Meta().ListSpamLog(context.Background(), store.SpamLogFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListSpamLog: %v", err)
	}
	return got
}

// relayQuit runs one transaction and QUITs: the record is written before
// the session reads the QUIT.
func relayQuit(t *testing.T, f *extSpamFixture, rcpts []string, headers string) int {
	t.Helper()
	cli, closeFn := f.dial(t)
	defer closeFn()
	mustOK(t, cli, 220)
	cli.send(t, "EHLO client.example.test")
	mustOK(t, cli, 250)
	code, _ := transact(t, cli, "customer@sender.test", rcpts, headers)
	cli.send(t, "QUIT")
	mustOK(t, cli, 221)
	return code
}

func TestSpamLog_Delivery_SQLite(t *testing.T) { testSpamLogDelivery(t, newSQLiteStoreFactory) }

func TestSpamLog_Delivery_Postgres(t *testing.T) { testSpamLogDelivery(t, newPGStoreFactory) }

func testSpamLogDelivery(t *testing.T, factory func(*testing.T) store.Store) {
	relayIn := fixtureOpts{mode: protosmtp.RelayIn}
	both := []string{"sales@example.test", "alice@example.test"}
	headers := "From: Customer <Customer@Sender.test>\r\nTo: sales@example.test\r\n" +
		"Message-ID: <spam-log-1@sender.test>\r\n"

	for _, tc := range []struct {
		name    string
		rcpts   []string
		verdict string
		err     error
		code    int
		outcome store.SpamOutcome
		sieve   string
		cause   store.SpamDeliveryCause
	}{
		{name: "ham forwarded", rcpts: []string{"sales@example.test"}, verdict: `{"verdict":"ham","score":0.1}`,
			code: 250, outcome: store.SpamOutcomeForwarded},
		{name: "spam refused", rcpts: []string{"sales@example.test"}, verdict: spamVerdictJSON,
			code: 550, outcome: store.SpamOutcomeRefused},
		{name: "spam partly forwarded partly junk", rcpts: both, verdict: spamVerdictJSON,
			code: 250, outcome: store.SpamOutcomeJunk},
		{name: "ham to two recipients", rcpts: both, verdict: `{"verdict":"ham","score":0.1}`,
			code: 250, outcome: store.SpamOutcomeDelivered},
		{name: "classifier failure", rcpts: []string{"alice@example.test"}, err: errors.New("boom"),
			code: 250, outcome: store.SpamOutcomeNotClassified},
		{name: "sieve discard", rcpts: []string{"alice@example.test"}, verdict: spamVerdictJSON,
			code: 250, outcome: store.SpamOutcomeDiscarded, sieve: "discard;\r\n"},
		{name: "sieve keep of spam", rcpts: []string{"alice@example.test"}, verdict: spamVerdictJSON,
			code: 250, outcome: store.SpamOutcomeDeliveredSpam, cause: store.SpamCauseFilter, sieve: "keep;\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newExtSpamFixture(t, factory(t), relayIn, tc.verdict, tc.err)
			if tc.sieve != "" {
				if err := f.ha.Store.Meta().SetSieveScript(context.Background(), f.principal, tc.sieve); err != nil {
					t.Fatalf("SetSieveScript: %v", err)
				}
			}
			if code := relayQuit(t, f, tc.rcpts, headers); code != tc.code {
				t.Fatalf("DATA reply = %d, want %d", code, tc.code)
			}
			got := spamLog(t, f)
			if len(got) != 1 {
				t.Fatalf("records = %d, want 1: %+v", len(got), got)
			}
			e := got[0]
			want := slices.Clone(tc.rcpts)
			slices.Sort(want)
			if e.DeliveryCause != tc.cause {
				t.Errorf("cause = %q, want %q", e.DeliveryCause, tc.cause)
			}
			if e.Outcome != tc.outcome || e.Source != "smtp" || e.Sender != "customer@sender.test" ||
				e.SenderDomain != "sender.test" || e.Subject != "offer" || !slices.Equal(e.Recipients, want) {
				t.Errorf("record = %+v, want outcome %s recipients %v", e, tc.outcome, want)
			}
		})
	}

	t.Run("never-spam rule", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn, spamVerdictJSON, nil)
		ctx := context.Background()
		rule, err := f.ha.Store.Meta().InsertManagedRule(ctx, store.ManagedRule{
			PrincipalID: f.principal, Name: "Trusted senders", Enabled: true,
			Conditions: []store.RuleCondition{{Field: "from", Op: "contains", Value: "@sender.test"}},
			Actions:    []store.RuleAction{{Kind: "never-spam"}},
		})
		if err != nil {
			t.Fatalf("InsertManagedRule: %v", err)
		}
		preamble, err := sieve.CompileRules([]store.ManagedRule{rule})
		if err != nil {
			t.Fatalf("CompileRules: %v", err)
		}
		if err := f.ha.Store.Meta().SetSieveScript(ctx, f.principal, sieve.EffectiveScript(preamble, "")); err != nil {
			t.Fatalf("SetSieveScript: %v", err)
		}
		relayQuit(t, f, []string{"alice@example.test"}, headers)
		got := spamLog(t, f)
		if len(got) != 1 || got[0].Outcome != store.SpamOutcomeDeliveredSpam || got[0].DeliveryCause != "" ||
			!strings.Contains(got[0].DeliveryOverride, "Trusted senders") {
			t.Errorf("records = %+v, want delivered despite spam naming the rule", got)
		}
	})

	t.Run("no classifier configured records nothing", func(t *testing.T) {
		fo := relayIn
		fo.noSpamPlugin = true
		f := newExtSpamFixture(t, factory(t), fo, spamVerdictJSON, nil)
		relayQuit(t, f, both, headers)
		if got := spamLog(t, f); len(got) != 0 {
			t.Errorf("records = %+v, want none", got)
		}
	})

	t.Run("a failing write leaves delivery and refusal unchanged", func(t *testing.T) {
		f := newExtSpamFixture(t, failingSpamLogStore{factory(t)}, relayIn, spamVerdictJSON, nil)
		if code := relayQuit(t, f, []string{"alice@example.test"}, headers); code != 250 {
			t.Fatalf("DATA reply = %d, want 250", code)
		}
		if n := junkCount(t, f); n != 1 {
			t.Errorf("Junk messages = %d, want 1", n)
		}
		if code := relayQuit(t, f, []string{"sales@example.test"}, headers); code != 550 {
			t.Errorf("DATA reply = %d, want 550", code)
		}
	})
}
