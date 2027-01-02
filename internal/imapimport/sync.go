package imapimport

// sync.go implements the per-account download path (sub-step 3b):
//
//   - folder mapping (REQ-IMAP-IMP-10/12)
//   - horizon-bounded backfill (REQ-IMAP-IMP-17/19)
//   - forward sync (REQ-IMAP-IMP-34)
//   - UIDVALIDITY rollover handling (REQ-IMAP-IMP-35)
//   - as-synced ingest via Blobs.Put + Meta().InsertMessage (decision 1)
//   - dedup by Message-ID with blob-hash fallback (REQ-IMAP-IMP-30)
//   - categoriser seam for new INBOX-mapped mail (REQ-IMAP-IMP-31)
//   - per-folder cursor persistence
//   - metrics: messages_fetched_total, fetch_duration_seconds,
//     backfill_remaining

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"time"

	imap "github.com/emersion/go-imap/v2"

	"github.com/hanshuebner/herold/internal/extimg"
	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/spam"
	"github.com/hanshuebner/herold/internal/store"
)

// syncAllFolders drives a complete sync pass for every folder that maps
// to a herold mailbox for the given account. It replaces the
// connect-then-disconnect stub in accountWorker.attempt for 3b+.
//
// The conn must already be authenticated and in the "Authenticated" state
// (no mailbox selected). Returns nil on success. A partial failure on one
// folder is logged and does not abort the other folders.
//
// When the upstream is detected as Gmail (X-GM-EXT-1 capability +
// [Gmail]/All Mail folder), this function delegates to syncAllFoldersGmail
// (gmail.go) which skips per-label folders and uses All Mail as the
// canonical body source. All non-Gmail upstreams proceed through the
// original per-folder loop below. (REQ-IMAP-IMP-50/51.)
func (w *accountWorker) syncAllFolders(ctx context.Context, conn Conn) error {
	if err := w.refreshBinding(ctx); err != nil {
		return fmt.Errorf("imapimport: refresh owner and label: %w", err)
	}
	account := w.account()
	log := w.opts.log

	// Enumerate upstream folders (needed for both Gmail detection and the
	// default per-folder loop).
	folders, err := conn.List(ctx)
	if err != nil {
		return fmt.Errorf("imapimport: LIST: %w", err)
	}

	// Gmail detection: gate ALL Gmail-specific behaviour on this check.
	// When the upstream advertises X-GM-EXT-1, use true per-message label
	// placement via X-GM-LABELS (REQ-IMAP-IMP-53), which supersedes the
	// folder-based interim placement (REQ-IMAP-IMP-50/51). syncAllFoldersGmailLabels
	// itself falls back to folder-based placement when no [Gmail]/All Mail folder
	// is present. Non-Gmail upstreams use the general per-folder loop below, which
	// is the folder-based fallback for any server without X-GM-EXT-1.
	if isGmailServer(conn.Caps(), folders, account.Host) {
		log.Info("imapimport: Gmail detected; using X-GM-LABELS per-message placement",
			slog.String("account_id", account.ID),
			slog.String("host", account.Host),
		)
		return w.syncAllFoldersGmailLabels(ctx, conn, folders)
	}

	// Non-Gmail path: standard per-folder loop.

	// Build the effective folder mapping: upstream name -> herold name.
	// Precedence (REQ-IMAP-IMP-10/11): per-account map wins over the
	// operator's system-wide default-for-host map, which wins over the
	// name-equals-name fallback applied below.
	folderMap, err := w.opts.store.Meta().GetIMAPImportFolderMap(ctx, account.ID)
	if err != nil {
		return fmt.Errorf("imapimport: GetIMAPImportFolderMap: %w", err)
	}
	mapping := make(map[string]string)
	for k, v := range w.opts.cfg.IMAPImportDefaultFolderMapFor(account.Host) {
		mapping[k] = v
	}
	for _, e := range folderMap {
		mapping[e.UpstreamFolder] = e.HeroldMailboxName
	}

	// Reset the per-pass backfill-remaining accumulator; each folder adds its
	// count and we publish the account-wide sum to the gauge below (D6).
	w.backfillRemaining = 0

	// excludedFolders is the per-account no-sync set (re #303/#305): an
	// excluded folder is never SELECTed, so it gets no cursor row and no
	// message_state rows. A folder that was already synced before it became
	// excluded is cleaned up below rather than just skipped.
	excludedFolders := make(map[string]bool, len(account.ExcludedFolders))
	for _, f := range account.ExcludedFolders {
		excludedFolders[f] = true
	}

	var lastErr error
	for _, fi := range folders {
		// Skip \NoSelect mailboxes (e.g. hierarchy-only nodes).
		if hasAttr(fi.Attrs, imap.MailboxAttrNoSelect) {
			continue
		}
		if excludedFolders[fi.Name] {
			w.excludeFolderCleanup(ctx, fi.Name)
			continue
		}
		heroldName, ok := mapping[fi.Name]
		if !ok {
			// Default: same name (REQ-IMAP-IMP-10/12).
			heroldName = fi.Name
		}
		// Update live status so observers see which folder is active.
		w.status.setSyncingFolder(fi.Name)
		if err := w.syncFolder(ctx, conn, fi.Name, heroldName); err != nil {
			log.Warn("imapimport: folder sync failed (continuing)",
				slog.String("account_id", account.ID),
				slog.String("upstream_folder", fi.Name),
				slog.String("herold_mailbox", heroldName),
				slog.String("error", err.Error()),
			)
			lastErr = err
		}
	}
	// Publish the account-wide backfill-remaining gauge (REQ-IMAP-IMP-63).
	observe.IMAPImportBackfillRemaining.WithLabelValues(account.ID).Set(float64(w.backfillRemaining))
	return lastErr
}

