import { describe, it, expect, vi, beforeEach } from 'vitest';

const { compose, mail, router } = vi.hoisted(() => ({
  compose: { inlineMode: false, isOpen: false, openReply: vi.fn() },
  mail: { loadThread: vi.fn(() => Promise.resolve()), emails: new Map<string, unknown>() },
  router: { parts: [] as string[] },
}));
vi.mock('../compose/compose.svelte', () => ({ compose }));
vi.mock('../mail/store.svelte', () => ({ mail }));
vi.mock('../router/router.svelte', () => ({ router }));

import { openReplyDraft } from './open-reply-draft';

const draft = { emailId: 'E2', text: 'Hi', cc: ['info@club.example'] };

describe('openReplyDraft (REQ-APPS-18)', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    compose.inlineMode = false;
    compose.isOpen = false;
    compose.openReply.mockImplementation(() => {
      compose.isOpen = true;
      return Promise.resolve();
    });
    mail.emails = new Map([['E2', { id: 'E2' }]]);
    router.parts = ['mail', 'thread', 'T1'];
  });

  it('replies inline to the named message while the thread is open', async () => {
    await openReplyDraft('T1', draft);
    expect(mail.loadThread).toHaveBeenCalledWith('T1');
    expect(compose.openReply).toHaveBeenCalledWith({ id: 'E2' }, { text: 'Hi', cc: ['info@club.example'] });
    expect(compose.inlineMode).toBe(true);
  });

  it('uses the floating window after the user left the thread', async () => {
    router.parts = ['mail'];
    await openReplyDraft('T1', draft);
    expect(compose.inlineMode).toBe(false);
  });

  it('resets inline mode when the composer stays closed', async () => {
    compose.openReply.mockResolvedValue(undefined);
    await openReplyDraft('T1', draft);
    expect(compose.inlineMode).toBe(false);
  });

  it('fails for a message outside the thread', async () => {
    mail.emails = new Map();
    await expect(openReplyDraft('T1', draft)).rejects.toThrow('E2');
    expect(compose.openReply).not.toHaveBeenCalled();
  });
});
