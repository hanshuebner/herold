package admin

// Lists that are members of other lists (re #609), driven through
// admin.StartServer on both backends.

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/maillist"
	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/queue"
	"github.com/hanshuebner/herold/internal/store"
)

const (
	nestedExternal = "second@example.net"
	bothExternal   = "both@example.net"
)

// wantCopies checks how many messages the smart host took per recipient.
func (h *listPostHarness) wantCopies(t *testing.T, want map[string]int) {
	t.Helper()
	for rcpt, n := range want {
		if got := len(h.sinkCopies(rcpt)); got != n {
			t.Errorf("copies to %s = %d, want %d", rcpt, got, n)
		}
	}
}

// post sends a message to rcpt over SMTP or a submission route and waits
// for the queue.
func (h *listPostHarness) post(t *testing.T, route, rcpt string) {
	t.Helper()
	if route == "smtp" {
		msg := strings.TrimSuffix(h.message(rcpt, route), "\r\n")
		if r := srsSMTPSend(t, h.smtpAddr, "poster@example.org", rcpt, msg); r != "" {
			t.Fatalf("post refused: %s", r)
		}
	} else {
		h.submit(t, route, rcpt)
	}
	h.settle(t)
}

// approve approves the one pending held post of ml and waits for the queue.
func (h *listPostHarness) approve(t *testing.T, ml store.MailingList) {
	t.Helper()
	ctx := context.Background()
	held, err := h.st.Meta().ListMailingListHeldPosts(ctx, store.MailingListHeldPostFilter{
		ListID: ml.ID, Status: store.MailingListHeldPostPending,
	})
	if err != nil || len(held) != 1 {
		t.Fatalf("pending posts of %s = %d (%v), want 1", ml.PostingAddress, len(held), err)
	}
	q := queue.New(queue.Options{Store: h.st, Logger: discardLogger(), Clock: clock.NewReal(), Hostname: "mx.test.local"})
	exp := maillist.NewExpander(h.st.Meta(), q, nil, clock.NewReal(), discardLogger())
	exp.Blobs = h.st.Blobs()
	if _, err := exp.ApproveHeldPost(ctx, held[0].ID, h.bob); err != nil {
		t.Fatalf("ApproveHeldPost: %v", err)
	}
	h.settle(t)
}

// A post reaches the external and local members of a nested list on every
// route into the outer list.
func TestMailingListNested_Delivered(t *testing.T) {
	for _, route := range []string{"smtp", "jmap", "send_api"} {
		t.Run(route, func(t *testing.T) {
			forListPostBackends(t, func(t *testing.T, backend string) {
				h := startListPostServer(t, backend)
				inner := h.addList(t, "dev", h.bob, store.MailingListPostingOpen, nestedExternal, h.addr("bob"))
				outer := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal, inner.PostingAddress)
				h.post(t, route, outer.PostingAddress)
				h.wantCopies(t, map[string]int{listPostExternal: 1, nestedExternal: 1})
				if c := h.sinkCopies(nestedExternal); len(c) == 1 &&
					(!strings.HasPrefix(c[0].from, "dev+bounce-") ||
						!strings.Contains(c[0].data, "List-Post: <mailto:"+inner.PostingAddress+">")) {
					t.Errorf("nested copy: from %q, want the nested list's return path and headers", c[0].from)
				}
				if n := len(h.mail(t, h.bob)); n != 1 {
					t.Errorf("local nested member messages = %d, want 1", n)
				}
				for _, ml := range []store.MailingList{outer, inner} {
					if n := len(h.mail(t, ml.PrincipalID)); n != 0 {
						t.Errorf("%s group principal messages = %d, want 0", ml.PostingAddress, n)
					}
				}
			})
		})
	}
}

// Two lists that contain each other deliver one copy to each member, also
// to an address on both.
func TestMailingListNested_Mutual(t *testing.T) {
	for _, route := range []string{"smtp", "jmap", "send_api"} {
		t.Run(route, func(t *testing.T) {
			forListPostBackends(t, func(t *testing.T, backend string) {
				h := startListPostServer(t, backend)
				h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal, bothExternal, h.addr("other"))
				h.addList(t, "other", h.bob, store.MailingListPostingOpen, nestedExternal, bothExternal, h.addr("news"), h.addr("bob"))
				h.post(t, route, h.addr("news"))
				h.wantCopies(t, map[string]int{listPostExternal: 1, nestedExternal: 1, bothExternal: 1})
				if n := len(h.mail(t, h.bob)); n != 1 {
					t.Errorf("local member messages = %d, want 1", n)
				}
			})
		})
	}
}