// syncFolder syncs one upstream folder into the named herold mailbox.
//
// The sync has two phases:
//
//  1. Initial / rollover (cursor.HighWaterUID == 0): SEARCH SINCE floor to
//     get all in-horizon UIDs and ingest them. This is the historical
//     backfill: the LLM categoriser is NOT run across it (REQ-IMAP-IMP-31),
//     unless the folder was already initialised on a prior pass (an
//     already-known but previously-empty folder receiving its first live
//     mail). Both low_water and high_water are set from the result.
//
//  2. Incremental (cursor already set):
//     a. Backfill extension (REQ-IMAP-IMP-19): if the floor date was lowered
//     since the last sync, SEARCH SINCE new_floor returns UIDs below
//     current low_water; fetch and ingest those as backfill
//     (categorise=false, so the categoriser is NOT called).
//     b. Forward sync (REQ-IMAP-IMP-34): fetch UIDs > high_water (new mail);
//     these are genuine live arrivals on an already-initialised folder, so
//     the categoriser IS called for INBOX-mapped mail (categorise=true).
//
// The categoriser gate (REQ-IMAP-IMP-31 / D1): categorisation runs ONLY for
// genuinely-new live arrivals — mail that turns up after the folder's first
// sync has completed — and NEVER across the initial/historical backfill. The
// signal for "the folder was already initialised before this pass" is whether
// a cursor row already existed (found); a brand-new folder and a UIDVALIDITY
// rollover both reset that to false so their (re)mirror is treated as backfill.
//
// The cursor is persisted at the end of each folder. REQ-IMAP-IMP-74.
func (w *accountWorker) syncFolder(ctx context.Context, conn Conn, upstreamFolder, heroldMailbox string) error {
	account := w.account()
	log := w.opts.log
	accountID := account.ID

	start := w.opts.clk.Now()

	// 1. SELECT (read-only).
	si, err := conn.Select(ctx, upstreamFolder)
	if err != nil {
		return err
	}

	// 2. Load cursor; detect UIDVALIDITY rollover.
	cursor, found, err := w.opts.store.Meta().GetIMAPImportFolderCursor(ctx, accountID, upstreamFolder)
	if err != nil {
		return fmt.Errorf("imapimport: GetIMAPImportFolderCursor: %w", err)
	}
	if found && cursor.UIDValidity != uint64(si.UIDValidity) {
		// UIDVALIDITY rolled over: invalidate previous UID map
		// (REQ-IMAP-IMP-35). The cursor is reset; the initial-sync path
		// below re-fetches from the horizon floor. Dedup prevents duplicates.
		log.Info("imapimport: UIDVALIDITY rollover; resetting cursor",
			slog.String("account_id", accountID),
			slog.String("upstream_folder", upstreamFolder),
			slog.Uint64("old_uidvalidity", cursor.UIDValidity),
			slog.Uint64("new_uidvalidity", uint64(si.UIDValidity)),
		)
		cursor = store.IMAPImportFolderCursor{}
		found = false
	}
	if !found {
		cursor = store.IMAPImportFolderCursor{
			AccountID:      accountID,
			UpstreamFolder: upstreamFolder,
			UIDValidity:    uint64(si.UIDValidity),
		}
	}

	floorDate := account.BackfillFloorDate
	backfillNewCount := 0
	forwardNewCount := 0

	// folderInitialised is true when a cursor row already existed before this
	// pass, i.e. the folder has been synced at least once. It is the gate for
	// LLM categorisation (REQ-IMAP-IMP-31 / D1): the initial/historical
	// backfill of a fresh folder (and a forced re-sync after a UIDVALIDITY
	// rollover, where found was reset to false above) must NOT be categorised;
	// only mail arriving on an already-initialised folder is.
	folderInitialised := found

	// inHorizonUIDs holds the result of the most recent UID SEARCH SINCE
	// <floor> in this pass; it is used at persistCursor to compute the
	// backfill-remaining gauge (REQ-IMAP-IMP-63 / D6). Nil when the pass did
	// not search (empty mailbox, or a forward-only incremental pass whose
	// backfill is already complete) — in which case the remaining count is 0.
	var inHorizonUIDs []imap.UID

	// highWaterFailedUID is the smallest UID, from the initial-sync or
	// forward-sync batch, whose ingest failed this pass (0 if none). It
	// caps the high-water advance below at persistCursor so the failed
	// message stays strictly above high_water and is refetched on the next
	// pass rather than being silently skipped past the mark (re #279).
	// Backfill-extension failures (historical UIDs, always far below any
	// existing high_water) intentionally do not feed this cap — clamping
	// high_water to a low historical UID would stall forward sync for
	// every subsequently-arriving message too.
	var highWaterFailedUID uint64

	// currentUpstreamUIDs holds the full current UID set of the folder (no
	// SINCE bound), populated only on an incremental pass's forward-sync
	// search below. It is the base set for upstream-expunge reconciliation
	// (re #303): a message_state row whose UID is absent from this set was
	// expunged upstream since the last sync. haveCurrentUpstreamUIDs
	// distinguishes "search ran, folder happens to be empty now" from
	// "search never ran this pass" (initial sync, rollover, empty mailbox)
	// — an empty-but-populated result set must still drive reconciliation.
	var currentUpstreamUIDs []imap.UID
	var haveCurrentUpstreamUIDs bool

	if si.NumMessages == 0 {
		// Empty mailbox: nothing to fetch. If the folder was already
		// initialised, still reconcile against an empty current-UID set
		// (re #303): every message_state row this account holds for the
		// folder is now stale, whether each message was expunged
		// individually earlier (and already caught below) or the folder's
		// last message(s) vanished between this pass and the last — the
		// "goto persistCursor" below would otherwise skip that case
		// entirely, since it jumps past the guarded down-sync/reconcile
		// block that normally runs after the if/else below.
		if folderInitialised && !w.authorityIsHerold() {
			if err := w.reconcileExpungedMessages(ctx, upstreamFolder, nil); err != nil {
				log.Warn("imapimport: expunge reconcile failed (continuing)",
					slog.String("account_id", accountID),
					slog.String("upstream_folder", upstreamFolder),
					slog.String("error", err.Error()),
				)
			}
		}
		goto persistCursor
	}

	if cursor.HighWaterUID == 0 {
		// ── Initial sync (or post-rollover reset). ──────────────────────
		// Fetch all UIDs at or after the horizon floor. On a brand-new or
		// post-rollover folder this is the historical backfill and is NOT
		// categorised. If the folder was already initialised (a previously-
		// empty known folder now receiving its first live mail), categorise.
		var horizonFloor time.Time
		if floorDate != nil {
			horizonFloor = *floorDate
		}
		initialUIDs, err := conn.UIDSearchSince(ctx, horizonFloor)
		if err != nil {
			return fmt.Errorf("imapimport: initial search: %w", err)
		}
		inHorizonUIDs = initialUIDs
		if len(initialUIDs) > 0 {
			n, minUID, minFailed, err := w.fetchAndIngest(ctx, conn, initialUIDs, upstreamFolder, heroldMailbox, folderInitialised /* categorise */)
			if err != nil {
				return fmt.Errorf("imapimport: initial fetch: %w", err)
			}
			forwardNewCount = n
			if minUID > 0 {
				cursor.LowWaterUID = minUID
			}
			highWaterFailedUID = minFailed
		}
	} else {
		// ── Incremental sync. ────────────────────────────────────────────

		// 3a. Backfill extension: if the floor was lowered, SEARCH SINCE
		//     new_floor returns UIDs below the current low_water.
		//     REQ-IMAP-IMP-19. A nil floor ("all", e.g. forced by the
		//     complete-migration cutover, REQ-IMAP-IMP-91) drives the re-scan
		//     down to the earliest UID: UIDSearchSince(zero) returns every UID
		//     and the below-low_water set is the entire un-fetched history.
		if cursor.LowWaterUID > 0 {
			var horizonFloor time.Time
			if floorDate != nil {
				horizonFloor = *floorDate
			}
			allInHorizon, err := conn.UIDSearchSince(ctx, horizonFloor)
			if err != nil {
				return fmt.Errorf("imapimport: backfill search: %w", err)
			}
			inHorizonUIDs = allInHorizon
			var belowLow []imap.UID
			for _, uid := range allInHorizon {
				if uint64(uid) < cursor.LowWaterUID {
					belowLow = append(belowLow, uid)
				}
			}
			if len(belowLow) > 0 {
				n, newLow, _, err := w.fetchAndIngest(ctx, conn, belowLow, upstreamFolder, heroldMailbox, false /* categorise */)
				if err != nil {
					return fmt.Errorf("imapimport: backfill fetch: %w", err)
				}
				backfillNewCount = n
				if newLow > 0 && newLow < cursor.LowWaterUID {
					cursor.LowWaterUID = newLow
				}
			}
		}

		// 3b. Forward sync: fetch UIDs strictly above high_water. The
		//     unbounded search also gives us the folder's full current UID
		//     set, reused below for upstream-expunge reconciliation
		//     (re #303) so it costs one UID SEARCH ALL round-trip, not two.
		//     REQ-IMAP-IMP-34.
		allUIDs, err := conn.UIDSearchSince(ctx, time.Time{})
		if err != nil {
			return fmt.Errorf("imapimport: forward search: %w", err)
		}
		currentUpstreamUIDs = allUIDs
		haveCurrentUpstreamUIDs = true
		var forwardUIDs []imap.UID
		for _, uid := range allUIDs {
			if uint64(uid) > cursor.HighWaterUID {
				forwardUIDs = append(forwardUIDs, uid)
			}
		}
		if len(forwardUIDs) > 0 {
			// Forward UIDs on an already-initialised folder are genuine live
			// arrivals: categorise INBOX-mapped new mail (REQ-IMAP-IMP-31).
			n, _, minFailed, err := w.fetchAndIngest(ctx, conn, forwardUIDs, upstreamFolder, heroldMailbox, true /* categorise */)
			if err != nil {
				return fmt.Errorf("imapimport: forward fetch: %w", err)
			}
			forwardNewCount = n
			highWaterFailedUID = minFailed
		}
	}

	// Apply upstream-only \Seen / \Flagged changes down to herold for an
	// already-initialised folder (D2+D3, REQ-IMAP-IMP-40/24/42). Uses the
	// cursor's stored highest_modseq as the CONDSTORE base; persistCursor then
	// advances it from the SELECT response below. Best-effort: a failure logs
	// and does not abort the folder. The initial pass is skipped (the messages
	// were just mirrored with their current flags as last_synced).
	//
	// Authority transfer (REQ-IMAP-IMP-92): once the complete-migration cutover
	// has begun (migrating/migrated), herold is authoritative for already-
	// mirrored mail. The down-sync MUST NOT overwrite herold-side \Seen /
	// \Flagged with the upstream value, so it is skipped entirely — the cutover
	// only ADDS not-yet-mirrored messages (handled by the fetch paths above)
	// and never rewrites the flags of existing mail.
	if folderInitialised && !w.authorityIsHerold() {
		if err := w.downSyncFlags(ctx, conn, upstreamFolder, &cursor, floorDate); err != nil {
			log.Warn("imapimport: down-sync flags failed (continuing)",
				slog.String("account_id", accountID),
				slog.String("upstream_folder", upstreamFolder),
				slog.String("error", err.Error()),
			)
		}

		// Record the upstream identity of legacy rows the folder verifiably
		// still holds (re #561). Best-effort.
		w.backfillUpstreamIdentity(ctx, conn, upstreamFolder, si.UIDValidity)

		// Reconcile upstream expunges (re #303): drop the membership and
		// message_state row for any previously-mirrored UID this pass's
		// unbounded UID search no longer sees. Only runs when the pass took
		// the incremental branch above (currentUpstreamUIDs non-nil) — an
		// initial/rollover pass or an empty mailbox has no expunges to
		// detect against. Same authority-transfer gate as downSyncFlags:
		// once herold is authoritative (migrating/migrated) upstream state
		// no longer drives herold-side removals.
		if haveCurrentUpstreamUIDs {
			if err := w.reconcileExpungedMessages(ctx, upstreamFolder, currentUpstreamUIDs); err != nil {
				log.Warn("imapimport: expunge reconcile failed (continuing)",
					slog.String("account_id", accountID),
					slog.String("upstream_folder", upstreamFolder),
					slog.String("error", err.Error()),
				)
			}
		}
	}

persistCursor:
	// Advance high-water to UIDNEXT-1 and update cursor metadata. Capped
	// below any UID that failed to ingest this pass (re #279): advancing
	// past it unconditionally would make it permanently unreachable, since
	// forward sync only fetches UIDs strictly above high_water.
	if si.UIDNext > 1 {
		newHighWater := uint64(si.UIDNext) - 1
		if highWaterFailedUID > 0 && highWaterFailedUID-1 < newHighWater {
			newHighWater = highWaterFailedUID - 1
		}
		if newHighWater > cursor.HighWaterUID {
			cursor.HighWaterUID = newHighWater
		}
	}
	cursor.UIDValidity = uint64(si.UIDValidity)
	cursor.UIDNext = uint64(si.UIDNext)
	if si.HighestModSeq > cursor.HighestModSeq {
		cursor.HighestModSeq = si.HighestModSeq
	}

	// Persist cursor after each folder (REQ-IMAP-IMP-74).
	if err := w.opts.store.Meta().UpsertIMAPImportFolderCursor(ctx, cursor); err != nil {
		return fmt.Errorf("imapimport: UpsertIMAPImportFolderCursor: %w", err)
	}

	// Metrics.
	total := backfillNewCount + forwardNewCount
	observe.IMAPImportMessagesFetchedTotal.WithLabelValues(accountID).Add(float64(total))
	// Live snapshot counter mirrors the Prometheus counter.
	w.status.incFetched(int64(total))
	observe.IMAPImportFetchDurationSeconds.WithLabelValues(accountID).Observe(
		w.opts.clk.Now().Sub(start).Seconds(),
	)
	// backfill_remaining (REQ-IMAP-IMP-63 / D6): the count of in-horizon UIDs
	// below this folder's low-water mark that are not yet mirrored. After a
	// completed backfill this is 0; it is non-zero while older in-horizon mail
	// remains to be fetched (e.g. a freshly-lowered horizon, or a resumed
	// partial backfill). Accumulated per folder; syncAllFolders publishes the
	// account-wide sum to the gauge once the pass finishes.
	w.backfillRemaining += int64(countUIDsBelow(inHorizonUIDs, cursor.LowWaterUID))

	log.Debug("imapimport: folder sync complete",
		slog.String("account_id", accountID),
		slog.String("upstream_folder", upstreamFolder),
		slog.Int("new_backfill", backfillNewCount),
		slog.Int("new_forward", forwardNewCount),
	)
	return nil
}

// countUIDsBelow returns how many UIDs in uids are strictly below mark. It is
// the per-folder backfill-remaining measure (REQ-IMAP-IMP-63 / D6): given the
// in-horizon UID set and the folder's low-water mark, the UIDs still below the
// mark are the in-horizon mail not yet fetched. Returns 0 for a nil/empty set
// or a zero mark.
func countUIDsBelow(uids []imap.UID, mark uint64) int {
	if mark == 0 {
		return 0
	}
	n := 0
	for _, uid := range uids {
		if uint64(uid) < mark {
			n++
		}
	}
	return n
}

