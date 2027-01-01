package storetest

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

func spamEntry(at time.Time, verdict string, outcome store.SpamOutcome, senderDomain string, rcpts ...string) store.SpamLogEntry {
	e := store.SpamLogEntry{
		At: at, Source: "smtp", Verdict: verdict, Outcome: outcome,
		Sender: "x@" + senderDomain, SenderDomain: senderDomain,
		Subject: "s", Recipients: rcpts,
	}
	if verdict != "unclassified" {
		score := 0.29
		e.Score = &score
	}
	return e
}

func testSpamLog_ListFilterScopePage(t *testing.T, s store.Store) {
	ctx := context.Background()
	m := s.Meta()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	entries := []store.SpamLogEntry{
		spamEntry(base, "spam", store.SpamOutcomeRefused, "bad.test", "a@one.test", "b@two.test"),
		spamEntry(base, "ham", store.SpamOutcomeDelivered, "good.test", "a@one.test"),
		spamEntry(base.Add(time.Hour), "spam", store.SpamOutcomeJunk, "bad.test", "b@two.test"),
		spamEntry(base.Add(2*time.Hour), "unclassified", store.SpamOutcomeNotClassified, "good.test", "c@one.test"),
	}
	for i, e := range entries {
		e.Subject = fmt.Sprint(i)
		if err := m.InsertSpamLog(ctx, e); err != nil {
			t.Fatalf("InsertSpamLog: %v", err)
		}
	}
	list := func(f store.SpamLogFilter) []string {
		t.Helper()
		if f.Limit == 0 {
			f.Limit = 100
		}
		got, err := m.ListSpamLog(ctx, f)
		if err != nil {
			t.Fatalf("ListSpamLog(%+v): %v", f, err)
		}
		var subjects []string
		for _, e := range got {
			subjects = append(subjects, e.Subject)
		}
		return subjects
	}
	for _, tc := range []struct {
		name string
		f    store.SpamLogFilter
		want []string
	}{
		{"all, newest first, ties by id", store.SpamLogFilter{}, []string{"3", "2", "1", "0"}},
		{"outcome", store.SpamLogFilter{Outcome: store.SpamOutcomeJunk}, []string{"2"}},
		{"verdict", store.SpamLogFilter{Verdict: "spam"}, []string{"2", "0"}},
		{"sender domain", store.SpamLogFilter{SenderDomain: "BAD.test"}, []string{"2", "0"}},
		{"recipient", store.SpamLogFilter{Recipient: "A@one.test"}, []string{"1", "0"}},
		{"recipient domain", store.SpamLogFilter{Recipient: "@one.test"}, []string{"3", "1", "0"}},
		{"since", store.SpamLogFilter{Since: base.Add(time.Hour)}, []string{"3", "2"}},
		{"domain scope", store.SpamLogFilter{Domains: []string{"two.test"}}, []string{"2", "0"}},
		{"scope hides a foreign recipient", store.SpamLogFilter{Domains: []string{"two.test"}, Recipient: "a@one.test"}, nil},
		{"scope hides a foreign domain", store.SpamLogFilter{Domains: []string{"two.test"}, Recipient: "@one.test"}, nil},
		{"empty scope", store.SpamLogFilter{Domains: []string{}}, nil},
	} {
		if got := list(tc.f); !slices.Equal(got, tc.want) {
			t.Errorf("%s: subjects = %v, want %v", tc.name, got, tc.want)
		}
	}
	scoped, err := m.ListSpamLog(ctx, store.SpamLogFilter{Domains: []string{"two.test"}, Limit: 10})
	if err != nil {
		t.Fatalf("ListSpamLog: %v", err)
	}
	if !slices.Equal(scoped[1].Recipients, []string{"b@two.test"}) {
		t.Errorf("scoped recipients = %v, want only the managed domain's", scoped[1].Recipients)
	}
	// Keyset paging, with and without a recipient filter.
	for _, rcpt := range []string{"", "a@one.test"} {
		var seen []string
		f := store.SpamLogFilter{Recipient: rcpt, Limit: 1}
		for {
			page, err := m.ListSpamLog(ctx, f)
			if err != nil {
				t.Fatalf("ListSpamLog: %v", err)
			}
			if len(page) == 0 {
				break
			}
			seen = append(seen, page[0].Subject)
			f.BeforeAt, f.BeforeID = page[0].At, page[0].ID
		}
		if want := list(store.SpamLogFilter{Recipient: rcpt}); !slices.Equal(seen, want) {
			t.Errorf("paging (recipient %q) = %v, want %v", rcpt, seen, want)
		}
	}
}

