<script lang="ts">
  /**
   * Sticky thread-action toolbar (REQ-UI-19a..d, REQ-UI-20). Renders
   * over the scrollable thread reader so the actions stay visible as
   * the user scrolls through long conversations. Every action operates
   * on the *whole thread* via the bulk-op helpers (REQ-MAIL-51..54
   * thread expansion); the seed id is the thread's most-recent email.
   *
   * Per re #98 actions live exclusively at thread scope. The per-message
   * action row was removed; reactions moved into the message header;
   * reply / forward live in the fixed reply bar at the bottom. The toolbar
   * uses the THREAD_ACTIONS registry directly with a fixed visible count.
   *
   * The trailing three-dot more-menu (REQ-UI-19c) carries the thread-level
   * items that have no toolbar button: mark important / not important and
   * Download thread (REQ-MAIL-143). Callers append further groups through
   * `menuSections`; each renders below a separator (app actions,
   * REQ-APPS-01).
   */
  import { mail, isInAnyJunkMailbox } from './store.svelte';
  import { navigateBackFromThread } from './navigate-back';
  import { unreadNeighbours, openThreadReplacing } from './thread-neighbours';
  import { movePicker } from './move-picker.svelte';
  import { labelPicker } from './label-picker.svelte';
  import { snoozePicker } from './snooze-picker.svelte';
  import { managedRules } from '../settings/managed-rules.svelte';
  import { llmTransparency } from '../llm/transparency.svelte';
  import { THREAD_ACTIONS } from './actions';
  import { auth } from '../auth/auth.svelte';
  import { threadDownloadLink } from './thread-download';
  import ThreadMoreMenu, { type MoreMenuItem, type MoreMenuSection } from './ThreadMoreMenu.svelte';
  import { pickMarkUnreadAnchor } from './mark-unread-anchor';
  import ImportantIcon from '../icons/ImportantIcon.svelte';
  import DownloadIcon from '../icons/DownloadIcon.svelte';
  import { t } from '../i18n/i18n.svelte';
  import ArchiveIcon from '../icons/ArchiveIcon.svelte';
  import TrashIcon from '../icons/TrashIcon.svelte';
  import RestoreIcon from '../icons/RestoreIcon.svelte';
  import MarkUnreadIcon from '../icons/MarkUnreadIcon.svelte';
  import SnoozeIcon from '../icons/SnoozeIcon.svelte';
  import MoveIcon from '../icons/MoveIcon.svelte';
  import LabelIcon from '../icons/LabelIcon.svelte';
  import PrintIcon from '../icons/PrintIcon.svelte';
  import MuteIcon from '../icons/MuteIcon.svelte';
  import UnmuteIcon from '../icons/UnmuteIcon.svelte';
  import SpamIcon from '../icons/SpamIcon.svelte';
  import PhishingIcon from '../icons/PhishingIcon.svelte';
  import BlockIcon from '../icons/BlockIcon.svelte';
  import NotSpamIcon from '../icons/NotSpamIcon.svelte';
  import InspectClassificationIcon from '../icons/InspectClassificationIcon.svelte';
  import NotSpamDialog from './NotSpamDialog.svelte';
  import LLMInspectModal from '../llm/LLMInspectModal.svelte';
  import type { Email } from './types';

  interface Props {
    threadId: string;
    /** Most recent email in the thread; used as the bulk-op seed. */
    latest: Email;
    /** Handler that opens the print dialog. Lives in ThreadReader so
     *  the message-expansion side effect can be coordinated. */
    onPrint: () => void;
    /**
     * When true, the toolbar is rendered inside the chrome-less standalone
     * thread-window popup (/#/thread-window/<id>). In this mode:
     *   - The back arrow is hidden — the popup has no thread list to return to.
     *   - Thread-leaving actions (archive, delete, etc.) call window.close()
     *     instead of navigateBackFromThread(), because there is no listing to
     *     navigate back to inside the popup.
     */
    standalone?: boolean;
    /**
     * Extra more-menu groups rendered below the built-in items, each
     * after a separator. Empty groups are not rendered.
     */
    menuSections?: MoreMenuSection[];
    /**
     * The set of currently-expanded message ids (re #526), owned by
     * ThreadReader. Drives the Mark unread button's anchor: the first
     * expanded message in thread order, or the thread's last message
     * when nothing is expanded. Optional for callers (tests) that don't
     * exercise Mark unread; defaults to an empty set, which anchors on
     * the last message.
     */
    expanded?: ReadonlySet<string>;
  }
  let {
    threadId,
    latest,
    onPrint,
    standalone = false,
    menuSections = [],
    expanded = new Set(),
  }: Props = $props();

  // Previous / next unread thread in the list the thread was opened from
  // (re #573); both null when that list is not available.
  let neighbours = $derived(standalone ? { prev: null, next: null } : unreadNeighbours(threadId));

  let inboxId = $derived(mail.inbox?.id);
  let trashId = $derived(mail.trash?.id);
  // Derive all emails in the thread so isInInbox reflects the full
  // conversation. A thread where the latest message is the user's own reply
  // (in Sent) should still show Archive when earlier messages are in the
  // Inbox. re #35.
  let threadEmails = $derived(mail.threadEmails(threadId));
  let inboxEmailIds = $derived(
    inboxId
      ? threadEmails.filter((e) => Boolean(e.mailboxIds[inboxId])).map((e) => e.id)
      : [],
  );
  let isInInbox = $derived(inboxEmailIds.length > 0);
  let isInTrash = $derived(Boolean(trashId && latest.mailboxIds[trashId]));
  // "Not spam" (issue #382) is only offered on a message actually filed
  // to Junk -- mirrors isInTrash's latest-only check rather than
  // isInInbox's whole-thread check, since Not spam operates on `latest`.
  // Checked against every junk-role mailbox (re #509): an account can
  // transiently hold more than one (a pre-repair duplicate), and a
  // message filed to the one a single-mailbox lookup does not pick up
  // must still be treated as Junk here.
  let isInJunk = $derived(isInAnyJunkMailbox(latest.mailboxIds, mail.mailboxes));

  // "Why was this classified?" (issue #390) opens LLMInspectModal for the
  // thread's latest message, fed by Email/llmInspect. Fetch the record
  // whenever the shown message changes so the action's visibility reflects
  // whether a classification record actually exists for it.
  $effect(() => {
    if (llmTransparency.available) {
      void llmTransparency.fetchInspect(latest.id);
    }
  });
  let inspectRecord = $derived(llmTransparency.inspectResult(latest.id));
  let hasClassification = $derived(
    inspectRecord !== null && inspectRecord !== 'loading' && inspectRecord !== 'error',
  );
  let inspectModalOpen = $state(false);

  // Mute state for the thread — used by the mute/unmute action.
  let isMuted = $derived(managedRules.isThreadMuted(threadId));

  // Sender email from the most-recent message in the thread (for block sender).
  let senderEmail = $derived(latest.from?.[0]?.email ?? '');

  // Block sender confirmation state.
  let blockConfirmOpen = $state(false);
  let blockError = $state<string | null>(null);
  let blockInProgress = $state(false);

  /**
   * Leave the current thread after a thread-scoped action.
   *
   * In standalone mode (the chrome-less thread-window popup) there is no
   * thread list to navigate back to, so the popup is closed via
   * window.close().  In the normal shell, navigateBackFromThread() returns
   * the user to the listing they came from.
   */
  function leaveThread(): void {
    if (standalone) {
      window.close();
    } else {
      navigateBackFromThread();
    }
  }

  function archive(): void {
    // Archive every inbox-member email in the thread, not only latest.id,
    // so threads whose newest message is a self-sent reply (in Sent) are
    // fully removed from the Inbox. re #35.
    //
    // When the thread is already fully archived (inboxEmailIds is empty),
    // skip the network call but still leave the thread view.  Archive is
    // idempotent: the user opened the thread from some listing (All Mail,
    // Archive) and expects the same leave behaviour regardless of whether a
    // JMAP call was needed. re #35.
    if (inboxEmailIds.length === 0) {
      leaveThread();
      return;
    }
    void mail.bulkArchive(inboxEmailIds);
    leaveThread();
  }

  function deleteThread(): void {
    void mail.bulkDelete([latest.id]);
    leaveThread();
  }

  // Restore the thread out of Trash. Mirrors the previous per-message
  // restore (re #29) at thread scope: restoring the latest email rehomes
  // the conversation; the user is sent back to the listing afterwards.
  function restoreThread(): void {
    void mail.restoreFromTrash(latest.id);
    leaveThread();
  }

  /**
   * Mark unread (re #526): anchored at the first currently-expanded
   * message (the messages the user has actually seen), falling back to
   * the last message when nothing is expanded. Delegates to the same
   * `markUnreadFromHere` operation the per-message "Mark unread from
   * here" kebab item uses (REQ-MAIL-133a) -- optimistic with Undo,
   * leaving collapsed earlier messages untouched -- instead of
   * `markThreadSeen`, which flipped every message in the thread
   * regardless of what was shown.
   */
  function markUnread(): void {
    const anchor = pickMarkUnreadAnchor(threadEmails, expanded);
    if (anchor) void mail.markUnreadFromHere(threadId, anchor);
    leaveThread();
  }

  function snooze(): void {
    snoozePicker.open(latest.id);
  }

  function move(): void {
    movePicker.openBulk([latest.id]);
  }

  function applyLabels(): void {
    labelPicker.openBulk([latest.id]);
  }

  async function handleMuteToggle(): Promise<void> {
    if (isMuted) {
      await managedRules.unmuteThread(threadId);
    } else {
      await managedRules.muteThread(threadId);
    }
  }

  // Match the archive / delete / markUnread pattern: kick the server
  // call off in the background and leave the thread immediately.  The
  // optimistic patch in mail.reportSpam already removes the message from
  // the list view; the undo toast is global, so the user can still undo
  // from the listing (or from the standalone popup before it closes).
  function handleReportSpam(): void {
    void mail.reportSpam(latest.id, 'spam');
    leaveThread();
  }

  function handleReportPhishing(): void {
    void mail.reportSpam(latest.id, 'phishing');
    leaveThread();
  }

  // "Not spam" dialog state (issue #382). Unlike the other thread actions,
  // this one does not leave the thread on click -- it opens a chooser
  // (NotSpamDialog) and only navigates away once the user confirms the
  // move, matching the block-sender confirm pattern below.
  let notSpamDialogOpen = $state(false);

  function openNotSpamDialog(): void {
    notSpamDialogOpen = true;
  }

  function closeNotSpamDialog(): void {
    notSpamDialogOpen = false;
  }

  function handleNotSpamMoved(): void {
    notSpamDialogOpen = false;
    leaveThread();
  }

  function openInspectModal(): void {
    inspectModalOpen = true;
  }

  function closeInspectModal(): void {
    inspectModalOpen = false;
  }

  function openBlockConfirm(): void {
    blockError = null;
    blockConfirmOpen = true;
  }

  function closeBlockConfirm(): void {
    blockConfirmOpen = false;
    blockError = null;
  }

  async function confirmBlock(): Promise<void> {
    if (!senderEmail) return;
    blockInProgress = true;
    blockError = null;
    try {
      await managedRules.blockSender(senderEmail);
      blockConfirmOpen = false;
    } catch (err) {
      blockError = err instanceof Error ? err.message : 'Block failed';
    } finally {
      blockInProgress = false;
    }
  }

  // ── Thread action descriptors ─────────────────────────────────────────

  type ThreadActionKey =
    | 'archive'
    | 'deleteThread'
    | 'restoreThread'
    | 'markUnread'
    | 'snoozeThread'
    | 'moveThread'
    | 'labelThread'
    | 'muteThread'
    | 'inspectClassification'
    | 'notSpam'
    | 'reportSpam'
    | 'reportPhishing'
    | 'blockSender'
    | 'print';

  interface ThreadActionDesc {
    visible: boolean;
    label: string;
    shortcut?: string;
    onclick: () => void;
    ariaPressed?: boolean;
  }

  let allThreadActions = $derived.by((): Record<ThreadActionKey, ThreadActionDesc> => ({
    archive: {
      // Show Archive whenever the thread is not in Trash: both for inbox
      // threads (the common case) and for already-archived threads (a no-op
      // that keeps the action consistent across all non-trash contexts). re #35.
      visible: !isInTrash,
      label: t('thread.archive'),
      shortcut: 'e',
      onclick: archive,
    },
    deleteThread: {
      visible: !isInTrash,
      label: t('thread.delete'),
      shortcut: '#',
      onclick: deleteThread,
    },
    restoreThread: {
      visible: isInTrash,
      label: t('thread.restore'),
      onclick: restoreThread,
    },
    markUnread: {
      visible: true,
      label: t('thread.markUnread'),
      shortcut: 'u',
      onclick: markUnread,
    },
    snoozeThread: {
      visible: true,
      label: t('thread.snooze'),
      onclick: snooze,
    },
    moveThread: {
      visible: true,
      label: t('thread.move'),
      onclick: move,
    },
    labelThread: {
      visible: true,
      label: t('thread.label'),
      onclick: applyLabels,
    },
    muteThread: {
      visible: true,
      label: isMuted ? t('msg.unmuteThread') : t('msg.muteThread'),
      onclick: () => void handleMuteToggle(),
      ariaPressed: isMuted,
    },
    inspectClassification: {
      visible: hasClassification,
      label: t('msg.inspectClassification'),
      onclick: openInspectModal,
    },
    notSpam: {
      visible: isInJunk,
      label: t('msg.notSpam'),
      onclick: openNotSpamDialog,
    },
    reportSpam: {
      // Hidden once the message is already in Junk (re #509): offering
      // "report as spam" on a message already filed to Junk makes no
      // sense -- Not spam is the only action that applies there.
      visible: !isInJunk,
      label: t('msg.reportSpam'),
      onclick: () => void handleReportSpam(),
    },
    reportPhishing: {
      visible: !isInJunk,
      label: t('msg.reportPhishing'),
      onclick: () => void handleReportPhishing(),
    },
    blockSender: {
      visible: Boolean(senderEmail),
      label: t('msg.blockSender'),
      onclick: openBlockConfirm,
    },
    print: {
      visible: true,
      label: t('thread.print'),
      onclick: onPrint,
    },
  }));

  // ── More-menu (REQ-UI-19c) ─────────────────────────────────────────────

  let isImportant = $derived(Boolean(latest.keywords.$important));

  // REQ-MAIL-143: absent when the session lacks the thread-export
  // capability. The zip is named after the thread's first message so a
  // "Re: " prefix on later replies does not leak into the filename.
  let downloadLink = $derived(
    threadDownloadLink(auth.session, {
      accountId: mail.emailAccountId.get(latest.id) ?? mail.mailAccountId,
      threadId,
      subject: threadEmails[0]?.subject ?? latest.subject,
    }),
  );

  let menuItems = $derived.by((): MoreMenuItem[] => {
    const items: MoreMenuItem[] = [
      {
        id: 'toggleImportant',
        label: isImportant ? t('thread.markNotImportant') : t('thread.markImportant'),
        icon: ImportantIcon,
        onclick: () => void mail.toggleImportant(latest.id),
      },
    ];
    if (downloadLink) {
      items.push({
        id: 'downloadThread',
        label: t('thread.download'),
        icon: DownloadIcon,
        href: downloadLink.href,
        download: downloadLink.filename,
      });
    }
    return items;
  });

  // All visible thread actions in canonical order — shown directly as icon
  // buttons; there is no overflow menu.
  let orderedThreadActions = $derived.by(() => {
    const result: Array<{ id: ThreadActionKey; desc: ThreadActionDesc }> = [];
    for (const def of THREAD_ACTIONS) {
      const id = def.id as ThreadActionKey;
      const desc = allThreadActions[id];
      if (!desc || !desc.visible) continue;
      result.push({ id, desc });
    }
    return result;
  });
