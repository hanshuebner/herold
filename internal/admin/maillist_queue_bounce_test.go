package admin

// Queued messages to the VERP bounce address of a hosted list (re #606),
// through a real queue, loopbackDeliverer and maillist.BounceProcessor.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/maillist"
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

func runListBounceTransientProcessor(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, nil)
	member, bounce := f.list("news")
	f.bounces.err = errors.New("store unavailable")
	f.requireDeferred(f.send(fromAlice(bounce)), "store unavailable")
	f.requireUnscored(member)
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
}
