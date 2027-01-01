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

import { jmap } from './client';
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

describe('imapImportStore with sub-accounts (re #636)', () => {
  it('refetches every account in one request', async () => {
    const calls: string[] = [];
    vi.mocked(jmap.batch).mockImplementation(async (build) => {
      const asked: string[] = [];
      build({ call: (_n: string, args: { accountId: string }) => asked.push(args.accountId) } as never);
      calls.push(asked.join(','));
      return {
        responses: asked.map((id) => [
          'IMAPImport/get',
          { list: [{ id: `i-${id}`, identityId: id === 'a1' ? '42' : '43' }] },
          'c',
        ]),
      } as never;
    });
    const own = imapImportStore.forIdentity('42', 'a1');
    const separated = imapImportStore.forIdentity('43', 'sub1');
    await own.load();
    await separated.load();
    calls.length = 0;
    mocks.push.get('ExternalAccount')?.();
    await vi.waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]!.split(',').sort()).toEqual(['a1', 'sub1']);
    expect(separated.account?.id).toBe('i-sub1');
  });

  it('fetches anew for an identity that moved to a sub-account', async () => {
    vi.mocked(jmap.batch).mockResolvedValue({
      responses: [['IMAPImport/get', { list: [] }, 'c']],
    } as never);
    await imapImportStore.forIdentity('77', 'a1').load();
    expect(imapImportStore.forIdentity('77', 'sub2').status).toBe('idle');
  });
});