// fetchAndIngest downloads uids, parses each message, deduplicates it,
// and writes it into the herold store. Returns (countNew, lowestUID,
// error). countNew is the number of messages actually inserted
// (dedup hits are not counted). lowestUID is the smallest UID in the
// batch, or 0 when toFetch is empty.
//
// categorise indicates whether new INBOX-mapped members ingested in this pass
// should be handed to the LLM categoriser. It is true ONLY for genuine live
// arrivals on an already-initialised folder, and false across the
// initial/historical backfill and the lowered-horizon re-scan
// (REQ-IMAP-IMP-31 / D1).
// minFailedUID is the smallest upstream UID in toFetch whose ingest failed
// (0 when every message in the batch either ingested or dedup-hit
// successfully). Callers use it to keep the cursor water marks from
// advancing past a message that failed to ingest (re #279): a message
// skipped by an unconditional high-water advance is never fetched again,
// since forward sync only looks strictly above high_water.
func (w *accountWorker) fetchAndIngest(
	ctx context.Context,
	conn Conn,
	toFetch []imap.UID,
	upstreamFolder, heroldMailbox string,
	categorise bool,
) (countNew int, lowestUID uint64, minFailedUID uint64, err error) {
	if len(toFetch) == 0 {
		return 0, 0, 0, nil
	}

	msgs, err := conn.UIDFetch(ctx, toFetch)
	if err != nil {
		return 0, 0, 0, err
	}

	account := w.account()

	for _, fm := range msgs {
		if ctx.Err() != nil {
			return countNew, lowestUID, minFailedUID, ctx.Err()
		}
		uid := uint64(fm.UID)
		if lowestUID == 0 || uid < lowestUID {
			lowestUID = uid
		}
		if hasFlag(fm.Flags, imap.FlagDeleted) {
			// A message flagged \Deleted upstream is not imported from this
			// folder (re #303). If an earlier pass had already mirrored it
			// from here (the flag was set afterwards, before expunge), drop
			// that folder's membership now.
			if ms, found, gerr := w.opts.store.Meta().GetIMAPImportMessageState(ctx, account.ID, upstreamFolder, uint32(fm.UID)); gerr == nil && found {
				w.removeDeletedUpstream(ctx, ms)
			}
			continue
		}

		upMsgID, upSize := upstreamIdentityOf(fm)
		isNew, isNewMember, msgID, mbID, finalMailbox, ingestErr := w.ingestMessage(ctx, fm, upstreamFolder, heroldMailbox, categorise)
		if errors.Is(ingestErr, errRefreshBinding) {
			// The batch ends before a cursor moves, so it is fetched again.
			return countNew, lowestUID, minFailedUID, ingestErr
		}
		if ingestErr != nil {
			if errors.Is(ingestErr, errINBOXSuppressedByJunk) || errors.Is(ingestErr, errINBOXSuppressedByArchive) {
				// Junk wins over inbox (re #303), or Archive wins over inbox
				// for a dedup hit on the principal's own sent copy (re #376):
				// this folder's mapped INBOX placement is intentionally
				// suppressed because the message already carries a
				// Junk-attributed, or already-archived Sent-role/own-identity,
				// membership. No membership is created here, but a state row
				// is still recorded for (folder, uid) so this account can
				// keep addressing the message: HeroldMailboxID is the
				// message's real placement (mbID, from placeExistingMessage);
				// MappedMailboxID is the suppressed INBOX target. The two
				// diverge on purpose (re #319) -- a later upstream \Deleted
				// seen in this folder then finds the divergence in
				// removeMessageStateMembership and knows there is no
				// mapped-mailbox membership here to remove, leaving herold's
				// own placement alone.
				principalID := store.PrincipalID(w.account().PrincipalID)
				if mappedMB, mbErr := w.ensureMailbox(ctx, principalID, heroldMailbox); mbErr == nil {
					sf := w.ingestedSyncedFlags(ctx, fm.Flags, msgID)
					if msErr := w.opts.store.Meta().EnsureIMAPImportMessageState(ctx, store.IMAPImportMessageState{
						AccountID:       account.ID,
						UpstreamFolder:  upstreamFolder,
						UpstreamUID:     uint32(fm.UID),
						HeroldMessageID: msgID,
						HeroldMailboxID: mbID,
						MappedMailboxID: mappedMB.ID,
						LastSyncedFlags: sf,

						UpstreamMessageID: upMsgID,
						UpstreamSize:      upSize,
					}); msErr != nil {
						w.opts.log.Warn("imapimport: EnsureIMAPImportMessageState failed (inbox-suppressed)",
							slog.String("account_id", account.ID),
							slog.Uint64("uid", uid),
							slog.String("error", msErr.Error()),
						)
					}
				}
				continue
			}
			w.opts.log.Warn("imapimport: ingest failed",
				slog.String("account_id", account.ID),
				slog.String("upstream_folder", upstreamFolder),
				slog.Uint64("uid", uid),
				slog.String("error", ingestErr.Error()),
			)
			if minFailedUID == 0 || uid < minFailedUID {
				minFailedUID = uid
			}
			continue
		}
		if isNew {
			countNew++
		}

		// Persist message state (even for dedup hits so write-back can
		// address the upstream UID). REQ-IMAP-IMP-34. MappedMailboxID
		// defaults to mbID (non-divergent): finalMailbox differs from
		// heroldMailbox only when spam classification redirected a fresh
		// INBOX-mapped insert to Junk (REQ-FILT-02, issue #300), in which
		// case MappedMailboxID is resolved separately so a later upstream
		// \Deleted seen in this folder leaves the Junk placement alone
		// (re #319, see removeMessageStateMembership).
		sf := w.ingestedSyncedFlags(ctx, fm.Flags, msgID)
		state := store.IMAPImportMessageState{
			AccountID:       account.ID,
			UpstreamFolder:  upstreamFolder,
			UpstreamUID:     uint32(fm.UID),
			HeroldMessageID: msgID,
			HeroldMailboxID: mbID,
			MappedMailboxID: mbID,
			LastSyncedFlags: sf,

			UpstreamMessageID: upMsgID,
			UpstreamSize:      upSize,
		}
		if !strings.EqualFold(finalMailbox, heroldMailbox) {
			principalID := store.PrincipalID(w.account().PrincipalID)
			if mappedMB, mbErr := w.ensureMailbox(ctx, principalID, heroldMailbox); mbErr == nil {
				state.MappedMailboxID = mappedMB.ID
			}
		}
		if msErr := w.opts.store.Meta().EnsureIMAPImportMessageState(ctx, state); msErr != nil {
			w.opts.log.Warn("imapimport: EnsureIMAPImportMessageState failed",
				slog.String("account_id", account.ID),
				slog.Uint64("uid", uid),
				slog.String("error", msErr.Error()),
			)
		}

		// Categoriser seam: category-only retrofit for the Gmail
		// label-before-INBOX ordering (re #27). A FRESH insert already
		// carries its category as an insert-time keyword (ingestMessage,
		// resolveImportSpamTarget -- Wave 4.3, issue #304, ONE classify
		// call). This block covers only the remaining case the merged
		// call cannot reach: a dedup hit (!isNew) that just placed an
		// already-known message into INBOX for the first time
		// (isNewMember=true). That message was classified, if at all,
		// when it was first mirrored into its original (non-INBOX)
		// folder, and REQ-IMAP-IMP-31/D1 forbids re-running spam
		// classification on it now -- the categoriser seam here recovers
		// only its category, via internal/categorise (unaffected by
		// #304's merge on the primary path), never a verdict.
		//
		// Gated on finalMailbox rather than heroldMailbox (#300): a spam
		// verdict can route a message that was folder-mapped to INBOX
		// into Junk instead (resolveImportSpamTarget), and Junk mail is
		// never categorised (ADR-0004).
		if !isNew && isNewMember && categorise && strings.EqualFold(finalMailbox, "INBOX") {
			if catErr := w.opts.categoriser.Categorise(ctx, fmt.Sprint(w.account().PrincipalID), fmt.Sprint(msgID), heroldMailbox); catErr != nil {
				w.opts.log.Warn("imapimport: categorise failed (non-fatal)",
					slog.String("account_id", account.ID),
					slog.Uint64("msg_id", uint64(msgID)),
					slog.String("error", catErr.Error()),
				)
			}
		}
	}
	return countNew, lowestUID, minFailedUID, nil
}

// errRefreshBinding marks an ingest that could not establish the account's
// owner and provenance label.
var errRefreshBinding = errors.New("imapimport: refresh owner and label")

