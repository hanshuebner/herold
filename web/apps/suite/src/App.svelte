<script lang="ts">
  import { untrack } from 'svelte';
  import Shell from './lib/shell/Shell.svelte';
  import AuthGate from './lib/auth/AuthGate.svelte';
  import { router } from './lib/router/router.svelte';
  import { keyboard } from './lib/keyboard/engine.svelte';
  import { auth } from './lib/auth/auth.svelte';
  import { sync } from './lib/jmap/sync.svelte';
  import { chatWs } from './lib/chat/chat-ws.svelte';
  import { chat } from './lib/chat/store.svelte';
  import { presence as chatPresence } from './lib/chat/presence.svelte';
  import { chatOverlay } from './lib/chat/overlay-store.svelte';
  import { handleOpenChatDeepLink } from './lib/chat/deep-link';
  import { Capability } from './lib/jmap/types';
  import { compose } from './lib/compose/compose.svelte';
  import { composeStack } from './lib/compose/compose-stack.svelte';
  import { help } from './lib/help/help.svelte';
  import { settings, applyTheme } from './lib/settings/settings.svelte';
  import { t } from './lib/i18n/i18n.svelte';
  import { confirm } from './lib/dialog/confirm.svelte';
  import { getClientlog } from './lib/clientlog/clientlog.svelte';
  import { prompt } from './lib/dialog/prompt.svelte';
  import { labelDialog } from './lib/dialog/label-dialog.svelte';
  import { mail } from './lib/mail/store.svelte';
  import { threadDnd } from './lib/mail/dnd-thread.svelte';
  import { pushSubscription } from './lib/push/push-subscription.svelte';
  import {
    watchRegistration,
    activateWaiting,
    startPeriodicUpdateCheck,
    startFocusUpdateCheck,
  } from '@herold/clientlog/sw-update';
  import { handleSwNavigateMessage } from './lib/push/sw-navigate';
  // Side-effect: registers a sync.on('InternalizeStatus') handler that
  // refreshes the session descriptor whenever the background internalize-
  // worker bumps the count (REQ-EXTIMG-BG-INTERNAL-30).
  import './lib/extimg/internalize-status-sync';
  import { contacts } from './lib/contacts/store.svelte';
  import { setMailFavicon } from './lib/mail-favicon';
  import MailView from './views/MailView.svelte';
  import ChatView from './views/ChatView.svelte';
  import ContactsView from './views/ContactsView.svelte';
  import HelpView from './views/HelpView.svelte';
  import SettingsView from './views/SettingsView.svelte';
  import CalendarView from './views/CalendarView.svelte';
  import NotFoundView from './views/NotFoundView.svelte';
  import ThreadWindowView from './views/ThreadWindowView.svelte';
  import SubAccountMailView from './views/SubAccountMailView.svelte';
  import AccountSidebar from './lib/shell/AccountSidebar.svelte';
  import { subAccounts } from './lib/mail/sub-accounts.svelte';
  import { accountNotificationMute } from './lib/notifications/account-mute.svelte';
  import ArchiveMailboxView from './views/ArchiveMailboxView.svelte';
  import SidebarChats from './lib/chat/SidebarChats.svelte';
  import { archive } from './lib/archive/archive-store.svelte';
  import { externalAccounts } from './lib/external-accounts/external-accounts.svelte';

  // True when the user's session has the chat capability.
  let hasChatCap = $derived(
    auth.status === 'ready' && auth.session
      ? Capability.HeroldChat in (auth.session.capabilities ?? {})
      : false,
  );


  // Open the EventSource subscription once auth is ready. Sync handlers
  // were registered at module init by the mail store, so they're already
  // listening when the connection comes up. Also prime the mailbox list
  // so the sidebar unread badges populate regardless of which route
  // the user lands on.
  //
  // The mailbox-prime branch is wrapped in untrack() so reading
  // mail.mailboxes.size and writing this.mailboxes inside loadMailboxes()
  // do not turn the effect into a self-fueled retry loop. The effect
  // depends only on auth.status; the mailbox prime is a one-shot
  // side-effect that fires once when auth becomes ready. Mailbox state
  // changes from then on come over the EventSource sync handlers.
  $effect(() => {
    if (auth.status === 'ready') {
      settings.hydrate();
      // Per-sub-account notification mute (issue #212, REQ-MAIL-SUB-06):
      // hydrated as early as auth allows so a push that arrives before
      // the user ever opens Settings still honours a previously-set
      // mute (accountKey() needs auth.session.username to scope the
      // storage read correctly, hence waiting for 'ready').
      accountNotificationMute.hydrate();
      // Reload search history from the newly-authenticated account's
      // localStorage namespace. The mail store clears its in-memory
      // history on account change (reset callback); this call re-reads
      // the correct per-account key now that the session is established.
      mail.hydrateSearchHistory();
      // Start the EventSource for mail types; if chat is available also
      // subscribe to Conversation, Message, Membership changes.
      const hasCap = auth.session
        ? Capability.HeroldChat in (auth.session.capabilities ?? {})
        : false;
      // 'InternalizeStatus' subscribes to the new push channel that
      // signals "the extimg worker bumped the pending count"
      // (REQ-EXTIMG-BG-INTERNAL-22 / -30). It's always subscribed
      // because the capability is principal-scoped, not chat-gated.
      // 'EmailBulkJob' likewise subscribes unconditionally (issue #149):
      // it signals a whole-mailbox bulk job advanced a batch, driving the
      // mail store's progress banner regardless of whether the server
      // advertises the capability (the push type simply never fires when
      // it does not).
      const types = hasCap
        ? ['Email', 'Mailbox', 'Thread', 'Conversation', 'Message', 'Membership', 'SeenAddress', 'InternalizeStatus', 'EmailBulkJob', 'Contact', 'Calendar', 'CalendarEvent', 'ExternalAccount']
        : ['Email', 'Mailbox', 'Thread', 'SeenAddress', 'InternalizeStatus', 'EmailBulkJob', 'Contact', 'Calendar', 'CalendarEvent', 'ExternalAccount'];
      sync.start(types);

      untrack(() => {
        if (mail.mailboxes.size === 0) {
          mail.loadMailboxes().catch((err) => {
            console.error('initial mailbox load failed', err);
          });
        }
        // Prime the sidebar's Snoozed badge (re #471): the virtual
        // folder has no cached Mailbox.totalEmails to read a count from,
        // so this is its own round trip, run once at boot alongside the
        // mailbox prime above.
        if (mail.snoozedCount === null) {
          mail.refreshSnoozedCount().catch((err) => {
            console.error('initial snoozed count refresh failed', err);
          });
        }
        // Prime identities at boot too, alongside mailboxes. Identity
        // is the source of "is this address mine?" — Reply / Reply-all
        // need it to detect own-sent messages and route To at the
        // original recipients (REQ-MAIL-30..31). Without this prime
        // the user could land on a thread URL before any folder load
        // ran, click Reply on an own message, and selfEmails stays
        // empty → the fix degenerates to the legacy "reply to
        // yourself" behaviour.
        if (mail.identities.size === 0) {
          mail.loadIdentities().catch((err) => {
            console.error('initial identity load failed', err);
          });
        }
        // Prime the contacts store at boot so the recipient hover card
        // can detect existing contacts without waiting for the compose
        // window to open first (re #75).
        if (contacts.status === 'idle') {
          contacts.load().catch((err) => {
            console.error('initial contacts load failed', err);
          });
        }
        // Prime the shared-account list (mailing-list archive grants,
        // REQ-MLIST-73) so the sidebar's "Lists" section populates on
        // first boot without needing to visit /archive.
        if (archive.status === 'idle') {
          archive.loadSharedAccounts().catch((err) => {
            console.error('initial shared-account load failed', err);
          });
        }
        // Prime the sub-accounts list (issue #212, REQ-MAIL-SUB-01/02) so
        // the ProfileMenu switcher and the sidebar's "Accounts" section
        // populate on first boot without needing to open either first.
        // No-op (empty list) when the capability is absent.
        if (subAccounts.status === 'idle') {
          subAccounts.load().catch((err) => {
            console.error('initial sub-account load failed', err);
          });
        }
        if (hasCap) {
          chatWs.connect();
          // Wire global window-focus / input listeners that drive the
          // chat presence state machine (REQ-CHAT-180..184). Idempotent;
          // safe to call repeatedly across re-fires of this effect.
          chatPresence.install();
          // Load conversations so the sidebar chats section populates
          // on first boot without needing to visit /chat.
          if (chat.conversationsStatus === 'idle') {
            chat.loadConversations().catch((err) => {
              console.error('initial conversation load failed', err);
            });
          }
        }
      });
    } else if (auth.status === 'unauthenticated') {
      // Clean disconnect on logout / session expiry.
      sync.stop();
      chatWs.disconnect();
    }
  });

  // Load the external accounts whose sign-in is refused (re #602), and again
  // each time the EventSource connects.
  $effect(() => {
    if (auth.status !== 'ready') return;
    void sync.connectionState;
    if (sync.connectionState === 'reconnecting' || sync.connectionState === 'disconnected') return;
    untrack(() => void externalAccounts.load());
  });

  // Bring this device's push registration up to date (REQ-PUSH-110).
  $effect(() => {
    if (auth.status !== 'ready') return;
    untrack(() => void pushSubscription.syncRegistration());
  });

  // Tell the service worker the language its notification texts use.
  $effect(() => {
    const locale = settings.locale;
    if (!('serviceWorker' in navigator)) return;
    void navigator.serviceWorker.ready.then((reg) =>
      reg.active?.postMessage({ type: 'herold-locale', locale }),
    );
  });

  // Apply theme reactively.
  $effect(() => {
    applyTheme(settings.theme);
  });

  // Mirror the active locale onto <html lang>.
  $effect(() => {
    document.documentElement.lang = settings.locale;
  });

  // Keep the browser-tab favicon badge in sync with the count of inbox
  // threads holding an unread message (re #255 comment 3223) -- a thread
  // with 2 unread messages contributes 1, matching the one-row-per-thread
  // list rendering. setMailFavicon only touches document.head (no tracked
  // $state writes) so a plain $effect is correct here -- no untrack
  // wrapper needed.
  $effect(() => {
    void setMailFavicon(mail.inbox?.unreadThreads ?? 0);
  });

  // Reflect the inbox unread-thread count in the document title so the
  // tab's hover tooltip (and the tab label) shows it, e.g. "(5) Herold".
  $effect(() => {
    const unread = mail.inbox?.unreadThreads ?? 0;
    document.title = unread > 0 ? `(${unread}) Herold` : 'Herold';
  });

  // Wire the compose stack's auto-minimize hook.
  compose.setBeforeOpenHook(() => composeStack.beforeOpenNew());

  // ── Sidebar mailbox drop targets (REQ-UI-17) ──────────────────────────
  // Resolve a system-folder slug ('inbox', 'snoozed', …) to the mailbox
  // row id we'd move into. Custom mailboxes pass their id directly.
  function dropTargetIdForRole(role: string): string | null {
    if (role === 'all') return null; // virtual; not a valid drop target
    for (const m of mail.mailboxes.values()) {
      if (m.role === role) return m.id;
    }
    return null;
  }
  let inboxDropId = $derived(dropTargetIdForRole('inbox'));
  let trashDropId = $derived(dropTargetIdForRole('trash'));

  function onMailboxDragOver(e: DragEvent, mailboxId: string | null): void {
    if (!mailboxId) return;
    if (!threadDnd.isValidTarget(mailboxId)) return;
    e.preventDefault();
    if (e.dataTransfer) e.dataTransfer.dropEffect = 'move';
    threadDnd.setHovered(mailboxId);
  }

  function onMailboxDragLeave(mailboxId: string | null): void {
    if (mailboxId && threadDnd.current?.hoveredMailboxId === mailboxId) {
      threadDnd.setHovered(null);
    }
  }

  function onMailboxDrop(e: DragEvent, mailboxId: string | null): void {
    if (!mailboxId) return;
    if (!threadDnd.isValidTarget(mailboxId)) return;
    e.preventDefault();
    const ids = threadDnd.current?.ids ?? [];
    threadDnd.end();
    if (ids.length === 0) return;
    void mail.bulkMoveToMailbox(ids, mailboxId);
  }

  // Sidebar "More" expand/collapse state.
  let moreOpen = $state(false);
  let moreInitialised = $state(false);
  $effect(() => {
    if (!moreInitialised && mail.customMailboxes.length > 0) {
      untrack(() => {
        moreOpen = true;
        moreInitialised = true;
      });
    }
  });
  // Auto-expand the label list while a thread drag is active (re #50).
  // The custom-mailbox rows are absent from the DOM when moreOpen is false,
  // so they cannot receive drop events. This derived flag keeps them rendered
  // for the duration of any drag without mutating the manual toggle state.
  let moreOpenEffective = $derived(moreOpen || threadDnd.current !== null);

  async function promptCreateMailbox(): Promise<void> {
    const result = await labelDialog.open({
      title: t('sidebar.createFolder.title'),
      confirmLabel: t('sidebar.createFolder.confirm'),
    });
    if (!result) return;
    const id = await mail.createMailbox(result.name, null, result.color);
    if (id) router.navigate(`/mail/folder/${encodeURIComponent(id)}`);
  }
  async function promptRenameMailbox(id: string, current: string): Promise<void> {
    const mb = mail.mailboxes.get(id);
    const result = await labelDialog.open({
      title: t('sidebar.editFolder.title'),
      defaultName: current,
      defaultColor: mb?.color ?? undefined,
      confirmLabel: t('sidebar.editFolder.confirm'),
    });
    if (!result) return;
    await mail.renameMailbox(id, result.name, result.color);
  }
  async function confirmDestroyMailbox(id: string, name: string): Promise<void> {
    const ok = await confirm.ask({
      title: t('sidebar.deleteFolder.title', { name }),
      message: t('sidebar.deleteFolder.message'),
      confirmLabel: t('sidebar.deleteFolder.confirm'),
      cancelLabel: t('common.cancel'),
      kind: 'danger',
    });
    if (!ok) return;
    // Pass 'destroy' so the server sets onDestroyRemoveEmails: true. Without
    // this the server returns a mailboxHasEmail error for any non-empty label
    // (re #65). The warning dialog already tells the user that messages only
    // in this label will be removed.
    await mail.destroyMailbox(id, 'destroy');
  }

  // ── Deep-link: ?openChat=<conversationId> ────────────────────────────────
  //
  // Allows push notifications (and any external link) to land on a mail or
  // settings route while immediately opening a specific conversation as a
  // floating overlay.  The parameter is intentionally in the hash query string
  // so the server never sees it and the SPA's static hosting contract is
  // unchanged.
  $effect(() => {
    if (auth.status !== 'ready') return;
    const param = router.getParam('openChat');
    const loaded = chat.conversations.size > 0;
    const onChatRoute = router.matches('chat');

    untrack(() => {
      handleOpenChatDeepLink({
        param,
        conversationsReady: loaded,
        hasChatCap,
        onChatRoute,
        openWindow: (id) => chatOverlay.openWindow(id),
        clearParam: () => router.setParam('openChat', null),
      });
    });
  });

  // ── Web Push: non-modal notification banner (REQ-PUSH-30) ───────────────
  let showPushBanner = $state(false);

  $effect(() => {
    if (auth.status !== 'ready') return;
    if (!pushSubscription.available) return;
    if (pushSubscription.subscribed) return;
    if (pushSubscription.permissionState !== 'default') return;

    const until = parseInt(localStorage.getItem('herold:push:denied_until') ?? '0', 10);
    if (Date.now() < until) return;

    const timer = setTimeout(() => {
      untrack(() => {
        showPushBanner = true;
      });
    }, 60_000);

    return () => clearTimeout(timer);
  });

  function dismissPushBanner(): void {
    showPushBanner = false;
  }

  async function enablePushFromBanner(): Promise<void> {
    showPushBanner = false;
    await pushSubscription.subscribe();
  }

  // ── Web Push: SW update notification (REQ-PUSH-72 / REQ-MOB-75) ──────────
  //
  // The correct lifecycle is install -> WAITING -> activating.  We watch the
  // registration for a waiting worker and show the banner while the user is
  // still on the OLD version.  The Reload button posts SKIP_WAITING to the
  // waiting worker; once the new worker activates (controllerchange fires),
  // we do exactly one location.reload().  The _reloading guard in sw-update.ts
  // prevents a second reload if controllerchange fires unexpectedly again.
  //
  // Do NOT show the banner on first install: watchRegistration() and
  // shouldShowBanner() both guard on navigator.serviceWorker.controller being
  // non-null.

  let showSwUpdateBanner = $state(false);
  // Holds the registration for use in reloadAfterSwUpdate().
  let swRegistration: ServiceWorkerRegistration | null = null;

  $effect(() => {
    if (!('serviceWorker' in navigator)) return;
    // Holds the startFocusUpdateCheck() teardown once registration resolves,
    // so the effect's cleanup (returned below) can remove the
    // visibilitychange/focus/online listeners on unmount.
    let stopFocusUpdateCheck: (() => void) | null = null;
    // register() is idempotent: returns the existing registration if already
    // registered (push-subscription.svelte.ts also calls register).  Registering
    // here ensures update detection works for all users, not only those who have
    // enabled push notifications (REQ-MOB-74: SW is registered for both PWA
    // installability and push).
    void navigator.serviceWorker
      .register('/sw.js', { scope: '/' })
      .then((reg) => {
        swRegistration = reg;
        // One-shot: right after a user-accepted update reload we set a session
        // flag so the version we just activated is not re-announced as "new".
        let suppressInitialWaiting = false;
        try {
          if (sessionStorage.getItem('herold-sw-reloaded') === '1') {
            sessionStorage.removeItem('herold-sw-reloaded');
            suppressInitialWaiting = true;
          }
        } catch {
          // sessionStorage unavailable (private mode / sandbox) — ignore.
        }
        watchRegistration(
          reg,
          () => navigator.serviceWorker.controller,
          () => untrack(() => { showSwUpdateBanner = true; }),
          { suppressInitialWaiting },
        );
        // Poll for an updated sw.js every hour so the "new version available"
        // banner appears while the user is on the old version, without requiring
        // a manual reload.  A SPA with hash-based routing has no real navigations
        // after the initial page load, so the browser would otherwise not
        // byte-compare sw.js until the next reload or its 24-hour check interval
        // (REQ-MOB-75 / REQ-PUSH-72).
        startPeriodicUpdateCheck(reg, 60 * 60 * 1000);

        // Also re-check immediately when the tab comes back to the foreground
        // (visibilitychange -> visible, window focus, network back online).
        // The hourly interval above does not fire while the OS is asleep or
        // the tab is frozen/discarded, so without this a deploy that lands
        // during a closed-laptop night is missed until the next arbitrary-
        // phase tick (re #209).
        stopFocusUpdateCheck = startFocusUpdateCheck(reg, () => document.visibilityState === 'visible');
      })
      .catch(() => {
        // SW registration failed (e.g. insecure context in dev) — update
        // detection is unavailable, which is acceptable in that environment.
      });

    return () => {
      stopFocusUpdateCheck?.();
      stopFocusUpdateCheck = null;
    };
  });

  function reloadAfterSwUpdate(): void {
    // Hide the banner immediately; the reload follows once the new worker
    // takes control (controllerchange).
    showSwUpdateBanner = false;
    activateWaiting(
      swRegistration?.waiting ?? null,
      (cb) => navigator.serviceWorker.addEventListener('controllerchange', cb),
      () => {
        // Mark this as a user-accepted update reload so the reloaded page does
        // not immediately re-announce the version we just activated.
        try {
          sessionStorage.setItem('herold-sw-reloaded', '1');
        } catch {
          // sessionStorage unavailable — the worst case is a single re-prompt.
        }
        location.reload();
      },
    );
  }

  // ── Web Push: SW → SPA navigate fallback (REQ-PUSH-70..73) ─────────────────
  //
  // When clients.openWindow() returns null on macOS (focus-stealing prevention
  // blocks the new window), the SW's openApp() falls back to
  // client.postMessage({ type: 'navigate', path }).  We handle that message
  // here so the already-open tab navigates to the correct thread even when the
  // browser does not come to the foreground.
  $effect(() => {
    if (!('serviceWorker' in navigator)) return;
    const handler = (event: MessageEvent) => {
      handleSwNavigateMessage(event.data, (path) =>
        untrack(() => router.navigate(path)),
      );
    };
    navigator.serviceWorker.addEventListener('message', handler);
    return () => navigator.serviceWorker.removeEventListener('message', handler);
  });

  // Re-sync mailbox counters when the tab regains visibility so the
  // favicon badge and title stay accurate after the tab was hidden (re #36).
  $effect(() => {
    if (auth.status !== 'ready') return;
    return untrack(() => mail.installVisibilitySync());
  });

  // Suite-global bindings — always active.
  keyboard.registerGlobal({
    key: 'c',
    description: 'Compose',
    action: () => compose.openBlank(),
  });
  keyboard.registerGlobal({
    key: '?',
    description: 'Show keyboard shortcuts',
    action: () => help.toggle(),
  });
  keyboard.registerGlobal({
    key: 'g i',
    description: 'Go to Inbox',
    action: () => router.navigate('/mail'),
  });
  keyboard.registerGlobal({
    key: 'g s',
    description: 'Go to Settings',
    action: () => router.navigate('/settings'),
  });
  keyboard.registerGlobal({
    key: 'g h',
    description: 'Go to Help',
    action: () => router.navigate('/help'),
  });
  keyboard.registerGlobal({
    key: 'g c',
    description: 'Go to Contacts',
    action: () => router.navigate('/contacts'),
  });
