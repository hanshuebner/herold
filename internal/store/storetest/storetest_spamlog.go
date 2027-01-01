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
		if err := m.InsertSpamLog(ctx, e, time.Time{}); err != nil {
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
		if err := m.InsertSpamLog(ctx, e, time.Time{}); err != nil {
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

func testSpamLog_MergeAndRetention(t *testing.T, s store.Store) {
	ctx := context.Background()
	m := s.Meta()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	add := func(at time.Time, verdict string, o store.SpamOutcome, msgID, rcpt string) {
		t.Helper()
		e := spamEntry(at, verdict, o, "a.test", rcpt)
		e.Source, e.MessageID = "loopback", msgID
		if err := m.InsertSpamLog(ctx, e, at.Add(-24*time.Hour)); err != nil {
			t.Fatalf("InsertSpamLog: %v", err)
		}
	}
	add(base, "ham", store.SpamOutcomeDelivered, "m1", "a@one.test")
	add(base.Add(time.Second), "spam", store.SpamOutcomeJunk, "m1", "b@one.test")
	add(base.Add(2*time.Second), "ham", store.SpamOutcomeDelivered, "m1", "c@one.test")
	// No Message-ID: never merged.
	add(base.Add(-100*24*time.Hour), "ham", store.SpamOutcomeDelivered, "", "a@one.test")
	add(base.Add(-100*24*time.Hour), "ham", store.SpamOutcomeDelivered, "", "a@one.test")

	got, err := m.ListSpamLog(ctx, store.SpamLogFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListSpamLog: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("records = %d, want 3", len(got))
	}
	if got[0].Outcome != store.SpamOutcomeJunk || got[0].Verdict != "spam" ||
		!slices.Equal(got[0].Recipients, []string{"a@one.test", "b@one.test", "c@one.test"}) {
		t.Errorf("merged record = %+v", got[0])
	}
	st, err := m.SpamLogStats(ctx, store.SpamStatsFilter{Since: base.Add(-time.Hour)})
	if err != nil {
		t.Fatalf("SpamLogStats: %v", err)
	}
	if len(st.TopRecipients) != 3 {
		t.Errorf("spam recipients after merge = %v, want all three", st.TopRecipients)
	}

	cutoff := base.Add(-90 * 24 * time.Hour)
	for _, want := range []int{1, 1, 0} {
		n, err := m.DeleteSpamLogBefore(ctx, cutoff, 1)
		if err != nil || n != want {
			t.Fatalf("DeleteSpamLogBefore = %d, %v; want %d", n, err, want)
		}
	}
	got, err = m.ListSpamLog(ctx, store.SpamLogFilter{Recipient: "a@one.test", Limit: 10})
	if err != nil || len(got) != 1 {
		t.Errorf("after retention: %d records for a@one.test, err %v; want 1", len(got), err)
	}
}
