package imapimport

// writeback.go implements Part B of sub-step 3d: the write-back loop that
// propagates herold-side changes back to the upstream IMAP server.
//
// Design (REQ-IMAP-IMP-40..45, upstream-authoritative):
//
//   - Subscribe via store.ReadChangeFeedAll for the account's principal,
//     filtered to EntityKindEmail.
//   - A durable cursor per account and principal
//     ("imapimport-writeback:<accountID>:<principalID>") is persisted via store.GetFTSCursor / SetFTSCursor so a restart resumes
//     without replaying already-processed changes.
//   - For each changed herold message, look up the IMAPImportMessageState.
//     If no state row exists for THIS account (message belongs to a different
//     account), skip.
//   - Reconcile flags (REQ-IMAP-IMP-42 three-way: last_synced, herold-now,
//     upstream-now), then push/apply as directed.
//   - Handle MOVE (REQ-IMAP-IMP-43) and DESTROY (REQ-IMAP-IMP-44) changes.
//   - Custom keywords / other datatypes: skip (REQ-IMAP-IMP-45).
//   - All writes to the upstream are best-effort. A failed UID STORE leaves
//     last_synced unchanged so it retries next time.
//
// Cursor: we reuse GetFTSCursor / SetFTSCursor with a key of the form
//   "imapimport-writeback:<accountID>:<principalID>"
// The cursors table is the generic store-wide cursor table used by the FTS
// worker. The key namespace distinguishes write-back cursors from FTS cursors.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	imap "github.com/emersion/go-imap/v2"

	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
)

// writeBackCursorKey returns the key of the cursor into the change feed of
// one principal. Feed sequences count per principal, so each principal the
// account belongs to has its own cursor.
func writeBackCursorKey(accountID string, principalID store.PrincipalID) string {
	return fmt.Sprintf("%s:%d", writeBackUnboundCursorKey(accountID), principalID)
}

// writeBackUnboundCursorKey returns the key of a cursor stored without a
// principal. It belongs to the principal the account has when write-back
// first reads it, which takes it over.
func writeBackUnboundCursorKey(accountID string) string {
	return "imapimport-writeback:" + accountID
}

// loadWriteBackCursor returns the sequence write-back reached in the feed of
// principalID, 0 for a principal it has not read yet. A cursor stored without
// a principal is taken over: copied to the key of principalID, then cleared.
// After an error nothing may be inferred about the position and the caller
// loads again; a takeover that stopped between the two writes is completed
// then.
func (w *accountWorker) loadWriteBackCursor(ctx context.Context, principalID store.PrincipalID) (uint64, error) {
	meta := w.opts.store.Meta()
	key := writeBackCursorKey(w.opts.account.ID, principalID)
	seq, err := meta.GetFTSCursor(ctx, key)
	if err != nil {
		return 0, err
	}
	unbound := writeBackUnboundCursorKey(w.opts.account.ID)
	old, err := meta.GetFTSCursor(ctx, unbound)
	if err != nil || old == 0 {
		return seq, err
	}
	if seq == 0 {
		if err := meta.SetFTSCursor(ctx, key, old); err != nil {
			return 0, err
		}
		seq = old
	}
	if err := meta.SetFTSCursor(ctx, unbound, 0); err != nil {
		return 0, err
	}
	return seq, nil
}

// runWriteBack is the write-back goroutine. It runs until ctx is cancelled.
//
// The upstream connection is opened on demand: whenever the change feed has
// pending entries, runWriteBack opens a secondary connection, drains all
// currently-pending changes with it, and closes it once it reaches the head of
// the feed. No connection is held while the feed is idle, so an upstream
// inactivity timeout cannot silently close a parked connection and break the
// next write-back round (the same failure mode fixed for the sync path). A
// durable per-account cursor lets a restart resume without replaying already-
// processed changes. The feed read is that of the account's current
// principal; after a change of principal write-back continues with the new
// one's feed and cursor. REQ-IMAP-IMP-40..45/74.
func (w *accountWorker) runWriteBack(ctx context.Context) {
	account := w.account()
	log := w.opts.log

	log.Info("imapimport: write-back loop started",
		slog.String("account_id", account.ID),
	)

	// principalID is the owner of the feed being read, fromSeq the position
	// in it.
	var principalID store.PrincipalID
	var fromSeq uint64

	const batchSize = 100

	for {
		if ctx.Err() != nil {
			return
		}

		if current := w.account().PrincipalID; current != principalID {
			// Load the durable cursor so we resume from where we left off.
			seq, err := w.loadWriteBackCursor(ctx, current)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Warn("imapimport: write-back: loading the cursor failed; will retry",
					slog.String("account_id", account.ID),
					slog.String("error", err.Error()),
				)
				if !w.writeBackSleep(ctx, writeBackRetryDelay) {
					return
				}
				continue
			}
			principalID, fromSeq = current, seq
			log.Info("imapimport: write-back reading change feed",
				slog.String("account_id", account.ID),
				slog.Any("principal_id", principalID),
				slog.Uint64("from_seq", fromSeq),
			)
		}

		changes, err := w.opts.store.Meta().ReadChangeFeedAll(
			ctx,
			principalID,
			store.ChangeSeq(fromSeq),
			batchSize,
		)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Warn("imapimport: write-back: ReadChangeFeedAll error",
				slog.String("account_id", account.ID),
				slog.String("error", err.Error()),
			)
			if !w.writeBackSleep(ctx, writeBackRetryDelay) {
				return
			}
			continue
		}

		if len(changes) == 0 {
			// Head of the feed with no work: hold no upstream connection, just
			// poll after a short delay rather than hot-looping.
			if !w.writeBackSleep(ctx, writeBackPollDelay) {
				return
			}
			continue
		}

		// There is work. Open the upstream connection on demand and drain all
		// currently-pending changes with it, then close it.
		conn, connErr := w.openSecondaryConn(ctx)
		if connErr != nil {
			if ctx.Err() != nil {
				return
			}
			// A rate-limit rejection makes single-connection mode sticky and
			// raises the backoff (REQ-IMAP-IMP-73); other failures are
			// transient. Either way, leave the cursor untouched and retry the
			// same batch after a delay.
			w.noteSecondaryConnError(connErr)
			log.Warn("imapimport: write-back: connection unavailable; will retry",
				slog.String("account_id", account.ID),
				slog.String("reason", redactError(connErr)),
			)
			if !w.writeBackSleep(ctx, writeBackRetryDelay) {
				return
			}
			continue
		}

		fromSeq = w.drainWriteBack(ctx, conn, principalID, fromSeq, changes, batchSize)

		if logoutErr := conn.Logout(); logoutErr != nil {
			log.Debug("imapimport: write-back LOGOUT error",
				slog.String("account_id", account.ID),
				slog.String("error", logoutErr.Error()))
		}
		conn.Close()

		if ctx.Err() != nil {
			return
		}
		// Reached the head of the feed; poll before checking for more work.
		if !w.writeBackSleep(ctx, writeBackPollDelay) {
			return
		}
	}
}

