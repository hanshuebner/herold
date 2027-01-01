/**
 * Confirmation at an OIDC provider (REQ-AS-29, re #628): popup flow, result
 * matching, failures, and the full-page flow with kept input.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  STEP_UP_CHANNEL,
  STEP_UP_TIMEOUT_MS,
  confirmAtProvider,
  forgetKeptInput,
  parseStepUpMethods,
  receiveStepUpReturn,
  restoreFields,
  snapshotFields,
  takeStepUpReturn,
  type ProviderAttempt,
  type StepUpOutcome,
} from '@herold/design-system/step-up';

interface FakeWindow {
  closed: boolean;
  location: { href: string };
  focus: ReturnType<typeof vi.fn>;
  close: () => void;
}

function fakeWindow(): FakeWindow {
  const w: FakeWindow = {
    closed: false,
    location: { href: '' },
    focus: vi.fn(),
    close: () => {
      w.closed = true;
    },
  };
  return w;
}

function answer(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function deliver(data: Record<string, unknown>, origin = window.location.origin): void {
  window.dispatchEvent(
    new MessageEvent('message', { data: { type: STEP_UP_CHANNEL, ...data }, origin }),
  );
}

let popup: FakeWindow;
let outcomes: StepUpOutcome[];
const fetchMock = vi.fn();

const attempts: ProviderAttempt[] = [];

function start(account = '1'): ProviderAttempt {
  const attempt = confirmAtProvider({
    providerId: 'pocket',
    csrfToken: () => 'csrf-1',
    account: () => account,
    onOutcome: (o) => outcomes.push(o),
  });
  attempts.push(attempt);
  return attempt;
}

beforeEach(() => {
  vi.useFakeTimers();
  popup = fakeWindow();
  outcomes = [];
  fetchMock.mockReset();
  fetchMock.mockImplementation(async () =>
    answer(200, { auth_url: 'https://idp.example/a', state: 'su.p.1' }),
  );
  vi.stubGlobal('fetch', fetchMock);
  vi.stubGlobal(
    'open',
    vi.fn(() => popup),
  );
  window.sessionStorage.clear();
  document.body.innerHTML = '';
});

afterEach(() => {
  for (const a of attempts.splice(0)) a.cancel();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('popup flow', () => {
  it('opens the window before the server answers and then sends it to the provider', async () => {
    const attempt = start();
    expect(window.open).toHaveBeenCalledOnce();
    await vi.advanceTimersByTimeAsync(0);
    expect(popup.location.href).toBe('https://idp.example/a');
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(url).toBe('/api/v1/auth/step-up/oidc/begin');
    expect(JSON.parse(init.body as string)).toEqual({ provider_id: 'pocket', mode: 'popup' });
    expect((init.headers as Record<string, string>)['X-CSRF-Token']).toBe('csrf-1');
    attempt.cancel();
  });

  it('takes the result of its own state and origin once', async () => {
    start();
    await vi.advanceTimersByTimeAsync(0);
    deliver({ state: 'su.p.other', ok: true });
    deliver({ state: 'su.p.1', ok: true }, 'https://evil.example');
    expect(outcomes).toEqual([]);
    deliver({ state: 'su.p.1', ok: true, elevation_expires_at: '2030-01-01T00:00:00Z' });
    deliver({ state: 'su.p.1', ok: true });
    expect(outcomes).toEqual([{ ok: true, elevationExpiresAt: '2030-01-01T00:00:00Z' }]);
    expect(popup.closed).toBe(true);
  });

  it('reports the reason of a refusal, unknown ones as failed', async () => {
    start();
    await vi.advanceTimersByTimeAsync(0);
    deliver({ state: 'su.p.1', ok: false, reason: 'weak_method' });
    start();
    await vi.advanceTimersByTimeAsync(0);
    deliver({ state: 'su.p.1', ok: false, reason: 'something_new' });
    expect(outcomes).toEqual([
      { ok: false, reason: 'weak_method' },
      { ok: false, reason: 'failed' },
    ]);
  });

  it('reports a closed window and still takes a result that follows', async () => {
    start();
    await vi.advanceTimersByTimeAsync(0);
    popup.closed = true;
    await vi.advanceTimersByTimeAsync(2_000);
    expect(outcomes).toEqual([{ ok: false, reason: 'window_closed' }]);
    deliver({ state: 'su.p.1', ok: true });
    expect(outcomes.at(-1)).toEqual({ ok: true, elevationExpiresAt: null });
  });

  it('reports a timeout and closes the window', async () => {
    start();
    await vi.advanceTimersByTimeAsync(STEP_UP_TIMEOUT_MS);
    expect(outcomes).toEqual([{ ok: false, reason: 'timeout' }]);
    expect(popup.closed).toBe(true);
  });

  it('is silent after cancel', async () => {
    const attempt = start();
    await vi.advanceTimersByTimeAsync(0);
    attempt.cancel();
    deliver({ state: 'su.p.1', ok: true });
    await vi.advanceTimersByTimeAsync(STEP_UP_TIMEOUT_MS);
    expect(outcomes).toEqual([]);
    expect(attempt.focus()).toBe(false);
  });

  it.each([
    [429, 'rate_limited'],
    [401, 'session_expired'],
    [403, 'unavailable'],
    [500, 'failed'],
  ])('maps a begin answer %i to %s', async (status, reason) => {
    fetchMock.mockResolvedValue(answer(status as number, {}));
    start();
    await vi.advanceTimersByTimeAsync(0);
    expect(outcomes).toEqual([{ ok: false, reason }]);
    expect(popup.closed).toBe(true);
  });
});

describe('full-page flow', () => {
  function form(): void {
    document.body.innerHTML = `
      <input id="name" value="" data-stepup-keep>
      <input id="pw" type="password" data-stepup-keep>
      <input id="api_token" value="" data-stepup-keep>
      <input type="checkbox" id="flag" data-stepup-keep>
      <div data-stepup-dialog><input id="inside" value="x" data-stepup-keep></div>`;
    (document.getElementById('name') as HTMLInputElement).value = 'unsaved';
    (document.getElementById('pw') as HTMLInputElement).value = 'secret';
    (document.getElementById('api_token') as HTMLInputElement).value = 'tok';
    (document.getElementById('flag') as HTMLInputElement).checked = true;
    for (const id of ['name', 'pw', 'api_token', 'flag', 'inside']) {
      document.getElementById(id)!.dispatchEvent(new Event('input', { bubbles: true }));
    }
  }

  it('keeps edited form input without secrets', () => {
    form();
    document.body.insertAdjacentHTML('beforeend', '<input id="untouched" value="server" data-stepup-keep>');
    expect(snapshotFields().map((f) => f.key)).toEqual(['name', 'flag']);
  });

  it('keeps the place when the popup is blocked and restores it on return', async () => {
    vi.stubGlobal(
      'open',
      vi.fn(() => null),
    );
    const assign = vi.fn();
    vi.spyOn(window.location, 'assign').mockImplementation(assign);
    window.location.hash = '#/settings/security';
    form();
    start();
    await vi.advanceTimersByTimeAsync(0);
    const body = JSON.parse(fetchMock.mock.calls[0]![1].body as string);
    expect(body.mode).toBe('redirect');
    expect(body.return_path).toBe('/#/settings/security');
    expect(assign).toHaveBeenCalledWith('https://idp.example/a');

    window.sessionStorage.setItem(
      STEP_UP_CHANNEL,
      JSON.stringify({ type: STEP_UP_CHANNEL, state: 'su.p.1', ok: true }),
    );
    receiveStepUpReturn();
    const back = takeStepUpReturn('1');
    expect(back?.outcome).toEqual({ ok: true, elevationExpiresAt: null });
    expect(takeStepUpReturn('1')).toBeNull();
    expect(window.sessionStorage.length).toBe(0);

    document.body.innerHTML = '';
    restoreFields(back!.fields);
    await vi.advanceTimersByTimeAsync(500);
    const inputs = vi.fn();
    document.body.innerHTML = '<input id="name" data-stepup-keep><input type="checkbox" id="flag" data-stepup-keep>';
    document.getElementById('name')!.addEventListener('input', inputs);
    await vi.advanceTimersByTimeAsync(500);
    expect((document.getElementById('name') as HTMLInputElement).value).toBe('unsaved');
    expect((document.getElementById('flag') as HTMLInputElement).checked).toBe(true);
    expect(inputs).toHaveBeenCalled();
  });
});

describe('a second full-page round', () => {
  it('takes along input whose form is still closed', async () => {
    vi.stubGlobal(
      'open',
      vi.fn(() => null),
    );
    vi.spyOn(window.location, 'assign').mockImplementation(() => {});
    window.sessionStorage.setItem(
      'herold:step-up:place',
      JSON.stringify({
        state: 'su.p.0',
        path: window.location.pathname + window.location.hash,
        account: '1',
        at: Date.now(),
        fields: [{ key: 'label', index: 0, value: 'unsaved' }],
      }),
    );
    window.sessionStorage.setItem(
      STEP_UP_CHANNEL,
      JSON.stringify({ type: STEP_UP_CHANNEL, state: 'su.p.0', ok: false }),
    );
    receiveStepUpReturn();
    restoreFields(takeStepUpReturn('1')!.fields);
    start();
    await vi.advanceTimersByTimeAsync(0);
    const place = JSON.parse(window.sessionStorage.getItem('herold:step-up:place')!);
    expect(place.fields).toEqual([{ key: 'label', index: 0, value: 'unsaved' }]);
  });
});

describe('kept input', () => {
  beforeEach(() => forgetKeptInput());

  function type(id: string, value: string): void {
    const el = document.getElementById(id) as HTMLInputElement;
    el.value = value;
    el.dispatchEvent(new Event('input', { bubbles: true }));
  }

  /** Leaves for the provider as `account` and comes back as `as`. */
  async function roundTrip(account: string, as: string, later = 0) {
    vi.stubGlobal(
      'open',
      vi.fn(() => null),
    );
    vi.spyOn(window.location, 'assign').mockImplementation(() => {});
    document.body.innerHTML = '<input id="name" data-stepup-keep><input id="other">';
    type('name', 'unsaved');
    type('other', 'private');
    start(account);
    await vi.advanceTimersByTimeAsync(0);
    const kept = window.sessionStorage.getItem('herold:step-up:place')!;
    await vi.advanceTimersByTimeAsync(later);
    window.sessionStorage.setItem(
      STEP_UP_CHANNEL,
      JSON.stringify({ type: STEP_UP_CHANNEL, state: 'su.p.1', ok: true }),
    );
    receiveStepUpReturn();
    return { kept, fields: takeStepUpReturn(as)!.fields };
  }

  it('is only what a marked field holds', async () => {
    const { kept, fields } = await roundTrip('1', '1');
    expect(kept).not.toContain('private');
    expect(fields.map((f) => f.value)).toEqual(['unsaved']);
  });

  it('is dropped for another account', async () => {
    expect((await roundTrip('1', '2')).fields).toEqual([]);
    expect(window.sessionStorage.length).toBe(0);
  });

  it('is dropped after ten minutes', async () => {
    expect((await roundTrip('1', '1', 10 * 60_000 + 1)).fields).toEqual([]);
    expect(window.sessionStorage.length).toBe(0);
  });
});

describe('parseStepUpMethods', () => {
  it('reads step_up_methods and rejects other values', () => {
    expect(parseStepUpMethods(undefined)).toBeNull();
    expect(parseStepUpMethods({ totp: true, providers: [{ id: 'a', name: 'A' }, 3] })).toEqual({
      totp: true,
      providers: [{ id: 'a', name: 'A' }],
    });
  });
});