// A chain of lists is followed down to the depth limit.
func TestMailingListNested_DepthLimit(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		const chain = 12
		want := map[string]int{}
		for i := chain; i >= 1; i-- {
			external := fmt.Sprintf("m%d@example.net", i)
			members := []string{external}
			if i < chain {
				members = append(members, h.addr(fmt.Sprintf("l%d", i+1)))
			}
			h.addList(t, fmt.Sprintf("l%d", i), h.bob, store.MailingListPostingOpen, members...)
			want[external] = 0
			if i <= maillist.MaxNestingDepth {
				want[external] = 1
			}
		}
		h.post(t, "send_api", h.addr("l1"))
		h.wantCopies(t, want)
	})
}

// The nested list's own posting policy judges the poster; a submitter it
// refuses gets a failure notice.
func TestMailingListNested_PolicyOfNestedList(t *testing.T) {
	for _, route := range []string{"jmap", "send_api"} {
		t.Run(route+"/refused", func(t *testing.T) {
			forListPostBackends(t, func(t *testing.T, backend string) {
				h := startListPostServer(t, backend)
				inner := h.addList(t, "dev", h.bob, store.MailingListPostingMembersOnly, nestedExternal)
				outer := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal, inner.PostingAddress)
				h.post(t, route, outer.PostingAddress)
				h.wantCopies(t, map[string]int{listPostExternal: 1, nestedExternal: 0})
				notices := h.mail(t, h.pid)
				if len(notices) == 1 {
					t.Logf("failure notice:\n%s", notices[0])
				}
				if len(notices) != 1 || !strings.Contains(notices[0], "posting policy of "+inner.PostingAddress) {
					t.Errorf("sender messages = %q, want one notice naming the nested list", notices)
				}
			})
		})
		t.Run(route+"/admitted", func(t *testing.T) {
			forListPostBackends(t, func(t *testing.T, backend string) {
				h := startListPostServer(t, backend)
				inner := h.addList(t, "dev", h.bob, store.MailingListPostingMembersOnly, nestedExternal, h.addr("alice"))
				outer := h.addList(t, "news", h.bob, store.MailingListPostingOpen, inner.PostingAddress)
				h.post(t, route, outer.PostingAddress)
				h.wantCopies(t, map[string]int{nestedExternal: 1})
			})
		})
	}
}

// A moderated nested list holds the post; its approval delivers to its
// members and leaves the outer list's members alone.
func TestMailingListNested_ModeratedNestedList(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		inner := h.addList(t, "dev", h.bob, store.MailingListPostingModerated, nestedExternal, h.addr("news"))
		h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal, inner.PostingAddress)
		h.post(t, "send_api", h.addr("news"))
		h.wantCopies(t, map[string]int{listPostExternal: 1, nestedExternal: 0})
		h.approve(t, inner)
		h.wantCopies(t, map[string]int{listPostExternal: 1, nestedExternal: 1})
	})
}

// Approving a post of a moderated outer list keeps the poster's identity
// for the policy of the nested list.
func TestMailingListNested_ApprovalKeepsPoster(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		inner := h.addList(t, "dev", h.bob, store.MailingListPostingMembersOnly, nestedExternal, h.addr("alice"))
		outer := h.addList(t, "news", h.bob, store.MailingListPostingModerated, listPostExternal, inner.PostingAddress)
		h.post(t, "jmap", outer.PostingAddress)
		h.wantCopies(t, map[string]int{listPostExternal: 0, nestedExternal: 0})
		h.approve(t, outer)
		h.wantCopies(t, map[string]int{listPostExternal: 1, nestedExternal: 1})
	})
}

// A nested list member whose Sieve script redirects to the outer list does
// not loop.
func TestMailingListNested_SieveRedirect(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		inner := h.addList(t, "dev", h.bob, store.MailingListPostingOpen, nestedExternal, h.addr("bob"))
		outer := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal, inner.PostingAddress)
		if err := h.st.Meta().SetSieveScript(context.Background(), h.bob,
			`redirect "`+outer.PostingAddress+`";`); err != nil {
			t.Fatalf("SetSieveScript: %v", err)
		}
		h.post(t, "send_api", outer.PostingAddress)
		h.wantCopies(t, map[string]int{listPostExternal: 1, nestedExternal: 1})
	})
}

