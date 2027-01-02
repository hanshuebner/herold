package protoimap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	imap "github.com/emersion/go-imap/v2"

	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
)

func (ses *session) handleSTORE(ctx context.Context, c *Command) error {
	if !ses.requireSelected(c.Tag) {
		return nil
	}
	// RFC 4314 §4 / §6.4: STORE rights are flag-specific.
	//   \Seen     → "s" (seen flag)
	//   \Deleted  → "t" (delete-message)
	//   anything else (\Answered, \Flagged, \Draft, keywords) → "w" (write)
	// The owner short-circuits; non-owners need the right that
	// matches every flag the STORE touches. We compute the union of
	// required bits before mutating.
	if err := ses.requireStoreRights(ctx, c.StoreFlags.Flags); err != nil {
		return ses.resp.taggedNO(c.Tag, "NOPERM", "insufficient rights to STORE flags")
	}
	seqs := ses.expandSet(c.StoreSet, c.IsUID)
	addFlags := flagMaskFromImapFlags(c.StoreFlags.Flags)
	addKW := keywordsFromImapFlags(c.StoreFlags.Flags)
	var clearFlags store.MessageFlags
	var clearKW []string
	switch c.StoreFlags.Op {
	case imap.StoreFlagsSet:
		// SET replaces: first compute clear mask as "all known minus add".
		clearFlags = allKnownFlags() &^ addFlags
		// Keywords: fetch existing and subtract new.
		// This is handled per-message below.
	case imap.StoreFlagsAdd:
		// addFlags, addKW additive.
	case imap.StoreFlagsDel:
		clearFlags = addFlags
		clearKW = addKW
		addFlags = 0
		addKW = nil
	}
	// CONDSTORE/QRESYNC: a non-zero UNCHANGEDSINCE implicitly promotes
	// the session into CONDSTORE mode (RFC 7162 §3.1.1) and shapes the
	// response as MODIFIED [uid-set | seq-set] for the rejected items.
	if c.StoreOptions.UnchangedSince != 0 {
		ses.enableCondstore()
	}
	includeModSeq := ses.condstoreActive()
	var rejectedSeqs []int
	var rejectedUIDs []store.UID
	for _, seq := range seqs {
		ses.selMu.Lock()
		if seq <= 0 || seq > len(ses.sel.msgs) {
			ses.selMu.Unlock()
			continue
		}
		m := ses.sel.msgs[seq-1]
		ses.selMu.Unlock()
		myClearKW := clearKW
		myAddKW := addKW
		if c.StoreFlags.Op == imap.StoreFlagsSet {
			// Compute keywords to clear: existing minus new. $snoozed
			// is excluded from this diff: it is the reminder's own
			// marker, paired with SnoozedUntil and owned exclusively
			// by SetSnooze, and a STORE FLAGS (SET) is how ordinary
			// IMAP clients sync the standard/custom flags they know
			// about -- they do not enumerate $snoozed, so its absence
			// from the new set must not read as an intentional clear
			// (re #274: a flag/keyword sync must not end a reminder
			// it never named). An explicit "-FLAGS $snoozed" still
			// clears it via the Del case below.
			current := map[string]bool{}
			for _, k := range m.Keywords {
				if strings.EqualFold(k, "$snoozed") {
					continue
				}
				current[k] = true
			}
			for _, k := range addKW {
				delete(current, strings.ToLower(k))
			}
			myClearKW = nil
			for k := range current {
				myClearKW = append(myClearKW, k)
			}
		}
		// Snooze interception (REQ-PROTO-49). The $snoozed keyword and
		// the message's SnoozedUntil column are an atomic pair; raw
		// IMAP STORE cannot supply a date, so we let clients only
		// touch the keyword on already-snoozed messages.
		//   * STORE +FLAGS $snoozed on a message without SnoozedUntil
		//     → BAD [SNOOZE-DATE-MISSING]; JMAP is the canonical path.
		//   * STORE -FLAGS $snoozed routes through SetSnooze so the
		//     column clears alongside the keyword.
		// SET semantics decompose into add/clear via the SET-path
		// rebuild above, so this branch handles both forms uniformly.
		addsSnoozed := containsCI(myAddKW, "$snoozed")
		clearsSnoozed := containsCI(myClearKW, "$snoozed")
		if addsSnoozed && m.SnoozedUntil == nil {
			return ses.resp.taggedBAD(c.Tag, "SNOOZE-DATE-MISSING",
				"$snoozed keyword requires a JMAP snoozedUntil; raw IMAP STORE cannot create a snooze")
		}
		// If the patch clears $snoozed (or implicitly via SET that
		// drops the keyword) and the message currently has a
		// SnoozedUntil, route through SetSnooze for the atomic clear.
		if clearsSnoozed && m.SnoozedUntil != nil {
			if _, err := ses.s.store.Meta().SetSnooze(ctx, m.ID, ses.sel.id, nil, nil); err != nil {
				return ses.resp.taggedNO(c.Tag, "", "store failed")
			}
			// Drop the keyword from the residual delta; SetSnooze
			// already removed it.
			myClearKW = removeStringCI(myClearKW, "$snoozed")
		}
		// addsSnoozed is permitted only when SnoozedUntil is already
		// non-null (JMAP wrote the column first); the keyword
		// addition is then a no-op flip in the kw set.
		_, err := ses.s.store.Meta().UpdateMessageFlags(ctx, m.ID, ses.sel.id, addFlags, clearFlags, myAddKW, myClearKW, store.ModSeq(c.StoreOptions.UnchangedSince))
		if err != nil {
			if errors.Is(err, store.ErrConflict) {
				rejectedSeqs = append(rejectedSeqs, seq)
				rejectedUIDs = append(rejectedUIDs, m.UID)
				continue
			}
			return ses.resp.taggedNO(c.Tag, "", "store failed")
		}
		// Re-read to get updated flags.
		updated, err := ses.s.store.Meta().GetMessage(ctx, m.ID)
		if err == nil {
			ses.selMu.Lock()
			updated, _ = inMailbox(updated, ses.sel.id)
			ses.sel.msgs[seq-1] = updated
			if !c.StoreFlags.Silent {
				// The FETCH below tells the client this state.
				if i := slices.IndexFunc(ses.sel.reported, func(r reportedMsg) bool { return r.id == updated.ID && r.uid == updated.UID }); i >= 0 {
					ses.sel.reported[i] = reportedOf(updated)
				}
			}
			ses.selMu.Unlock()
			// RFC 3501 §7.2.6 / RFC 9051 §7.3.5: emit an updated "* FLAGS"
			// before the FETCH response that would first expose the new
			// keyword to the client.
			ses.emitUpdatedFlagsIfNeeded(updated.Keywords)
			if !c.StoreFlags.Silent {
				parts := []string{"FLAGS " + flagListString(flagNamesFromMask(updated.Flags, updated.Keywords))}
				if c.IsUID {
					parts = append([]string{fmt.Sprintf("UID %d", updated.UID)}, parts...)
				}
				if includeModSeq {
					parts = append(parts, fmt.Sprintf("MODSEQ (%d)", updated.ModSeq))
				}
				_ = ses.resp.untagged(fmt.Sprintf("%d FETCH (%s)", seq, strings.Join(parts, " ")))
			}
		}
	}
	applied := len(seqs) - len(rejectedSeqs)
	ses.logger.Info("protoimap: STORE",
		"activity", "user",
		"uid_mode", c.IsUID,
		"applied", applied,
		"rejected", len(rejectedSeqs),
	)
	if len(rejectedSeqs) > 0 {
		// RFC 7162 §3.1.3: emit OK [MODIFIED <set>] with the UID-set
		// for UID STORE and the seq-set for plain STORE. We collapse
		// to ranges via formatUIDList for UIDs; sequence numbers
		// follow the same canonical comma-list shape.
		var setStr string
		if c.IsUID {
			setStr = formatUIDList(rejectedUIDs)
		} else {
			setStr = formatSeqNumberList(rejectedSeqs)
		}
		return ses.resp.taggedOK(c.Tag, "MODIFIED "+setStr, "STORE conditional update partial")
	}
	return ses.resp.taggedOK(c.Tag, "", c.Op+" completed")
}