</script>

<div class="thread-toolbar" role="toolbar" aria-label={t('thread.back')}>
  {#if !standalone}
    <button
      type="button"
      class="icon-btn back"
      aria-label={t('thread.back')}
      title={t('thread.back')}
      onclick={navigateBackFromThread}
    >
      <svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor" aria-hidden="true">
        <path d="M15.5 4 8 12l7.5 8 1.5-1.5L11 12l6-6.5z" />
      </svg>
    </button>

    {#if neighbours.prev}
      <button
        type="button"
        class="icon-btn prev-unread"
        aria-label={t('thread.prevUnread')}
        title={t('thread.prevUnread')}
        onclick={() => openThreadReplacing(neighbours.prev!)}
      >
        <svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor" aria-hidden="true">
          <path d="M12 8 5.5 14.5 7 16l5-5 5 5 1.5-1.5z" />
        </svg>
      </button>
    {/if}
    {#if neighbours.next}
      <button
        type="button"
        class="icon-btn next-unread"
        aria-label={t('thread.nextUnread')}
        title={t('thread.nextUnread')}
        onclick={() => openThreadReplacing(neighbours.next!)}
      >
        <svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor" aria-hidden="true">
          <path d="M12 16 5.5 9.5 7 8l5 5 5-5 1.5 1.5z" />
        </svg>
      </button>
    {/if}

    <span class="divider" aria-hidden="true"></span>
  {/if}

  {#each orderedThreadActions as { id, desc } (id)}
    <button
      type="button"
      class="action-btn"
      class:danger={id === 'deleteThread'}
      class:muted={id === 'muteThread' && isMuted}
      aria-label={desc.label}
      title={desc.label}
      aria-pressed={desc.ariaPressed}
      onclick={desc.onclick}
    >
      {#if id === 'archive'}
        <ArchiveIcon size={16} />
      {:else if id === 'deleteThread'}
        <TrashIcon size={16} />
      {:else if id === 'restoreThread'}
        <RestoreIcon size={16} />
      {:else if id === 'markUnread'}
        <MarkUnreadIcon size={16} />
      {:else if id === 'snoozeThread'}
        <SnoozeIcon size={16} />
      {:else if id === 'moveThread'}
        <MoveIcon size={16} />
      {:else if id === 'labelThread'}
        <LabelIcon size={16} />
      {:else if id === 'muteThread'}
        {#if isMuted}<UnmuteIcon size={16} />{:else}<MuteIcon size={16} />{/if}
      {:else if id === 'inspectClassification'}
        <InspectClassificationIcon size={16} />
      {:else if id === 'notSpam'}
        <NotSpamIcon size={16} />
      {:else if id === 'reportSpam'}
        <SpamIcon size={16} />
      {:else if id === 'reportPhishing'}
        <PhishingIcon size={16} />
      {:else if id === 'blockSender'}
        <BlockIcon size={16} />
      {:else if id === 'print'}
        <PrintIcon size={16} />
      {/if}
    </button>
  {/each}

  <ThreadMoreMenu items={menuItems} sections={menuSections} />

  <span class="spacer" aria-hidden="true"></span>
</div>

<!-- "Why was this classified?" modal (issue #390): classifier verdict + reason. -->
{#if inspectModalOpen}
  <LLMInspectModal emailId={latest.id} onClose={closeInspectModal} />
{/if}

<!-- "Not spam" dialog (issue #382): move to Inbox + optional never-spam rule. -->
{#if notSpamDialogOpen}
  <NotSpamDialog
    emailId={latest.id}
    senderEmail={senderEmail}
    onclose={closeNotSpamDialog}
    onmoved={handleNotSpamMoved}
  />
{/if}

<!-- Block sender confirmation modal for thread toolbar. -->
{#if blockConfirmOpen}
  <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
  <div
    class="block-modal"
    role="dialog"
    aria-modal="true"
    aria-label="Block sender"
    tabindex="-1"
    onkeydown={(e) => { if (e.key === 'Escape') closeBlockConfirm(); }}
  >
    <p class="block-modal-body">
      Block all messages from <strong>{senderEmail}</strong>?
      Existing messages stay; future messages go to Trash.
      You can unblock them later in Settings &rarr; Filters.
    </p>
    {#if blockError}
      <p class="block-modal-error" role="alert">{blockError}</p>
    {/if}
    <div class="block-modal-actions">
      <button
        type="button"
        onclick={() => void confirmBlock()}
        disabled={blockInProgress}
      >
        {blockInProgress ? 'Blocking...' : 'Block sender'}
      </button>
      <button type="button" onclick={closeBlockConfirm}>
        Cancel
      </button>
    </div>
  </div>
{/if}

<style>
  .thread-toolbar {
    display: flex;
    align-items: center;
    gap: var(--spacing-02);
    padding: var(--spacing-03) var(--spacing-05);
    background: var(--background);
    border-bottom: 1px solid var(--border-subtle-01);
    flex-shrink: 0;
    flex-wrap: wrap;
  }
  .divider {
    width: 1px;
    height: 24px;
    background: var(--border-subtle-02);
    margin: 0 var(--spacing-02);
  }
  .spacer {
    flex: 1;
  }

  /* Back button: icon-only, always visible. */
  .icon-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 36px;
    height: 36px;
    border-radius: var(--radius-pill);
    color: var(--text-secondary);
    background: transparent;
    transition: background var(--duration-fast-02) var(--easing-productive-enter),
      color var(--duration-fast-02) var(--easing-productive-enter);
  }
  .icon-btn:hover {
    background: var(--layer-02);
    color: var(--text-primary);
  }
  .icon-btn.back {
    color: var(--text-primary);
  }

  /* Thread action icon buttons — icon-only, same visual language as .icon-btn. */
  .action-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 36px;
    height: 36px;
    border-radius: var(--radius-pill);
    color: var(--text-secondary);
    background: transparent;
    transition: background var(--duration-fast-02) var(--easing-productive-enter),
      color var(--duration-fast-02) var(--easing-productive-enter);
  }
  .action-btn:hover {
    background: var(--layer-02);
    color: var(--text-primary);
  }
  .action-btn.danger:hover {
    color: var(--support-error);
  }
  .action-btn.muted {
    color: var(--text-helper);
  }

  /* Block-sender modal (shown below the toolbar). */
  .block-modal {
    margin: 0 var(--spacing-05) var(--spacing-04);
    padding: var(--spacing-04);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    display: flex;
    flex-direction: column;
    gap: var(--spacing-03);
  }
  .block-modal-body {
    color: var(--text-primary);
    font-size: var(--type-body-compact-01-size);
    margin: 0;
  }
  .block-modal-error {
    color: var(--support-error);
    font-size: var(--type-body-compact-01-size);
    margin: 0;
  }
  .block-modal-actions {
    display: flex;
    gap: var(--spacing-03);
    flex-wrap: wrap;
  }
  .block-modal-actions button {
    padding: var(--spacing-02) var(--spacing-04);
    background: var(--layer-02);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    color: var(--text-primary);
    min-height: var(--touch-min);
    font-size: var(--type-body-compact-01-size);
  }
  .block-modal-actions button:hover {
    background: var(--layer-03);
  }
  .block-modal-actions button:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  @media print {
    .thread-toolbar,
    .block-modal {
      display: none;
    }
  }
</style>
