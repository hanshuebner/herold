/**
 * The IMAP import store follows the refused sign-in state (re #602).
 */

import { describe, it, expect, vi } from 'vitest';

const mocks = vi.hoisted(() => ({
  push: new Map<string, () => void>(),
  list: [] as Array<Record<string, unknown>>,
}));

vi.mock('./sync.svelte', () => ({
  sync: {
    on: (type: string, handler: () => void) => {
      mocks.push.set(type, handler);
      return () => {};
    },
  },
}));
vi.mock('./client', () => ({
  jmap: {
    batch: vi.fn(async (build: (b: unknown) => void) => {
      build({ call: () => ({}) });
      return { responses: [['IMAPImport/get', { list: mocks.list }, 'c']] };
    }),
  },
  strict: vi.fn(),
}));

import { imapImportStore } from './imap-import-store.svelte';

describe('imapImportStore on an ExternalAccount push', () => {
  it('refetches a loaded import without going through loading', async () => {
    mocks.list = [{ id: '9', identityId: '42', lastError: '' }];
    const handle = imapImportStore.forIdentity('42', 'a1');
    await handle.load();
    mocks.list = [{ id: '9', identityId: '42', lastError: 'sign-in refused' }];
    mocks.push.get('ExternalAccount')?.();
    expect(handle.status).toBe('ready');
    await vi.waitFor(() => expect(handle.account?.lastError).toBe('sign-in refused'));
  });
});
