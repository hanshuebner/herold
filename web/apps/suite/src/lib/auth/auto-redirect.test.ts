/**
 * Decision logic of the sign-in page redirect (REQ-AUTH-59).
 */

import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import {
  ATTEMPT_WINDOW_MS,
  autoRedirectProvider,
  holdAutoRedirect,
  isPasswordAddress,
  noteSignedIn,
  noteSignInAttempt,
  passwordAddress,
  probeSession,
  redirectBlocker,
  releaseAutoRedirect,
  whenVisible,
  type RedirectContext,
} from './auto-redirect';

const clean: RedirectContext = {
  search: '',
  signInError: null,
  needsStepUp: false,
  forcedReason: null,
};

const one = { id: 'PocketID', name: 'PocketID' };

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  window.history.replaceState(null, '', '/');
});

describe('redirectBlocker', () => {
  it('lets a plain visit and an expired session redirect', () => {
    expect(redirectBlocker(clean)).toBeNull();
    expect(redirectBlocker({ ...clean, forcedReason: 'expired' })).toBeNull();
  });

  it.each([
    ['password-address', { search: '?signin=password' }],
    ['sign-in-error', { signInError: 'not_linked' }],
    ['step-up', { needsStepUp: true }],
    ['revoked', { forcedReason: 'revoked' as const }],
  ])('blocks for %s', (reason, change) => {
    expect(redirectBlocker({ ...clean, ...change })).toBe(reason);
  });

  it('holds after a sign-out until it is released', () => {
    holdAutoRedirect();
    expect(redirectBlocker(clean)).toBe('signed-out');
    expect(redirectBlocker({ ...clean, forcedReason: 'expired' })).toBe('signed-out');
    releaseAutoRedirect();
    expect(redirectBlocker(clean)).toBeNull();
  });

  it('blocks for a while after a sign-in attempt of this tab', () => {
    noteSignInAttempt(1_000_000);
    expect(redirectBlocker(clean, 1_000_000)).toBe('recent-attempt');
    expect(redirectBlocker(clean, 1_000_000 + ATTEMPT_WINDOW_MS - 1)).toBe('recent-attempt');
    expect(redirectBlocker(clean, 1_000_000 + ATTEMPT_WINDOW_MS)).toBeNull();
  });

  it.each(['localStorage', 'sessionStorage'] as const)('blocks when %s refuses writes', (name) => {
    const real = window[name];
    vi.stubGlobal(name, undefined);
    Object.defineProperty(window, name, {
      configurable: true,
      value: {
        getItem: () => null,
        removeItem: () => undefined,
        setItem: () => {
          throw new Error('quota');
        },
      },
    });
    try {
      expect(redirectBlocker(clean)).toBe('no-storage');
      // Recording must not throw either.
      expect(() => holdAutoRedirect()).not.toThrow();
      expect(() => noteSignInAttempt()).not.toThrow();
    } finally {
      Object.defineProperty(window, name, { configurable: true, value: real });
    }
  });
});

describe('autoRedirectProvider', () => {
  it('needs the option and exactly one provider', () => {
    expect(autoRedirectProvider({ autoRedirect: true, providers: [one] })).toEqual(one);
    expect(autoRedirectProvider({ autoRedirect: false, providers: [one] })).toBeNull();
    expect(autoRedirectProvider({ autoRedirect: true, providers: [] })).toBeNull();
    expect(
      autoRedirectProvider({ autoRedirect: true, providers: [one, { id: 'b', name: 'b' }] }),
    ).toBeNull();
  });
});

describe('the password form address', () => {
  it('keeps the hash and is recognised', () => {
    const url = passwordAddress({ pathname: '/', search: '', hash: '#/mail/thread/1' });
    expect(url).toBe('/?signin=password#/mail/thread/1');
    expect(isPasswordAddress('?signin=password')).toBe(true);
    expect(isPasswordAddress('?signin=other')).toBe(false);
    expect(isPasswordAddress('')).toBe(false);
  });

  it('is dropped from the address, with the hold, once signed in', () => {
    window.history.replaceState(null, '', '/?signin=password&x=1#/settings');
    holdAutoRedirect();
    noteSignedIn();
    expect(window.location.search).toBe('?x=1');
    expect(window.location.hash).toBe('#/settings');
    expect(redirectBlocker(clean)).toBeNull();
  });
});

describe('probeSession', () => {
  it.each([
    [new Response('{}', { status: 200 }), 'active'],
    [
      new Response(JSON.stringify({ type: 'https://netzhansa.com/problems/session_revoked' }), {
        status: 401,
      }),
      'revoked',
    ],
    [
      new Response(JSON.stringify({ type: 'https://netzhansa.com/problems/session_expired' }), {
        status: 401,
      }),
      'none',
    ],
    [new Response('nope', { status: 401 }), 'none'],
  ])('reads the answer of /auth/me', async (res, want) => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(res));
    expect(await probeSession()).toBe(want);
  });

  it('treats a network failure as no session', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('offline')));
    expect(await probeSession()).toBe('none');
  });
});

describe('whenVisible', () => {
  it('waits for a hidden document to be shown', async () => {
    let state: DocumentVisibilityState = 'hidden';
    const doc = Object.assign(new EventTarget(), {}) as unknown as Document;
    Object.defineProperty(doc, 'visibilityState', { get: () => state });
    let done = false;
    void whenVisible(doc).then(() => {
      done = true;
    });
    await Promise.resolve();
    expect(done).toBe(false);
    state = 'visible';
    doc.dispatchEvent(new Event('visibilitychange'));
    await Promise.resolve();
    expect(done).toBe(true);
  });
});
