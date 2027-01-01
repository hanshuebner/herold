/**
 * A thread reached from another open thread opens like one opened from the
 * list (re #613): only its unread message is expanded and aligned to the
 * top of the reader. Drives MailView with the real ThreadReader and the
 * navigation the toolbar's Next / Previous unread buttons call.
 */

import { describe, it, expect, vi, afterEach } from 'vitest';
import { render } from '@testing-library/svelte';
import { flushSync } from 'svelte';
import type { Email } from '../lib/mail/types';
import MailView from './MailView.svelte';
import { openThreadReplacing, unreadNeighbours } from '../lib/mail/thread-neighbours';

const { mailMock, routerMock, accordions, route } = vi.hoisted(() => {
  const email = (id: string, threadId: string, seen: boolean) =>
    ({
      id,
      threadId,
      mailboxIds: { 'mbx-inbox': true },
      keywords: seen ? { $seen: true } : {},
      from: [{ name: 'Alice', email: 'alice@example.test' }],
      to: null,
      cc: null,
      subject: threadId,
      preview: id,
      receivedAt: '2026-05-01T10:00:00Z',
      hasAttachment: false,
      attachments: [],
      reactions: null,
      snoozedUntil: null,
      'header:List-ID:asText': null,
    }) as unknown as Email;
  // Inbox order: t1, t2, t3; each has one read and one unread message.
  const THREADS = new Map(
    ['t1', 't2', 't3'].map((t) => [t, [email(`${t}-read`, t, true), email(`${t}-unread`, t, false)]]),
  );
  const emails = new Map([...THREADS.values()].flat().map((e) => [e.id, e]));

  const route = { set: (_path: string): void => {}, get: (): string => '/mail/thread/t2' };
  const routerMock = {
    get parts(): string[] {
      return route.get().split('/').filter(Boolean);
    },
    lastListPath: '/mail',
    matches(...prefix: string[]): boolean {
      return prefix.every((seg, i) => routerMock.parts[i] === seg);
    },
    navigate: (path: string) => route.set(path),
    replace: (path: string) => route.set(path),
    getParam: () => null,
    setParam: vi.fn(),
  };

  const noop = vi.fn().mockResolvedValue(undefined);
  const base: Record<string, unknown> = {
    emails,
    threads: new Map([...THREADS].map(([t, es]) => [t, { id: t, emailIds: es.map((e) => e.id) }])),
    threadEmails: (t: string) => THREADS.get(t) ?? [],
    threadStatus: () => 'ready',
    threadError: () => null,
    threadDedupeCount: () => 2,
    pendingArrivalsForThread: () => [],
    openThreadId: null,
    mailboxes: new Map(),
    identities: new Map(),
    customMailboxes: [],
    listFolder: 'inbox',
    listMailboxId: 'mbx-inbox',
    listLoadStatus: 'ready',
    listError: null,
    listEmailIds: [...emails.keys()],
    listEmails: [],
    listSelectedIds: new Set<string>(),
    listFocusedIndex: -1,
    searchEmailIds: [],
    searchEmails: [],
    searchHistory: [],
    searchLoadStatus: 'idle',
    inbox: { id: 'mbx-inbox', role: 'inbox', name: 'Inbox' },
    trash: null,
    sent: null,
    drafts: null,
  };
  // Every other store method resolves to nothing.
  const mailMock = new Proxy(base, {
    get: (target, key: string) => (key in target ? target[key] : noop),
  });

  // Latest props handed to each message's accordion, by email id.
  const accordions = new Map<string, { expanded: boolean }>();

  return { mailMock, routerMock, accordions, route };
});

vi.mock('../lib/mail/store.svelte', () => ({ mail: mailMock, isInAnyJunkMailbox: () => false }));
vi.mock('../lib/router/router.svelte', () => ({ router: routerMock }));
vi.mock('../lib/keyboard/engine.svelte', () => ({
  keyboard: { pushLayer: vi.fn(() => () => undefined) },
}));
vi.mock('../lib/i18n/i18n.svelte', () => ({
  i18n: { locale: 'en' },
  t: (key: string) => key,
  localeTag: () => 'en',
}));
vi.mock('../lib/settings/category-settings.svelte', () => ({
  categorySettings: {
    available: false,
    derivedCategories: [],
    loadStatus: 'idle',
    load: vi.fn().mockResolvedValue(undefined),
  },
  emailMatchesTab: () => true,
  categoryKeyword: () => null,
}));
vi.mock('../lib/mail/ThreadToolbar.svelte', () => ({ default: () => null }));
vi.mock('../lib/mail/ThreadReplyBar.svelte', () => ({ default: () => null }));
vi.mock('../lib/mail/MessageAccordion.svelte', () => ({
  default: (_anchor: unknown, props: { email: Email; expanded: boolean }) => {
    accordions.set(props.email.id, props);
  },
}));

const expandedIn = (thread: string): string[] =>
  [`${thread}-read`, `${thread}-unread`].filter((id) => accordions.get(id)?.expanded);

/** Id of the message the reader last scrolled to the top. */
let aligned: string | null = null;

async function expectOpenedFresh(thread: string): Promise<void> {
  await vi.waitFor(() => {
    expect(expandedIn(thread)).toEqual([`${thread}-unread`]);
    expect(aligned).toBe(`${thread}-unread`);
  });
}

describe('MailView: going from one thread to another (re #613)', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('expands and aligns the unread message after Next, Previous and a route change', async () => {
    let path = $state('/mail/thread/t2');
    route.get = () => path;
    route.set = (p) => {
      path = p;
    };
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe(): void {}
        disconnect(): void {}
      },
    );
    // No layout in the test DOM: every unread message sits 600 px down, and
    // the reader's alignment is observed through the element it measures.
    vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (
      this: Element,
    ) {
      const id = this.getAttribute('data-email-id');
      if (id) aligned = id;
      return { top: id ? 600 : 0 } as DOMRect;
    });

    render(MailView);
    await expectOpenedFresh('t2');

    const go = (side: 'next' | 'prev') => {
      aligned = null;
      openThreadReplacing(unreadNeighbours(path.split('/').pop()!)[side]!);
      flushSync();
    };

    go('next');
    await expectOpenedFresh('t3');
    go('prev');
    await expectOpenedFresh('t2');
    go('prev');
    await expectOpenedFresh('t1');

    // A history entry (Back / Forward) changes only the route.
    aligned = null;
    route.set('/mail/thread/t3');
    flushSync();
    await expectOpenedFresh('t3');
  });
});
