/**
 * The refused sign-in notice (re #602): the store, the repair of each kind
 * and the component.
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/svelte';
import { flushSync } from 'svelte';

const mocks = vi.hoisted(() => ({
  get: vi.fn(),
  push: new Map<string, () => void>(),
  resets: [] as Array<() => void>,
  startOAuth: vi.fn(async () => undefined),
  connectGoogle: vi.fn(async () => undefined),
  batch: vi.fn(),
  navigate: vi.fn(),
  refresh: vi.fn(async () => undefined),
  post: vi.fn(),
  assign: vi.fn(),
  replace: vi.fn(),
  toast: vi.fn(),
  params: new Map<string, string>(),
  current: '/mail',
}));

vi.mock('../toast/toast.svelte', () => ({ toast: { show: mocks.toast } }));

vi.mock('../identities/identity-submission.svelte', () => ({
  submissionStore: { forIdentity: () => ({ refresh: mocks.refresh }) },
}));
vi.mock('../jmap/imap-import-store.svelte', () => ({
  imapImportStore: { forIdentity: () => ({ refresh: mocks.refresh }) },
}));

vi.mock('../api/client', () => ({
  get: mocks.get,
  post: mocks.post,
  ApiError: class extends Error {
    constructor(
      readonly status: number,
      message: string,
      readonly detail: { type?: string } | null = null,
    ) {
      super(message);
    }
  },
}));
vi.mock('../auth/auth.svelte', () => ({
  registerAccountResetCallback: (cb: () => void) => mocks.resets.push(cb),
}));
vi.mock('../jmap/sync.svelte', () => ({
  sync: { on: (type: string, cb: () => void) => mocks.push.set(type, cb) },
}));
vi.mock('../api/identity-submission', () => ({ startOAuth: mocks.startOAuth }));
vi.mock('../invite/google', () => ({ connectGoogle: mocks.connectGoogle }));
vi.mock('../jmap/client', () => ({ jmap: { batch: mocks.batch }, strict: vi.fn() }));
vi.mock('../mail/store.svelte', () => ({ mail: { mailAccountId: 'a1' } }));
vi.mock('../router/router.svelte', () => ({
  router: {
    navigate: mocks.navigate,
    replace: mocks.replace,
    getParam: (k: string) => mocks.params.get(k) ?? null,
    matches: () => false,
    get current() {
      return mocks.current;
    },
  },
}));

import ExternalAccountNotice from './ExternalAccountNotice.svelte';
import { externalAccounts, type ExternalAccount } from './external-accounts.svelte';
import { repair, settingsPathFor } from './repair';
import { ApiError } from '../api/client';

function account(over: Partial<ExternalAccount>): ExternalAccount {
  return {
    kind: 'smtp',
    id: '7',
    account: 'me@foreign.example',
    auth: 'password',
    state: 'refused',
    ...over,
  };
}

function serve(...items: ExternalAccount[]): void {
  mocks.get.mockResolvedValue({ items, next: null });
}

beforeEach(() => {
  vi.clearAllMocks();
  externalAccounts.reset();
  sessionStorage.clear();
  mocks.params.clear();
  mocks.current = '/mail';
});

function imports(oauthConsentAvailable: boolean): void {
  mocks.batch.mockResolvedValue({
    responses: [
      ['IMAPImport/get', { list: [{ id: '9', identityId: '42', oauthConsentAvailable }] }, 'c'],
    ],
  });
}

describe('externalAccounts', () => {
  it('keeps the refused accounts only', async () => {
    serve(account({ id: '1' }), account({ id: '2', state: 'ok' }));
    await externalAccounts.load();
    expect(externalAccounts.refused.map((a) => a.id)).toEqual(['1']);
    expect(mocks.get).toHaveBeenCalledWith('/api/v1/me/external-accounts');
  });

  it('reloads on the ExternalAccount push type and clears on recovery', async () => {
    serve(account({}));
    await externalAccounts.load();
    serve(account({ state: 'ok' }));
    mocks.push.get('ExternalAccount')!();
    await vi.waitFor(() => expect(externalAccounts.refused).toEqual([]));
  });

  it('keeps the list when a load fails', async () => {
    serve(account({}));
    await externalAccounts.load();
    vi.spyOn(console, 'warn').mockImplementationOnce(() => {});
    mocks.get.mockRejectedValueOnce(new Error('offline'));
    await externalAccounts.load();
    expect(externalAccounts.refused).toHaveLength(1);
  });

  it('drops an answer that a later request has overtaken', async () => {
    let first!: (v: unknown) => void;
    mocks.get.mockReturnValueOnce(new Promise((resolve) => (first = resolve)));
    const slow = externalAccounts.load();
    serve();
    await externalAccounts.load();
    first({ items: [account({})] });
    await slow;
    expect(externalAccounts.refused).toEqual([]);
  });

  it('is emptied when the signed-in account changes', async () => {
    serve(account({}));
    await externalAccounts.load();
    for (const reset of mocks.resets) reset();
    expect(externalAccounts.refused).toEqual([]);
  });
});

describe('repair', () => {
  it('starts the calendar consent', async () => {
    await repair(account({ kind: 'calendar', id: 'google', auth: 'oauth' }));
    expect(mocks.connectGoogle).toHaveBeenCalled();
  });

  it('starts the SMTP consent', async () => {
    await repair(account({ auth: 'oauth', provider: 'gmail' }));
    expect(mocks.startOAuth).toHaveBeenCalledWith('7', 'gmail', { announce: false });
  });

  it('opens the password field of an SMTP identity', async () => {
    await repair(account({}));
    expect(mocks.refresh).toHaveBeenCalled();
    expect(mocks.navigate).toHaveBeenCalledWith('/settings/identities/7?repair=smtp');
  });

  it.each([
    ['password', false],
    ['password', true],
    ['oauth', false],
  ] as const)(
    'opens the credential field of an IMAP import (%s, consent client %s)',
    async (auth, available) => {
      imports(available);
      await repair(account({ kind: 'imap', id: '9', auth }));
      expect(mocks.post).not.toHaveBeenCalled();
      expect(mocks.navigate).toHaveBeenCalledWith('/settings/identities/42?repair=imap');
    },
  );

  it('starts the IMAP consent and returns to the current route', async () => {
    imports(true);
    window.location.hash = '#/mail?tab=x&repair=imap';
    const assign = vi.spyOn(window.location, 'assign').mockImplementation(mocks.assign);
    mocks.post.mockResolvedValue({ auth_url: 'https://idp.example/auth' });
    await repair(account({ kind: 'imap', id: '9', auth: 'oauth' }));
    expect(mocks.post).toHaveBeenCalledWith('/api/v1/me/imap-imports/9/oauth/start', {
      return_url: '/#/mail?tab=x',
    });
    expect(mocks.assign).toHaveBeenCalledWith('https://idp.example/auth');
    expect(mocks.navigate).not.toHaveBeenCalled();
    assign.mockRestore();
  });

  it('opens the import form when the server has no consent client', async () => {
    imports(true);
    mocks.post.mockRejectedValue(
      new ApiError(409, 'no client', {
        type: 'https://netzhansa.com/problems/imap_oauth_consent_unavailable',
      }),
    );
    await repair(account({ kind: 'imap', id: '9', auth: 'oauth' }));
    expect(mocks.navigate).toHaveBeenCalledWith('/settings/identities/42?repair=imap-form');
  });

  it('names the settings location of each kind without leaving the page', async () => {
    imports(true);
    expect(await settingsPathFor(account({ kind: 'calendar', id: 'google', auth: 'oauth' }))).toBe(
      '/settings/calendar?repair=calendar',
    );
    expect(await settingsPathFor(account({ auth: 'oauth', provider: 'gmail' }))).toBe(
      '/settings/identities/7?repair=smtp',
    );
    expect(await settingsPathFor(account({ kind: 'imap', id: '9', auth: 'oauth' }))).toBe(
      '/settings/identities/42?repair=imap',
    );
    expect(await settingsPathFor(account({ kind: 'imap', id: '10' }))).toBeNull();
    expect(mocks.startOAuth).not.toHaveBeenCalled();
    expect(mocks.connectGoogle).not.toHaveBeenCalled();
    expect(mocks.post).not.toHaveBeenCalled();
  });
});

describe('ExternalAccountNotice', () => {
  it('renders no notice while no sign-in is refused', () => {
    render(ExternalAccountNotice);
    expect(screen.queryByTestId('external-account-notice')).not.toBeInTheDocument();
  });

  it.each([
    'connected',
    'cancelled',
    'expired',
    'removed',
    'no_refresh_token',
    'signin_refused',
    'server_unreachable',
    'failed',
  ])('reports the consent outcome %s and removes it from the route', (outcome) => {
    mocks.params.set('imap_oauth', outcome);
    mocks.current = `/settings?imap_oauth=${outcome}`;
    render(ExternalAccountNotice);
    const shown = mocks.toast.mock.calls[0]![0] as { message: string };
    expect(shown.message).not.toContain('externalAccounts.');
    expect(mocks.replace).toHaveBeenCalledWith('/settings');
  });

  it('lists every refused account with its action and cannot be dismissed', async () => {
    serve(
      account({ kind: 'calendar', id: 'google', auth: 'oauth', provider: 'google', account: 'c@x' }),
      account({ kind: 'smtp', id: '1', account: 's@x' }),
      account({ kind: 'imap', id: '2', auth: 'oauth', account: 'i@x' }),
    );
    render(ExternalAccountNotice);
    await externalAccounts.load();
    flushSync();

    const notice = screen.getByRole('region', { name: 'Sign-in refused' });
    expect(notice).toHaveTextContent('Google Calendar c@x: events are no longer imported.');
    expect(notice).toHaveTextContent('s@x: sending through the external mail server has stopped.');
    expect(notice).toHaveTextContent('i@x: mail is no longer imported.');
    expect(screen.getAllByRole('button').map((b) => b.textContent?.trim())).toEqual([
      'Reconnect',
      'Enter new password',
      'Reconnect',
    ]);
    expect(
      screen.getByRole('button', { name: /Enter new password: s@x/ }),
    ).toBeInTheDocument();
  });

  it('keeps Enter and Space from the document key bindings', async () => {
    serve(account({}));
    render(ExternalAccountNotice);
    await externalAccounts.load();
    flushSync();
    const seen = vi.fn();
    document.addEventListener('keydown', seen);
    for (const key of ['Enter', ' ', 'c']) {
      await fireEvent.keyDown(screen.getByRole('button'), { key });
    }
    document.removeEventListener('keydown', seen);
    expect(seen.mock.calls.map(([e]) => (e as KeyboardEvent).key)).toEqual(['c']);
  });

  it('starts the repair from the button', async () => {
    serve(account({}));
    render(ExternalAccountNotice);
    await externalAccounts.load();
    flushSync();
    await fireEvent.click(screen.getByRole('button'));
    await vi.waitFor(() => expect(mocks.navigate).toHaveBeenCalled());
    expect(mocks.navigate).toHaveBeenCalledWith('/settings/identities/7?repair=smtp');
  });
});

describe('accounts of a sub-account (re #636)', () => {
  const sub_account = { id: 'sub1', name: 'club@example.com' };

  it('names the sub-account in the notice', async () => {
    serve(account({ account: 's@x', sub_account }));
    render(ExternalAccountNotice);
    await externalAccounts.load();
    flushSync();
    expect(screen.getByTestId('external-account-smtp')).toHaveTextContent(
      'Separate account club@example.com: s@x: sending through the external mail server has stopped.',
    );
  });

  it('names an account that bears the sub-account name once', async () => {
    serve(account({ account: sub_account.name, sub_account }));
    render(ExternalAccountNotice);
    await externalAccounts.load();
    flushSync();
    const text = screen.getByTestId('external-account-smtp').textContent!;
    expect(text).toContain('Separate account club@example.com: sending through');
    expect(text.split(sub_account.name)).toHaveLength(2);
  });

  it('opens the password field on the page of the sub-account', async () => {
    await repair(account({ sub_account }));
    expect(mocks.navigate).toHaveBeenCalledWith('/settings/accounts/sub1?repair=smtp');
  });

  it('reads the import of the sub-account', async () => {
    imports(false);
    const calls: unknown[] = [];
    const answer = await mocks.batch();
    mocks.batch.mockImplementation(async (build: (b: unknown) => void) => {
      build({ call: (...args: unknown[]) => calls.push(args[1]) });
      return answer;
    });
    await repair(account({ kind: 'imap', id: '9', sub_account }));
    expect(calls).toEqual([{ accountId: 'sub1' }]);
    expect(mocks.navigate).toHaveBeenCalledWith('/settings/accounts/sub1?repair=imap');
  });
});
