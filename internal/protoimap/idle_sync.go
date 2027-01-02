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
		ses.sel.reported = slices.DeleteFunc(ses.sel.reported, func(r reportedMsg) bool {
			return slices.Contains(uids, r.uid)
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

	current := make(map[store.MessageID]int, len(msgs))
	for i, m := range msgs {
		current[m.ID] = i
	}
	known := make(map[store.MessageID]reportedMsg, len(old))
	var goneSeqs []int
	var goneUIDs []store.UID
	for i, r := range old {
		known[r.id] = r
		if _, ok := current[r.id]; !ok {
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
		r, ok := known[m.ID]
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

// syncFlags reports an updated message of the selected mailbox when it
// differs from what the client last heard.
func (ses *session) syncFlags(m store.Message) {
	ses.selMu.Lock()
	seq := slices.IndexFunc(ses.sel.reported, func(r reportedMsg) bool { return r.id == m.ID }) + 1
	changed := seq > 0 && ses.sel.reported[seq-1] != reportedOf(m)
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
}

func (ses *session) emitFlagsFetch(seq int, m store.Message) {
	// RFC 3501 §7.2.6: a keyword is named in "* FLAGS" before a FETCH
	// response carries it.
	ses.emitUpdatedFlagsIfNeeded(m.Keywords)
	_ = ses.resp.untagged(fmt.Sprintf("%d FETCH (UID %d FLAGS %s)",
		seq, m.UID, flagListString(flagNamesFromMask(m.Flags, m.Keywords))))
}