// drainWriteBack processes the given first batch and keeps reading and
// processing further batches on conn until it reaches the head of the change
// feed (a short batch) or ctx is cancelled. Non-email changes advance the
// cursor without an upstream round-trip. The cursor is persisted after each
// batch (REQ-IMAP-IMP-74). The feed is that of principalID, and each change
// is handled with one copy of the account record that belongs to it. Draining
// stops once the account belongs to another principal; a change during which
// that happened stays ahead of the cursor. conn
// is owned by the caller (opened on demand, closed after this returns).
// Returns the sequence reached.
func (w *accountWorker) drainWriteBack(ctx context.Context, conn Conn, principalID store.PrincipalID, fromSeq uint64, changes []store.StateChange, batchSize int) uint64 {
	account := w.account()
	log := w.opts.log
	cursorKey := writeBackCursorKey(account.ID, principalID)

	for {
		rebound := false
		for _, ch := range changes {
			if ctx.Err() != nil {
				return fromSeq
			}
			current := w.account()
			if current.PrincipalID != principalID {
				rebound = true
				break
			}
			if ch.Kind == store.EntityKindEmail {
				w.status.setPhase(PhaseWriteback, w.opts.clk.Now())
				w.processWriteBack(ctx, conn, current, ch, store.MessageID(ch.EntityID))
				if w.account().PrincipalID != principalID {
					rebound = true
					break
				}
			}
			fromSeq = uint64(ch.Seq)
		}

		if setErr := w.opts.store.Meta().SetFTSCursor(ctx, cursorKey, fromSeq); setErr != nil && ctx.Err() == nil {
			log.Warn("imapimport: write-back: SetFTSCursor failed",
				slog.String("account_id", account.ID),
				slog.String("error", setErr.Error()),
			)
		}

		if rebound || len(changes) < batchSize || ctx.Err() != nil {
			return fromSeq
		}

		next, err := w.opts.store.Meta().ReadChangeFeedAll(
			ctx,
			principalID,
			store.ChangeSeq(fromSeq),
			batchSize,
		)
		if err != nil {
			if ctx.Err() == nil {
				log.Warn("imapimport: write-back: ReadChangeFeedAll error during drain",
					slog.String("account_id", account.ID),
					slog.String("error", err.Error()),
				)
			}
			return fromSeq
		}
		if len(next) == 0 {
			return fromSeq
		}
		changes = next
	}
}

// writeBackSleep waits for d or until ctx is cancelled. It returns false when
// ctx was cancelled (the caller should return).
func (w *accountWorker) writeBackSleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-w.opts.clk.After(d):
		return true
	}
}

// writeBackRetryDelay is the sleep after a ReadChangeFeedAll error.
const writeBackRetryDelay = 5 * writeBackPollDelay

// writeBackPollDelay is the idle sleep at the head of the change feed.
// Keep this short so flag changes propagate promptly.
const writeBackPollDelay = 2e9 // 2 seconds as nanoseconds (time.Duration)

// rowDivergent reports whether ms records a placement that herold redirected
// away from the folder's nominal mailbox (a spam verdict routing an
// INBOX-mapped insert to Junk, archive precedence): MappedMailboxID names a
// different mailbox than HeroldMailboxID. A zero MappedMailboxID predates the
// column and counts as non-divergent.
func rowDivergent(ms store.IMAPImportMessageState) bool {
	return ms.MappedMailboxID != 0 && ms.MappedMailboxID != ms.HeroldMailboxID
}

// writeBackRows returns this account's state rows for msgID in a
// deterministic order: non-divergent rows first, then by upstream folder and
// UID.
func (w *accountWorker) writeBackRows(ctx context.Context, msgID store.MessageID) ([]store.IMAPImportMessageState, error) {
	all, err := w.opts.store.Meta().ListIMAPImportMessageStatesByMessage(ctx, msgID)
	if err != nil {
		return nil, err
	}
	var rows []store.IMAPImportMessageState
	for _, r := range all {
		if r.AccountID == w.opts.account.ID {
			rows = append(rows, r)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		di, dj := rowDivergent(rows[i]), rowDivergent(rows[j])
		if di != dj {
			return !di
		}
		if rows[i].UpstreamFolder != rows[j].UpstreamFolder {
			return rows[i].UpstreamFolder < rows[j].UpstreamFolder
		}
		return rows[i].UpstreamUID < rows[j].UpstreamUID
	})
	return rows, nil
}

// rowBeyondFolderBound reports whether ms's UID is at or above its folder's
// last-known UIDNEXT, i.e. cannot name an upstream message (a ghost row).
// A folder without a cursor reports false here; callers that must be sure
// require the cursor themselves.
func (w *accountWorker) rowBeyondFolderBound(ctx context.Context, ms store.IMAPImportMessageState) bool {
	cur, found, err := w.opts.store.Meta().GetIMAPImportFolderCursor(ctx, ms.AccountID, ms.UpstreamFolder)
	if err != nil || !found || cur.UIDNext == 0 {
		return false
	}
	return uint64(ms.UpstreamUID) >= cur.UIDNext
}