// formatSeqNumberList renders 1-based sequence numbers in IMAP seq-set
// shape, collapsing runs into ranges. Mirrors formatUIDList for the
// non-UID STORE path.
func formatSeqNumberList(seqs []int) string {
	if len(seqs) == 0 {
		return ""
	}
	var parts []string
	start := seqs[0]
	prev := start
	for _, s := range seqs[1:] {
		if s == prev+1 {
			prev = s
			continue
		}
		if start == prev {
			parts = append(parts, fmt.Sprintf("%d", start))
		} else {
			parts = append(parts, fmt.Sprintf("%d:%d", start, prev))
		}
		start = s
		prev = s
	}
	if start == prev {
		parts = append(parts, fmt.Sprintf("%d", start))
	} else {
		parts = append(parts, fmt.Sprintf("%d:%d", start, prev))
	}
	return strings.Join(parts, ",")
}

// requireStoreRights computes the union of ACL rights required to touch
// the supplied flag set and verifies ses.pid holds them on the
// currently-selected mailbox. Owner short-circuits via requireRights.
func (ses *session) requireStoreRights(ctx context.Context, flags []imap.Flag) error {
	ses.selMu.Lock()
	mailboxID := ses.sel.id
	ses.selMu.Unlock()
	mb, err := ses.s.store.Meta().GetMailboxByID(ctx, mailboxID)
	if err != nil {
		return errInsufficientRights
	}
	var need store.ACLRights
	for _, f := range flags {
		switch strings.ToLower(string(f)) {
		case "\\seen":
			need |= store.ACLRightSeen
		case "\\deleted":
			need |= store.ACLRightDeleteMessage
		default:
			// Other system flags (\Answered, \Flagged, \Draft) and
			// every keyword fall under the "w" write right.
			need |= store.ACLRightWrite
		}
	}
	if need == 0 {
		return nil
	}
	return ses.requireRights(ctx, mb, need)
}

