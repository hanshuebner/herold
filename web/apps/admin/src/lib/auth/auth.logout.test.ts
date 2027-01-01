/**
 * auth.logout() ends the server session: the request carries the CSRF
 * token a cookie-authenticated write needs (re #617).
 */

import { describe, it, expect, vi, afterEach } from 'vitest';
import { auth } from './auth.svelte';

vi.mock('../router/router.svelte', () => ({
  router: { current: '/dashboard', replace: vi.fn(), navigate: vi.fn() },
}));

afterEach(() => {
  vi.unstubAllGlobals();
  document.cookie = 'herold_public_csrf=; Max-Age=0';
});

describe('auth.logout', () => {
  it('posts the CSRF token of the session', async () => {
    document.cookie = 'herold_public_csrf=token-1';
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 204 }));
    vi.stubGlobal('fetch', fetchMock);
    await auth.logout();
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/v1/auth/logout',
      expect.objectContaining({
        method: 'POST',
        headers: expect.objectContaining({ 'X-CSRF-Token': 'token-1' }),
      }),
    );
    expect(auth.status).toBe('unauthenticated');
  });
});
