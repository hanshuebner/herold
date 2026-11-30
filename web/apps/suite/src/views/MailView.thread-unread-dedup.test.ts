/**
 * Issue #581: the sidebar Inbox count (server `Mailbox.unreadThreads`)
 * exceeded the sum of the category-tab badges. A message the user sent to
 * a list comes back as an unread Inbox copy sharing its Message-ID with
 * the read Sent copy; `threadEmails()` merges such copies and unions
 * keywords truthy-wins, so the merge reported `$seen` and the row and
 * its tab badge read as read while the server still counted the Inbox
 * thread unread. The row's unread state is computed over the raw copies.
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/svelte';
import type { Email } from '../lib/mail/types';

const { emails, threads, mailMock, categorySettingsMock } = vi.hoisted(() => {
  const INBOX_MBX = {
    id: 'mbx-inbox',
    name: 'Inbox',
    role: 'inbox',
    parentId: null,
    sortOrder: 0,
    totalEmails: 2,
    unreadEmails: 1,
    totalThreads: 1,
    unreadThreads: 1,
  } as import('../lib/mail/types').Mailbox;

  const makeEmail = (
    id: string,
    seen: boolean,
    mailboxIds: Record<string, true>,
    messageId: string,
    receivedAt: string,
  ) =>
    ({
      id,
      threadId: 'tid-581',
      mailboxIds,
      keywords: (seen ? { $seen: true } : {}) as Record<string, true | undefined>,
      messageId: [messageId],
      from: [{ name: 'Alice', email: 'alice@example.local' }],
      to: [{ name: 'List', email: 'list@example.test' }],
      subject: 'Dedupe thread',
      preview: 'preview text',
      receivedAt,
      hasAttachment: false,
      snoozedUntil: null,
    }) as unknown as Email;

  // The original list post (read), then the user's own reply: a read Sent
  // copy plus an unread Inbox copy (the list's echo) sharing one
  // Message-ID. The collapsed-thread representative is the Inbox copy.
  const emails = new Map<string, Email>([
    ['e-orig', makeEmail('e-orig', true, { 'mbx-inbox': true }, '<d0@t>', '2026-09-28T07:00:00Z')],
    ['e-sent', makeEmail('e-sent', true, { 'mbx-sent': true }, '<d1@t>', '2026-09-28T07:05:00Z')],
    ['e-echo', makeEmail('e-echo', false, { 'mbx-inbox': true }, '<d1@t>', '2026-09-28T07:05:01Z')],
  ]);
  const threads = new Map([['tid-581', { id: 'tid-581', emailIds: ['e-orig', 'e-sent', 'e-echo'] }]]);

  const mbxMap = new Map([['mbx-inbox', INBOX_MBX]]);

  const mailMock = {
    listLoadStatus: 'ready' as const,
    listError: null,
    listFocusedIndex: -1,
    listFolder: 'inbox' as string,
    listMailboxId: 'mbx-inbox' as string | null,
    get listFolderLabel() {
      return 'Inbox';
    },
    listSelectedIds: new Set<string>(),
    listEmailIds: ['e-echo'],
    get listEmails() {
      return [emails.get('e-echo')];
    },
    mailboxes: mbxMap,
    get customMailboxes() {
      return [];
    },
    threads,
    emails,
    searchHistory: [] as string[],
    searchEmails: [] as unknown[],
    searchEmailIds: [] as string[],
    searchLoadStatus: 'idle' as const,
    searchError: null,
    searchFocusedIndex: -1,
    loadFolder: vi.fn().mockResolvedValue(undefined),
    refreshFolder: vi.fn().mockResolvedValue(undefined),
    toggleSelected: vi.fn(),
    selectAllVisible: vi.fn(),
    pruneSelectionToRendered: vi.fn(),
    toggleSelectAllVisible: vi.fn(),
    bulkArchive: vi.fn().mockResolvedValue(undefined),
    bulkDelete: vi.fn().mockResolvedValue(undefined),
    bulkDestroy: vi.fn().mockResolvedValue(undefined),
    bulkSetSeen: vi.fn().mockResolvedValue(undefined),
    archiveEmail: vi.fn().mockResolvedValue(undefined),
    deleteEmail: vi.fn().mockResolvedValue(undefined),
    destroyEmail: vi.fn().mockResolvedValue(undefined),
    setSeen: vi.fn().mockResolvedValue(undefined),
    toggleFlagged: vi.fn().mockResolvedValue(undefined),
    toggleImportant: vi.fn().mockResolvedValue(undefined),
    focusListNext: vi.fn(),
    focusListPrev: vi.fn(),
    focusSearchNext: vi.fn(),
    focusSearchPrev: vi.fn(),
    focusedListThreadId: vi.fn().mockReturnValue(null),
    focusedSearchThreadId: vi.fn().mockReturnValue(null),
    markThreadSeen: vi.fn().mockResolvedValue(undefined),
    loadDraftBody: vi.fn().mockResolvedValue(undefined),
    emptyTrash: vi.fn().mockResolvedValue(0),
    restoreFromTrash: vi.fn().mockResolvedValue(undefined),
    clearSearchHistory: vi.fn(),
    runSearch: vi.fn().mockResolvedValue(undefined),
    snoozeEmail: vi.fn().mockResolvedValue(undefined),
    unsnoozeEmail: vi.fn().mockResolvedValue(undefined),
    setCategoryKeyword: vi.fn().mockResolvedValue(undefined),
    bulkMoveToMailbox: vi.fn().mockResolvedValue(undefined),
    bulkSetLabel: vi.fn().mockResolvedValue(undefined),
    get searchQuery() {
      return '';
    },
    threadEmails: vi.fn((threadId: string) => {
      if (!threads.get(threadId)) return [];
      const sent = emails.get('e-sent')!;
      const echo = emails.get('e-echo')!;
      // Same-Message-ID merge, keywords unioned truthy-wins, as the real store does.
      const merged = {
        ...echo,
        mailboxIds: { ...sent.mailboxIds, ...echo.mailboxIds },
        keywords: { ...echo.keywords, ...sent.keywords },
      } as Email;
      return [emails.get('e-orig')!, merged];
    }),
    threadStatus: vi.fn().mockReturnValue('idle'),
    threadError: vi.fn().mockReturnValue(null),
    loadThread: vi.fn().mockResolvedValue(undefined),
    threadDedupeCount: vi.fn((threadId: string) => {
      const t = threads.get(threadId);
      return t ? t.emailIds.length : 0;
    }),
  };

  const categorySettingsMock = {
    available: false,
    derivedCategories: [] as string[],
    loadStatus: 'idle' as const,
    load: vi.fn().mockResolvedValue(undefined),
  };

  return { emails, threads, mailMock, categorySettingsMock };
});

vi.mock('../lib/mail/store.svelte', () => ({ mail: mailMock }));
vi.mock('../lib/dialog/confirm.svelte', () => ({ confirm: { ask: vi.fn() } }));

vi.mock('../lib/router/router.svelte', () => ({
  router: {
    get parts() {
      return ['mail', 'folder', 'inbox'];
    },
    matches(...prefix: string[]): boolean {
      const p = ['mail', 'folder', 'inbox'];
      return prefix.every((seg: string, i: number) => p[i] === seg);
    },
    navigate: vi.fn(),
    getParam: vi.fn().mockReturnValue(null),
    setParam: vi.fn(),
  },
}));

vi.mock('../lib/keyboard/engine.svelte', () => ({
  keyboard: { pushLayer: vi.fn().mockReturnValue(() => undefined) },
}));

vi.mock('../lib/compose/compose.svelte', () => ({
  compose: {
    openReply: vi.fn(),
    openReplyAll: vi.fn(),
    openForward: vi.fn(),
    openDraft: vi.fn(),
  },
}));

vi.mock('../lib/mail/move-picker.svelte', () => ({
  movePicker: { open: vi.fn(), openBulk: vi.fn() },
}));

vi.mock('../lib/mail/snooze-picker.svelte', () => ({
  snoozePicker: { open: vi.fn() },
}));

vi.mock('../lib/mail/category-picker.svelte', () => ({
  categoryPicker: { open: vi.fn() },
}));

// Real emailMatchesTab/categoryKeyword/categoryLabel logic; only the
// categorySettings singleton is replaced, so each test controls
// `available`/`derivedCategories` directly.
vi.mock('../lib/settings/category-settings.svelte', async () => {
  const actual = await vi.importActual<
    typeof import('../lib/settings/category-settings.svelte')
  >('../lib/settings/category-settings.svelte');
  return { ...actual, categorySettings: categorySettingsMock };
});

vi.mock('../lib/mail/label-picker.svelte', () => ({
  labelPicker: { open: vi.fn(), openBulk: vi.fn() },
}));

vi.mock('../lib/mail/dnd-thread.svelte', () => ({
  threadDnd: { current: null, begin: vi.fn(), end: vi.fn() },
  dragIdsForRow: vi.fn().mockReturnValue([]),
}));

vi.mock('../lib/i18n/i18n.svelte', () => ({
  t: (key: string, args?: Record<string, unknown>): string => {
    const map: Record<string, string> = {
      'bulk.selected': `${String(args?.count ?? 0)} selected`,
      'bulk.markRead': 'Mark read',
      'list.loading': 'Loading...',
      'list.refresh': 'Refresh',
      'list.retry': 'Retry',
      'list.emptyTrash': 'Empty Trash',
      'list.couldNotLoad': 'Could not load',
      'mail.row.threadCountAria.other': `${String(args?.count ?? 0)} messages`,
      'mail.row.selectAria': 'Select message',
      'mail.row.starAria': 'Star',
      'mail.row.unstarAria': 'Unstar',
      'mail.list.actionsAria': 'List actions',
      'mail.list.threadsAria': `${String(args?.name ?? '')} threads`,
      'mail.list.tabsAria': 'Inbox categories',
      'mail.list.tabUnreadAria': `${String(args?.count ?? 0)} unread`,
      'att.headerIcon.label': 'Has attachment',
    };
    return map[key] ?? key;
  },
  localeTag: () => 'en',
}));

vi.mock('../lib/mail/search-query', () => ({
  decodeChips: vi.fn().mockReturnValue([]),
}));

import MailView from './MailView.svelte';

describe('MailView thread unread state ignores the Message-ID merge of a read Sent copy (re #581)', () => {
  beforeEach(() => {
    categorySettingsMock.available = false;
    categorySettingsMock.derivedCategories = [];
  });

  it('renders the row unread when the Inbox copy is unread but a same-Message-ID Sent copy is read', () => {
    const { container } = render(MailView);
    const row = container.querySelector('.thread-row');
    expect(row).not.toBeNull();
    expect(row!.classList.contains('unread')).toBe(true);
  });

  it('counts the thread in the category-tab badge so it agrees with the server unreadThreads figure', () => {
    categorySettingsMock.available = true;
    categorySettingsMock.derivedCategories = ['Primary', 'Updates'];
    render(MailView);
    expect(screen.getByLabelText('1 unread')).toBeInTheDocument();
  });

  it('mark-read expands to the thread members in the folder without duplicates or the Sent copy', async () => {
    mailMock.listSelectedIds = new Set<string>(['e-echo']);
    mailMock.bulkSetSeen.mockClear();
    render(MailView);
    await fireEvent.click(screen.getByRole('button', { name: 'Mark read' }));
    expect(mailMock.bulkSetSeen).toHaveBeenCalledTimes(1);
    const idsArg = mailMock.bulkSetSeen.mock.calls[0]![0] as string[];
    expect(idsArg.length).toBe(new Set(idsArg).size);
    expect(new Set(idsArg)).toEqual(new Set(['e-echo', 'e-orig']));
  });
});
