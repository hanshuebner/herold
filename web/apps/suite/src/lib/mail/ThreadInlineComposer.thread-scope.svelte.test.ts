/**
 * An inline reply belongs to one thread (re #618): the composer renders, and
 * its shortcuts are active, only under that thread; the draft is back on
 * return. Drives ThreadInlineComposer with the real compose store.
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, fireEvent } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';
import type { Email, Identity } from './types';
import ThreadInlineComposer from './ThreadInlineComposer.svelte';
import { compose } from '../compose/compose.svelte';
import { composeStack } from '../compose/compose-stack.svelte';

const { mailMock, layers, editors } = vi.hoisted(() => {
  const email = (id: string, threadId: string) =>
    ({
      id,
      threadId,
      mailboxIds: { inbox: true },
      keywords: {},
      from: [{ name: 'Carol', email: `carol-${threadId}@example.test` }],
      to: [{ name: null, email: 'me@example.local' }],
      cc: null,
      subject: threadId,
      preview: '',
      receivedAt: '2026-05-01T10:00:00Z',
      hasAttachment: false,
      attachments: [],
    }) as unknown;
  const byThread: Record<string, unknown[]> = {
    'thread-a': [email('a1', 'thread-a')],
    'thread-b': [email('b1', 'thread-b')],
  };
  const identity = { id: '1', name: 'Me', email: 'me@example.local', textSignature: '', htmlSignature: '' };
  const mailMock = {
    mailAccountId: 'acct1',
    primaryIdentity: identity,
    identities: new Map([['1', identity]]),
    mailboxes: new Map(),
    inbox: { id: 'inbox' },
    drafts: { id: 'drafts' },
    threadEmails: (t: string) => byThread[t] ?? [],
    bulkArchive: vi.fn(),
    loadMailboxes: vi.fn(),
    loadIdentities: vi.fn(),
  };
  /** Active keyboard layers pushed by the composer. */
  const layers = new Set<Array<{ key: string; action: () => void }>>();
  /** initialHtml of every editor mounted. */
  const editors: Array<{ initialHtml: string }> = [];
  return { mailMock, layers, editors };
});

vi.mock('./store.svelte', () => ({ mail: mailMock }));
vi.mock('./sub-accounts.svelte', () => ({ subAccounts: { find: () => null } }));
vi.mock('../auth/auth.svelte', () => ({
  auth: { session: null, principalId: null },
  registerAccountResetCallback: () => {},
}));
vi.mock('../settings/settings.svelte', () => ({ settings: { undoWindowSec: 0 } }));
vi.mock('../jmap/client', () => ({
  jmap: { maxUploadSize: null, uploadBlob: vi.fn(), downloadUrl: () => null, hasCapability: () => false },
  strict: vi.fn(),
}));
vi.mock('../auth/capabilities', () => ({
  hasExternalSubmission: () => false,
  hasDirectoryAutocomplete: () => false,
  hasFileShares: () => false,
}));
vi.mock('../keyboard/engine.svelte', () => ({
  keyboard: {
    pushLayer: (layer: Array<{ key: string; action: () => void }>) => {
      layers.add(layer);
      return () => layers.delete(layer);
    },
  },
}));
vi.mock('../i18n/i18n.svelte', () => ({
  i18n: { locale: 'en' },
  t: (key: string) => key,
  localeTag: () => 'en',
}));
vi.mock('../compose/RichEditor.svelte', () => ({
  default: (_anchor: unknown, props: { initialHtml: string }) => {
    editors.push(props);
  },
}));

const parent = (thread: string): Email => mailMock.threadEmails(thread)[0] as Email;

async function replyInline(thread: string): Promise<void> {
  compose.inlineMode = true;
  await compose.openReply(parent(thread));
}

const composerIn = (c: HTMLElement) => c.querySelector('[data-testid="inline-composer"]');
const shortcut = (key: string) =>
  [...layers].flat().find((binding) => binding.key === key);