// upstreamEnvelope fetches the envelope of the message at uid in the
// selected upstream folder. present is false when the folder holds no such
// UID. A non-nil error means the check could not run and nothing may be
// inferred.
func (w *accountWorker) upstreamEnvelope(ctx context.Context, conn Conn, uid imap.UID) (env envelopeFetchResult, present bool, err error) {
	envs, err := conn.UIDFetchEnvelope(ctx, []imap.UID{uid})
	if err != nil {
		return envelopeFetchResult{}, false, err
	}
	for _, e := range envs {
		if e.UID == uid {
			return e, true, nil
		}
	}
	return envelopeFetchResult{}, false, nil
}

// processWriteBack handles a single EntityKindEmail change. It looks up the
// IMAPImportMessageState and dispatches to the appropriate handler.
func (w *accountWorker) processWriteBack(ctx context.Context, conn Conn, account store.IMAPImportAccount, ch store.StateChange, msgID store.MessageID) {
	log := w.opts.log

	// Every state row this account holds for the message, in a fixed order
	// (writeBackRows). The database returns rows in no defined order, so the
	// row a single-row lookup happened to pick decided what got moved or
	// expunged upstream (re #558).
	rows, err := w.writeBackRows(ctx, msgID)
	if err != nil {
		log.Warn("imapimport: write-back: ListIMAPImportMessageStatesByMessage error",
			slog.String("account_id", account.ID),
			slog.Uint64("msg_id", uint64(msgID)),
			slog.String("error", err.Error()),
		)
		return
	}
	if len(rows) == 0 {
		// Message does not belong to this account — skip.
		return
	}

	switch ch.Op {
	case store.ChangeOpUpdated:
		// Could be a flag update or a mailbox membership change (move).
		// We dispatch both; the handlers are no-ops when irrelevant.
		w.reconcileMessageFlags(ctx, conn, account, msgID)
		for _, ms := range rows {
			w.writeBackMove(ctx, conn, account, ms, msgID)
		}

	case store.ChangeOpDestroyed:
		// A destroyed email change is also emitted when one mailbox
		// membership is removed from a message that lives on (every drag
		// to another folder removes the source membership). Only a message
		// that no longer exists in herold is expunged upstream; a message
		// that still exists had a membership removed, which is a move
		// (re #558). Expunging on a membership removal deleted whatever the
		// state row's UID named upstream, including an unrelated message.
		if _, gerr := w.opts.store.Meta().GetMessage(ctx, msgID); gerr == nil {
			for _, ms := range rows {
				w.writeBackMove(ctx, conn, account, ms, msgID)
			}
			return
		} else if !errors.Is(gerr, store.ErrNotFound) {
			log.Warn("imapimport: write-back: GetMessage error; skipping destroy",
				slog.String("account_id", account.ID),
				slog.Uint64("msg_id", uint64(msgID)),
				slog.String("error", gerr.Error()),
			)
			return
		}
		for _, ms := range rows {
			w.writeBackDestroy(ctx, conn, account, ms, msgID)
		}
	}
	// ChangeOpCreated: a newly-mirrored message was created by THIS worker;
	// no write-back needed (we own it).
}

