package maillist

// nested.go delivers a post to the lists that are members of a list
// (REQ-MLIST-10, REQ-MLIST-31). The walk is done in the process that
// holds the accepted post, breadth first from the posted list: every
// list of the tree takes the post once and one delivery gives every
// address one copy, so lists that contain each other stop.

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
)

// MaxNestingDepth is the number of list levels one post is delivered
// to, the posted list being the first (the limit of REQ-FLOW-100).
const MaxNestingDepth = 10

// walk is the state of one delivery through a tree of lists.
type walk struct {
	// visited holds the lists that have taken the post.
	visited map[store.MailingListID]bool
	// addressed holds the lowercased addresses that have a copy.
	addressed map[string]bool
	// delivered lists those whose members have had the post.
	delivered []store.MailingListID
	// next collects the member lists of the level being delivered.
	next []store.MailingList
}

func (w *walk) lists() []store.MailingListID {
	ids := make([]store.MailingListID, 0, len(w.visited))
	for id := range w.visited {
		ids = append(ids, id)
	}
	return ids
}

// nestedHold is a member list whose policy holds the post.
type nestedHold struct {
	list   store.MailingList
	reason store.MailingListHeldPostReason
}

// seedAddressed marks the members of lists that delivered the post
// before it was held, as their rosters stand now.
func (e *Expander) seedAddressed(ctx context.Context, ids []store.MailingListID, w *walk) error {
	for _, id := range ids {
		err := store.StreamActiveEachMembers(ctx, e.Meta, id, func(m store.MailingListMember) error {
			addr, err := e.memberAddress(ctx, m)
			if err != nil {
				// fanOut skips and logs such a member.
				return nil
			}
			w.addressed[strings.ToLower(addr)] = true
			return nil
		})
		if err != nil {
			return fmt.Errorf("maillist: members of delivered list %d: %w", id, err)
		}
	}
	return nil
}

// deliver fans an admitted post out to ml and to the lists nested in it.
// A nested list applies its own loop guard, size limit and posting
// policy to the poster of the post. The result describes ml, and names
// the nested lists that refused.
func (e *Expander) deliver(ctx context.Context, ml store.MailingList, in ExpandInput) (ExpandResult, error) {
	w := &walk{
		visited:   map[store.MailingListID]bool{ml.ID: true},
		addressed: map[string]bool{},
	}
	for _, id := range in.visited {
		w.visited[id] = true
	}
	w.delivered = append(w.delivered, in.delivered...)
	if err := e.seedAddressed(ctx, in.delivered, w); err != nil {
		return ExpandResult{}, err
	}
	res, err := e.fanOut(ctx, ml, in, w)
	if err != nil {
		return ExpandResult{}, err
	}
	w.delivered = append(w.delivered, ml.ID)

	// A nested list keys its copies and its held and archived post by the
	// delivery it is part of; the held-post archive latch belongs to ml.
	nested := in
	if in.HeldPostID != 0 {
		nested.IdempotencyPrefix = heldPostIdempotencyPrefix(in.HeldPostID)
		nested.HeldPostID = 0
	}
	var holds []nestedHold
	level := w.next
	for depth := 2; len(level) > 0; depth++ {
		w.next = nil
		for _, l := range level {
			if w.visited[l.ID] {
				continue
			}
			if depth > MaxNestingDepth {
				e.audit(ctx, l, "maillist.post.dropped", "reason=nesting_depth via="+ml.PostingAddress)
				e.Logger.WarnContext(ctx, "maillist: nested list is beyond the depth limit",
					slog.String("activity", observe.ActivitySystem),
					slog.String("list", l.PostingAddress),
					slog.Int("limit", MaxNestingDepth))
				continue
			}
			w.visited[l.ID] = true
			nested.List = l
			if LoopDetected(nested.Parsed.Headers.Get("List-ID"), l) {
				e.audit(ctx, l, "maillist.post.dropped", "reason=loop")
				observe.MailingListFanoutTotal.WithLabelValues(l.PostingAddress, string(DropReasonLoop)).Inc()
				continue
			}
			if SizeExceeds(int64(len(nested.Raw)), l, nested.DeploymentMaxMessageSize) {
				e.audit(ctx, l, "maillist.post.dropped", fmt.Sprintf("reason=oversize size=%d", len(nested.Raw)))
				observe.MailingListFanoutTotal.WithLabelValues(l.PostingAddress, string(DropReasonOversize)).Inc()
				res.NestedRefused = append(res.NestedRefused, "size limit of "+l.PostingAddress)
				continue
			}
			decision, reason, err := decidePosting(ctx, e.Meta, l, nested)
			if err != nil {
				return ExpandResult{}, fmt.Errorf("maillist: posting policy of nested list: %w", err)
			}
			switch decision {
			case PostReject:
				e.audit(ctx, l, "maillist.post.rejected", fmt.Sprintf("policy=%s via=%s", l.PostingPolicy, ml.PostingAddress))
				observe.MailingListFanoutTotal.WithLabelValues(l.PostingAddress, string(rejectReason(l))).Inc()
				res.NestedRefused = append(res.NestedRefused, "posting policy of "+l.PostingAddress)
			case PostHold:
				holds = append(holds, nestedHold{list: l, reason: reason})
			default:
				if _, err := e.fanOut(ctx, l, nested, w); err != nil {
					return ExpandResult{}, err
				}
				w.delivered = append(w.delivered, l.ID)
			}
		}
		level = w.next
	}

	// Held after the walk, so that an approval knows every list that has
	// had the post.
	nested.visited = w.lists()
	nested.delivered = w.delivered
	for _, h := range holds {
		nested.List = h.list
		held, err := e.holdPost(ctx, h.list, nested, h.reason)
		if err != nil {
			return ExpandResult{}, fmt.Errorf("maillist: hold post for nested list: %w", err)
		}
		observe.MailingListFanoutTotal.WithLabelValues(h.list.PostingAddress, heldOutcome).Inc()
		e.audit(ctx, h.list, "maillist.post.held", fmt.Sprintf("held_post_id=%d reason=%s via=%s", held.ID, held.Reason, ml.PostingAddress))
	}
	return res, nil
}