// ingestMessage inserts fm into the herold store. Returns (isNew,
// isNewMember, heroldMessageID, heroldMailboxID, finalMailbox, error).
// isNew is false when the message already existed (dedup hit). isNewMember
// is true when the message was just placed into heroldMailbox for the first
// time — either as a fresh insert (isNew=true) or as a dedup hit where
// AddMessageToMailbox created the membership now (isNew=false). isNewMember
// is false when the message was already a member of heroldMailbox before
// this call (e.g. a second sync pass of the same folder). Callers use
// isNewMember, not isNew, to decide whether to run the categoriser so that
// categorisation happens regardless of which upstream folder is synced
// first (re #27). finalMailbox is the herold mailbox the message actually
// landed in: normally heroldMailbox verbatim, except when spam
// classification (below) redirected an INBOX-mapped fresh insert to Junk.
//
// On any error, msgID and mbID are still populated where known so the caller
// can record the import state.
//
// Multi-mailbox dedup (the foundation of Gmail label placement and any
// multi-folder IMAP account): if the message already exists in herold
// but is NOT yet a member of heroldMailbox, AddMessageToMailbox is
// called to create the additional membership. This makes "a message in
// K upstream folders -> K herold mailbox memberships" correct for any
// IMAP account. Re-fetching the SAME folder is a no-op (the membership
// already exists), keeping TestDedup green.
//
// liveArrival mirrors the categorise flag fetchAndIngest already carries:
// true only for genuine live arrivals on an already-initialised folder,
// false across the initial/historical backfill and the lowered-horizon
// re-scan. Spam classification (spam.go) is gated on it exactly like LLM
// categorisation (REQ-IMAP-IMP-31 / D1) and only ever runs on a fresh
// insert mapped to INBOX -- a dedup hit was already classified, if at all,
// the first time it was mirrored or delivered.
func (w *accountWorker) ingestMessage(
	ctx context.Context,
	fm fetchedMessage,
	upstreamFolder, heroldMailbox string,
	liveArrival bool,
) (isNew bool, isNewMember bool, msgID store.MessageID, mbID store.MailboxID, finalMailbox string, retErr error) {
	// The account may have been separated into a sub-account, or back, since
	// the round began; the message goes to the present owner.
	if err := w.refreshBinding(ctx); err != nil {
		return false, false, 0, 0, "", fmt.Errorf("%w: %w", errRefreshBinding, err)
	}
	// The parent's former label decides whether a stored message gets the
	// account's label; it is read before anything is stored, so that a failed
	// read leaves the message to be fetched again.
	former, err := w.parentLabel(ctx)
	if err != nil {
		return false, false, 0, 0, "", fmt.Errorf("%w: %w", errRefreshBinding, err)
	}
	account := w.account()
	principalID := store.PrincipalID(account.PrincipalID)

	// Parse the message for the envelope. Lenient boundary/charset handling
	// (re #279): a missing closing --boundary-- marker or an undecodable
	// declared charset must not reject the whole message at ingest — the
	// render, index, search-snippet and push paths already tolerate both
	// (mailparse.NewLenientParseOptions, re #285), so a message that
	// displays and indexes correctly must also be mirrorable. This ingest
	// path keeps StrictBase64/StrictQP at their strict defaults (narrower
	// than NewLenientParseOptions) rather than adopting the render/index
	// leniency wholesale — a decision about accepting not-yet-mirrored
	// mail is out of scope for #285. Genuine structural limits
	// (MaxSize/MaxDepth/MaxParts/malformed headers) still fail hard.
	opts := mailparse.NewParseOptions()
	opts.StrictBoundary = false
	opts.StrictCharset = false
	msg, parseErr := mailparse.Parse(bytes.NewReader(fm.RFC822), opts)
	if parseErr != nil {
		return false, false, 0, 0, "", fmt.Errorf("mailparse.Parse: %w", parseErr)
	}

	// Dedup by Message-ID (primary, REQ-IMAP-IMP-30).
	rawMsgID := msg.Envelope.MessageID
	if rawMsgID != "" {
		normID := mailparse.NormalizeMessageID(rawMsgID)
		existing, lookupErr := w.opts.store.Meta().GetMessageByMessageIDHeader(ctx, principalID, normID)
		if lookupErr == nil {
			newMember, eid, embID, placeErr := w.placeExistingMessage(ctx, principalID, existing, heroldMailbox, msg, former)
			return false, newMember, eid, embID, heroldMailbox, placeErr
		}
		if !errors.Is(lookupErr, store.ErrNotFound) {
			return false, false, 0, 0, "", fmt.Errorf("imapimport: GetMessageByMessageIDHeader: %w", lookupErr)
		}
		// ErrNotFound -> proceed with insert.
	}

	// Store blob (idempotent). The content-addressed hash doubles as the
	// fallback dedup key for messages that have no usable Message-ID.
	blobRef, putErr := w.opts.store.Blobs().Put(ctx, bytes.NewReader(fm.RFC822))
	if putErr != nil {
		return false, false, 0, 0, "", fmt.Errorf("imapimport: Blobs.Put: %w", putErr)
	}

	// Dedup by blob_hash (fallback) when there is no Message-ID, matching the
	// bulk importer's content-hash dedup (REQ-IMAP-IMP-30). Without this a
	// no-Message-ID message re-fetched on a later pass would insert a fresh
	// messages row every time.
	if rawMsgID == "" {
		existing, lookupErr := w.opts.store.Meta().GetMessageByBlobHash(ctx, principalID, blobRef.Hash)
		if lookupErr == nil {
			newMember, eid, embID, placeErr := w.placeExistingMessage(ctx, principalID, existing, heroldMailbox, msg, former)
			return false, newMember, eid, embID, heroldMailbox, placeErr
		}
		if !errors.Is(lookupErr, store.ErrNotFound) {
			return false, false, 0, 0, "", fmt.Errorf("imapimport: GetMessageByBlobHash: %w", lookupErr)
		}
		// ErrNotFound -> proceed with insert.
	}

	// Learn additional own-addresses for this account from the message's
	// own Delivered-To/X-Original-To headers (re #396, third round): the
	// upstream mailbox may accept mail at addresses herold never
	// resolves via principal identities/aliases (a catch-all, an
	// additional alias not mirrored as an Identity). Runs for every
	// freshly inserted message -- live arrival or historical backfill,
	// any target mailbox, not just INBOX -- merging into the account's
	// persisted learned set (ownaddresses.go) so future recipient_not_own
	// decisions see it. Best-effort: failures are logged and never fail
	// the import.
	if addrs := extractDeliveredAddresses(msg); len(addrs) > 0 {
		if err := w.learnOwnAddresses(ctx, addrs); err != nil {
			w.opts.log.Warn("imapimport: learn own addresses",
				slog.String("account_id", account.ID),
				slog.String("error", err.Error()))
		}
	}

	// Spam classification (REQ-FILT-02, issue #300): only for a fresh
	// insert, mapped to INBOX by the folder mapping, on a genuine live
	// arrival. A message the source already filed in its own Junk-
	// attributed folder never reaches this point with heroldMailbox ==
	// "INBOX", so it is never classified. The verdict picks the effective
	// target mailbox before InsertMessage ever runs: spam is routed to
	// Junk instead of INBOX; suspect stays in INBOX and gains the "$Junk"
	// keyword; ham/unclassified stays in INBOX -- the same mapping SMTP
	// delivery's resolveSieveTargets applies to its ImplicitKeep default.
	effectiveMailbox := heroldMailbox
	var spamKeywords []string
	var classification spam.Classification
	classified := false
	if liveArrival && w.opts.spamClassifier != nil && strings.EqualFold(heroldMailbox, "INBOX") {
		classification = w.opts.spamClassifier.Classify(ctx, principalID, msg, account.ID)
		classified = true
		spamTarget := resolveImportSpamTarget(classification)
		effectiveMailbox = spamTarget.mailbox
		spamKeywords = spamTarget.keywords
	}

	// Ensure the target herold mailbox exists.
	mb, mbErr := w.ensureMailbox(ctx, principalID, effectiveMailbox)
	if mbErr != nil {
		return false, false, 0, 0, "", fmt.Errorf("imapimport: ensureMailbox %q: %w", effectiveMailbox, mbErr)
	}

	// re #143 / #300: record the delivery disposition the same way the
	// SMTP ingest path does (protosmtp/deliver.go) -- derived once from
	// the resolved target mailbox's Junk special-use attribute, never
	// recomputed later from live mailbox membership.
	disposition := store.DeliveryDispositionInbox
	if mb.Attributes&store.MailboxAttrJunk != 0 {
		disposition = store.DeliveryDispositionJunk
	}

	// Build the store.Message. InternalDate and ReceivedAt are both set
	// to the upstream INTERNALDATE to preserve chronological ordering
	// (REQ-IMAP-IMP-32 byte-fidelity). ThreadID is left 0; threading
	// is handled store-side via InsertMessage's reference-chain walk.
	storeMsg := store.Message{
		PrincipalID:         principalID,
		Size:                int64(len(fm.RFC822)),
		Blob:                blobRef,
		InternalDate:        fm.InternalDate,
		ReceivedAt:          fm.InternalDate,
		Envelope:            envelopeFromParsed(msg),
		DeliveryDisposition: disposition,
		// re #143 (maintainer finding #2): record the ingest path and
		// the import account name so message research can tell a live
		// SMTP arrival apart from a pulled-in import.
		IngestSource:    store.IngestSourceIMAPImport,
		IngestSourceRef: account.AccountName,
	}
	// REQ-EXTIMG-90/91: the mirror stores the upstream message verbatim
	// (no bulk fetch at import time), so flag it for the on-demand
	// read-time rewrite when the body looks like HTML with at least one
	// external http(s) reference. extimg.ShouldFlagOnDemand /
	// extimg.HasExternalHTMLImage are the same decision the Gmail
	// Takeout importer applies, factored into one place.
	if extimg.ShouldFlagOnDemand(w.opts.internalizeImportsPolicy) && extimg.HasExternalHTMLImage(fm.RFC822) {
		storeMsg.InternalizePending = true
	}

	flags := storeFlagsFromIMAP(fm.Flags)
	// A message imported into the \Sent-role mailbox is mail the principal
	// sent; it carries no "unread from a correspondent" meaning regardless
	// of the upstream \Seen flag. Force $seen the same way the
	// EmailSubmission Sent-copy path does, so a Sent item mirrored back
	// through IMAP import never renders a thread row bold with the
	// principal as sender (re #316).
	if mb.Attributes&store.MailboxAttrSent != 0 {
		flags |= store.MessageFlagSeen
	}
	target := store.MessageMailbox{
		MailboxID: mb.ID,
		Flags:     flags,
		Keywords:  spamKeywords,
	}

	insertedUID, _, insertErr := w.opts.store.Meta().InsertMessage(ctx, storeMsg, []store.MessageMailbox{target})
	if insertErr != nil {
		return false, false, 0, 0, "", fmt.Errorf("imapimport: InsertMessage: %w", insertErr)
	}

	// Retrieve the assigned MessageID for state recording. InsertMessage
	// does not return it directly; resolve it from (mailbox, UID) -- a
	// unique key -- rather than the Message-ID header or content hash
	// (issue #394): a message may lack a Message-ID header, share one
	// with another message, or (content dedup) share a blob hash with an
	// unrelated message for the same principal, any of which would
	// misattach or drop the transparency record below.
	var assignedMsgID store.MessageID
	if inserted, midErr := w.opts.store.Meta().GetMessageIDByMailboxUID(ctx, target.MailboxID, insertedUID); midErr == nil {
		assignedMsgID = inserted
	} else {
		w.opts.log.Warn("imapimport: resolve message id for classification record",
			slog.Uint64("mailbox_id", uint64(target.MailboxID)),
			slog.Uint64("uid", uint64(insertedUID)),
			slog.String("error", midErr.Error()),
		)
	}
	// On lookup failure we still return isNew=true; mbID is known.

	// Tag with the per-account provenance label (REQ-IMAP-IMP-100).
	w.addProvenanceLabel(ctx, assignedMsgID, former)

	// Persist the spam-classification transparency record (REQ-FILT-66),
	// mirroring protosmtp's persistLLMRecord. Fire-and-forget: RecordVerdict
	// never blocks or fails the import.
	if classified {
		w.opts.spamClassifier.RecordVerdict(ctx, principalID, assignedMsgID, msg, classification, account.ID)
	}

	// The spam log record (REQ-FILT-150) is written for the inserted
	// message, with the mailbox it was filed into.
	if classified {
		w.opts.spamClassifier.RecordOutcome(ctx, principalID, msg, classification,
			disposition == store.DeliveryDispositionJunk)
	}

	// Fresh insert: the message is a new member of effectiveMailbox.
	return true, true, assignedMsgID, mb.ID, effectiveMailbox, nil
}

// placeExistingMessage handles a dedup hit: the message `existing` is already
// mirrored in herold. It ensures the message is also a member of heroldMailbox
// (multi-mailbox-on-dedup, REQ-IMAP-IMP-51) and reports whether the membership
// was created by this call. Used by both the Message-ID and the blob_hash
// dedup paths (REQ-IMAP-IMP-30). isNewMember=false when the message was
// already in heroldMailbox or a concurrent ingest won the race (ErrConflict),
// so the caller does not double-categorise.
func (w *accountWorker) placeExistingMessage(
	ctx context.Context,
	principalID store.PrincipalID,
	existing store.Message,
	heroldMailbox string,
	msg mailparse.Message,
	formerLabel store.MailboxID,
) (isNewMember bool, msgID store.MessageID, mbID store.MailboxID, err error) {
	targetMB, mbErr := w.ensureMailbox(ctx, principalID, heroldMailbox)
	if mbErr != nil {
		return false, existing.ID, existing.MailboxID, fmt.Errorf("imapimport: ensureMailbox %q (dedup): %w", heroldMailbox, mbErr)
	}
	// Tag with the per-account provenance label (REQ-IMAP-IMP-100); idempotent
	// across the K folder placements of a multi-mailbox dedup.
	w.addProvenanceLabel(ctx, existing.ID, formerLabel)

	attrs := w.mailboxAttrByID(ctx, principalID)

	// Junk-wins precedence (re #303): an imported message never carries both
	// a Junk-attributed membership and an INBOX membership, regardless of
	// which source folder is synced first. The INBOX-suppression check runs
	// before any membership is touched; the INBOX-stripping side effect
	// (below) runs only after the new Junk membership is confirmed in
	// place, so the message always has at least one membership — stripping
	// first would let RemoveMessageFromMailbox's "last membership gone"
	// contract destroy the message out from under the pending Junk add.
	if targetMB.Attributes&store.MailboxAttrInbox != 0 {
		for _, mm := range existing.Mailboxes {
			if attrs[mm.MailboxID]&store.MailboxAttrJunk != 0 {
				// mbID here is the message's EXISTING Junk membership, not
				// the suppressed INBOX target: the caller (fetchAndIngest)
				// still records a state row for this folder pointing at
				// where the message actually lives, so a later upstream
				// \Deleted seen in *this* folder can find it (re #319).
				return false, existing.ID, mm.MailboxID, errINBOXSuppressedByJunk
			}
		}
	}

	// principalSent is true for a dedup hit that is a copy of a message the
	// principal sent: `existing` already carries a \Sent-role membership, or
	// the dedup-hit message's From names one of the principal's own
	// identities (canonical address or a JMAP send-as identity). Gates the
	// forced-$seen membership below (re #376).
	principalSent := w.dedupHitIsPrincipalSent(ctx, principalID, existing, msg, attrs)

	// Archive-wins precedence (re #376, generalised in the second round): an
	// INBOX-mapped placement is redirected to Archive, never dropped,
	// whenever the message or its thread is already filed away. Two
	// conditions, either sufficient, evaluated before any membership is
	// touched:
	//
	//  a) `existing` already carries an Archive membership -- the
	//     Cc-duplicate of an incoming message that was archived between two
	//     import passes. Nothing new needs adding; the caller records a
	//     state row addressing the real placement, same as the Junk-wins
	//     case (re #319).
	//  b) `existing`'s thread has an Archive member and, as of this
	//     placement, no member of the thread carries an Inbox membership --
	//     a reply sent with plain Send (no Send+Archive) from an already-
	//     archived thread: the reply itself is Sent-only, but the thread it
	//     replies to lives in Archive. The redirected membership has to be
	//     CREATED here, since the thread's Archive member is a different
	//     message, not `existing`.
	//
	// Unlike the first round, this no longer requires principalSent: an
	// incoming message's own Cc-duplicate dedup hit is not principal-sent,
	// but still must not resurface an already-archived message or thread.
	effectiveTargetMB := targetMB
	suppressedByArchive := false
	if targetMB.Attributes&store.MailboxAttrInbox != 0 {
		if archMB, ok := existingArchiveMembership(existing, attrs); ok {
			return false, existing.ID, archMB, errINBOXSuppressedByArchive
		}
		if archMBID, ok := w.threadHasArchiveNoInbox(ctx, principalID, existing, attrs); ok {
			if archMB, mbErr := w.opts.store.Meta().GetMailboxByID(ctx, archMBID); mbErr == nil {
				effectiveTargetMB = archMB
				suppressedByArchive = true
			}
		}
	}

	alreadyMember := false
	for _, mm := range existing.Mailboxes {
		if mm.MailboxID == effectiveTargetMB.ID {
			alreadyMember = true
			break
		}
	}
	isNewMember = false
	if !alreadyMember {
		// Add the membership. Idempotent per AddMessageToMailbox's ErrConflict
		// guard — a concurrent ingest of the same message into the same
		// mailbox loses the race harmlessly.
		if _, _, addErr := w.opts.store.Meta().AddMessageToMailbox(ctx, existing.ID, effectiveTargetMB.ID); addErr != nil {
			if !errors.Is(addErr, store.ErrConflict) {
				return false, existing.ID, effectiveTargetMB.ID, fmt.Errorf("imapimport: AddMessageToMailbox (dedup): %w", addErr)
			}
			// ErrConflict: another path already added it; not a new member here.
		} else {
			isNewMember = true
		}
	}

	if isNewMember && principalSent {
		// A copy of a message the principal already sent carries no "unread
		// from a correspondent" meaning in any mailbox the import places it
		// into. Force $seen on this membership the same way InsertMessage
		// forces it on a fresh \Sent-role insert (re #316) -- this extends
		// that rule from the insert-time membership to every membership a
		// later dedup hit adds.
		if _, uerr := w.opts.store.Meta().UpdateMessageFlags(ctx, existing.ID, effectiveTargetMB.ID, store.MessageFlagSeen, 0, nil, nil, 0); uerr != nil {
			w.opts.log.Warn("imapimport: failed to force $seen on principal-sent dedup membership",
				slog.String("account_id", w.opts.account.ID),
				slog.String("error", uerr.Error()))
		}
	}

	if effectiveTargetMB.Attributes&store.MailboxAttrJunk != 0 {
		// Placing into Junk: strip any INBOX membership this message already
		// carries from an earlier sync pass. The Junk membership added above
		// (or already present) guarantees the message is never left with
		// zero memberships by this step.
		w.stripInboxMembershipsForJunk(ctx, principalID, existing)
	}

	if suppressedByArchive {
		// Same contract as errINBOXSuppressedByJunk: the caller records a
		// state row for this folder pointing at the real (Archive)
		// placement, with the nominal INBOX target recorded separately as
		// MappedMailboxID (re #319).
		return isNewMember, existing.ID, effectiveTargetMB.ID, errINBOXSuppressedByArchive
	}

	// Membership created now (or already in place): the caller decides
	// whether to categorise based on isNewMember and heroldMailbox == INBOX.
	return isNewMember, existing.ID, effectiveTargetMB.ID, nil
}