func testSpamLog_Stats(t *testing.T, s store.Store) {
	ctx := context.Background()
	m := s.Meta()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	for _, e := range []store.SpamLogEntry{
		spamEntry(base, "spam", store.SpamOutcomeRefused, "bad.test", "a@one.test", "b@two.test"),
		spamEntry(base.Add(time.Minute), "spam", store.SpamOutcomeRefused, "bad.test", "a@one.test"),
		spamEntry(base.Add(time.Hour), "ham", store.SpamOutcomeDelivered, "good.test", "b@two.test"),
		spamEntry(base.Add(-48*time.Hour), "spam", store.SpamOutcomeJunk, "old.test", "a@one.test"),
	} {
		if err := m.InsertSpamLog(ctx, e); err != nil {
			t.Fatalf("InsertSpamLog: %v", err)
		}
	}
	st, err := m.SpamLogStats(ctx, store.SpamStatsFilter{Since: base.Add(-time.Hour)})
	if err != nil {
		t.Fatalf("SpamLogStats: %v", err)
	}
	counts := map[string]int{}
	for _, b := range st.Buckets {
		counts[b.Start.UTC().Format("15:04")+" "+string(b.Outcome)] += b.Count
	}
	if len(counts) != 2 || counts["12:00 refused"] != 2 || counts["13:00 delivered"] != 1 {
		t.Errorf("buckets = %v", counts)
	}
	if !slices.Equal(st.TopSenderDomains, []store.SpamNameCount{{Name: "bad.test", Count: 2}}) {
		t.Errorf("sender domains = %v", st.TopSenderDomains)
	}
	if !slices.Equal(st.TopRecipients, []store.SpamNameCount{{Name: "a@one.test", Count: 2}, {Name: "b@two.test", Count: 1}}) {
		t.Errorf("recipients = %v", st.TopRecipients)
	}
	if !slices.Equal(st.Scores, []store.SpamScoreCount{{Hundredths: 29, Count: 2}}) {
		t.Errorf("scores = %v", st.Scores)
	}
	scoped, err := m.SpamLogStats(ctx, store.SpamStatsFilter{Since: base.Add(-time.Hour), Domains: []string{"two.test"}})
	if err != nil {
		t.Fatalf("SpamLogStats: %v", err)
	}
	if !slices.Equal(scoped.TopRecipients, []store.SpamNameCount{{Name: "b@two.test", Count: 1}}) ||
		!slices.Equal(scoped.Scores, []store.SpamScoreCount{{Hundredths: 29, Count: 1}}) {
		t.Errorf("scoped stats = %+v", scoped)
	}
	none, err := m.SpamLogStats(ctx, store.SpamStatsFilter{Since: base.Add(-time.Hour), Domains: []string{}})
	if err != nil || len(none.Buckets)+len(none.TopRecipients)+len(none.Scores) != 0 {
		t.Errorf("empty scope stats = %+v, err %v", none, err)
	}
}

func testSpamLog_Retention(t *testing.T, s store.Store) {
	ctx := context.Background()
	m := s.Meta()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	for _, at := range []time.Time{base, base.Add(-100 * 24 * time.Hour), base.Add(-100 * 24 * time.Hour)} {
		if err := m.InsertSpamLog(ctx, spamEntry(at, "ham", store.SpamOutcomeDelivered, "a.test", "a@one.test")); err != nil {
			t.Fatalf("InsertSpamLog: %v", err)
		}
	}
	cutoff := base.Add(-90 * 24 * time.Hour)
	for _, want := range []int{1, 1, 0} {
		n, err := m.DeleteSpamLogBefore(ctx, cutoff, 1)
		if err != nil || n != want {
			t.Fatalf("DeleteSpamLogBefore = %d, %v; want %d", n, err, want)
		}
	}
	got, err := m.ListSpamLog(ctx, store.SpamLogFilter{Recipient: "a@one.test", Limit: 10})
	if err != nil || len(got) != 1 {
		t.Errorf("after retention: %d records for a@one.test, err %v; want 1", len(got), err)
	}
}

