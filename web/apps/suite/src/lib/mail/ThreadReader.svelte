<script lang="ts">
  import { untrack } from 'svelte';
  import { mail, isInAnyJunkMailbox } from './store.svelte';
  import MessageAccordion from './MessageAccordion.svelte';
  import ThreadToolbar from './ThreadToolbar.svelte';
  import ThreadReplyBar from './ThreadReplyBar.svelte';
  import ThreadInlineComposer from './ThreadInlineComposer.svelte';
  import TaggedAddressBanner from './TaggedAddressBanner.svelte';
  import UnsubscribeButton from './UnsubscribeButton.svelte';
  import ThreadNewReplyBanner from './ThreadNewReplyBanner.svelte';
  import { keyboard } from '../keyboard/engine.svelte';
  import { t } from '../i18n/i18n.svelte';
  import { labelForeground } from './label-color';
  import type { Email } from './types';
  import { pickInitialExpanded } from './pick-initial-expanded';
  import { pickInitialScrollTarget } from './initial-scroll-target';
  import { threadSubject } from './thread-subject';
  import { auth } from '../auth/auth.svelte';
  import { i18n } from '../i18n/i18n.svelte';
  import { deriveAppActions } from '../apps/app-actions';
  import { appActionsSection } from '../apps/app-actions-menu';
  import { appInvoker } from '../apps/app-invoke.svelte';

  interface Props {
    threadId: string;
    /**
     * When true, the reader is running inside the chrome-less standalone
     * thread-window popup. Forwarded to ThreadToolbar so it can hide the
     * back arrow and close the popup instead of navigating on leave actions.
     */
    standalone?: boolean;
  }
  let { threadId, standalone = false }: Props = $props();

  // Kick off thread load on prop change. untrack() prevents the load
  // function's synchronous read-modify-write of its status cell from
  // becoming a dep of this effect, which would otherwise produce a tight
  // retry loop on JMAP errors.
  $effect(() => {
    const tid = threadId;
    untrack(() => {
      void mail.loadThread(tid);
    });
  });

  // Register the currently-open thread with the store so the Email/changes
  // handler can populate `pendingArrivals` for it (issue #118). Cleared
  // on unmount and when the threadId prop changes; the store also wipes
  // any stale banner entries for other threads when the open thread
  // changes.
  $effect(() => {
    const tid = threadId;
    mail.setOpenThread(tid);
    return () => {
      if (mail.openThreadId === tid) mail.setOpenThread(null);
    };
  });

  let scrollContainerEl = $state<HTMLDivElement | null>(null);

  /**
   * Accept all pending arrivals for the current thread: advance the
   * committed snapshot so they appear in the rendered list and scroll the
   * first new message into view (issue #118). Wired to the new-reply
   * banner's "Neue Antwort anzeigen" button and the `n` keyboard shortcut.
   */
  async function handleAccept(): Promise<void> {
    const newEmails = mail.acceptPendingArrivals(threadId);
    if (newEmails.length === 0) return;
    // Wait two animation frames: first for Svelte to update `expanded` via
    // the auto-expand effect, second for the DOM to lay out the new accordions.
    await new Promise((r) => requestAnimationFrame(() => r(null)));
    await new Promise((r) => requestAnimationFrame(() => r(null)));
    const container = scrollContainerEl;
    if (!container) return;
    const firstNew = newEmails[0];
    if (!firstNew) return;
    const target = container.querySelector<HTMLElement>(
      `[data-email-id="${CSS.escape(firstNew.id)}"]`,
    );
    target?.scrollIntoView({ block: 'start', behavior: 'smooth' });
  }

  // Trailing spacer inside the scroll container. Its height is set
  // imperatively (never reactive) so the initially-expanded message can
  // reach the top of the container even when less than a viewport of
  // content follows it; without it the browser clamps the scroll at the
  // maximum offset and the message lands at the bottom of the viewport.
  let tailSpacerEl = $state<HTMLDivElement | null>(null);
  // Tears down the post-open alignment hold (observers + listeners).
  let releaseInitialHold: (() => void) | null = null;

  // How long after open the initial alignment is re-applied when layout
  // shifts (message bodies and iframes settling their height).
  const INITIAL_HOLD_MS = 3000;

  /**
   * Align the first message of the initial expansion to the top of the
   * scroll container on thread open (re #525). Waits two animation frames
   * (Svelte lays out the expanded accordions, the browser settles), then
   * sizes the tail spacer so the target can reach the container's top and
   * scrolls it there. For INITIAL_HOLD_MS the alignment is re-applied
   * whenever the content resizes, until the user scrolls, presses a key or
   * touches the pointer, so late body/iframe layout does not push the
   * message away from the top and a user's own scrolling is never fought.
   */
  async function scrollToInitialExpansion(emailId: string): Promise<void> {
    await new Promise((r) => requestAnimationFrame(() => r(null)));
    await new Promise((r) => requestAnimationFrame(() => r(null)));
    const container = scrollContainerEl;
    if (!container) return;
    const align = (): void => {
      const target = container.querySelector<HTMLElement>(
        `[data-email-id="${CSS.escape(emailId)}"]`,
      );
      if (!target) return;
      const spacer = tailSpacerEl;
      if (spacer) spacer.style.height = '0px';
      // The thread's first message has nothing above it but the subject
      // header, so the reader opens at the very top with the header visible.
      const isFirstMessage = target.parentElement?.firstElementChild === target;
      const targetTop = isFirstMessage
        ? 0
        : target.getBoundingClientRect().top -
          container.getBoundingClientRect().top +
          container.scrollTop;
      const contentBelow = container.scrollHeight - targetTop;
      if (spacer) spacer.style.height = `${Math.max(0, container.clientHeight - contentBelow)}px`;
      container.scrollTop = targetTop;
    };
    align();

    releaseInitialHold?.();
    const stop = (): void => {
      ro.disconnect();
      window.clearTimeout(timer);
      for (const ev of ['wheel', 'touchstart', 'keydown', 'pointerdown'] as const) {
        container.removeEventListener(ev, stop);
      }
      if (releaseInitialHold === stop) releaseInitialHold = null;
    };
    const ro = new ResizeObserver(() => align());
    const messages = container.querySelector('.messages');
    if (messages) ro.observe(messages);
    const timer = window.setTimeout(stop, INITIAL_HOLD_MS);
    for (const ev of ['wheel', 'touchstart', 'keydown', 'pointerdown'] as const) {
      container.addEventListener(ev, stop, { passive: true });
    }
    releaseInitialHold = stop;
  }

  $effect(() => () => releaseInitialHold?.());

  /**
   * Dismiss all pending arrivals for the current thread without inserting
   * them into the rendered list (issue #118). Wired to the banner's
   * "Verstanden" button.
   */
  function handleDismiss(): void {
    mail.dismissPendingArrivals(threadId);
  }

  /**
   * Pager-style scroll bindings: Space scrolls the thread down by ~one
   * viewport height; Shift+Space scrolls back up. Suppressed automatically
   * by the engine's focus carve-out when an input or compose surface has
   * focus (re #89).
   */
  $effect(() => {
    const pop = keyboard.pushLayer([
      {
        key: ' ',
        description: 'Weiter scrollen',
        action: () => {
          const el = scrollContainerEl;
          if (el) el.scrollBy({ top: el.clientHeight * 0.9, behavior: 'smooth' });
        },
      },
      {
        key: 'Shift+ ',
        description: 'Zurück scrollen',
        action: () => {
          const el = scrollContainerEl;
          if (el) el.scrollBy({ top: -(el.clientHeight * 0.9), behavior: 'smooth' });
        },
      },
    ]);
    return pop;
  });

  /**
   * While a new-reply banner is up, push an `n` shortcut that triggers
   * "Neue Antwort anzeigen" (issue #118 open questions). The binding lives
   * in a dedicated layer so it disappears the moment the banner is dismissed
   * or no replies are pending.
   */
  $effect(() => {
    if (pendingArrivals.length === 0) return;
    const pop = keyboard.pushLayer([
      {
        key: 'n',
        description: 'Neue Antwort anzeigen',
        action: () => {
          void handleAccept();
        },
      },
    ]);
    return pop;
  });

  let status = $derived(mail.threadStatus(threadId));
  let emails = $derived(mail.threadEmails(threadId));
  let pendingArrivals = $derived(mail.pendingArrivalsForThread(threadId));
  let subject = $derived(threadSubject(emails, t('thread.subject.none')));

  // Most recent email — what reply / reply-all / forward target by
  // default, and the seed for thread-scoped bulk operations
  // (REQ-MAIL-51..54 expansion handles the rest).
  let latest = $derived(emails[emails.length - 1]);

  // App actions for the open thread (REQ-APPS-01..05): derived from the
  // thread account's apps capability, so a refetched session re-renders
  // the more-menu section.
  let threadAccountId = $derived(
    latest ? (mail.emailAccountId.get(latest.id) ?? mail.mailAccountId) : null,
  );
  let appActions = $derived(deriveAppActions(auth.session, threadAccountId, i18n.locale));
  let menuSections = $derived([
    appActionsSection(
      appActions,
      appInvoker,
      threadAccountId ? { accountId: threadAccountId, threadId } : null,
      t('apps.menuSection'),
    ),
  ]);

  /**
   * Union of custom-mailbox labels across all messages in the thread.
   * Excludes system mailboxes (via mail.customMailboxes) and the
   * currently-viewed folder (so browsing a label does not produce a
   * redundant badge). Sorted alphabetically.
   * Rendered under the thread subject so badges are always visible
   * regardless of which messages are expanded (re #66, re #70).
   */
  let threadLabels = $derived.by<{ name: string; color: string | null | undefined }[]>(() => {
    // Collect the union of all mailboxIds across thread messages.
    const seen = new Set<string>();
    for (const email of emails) {
      for (const id of Object.keys(email.mailboxIds)) {
        seen.add(id);
      }
    }
    const activeFolder = mail.listFolder;
    const labels: { name: string; color: string | null | undefined }[] = [];
    for (const m of mail.customMailboxes) {
      if (!seen.has(m.id)) continue;
      if (m.id === activeFolder) continue;
      labels.push({ name: m.name, color: m.color });
    }
    return labels.sort((a, b) => a.name.localeCompare(b.name));
  });

  /**
   * REQ-EXTIMG-BG-31: when any message in the rendered thread still carries
   * `internalizePending = true`, show a non-modal banner above the body so
   * the user understands why placeholder icons appear in place of the
   * external images. Cleared automatically when the push event fires and
   * the suite re-fetches the affected Email object (REQ-EXTIMG-BG-33).
   */
  let anyInternalizePending = $derived(
    emails.some((e) => e.internalizePending === true),
  );

  /**
   * True when `latest` is filed to a junk-role mailbox (re #509). Shown as
   * a chip next to the subject regardless of which folder, search result,
   * or notification the thread was opened from -- the only other place
   * Junk membership was surfaced (ThreadToolbar's Not spam / Report spam
   * visibility) gives no indication when the thread view itself was
   * reached some other way. Mirrors ThreadToolbar's isInJunk: checked
   * against every junk-role mailbox, not just whichever one a single-
   * mailbox lookup would return, so a message filed to a pre-repair
   * duplicate junk mailbox is still flagged.
   */
  let isInJunk = $derived(latest ? isInAnyJunkMailbox(latest.mailboxIds, mail.mailboxes) : false);

  // Track expanded state by email id. Initial set computed once when
  // emails first arrive; subsequent toggles are user-driven.
  let expanded = $state(new Set<string>());
  let initialised = $state(false);

  // Plain (non-reactive) set that tracks which email IDs were present when
  // the initial expansion ran. Used by the new-message auto-expand effect
  // below to detect arrivals (e.g. a self-sent reply) without tracking
  // prevEmailIds as $state — which would loop through the write-from-effect
  // anti-pattern described in web/CLAUDE.md.
  let prevEmailIds = new Set<string>();

  // Plain (non-reactive) latch for the initial-scroll gate (re #525): set
  // true as soon as the initial scroll has fired for this thread open, so
  // a later reactive update within the same open (a pending arrival, a
  // dedupe-driven re-render) never re-scrolls a thread the user has
  // already scrolled, or scrolled away from by hand.
  let scrolledOnOpen = false;

  // The initial expansion waits for status 'ready': the list view's cache
  // supplies `emails` while the thread fetch is still in flight, and the
  // scroll container the alignment acts on is rendered only once it ends.
  $effect(() => {
    if (!initialised && status === 'ready' && emails.length > 0) {
      const initial = pickInitialExpanded(emails);
      if (initial.length > 0) {
        expanded = new Set(initial);
      }
      // Capture the baseline ID set so the new-message effect can diff
      // against it on the very first tick (prevents it from marking all
      // initial emails as "new" on the same render).
      prevEmailIds = new Set(emails.map((e) => e.id));
      initialised = true;
      const scrollTarget = pickInitialScrollTarget(initial, scrolledOnOpen);
      if (scrollTarget) {
        scrolledOnOpen = true;
        void scrollToInitialExpansion(scrollTarget);
      }
    }
  });

  // Auto-expand messages that arrive AFTER the initial expansion (re #34).
  // The primary use-case is the just-sent reply appearing in the thread
  // while the thread is still open. Uses untrack() around the expanded
  // write to avoid the read-write loop described in web/CLAUDE.md.
  $effect(() => {
    if (!initialised) return;
    const currentIds = new Set(emails.map((e) => e.id));
    const newIds: string[] = [];
    for (const id of currentIds) {
      if (!prevEmailIds.has(id)) newIds.push(id);
    }
    prevEmailIds = currentIds;
    if (newIds.length > 0) {
      untrack(() => {
        expanded = new Set([...expanded, ...newIds]);
      });
    }
  });

  function toggle(id: string): void {
    const next = new Set(expanded);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    expanded = next;
  }

  function expandAll(): void {
    expanded = new Set(emails.map((e) => e.id));
  }

  // Open the browser's print dialog with every message expanded. The
  // print stylesheet (defined in this component plus app.css) hides the
  // surrounding shell and renders only the thread inline, with each
  // message a page-break-avoid block.
  async function printThread(): Promise<void> {
    expandAll();
    // Defer one frame so the DOM update lands before the print dialog
    // captures the document.
    await new Promise((r) => requestAnimationFrame(() => r(null)));
    window.print();
  }