</script>

<svelte:boundary
  onerror={(err) => {
    console.error('svelte:boundary caught a fatal render error', err);
    void getClientlog().logFatal(err);
  }}
>
<AuthGate>
{#if router.matches('thread-window')}
  <!-- Chrome-less standalone thread popup (REQ-PUSH-60). No sidebar, no
       top nav, no compose FAB. Opened by wireDesktopNotificationClick via
       window.open(..., 'popup,...') when a desktop notification is clicked. -->
  <ThreadWindowView threadId={router.parts[1] ?? ''} />
{:else}
<!-- Non-modal push-enable banner (REQ-PUSH-30): shown after 60s in-app. -->
{#if showPushBanner}
  <div class="push-banner" role="status" aria-live="polite">
    <span>{t('app.push.text')}</span>
    <button type="button" class="push-banner-enable" onclick={() => void enablePushFromBanner()}>
      {t('app.push.enable')}
    </button>
    <button type="button" class="push-banner-dismiss" aria-label="Dismiss" onclick={dismissPushBanner}>
      &#10005;
    </button>
  </div>
{/if}
<!-- SW update banner (REQ-PUSH-72 / REQ-MOB-75). -->
{#if showSwUpdateBanner}
  <div class="sw-update-banner" role="status" aria-live="polite">
    <span>{t('app.swUpdate.text')}</span>
    <button type="button" onclick={reloadAfterSwUpdate}>{t('app.swUpdate.reload')}</button>
    <button type="button" aria-label="Dismiss" onclick={() => (showSwUpdateBanner = false)}>
      &#10005;
    </button>
  </div>
{/if}
<Shell
  chatEnabled={hasChatCap}
>
  {#snippet sidebar()}
    {#if router.matches('account')}
      <!-- Scope-aware sidebar (issue #212, REQ-MAIL-SUB-04): drilled into
           a sub-account shows ONLY that account's own mailbox tree. -->
      <AccountSidebar accountId={router.parts[1] ?? ''} />
    {:else}
    <div class="sidebar-inner">
      <button type="button" class="compose" onclick={() => compose.openBlank()}>
        <span aria-hidden="true">&#x270E;</span> {t('sidebar.compose')}
      </button>

      <ul class="mailbox-list">
        <li
          class:active={router.matches('mail') && !router.parts[1]}
          class:drag-over={threadDnd.current?.hoveredMailboxId === inboxDropId}
          ondragenter={(e) => onMailboxDragOver(e, inboxDropId)}
          ondragover={(e) => onMailboxDragOver(e, inboxDropId)}
          ondragleave={() => onMailboxDragLeave(inboxDropId)}
          ondrop={(e) => onMailboxDrop(e, inboxDropId)}
        >
          <button type="button" onclick={() => router.navigate('/mail')}>
            <span>{t('sidebar.inbox')}</span>
            {#if (mail.inbox?.unreadThreads ?? 0) > 0}
              <span class="count">{mail.inbox?.unreadThreads ?? 0}</span>
            {/if}
          </button>
        </li>
        <li class:active={router.matches('mail', 'folder', 'snoozed')}>
          <button
            type="button"
            onclick={() => router.navigate('/mail/folder/snoozed')}
          >
            <span>{t('sidebar.snoozed')}</span>
            {#if (mail.snoozedCount ?? 0) > 0}
              <span class="count">{mail.snoozedCount}</span>
            {/if}
          </button>
        </li>
        <li class:active={router.matches('mail', 'folder', 'important')}>
          <button
            type="button"
            onclick={() => router.navigate('/mail/folder/important')}
          >
            <span>{t('sidebar.important')}</span>
          </button>
        </li>
        <li class:active={router.matches('mail', 'folder', 'sent')}>
          <button type="button" onclick={() => router.navigate('/mail/folder/sent')}>
            <span>{t('sidebar.sent')}</span>
          </button>
        </li>
        <li
          class:active={router.matches('mail', 'folder', 'drafts')}
        >
          <button type="button" onclick={() => router.navigate('/mail/folder/drafts')}>
            <span>{t('sidebar.drafts')}</span>
            {#if (mail.drafts?.totalThreads ?? 0) > 0}
              <span class="count">{mail.drafts?.totalThreads ?? 0}</span>
            {/if}
          </button>
        </li>
        <li
          class:active={router.matches('mail', 'folder', 'trash')}
          class:drag-over={threadDnd.current?.hoveredMailboxId === trashDropId}
          ondragenter={(e) => onMailboxDragOver(e, trashDropId)}
          ondragover={(e) => onMailboxDragOver(e, trashDropId)}
          ondragleave={() => onMailboxDragLeave(trashDropId)}
          ondrop={(e) => onMailboxDrop(e, trashDropId)}
        >
          <button type="button" onclick={() => router.navigate('/mail/folder/trash')}>
            <span>{t('sidebar.trash')}</span>
          </button>
        </li>
        <li class:active={router.matches('mail', 'folder', 'junk')}>
          <button type="button" onclick={() => router.navigate('/mail/folder/junk')}>
            <span>{t('sidebar.junk')}</span>
          </button>
        </li>
        <li class:active={router.matches('mail', 'folder', 'all')}>
          <button type="button" onclick={() => router.navigate('/mail/folder/all')}>
            <span>{t('sidebar.allMail')}</span>
          </button>
        </li>
      </ul>

      <button
        type="button"
        class="more-toggle"
        aria-expanded={moreOpenEffective}
        onclick={() => (moreOpen = !moreOpen)}
      >
        <span aria-hidden="true">{moreOpenEffective ? '▾' : '▸'}</span>
        {t('sidebar.labels')}
        <span class="count">{mail.customMailboxes.length}</span>
      </button>
      {#if moreOpenEffective}
        <ul class="mailbox-list custom">
          {#each mail.customMailboxes as m (m.id)}
            <li
              class:active={router.matches('mail', 'folder', m.id)}
              class:drag-over={threadDnd.current?.hoveredMailboxId === m.id}
              ondragenter={(e) => onMailboxDragOver(e, m.id)}
              ondragover={(e) => onMailboxDragOver(e, m.id)}
              ondragleave={() => onMailboxDragLeave(m.id)}
              ondrop={(e) => onMailboxDrop(e, m.id)}
            >
              <button
                type="button"
                class="mailbox-row"
                onclick={() => router.navigate(`/mail/folder/${encodeURIComponent(m.id)}`)}
              >
                {#if m.color}
                  <span
                    class="label-dot"
                    style="background:{m.color};"
                    aria-hidden="true"
                  ></span>
                {/if}
                <span class="name">{m.name}</span>
                {#if m.unreadThreads > 0}
                  <span class="count">{m.unreadThreads}</span>
                {/if}
              </button>
              <div class="row-actions">
                <button
                  type="button"
                  class="row-action"
                  aria-label="{t('sidebar.rename')} {m.name}"
                  title={t('sidebar.rename')}
                  onclick={(ev) => {
                    ev.stopPropagation();
                    promptRenameMailbox(m.id, m.name);
                  }}
                >
                  &#x270E;
                </button>
                <button
                  type="button"
                  class="row-action danger"
                  aria-label="{t('sidebar.delete')} {m.name}"
                  title={t('sidebar.delete')}
                  onclick={(ev) => {
                    ev.stopPropagation();
                    confirmDestroyMailbox(m.id, m.name);
                  }}
                >
                  &times;
                </button>
              </div>
            </li>
          {:else}
            <li class="empty"><span>{t('sidebar.noCustom')}</span></li>
          {/each}
          <li class="add-row">
            <button type="button" onclick={promptCreateMailbox}>+ {t('sidebar.newMailbox')}</button>
          </li>
        </ul>
      {/if}

      {#if archive.sharedAccounts.length > 0}
        <div class="sidebar-section-label">{t('sidebar.lists')}</div>
        <ul class="mailbox-list">
          {#each archive.sharedAccounts as sharedAccount (sharedAccount.accountId)}
            {#each sharedAccount.mailboxes as mb (mb.id)}
              <li class:active={router.matches('archive', sharedAccount.accountId, mb.id)}>
                <button
                  type="button"
                  onclick={() => router.navigate(`/archive/${encodeURIComponent(sharedAccount.accountId)}/${encodeURIComponent(mb.id)}`)}
                >
                  <span>{sharedAccount.name}</span>
                  {#if mb.unreadEmails > 0}
                    <span class="count">{mb.unreadEmails}</span>
                  {/if}
                </button>
              </li>
            {/each}
          {/each}
        </ul>
      {/if}

      <!-- Combined-view per-account section (issue #212, REQ-MAIL-SUB-04):
           one row per separated identity, alongside the shared system
           mailboxes above. Capability-gated via subAccounts.list, which
           is always empty when the sub-accounts capability is absent --
           so this block renders nothing on a legacy/non-sub-account
           server (REQ-MAIL-SUB-09). -->
      {#if subAccounts.list.length > 0}
        <div class="sidebar-section-label">{t('shell.profile.scopesLabel')}</div>
        <ul class="mailbox-list">
          {#each subAccounts.list as account (account.accountId)}
            <li class:active={router.matches('account', account.accountId)}>
              <button
                type="button"
                onclick={() => router.navigate(`/account/${encodeURIComponent(account.accountId)}`)}
              >
                <span>{account.name}</span>
                {#if account.unreadThreads > 0}
                  <span class="count">{account.unreadThreads}</span>
                {/if}
              </button>
            </li>
          {/each}
        </ul>
      {/if}

      {#if hasChatCap}
        <SidebarChats />
      {/if}

      <div class="sidebar-app-nav">
        <button
          type="button"
          class="sidebar-app-nav-btn"
          class:active={router.matches('contacts')}
          onclick={() => router.navigate('/contacts')}
        >
          {t('sidebar.contacts')}
        </button>
      </div>

      <div class="sidebar-bottom">
        <button
          type="button"
          class="sidebar-bottom-link"
          class:active={router.matches('help')}
          onclick={() => router.navigate('/help')}
        >
          {t('sidebar.help')}
        </button>
        <!-- Settings entry deliberately omitted: it lives in the
             ProfileMenu dropdown in the global bar (issue #117). -->
      </div>
    </div>
    {/if}
  {/snippet}

  {#if router.matches('mail')}
    <MailView />
  {:else if router.matches('chat')}
    <ChatView />
  {:else if router.matches('contacts')}
    <ContactsView />
  {:else if router.matches('calendar')}
    <CalendarView />
  {:else if router.matches('settings')}
    <SettingsView />
  {:else if router.matches('help')}
    <HelpView />
  {:else if router.matches('archive')}
    <ArchiveMailboxView accountId={router.parts[1] ?? ''} mailboxId={router.parts[2]} />
  {:else if router.matches('account')}
    <!-- Scoped sub-account view (issue #212, REQ-MAIL-SUB-02/04/05):
         /account/<id> is that account's Inbox; /account/<id>/folder/<mbid>
         is any other mailbox in its tree. -->
    <SubAccountMailView
      accountId={router.parts[1] ?? ''}
      mailboxId={router.parts[2] === 'folder' ? router.parts[3] : undefined}
    />
  {:else}
    <NotFoundView />
  {/if}
</Shell>
{/if}
</AuthGate>
</svelte:boundary>

<style>
  .sidebar-inner {
    padding: var(--spacing-04);
    display: flex;
    flex-direction: column;
    gap: var(--spacing-03);
    height: 100%;
    box-sizing: border-box;
  }
  .compose {
    display: flex;
    align-items: center;
    gap: var(--spacing-03);
    padding: var(--spacing-03) var(--spacing-04);
    background: var(--interactive);
    color: var(--text-on-color);
    border-radius: var(--radius-pill);
    font-weight: 600;
    min-height: var(--touch-min);
    transition: filter var(--duration-fast-02) var(--easing-productive-enter);
    flex-shrink: 0;
  }
  .compose:hover {
    filter: brightness(1.1);
  }

  .mailbox-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-01);
  }
  .mailbox-list li {
    display: flex;
    color: var(--text-secondary);
    border-radius: var(--radius-md);
    transition: background var(--duration-fast-02) var(--easing-productive-enter);
  }
  .mailbox-list li button {
    display: flex;
    align-items: center;
    justify-content: space-between;
    width: 100%;
    padding: var(--spacing-02) var(--spacing-04);
    border-radius: var(--radius-md);
    color: inherit;
    min-height: var(--touch-min);
    text-align: left;
    transition: background var(--duration-fast-02) var(--easing-productive-enter);
  }
  .mailbox-list li.active {
    background: var(--layer-02);
    color: var(--text-primary);
    font-weight: 600;
  }
  .mailbox-list li:hover {
    background: var(--layer-02);
    color: var(--text-primary);
  }
  /* Drag-over highlight (REQ-UI-17). Colours the row while a thread is
     being dragged over a valid drop target. */
  .mailbox-list li.drag-over {
    background: color-mix(in srgb, var(--interactive) 18%, transparent);
    color: var(--text-primary);
    outline: 2px dashed var(--interactive);
    outline-offset: -2px;
  }
  .mailbox-list .count {
    color: var(--text-helper);
    font-variant-numeric: tabular-nums;
  }

  .more-toggle {
    display: flex;
    align-items: center;
    gap: var(--spacing-02);
    padding: var(--spacing-02) var(--spacing-04);
    color: var(--text-helper);
    font-weight: 500;
    font-size: var(--type-body-compact-01-size);
    border-radius: var(--radius-md);
    text-align: left;
    transition: background var(--duration-fast-02) var(--easing-productive-enter);
    flex-shrink: 0;
  }
  .more-toggle:hover {
    background: var(--layer-02);
    color: var(--text-primary);
  }
  .more-toggle .count {
    margin-left: auto;
    color: var(--text-helper);
    font-variant-numeric: tabular-nums;
  }
  .sidebar-section-label {
    padding: var(--spacing-04) var(--spacing-04) var(--spacing-02);
    color: var(--text-helper);
    font-weight: 500;
    font-size: var(--type-body-compact-01-size);
    flex-shrink: 0;
  }
  .mailbox-list.custom li {
    position: relative;
  }
  /* Indent every row one level under the "Labels" disclosure header (the
     label rows, the empty-state row, and the "+ Neues Label" add-row) so the
     group reads as a child list rather than as siblings of the system
     mailboxes above it (re #308). */
  .mailbox-list.custom li button {
    padding-left: var(--spacing-06);
  }
  .mailbox-list.custom li.empty {
    padding: var(--spacing-02) var(--spacing-04) var(--spacing-02) var(--spacing-06);
    color: var(--text-helper);
    font-size: var(--type-body-compact-01-size);
    font-style: italic;
  }
  /* The mailbox-row button fills the full row width. The name span takes all
     remaining space (flex:1) and the count uses margin-left:auto so it aligns
     at the same right-edge position as the "Labels N" count on the more-toggle
     header above (re #76). The action buttons are absolutely positioned and
     fade in on hover, overlapping the count -- the count is intentionally hidden
     by them because the user is focused on rename/delete, not the number. */
  .mailbox-list.custom .mailbox-row {
    width: 100%;
    justify-content: flex-start;
  }
  .mailbox-list.custom .mailbox-row .name {
    flex: 1;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    min-width: 0;
  }
  .mailbox-list.custom .mailbox-row .count {
    margin-left: auto;
    flex-shrink: 0;
  }
  /* Action buttons are positioned absolutely over the right edge of the row.
     They start invisible and fade in on hover / focus-within so the count
     remains the rightmost visible element at rest. */
  .mailbox-list.custom .row-actions {
    position: absolute;
    right: 0;
    top: 0;
    bottom: 0;
    display: flex;
    align-items: center;
    gap: var(--spacing-01);
    padding-right: var(--spacing-01);
    pointer-events: none;
  }
  .mailbox-list.custom li:hover .row-actions,
  .mailbox-list.custom li:focus-within .row-actions {
    pointer-events: auto;
  }
  .mailbox-list.custom .row-action {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 28px;
    padding: var(--spacing-02);
    color: var(--text-helper);
    border-radius: var(--radius-md);
    line-height: 1;
    opacity: 0;
    transition:
      opacity var(--duration-fast-02) var(--easing-productive-enter),
      background var(--duration-fast-02) var(--easing-productive-enter);
  }
  .mailbox-list.custom li:hover .row-action,
  .mailbox-list.custom li:focus-within .row-action {
    opacity: 1;
  }
  .mailbox-list.custom .row-action:hover {
    background: var(--layer-03);
    color: var(--text-primary);
  }
  .mailbox-list.custom .row-action.danger:hover {
    background: var(--support-error);
    color: var(--text-on-color);
  }
  .mailbox-list.custom .add-row button {
    color: var(--interactive);
    font-weight: 500;
  }

  /* Color dot shown beside the label name in the sidebar when a color is set. */
  .label-dot {
    display: inline-block;
    width: 10px;
    height: 10px;
    border-radius: 50%;
    flex-shrink: 0;
    border: 1px solid rgba(0, 0, 0, 0.15);
    margin-right: var(--spacing-02);
  }

  /* Contacts (and future app-switch) nav section in the sidebar. */
  .sidebar-app-nav {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-01);
    padding-top: var(--spacing-02);
    border-top: 1px solid var(--border-subtle-01);
  }

  .sidebar-app-nav-btn {
    display: flex;
    align-items: center;
    padding: var(--spacing-02) var(--spacing-04);
    border-radius: var(--radius-md);
    color: var(--text-secondary);
    min-height: var(--touch-min);
    text-align: left;
    font-size: var(--type-body-compact-01-size);
    transition: background var(--duration-fast-02) var(--easing-productive-enter);
  }

  .sidebar-app-nav-btn:hover {
    background: var(--layer-02);
    color: var(--text-primary);
  }

  .sidebar-app-nav-btn.active {
    background: var(--layer-02);
    color: var(--text-primary);
    font-weight: 600;
  }

  /* Sidebar bottom: settings + help links pinned to the bottom rail. */
  .sidebar-bottom {
    margin-top: auto;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-01);
    padding-top: var(--spacing-03);
    border-top: 1px solid var(--border-subtle-01);
  }
  .sidebar-bottom-link {
    display: flex;
    align-items: center;
    padding: var(--spacing-02) var(--spacing-04);
    border-radius: var(--radius-md);
    color: var(--text-secondary);
    min-height: var(--touch-min);
    text-align: left;
    font-size: var(--type-body-compact-01-size);
    transition: background var(--duration-fast-02) var(--easing-productive-enter);
  }
  .sidebar-bottom-link:hover {
    background: var(--layer-02);
    color: var(--text-primary);
  }
  .sidebar-bottom-link.active {
    background: var(--layer-02);
    color: var(--text-primary);
    font-weight: 600;
  }

  /* Push enable / SW update banners: fixed bottom-center strip. */
  .push-banner,
  .sw-update-banner {
    position: fixed;
    bottom: var(--spacing-05);
    left: 50%;
    transform: translateX(-50%);
    z-index: 500;
    background: var(--layer-03);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    padding: var(--spacing-03) var(--spacing-05);
    display: flex;
    align-items: center;
    gap: var(--spacing-04);
    box-shadow: 0 4px 16px rgba(0, 0, 0, 0.24);
    color: var(--text-primary);
    font-size: var(--type-body-compact-01-size);
    max-width: 480px;
    width: calc(100vw - var(--spacing-06) * 2);
  }

  .push-banner span,
  .sw-update-banner span {
    flex: 1;
  }

  .push-banner-enable {
    padding: var(--spacing-02) var(--spacing-04);
    background: var(--interactive);
    color: var(--text-on-color);
    border-radius: var(--radius-pill);
    font-weight: 600;
    min-height: var(--touch-min);
    white-space: nowrap;
  }
  .push-banner-enable:hover {
    filter: brightness(1.1);
  }

  .push-banner-dismiss,
  .sw-update-banner button:last-child {
    width: 28px;
    height: 28px;
    border-radius: var(--radius-md);
    color: var(--text-secondary);
    display: flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
  }
  .push-banner-dismiss:hover,
  .sw-update-banner button:last-child:hover {
    background: var(--layer-02);
    color: var(--text-primary);
  }

  .sw-update-banner button:not(:last-child) {
    padding: var(--spacing-02) var(--spacing-04);
    background: var(--interactive);
    color: var(--text-on-color);
    border-radius: var(--radius-pill);
    font-weight: 600;
    min-height: var(--touch-min);
  }
  .sw-update-banner button:not(:last-child):hover {
    filter: brightness(1.1);
  }
</style>