// existingArchiveMembership reports whether existing already carries a
// membership in an Archive-attributed mailbox, returning that mailbox's ID.
// Archive-wins condition (a), re #376.
func existingArchiveMembership(existing store.Message, attrs map[store.MailboxID]store.MailboxAttributes) (store.MailboxID, bool) {
	for _, mm := range existing.Mailboxes {
		if attrs[mm.MailboxID]&store.MailboxAttrArchive != 0 {
			return mm.MailboxID, true
		}
	}
	return 0, false
}

// threadHasArchiveNoInbox reports whether existing's thread already has a
// member filed in an Archive-attributed mailbox and, as of this placement, no
// member of the thread carries an Inbox membership. Returns the Archive
// mailbox ID found. Archive-wins condition (b), re #376 (second round): a
// reply sent with plain Send from an archived thread is itself Sent-only, so
// condition (a) above never fires for it, but its thread already lives in
// Archive and must stay there.
//
// A message not yet threaded (ThreadID == 0) is looked up by its own
// MessageID as the thread key, mirroring how JMAP Thread/get and render.go
// treat an un-threaded message as a singleton thread.
func (w *accountWorker) threadHasArchiveNoInbox(
	ctx context.Context,
	principalID store.PrincipalID,
	existing store.Message,
	attrs map[store.MailboxID]store.MailboxAttributes,
) (store.MailboxID, bool) {
	key := existing.ThreadID
	if key == 0 {
		key = uint64(existing.ID)
	}
	rows, err := w.opts.store.Meta().ListThreadsByKeys(ctx, principalID, []uint64{key})
	if err != nil || len(rows[key]) == 0 {
		return 0, false
	}

	var archiveMB store.MailboxID
	scan := func(mms []store.MessageMailbox) (hasInbox bool) {
		for _, mm := range mms {
			if archiveMB == 0 && attrs[mm.MailboxID]&store.MailboxAttrArchive != 0 {
				archiveMB = mm.MailboxID
			}
			if attrs[mm.MailboxID]&store.MailboxAttrInbox != 0 {
				hasInbox = true
			}
		}
		return hasInbox
	}

	if scan(existing.Mailboxes) {
		return 0, false
	}
	for _, tm := range rows[key] {
		if tm.MessageID == existing.ID {
			continue
		}
		m, gerr := w.opts.store.Meta().GetMessage(ctx, tm.MessageID)
		if gerr != nil {
			continue
		}
		if scan(m.Mailboxes) {
			return 0, false
		}
	}
	if archiveMB == 0 {
		return 0, false
	}
	return archiveMB, true
}

// ThreadHasArchiveMember reports whether any OTHER message in msg's thread
// (msg's own memberships are not consulted) carries an Archive-attributed
// membership, returning that mailbox's ID. Store-only sibling of
// threadHasArchiveNoInbox, without the "no member currently has Inbox"
// condition that only applies at placement time before the candidate
// membership itself exists: used by the `imapimport restore-archive` repair
// CLI (internal/admin) to decide whether a message currently misplaced in
// INBOX is one of the imapimport dedup-hit shapes #376 describes -- a
// message whose thread already has an archived member, even though the
// message itself still carries the INBOX membership being repaired (re
// #376, second round).
//
// A message not yet threaded (ThreadID == 0) is looked up by its own
// MessageID as the thread key, mirroring threadHasArchiveNoInbox.
func ThreadHasArchiveMember(ctx context.Context, st store.Store, principalID store.PrincipalID, msg store.Message) (store.MailboxID, bool) {
	attrs := MailboxAttrByID(ctx, st, principalID)
	key := msg.ThreadID
	if key == 0 {
		key = uint64(msg.ID)
	}
	rows, err := st.Meta().ListThreadsByKeys(ctx, principalID, []uint64{key})
	if err != nil || len(rows[key]) == 0 {
		return 0, false
	}
	for _, tm := range rows[key] {
		if tm.MessageID == msg.ID {
			continue
		}
		m, gerr := st.Meta().GetMessage(ctx, tm.MessageID)
		if gerr != nil {
			continue
		}
		for _, mm := range m.Mailboxes {
			if attrs[mm.MailboxID]&store.MailboxAttrArchive != 0 {
				return mm.MailboxID, true
			}
		}
	}
	return 0, false
}

// ThreadHasPrincipalSentMember reports whether any OTHER message in msg's
// thread is principal-sent per MessageIsPrincipalSent -- a herold-authored
// reply, whether sent through herold's own submission path (a Sent-role
// membership) or mirrored back from an upstream Sent folder (a From naming
// one of the principal's identities). Store-only sibling of
// ThreadHasArchiveMember; used by dropOrphanedProvenanceLabel (re #487) to
// decide whether an otherwise-unmembered mirrored message was answered and
// so must be preserved rather than deleted.
//
// A message not yet threaded (ThreadID == 0) is looked up by its own
// MessageID as the thread key, mirroring ThreadHasArchiveMember.
func ThreadHasPrincipalSentMember(ctx context.Context, st store.Store, principalID store.PrincipalID, msg store.Message) bool {
	key := msg.ThreadID
	if key == 0 {
		key = uint64(msg.ID)
	}
	rows, err := st.Meta().ListThreadsByKeys(ctx, principalID, []uint64{key})
	if err != nil || len(rows[key]) == 0 {
		return false
	}
	for _, tm := range rows[key] {
		if tm.MessageID == msg.ID {
			continue
		}
		m, gerr := st.Meta().GetMessage(ctx, tm.MessageID)
		if gerr != nil {
			continue
		}
		if MessageIsPrincipalSent(ctx, st, principalID, m) {
			return true
		}
	}
	return false
}

// dedupHitIsPrincipalSent reports whether a Message-ID/blob-hash dedup hit
// (existing, freshly re-fetched msg) is a copy of a message the owning
// principal sent: either existing already carries a membership in a
// \Sent-role mailbox, or msg's From header names one of the principal's own
// identities (the principal's canonical address or a JMAP send-as
// identity). attrs is the caller's already-fetched MailboxID -> Attributes
// map (re #376).
func (w *accountWorker) dedupHitIsPrincipalSent(
	ctx context.Context,
	principalID store.PrincipalID,
	existing store.Message,
	msg mailparse.Message,
	attrs map[store.MailboxID]store.MailboxAttributes,
) bool {
	for _, mm := range existing.Mailboxes {
		if attrs[mm.MailboxID]&store.MailboxAttrSent != 0 {
			return true
		}
	}
	if len(msg.Envelope.From) == 0 {
		return false
	}
	identities := w.principalIdentityEmails(ctx, principalID)
	if len(identities) == 0 {
		return false
	}
	for _, from := range msg.Envelope.From {
		addr := strings.ToLower(strings.TrimSpace(from.Address))
		if addr == "" {
			continue
		}
		if _, ok := identities[addr]; ok {
			return true
		}
	}
	return false
}

// messageIsPrincipalSent reports whether heroldMsg -- a message already
// resolved from the store, with its current mailbox memberships and cached
// envelope -- is a message the principal sent: any of its current
// memberships is in a \Sent-role mailbox, or its stored From envelope names
// one of the principal's own identities. Used by the down-sync and
// write-back flag reconcile (applyUpstreamFlagsToHerold) to decide whether an
// upstream-authoritative \Seen change may ever clear $seen on the message
// (re #376, second round) -- the placement-time equivalent for a
// freshly-refetched dedup hit is dedupHitIsPrincipalSent, which takes the
// re-parsed mailparse.Message instead of the stored Envelope.
func (w *accountWorker) messageIsPrincipalSent(ctx context.Context, principalID store.PrincipalID, heroldMsg store.Message) bool {
	return MessageIsPrincipalSent(ctx, w.opts.store, principalID, heroldMsg)
}

// MessageIsPrincipalSent is the store-only form of
// (*accountWorker).messageIsPrincipalSent, exported so callers outside a
// running import worker -- the `imapimport restore-archive` repair CLI
// (internal/admin), in particular -- can apply the same principal-sent
// eligibility test without an accountWorker (re #376, second round).
func MessageIsPrincipalSent(ctx context.Context, st store.Store, principalID store.PrincipalID, heroldMsg store.Message) bool {
	attrs := MailboxAttrByID(ctx, st, principalID)
	for _, mm := range heroldMsg.Mailboxes {
		if attrs[mm.MailboxID]&store.MailboxAttrSent != 0 {
			return true
		}
	}
	from := strings.TrimSpace(heroldMsg.Envelope.From)
	if from == "" {
		return false
	}
	identities := PrincipalIdentityEmails(ctx, st, principalID)
	if len(identities) == 0 {
		return false
	}
	addrs, err := mail.ParseAddressList(from)
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if _, ok := identities[strings.ToLower(strings.TrimSpace(a.Address))]; ok {
			return true
		}
	}
	return false
}

