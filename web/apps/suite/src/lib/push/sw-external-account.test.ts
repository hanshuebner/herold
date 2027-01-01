/**
 * The service worker's external account notice (re #604, REQ-PUSH-110).
 */

import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it, vi } from 'vitest';

const __dir = dirname(fileURLToPath(import.meta.url));
const swSource = readFileSync(resolve(__dir, '../../../public/sw.js'), 'utf-8');

type Options = { title: string; body: string; tag: string; data: Record<string, unknown> };

function load(language: string, openTabs: unknown[] = []) {
  const handlers = new Map<string, (event: unknown) => void>();
  const showNotification = vi.fn(async (_title: string, _options: Options) => {});
  const self = {
    addEventListener: (type: string, h: (event: unknown) => void) => handlers.set(type, h),
    navigator: { language },
    clients: { matchAll: async () => openTabs },
    registration: { showNotification },
    _ringWrite: () => {},
  };
  vi.stubGlobal('fetch', vi.fn(async () => ({ ok: true })));
  vi.stubGlobal('indexedDB', undefined);
  // eslint-disable-next-line no-new-func
  const fns = new Function(
    'self',
    `${swSource}\nreturn { resolveNotificationPath, buildNotificationOptions };`,
  )(self) as {
    resolveNotificationPath: (data: Record<string, unknown>, action: string) => string;
    buildNotificationOptions: (p: Record<string, unknown>, locale: string) => Options | null;
  };
  async function push(payload: Record<string, unknown>): Promise<void> {
    let done: Promise<unknown> = Promise.resolve();
    handlers.get('push')!({
      data: { json: () => payload },
      waitUntil: (p: Promise<unknown>) => (done = p),
    });
    await done;
  }
  return { ...fns, push, showNotification };
}

const payload = (over: Record<string, unknown> = {}) => ({
  kind: 'external-account',
  accountKind: 'imap',
  accountId: 'a/b #1',
  account: 'me@foreign.example',
  url: 'https://elsewhere.example/',
  ...over,
});

describe('external account notification', () => {
  it.each([
    ['calendar', 'events are no longer imported'],
    ['smtp', 'sending through the external mail server has stopped'],
    ['imap', 'mail is no longer imported'],
  ])('names the account and what stopped (%s)', (accountKind, text) => {
    const o = load('en').buildNotificationOptions(payload({ accountKind }), 'en')!;
    expect(o.title).toBe('Sign-in refused');
    expect(o.body).toContain('me@foreign.example');
    expect(o.body).toContain(text);
    expect(o.tag).toBe(`external-account/${accountKind}/a/b #1`);
  });

  it('is shown in German for a German browser', async () => {
    const sw = load('de-DE');
    await sw.push(payload());
    expect(sw.showNotification).toHaveBeenCalledWith('Anmeldung abgelehnt', expect.anything());
  });

  it.each([
    ['en', 'Separate account club@example.com: me@foreign.example: mail is no longer imported.'],
    ['de', 'Getrenntes Konto club@example.com: me@foreign.example: Es werden keine'],
  ])('names the sub-account of a separated identity (%s)', (locale, body) => {
    const o = load(locale).buildNotificationOptions(
      payload({ subAccountId: 'sub1', subAccount: 'club@example.com' }),
      locale,
    )!;
    expect(o.body).toContain(body);
    expect(o.tag).toBe('external-account/imap/a/b #1');
  });

  it('names an account that bears the sub-account name once', () => {
    const o = load('en').buildNotificationOptions(
      payload({ account: 'club@example.com', subAccount: 'club@example.com' }),
      'en',
    )!;
    expect(o.body).toBe('Separate account club@example.com: mail is no longer imported.');
  });

  it('opens the repair route built from kind and id, not the sent url', () => {
    const sw = load('en');
    const o = sw.buildNotificationOptions(payload(), 'en')!;
    expect(sw.resolveNotificationPath(o.data, '')).toBe(
      '/#/settings/external-accounts/imap/a%2Fb%20%231',
    );
  });

  it('shows nothing for an unknown account kind', async () => {
    const sw = load('en');
    await sw.push(payload({ accountKind: '../x' }));
    expect(sw.showNotification).not.toHaveBeenCalled();
  });

  it('leaves the notice to an open tab', async () => {
    const sw = load('en', [{}]);
    await sw.push(payload());
    expect(sw.showNotification).not.toHaveBeenCalled();
  });
});