func allKnownFlags() store.MessageFlags {
	return store.MessageFlagSeen | store.MessageFlagAnswered | store.MessageFlagFlagged |
		store.MessageFlagDeleted | store.MessageFlagDraft
}

func flagMaskFromImapFlags(fs []imap.Flag) store.MessageFlags {
	names := make([]string, len(fs))
	for i, f := range fs {
		names[i] = string(f)
	}
	return flagMaskFromNames(names)
}

func keywordsFromImapFlags(fs []imap.Flag) []string {
	names := make([]string, len(fs))
	for i, f := range fs {
		names[i] = string(f)
	}
	return keywordsFromNames(names)
}

// containsCI reports whether s contains v with a case-insensitive
// match. Used by the STORE handler's snooze interception.
func containsCI(s []string, v string) bool {
	target := strings.ToLower(v)
	for _, x := range s {
		if strings.ToLower(x) == target {
			return true
		}
	}
	return false
}

// removeStringCI returns s with every case-insensitive match of v
// removed. The returned slice may share backing storage with s.
func removeStringCI(s []string, v string) []string {
	target := strings.ToLower(v)
	out := s[:0]
	for _, x := range s {
		if strings.ToLower(x) != target {
			out = append(out, x)
		}
	}
	return out
}

// ----- SEARCH -----

