/**
 * Push types and the external account setting (re #604, REQ-PUSH-110).
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';

const mocks = vi.hoisted(() => ({
  list: [] as Array<Record<string, unknown>>,
  updates: [] as unknown[],
}));

vi.mock('../jmap/client', () => ({
  jmap: {
    hasCapability: () => true,
    batch: vi.fn(async (build: (b: unknown) => void) => {
      let name = '';
      build({
        call: (n: string, args: { update?: unknown }) => {
          name = n;
          if (args.update) mocks.updates.push(args.update);
          return {};
        },
      });
      return { responses: [[name, { list: mocks.list }, 'c']] };
    }),
  },
  strict: vi.fn(),
}));
vi.mock('../auth/auth.svelte', () => ({
  auth: {
    session: {
      capabilities: { 'https://netzhansa.com/jmap/push': { applicationServerKey: 'AAAA' } },
    },
  },
}));

const ENDPOINT = 'https://push.example/1';

async function store() {
  vi.resetModules();
  return (await import('./push-subscription.svelte')).pushSubscription;
}

beforeEach(() => {
  localStorage.clear();
  mocks.updates = [];
  mocks.list = [
    { id: 'p1', url: ENDPOINT, types: ['Email', 'Message', 'Conversation'] },
    { id: 'p2', url: 'https://push.example/other-device', types: ['Email'] },
  ];
  vi.stubGlobal('ServiceWorkerRegistration', class {});
  vi.stubGlobal('navigator', {
    serviceWorker: {
      getRegistration: async () => ({
        pushManager: { getSubscription: async () => ({ endpoint: ENDPOINT }) },
      }),
    },
  });
});

describe('push registration', () => {
  it('adds ExternalAccount to the existing registration of this device', async () => {
    const push = await store();
    await push.syncRegistration();
    expect(mocks.updates).toEqual([
      { p1: { types: ['Email', 'Message', 'Conversation', 'ExternalAccount'] } },
    ]);
    expect(push.subscribed).toBe(true);
  });

  it('leaves an up-to-date registration and one for every type alone', async () => {
    mocks.list = [{ id: 'p1', url: ENDPOINT, types: [] }];
    await (await store()).syncRegistration();
    expect(mocks.updates).toEqual([]);
  });

  it('is on by default and stores the switch in the rules, keeping others', async () => {
    mocks.list = [
      { id: 'p1', url: ENDPOINT, types: [], notificationRules: { perEventType: { mail: false } } },
    ];
    const push = await store();
    expect(push.externalAccountNotify).toBe(true);
    await push.setExternalAccountNotify(false);
    expect(mocks.updates).toEqual([
      { p1: { notificationRules: { perEventType: { mail: false, external_account: false } } } },
    ]);
    expect((await store()).externalAccountNotify).toBe(false);
  });
});
