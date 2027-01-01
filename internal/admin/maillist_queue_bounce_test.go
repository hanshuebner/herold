package admin

// Queued messages to the VERP bounce address of a hosted list (re #606),
// through a real queue, loopbackDeliverer and maillist.BounceProcessor.

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/maillist"
	"github.com/hanshuebner/herold/internal/queue"
	"github.com/hanshuebner/herold/internal/store"
)

// switchBounces is the real bounce processor with an injectable failure.
type switchBounces struct {
	next *maillist.BounceProcessor
	err  error
}

func (s *switchBounces) ProcessBounce(ctx context.Context, in maillist.BounceInput) (maillist.BounceResult, error) {
	if s.err != nil {
		return maillist.BounceResult{}, s.err
	}
	return s.next.ProcessBounce(ctx, in)
}

// list inserts a hosted list with one external member and returns the
// member's VERP bounce address.
func (f *aliasFixture) list(local string) (store.MailingListMember, string) {
	f.t.Helper()
	address := local + "@example.local"
	group, err := f.st.Meta().InsertPrincipal(f.ctx, store.Principal{
		Kind: store.PrincipalKindGroup, CanonicalEmail: address,
	})
	if err != nil {
		f.t.Fatalf("InsertPrincipal: %v", err)
	}
	ml, err := f.st.Meta().InsertMailingList(f.ctx, store.MailingList{
		PrincipalID: group.ID, PostingAddress: address, OwnerID: store.PrincipalID(f.apid),
	})
	if err != nil {
		f.t.Fatalf("InsertMailingList: %v", err)
	}
	addr := "member@example.net"
	member, err := f.st.Meta().AddMailingListMember(f.ctx, store.MailingListMember{
		ListID: ml.ID, ExternalAddress: &addr,
	})
	if err != nil {
		f.t.Fatalf("AddMailingListMember: %v", err)
	}
	bounce, err := maillist.VERPBounceAddress(f.signer, ml, member.ID)
	if err != nil {
		f.t.Fatalf("VERPBounceAddress: %v", err)
	}
	return member, bounce
}

// requireUnscored asserts the member's bounce state is untouched and
// nothing was sent or ingested.
func (f *aliasFixture) requireUnscored(member store.MailingListMember) {
	f.t.Helper()
	got, err := f.st.Meta().GetMailingListMember(f.ctx, member.ID)
	if err != nil {
		f.t.Fatalf("GetMailingListMember: %v", err)
	}
	if got.BounceScore != 0 || got.LastBounceAt != nil {
		f.t.Errorf("member scored: %v %v", got.BounceScore, got.LastBounceAt)
	}
	if reqs, _ := f.out.sent(); len(reqs) != 0 {
		f.t.Errorf("outbound = %+v, want none", reqs)
	}
	if ing := f.ing.ingested(); len(ing) != 0 {
		f.t.Errorf("ingest = %+v, want none", ing)
	}
}

// A token that does not verify for the named list, and a bounce address of
// an unknown list, fail permanently and score nobody.
func runListBounceInvalid(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, nil)
	member, bounce := f.list("news")
	_, other := f.list("other")
	_, otherToken, _ := strings.Cut(other, "+bounce-")
	otherToken, _, _ = strings.Cut(otherToken, "@")
	for name, rcpt := range map[string]string{
		"forged":        "news+bounce-forged@example.local",
		"other_list":    "news+bounce-" + otherToken + "@example.local",
		"altered":       strings.Replace(bounce, "+bounce-", "+bounce-A", 1),
		"unknown_list":  "nolist+bounce-forged@example.local",
		"without_token": "news+bounce@example.local",
	} {
		row := f.send(fromAlice(rcpt))
		if row.State != store.QueueStateFailed || !strings.Contains(row.LastError, "no such recipient") {
			t.Errorf("%s: row state = %s (%q), want failed: no such recipient", name, row.State, row.LastError)
		}
	}
	f.requireUnscored(member)
}

// An authenticated user's message with a valid token is consumed by the
// processor; without a delivery-status report it scores nobody, as over
// inbound SMTP.
func runListBounceNotAReport(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, nil)
	member, bounce := f.list("news")
	if row := f.send(fromAlice(bounce)); row.State != store.QueueStateDone {
		t.Fatalf("row state = %s (%q), want done", row.State, row.LastError)
	}
	f.requireUnscored(member)
}

type failingListLookup struct{ store.Metadata }

func (failingListLookup) GetMailingListByPostingAddress(context.Context, string) (store.MailingList, error) {
	return store.MailingList{}, errors.New("store unavailable")
}

