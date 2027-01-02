package protoimap

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hanshuebner/herold/internal/store"
)

// reportedMsg is one entry of the selected mailbox as the client last
// heard of it. The slice's index+1 is the client's sequence number.
type reportedMsg struct {
	id       store.MessageID
	uid      store.UID
	modSeq   store.ModSeq
	flags    store.MessageFlags
	keywords string
}

func reportedOf(m store.Message) reportedMsg {
	return reportedMsg{
		id:       m.ID,
		uid:      m.UID,
		modSeq:   m.ModSeq,
		flags:    m.Flags,
		keywords: strings.Join(m.Keywords, " "),
	}
}

// viewKey identifies a message in the client's view. A message moved
// out of the mailbox and back keeps its MessageID under a new UID, which
// makes it a different message to the client.
type viewKey struct {
	id  store.MessageID
	uid store.UID
}

// inMailbox returns m with the per-mailbox fields of its membership in
// mailboxID, and whether it is a member. GetMessage fills those fields
// from one representative membership.
func inMailbox(m store.Message, mailboxID store.MailboxID) (store.Message, bool) {
	for _, mm := range m.Mailboxes {
		if mm.MailboxID == mailboxID {
			m.MailboxID = mm.MailboxID
			m.UID = mm.UID
			m.ModSeq = mm.ModSeq
			m.Flags = mm.Flags
			m.Keywords = mm.Keywords
			m.SnoozedUntil = mm.SnoozedUntil
			m.ReceivedTo = mm.ReceivedTo
			return m, true
		}
	}
	return m, false
}

// viewIDs returns the IDs of the messages in the client's view.
func (ses *session) viewIDs() map[store.MessageID]bool {
	ses.selMu.Lock()
	defer ses.selMu.Unlock()
	ids := make(map[store.MessageID]bool, len(ses.sel.reported))
	for _, r := range ses.sel.reported {
		ids[r.id] = true
	}
	return ids
}

func reportedAll(msgs []store.Message) []reportedMsg {
	out := make([]reportedMsg, len(msgs))
	for i, m := range msgs {
		out[i] = reportedOf(m)
	}
	return out
}

// forgetExpunged drops the messages announced as expunged from the
// client's view: by sequence number in the order the EXPUNGE lines were
// sent (highest first), or by UID for a VANISHED response.
func (ses *session) forgetExpunged(seqs []int, uids []store.UID, vanished bool) {
	ses.selMu.Lock()
	defer ses.selMu.Unlock()
	if vanished {
		gone := make(map[store.UID]bool, len(uids))
		for _, u := range uids {
			gone[u] = true
		}
		ses.sel.reported = slices.DeleteFunc(ses.sel.reported, func(r reportedMsg) bool {
			return gone[r.uid]
		})
		return
	}
	for i := len(seqs) - 1; i >= 0; i-- {
		if n := seqs[i]; n >= 1 && n <= len(ses.sel.reported) {
			ses.sel.reported = slices.Delete(ses.sel.reported, n-1, n)
		}
	}
}

// syncSelected reloads the selected mailbox and sends the untagged
// responses that bring the client's view up to date: EXPUNGE (or
// VANISHED) for messages that are gone, FETCH for changed ones and
// EXISTS when there are new ones.
func (ses *session) syncSelected(ctx context.Context) error {
	if err := ses.reloadSelected(ctx); err != nil {
		return err
	}
	ses.selMu.Lock()
	msgs := append([]store.Message(nil), ses.sel.msgs...)
	old := ses.sel.reported
	ses.sel.reported = reportedAll(msgs)
	ses.selMu.Unlock()

	current := make(map[viewKey]bool, len(msgs))
	for _, m := range msgs {
		current[viewKey{m.ID, m.UID}] = true
	}
	known := make(map[viewKey]reportedMsg, len(old))
	var goneSeqs []int
	var goneUIDs []store.UID
	for i, r := range old {
		k := viewKey{r.id, r.uid}
		known[k] = r
		if !current[k] {
			goneSeqs = append(goneSeqs, i+1)
			goneUIDs = append(goneUIDs, r.uid)
		}
	}
	if ses.qresyncActive() {
		_ = ses.emitVanishedFromExpunge(goneUIDs)
	} else {
		for i := len(goneSeqs) - 1; i >= 0; i-- {
			_ = ses.resp.untagged(fmt.Sprintf("%d EXPUNGE", goneSeqs[i]))
		}
	}
	added := false
	for i, m := range msgs {
		r, ok := known[viewKey{m.ID, m.UID}]
		if !ok {
			added = true
			continue
		}
		if r != reportedOf(m) {
			ses.emitFlagsFetch(i+1, m)
		}
	}
	if added {
		_ = ses.resp.untagged(fmt.Sprintf("%d EXISTS", len(msgs)))
	}
	return nil
}

// syncFlags reports an updated message when its membership in the
// selected mailbox differs in flags from what the client last heard.
// member says whether it is in that mailbox. It returns false when the
// update changed which messages the mailbox holds (joined, left, or
// back under a new UID), which takes a syncSelected.
func (ses *session) syncFlags(m store.Message, member bool) bool {
	ses.selMu.Lock()
	seq := slices.IndexFunc(ses.sel.reported, func(r reportedMsg) bool { return r.id == m.ID }) + 1
	if !member || seq == 0 || ses.sel.reported[seq-1].uid != m.UID {
		ses.selMu.Unlock()
		return !member && seq == 0
	}
	changed := ses.sel.reported[seq-1] != reportedOf(m)
	if changed {
		ses.sel.reported[seq-1] = reportedOf(m)
		if i := slices.IndexFunc(ses.sel.msgs, func(mm store.Message) bool { return mm.ID == m.ID }); i >= 0 {
			ses.sel.msgs[i] = m
		}
	}
	ses.selMu.Unlock()
	if changed {
		ses.emitFlagsFetch(seq, m)
	}
	return true
}

func (ses *session) emitFlagsFetch(seq int, m store.Message) {
	// RFC 3501 §7.2.6: a keyword is named in "* FLAGS" before a FETCH
	// response carries it.
	ses.emitUpdatedFlagsIfNeeded(m.Keywords)
	_ = ses.resp.untagged(fmt.Sprintf("%d FETCH (UID %d FLAGS %s)",
		seq, m.UID, flagListString(flagNamesFromMask(m.Flags, m.Keywords))))
}