// principalIdentityEmails returns the lower-cased set of addresses that
// count as "the principal's own identity" for dedupHitIsPrincipalSent: the
// principal's canonical address plus every JMAP send-as identity's Email.
// Returns an empty (non-nil) map on a store error; callers treat a miss as
// "no known identities" rather than failing the import.
func (w *accountWorker) principalIdentityEmails(ctx context.Context, principalID store.PrincipalID) map[string]struct{} {
	return PrincipalIdentityEmails(ctx, w.opts.store, principalID)
}

// PrincipalIdentityEmails is the store-only form of
// (*accountWorker).principalIdentityEmails; see MessageIsPrincipalSent for
// why it is exported.
func PrincipalIdentityEmails(ctx context.Context, st store.Store, principalID store.PrincipalID) map[string]struct{} {
	out := make(map[string]struct{}, 4)
	if p, err := st.Meta().GetPrincipalByID(ctx, principalID); err == nil {
		if e := strings.ToLower(strings.TrimSpace(p.CanonicalEmail)); e != "" {
			out[e] = struct{}{}
		}
	}
	if ids, err := st.Meta().ListJMAPIdentities(ctx, principalID); err == nil {
		for _, id := range ids {
			if e := strings.ToLower(strings.TrimSpace(id.Email)); e != "" {
				out[e] = struct{}{}
			}
		}
	}
	return out
}

// errINBOXSuppressedByJunk is returned by placeExistingMessage when an
// INBOX-mapped folder placement is suppressed because the message already
// carries a Junk-attributed membership (re #303). Not a failure: the caller
// treats it as a benign skip and records no message_state row for the
// (folder, uid) that would have produced the suppressed membership.
var errINBOXSuppressedByJunk = errors.New("imapimport: inbox membership suppressed by junk precedence")

// errINBOXSuppressedByArchive is returned by placeExistingMessage when an
// INBOX-mapped folder placement is redirected into Archive instead: the
// dedup hit already carries an Archive membership, or its thread has an
// Archive member and no Inbox member at placement time (re #376, generalised
// beyond principal-sent copies in the second round). Not a failure: the
// caller treats it as a benign skip, same as errINBOXSuppressedByJunk.
var errINBOXSuppressedByArchive = errors.New("imapimport: inbox membership suppressed by archive precedence")

// mailboxAttrByID returns a MailboxID -> Attributes map for every mailbox
// owned by pid, for callers that need to classify several
// Message.Mailboxes entries in one pass without a per-membership store
// round-trip. Returns nil (all lookups miss) on a store error; callers
// treat a miss as "no special-use bits".
func (w *accountWorker) mailboxAttrByID(ctx context.Context, pid store.PrincipalID) map[store.MailboxID]store.MailboxAttributes {
	return MailboxAttrByID(ctx, w.opts.store, pid)
}

// MailboxAttrByID is the store-only form of (*accountWorker).mailboxAttrByID;
// see MessageIsPrincipalSent for why it is exported.
func MailboxAttrByID(ctx context.Context, st store.Store, pid store.PrincipalID) map[store.MailboxID]store.MailboxAttributes {
	mbs, err := st.Meta().ListMailboxes(ctx, pid)
	if err != nil {
		return nil
	}
	out := make(map[store.MailboxID]store.MailboxAttributes, len(mbs))
	for _, mb := range mbs {
		out[mb.ID] = mb.Attributes
	}
	return out
}

// stripInboxMembershipsForJunk removes every INBOX-attributed membership
// `existing` currently carries and the message_state row(s) that recorded
// it, so a message just placed into a Junk-attributed mailbox never keeps
// an INBOX membership from an earlier sync pass (re #303, junk-wins).
func (w *accountWorker) stripInboxMembershipsForJunk(ctx context.Context, pid store.PrincipalID, existing store.Message) {
	attrs := w.mailboxAttrByID(ctx, pid)
	for _, mm := range existing.Mailboxes {
		if attrs[mm.MailboxID]&store.MailboxAttrInbox == 0 {
			continue
		}
		if rerr := w.opts.store.Meta().RemoveMessageFromMailbox(ctx, existing.ID, mm.MailboxID); rerr != nil && !errors.Is(rerr, store.ErrNotFound) {
			w.opts.log.Warn("imapimport: failed to remove inbox membership (junk precedence)",
				slog.String("account_id", w.opts.account.ID),
				slog.Uint64("msg_id", uint64(existing.ID)),
				slog.String("error", rerr.Error()),
			)
			continue
		}
		// Drop this account's stale message_state row(s) that pointed at the
		// membership just removed, so a later flag-sync pass does not try to
		// address a (message, mailbox) pair that no longer exists.
		states, serr := w.opts.store.Meta().ListIMAPImportMessageStatesByMessage(ctx, existing.ID)
		if serr != nil {
			continue
		}
		for _, s := range states {
			if s.AccountID == w.opts.account.ID && s.HeroldMailboxID == mm.MailboxID {
				_ = w.opts.store.Meta().DeleteIMAPImportMessageState(ctx, s.AccountID, s.UpstreamFolder, s.UpstreamUID)
			}
		}
	}
}

// removeDeletedUpstream removes the membership of a copy flagged \Deleted
// upstream. The row records the deletion first: a removal that waits for the
// message to be moved is retried from the row by reconcileExpungedMessages,
// since a CONDSTORE upstream reports the flag change once (re #644).
func (w *accountWorker) removeDeletedUpstream(ctx context.Context, ms store.IMAPImportMessageState) {
	ms.LastSyncedFlags |= store.IMAPImportFlagDeletionPending
	w.recordSyncedFlags(ctx, ms)
	w.removeMessageStateMembership(ctx, ms)
}

// removeMessageStateMembership removes the mailbox membership ms recorded
// and deletes the message_state row itself. Used when the source folder no
// longer claims the message: an upstream \Deleted flag or an upstream
// EXPUNGE (re #303). If the message has no other mailbox membership,
// RemoveMessageFromMailbox's contract destroys it — herold's normal removal
// path for a message with no mailbox — unless dropOrphanedProvenanceLabel
// (re #487) finds the message touched and preserves it instead.
//
// Divergence guard (re #319): when ms.MappedMailboxID is set and differs
// from ms.HeroldMailboxID, the folder's nominal mapping was redirected at
// ingest (a spam verdict routed a fresh INBOX-mapped insert to Junk,
// REQ-FILT-02 / issue #300) and no membership was ever created in the
// mapped mailbox -- there is nothing to remove. Removing
// ms.HeroldMailboxID unconditionally in that case would strip the Junk
// membership herold's own verdict produced, which is exactly the #319
// symptom. The divergent row (and the placement it addresses) is left
// untouched; a zero MappedMailboxID is treated as equal to
// HeroldMailboxID (non-divergent), matching every writer that predates
// this column.
func (w *accountWorker) removeMessageStateMembership(ctx context.Context, ms store.IMAPImportMessageState) {
	if err := w.refreshBinding(ctx); err != nil {
		w.opts.log.Warn("imapimport: failed to refresh owner and label",
			slog.String("account_id", ms.AccountID),
			slog.String("error", err.Error()))
		return
	}
	// A message of another principal is either still to be moved to the
	// account's owner, and the row then stays so that a later pass applies the
	// deletion, or it is the parent's original of a message the separation
	// copies, which stays as it is.
	if msg, err := w.opts.store.Meta().GetMessage(ctx, ms.HeroldMessageID); err == nil && msg.PrincipalID != w.account().PrincipalID {
		if ms.CopiedMessageID == 0 {
			waits, werr := store.ImportedMessageAwaitsMove(ctx, w.opts.store, w.account(), msg)
			if werr != nil {
				w.opts.log.Warn("imapimport: failed to tell whether the message is still to be moved",
					slog.String("account_id", ms.AccountID),
					slog.String("error", werr.Error()))
				return
			}
			if waits {
				return
			}
		}
		if derr := w.opts.store.Meta().DeleteIMAPImportMessageState(ctx, ms.AccountID, ms.UpstreamFolder, ms.UpstreamUID); derr != nil && !errors.Is(derr, store.ErrNotFound) {
			w.opts.log.Warn("imapimport: failed to delete message_state row",
				slog.String("account_id", ms.AccountID),
				slog.String("error", derr.Error()))
		}
		return
	}

	mapped := ms.MappedMailboxID
	if mapped == 0 {
		mapped = ms.HeroldMailboxID
	}
	if mapped != ms.HeroldMailboxID {
		return
	}

	// Read from the mailbox itself: a row written before a separation names a
	// mailbox of the parent.
	from, ferr := w.opts.store.Meta().GetMailboxByID(ctx, ms.HeroldMailboxID)
	removedWasInbox := ferr == nil && from.Attributes&store.MailboxAttrInbox != 0

	if rerr := w.opts.store.Meta().RemoveMessageFromMailbox(ctx, ms.HeroldMessageID, ms.HeroldMailboxID); rerr != nil && !errors.Is(rerr, store.ErrNotFound) {
		w.opts.log.Warn("imapimport: failed to remove mailbox membership",
			slog.String("account_id", ms.AccountID),
			slog.String("upstream_folder", ms.UpstreamFolder),
			slog.Uint64("uid", uint64(ms.UpstreamUID)),
			slog.String("error", rerr.Error()),
		)
	}
	if derr := w.opts.store.Meta().DeleteIMAPImportMessageState(ctx, ms.AccountID, ms.UpstreamFolder, ms.UpstreamUID); derr != nil && !errors.Is(derr, store.ErrNotFound) {
		w.opts.log.Warn("imapimport: failed to delete message_state row",
			slog.String("account_id", ms.AccountID),
			slog.String("upstream_folder", ms.UpstreamFolder),
			slog.Uint64("uid", uint64(ms.UpstreamUID)),
			slog.String("error", derr.Error()),
		)
	}

	// re #319: when the removal above leaves the message with no folder
	// membership other than this account's provenance label, drop the
	// label too so the message follows the store's normal fate for a
	// message with no mailbox (RemoveMessageFromMailbox's own zero-
	// membership contract) instead of lingering as a label-only orphan --
	// unless the #487 preservation rule applies.
	w.dropOrphanedProvenanceLabel(ctx, ms.HeroldMessageID, removedWasInbox)
}

// parentLabel returns the parent's mailbox that was this account's provenance
// label before its separation, zero when there is none (re #644).
func (w *accountWorker) parentLabel(ctx context.Context) (store.MailboxID, error) {
	return store.ParentLabelMailbox(ctx, w.opts.store, w.account())
}

