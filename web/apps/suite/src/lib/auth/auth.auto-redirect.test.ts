/**
 * What the auth state records for the sign-in page redirect (REQ-AUTH-59):
 * a sign-out and a revocation hold it, an established session releases it,
 * an expiry leaves it free.
 */

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { redirectBlocker } from './auto-redirect';

const jmapBootstrap = vi.fn();

vi.mock('../jmap/client', () => ({
  jmap: { bootstrap: jmapBootstrap },
  setJmapOnUnauthenticated: vi.fn(),
  setJmapOnSessionStateChange: vi.fn(),
}));

vi.mock('../api/client', () => ({
  get: vi.fn(async () => ({ principal_id: 1, email: 'alice@example.local', scopes: ['end-user'] })),
  setOnUnauthenticated: vi.fn(),
  readCsrfToken: () => 'csrf',
}));

const blocker = () =>
  redirectBlocker({ search: '', signInError: null, needsStepUp: false, forcedReason: null });

async function readyAuth() {
  vi.resetModules();
  const mod = await import('./auth.svelte');
  jmapBootstrap.mockResolvedValueOnce({ state: 's1' });
  await mod.auth.bootstrap();
  expect(mod.auth.status).toBe('ready');
  return mod.auth;
}

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
  jmapBootstrap.mockReset();
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(null, { status: 204 })));
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('auth and the sign-in redirect', () => {
  it('holds after a sign-out, before the request is answered', async () => {
    const auth = await readyAuth();
    let duringRequest: string | null = null;
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => {
        duringRequest = blocker();
        return new Response(null, { status: 204 });
      }),
    );
    await auth.logout();
    expect(duringRequest).toBe('signed-out');
    expect(blocker()).toBe('signed-out');
  });

  it('holds after a revocation, also when an untyped 401 came first', async () => {
    const auth = await readyAuth();
    auth.signalUnauthenticated(null);
    auth.signalUnauthenticated('revoked');
    expect(blocker()).toBe('signed-out');
    expect(auth.forcedLoginReason).toBe('revoked');
  });

  it('does not hold after an expiry', async () => {
    const auth = await readyAuth();
    auth.signalUnauthenticated('expired');
    expect(blocker()).toBeNull();
  });

  it('releases the hold once a session is established', async () => {
    const auth = await readyAuth();
    await auth.logout();
    jmapBootstrap.mockResolvedValueOnce({ state: 's2' });
    auth.resume();
    await auth.bootstrap();
    expect(auth.status).toBe('ready');
    expect(blocker()).toBeNull();
  });
});
