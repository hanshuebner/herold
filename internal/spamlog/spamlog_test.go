package spamlog_test

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/spam"
	"github.com/hanshuebner/herold/internal/spamlog"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storesqlite/sqlitetest"
)

func TestOutcome(t *testing.T) {
	all := spamlog.Delivery{Junk: true, Delivered: true, Forwarded: true}
	for _, tc := range []struct {
		d    spamlog.Delivery
		v    spam.Verdict
		want store.SpamOutcome
	}{
		{all, spam.Unclassified, store.SpamOutcomeNotClassified},
		{spamlog.Delivery{Refused: true}, spam.Spam, store.SpamOutcomeRefused},
		{all, spam.Spam, store.SpamOutcomeJunk},
		{spamlog.Delivery{Delivered: true, Forwarded: true}, spam.Ham, store.SpamOutcomeDelivered},
		{spamlog.Delivery{Forwarded: true}, spam.Ham, store.SpamOutcomeForwarded},
		{spamlog.Delivery{}, spam.Suspect, store.SpamOutcomeDiscarded},
	} {
		if got := tc.d.Outcome(tc.v); got != tc.want {
			t.Errorf("Outcome(%+v, %s) = %s, want %s", tc.d, tc.v, got, tc.want)
		}
	}
}

func TestEntry_DeliveryCause(t *testing.T) {
	var d spamlog.Delivery
	d.AddCause(store.SpamCauseFilter)
	d.AddCause(store.SpamCauseWebhook)
	d.AddCause("")
	for _, tc := range []struct {
		verdict spam.Verdict
		rule    string
		want    store.SpamDeliveryCause
	}{
		{spam.Spam, "", store.SpamCauseWebhook},
		{spam.Spam, "Newsletter", ""},
		{spam.Ham, "", ""},
	} {
		e := spamlog.Entry(spamlog.Message{
			Class:    spam.Classification{Verdict: tc.verdict, DeliveryOverride: tc.rule},
			Delivery: d,
		}, time.Unix(1, 0))
		if e.DeliveryCause != tc.want {
			t.Errorf("cause(%s, %q) = %q, want %q", tc.verdict, tc.rule, e.DeliveryCause, tc.want)
		}
	}
}

func TestEntry_SanitisesAndCaps(t *testing.T) {
	var msg mailparse.Message
	msg.Envelope.Subject = "a\x00b\xff" + strings.Repeat("c", 600)
	e := spamlog.Entry(spamlog.Message{
		Class:      spam.Classification{Verdict: spam.Unclassified, Score: -1},
		Parsed:     msg,
		MailFrom:   "Bounce@Example.TEST",
		Recipients: []string{"A@x.test", "a@x.test"},
	}, time.Unix(1, 0))
	if !strings.HasPrefix(e.Subject, "ab?c") || len([]rune(e.Subject)) != 500 {
		t.Errorf("subject = %q (%d runes)", e.Subject[:8], len([]rune(e.Subject)))
	}
	if e.Sender != "bounce@example.test" || e.SenderDomain != "example.test" || e.Score != nil || len(e.Recipients) != 1 {
		t.Errorf("entry = %+v", e)
	}
}

func TestRecord_SentMailWritesNothing(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	st := sqlitetest.Open(t, clock.NewFake(now))
	var msg mailparse.Message
	msg.Envelope.MessageID = "m1"
	for _, source := range []string{"submission", "loopback", "smtp"} {
		spamlog.Record(ctx, st.Meta(), slog.New(slog.DiscardHandler), now, spamlog.Message{
			Source: source, Class: spam.Classification{Verdict: spam.Ham},
			Delivery: spamlog.Delivery{Delivered: true}, Parsed: msg, Recipients: []string{"a@x.test"},
		})
	}
	// DeleteSpamLogBefore counts rows of every source.
	n, err := st.Meta().DeleteSpamLogBefore(ctx, now.Add(time.Hour), 10)
	if err != nil || n != 1 {
		t.Errorf("rows written = %d, %v; want 1", n, err)
	}
}

func TestWorker_RemovesExpiredRecords(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFake(now)
	st := sqlitetest.Open(t, clk)
	for _, age := range []int{0, 29, 31, 89, 91} {
		if err := st.Meta().InsertSpamLog(ctx, store.SpamLogEntry{
			At: now.AddDate(0, 0, -age), Outcome: store.SpamOutcomeDelivered,
			Verdict: "ham", Recipients: []string{"a@x.test"},
		}); err != nil {
			t.Fatalf("InsertSpamLog: %v", err)
		}
	}
	for _, tc := range []struct{ days, removed int }{{0, 1}, {30, 2}} {
		n, err := spamlog.NewWorker(spamlog.Options{Store: st, Clock: clk, RetentionDays: tc.days}).Tick(ctx)
		if err != nil || n != tc.removed {
			t.Errorf("Tick(retention %d) = %d, %v; want %d", tc.days, n, err, tc.removed)
		}
	}
}