func (ses *session) handleSEARCH(ctx context.Context, c *Command) error {
	if !ses.requireSelected(c.Tag) {
		return nil
	}
	ses.selMu.Lock()
	msgs := append([]store.Message(nil), ses.sel.msgs...)
	ses.selMu.Unlock()

	// If there is a text predicate, consult FTS once to narrow candidates.
	// Fall back to in-memory filtering when FTS is empty (REQ-STORE-66:
	// new mail may not be indexed yet) or errors.
	ftsHits := map[store.MessageID]bool{}
	ftsUsed := false
	if hasTextPredicate(c.SearchCriteria) {
		q := buildFTSQuery(c.SearchCriteria)
		q.MailboxID = ses.sel.id
		results, err := ses.s.store.FTS().Query(ctx, ses.pid, q)
		if err == nil && len(results) > 0 {
			ftsUsed = true
			for _, r := range results {
				ftsHits[r.MessageID] = true
			}
		}
	}

	matching := []int{} // sequence numbers (1-based)
	var maxModSeq store.ModSeq
	for i, m := range msgs {
		if ftsUsed && !ftsHits[m.ID] {
			continue
		}
		if !evalSearch(c.SearchCriteria, &m, i+1) {
			continue
		}
		matching = append(matching, i+1)
		if m.ModSeq > maxModSeq {
			maxModSeq = m.ModSeq
		}
	}
	// CONDSTORE: when the criteria carry a MODSEQ predicate or the
	// session has been promoted to CONDSTORE mode, the SEARCH response
	// includes the highest MODSEQ among matched messages (RFC 7162
	// §3.1.5).
	includeModSeq := false
	if c.SearchCriteria != nil && c.SearchCriteria.ModSeq != nil {
		ses.enableCondstore()
		includeModSeq = true
	}
	if ses.condstoreActive() {
		includeModSeq = true
	}

	opts := c.SearchOptions
	if opts == nil {
		opts = &imap.SearchOptions{}
	}
	wantESEARCH := opts.ReturnMin || opts.ReturnMax || opts.ReturnAll || opts.ReturnCount || opts.ReturnSave
	if wantESEARCH {
		var sb strings.Builder
		sb.WriteString(`ESEARCH (TAG "`)
		sb.WriteString(c.Tag)
		sb.WriteString(`")`)
		if c.IsUID {
			sb.WriteString(" UID")
		}
		if opts.ReturnMin && len(matching) > 0 {
			sb.WriteString(fmt.Sprintf(" MIN %d", seqToOut(matching[0], msgs, c.IsUID)))
		}
		if opts.ReturnMax && len(matching) > 0 {
			sb.WriteString(fmt.Sprintf(" MAX %d", seqToOut(matching[len(matching)-1], msgs, c.IsUID)))
		}
		if opts.ReturnAll && len(matching) > 0 {
			sb.WriteString(" ALL " + formatSeqList(matching, msgs, c.IsUID))
		}
		if opts.ReturnCount {
			sb.WriteString(fmt.Sprintf(" COUNT %d", len(matching)))
		}
		if includeModSeq && maxModSeq > 0 {
			sb.WriteString(fmt.Sprintf(" MODSEQ %d", maxModSeq))
		}
		_ = ses.resp.untagged(sb.String())
	} else {
		var sb strings.Builder
		sb.WriteString("SEARCH")
		for _, seq := range matching {
			sb.WriteByte(' ')
			sb.WriteString(fmt.Sprintf("%d", seqToOut(seq, msgs, c.IsUID)))
		}
		if includeModSeq && maxModSeq > 0 {
			sb.WriteString(fmt.Sprintf(" (MODSEQ %d)", maxModSeq))
		}
		_ = ses.resp.untagged(sb.String())
	}
	return ses.resp.taggedOK(c.Tag, "", c.Op+" completed")
}

func seqToOut(seq int, msgs []store.Message, uid bool) uint32 {
	if !uid {
		return uint32(seq)
	}
	if seq-1 < 0 || seq-1 >= len(msgs) {
		return 0
	}
	return uint32(msgs[seq-1].UID)
}