// reconcileMessageFlags implements the REQ-IMAP-IMP-42 three-way flag
// reconcile for \Seen and \Flagged, scoped to the herold MESSAGE rather than
// to a single IMAPImportMessageState row (re #435). Message-ID dedup can
// fold two upstream copies (e.g. a To copy and a Cc copy landing in the same
// or different upstream folders) onto one herold message, which then carries
// one state row per copy. Reconciling one row at a time let a herold-side
// read reach only whichever copy a single-row lookup happened to pick,
// leaving the other row's LastSyncedFlags stuck at its ingest-time baseline;
// once that row's own upstream flags later drifted for any unrelated reason,
// its stale baseline made the down-sync side treat the drift as a fresh
// "both changed" conflict and let the still-unseen copy overwrite the read
// that had already been confirmed via the other copy.
//
// Called from both directions: the change-feed-driven write-back loop
// (herold-side changes) and the down-sync poll (upstream-side changes),
// so both share one reconcile outcome instead of drifting independently.
//
// The three-way decision runs once per herold message rather than once per
// row:
//   - A row with an outstanding local (herold-side) change relative to its
//     own LastSyncedFlags, whose own upstream copy has not independently
//     moved, gets herold's value pushed to it. This is safe and decided
//     per row: pushing is never wrong regardless of what any other row for
//     the same message is doing (REQ-IMAP-IMP-42, re #435: "a local read
//     is pushed to every upstream copy").
//   - When at least one row's own upstream copy moved (whether or not
//     herold also changed -- the same "both changed, upstream wins" rule
//     the single-row case has always applied), herold gets one coherent
//     outcome: the bitwise OR of EVERY row's CURRENT upstream flags for the
//     message, not only the rows that moved this round, so \Seen wins if
//     set on ANY copy -- a message read via any one of its upstream
//     placements has genuinely been read. A row that did not move this
//     round but still currently shows \Seen upstream keeps contributing
//     that \Seen bit to the vote; excluding it (voting only the movers)
//     let an already-confirmed read get dragged back to unseen by an
//     unrelated sibling clearing \Seen. The genuine "propagate to unseen"
//     case is unaffected: when every row's current upstream state is
//     unseen, the OR is unseen and herold follows. Per REQ-IMAP-IMP-42
//     ("an upstream-side change only wins when no local change is
//     outstanding on any of the rows"), the branch only triggers when at
//     least one row's own upstream copy moved; a row that is merely
//     catching up to herold (the push branch above) never triggers it.
func (w *accountWorker) reconcileMessageFlags(ctx context.Context, conn Conn, account store.IMAPImportAccount, msgID store.MessageID) {
	log := w.opts.log

	heroldMsg, err := w.opts.store.Meta().GetMessage(ctx, msgID)
	if err != nil {
		// Message already gone — nothing to do.
		return
	}
	heroldSynced := syncedFlagsFromStoreFlags(heroldMsg.Flags)

	allRows, err := w.opts.store.Meta().ListIMAPImportMessageStatesByMessage(ctx, msgID)
	if err != nil {
		log.Warn("imapimport: reconcile: ListIMAPImportMessageStatesByMessage failed",
			slog.String("account_id", account.ID),
			slog.Uint64("msg_id", uint64(msgID)),
			slog.String("error", err.Error()),
		)
		return
	}

	type rowView struct {
		ms              store.IMAPImportMessageState
		upstream        store.IMAPImportSyncedFlags
		localChanged    bool
		upstreamChanged bool
	}
	var views []rowView
	for _, r := range allRows {
		if r.AccountID != account.ID {
			// Belongs to a different import account; not ours to reconcile.
			continue
		}
		if w.rowBeyondFolderBound(ctx, r) {
			// A ghost row names no upstream message (re #558).
			continue
		}
		if _, err := conn.SelectReadWrite(ctx, r.UpstreamFolder); err != nil {
			log.Warn("imapimport: reconcile: SelectReadWrite failed",
				slog.String("account_id", account.ID),
				slog.String("folder", r.UpstreamFolder),
				slog.String("error", err.Error()),
			)
			continue
		}
		upstreamFlags, err := conn.UIDFetchFlags(ctx, imap.UID(r.UpstreamUID))
		if err != nil || upstreamFlags == nil {
			// Message gone upstream or fetch failed for this copy — skip it
			// this round; the others still get reconciled.
			continue
		}
		upstreamSynced := syncedFlagsFromIMAP(upstreamFlags)
		views = append(views, rowView{
			ms:              r,
			upstream:        upstreamSynced,
			localChanged:    heroldSynced != r.LastSyncedFlags&^store.IMAPImportFlagDeletionPending,
			upstreamChanged: upstreamSynced != r.LastSyncedFlags&^store.IMAPImportFlagDeletionPending,
		})
	}
	if len(views) == 0 {
		return
	}

	// Push branch: every row with an outstanding local change whose own
	// upstream copy has not independently moved. Independent per row.
	for i := range views {
		v := &views[i]
		if !v.localChanged || v.upstreamChanged {
			continue
		}
		if pushErr := w.pushFlagsToUpstream(ctx, conn, v.ms, heroldSynced); pushErr != nil {
			log.Warn("imapimport: write-back: push flags failed (will retry)",
				slog.String("account_id", account.ID),
				slog.Uint64("uid", uint64(v.ms.UpstreamUID)),
				slog.String("error", pushErr.Error()),
			)
			// Do NOT update last_synced — retry next tick. REQ-IMAP-IMP-42.
			continue
		}
		v.ms.LastSyncedFlags = heroldSynced | v.ms.LastSyncedFlags&store.IMAPImportFlagDeletionPending
		w.recordSyncedFlags(ctx, v.ms)
		observe.IMAPImportFlagsPropagatedTotal.WithLabelValues(account.ID, "up").Inc()
		// Mirror to live snapshot counter (REQ-IMAP-IMP-65).
		w.status.incPropagated(1)
	}

	// Upstream branch: triggered when at least one row's own upstream copy
	// moved this round, but the vote itself is OR-ed over every row's
	// CURRENT upstream flags -- including a row that did not change this
	// round. A row that is already caught up and still shows \Seen upstream
	// has genuinely confirmed that copy was read; excluding it from the vote
	// just because it happened not to move THIS round is what let a sibling
	// row's independent (and possibly unrelated) drift drag an
	// already-confirmed read back to unseen.
	var combined store.IMAPImportSyncedFlags
	var proposers []int
	sawConflict := false
	for i := range views {
		combined |= views[i].upstream
	}
	for i := range views {
		v := &views[i]
		if !v.upstreamChanged {
			continue
		}
		proposers = append(proposers, i)
		if v.localChanged {
			sawConflict = true
		}
	}
	if len(proposers) == 0 {
		return
	}

	// The applied value (not the raw combined one) is recorded as
	// LastSyncedFlags -- see applyUpstreamFlagsToHerold's \Sent-role
	// exception (re #316).
	applied := w.applyUpstreamFlagsToHerold(ctx, account, views[proposers[0]].ms, combined, heroldMsg)
	for _, i := range proposers {
		v := &views[i]
		v.ms.LastSyncedFlags = applied | v.ms.LastSyncedFlags&store.IMAPImportFlagDeletionPending
		w.recordSyncedFlags(ctx, v.ms)
	}
	observe.IMAPImportFlagsPropagatedTotal.WithLabelValues(account.ID, "down").Inc()
	if sawConflict {
		log.Info("imapimport: reconcile: flag conflict; upstream wins",
			slog.String("account_id", account.ID),
			slog.Uint64("msg_id", uint64(msgID)),
		)
		observe.IMAPImportConflictsTotal.WithLabelValues(account.ID, "flag").Inc()
	}
}