// dropOrphanedProvenanceLabel removes a provenance-label membership -- this
// account's label, or the parent's label it had before a separation -- from msgID when it
// is msgID's only remaining mailbox membership (re #319), unless the
// preservation rule (re #487) applies: a message the user has acted on in
// herold is moved to Archive instead of being dropped to zero membership.
// removedWasInbox reports whether the
// membership removeMessageStateMembership just removed was Inbox-attributed.
//
// The rule's untouched case is exactly "only INBOX plus the provenance
// label": removedWasInbox true and no herold-authored reply already in the
// message's thread. Anything else is touched --
//
//   - the just-removed membership was not Inbox (it was Archive-mapped, or a
//     custom label folder mapping this account had already placed the
//     message in -- "archived" / "labelled with a non-provenance label" in
//     the rule), or
//   - the message's thread already contains a herold-authored reply per
//     ThreadHasPrincipalSentMember (data the store has: a message in the
//     same thread whose ingest source is a submission -- a Sent-role
//     membership -- or whose From names one of the principal's identities;
//     "answered by a herold-authored reply" in the rule).
//
// A touched message keeps its provenance label and gains an Archive
// membership (creating the principal's Archive mailbox if needed) so it
// survives with the label intact; RemoveMessageFromMailbox is never called
// on the label in that case. An untouched message follows the delete as
// before: the store's own RemoveMessageFromMailbox applies its normal
// zero-membership contract once the label is dropped; nothing here deletes
// the blob or the classification record explicitly.
//
// A no-op when the account has no provenance label yet, msgID is unknown,
// the message is already gone (its last real membership removal already
// destroyed it), or the message currently has any membership other than
// such a label (already safe: it did not reach zero membership).
func (w *accountWorker) dropOrphanedProvenanceLabel(ctx context.Context, msgID store.MessageID, removedWasInbox bool) {
	provID := w.opts.account.ProvenanceMailboxID
	if provID == 0 || msgID == 0 {
		return
	}
	msg, err := w.opts.store.Meta().GetMessage(ctx, msgID)
	if err != nil {
		return
	}
	if len(msg.Mailboxes) != 1 {
		return
	}
	labelID := msg.Mailboxes[0].MailboxID
	if labelID != provID {
		if former, ferr := w.parentLabel(ctx); ferr != nil || former != labelID {
			return
		}
	}

	pid := store.PrincipalID(w.opts.account.PrincipalID)
	touched := !removedWasInbox || ThreadHasPrincipalSentMember(ctx, w.opts.store, pid, msg)
	if touched {
		archiveMB, aerr := w.ensureMailbox(ctx, pid, "Archive")
		if aerr != nil {
			w.opts.log.Warn("imapimport: failed to ensure Archive mailbox for preserved message",
				slog.String("account_id", w.opts.account.ID),
				slog.Uint64("msg_id", uint64(msgID)),
				slog.String("error", aerr.Error()),
			)
			return
		}
		if _, _, merr := w.opts.store.Meta().AddMessageToMailbox(ctx, msgID, archiveMB.ID); merr != nil && !errors.Is(merr, store.ErrConflict) {
			w.opts.log.Warn("imapimport: failed to preserve orphaned message into Archive",
				slog.String("account_id", w.opts.account.ID),
				slog.Uint64("msg_id", uint64(msgID)),
				slog.String("error", merr.Error()),
			)
		}
		return
	}

	if rerr := w.opts.store.Meta().RemoveMessageFromMailbox(ctx, msgID, labelID); rerr != nil && !errors.Is(rerr, store.ErrNotFound) {
		w.opts.log.Warn("imapimport: failed to drop orphaned provenance label",
			slog.String("account_id", w.opts.account.ID),
			slog.Uint64("msg_id", uint64(msgID)),
			slog.String("error", rerr.Error()),
		)
	}
}

// massExpungeGuardMinTracked is the minimum number of message_state rows a
// folder must have before the mass-expunge guard (re #487) treats its
// missing-fraction signal as meaningful. Below this floor a single
// legitimate expunge in a small or newly-mapped folder can swing the missing
// fraction to 100% (one gone out of one or two tracked rows); guarding on
// fraction alone at that scale would defer every ordinary single-message
// expunge indefinitely. Every folder below the floor reconciles immediately,
// matching the behaviour before this guard existed.
const massExpungeGuardMinTracked = 20

// massExpungeGuardFraction is the fraction of a folder's tracked
// message_state rows that may go missing from one UID SEARCH ALL result
// before reconcileExpungedMessages defers the pass instead of acting on it.
// The account behind #487 removed at most 16 tracked messages on any single
// legitimate day; a folder losing more than half its tracked rows in one
// pass is far more likely to be a truncated or empty SEARCH result (a
// reconnect race, a transient upstream hiccup the client read as "no
// messages") than a genuine mass deletion, so it is held back for
// corroboration instead of acted upon immediately.
const massExpungeGuardFraction = 0.5

// massExpungeConfirmPasses is the number of consecutive suspect passes (see
// massExpungeGuardFraction) required, for the same folder, before the guard
// lets the reconcile through and treats the drop as genuine. One suspect
// reading proves nothing about repeatability; two independent UID SEARCH ALL
// results agreeing that the same tracked mail is gone is the corroboration a
// truncated one-off response cannot produce. A UIDVALIDITY mismatch confirms
// a folder identity change immediately without waiting on this counter:
// syncFolder already resets the cursor and skips reconciliation entirely for
// that pass (see the UIDVALIDITY rollover handling in syncFolder), so this
// counter only ever governs the same-identity, large-missing-fraction case.
// A genuine mass purge upstream still converges within at most
// massExpungeConfirmPasses sync rounds -- an IDLE wake or poll interval
// apart on a stable connection, or the first two sessions after a
// reconnecting worker -- rather than wedging: the streak is a plain counter,
// never a permanent refusal.
const massExpungeConfirmPasses = 2

// emitMassExpungeGuardEvent records a system event (re #487) each time
// reconcileExpungedMessages defers a folder's reconcile pass because its
// missing fraction exceeded massExpungeGuardFraction without yet reaching
// massExpungeConfirmPasses corroborating passes. Always emitted, unlike
// emitDebugEvent's DebugLog gate: an operator needs to see the guard
// declining regardless of whether per-account debug logging happens to be
// on, since this is exactly the anomaly #487 asks to surface. Best-effort:
// an append failure is logged and does not affect the decision already
// made.
func (w *accountWorker) emitMassExpungeGuardEvent(ctx context.Context, upstreamFolder string, tracked, observed, missing, streak int, fraction float64) {
	ev := store.SystemEvent{
		At:      w.opts.clk.Now(),
		Action:  "imapimport.reconcile.guard_declined",
		ActorID: w.opts.account.ID,
		Subject: "imapimport:" + w.opts.account.ID + ":" + upstreamFolder,
		Outcome: store.OutcomeFailure,
		Message: fmt.Sprintf(
			"mass-expunge guard declined reconcile for %s: %d/%d tracked messages missing (%.0f%%), pass %d/%d",
			upstreamFolder, missing, tracked, fraction*100, streak, massExpungeConfirmPasses,
		),
		Metadata: map[string]string{
			"upstream_folder": upstreamFolder,
			"tracked_count":   fmt.Sprintf("%d", tracked),
			"observed_count":  fmt.Sprintf("%d", observed),
			"missing_count":   fmt.Sprintf("%d", missing),
			"fraction":        fmt.Sprintf("%.4f", fraction),
			"streak":          fmt.Sprintf("%d", streak),
		},
	}
	if err := w.opts.store.Meta().AppendSystemEvent(ctx, ev); err != nil {
		w.opts.log.Warn("imapimport: failed to append mass-expunge guard event",
			slog.String("account_id", w.opts.account.ID),
			slog.String("upstream_folder", upstreamFolder),
			slog.String("error", err.Error()),
		)
	}
}

// reconcileExpungedMessages detects upstream expunges for upstreamFolder: a
// message_state row whose UpstreamUID is absent from currentUIDs (the
// folder's just-observed full UID set) was expunged upstream since the last
// sync. Each such message loses the membership and state row this account
// recorded for that folder, mirroring the expunge (re #303), subject to the
// mass-expunge guard (re #487): when the folder has at least
// massExpungeGuardMinTracked tracked rows and the missing fraction exceeds
// massExpungeGuardFraction, the pass is deferred (a system event is
// recorded and nothing is removed) until massExpungeConfirmPasses
// consecutive passes agree. Best-effort per row; logs and continues past
// individual failures.
func (w *accountWorker) reconcileExpungedMessages(ctx context.Context, upstreamFolder string, currentUIDs []imap.UID) error {
	account := w.account()
	states, err := w.opts.store.Meta().ListIMAPImportMessageStatesByFolder(ctx, account.ID, upstreamFolder)
	if err != nil {
		return fmt.Errorf("imapimport: ListIMAPImportMessageStatesByFolder: %w", err)
	}
	if len(states) == 0 {
		return nil
	}
	present := make(map[uint32]bool, len(currentUIDs))
	for _, uid := range currentUIDs {
		present[uint32(uid)] = true
	}
	var missing []store.IMAPImportMessageState
	for _, s := range states {
		if !present[s.UpstreamUID] {
			missing = append(missing, s)
		} else if s.LastSyncedFlags&store.IMAPImportFlagDeletionPending != 0 {
			w.removeMessageStateMembership(ctx, s)
		}
	}
	if len(missing) == 0 {
		delete(w.massExpungeStreak, upstreamFolder)
		return nil
	}

	tracked := len(states)
	fraction := float64(len(missing)) / float64(tracked)
	if tracked >= massExpungeGuardMinTracked && fraction > massExpungeGuardFraction {
		if w.massExpungeStreak == nil {
			w.massExpungeStreak = make(map[string]int)
		}
		w.massExpungeStreak[upstreamFolder]++
		streak := w.massExpungeStreak[upstreamFolder]
		if streak < massExpungeConfirmPasses {
			w.emitMassExpungeGuardEvent(ctx, upstreamFolder, tracked, len(currentUIDs), len(missing), streak, fraction)
			return nil
		}
		// Confirmed: massExpungeConfirmPasses consecutive passes agree on
		// the drop. Reset the streak and let this pass's missing set
		// through below.
		delete(w.massExpungeStreak, upstreamFolder)
	} else {
		delete(w.massExpungeStreak, upstreamFolder)
	}

	for _, s := range missing {
		w.removeMessageStateMembership(ctx, s)
	}
	return nil
}

// excludeFolderCleanup removes any state a previously-synced folder left
// behind once it becomes excluded (re #305): every message_state row this
// account holds for upstreamFolder, and the mailbox membership each row
// produced, are removed through removeMessageStateMembership -- the same
// store-level removal path afe08c39 uses for an upstream expunge, so a
// message with another membership survives and one with none is destroyed
// by RemoveMessageFromMailbox's normal "last membership gone" contract. The
// folder's cursor row is dropped too, so a later un-exclusion starts a fresh
// initial sync (folderInitialised=false) rather than resuming a stale
// high-water mark. Called on every pass an excluded folder is seen upstream;
// once cleaned up, ListIMAPImportMessageStatesByFolder returns empty and this
// is a cheap no-op. Best-effort: a failure is logged and does not abort the
// pass.
func (w *accountWorker) excludeFolderCleanup(ctx context.Context, upstreamFolder string) {
	account := w.account()
	states, err := w.opts.store.Meta().ListIMAPImportMessageStatesByFolder(ctx, account.ID, upstreamFolder)
	if err != nil {
		w.opts.log.Warn("imapimport: excluded-folder cleanup: ListIMAPImportMessageStatesByFolder failed",
			slog.String("account_id", account.ID),
			slog.String("upstream_folder", upstreamFolder),
			slog.String("error", err.Error()),
		)
		return
	}
	for _, s := range states {
		w.removeMessageStateMembership(ctx, s)
	}
	if err := w.opts.store.Meta().DeleteIMAPImportFolderCursor(ctx, account.ID, upstreamFolder); err != nil && !errors.Is(err, store.ErrNotFound) {
		w.opts.log.Warn("imapimport: excluded-folder cleanup: DeleteIMAPImportFolderCursor failed",
			slog.String("account_id", account.ID),
			slog.String("upstream_folder", upstreamFolder),
			slog.String("error", err.Error()),
		)
	}
}

// specialUseAttrForName maps an upstream folder name to the SPECIAL-USE
// attribute bit herold provisions for it, or 0 when the name carries no
// special-use meaning (a plain folder). Shared by ensureMailbox's
// role-first resolution and its fresh-create fallback below.
func specialUseAttrForName(mbName string) store.MailboxAttributes {
	switch strings.ToUpper(mbName) {
	case "INBOX":
		return store.MailboxAttrInbox
	case "SENT", "SENT MAIL":
		return store.MailboxAttrSent
	case "DRAFTS":
		return store.MailboxAttrDrafts
	case "TRASH":
		return store.MailboxAttrTrash
	case "JUNK", "SPAM":
		return store.MailboxAttrJunk
	case "ARCHIVE":
		return store.MailboxAttrArchive
	}
	return 0
}