func formatSeqList(seqs []int, msgs []store.Message, uid bool) string {
	// Simple canonical output: comma-list of numbers; range collapsing
	// deferred to Phase 2 (clients accept the expanded form).
	parts := make([]string, len(seqs))
	for i, s := range seqs {
		parts[i] = fmt.Sprintf("%d", seqToOut(s, msgs, uid))
	}
	return strings.Join(parts, ",")
}

// hasTextPredicate returns true if any BODY/TEXT/SUBJECT/FROM/TO search
// field is set (i.e., the criteria benefit from FTS narrowing).
func hasTextPredicate(c *imap.SearchCriteria) bool {
	if c == nil {
		return false
	}
	if len(c.Body) > 0 || len(c.Text) > 0 {
		return true
	}
	for _, h := range c.Header {
		k := strings.ToLower(h.Key)
		if k == "subject" || k == "from" || k == "to" || k == "cc" || k == "bcc" {
			return true
		}
	}
	for _, sub := range c.Not {
		if hasTextPredicate(&sub) {
			return true
		}
	}
	for _, pair := range c.Or {
		if hasTextPredicate(&pair[0]) || hasTextPredicate(&pair[1]) {
			return true
		}
	}
	return false
}

func buildFTSQuery(c *imap.SearchCriteria) store.Query {
	q := store.Query{}
	collectText(c, &q)
	return q
}

func collectText(c *imap.SearchCriteria, q *store.Query) {
	if c == nil {
		return
	}
	q.Body = append(q.Body, c.Body...)
	q.Body = append(q.Body, c.Text...)
	for _, h := range c.Header {
		switch strings.ToLower(h.Key) {
		case "subject":
			q.Subject = append(q.Subject, h.Value)
		case "from":
			q.From = append(q.From, h.Value)
		case "to", "cc", "bcc":
			q.To = append(q.To, h.Value)
		}
	}
	for _, sub := range c.Not {
		collectText(&sub, q)
	}
	for _, pair := range c.Or {
		collectText(&pair[0], q)
		collectText(&pair[1], q)
	}
}