// writeBackMove checks whether the herold-side mailbox membership has
// changed and, if so, issues a UID MOVE to the upstream.
// REQ-IMAP-IMP-43.
func (w *accountWorker) writeBackMove(ctx context.Context, conn Conn, account store.IMAPImportAccount, ms store.IMAPImportMessageState, msgID store.MessageID) {
	log := w.opts.log

	// Fetch herold message to find its current mailbox.
	heroldMsg, err := w.opts.store.Meta().GetMessage(ctx, msgID)
	if err != nil {
		return
	}

	// This state row addresses the membership at ms.HeroldMailboxID, not
	// whichever membership GetMessage's convenience MailboxID field
	// happens to name (the lowest-id one across ALL current
	// memberships). A Gmail-label import can give the message several
	// simultaneous memberships, each write-back-tracked by its own
	// state row (re #472); comparing the convenience field against
	// ms.HeroldMailboxID would read an unrelated, unchanged membership
	// as a move (issuing a spurious upstream MOVE) whenever that
	// membership's id is lower than the tracked one. Check the full
	// membership set instead: if ms.HeroldMailboxID is still present,
	// this row's membership has not moved, full stop.
	for _, mm := range heroldMsg.Mailboxes {
		if mm.MailboxID == ms.HeroldMailboxID {
			return
		}
	}

	// The tracked membership is gone -- it moved (or, for a
	// single-membership message, simply became heroldMsg's one
	// remaining membership). Mirrors applyUpstreamFlagsToHerold's
	// fallback above: when several memberships remain, the convenience
	// field's pick is the best available guess for the destination.
	newMailboxID := heroldMsg.MailboxID

	// Find the upstream folder that corresponds to the new herold mailbox.
	newUpstreamFolder, err := w.reverseMapMailbox(ctx, account, newMailboxID)
	if err != nil {
		log.Debug("imapimport: write-back: move: no upstream mapping for new mailbox",
			slog.String("account_id", account.ID),
			slog.Uint64("mailbox_id", uint64(newMailboxID)),
		)
		return
	}

	if newUpstreamFolder == ms.UpstreamFolder {
		return // no change needed
	}

	// Select source folder read-write.
	if _, err := conn.SelectReadWrite(ctx, ms.UpstreamFolder); err != nil {
		log.Warn("imapimport: write-back: move SelectReadWrite failed",
			slog.String("account_id", account.ID),
			slog.String("folder", ms.UpstreamFolder),
			slog.String("error", err.Error()),
		)
		return
	}

	// A UID MOVE of a UID the folder does not hold (or holds for a different
	// message) succeeds as a no-op, so confirm the row addresses this
	// message before acting on it. A row that does not is a ghost: drop it
	// (re #558).
	// A row with a recorded identity (re #561) must also still name that
	// message; a row without one is judged by the herold message's own
	// Message-ID alone.
	upEnv, present, ierr := w.upstreamEnvelope(ctx, conn, imap.UID(ms.UpstreamUID))
	if ierr != nil {
		log.Warn("imapimport: write-back: move: upstream identity check failed; skipping",
			slog.String("account_id", account.ID),
			slog.String("folder", ms.UpstreamFolder),
			slog.Uint64("uid", uint64(ms.UpstreamUID)),
			slog.String("error", ierr.Error()),
		)
		return
	}
	upMsgID := upEnv.MessageID
	same := true
	if hid := mailparse.NormalizeMessageID(heroldMsg.Envelope.MessageID); hid != "" && upMsgID != "" && upMsgID != hid {
		same = false
	}
	if rowHasUpstreamIdentity(ms) && present && upMsgID != ms.UpstreamMessageID {
		same = false
	}
	if present && same && rowHasUpstreamIdentity(ms) && !rowMatchesUpstream(ms, upEnv) {
		// Same Message-ID, different size: the row may still name this
		// message (an upstream that reports sizes differently), so keep it
		// and leave the message where it is.
		observe.IMAPImportWriteBackFailuresTotal.WithLabelValues(account.ID, "identity_size_mismatch").Inc()
		log.Warn("imapimport: write-back: move: upstream size differs from the recorded identity; skipping move",
			slog.String("account_id", account.ID),
			slog.Uint64("msg_id", uint64(msgID)),
			slog.String("folder", ms.UpstreamFolder),
			slog.Uint64("uid", uint64(ms.UpstreamUID)),
		)
		return
	}
	if !present || !same {
		log.Warn("imapimport: write-back: move: state row does not address this message upstream; dropping row",
			slog.String("account_id", account.ID),
			slog.Uint64("msg_id", uint64(msgID)),
			slog.String("folder", ms.UpstreamFolder),
			slog.Uint64("uid", uint64(ms.UpstreamUID)),
			slog.Bool("present", present),
			slog.String("upstream_message_id", upMsgID),
		)
		if derr := w.opts.store.Meta().DeleteIMAPImportMessageState(ctx, ms.AccountID, ms.UpstreamFolder, ms.UpstreamUID); derr != nil && !errors.Is(derr, store.ErrNotFound) {
			log.Warn("imapimport: write-back: failed to delete ghost message_state row",
				slog.String("account_id", account.ID),
				slog.String("error", derr.Error()),
			)
		}
		return
	}

	if moveErr, permanent := w.moveWithTryCreate(ctx, conn, imap.UID(ms.UpstreamUID), newUpstreamFolder); moveErr != nil {
		log.Warn("imapimport: write-back: UID MOVE failed (best-effort)",
			slog.String("account_id", account.ID),
			slog.Uint64("uid", uint64(ms.UpstreamUID)),
			slog.String("dest", newUpstreamFolder),
			slog.String("error", moveErr.Error()),
		)
		// A failed best-effort MOVE is a membership conflict: the message may
		// have moved (or been expunged) upstream, in which case the upstream
		// location wins and the download reconcile fixes herold on the next
		// pass (REQ-IMAP-IMP-43, upstream-authoritative). Count it under the
		// "move" kind so it is observable alongside flag conflicts
		// (REQ-IMAP-IMP-63). Do not update state — retry next reconcile.
		observe.IMAPImportConflictsTotal.WithLabelValues(account.ID, "move").Inc()
		if permanent {
			// moveWithTryCreate already tried to create the missing target
			// mailbox and retry once; a permanent failure means the target
			// still cannot be reached (e.g. the upstream account has no
			// permission to create mailboxes). Surface it as a per-account
			// counter distinct from the generic move-conflict signal above,
			// so an operator can tell "the two sides briefly disagreed" from
			// "this account's write-back is stuck" (re #377).
			observe.IMAPImportWriteBackFailuresTotal.WithLabelValues(account.ID, "move").Inc()
			w.status.incWriteBackFailures(1)
		}
		return
	}

	// The upstream server assigned the moved copy a fresh UID in the
	// destination folder; the row keyed (source folder, source UID) no longer
	// addresses anything. Recording the source UID under the destination folder
	// would track a UID that names a different message (or none) there, and the
	// next down-sync would read the absent UID as an upstream expunge and remove
	// the message's only herold membership (re #558). Drop the stale row; the
	// next sync of the destination folder ingests the moved copy, dedups it onto
	// this herold message and records a row with the real UID.
	if derr := w.opts.store.Meta().DeleteIMAPImportMessageState(ctx, ms.AccountID, ms.UpstreamFolder, ms.UpstreamUID); derr != nil && !errors.Is(derr, store.ErrNotFound) {
		log.Warn("imapimport: write-back: failed to delete moved message_state row",
			slog.String("account_id", account.ID),
			slog.String("upstream_folder", ms.UpstreamFolder),
			slog.Uint64("uid", uint64(ms.UpstreamUID)),
			slog.String("error", derr.Error()),
		)
	}
}

