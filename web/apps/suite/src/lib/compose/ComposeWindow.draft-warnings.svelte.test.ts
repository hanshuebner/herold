/**
 * A recipient warning belongs to its draft (re #618): switching drafts
 * through the minimized tray or a new compose neither carries it over nor
 * loses the one of a draft that holds an unfinished address.
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render } from '@testing-library/svelte';
import { flushSync } from 'svelte';
import ComposeWindow from './ComposeWindow.svelte';
import { compose } from './compose.svelte';
import { composeStack } from './compose-stack.svelte';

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

vi.mock('../mail/store.svelte', () => ({ mail: mailMock }));
vi.mock('../mail/sub-accounts.svelte', () => ({ subAccounts: { find: () => null } }));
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
vi.mock('./RichEditor.svelte', () => ({
  default: (_anchor: unknown, props: { initialHtml: string }) => {
    editors.push(props);
  },
}));

const FIELDS = ['to', 'cc', 'bcc'] as const;

/** A draft with a subject, and `text` left unfinished in one recipient field. */
function draft(subject: string, field?: (typeof FIELDS)[number], text = ''): void {
  compose.openBlank();
  compose.subject = subject;
  compose.toRecipients = [{ email: 'carol@example.test' }];
  compose.to = 'carol@example.test';
  compose.ccBccVisible = true;
  if (field) compose.recipientInput[field] = text;
}

const restore = (subject: string): void => {
  composeStack.restore(composeStack.minimized.find((s) => s.subject === subject)!.key);
  flushSync();
};

const minimize = (): void => {
  composeStack.minimizeCurrent();
  flushSync();
};

const warnings = (): string[] =>
  [...document.querySelectorAll('.field-warning[role="alert"]')].map((e) => e.textContent!.trim());

const sendDisabled = (): boolean =>
  [...document.querySelectorAll<HTMLButtonElement>('button')].find(
    (b) => b.textContent!.trim() === 'compose.send',
  )!.disabled;

describe('ComposeWindow recipient warnings per draft (re #618)', () => {
  beforeEach(() => {
    compose.setBeforeOpenHook(() => composeStack.beforeOpenNew());
    compose.close();
    composeStack.minimized = [];
  });

  describe.each(FIELDS)('unfinished text in %s', (field) => {
    it('stays with its draft across the tray', () => {
      render(ComposeWindow);
      draft('oscar', field, 'half');
      flushSync();
      minimize();
      draft('papa');
      flushSync();
      minimize();

      restore('oscar');
      expect(warnings()).toHaveLength(1);
      expect(sendDisabled()).toBe(true);
      minimize();
      restore('papa');
      expect(warnings()).toEqual([]);
      expect(sendDisabled()).toBe(false);
      minimize();
      restore('oscar');
      expect(warnings()).toHaveLength(1);
      expect(sendDisabled()).toBe(true);
    });

    it('does not follow into a new compose', () => {
      render(ComposeWindow);
      draft('oscar', field, 'half');
      flushSync();
      minimize();
      restore('oscar');
      minimize();

      draft('new');
      flushSync();
      expect(warnings()).toEqual([]);
      expect(sendDisabled()).toBe(false);
    });

    it('does not follow a draft swapped while the window is open', () => {
      render(ComposeWindow);
      draft('papa');
      flushSync();
      minimize();
      draft('oscar', field, 'half');
      flushSync();
      minimize();
      restore('oscar');

      restore('papa');
      expect(warnings()).toEqual([]);
      expect(sendDisabled()).toBe(false);
    });
  });
});