describe('ThreadInlineComposer and the thread of its draft (re #618)', () => {
  beforeEach(() => {
    compose.setBeforeOpenHook(null);
    compose.close();
    composeStack.minimized = [];
    layers.clear();
    editors.length = 0;
    mailMock.bulkArchive.mockClear();
    vi.spyOn(compose, 'send').mockImplementation(async () => compose.close());
  });

  it('does not render or take shortcuts under another thread, so nothing there is archived', async () => {
    await replyInline('thread-a');
    const { container } = render(ThreadInlineComposer, { props: { threadId: 'thread-b' } });
    flushSync();

    shortcut('Mod+Enter')?.action();
    await tick();
    await tick();
    expect(mailMock.bulkArchive).not.toHaveBeenCalled();
    expect(composerIn(container)).toBeNull();
    expect(shortcut('Mod+Enter')).toBeUndefined();
    expect(shortcut('Escape')).toBeUndefined();
  });

  it('brings the typed text back under its thread and archives that thread', async () => {
    await replyInline('thread-a');
    compose.body = '<p>typed in A</p>';

    const other = render(ThreadInlineComposer, { props: { threadId: 'thread-b' } });
    flushSync();
    other.unmount();

    const { container } = render(ThreadInlineComposer, { props: { threadId: 'thread-a' } });
    flushSync();
    expect(composerIn(container)).not.toBeNull();
    expect(editors.at(-1)?.initialHtml).toBe('<p>typed in A</p>');

    await fireEvent.click(container.querySelector('[data-testid="inline-send-archive"]')!);
    await tick();
    expect(mailMock.bulkArchive).toHaveBeenCalledWith(['a1'], { silent: true });
  });

  it('leaves the shortcuts and the panel to the floating window after pop-out', async () => {
    await replyInline('thread-a');
    const { container } = render(ThreadInlineComposer, { props: { threadId: 'thread-a' } });
    flushSync();
    expect(shortcut('Mod+Enter')).toBeDefined();

    await fireEvent.click(container.querySelector('[aria-label="compose.popOut"]')!);
    flushSync();
    expect(compose.isOpen).toBe(true);
    expect(compose.inlineMode).toBe(false);
    expect(composerIn(container)).toBeNull();
    expect(shortcut('Mod+Enter')).toBeUndefined();
  });

  it('keeps recipient text that is not a chip yet, in every field', async () => {
    await replyInline('thread-a');
    compose.ccBccVisible = true;
    const first = render(ThreadInlineComposer, { props: { threadId: 'thread-a' } });
    flushSync();
    const inputs = (c: HTMLElement) =>
      [...c.querySelectorAll<HTMLInputElement>('.recipient-row input')];
    expect(inputs(first.container)).toHaveLength(3);
    for (const [i, input] of inputs(first.container).entries()) {
      await fireEvent.input(input, { target: { value: `half-${i}` } });
    }
    first.unmount();

    const { container } = render(ThreadInlineComposer, { props: { threadId: 'thread-a' } });
    flushSync();
    expect(inputs(container).map((i) => i.value)).toEqual(['half-0', 'half-1', 'half-2']);
    // The unrecognised text is flagged again, so it cannot be dropped by Send.
    expect(container.querySelector<HTMLButtonElement>('[data-testid="inline-send"]')!.disabled).toBe(true);
  });

  it('carries unfinished recipient text into the tray and back', async () => {
    compose.setBeforeOpenHook(() => composeStack.beforeOpenNew());
    await replyInline('thread-a');
    compose.recipientInput.to = 'half';

    await replyInline('thread-b');
    expect(compose.recipientInput.to).toBe('');

    composeStack.restore(composeStack.minimized[0]!.key);
    expect(compose.recipientInput.to).toBe('half');
  });

  it('stows the first draft in the tray when a second thread is replied to', async () => {
    compose.setBeforeOpenHook(() => composeStack.beforeOpenNew());
    await replyInline('thread-a');
    compose.body = '<p>typed in A</p>';

    await replyInline('thread-b');

    expect(composeStack.minimized.map((s) => s.body)).toEqual(['<p>typed in A</p>']);
    expect(compose.to).toContain('carol-thread-b@example.test');
  });

  it('keeps a draft restored from the tray through a further reply', async () => {
    compose.setBeforeOpenHook(() => composeStack.beforeOpenNew());
    await replyInline('thread-a');
    compose.body = '<p>typed in A</p>';
    compose.selectedIdentity = { id: '2', name: 'Alias', email: 'alias@example.local' } as unknown as Identity;
    await replyInline('thread-b');

    composeStack.restore(composeStack.minimized[0]!.key);
    expect(compose.body).toBe('<p>typed in A</p>');
    expect(compose.selectedIdentity?.id).toBe('2');
    expect(compose.hasContent).toBe(true);

    await replyInline('thread-b');
    expect(composeStack.minimized.map((s) => s.body)).toContain('<p>typed in A</p>');
  });

  it('opens inline under the second thread when the first reply is untouched', async () => {
    compose.setBeforeOpenHook(() => composeStack.beforeOpenNew());
    await replyInline('thread-a');

    await replyInline('thread-b');

    expect(compose.inlineThreadId).toBe('thread-b');
    expect(composeStack.minimized).toEqual([]);
  });

  it('opens a new compose floating over an untouched inline reply', async () => {
    compose.setBeforeOpenHook(() => composeStack.beforeOpenNew());
    await replyInline('thread-a');

    compose.openBlank();

    expect(compose.isOpen).toBe(true);
    expect(compose.inlineMode).toBe(false);
  });

  it('shows the kept draft in the floating window when the tray is full', async () => {
    compose.setBeforeOpenHook(() => composeStack.beforeOpenNew());
    for (let i = 0; i < 3; i++) {
      compose.openBlank();
      compose.subject = `draft ${i}`;
    }
    compose.close();
    await replyInline('thread-a');
    compose.body = '<p>typed in A</p>';

    compose.inlineMode = true;
    await compose.openReplyToList(parent('thread-b'), 'list@example.test');

    expect(compose.body).toBe('<p>typed in A</p>');
    expect(compose.to).toContain('carol-thread-a@example.test');
    expect(compose.to).not.toContain('list@example.test');
    expect(compose.inlineMode).toBe(false);
  });
});
