/**
 * ThreadReader initial scroll while the thread fetch is in flight
 * (re #525, re #612).
 *
 * The list view's cache already holds the thread's emails when a thread is
 * opened, so `threadEmails` is non-empty before `threadStatus` reaches
 * 'ready' and the scroll container exists.
 */

import { describe, it, expect, vi, afterEach } from 'vitest';
import { render } from '@testing-library/svelte';
import ThreadReader from './ThreadReader.svelte';

const { mailMock, load } = vi.hoisted(() => {
  const email = (id: string, seen: boolean) => ({
    id,
    threadId: 'tid-load',
    mailboxIds: { 'mbx-inbox': true } as Record<string, true>,
    keywords: (seen ? { $seen: true } : {}) as Record<string, true | undefined>,
    from: [{ name: 'Alice', email: 'alice@example.test' }],
    to: null,
    cc: null,
    subject: 'Load test',
    preview: id,
    receivedAt: '2026-05-01T10:00:00Z',
    hasAttachment: false,
    attachments: [],
    reactions: null,
    snoozedUntil: null,
    'header:List-ID:asText': null,
  });
  const EMAILS = [email('e-read', true), email('e-unread', false)];
  const load = { status: (): string => 'loading' };
  const mailMock = {
    mailboxes: new Map<string, import('./types').Mailbox>(),
    emails: new Map(EMAILS.map((e) => [e.id, e])),
    threads: new Map([['tid-load', { id: 'tid-load', emailIds: ['e-read', 'e-unread'] }]]),
    identities: new Map(),
    listFolder: 'inbox',
    customMailboxes: [] as import('./types').Mailbox[],
    threadStatus: () => load.status(),
    threadError: () => null,
    threadEmails: () => EMAILS,
    loadThread: vi.fn().mockResolvedValue(undefined),
    openThreadId: null as string | null,
    setOpenThread: vi.fn(),
    pendingArrivalsForThread: () => [],
    dismissPendingArrivals: vi.fn(),
  };
  return { mailMock, load };
});

vi.mock('./store.svelte', () => ({ mail: mailMock, isInAnyJunkMailbox: () => false }));
vi.mock('../i18n/i18n.svelte', () => ({
  i18n: { locale: 'en' },
  t: (key: string) => key,
  localeTag: () => 'en',
}));
vi.mock('../router/router.svelte', () => ({ router: { navigate: vi.fn() } }));
vi.mock('../keyboard/engine.svelte', () => ({
  keyboard: { pushLayer: vi.fn(() => () => undefined) },
}));
vi.mock('./ThreadToolbar.svelte', () => ({ default: () => null }));
vi.mock('./ThreadReplyBar.svelte', () => ({ default: () => null }));
vi.mock('./MessageAccordion.svelte', () => ({ default: () => null }));

/** Let several animation frames pass. */
async function frames(n: number): Promise<void> {
  for (let i = 0; i < n; i++) {
    await new Promise((r) => requestAnimationFrame(() => r(null)));
  }
}

describe('ThreadReader: initial scroll of a thread still loading (re #612)', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('aligns the first unread message once the thread is ready', async () => {
    let status = $state('loading');
    load.status = () => status;
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe(): void {}
        disconnect(): void {}
      },
    );
    // jsdom has no layout: place the unread message 600 px down.
    vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (
      this: Element,
    ) {
      return { top: this.getAttribute('data-email-id') === 'e-unread' ? 600 : 0 } as DOMRect;
    });
    const scrolled = vi.spyOn(Element.prototype, 'scrollTop', 'set');

    render(ThreadReader, { props: { threadId: 'tid-load' } });
    await frames(5);
    expect(document.querySelector('.scroll')).toBeNull();

    status = 'ready';
    await vi.waitFor(() => expect(scrolled).toHaveBeenLastCalledWith(600));
  });
});