// evalSearch evaluates the full criteria against a single message (+seq).
// Every criterion field is AND-combined, matching the semantics of
// imap.SearchCriteria.And.
func evalSearch(c *imap.SearchCriteria, m *store.Message, seq int) bool {
	if c == nil {
		return true
	}
	if len(c.SeqNum) > 0 {
		ok := false
		for _, set := range c.SeqNum {
			if set.Contains(uint32(seq)) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if len(c.UID) > 0 {
		ok := false
		for _, set := range c.UID {
			if set.Contains(imap.UID(m.UID)) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if !c.Since.IsZero() && m.InternalDate.Before(c.Since) {
		return false
	}
	if !c.Before.IsZero() && !m.InternalDate.Before(c.Before) {
		return false
	}
	if !c.SentSince.IsZero() && m.Envelope.Date.Before(c.SentSince) {
		return false
	}
	if !c.SentBefore.IsZero() && !m.Envelope.Date.Before(c.SentBefore) {
		return false
	}
	for _, f := range c.Flag {
		if !hasFlag(m, f) {
			return false
		}
	}
	for _, f := range c.NotFlag {
		if hasFlag(m, f) {
			return false
		}
	}
	if c.Larger > 0 && m.Size <= c.Larger {
		return false
	}
	if c.Smaller > 0 && m.Size >= c.Smaller {
		return false
	}
	// MODSEQ predicate (RFC 7162 §3.1.5): the message's ModSeq must be
	// strictly greater than the supplied value. Phase 2 ignores the
	// metadata-name modifier — the bare-modseq form is the only one
	// IMAP clients in the wild emit.
	if c.ModSeq != nil {
		if uint64(m.ModSeq) < c.ModSeq.ModSeq {
			return false
		}
	}
	for _, h := range c.Header {
		val := envelopeField(m.Envelope, h.Key)
		if h.Value == "" {
			if val == "" {
				return false
			}
			continue
		}
		if !strings.Contains(strings.ToLower(val), strings.ToLower(h.Value)) {
			return false
		}
	}
	// BODY/TEXT predicates: Phase 1 checks envelope fields + header fields
	// linearly; full-body scan is handled by FTS when a caller opts in, but
	// fallback match here is kept permissive (substring across subject).
	for _, s := range c.Body {
		if !searchSubstring(m, s) {
			return false
		}
	}
	for _, s := range c.Text {
		if !searchSubstring(m, s) {
			return false
		}
	}
	for _, sub := range c.Not {
		if evalSearch(&sub, m, seq) {
			return false
		}
	}
	for _, pair := range c.Or {
		a := evalSearch(&pair[0], m, seq)
		b := evalSearch(&pair[1], m, seq)
		if !a && !b {
			return false
		}
	}
	return true
}

func hasFlag(m *store.Message, f imap.Flag) bool {
	switch f {
	case imap.FlagSeen:
		return m.Flags&store.MessageFlagSeen != 0
	case imap.FlagAnswered:
		return m.Flags&store.MessageFlagAnswered != 0
	case imap.FlagFlagged:
		return m.Flags&store.MessageFlagFlagged != 0
	case imap.FlagDeleted:
		return m.Flags&store.MessageFlagDeleted != 0
	case imap.FlagDraft:
		return m.Flags&store.MessageFlagDraft != 0
	}
	kw := strings.ToLower(string(f))
	for _, k := range m.Keywords {
		if strings.ToLower(k) == kw {
			return true
		}
	}
	return false
}

func envelopeField(e store.Envelope, key string) string {
	switch strings.ToLower(key) {
	case "subject":
		return e.Subject
	case "from":
		return e.From
	case "to":
		return e.To
	case "cc":
		return e.Cc
	case "bcc":
		return e.Bcc
	case "reply-to":
		return e.ReplyTo
	case "message-id":
		return e.MessageID
	case "in-reply-to":
		return e.InReplyTo
	}
	return ""
}

// searchSubstring is the conservative fallback for BODY/TEXT when the FTS
// backend is not consulted: check envelope subject + size-bounded header
// substrings. Documented under SEARCH predicate subset.
func searchSubstring(m *store.Message, s string) bool {
	l := strings.ToLower(s)
	if strings.Contains(strings.ToLower(m.Envelope.Subject), l) {
		return true
	}
	if strings.Contains(strings.ToLower(m.Envelope.From), l) {
		return true
	}
	if strings.Contains(strings.ToLower(m.Envelope.To), l) {
		return true
	}
	return false
}

// ----- EXPUNGE -----

func (ses *session) handleEXPUNGE(ctx context.Context, c *Command) error {
	if !ses.requireSelected(c.Tag) {
		return nil
	}
	// RFC 4314 §4: EXPUNGE / UID EXPUNGE require the "e" right.
	ses.selMu.Lock()
	mailboxID := ses.sel.id
	msgs := append([]store.Message(nil), ses.sel.msgs...)
	ses.selMu.Unlock()
	mb, err := ses.s.store.Meta().GetMailboxByID(ctx, mailboxID)
	if err != nil {
		return ses.resp.taggedNO(c.Tag, "", "expunge failed")
	}
	if err := ses.requireRights(ctx, mb, store.ACLRightExpunge); err != nil {
		return ses.resp.taggedNO(c.Tag, "NOPERM", "insufficient rights to EXPUNGE")
	}

	uidFilter := map[store.UID]bool{}
	if c.IsUID && c.ExpungeSet != nil {
		set, ok := c.ExpungeSet.(imap.UIDSet)
		if ok {
			for _, r := range set {
				lo, hi := r.Start, r.Stop
				if uint32(hi) == 0xFFFFFFFF {
					hi = imap.UID(ses.sel.uidNext - 1)
				}
				for _, m := range msgs {
					if imap.UID(m.UID) >= lo && imap.UID(m.UID) <= hi {
						uidFilter[m.UID] = true
					}
				}
			}
		}
	}

	// Collect messages to expunge (\Deleted set) and their seq numbers.
	var ids []store.MessageID
	var seqs []int
	var uids []store.UID
	for i, m := range msgs {
		if m.Flags&store.MessageFlagDeleted == 0 {
			continue
		}
		if len(uidFilter) > 0 && !uidFilter[m.UID] {
			continue
		}
		ids = append(ids, m.ID)
		seqs = append(seqs, i+1)
		uids = append(uids, m.UID)
	}
	if len(ids) > 0 {
		expungeTimer := observe.StartStoreOp("expunge")
		err := ses.s.store.Meta().ExpungeMessages(ctx, ses.sel.id, ids)
		expungeTimer.Done()
		if err != nil {
			return ses.resp.taggedNO(c.Tag, "", "expunge failed")
		}
	}
	// Emit untagged EXPUNGE / VANISHED responses. RFC 7162 §3.2.10:
	// QRESYNC-enabled sessions get a single "* VANISHED <uid-set>"
	// instead of one "* N EXPUNGE" per message; the uid-set is
	// canonical (range-collapsed).
	if ses.qresyncActive() {
		_ = ses.emitVanishedFromExpunge(uids)
	} else {
		// Plain EXPUNGE: descending seq order keeps the client's
		// per-seq cache consistent (RFC 3501 §6.4.3).
		for i := len(seqs) - 1; i >= 0; i-- {
			_ = ses.resp.untagged(fmt.Sprintf("%d EXPUNGE", seqs[i]))
		}
	}
	ses.forgetExpunged(seqs, uids, ses.qresyncActive())
	_ = ses.reloadSelected(ctx)
	if len(ids) > 0 {
		ses.logger.Info("protoimap: EXPUNGE",
			"activity", "user",
			"uid_mode", c.IsUID,
			"expunged", len(ids),
		)
	}
	return ses.resp.taggedOK(c.Tag, "", c.Op+" completed")
}

// ----- IDLE -----

// handleIDLE enters the IDLE flow: send continuation, poll change feed,
// write untagged updates, wait for DONE / ctx cancel / timeout.
func (ses *session) handleIDLE(ctx context.Context, c *Command) error {
	if !ses.requireSelected(c.Tag) {
		return nil
	}
	if err := ses.resp.continuation("idling"); err != nil {
		return err
	}
	ses.selMu.Lock()
	idleMbox := ses.sel.name
	ses.selMu.Unlock()
	ses.logger.Info("protoimap: IDLE entered",
		"activity", "user",
		"mailbox", idleMbox,
	)
	observe.IMAPIdleActive.Inc()
	defer func() {
		observe.IMAPIdleActive.Dec()
		ses.logger.Info("protoimap: IDLE exited",
			"activity", "user",
			"mailbox", idleMbox,
		)
	}()
	idleCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Start a goroutine to read DONE from the client.
	doneCh := make(chan error, 1)
	go func() {
		for {
			_ = ses.conn.SetReadDeadline(time.Time{}) // no deadline during IDLE read wait
			line, err := readLine(ses.br)
			if err != nil {
				doneCh <- err
				return
			}
			if strings.EqualFold(strings.TrimSpace(line), "DONE") {
				doneCh <- nil
				return
			}
		}
	}()

	// Change-feed poller.
	ses.selMu.Lock()
	mailboxID := ses.sel.id
	ses.selMu.Unlock()

	pollInterval := 200 * time.Millisecond
	maxDuration := ses.s.opts.IdleMaxDuration
	deadline := ses.s.clk.Now().Add(maxDuration)
	// resync reads the newest feed sequence and then reconciles the
	// client's view with the store, so every change up to that sequence
	// is reported by the reconciliation and every later one by the feed.
	// A failed read leaves synced false and the next tick retries; a
	// deleted mailbox ends the retries and IDLE waits for DONE.
	var cursor store.ChangeSeq
	synced, failing, gone := false, false, false
	resync := func() {
		if gone {
			return
		}
		seq, err := ses.s.store.Meta().GetMaxChangeSeqForPrincipal(idleCtx, ses.pid)
		if err == nil {
			err = ses.syncSelected(idleCtx)
		}
		switch {
		case errors.Is(err, store.ErrNotFound):
			gone = true
			ses.logger.Info("protoimap: IDLE on a deleted mailbox", "activity", "system", "mailbox", idleMbox)
		case err != nil:
			if !failing {
				ses.logger.Warn("protoimap: IDLE sync failed", "activity", "internal", "err", err)
			}
			failing = true
		default:
			cursor, synced, failing = seq, true, false
		}
	}
	resync()

	for {
		select {
		case rerr := <-doneCh:
			_ = ses.conn.SetReadDeadline(ses.s.clk.Now().Add(30 * time.Minute))
			if rerr != nil {
				return rerr
			}
			return ses.resp.taggedOK(c.Tag, "", "IDLE terminated")
		case <-idleCtx.Done():
			return idleCtx.Err()
		case <-ses.s.clk.After(pollInterval):
			ses.logger.Debug("protoimap: IDLE poll tick",
				"activity", "poll",
				"mailbox", idleMbox,
			)
		}
		if ses.s.clk.Now().After(deadline) {
			_ = ses.resp.writeLine("* BYE IDLE timeout")
			return io.EOF
		}
		if !synced {
			resync()
			continue
		}
		rcfTimer := observe.StartStoreOp("read_change_feed")
		// ReadChangeFeedAll: IMAP IDLE observes every cause, including
		// the extimg internalize-worker's cause = 'background' rewrites
		// (REQ-EXTIMG-BG-INTERNAL-13).
		changes, err := ses.s.store.Meta().ReadChangeFeedAll(idleCtx, ses.pid, cursor, 1024)
		rcfTimer.Done()
		if err != nil {
			continue
		}
		membershipChanged := false
		updated := []store.MessageID{}
		var inView map[store.MessageID]bool
		// IMAP IDLE reacts to email entries that concern the selected
		// mailbox. Filtering on EntityKind (string-match) keeps unknown
		// future kinds out of this loop (the forward-compat invariant of
		// docs/design/server/architecture/05-sync-and-state.md
		// §Forward-compatibility). For the email kind, ParentEntityID
		// carries the MailboxID. A move writes one "updated" entry naming
		// the target mailbox, so an update elsewhere counts when its
		// message is in the client's view.
		for _, ch := range changes {
			cursor = ch.Seq
			if ch.Kind != store.EntityKindEmail {
				continue
			}
			id := store.MessageID(ch.EntityID)
			if ch.ParentEntityID != 0 && store.MailboxID(ch.ParentEntityID) != mailboxID {
				if ch.Op != store.ChangeOpUpdated {
					continue
				}
				if inView == nil {
					inView = ses.viewIDs()
				}
				if !inView[id] {
					continue
				}
			}
			switch ch.Op {
			case store.ChangeOpCreated, store.ChangeOpDestroyed:
				membershipChanged = true
			case store.ChangeOpUpdated:
				updated = append(updated, id)
			}
		}
		for _, id := range updated {
			if membershipChanged {
				break
			}
			m, err := ses.s.store.Meta().GetMessage(idleCtx, id)
			if err != nil {
				// Gone or unreadable: the full sync settles it.
				membershipChanged = true
				break
			}
			m, member := inMailbox(m, mailboxID)
			membershipChanged = !ses.syncFlags(m, member)
		}
		if membershipChanged {
			if err := ses.syncSelected(idleCtx); err != nil {
				synced = false
			}
		}
	}
}