// A redelivered post submits each nested member's copy once.
func TestMailingListNested_RetrySubmitsOnce(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		inner := h.addList(t, "dev", h.bob, store.MailingListPostingOpen, nestedExternal)
		outer := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal, inner.PostingAddress)
		q := queue.New(queue.Options{Store: h.st, Logger: discardLogger(), Clock: clock.NewReal(), Hostname: "mx.test.local"})
		exp := maillist.NewExpander(h.st.Meta(), q, nil, clock.NewReal(), discardLogger())
		raw := []byte(h.message(outer.PostingAddress, "nested-retry"))
		msg, err := mailparse.Parse(bytes.NewReader(raw), mailparse.NewParseOptions())
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		for range 2 {
			if _, err := exp.Expand(context.Background(), maillist.ExpandInput{
				List: outer, Parsed: msg, Raw: raw, IdempotencyPrefix: "mlist-post-env-3",
			}); err != nil {
				t.Fatalf("Expand: %v", err)
			}
		}
		h.settle(t)
		h.wantCopies(t, map[string]int{listPostExternal: 1, nestedExternal: 1})
	})
}

// A relayed post that a nested list refuses ends without a notice, as the
// envelope sender is unverified.
func TestMailingListNested_RelayedRefusalSendsNoNotice(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		inner := h.addList(t, "dev", h.bob, store.MailingListPostingMembersOnly, nestedExternal)
		outer := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal, inner.PostingAddress)
		if _, err := h.st.Meta().InsertAlias(context.Background(), store.Alias{
			LocalPart: "staff", Domain: h.domain, TargetAddress: outer.PostingAddress,
		}); err != nil {
			t.Fatalf("InsertAlias: %v", err)
		}
		h.post(t, "smtp", h.addr("staff"))
		h.wantCopies(t, map[string]int{listPostExternal: 1, nestedExternal: 0, "poster@example.org": 0})
		for _, r := range h.settle(t) {
			if r.MailFrom == "" {
				t.Errorf("failure notice queued: %+v", r)
			}
		}
	})
}

// An address that has the post from the outer list gets no second copy
// when a moderated nested list's post is approved. A member suspended
// in the outer list gets its copy through the nested list.
func TestMailingListNested_SharedMember(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		const nomail = "quiet@example.net"
		inner := h.addList(t, "dev", h.bob, store.MailingListPostingModerated, bothExternal, nomail)
		outer := h.addList(t, "news", h.bob, store.MailingListPostingOpen, bothExternal, inner.PostingAddress)
		quiet := nomail
		if _, err := h.st.Meta().AddMailingListMember(context.Background(), store.MailingListMember{
			ListID: outer.ID, ExternalAddress: &quiet,
			State: store.MailingListMemberSuspended, DeliveryMode: store.MailingListDeliveryEach,
		}); err != nil {
			t.Fatalf("AddMailingListMember: %v", err)
		}
		h.post(t, "send_api", outer.PostingAddress)
		h.wantCopies(t, map[string]int{bothExternal: 1, nomail: 0})
		h.approve(t, inner)
		h.wantCopies(t, map[string]int{bothExternal: 1, nomail: 1})
	})
}

// A redelivered post is held once by a moderated nested list, also after
// the held post was decided.
func TestMailingListNested_RetryHoldsOnce(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ctx := context.Background()
		inner := h.addList(t, "dev", h.bob, store.MailingListPostingModerated, nestedExternal)
		outer := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal, inner.PostingAddress)
		q := queue.New(queue.Options{Store: h.st, Logger: discardLogger(), Clock: clock.NewReal(), Hostname: "mx.test.local"})
		exp := maillist.NewExpander(h.st.Meta(), q, nil, clock.NewReal(), discardLogger())
		exp.Blobs = h.st.Blobs()
		raw := []byte(h.message(outer.PostingAddress, "nested-hold-retry"))
		msg, err := mailparse.Parse(bytes.NewReader(raw), mailparse.NewParseOptions())
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		deliver := func() {
			if _, err := exp.Expand(ctx, maillist.ExpandInput{
				List: outer, Parsed: msg, Raw: raw, IdempotencyPrefix: "mlist-post-env-4",
			}); err != nil {
				t.Fatalf("Expand: %v", err)
			}
		}
		deliver()
		deliver()
		h.approve(t, inner)
		deliver()
		h.settle(t)
		h.wantCopies(t, map[string]int{listPostExternal: 1, nestedExternal: 1})
		held, err := h.st.Meta().ListMailingListHeldPosts(ctx, store.MailingListHeldPostFilter{ListID: inner.ID})
		if err != nil || len(held) != 1 {
			t.Errorf("held posts = %d (%v), want 1", len(held), err)
		}
	})
}