// ensureMailbox returns the herold mailbox named mbName owned by pid,
// creating it if absent. Mirrors protosmtp.session.ensureMailbox.
//
// When mbName maps to a special-use role (specialUseAttrForName), this
// first resolves to the account's EXISTING mailbox already carrying that
// role, whatever its name, before falling back to a name match (re #509):
// an upstream folder is commonly named differently from herold's
// provisioned mailbox for the same role (e.g. an upstream "Spam" folder
// where herold already provisioned "Junk"), and matching by name alone
// would create a second mailbox carrying the same \Junk attribute,
// violating RFC 8621 §2's one-mailbox-per-role rule and splitting the
// account's junk mail across two mailboxes the Suite and JMAP clients
// cannot both see through the single-role lookup.
func (w *accountWorker) ensureMailbox(ctx context.Context, pid store.PrincipalID, mbName string) (store.Mailbox, error) {
	mbs, err := w.opts.store.Meta().ListMailboxes(ctx, pid)
	if err != nil {
		return store.Mailbox{}, err
	}

	roleAttr := specialUseAttrForName(mbName)
	if roleAttr != 0 {
		if mb, ok := store.FindMailboxByRoleAttr(mbs, roleAttr, 0); ok {
			return mb, nil
		}
	}

	for _, mb := range mbs {
		if strings.EqualFold(mb.Name, mbName) {
			return mb, nil
		}
	}
	// Create the mailbox with appropriate SPECIAL-USE attributes.
	mb, err := w.opts.store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: pid,
		Name:        mbName,
		Attributes:  roleAttr,
	})
	if err != nil {
		// Race: another goroutine may have inserted the same mailbox.
		if errors.Is(err, store.ErrConflict) {
			mbs2, _ := w.opts.store.Meta().ListMailboxes(ctx, pid)
			if roleAttr != 0 {
				if mb2, ok := store.FindMailboxByRoleAttr(mbs2, roleAttr, 0); ok {
					return mb2, nil
				}
			}
			for _, mb2 := range mbs2 {
				if strings.EqualFold(mb2.Name, mbName) {
					return mb2, nil
				}
			}
		}
		return store.Mailbox{}, err
	}
	return mb, nil
}

// ensureProvenanceMailbox makes sure this account's provenance label
// (REQ-IMAP-IMP-100..101) exists and caches its id on the account row and
// the in-memory account copy. The label is a normal herold Mailbox with no
// special-use role, named from the account name. Idempotent: a no-op once
// the id is cached. A cached id that names another principal's mailbox is
// replaced by the owner's mailbox of the same name (REQ-IMAP-IMP-107); the
// memberships of stored messages stay as they are. Called once per session
// before the first ingest and from refreshBinding.
func (w *accountWorker) ensureProvenanceMailbox(ctx context.Context) error {
	if acc := w.account(); acc.ProvenanceMailboxID != 0 {
		label, err := store.ProvenanceLabelUnder(ctx, w.opts.store, acc, acc.PrincipalID)
		if err != nil || label == 0 || label == acc.ProvenanceMailboxID {
			return err
		}
		if err := w.opts.store.Meta().SetIMAPImportProvenanceMailbox(ctx, acc.ID, label); err != nil {
			return err
		}
		w.updateAccount(func(a *store.IMAPImportAccount) { a.ProvenanceMailboxID = label })
		return nil
	}
	pid := store.PrincipalID(w.opts.account.PrincipalID)
	name := w.opts.account.AccountName
	if name == "" {
		name = "Imported (" + w.opts.account.Host + ")"
	}

	// Find an existing mailbox by name; adopt it if present (so a restart
	// after the row was created but before the id was cached re-binds it).
	mbs, err := w.opts.store.Meta().ListMailboxes(ctx, pid)
	if err != nil {
		return err
	}
	var mbID store.MailboxID
	for _, mb := range mbs {
		if strings.EqualFold(mb.Name, name) {
			mbID = mb.ID
			break
		}
	}
	if mbID == 0 {
		// Create with NO special-use role (REQ-IMAP-IMP-101).
		mb, ierr := w.opts.store.Meta().InsertMailbox(ctx, store.Mailbox{
			PrincipalID: pid,
			Name:        name,
			Attributes:  store.MailboxAttributes(0),
		})
		if ierr != nil {
			if errors.Is(ierr, store.ErrConflict) {
				mbs2, _ := w.opts.store.Meta().ListMailboxes(ctx, pid)
				for _, mb2 := range mbs2 {
					if strings.EqualFold(mb2.Name, name) {
						mbID = mb2.ID
						break
					}
				}
			}
			if mbID == 0 {
				return ierr
			}
		} else {
			mbID = mb.ID
		}
	}

	if err := w.opts.store.Meta().SetIMAPImportProvenanceMailbox(ctx, w.opts.account.ID, mbID); err != nil {
		return err
	}
	w.updateAccount(func(a *store.IMAPImportAccount) { a.ProvenanceMailboxID = mbID })
	return nil
}

// addProvenanceLabel adds the account's provenance-label membership to msgID
// (REQ-IMAP-IMP-100). Idempotent: an existing membership (ErrConflict) is
// ignored, so backfilled and re-synced mail converge on a single membership.
// A no-op when the provenance label has not been created yet (id zero) or the
// message id is unknown. A stored message that is in the parent's label this
// account had before a separation (former, zero when there is none) keeps its
// memberships as they are (re #644).
//
// Flags are per-(message, mailbox) in the store, and AddMessageToMailbox
// always starts a fresh membership unseen -- so without the mirror below, a
// message already $seen via its other (e.g. Sent-role) membership would
// render unread the moment a mailbox-scoped query (a label view's
// collapsed-thread representative, or an unscoped Email/get that happens to
// pick the label's membership as "first") reads the provenance label's own
// row (re #316). The provenance label exists to make the import channel
// browsable (REQ-IMAP-IMP-100), not to carry independent read/unread
// semantics, so it mirrors $seen from whatever other membership the message
// already carries at the moment the label is attached.
func (w *accountWorker) addProvenanceLabel(ctx context.Context, msgID store.MessageID, former store.MailboxID) {
	provID := w.opts.account.ProvenanceMailboxID
	if provID == 0 || msgID == 0 {
		return
	}
	if former != 0 {
		msg, err := w.opts.store.Meta().GetMessage(ctx, msgID)
		if err != nil {
			return
		}
		for _, mm := range msg.Mailboxes {
			if mm.MailboxID == former {
				return
			}
		}
	}
	if _, _, err := w.opts.store.Meta().AddMessageToMailbox(ctx, msgID, provID); err != nil {
		if !errors.Is(err, store.ErrConflict) {
			w.opts.log.Warn("imapimport: failed to add provenance label",
				slog.String("account_id", w.opts.account.ID),
				slog.String("error", err.Error()))
		}
		return
	}
	if msg, gerr := w.opts.store.Meta().GetMessage(ctx, msgID); gerr == nil {
		seen := false
		for _, mm := range msg.Mailboxes {
			if mm.MailboxID != provID && mm.Flags&store.MessageFlagSeen != 0 {
				seen = true
				break
			}
		}
		if seen {
			if _, uerr := w.opts.store.Meta().UpdateMessageFlags(ctx, msgID, provID, store.MessageFlagSeen, 0, nil, nil, 0); uerr != nil {
				w.opts.log.Warn("imapimport: failed to mirror $seen onto provenance label",
					slog.String("account_id", w.opts.account.ID),
					slog.String("error", uerr.Error()))
			}
		}
	}
}

// envelopeFromParsed extracts the cached envelope fields the store
// expects on a Message row. Mirrors protosmtp.envelopeFromParsed.
func envelopeFromParsed(msg mailparse.Message) store.Envelope {
	join := func(addrs []mail.Address) string {
		parts := make([]string, 0, len(addrs))
		for _, a := range addrs {
			parts = append(parts, a.String())
		}
		return strings.Join(parts, ", ")
	}
	var refs string
	if len(msg.Envelope.References) > 0 {
		parts := make([]string, len(msg.Envelope.References))
		for i, r := range msg.Envelope.References {
			parts[i] = "<" + r + ">"
		}
		refs = strings.Join(parts, " ")
	}
	return store.Envelope{
		Subject:    msg.Envelope.Subject,
		From:       join(msg.Envelope.From),
		To:         join(msg.Envelope.To),
		Cc:         join(msg.Envelope.Cc),
		Bcc:        join(msg.Envelope.Bcc),
		MessageID:  msg.Envelope.MessageID,
		InReplyTo:  strings.Join(msg.Envelope.InReplyTo, " "),
		References: refs,
	}
}

// storeFlagsFromIMAP maps IMAP system flags to store.MessageFlags.
// Only \Seen, \Flagged, \Draft, \Answered round-trip
// (REQ-IMAP-IMP-41).
func storeFlagsFromIMAP(flags []imap.Flag) store.MessageFlags {
	var sf store.MessageFlags
	for _, f := range flags {
		switch f {
		case imap.FlagSeen:
			sf |= store.MessageFlagSeen
		case imap.FlagFlagged:
			sf |= store.MessageFlagFlagged
		case imap.FlagDraft:
			sf |= store.MessageFlagDraft
		case imap.FlagAnswered:
			sf |= store.MessageFlagAnswered
		}
	}
	return sf
}

// syncedFlagsFromIMAP maps IMAP system flags to the
// IMAPImportSyncedFlags bitfield (only \Seen and \Flagged tracked for
// write-back conflict resolution, REQ-IMAP-IMP-42).
func syncedFlagsFromIMAP(flags []imap.Flag) store.IMAPImportSyncedFlags {
	var sf store.IMAPImportSyncedFlags
	for _, f := range flags {
		switch f {
		case imap.FlagSeen:
			sf |= store.IMAPImportFlagSeen
		case imap.FlagFlagged:
			sf |= store.IMAPImportFlagFlagged
		}
	}
	return sf
}

// ingestedSyncedFlags returns the IMAPImportSyncedFlags baseline to record
// as LastSyncedFlags right after a message lands in msgID/mailboxID via this
// sync round. It reads the message back from the store rather than
// recomputing from the raw upstream flags so it always matches what herold
// actually holds -- including the \Seen force insertNewMessage applies to a
// \Sent-role mailbox (re #316). Recording anything else would reintroduce
// the durability bug: a later down-sync/write-back reconcile would see
// herold's forced $seen as a spurious conflict against a stale
// upstream-only baseline and clear it right back (REQ-IMAP-IMP-42). Falls
// back to the raw upstream flags on a read error (best-effort, matches the
// pre-existing behaviour).
func (w *accountWorker) ingestedSyncedFlags(ctx context.Context, upstream []imap.Flag, msgID store.MessageID) store.IMAPImportSyncedFlags {
	if msg, err := w.opts.store.Meta().GetMessage(ctx, msgID); err == nil {
		return syncedFlagsFromStoreFlags(msg.Flags)
	}
	return syncedFlagsFromIMAP(upstream)
}

// hasAttr reports whether attrs contains the given attribute.
func hasAttr(attrs []imap.MailboxAttr, target imap.MailboxAttr) bool {
	for _, a := range attrs {
		if a == target {
			return true
		}
	}
	return false
}

// hasFlag reports whether flags contains the given IMAP system flag.
func hasFlag(flags []imap.Flag, target imap.Flag) bool {
	for _, f := range flags {
		if f == target {
			return true
		}
	}
	return false
}