// moveWithTryCreate issues UID MOVE to destMailbox on the currently-selected
// mailbox. When the upstream responds NO [TRYCREATE] (RFC 3501: the target
// mailbox does not exist), it issues CREATE for destMailbox once and retries
// the MOVE. Returns the final error (nil on success) and whether the failure
// is permanent: true when CREATE itself failed, or the retried MOVE still
// failed after a successful CREATE -- both cases need operator attention,
// unlike an ordinary move conflict (the message already moved or was
// expunged upstream) where the upstream-authoritative reconcile fixes herold
// on its own. REQ-IMAP-IMP-43, re #377.
func (w *accountWorker) moveWithTryCreate(ctx context.Context, conn Conn, uid imap.UID, destMailbox string) (err error, permanent bool) {
	moveErr := conn.UIDMove(ctx, uid, destMailbox)
	if moveErr == nil {
		return nil, false
	}

	var imapErr *imap.Error
	if !errors.As(moveErr, &imapErr) || imapErr.Code != imap.ResponseCodeTryCreate {
		return moveErr, false
	}

	if createErr := conn.Create(ctx, destMailbox); createErr != nil {
		return fmt.Errorf("imapimport: CREATE %q after TRYCREATE: %w (move error: %s)", destMailbox, createErr, moveErr), true
	}
	if retryErr := conn.UIDMove(ctx, uid, destMailbox); retryErr != nil {
		return fmt.Errorf("imapimport: UID MOVE -> %q after CREATE: %w", destMailbox, retryErr), true
	}
	return nil, false
}

// writeBackDestroy handles a ChangeOpDestroyed change on the herold side.
// REQ-IMAP-IMP-44.
func (w *accountWorker) writeBackDestroy(ctx context.Context, conn Conn, account store.IMAPImportAccount, ms store.IMAPImportMessageState, msgID store.MessageID) {
	log := w.opts.log

	if !account.DeletePropagates {
		// Delete-locally-only mode: do nothing upstream. REQ-IMAP-IMP-44.
		return
	}

	// Never expunge through a row that may not address this message
	// upstream (re #558): a divergent row records a placement herold
	// redirected, and a row whose UID is not below its folder's UIDNEXT is a
	// ghost. The message is gone from herold, so the upstream message's
	// identity is verified below against live herold messages instead.
	if rowDivergent(ms) {
		log.Info("imapimport: write-back: destroy: skipping divergent state row",
			slog.String("account_id", account.ID),
			slog.Uint64("msg_id", uint64(msgID)),
			slog.String("folder", ms.UpstreamFolder),
		)
		return
	}
	cur, curFound, cerr := w.opts.store.Meta().GetIMAPImportFolderCursor(ctx, account.ID, ms.UpstreamFolder)
	if cerr != nil || !curFound || cur.UIDNext == 0 || uint64(ms.UpstreamUID) >= cur.UIDNext {
		log.Info("imapimport: write-back: destroy: state row is not provably within the folder; skipping",
			slog.String("account_id", account.ID),
			slog.Uint64("msg_id", uint64(msgID)),
			slog.String("folder", ms.UpstreamFolder),
			slog.Uint64("uid", uint64(ms.UpstreamUID)),
		)
		return
	}

	// Select the upstream folder read-write.
	si, err := conn.SelectReadWrite(ctx, ms.UpstreamFolder)
	if err != nil {
		log.Warn("imapimport: write-back: destroy SelectReadWrite failed",
			slog.String("account_id", account.ID),
			slog.String("folder", ms.UpstreamFolder),
			slog.String("error", err.Error()),
		)
		return
	}
	// UIDs are only meaningful within one UIDVALIDITY: after a rollover the
	// row's UID names unrelated mail.
	if cur.UIDValidity != uint64(si.UIDValidity) {
		log.Warn("imapimport: write-back: destroy: folder UIDVALIDITY differs from the cursor; skipping expunge",
			slog.String("account_id", account.ID),
			slog.Uint64("msg_id", uint64(msgID)),
			slog.String("folder", ms.UpstreamFolder),
		)
		return
	}

	uid := imap.UID(ms.UpstreamUID)

	// Expunge only the message the state row was created from: the upstream
	// message at this UID must match the Message-ID and size recorded when
	// the row was created (re #561). A row without a recorded identity, an
	// upstream message without a Message-ID, or any mismatch names mail that
	// cannot be tied to the deleted herold message.
	if !rowHasUpstreamIdentity(ms) {
		log.Warn("imapimport: write-back: destroy: state row has no recorded upstream identity; skipping expunge",
			slog.String("account_id", account.ID),
			slog.Uint64("msg_id", uint64(msgID)),
			slog.String("folder", ms.UpstreamFolder),
			slog.Uint64("uid", uint64(uid)),
		)
		return
	}
	upEnv, present, ierr := w.upstreamEnvelope(ctx, conn, uid)
	upMsgID := upEnv.MessageID
	if ierr != nil {
		log.Warn("imapimport: write-back: destroy: upstream identity check failed; skipping",
			slog.String("account_id", account.ID),
			slog.Uint64("uid", uint64(uid)),
			slog.String("error", ierr.Error()),
		)
		return
	}
	if !present {
		return // already gone upstream
	}
	if upMsgID == ms.UpstreamMessageID && upEnv.Size != ms.UpstreamSize {
		// Same Message-ID, different size: possibly the same message seen
		// through a server that reports sizes differently, possibly a resend.
		// Either way nothing is expunged; count it so a propagation that is
		// silently disabled for this reason shows up.
		observe.IMAPImportWriteBackFailuresTotal.WithLabelValues(account.ID, "identity_size_mismatch").Inc()
	}
	if upMsgID == "" || !rowMatchesUpstream(ms, upEnv) {
		log.Warn("imapimport: write-back: destroy: upstream message does not match the recorded identity; skipping expunge",
			slog.String("account_id", account.ID),
			slog.Uint64("msg_id", uint64(msgID)),
			slog.String("folder", ms.UpstreamFolder),
			slog.Uint64("uid", uint64(uid)),
			slog.Bool("upstream_has_message_id", upMsgID != ""),
		)
		return
	}
	// A live herold message with this Message-ID keeps the upstream copy. The
	// principal of the feed is asked, and the account's present one as well
	// when the account was rebound meanwhile: the upstream mailbox is the
	// account's.
	owners := []store.PrincipalID{store.PrincipalID(account.PrincipalID)}
	if current := store.PrincipalID(w.account().PrincipalID); current != owners[0] {
		owners = append(owners, current)
	}
	for _, owner := range owners {
		if _, lerr := w.opts.store.Meta().GetMessageByMessageIDHeader(ctx, owner, upMsgID); lerr == nil {
			log.Warn("imapimport: write-back: destroy: upstream message is a live herold message; skipping expunge",
				slog.String("account_id", account.ID),
				slog.Uint64("msg_id", uint64(msgID)),
				slog.String("folder", ms.UpstreamFolder),
				slog.Uint64("uid", uint64(uid)),
			)
			return
		} else if !errors.Is(lerr, store.ErrNotFound) {
			log.Warn("imapimport: write-back: destroy: live-message lookup failed; skipping",
				slog.String("account_id", account.ID),
				slog.String("error", lerr.Error()),
			)
			return
		}
	}

	// Mark \Deleted.
	if storeErr := conn.UIDStoreFlags(ctx, uid, imap.StoreFlagsAdd, []imap.Flag{imap.FlagDeleted}); storeErr != nil {
		log.Warn("imapimport: write-back: UID STORE \\Deleted failed (best-effort)",
			slog.String("account_id", account.ID),
			slog.Uint64("uid", uint64(uid)),
			slog.String("error", storeErr.Error()),
		)
		// Best-effort: if STORE failed, EXPUNGE won't land either. Log the
		// documented consequence (message will re-mirror on next download).
		log.Info("imapimport: write-back: destroy: EXPUNGE skipped because STORE failed; message may re-mirror",
			slog.String("account_id", account.ID),
			slog.Uint64("msg_id", uint64(msgID)),
		)
		return
	}

	// EXPUNGE.
	if expErr := conn.UIDExpunge(ctx, uid); expErr != nil {
		log.Warn("imapimport: write-back: UID EXPUNGE failed (best-effort; message may re-mirror)",
			slog.String("account_id", account.ID),
			slog.Uint64("uid", uint64(uid)),
			slog.String("error", expErr.Error()),
		)
	}
}

