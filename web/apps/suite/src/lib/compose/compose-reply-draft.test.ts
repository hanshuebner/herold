/**
 * `openReply` with an app's draft (REQ-APPS-18): the text goes above the
 * quote as escaped plain text, Cc addresses are added once, and the draft
 * counts as user content.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest';
import type { Email } from '../mail/types';

vi.mock('../jmap/client', () => ({
  jmap: {
    maxUploadSize: null,
    uploadBlob: vi.fn(),
    downloadUrl: vi.fn().mockReturnValue(null),
  },
  strict: vi.fn(),
}));

vi.mock('../mail/sub-accounts.svelte', () => ({
  subAccounts: {
    find: vi.fn().mockReturnValue(null),
  },
}));

vi.mock('../mail/store.svelte', () => ({
  mail: {
    mailAccountId: 'acct1',
    primaryIdentity: null,
    drafts: null,
    identities: new Map(),
    mailboxes: new Map(),
    loadMailboxes: vi.fn(),
    loadIdentities: vi.fn(),
  },
}));

vi.mock('../settings/settings.svelte', () => ({
  settings: { undoWindowSec: 0 },
}));

vi.mock('../toast/toast.svelte', () => ({
  toast: { show: vi.fn() },
}));

vi.mock('../i18n/i18n.svelte', () => ({
  localeTag: () => 'en',
}));

function makeParent(): Email {
  return {
    id: 'parent-1',
    threadId: 't1',
    mailboxIds: {},
    keywords: {},
    from: [{ name: 'Antonio Hoppe', email: 'antonio@doinstruct.example' }],
    to: [{ name: null, email: 'me@example.local' }],
    subject: 'Quarterly numbers',
    preview: '',
    receivedAt: '2026-07-16T00:00:00Z',
    hasAttachment: false,
    attachments: [],
  } as unknown as Email;
}

describe('compose.openReply with a draft', () => {
  beforeEach(async () => {
    const { compose } = await import('./compose.svelte');
    compose.close();
  });

  it('puts the escaped text above the quote and adds the Cc', async () => {
    const { compose } = await import('./compose.svelte');
    await compose.openReply(makeParent(), { text: 'Hi <b>,\n\nthanks\nHans', cc: ['info@club.example'] });
    expect(compose.body.startsWith('<p>Hi &lt;b&gt;,</p><p>thanks<br>Hans</p>')).toBe(true);
    expect(compose.body.indexOf('thanks')).toBeLessThan(compose.body.indexOf('<blockquote>'));
    expect(compose.cc).toBe('info@club.example');
    expect(compose.ccBccVisible).toBe(true);
    expect(compose.replyContext.parentId).toBe('parent-1');
    expect(compose.hasContent).toBe(true);
  });

  it('skips Cc addresses already addressed and repeated ones', async () => {
    const { compose } = await import('./compose.svelte');
    await compose.openReply(makeParent(), {
      text: 'Hi',
      cc: ['Antonio@doinstruct.example', 'info@club.example', 'INFO@club.example'],
    });
    expect(compose.cc).toBe('info@club.example');
  });

  it('leaves a plain reply without content of its own', async () => {
    const { compose } = await import('./compose.svelte');
    await compose.openReply(makeParent());
    expect(compose.hasContent).toBe(false);
    expect(compose.cc).toBe('');
  });

  it('keeps the thread shortcuts off while identities load (re #638)', async () => {
    const { compose } = await import('./compose.svelte');
    const { keyboard } = await import('../keyboard/engine.svelte');
    const { mail } = await import('../mail/store.svelte');
    keyboard.init();
    const action = vi.fn();
    const pop = keyboard.pushLayer([{ key: 'l', action }]);
    const press = () =>
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'l', bubbles: true }));
    let loaded!: () => void;
    vi.mocked(mail.loadIdentities).mockReturnValueOnce(
      new Promise<void>((resolve) => (loaded = resolve)),
    );

    const opening = compose.openReply(makeParent());
    press();
    expect(action).not.toHaveBeenCalled();
    loaded();
    await opening;
    press();
    expect(action).toHaveBeenCalledOnce();
    pop();
  });
});
