/**
 * Adjacent-unread navigation for the thread view (re #573).
 *
 * The thread toolbar offers Previous / Next buttons that jump to the
 * nearest unread thread before / after the open one in the list the user
 * opened it from (inbox or category tab, label / folder, search results),
 * in that list's current order and filter. The origin list is the
 * `router.lastListPath` route plus the list slice the store still holds
 * for it; when that slice is not available (deep link, reload) there is no
 * origin list and no neighbours.
 */

import { router } from '../router/router.svelte';
import { mail } from './store.svelte';
import { categorySettings, emailMatchesTab } from '../settings/category-settings.svelte';
import type { Email } from './types';

export interface UnreadNeighbours {
  prev: string | null;
  next: string | null;
}

export const NO_NEIGHBOURS: UnreadNeighbours = { prev: null, next: null };

/**
 * Pure selection: the nearest unread thread id before and after
 * `currentThreadId` in `threadIds` (list order). The current thread is
 * never its own neighbour; when it is not in the list both sides are null.
 * A side with no unread thread is null.
 */
export function pickAdjacentUnread(
  threadIds: readonly string[],
  currentThreadId: string,
  isUnread: (threadId: string) => boolean,
): UnreadNeighbours {
  const idx = threadIds.indexOf(currentThreadId);
  if (idx < 0) return NO_NEIGHBOURS;
  let prev: string | null = null;
  for (let i = idx - 1; i >= 0; i--) {
    const id = threadIds[i]!;
    if (id !== currentThreadId && isUnread(id)) {
      prev = id;
      break;
    }
  }
  let next: string | null = null;
  for (let i = idx + 1; i < threadIds.length; i++) {
    const id = threadIds[i]!;
    if (id !== currentThreadId && isUnread(id)) {
      next = id;
      break;
    }
  }
  return { prev, next };
}

interface OriginRow {
  threadId: string;
  /** The list's representative email for the thread. */
  rep: Email;
}

interface Origin {
  rows: OriginRow[];
  /** Mailbox that scopes a row's unread state; null counts every member. */
  mailboxId: string | null;
}

/** One row per thread, first occurrence wins, restricted to `keep`. */
function toRows(emailIds: readonly string[], keep: (e: Email) => boolean): OriginRow[] {
  const seen = new Set<string>();
  const rows: OriginRow[] = [];
  for (const id of emailIds) {
    const e = mail.emails?.get(id);
    if (!e || !keep(e) || seen.has(e.threadId)) continue;
    seen.add(e.threadId);
    rows.push({ threadId: e.threadId, rep: e });
  }
  return rows;
}

function queryParam(path: string, key: string): string | null {
  const q = path.indexOf('?');
  if (q < 0) return null;
  for (const pair of path.slice(q + 1).split('&')) {
    const eq = pair.indexOf('=');
    if (eq < 0) continue;
    if (decodeURIComponent(pair.slice(0, eq)) === key) {
      return decodeURIComponent(pair.slice(eq + 1));
    }
  }
  return null;
}

/** The list the open thread came from, or null when it is not available. */
function resolveOrigin(): Origin | null {
  const path = router.lastListPath;
  if (!path) return null;
  const parts = (path.split('?')[0] ?? '').split('/').filter(Boolean);
  if (parts[0] !== 'mail') return null;

  if (parts[1] === 'search') {
    if (!mail.searchQuery || mail.searchLoadStatus !== 'ready') return null;
    return { rows: toRows(mail.searchEmailIds, () => true), mailboxId: null };
  }

  let folder: string;
  if (parts.length === 1) folder = 'inbox';
  else if (parts[1] === 'folder' && parts[2]) folder = decodeURIComponent(parts[2]);
  else return null;

  if (mail.listFolder !== folder || mail.listLoadStatus !== 'ready') return null;

  const showTabs =
    folder === 'inbox' &&
    categorySettings.available &&
    categorySettings.derivedCategories.length > 0;
  if (!showTabs) {
    return { rows: toRows(mail.listEmailIds, () => true), mailboxId: mail.listMailboxId };
  }
  const param = queryParam(path, 'tab');
  const tab = param
    ? (categorySettings.derivedCategories.find((n) => n.toLowerCase() === param.toLowerCase()) ??
      null)
    : null;
  return {
    rows: toRows(mail.listEmailIds, (e) =>
      emailMatchesTab(e.keywords, tab, categorySettings.derivedCategories),
    ),
    mailboxId: mail.listMailboxId,
  };
}

/**
 * Nearest unread threads around `currentThreadId` in the originating list.
 * A thread is unread when any of its members (scoped to the list's mailbox
 * for folder lists) lacks `$seen`, the same rule the list row uses.
 */
export function unreadNeighbours(currentThreadId: string): UnreadNeighbours {
  const origin = resolveOrigin();
  if (!origin) return NO_NEIGHBOURS;
  const repByThread = new Map(origin.rows.map((r) => [r.threadId, r.rep]));
  return pickAdjacentUnread(
    origin.rows.map((r) => r.threadId),
    currentThreadId,
    (tid) => {
      const members = mail.threadEmails(tid);
      const pool = members.length > 0 ? members : [repByThread.get(tid)!];
      const scoped = origin.mailboxId
        ? pool.filter((m) => Boolean(m.mailboxIds[origin.mailboxId!]))
        : pool;
      return scoped.some((m) => !m.keywords.$seen);
    },
  );
}

/** Open `threadId` in place of the current thread route. */
export function openThreadReplacing(threadId: string): void {
  router.replace('/mail/thread/' + encodeURIComponent(threadId));
}