// pushFlagsToUpstream issues the UID STORE commands needed to make the
// upstream \Seen / \Flagged state match heroldDesired.
func (w *accountWorker) pushFlagsToUpstream(ctx context.Context, conn Conn, ms store.IMAPImportMessageState, heroldDesired store.IMAPImportSyncedFlags) error {
	uid := imap.UID(ms.UpstreamUID)

	if heroldDesired.HasSeen() {
		if err := conn.UIDStoreFlags(ctx, uid, imap.StoreFlagsAdd, []imap.Flag{imap.FlagSeen}); err != nil {
			return err
		}
	} else {
		if err := conn.UIDStoreFlags(ctx, uid, imap.StoreFlagsDel, []imap.Flag{imap.FlagSeen}); err != nil {
			return err
		}
	}

	if heroldDesired.HasFlagged() {
		if err := conn.UIDStoreFlags(ctx, uid, imap.StoreFlagsAdd, []imap.Flag{imap.FlagFlagged}); err != nil {
			return err
		}
	} else {
		if err := conn.UIDStoreFlags(ctx, uid, imap.StoreFlagsDel, []imap.Flag{imap.FlagFlagged}); err != nil {
			return err
		}
	}
	return nil
}

// applyUpstreamFlagsToHerold updates the herold-side \Seen / \Flagged to
// match the upstream value. Called on conflict-upstream-wins and on
// upstream-only-changed paths. REQ-IMAP-IMP-42.
//
// Returns the synced-flags value actually applied, which the caller must
// record as LastSyncedFlags: a message the principal sent never has its
// $seen cleared by an upstream reconcile, on ANY of its memberships (re
// #316, extended to every membership and every importer path in #376's
// second round -- own-sent mail has no "unread from a correspondent"
// meaning; herold's $seen is authoritative for it), so the effective value
// can diverge from the raw upstreamSynced the caller fetched. Recording
// anything other than the effective value for the addressed membership would
// reintroduce the durability bug: the next reconcile would see herold's
// forced $seen as a spurious conflict against a stale upstream-only baseline
// and clear it right back.
func (w *accountWorker) applyUpstreamFlagsToHerold(ctx context.Context, account store.IMAPImportAccount, ms store.IMAPImportMessageState, upstreamSynced store.IMAPImportSyncedFlags, heroldMsg store.Message) store.IMAPImportSyncedFlags {
	log := w.opts.log
	principalID := store.PrincipalID(account.PrincipalID)

	// The first round of #316/#376 scoped the $seen exclusion to "the
	// membership named by this state row lives in a \Sent-role mailbox",
	// which left every OTHER membership of the same message (a dedup-added
	// INBOX copy, the provenance label) exposed to exactly the durability
	// bug the original #316 fix closed for Sent. Scope it to the message
	// instead: any current membership in a \Sent-role mailbox, or a From
	// naming one of the principal's own identities.
	principalSent := w.messageIsPrincipalSent(ctx, principalID, heroldMsg)
	if principalSent {
		upstreamSynced |= store.IMAPImportFlagSeen
	}

	var flagAdd, flagClear store.MessageFlags

	if upstreamSynced.HasSeen() {
		flagAdd |= store.MessageFlagSeen
	} else {
		flagClear |= store.MessageFlagSeen
	}
	if upstreamSynced.HasFlagged() {
		flagAdd |= store.MessageFlagFlagged
	} else {
		flagClear |= store.MessageFlagFlagged
	}

	// The membership this state row addresses: ms.HeroldMailboxID when the
	// message still carries it (the common case), else the representative
	// membership GetMessage returned (heroldMsg.MailboxID/Flags) as a
	// fallback for a state row whose membership has since moved.
	targetMailboxID := heroldMsg.MailboxID
	currentFlags := heroldMsg.Flags
	for _, mm := range heroldMsg.Mailboxes {
		if mm.MailboxID == ms.HeroldMailboxID {
			targetMailboxID = mm.MailboxID
			currentFlags = mm.Flags
			break
		}
	}

	if flagAdd != 0 || flagClear != 0 {
		// Compute actual delta against herold-current flags to avoid
		// spurious writes.
		currentSeen := currentFlags&store.MessageFlagSeen != 0
		currentFlagged := currentFlags&store.MessageFlagFlagged != 0
		desiredSeen := upstreamSynced.HasSeen()
		desiredFlagged := upstreamSynced.HasFlagged()

		var realAdd, realClear store.MessageFlags
		if desiredSeen && !currentSeen {
			realAdd |= store.MessageFlagSeen
		} else if !desiredSeen && currentSeen {
			realClear |= store.MessageFlagSeen
		}
		if desiredFlagged && !currentFlagged {
			realAdd |= store.MessageFlagFlagged
		} else if !desiredFlagged && currentFlagged {
			realClear |= store.MessageFlagFlagged
		}
		if realAdd != 0 || realClear != 0 {
			if _, err := w.opts.store.Meta().UpdateMessageFlags(
				ctx,
				heroldMsg.ID,
				targetMailboxID,
				realAdd, realClear,
				nil, nil,
				0, // no UNCHANGEDSINCE constraint
			); err != nil {
				log.Warn("imapimport: write-back: UpdateMessageFlags (herold) failed",
					slog.String("account_id", account.ID),
					slog.Uint64("msg_id", uint64(heroldMsg.ID)),
					slog.String("error", err.Error()),
				)
			}
		}
	}

	if principalSent {
		// Sweep every OTHER current membership too: none of them may lose
		// $seen either, regardless of which specific state row triggered
		// this reconcile (re #376, second round).
		for _, mm := range heroldMsg.Mailboxes {
			if mm.MailboxID == targetMailboxID || mm.Flags&store.MessageFlagSeen != 0 {
				continue
			}
			if _, err := w.opts.store.Meta().UpdateMessageFlags(
				ctx, heroldMsg.ID, mm.MailboxID, store.MessageFlagSeen, 0, nil, nil, 0,
			); err != nil {
				log.Warn("imapimport: write-back: failed to force $seen on principal-sent membership",
					slog.String("account_id", account.ID),
					slog.Uint64("msg_id", uint64(heroldMsg.ID)),
					slog.Uint64("mailbox_id", uint64(mm.MailboxID)),
					slog.String("error", err.Error()),
				)
			}
		}
	}

	return upstreamSynced
}