</script>

<div class="thread-reader">
  {#if status === 'idle' || status === 'loading'}
    <div class="state">{t('thread.loading')}</div>
  {:else if status === 'error'}
    <div class="state error">
      <p>{t('thread.couldNotLoad')}</p>
      {#if mail.threadError(threadId)}
        <p class="detail">{mail.threadError(threadId)}</p>
      {/if}
      <button type="button" onclick={() => mail.loadThread(threadId)}>{t('thread.retry')}</button>
    </div>
  {:else if emails.length === 0 || !latest}
    <div class="state">{t('thread.empty')}</div>
  {:else}
    <ThreadToolbar {threadId} {latest} {standalone} {menuSections} {expanded} onPrint={() => void printThread()} />
    <!-- New-reply banner lives OUTSIDE the scroll container so it is always
         visible and never displaces the user's reading position when an
         external message arrives (issue #56). The user must explicitly
         accept before the message appears in the rendered list. -->
    <ThreadNewReplyBanner
      {threadId}
      onAccept={() => void handleAccept()}
      onDismiss={handleDismiss}
    />
    <div class="scroll" bind:this={scrollContainerEl}>
      <header>
        <div class="subject-row">
          <h1>{subject}</h1>
          {#if isInJunk}
            <!-- Junk indicator (re #509): shown wherever this thread was
                 opened from, since a message filed to Junk otherwise gives
                 no sign of it outside the folder/search view it happened
                 to be reached through. -->
            <span class="junk-chip" data-testid="thread-junk-indicator">
              {t('mail.threadReader.junkIndicator')}
            </span>
          {/if}
          <!-- REQ-UNS-10..12: thread-scoped, in the reading pane only. -->
          <UnsubscribeButton {emails} />
        </div>
        {#if threadLabels.length > 0}
          <div class="thread-labels" aria-label="Labels">
            {#each threadLabels as lbl (lbl.name)}
              <span
                class="label-badge"
                style={lbl.color
                  ? `background:${lbl.color};color:${labelForeground(lbl.color)};`
                  : undefined}
              >{lbl.name}</span>
            {/each}
          </div>
        {/if}
      </header>
      {#if anyInternalizePending}
        <div class="internalize-pending-banner" role="status" aria-live="polite">
          <strong>{t('mail.threadReader.internalizePending.heading')}</strong>
          <span>{t('mail.threadReader.internalizePending.body')}</span>
        </div>
      {/if}
      <!-- REQ-MAIL-12c: per-message tagged-address banner. Anchored to
           the latest message in the thread so the suffix matches the
           message the user just opened. -->
      <TaggedAddressBanner email={latest} />
      <div class="messages">
        {#each emails as email (email.id)}
          <div data-email-id={email.id}>
            <MessageAccordion {email} expanded={expanded.has(email.id)} onToggle={toggle} {standalone} />
          </div>
        {/each}
      </div>
      <!-- Inline reply / forward composer (re #38): mounted below the
           messages so the user can see the conversation while composing.
           Rendered only when compose.inlineMode is true; the ThreadReplyBar
           hides itself while this is visible. -->
      <ThreadInlineComposer {threadId} />
      <div class="tail-spacer" bind:this={tailSpacerEl} aria-hidden="true"></div>
    </div>
    <ThreadReplyBar target={latest} />
  {/if}
</div>

<style>
  .thread-reader {
    height: 100%;
    display: flex;
    flex-direction: column;
    background: var(--background);
    overflow: hidden;
  }
  /* The middle region scrolls; toolbar + reply bar stay pinned.
     min-width:0 keeps the scroll region from being widened by a wide
     message body, so wide content scrolls inside .scroll instead of
     stretching the whole reader / app layout. */
  .scroll {
    flex: 1;
    overflow: auto;
    min-width: 0;
  }
  .tail-spacer {
    height: 0;
    flex-shrink: 0;
  }
  header {
    padding: var(--spacing-05);
    border-bottom: 1px solid var(--border-subtle-01);
    background: var(--layer-01);
  }
  .subject-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-04);
  }
  h1 {
    font-size: var(--type-heading-02-size);
    line-height: var(--type-heading-02-line);
    font-weight: var(--type-heading-02-weight);
    margin: 0;
    word-break: break-word;
  }

  /* Thread-level label badges shown under the subject (re #66, re #70).
     Always visible regardless of message accordion expansion state.
     Badge set is the union of custom-mailbox memberships across all
     thread messages, excluding system and currently-viewed-folder
     mailboxes. */
  .thread-labels {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-02);
    margin-top: var(--spacing-03);
  }
  /* Junk indicator chip (re #509): shown next to the subject whenever
     the opened message is filed to Junk, regardless of which folder it
     was reached through. */
  .junk-chip {
    display: inline-flex;
    align-items: center;
    flex-shrink: 0;
    padding: 1px var(--spacing-03);
    background: color-mix(in srgb, var(--support-error) 15%, var(--layer-01));
    color: var(--support-error);
    border-radius: var(--radius-pill);
    font-size: var(--type-body-compact-01-size);
    font-weight: 600;
  }
  .label-badge {
    display: inline-flex;
    align-items: center;
    padding: 1px var(--spacing-02);
    background: var(--layer-03);
    color: var(--text-secondary);
    border-radius: var(--radius-sm);
    font-size: var(--type-body-compact-01-size);
    font-weight: 500;
    white-space: nowrap;
  }

  /* Non-modal banner shown above the message bodies when any message in
     the thread is still waiting for the background-internalize worker
     (REQ-EXTIMG-BG-31). The banner clears automatically on the push
     event that follows the worker's rewrite (REQ-EXTIMG-BG-33). */
  .internalize-pending-banner {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-01);
    padding: var(--spacing-03) var(--spacing-05);
    margin: var(--spacing-04) var(--spacing-05) 0;
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    color: var(--text-secondary);
    font-size: var(--type-body-compact-01-size);
  }
  .internalize-pending-banner strong {
    color: var(--text-primary);
    font-weight: 600;
  }

  @media print {
    .thread-reader {
      overflow: visible !important;
      height: auto !important;
      display: block;
    }
    .scroll {
      overflow: visible !important;
    }
    header {
      background: transparent;
      border-bottom-color: #000;
    }
    :global(.message) {
      page-break-inside: avoid;
    }
  }

  .state {
    padding: var(--spacing-07) var(--spacing-05);
    text-align: center;
    color: var(--text-secondary);
  }
  .state.error {
    color: var(--support-error);
  }
  .state .detail {
    font-family: var(--font-mono);
    font-size: var(--type-code-01-size);
    color: var(--text-helper);
    margin: var(--spacing-03) 0;
  }
  .state button {
    margin-top: var(--spacing-04);
    padding: var(--spacing-03) var(--spacing-05);
    background: var(--interactive);
    color: var(--text-on-color);
    border-radius: var(--radius-pill);
    font-weight: 600;
  }
</style>