// Rows of sent mail and of local copies are left out of every read.
func testSpamLog_ReceivedOnly(t *testing.T, s store.Store) {
	ctx := context.Background()
	m := s.Meta()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	for i, source := range []string{"smtp", "submission", "loopback", "imap-import"} {
		e := spamEntry(base.Add(time.Duration(i)*time.Minute), "spam", store.SpamOutcomeJunk,
			source+".test", "a@one.test")
		e.Source = source
		if err := m.InsertSpamLog(ctx, e); err != nil {
			t.Fatalf("InsertSpamLog: %v", err)
		}
	}
	for _, f := range []store.SpamLogFilter{
		{}, {Recipient: "a@one.test"}, {Recipient: "@one.test", Domains: []string{"one.test"}},
	} {
		f.Limit = 10
		got, err := m.ListSpamLog(ctx, f)
		if err != nil {
			t.Fatalf("ListSpamLog: %v", err)
		}
		var sources []string
		for _, e := range got {
			sources = append(sources, e.Source)
		}
		if !slices.Equal(sources, []string{"imap-import", "smtp"}) {
			t.Errorf("ListSpamLog(%+v) sources = %v", f, sources)
		}
	}
	st, err := m.SpamLogStats(ctx, store.SpamStatsFilter{Since: base.Add(-time.Hour)})
	if err != nil {
		t.Fatalf("SpamLogStats: %v", err)
	}
	total := 0
	for _, b := range st.Buckets {
		total += b.Count
	}
	if total != 2 || len(st.TopSenderDomains) != 2 ||
		!slices.Equal(st.TopRecipients, []store.SpamNameCount{{Name: "a@one.test", Count: 2}}) ||
		!slices.Equal(st.Scores, []store.SpamScoreCount{{Hundredths: 29, Count: 2}}) {
		t.Errorf("stats = %+v", st)
	}
}

// A delivery despite a spam verdict reads as its own outcome, with the
// rule or the cause that made it.
func testSpamLog_DeliveredSpam(t *testing.T, s store.Store) {
	ctx := context.Background()
	m := s.Meta()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	add := func(at time.Time, verdict, rule string, cause store.SpamDeliveryCause) {
		t.Helper()
		e := spamEntry(at, verdict, store.SpamOutcomeDelivered, "a.test", "a@one.test")
		e.Subject, e.DeliveryOverride, e.DeliveryCause = verdict+rule+string(cause), rule, cause
		if err := m.InsertSpamLog(ctx, e); err != nil {
			t.Fatalf("InsertSpamLog: %v", err)
		}
	}
	add(base, "ham", "", "")
	add(base.Add(time.Minute), "spam", "Newsletter", "")
	add(base.Add(2*time.Minute), "spam", "", store.SpamCauseMailingList)

	got, err := m.ListSpamLog(ctx, store.SpamLogFilter{Outcome: store.SpamOutcomeDeliveredSpam, Limit: 10})
	if err != nil || len(got) != 2 {
		t.Fatalf("delivered despite spam = %+v, %v; want 2", got, err)
	}
	if got[0].Outcome != store.SpamOutcomeDeliveredSpam || got[0].DeliveryCause != store.SpamCauseMailingList ||
		got[0].DeliveryOverride != "" {
		t.Errorf("list record = %+v", got[0])
	}
	if got[1].DeliveryOverride != "Newsletter" || got[1].DeliveryCause != "" {
		t.Errorf("rule record = %+v", got[1])
	}
	got, err = m.ListSpamLog(ctx, store.SpamLogFilter{Outcome: store.SpamOutcomeDelivered, Limit: 10})
	if err != nil || len(got) != 1 || got[0].Verdict != "ham" {
		t.Errorf("delivered = %+v, %v; want the ham record", got, err)
	}
	st, err := m.SpamLogStats(ctx, store.SpamStatsFilter{Since: base.Add(-time.Hour)})
	if err != nil {
		t.Fatalf("SpamLogStats: %v", err)
	}
	counts := map[store.SpamOutcome]int{}
	for _, b := range st.Buckets {
		counts[b.Outcome] += b.Count
	}
	if counts[store.SpamOutcomeDelivered] != 1 || counts[store.SpamOutcomeDeliveredSpam] != 2 {
		t.Errorf("counts = %v", counts)
	}
}