// recordSyncedFlags persists ms.LastSyncedFlags on the row ms was read from.
// The write touches that one column and applies only while the row still
// exists and still names ms.HeroldMessageID, so a row the sync goroutine
// deleted, an identity it recorded or a membership change made while the
// write-back held ms across an upstream round trip is left as it is (re #563).
func (w *accountWorker) recordSyncedFlags(ctx context.Context, ms store.IMAPImportMessageState) {
	if _, err := w.opts.store.Meta().SetIMAPImportMessageStateFlags(ctx,
		ms.AccountID, ms.UpstreamFolder, ms.UpstreamUID, ms.HeroldMessageID, ms.LastSyncedFlags); err != nil && ctx.Err() == nil {
		w.opts.log.Warn("imapimport: write-back: SetIMAPImportMessageStateFlags failed",
			slog.String("account_id", w.opts.account.ID),
			slog.String("error", err.Error()),
		)
	}
}

// reverseMapMailbox finds the upstream folder name corresponding to a herold
// MailboxID, using the inverse of the folder map.
func (w *accountWorker) reverseMapMailbox(ctx context.Context, account store.IMAPImportAccount, heroldMailboxID store.MailboxID) (string, error) {

	folderMap, err := w.opts.store.Meta().GetIMAPImportFolderMap(ctx, account.ID)
	if err != nil {
		return "", fmt.Errorf("GetIMAPImportFolderMap: %w", err)
	}

	// Look up the mailbox name from the store.
	mbs, err := w.opts.store.Meta().ListMailboxes(ctx, store.PrincipalID(account.PrincipalID))
	if err != nil {
		return "", fmt.Errorf("ListMailboxes: %w", err)
	}
	var heroldName string
	for _, mb := range mbs {
		if mb.ID == heroldMailboxID {
			heroldName = mb.Name
			break
		}
	}
	if heroldName == "" {
		return "", fmt.Errorf("mailbox %d not found", heroldMailboxID)
	}

	// Reverse lookup: find an upstream folder mapped to this herold name.
	for _, e := range folderMap {
		if strings.EqualFold(e.HeroldMailboxName, heroldName) {
			return e.UpstreamFolder, nil
		}
	}
	// Default: name-equals-name.
	return heroldName, nil
}

// syncedFlagsFromStoreFlags converts store.MessageFlags to
// IMAPImportSyncedFlags (only \Seen and \Flagged).
func syncedFlagsFromStoreFlags(flags store.MessageFlags) store.IMAPImportSyncedFlags {
	var sf store.IMAPImportSyncedFlags
	if flags&store.MessageFlagSeen != 0 {
		sf |= store.IMAPImportFlagSeen
	}
	if flags&store.MessageFlagFlagged != 0 {
		sf |= store.IMAPImportFlagFlagged
	}
	return sf
}