func runListBounceTransientLookup(t *testing.T, st store.Store) {
	f := newAliasFixtureMeta(t, st, failingListLookup{st.Meta()}, nil)
	member, bounce := f.list("news")
	f.requireDeferred(f.send(fromAlice(bounce)), "store unavailable")
	f.requireUnscored(member)
}

// The production processor returns no error; this covers the deliverer's
// handling of the error its interface allows.
func runListBounceTransientProcessor(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, nil)
	member, bounce := f.list("news")
	f.bounces.err = errors.New("store unavailable")
	f.requireDeferred(f.send(fromAlice(bounce)), "store unavailable")
	f.requireUnscored(member)
}

type failingSigner struct{}

func (failingSigner) SignStream(context.Context, string, io.ReadSeeker) (io.Reader, error) {
	return nil, errors.New("no active DKIM key")
}

// originCase is one way a list copy fails.
type originCase struct {
	outcome *queue.DeliveryOutcome
	mod     func(*queue.Options)
	scored  bool
}

func exhaustRetries(o *queue.Options) { o.Retry = queue.RetryPolicy{Schedule: []time.Duration{}} }

var originCases = map[string]originCase{
	"remote_rejection": {
		outcome: &queue.DeliveryOutcome{Status: queue.DeliveryStatusPermanent, Code: 550, EnhancedCode: "5.1.1", RecipientRejected: true},
		scored:  true,
	},
	"local_permanent": {outcome: &queue.DeliveryOutcome{Status: queue.DeliveryStatusPermanent, Code: 550, Detail: "no MX"}},
	"retry_exhausted": {outcome: &queue.DeliveryOutcome{Status: queue.DeliveryStatusTransient, Detail: "connection refused"}, mod: exhaustRetries},
	"signer_failure":  {mod: func(o *queue.Options) { o.Signer = failingSigner{} }},
	"no_signer":       {mod: func(o *queue.Options) { o.Signer = nil }},
}

// A list copy that fails counts against the member only when the member's
// server rejected it; the queue's notice ends as done either way.
func runListBounceFailureOrigin(t *testing.T, st store.Store, c originCase) {
	var mods []func(*queue.Options)
	if c.mod != nil {
		mods = append(mods, c.mod)
	}
	f := newAliasFixtureMeta(t, st, st.Meta(), nil, mods...)
	f.out.outcome = c.outcome
	member, bounce := f.list("news")
	row := f.send(queue.Submission{
		MailFrom: bounce, Recipients: []string{"member@example.net"},
		Sign: true, SigningDomain: "example.local", DSNNotify: store.DSNNotifyFailure,
	})
	if row.State != store.QueueStateFailed {
		t.Fatalf("copy state = %s (%q), want failed", row.State, row.LastError)
	}
	var notice store.QueueItem
	if !loopbackQueueWaitFor(t, 10*time.Second, func() bool {
		// The queue polls on the fake clock.
		f.clk.Advance(time.Second)
		rows, _ := st.Meta().ListQueueItems(f.ctx, store.QueueFilter{})
		for _, r := range rows {
			if r.RcptTo == bounce {
				notice = r
			}
		}
		return notice.State == store.QueueStateDone
	}) {
		t.Fatalf("notice = %s (%q), want done", notice.State, notice.LastError)
	}
	got, err := st.Meta().GetMailingListMember(f.ctx, member.ID)
	if err != nil {
		t.Fatalf("GetMailingListMember: %v", err)
	}
	if scored := got.BounceScore > 0; scored != c.scored {
		t.Errorf("score = %v state = %v, want scored = %v", got.BounceScore, got.State, c.scored)
	}
}

func TestQueueListBounce(t *testing.T) {
	for name, run := range map[string]func(*testing.T, store.Store){
		"invalid":             runListBounceInvalid,
		"not_a_report":        runListBounceNotAReport,
		"transient_lookup":    runListBounceTransientLookup,
		"transient_processor": runListBounceTransientProcessor,
	} {
		t.Run(name, func(t *testing.T) {
			t.Run("sqlite", func(t *testing.T) { run(t, openSQLiteStore(t)) })
			t.Run("postgres", func(t *testing.T) { run(t, openPostgresStoreForLoopback(t)) })
		})
	}
	for name, c := range originCases {
		t.Run(name, func(t *testing.T) {
			t.Run("sqlite", func(t *testing.T) { runListBounceFailureOrigin(t, openSQLiteStore(t), c) })
			t.Run("postgres", func(t *testing.T) { runListBounceFailureOrigin(t, openPostgresStoreForLoopback(t), c) })
		})
	}
}
