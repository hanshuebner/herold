/**
 * A request waiting for the step-up dialog belongs to the account that made
 * it (re #628).
 */

import { afterEach, describe, expect, it, vi } from 'vitest';
import { auth } from './auth.svelte';
import { adminStepUp } from './step-up.svelte';
import { apiDelete } from '../api/client';

vi.mock('../router/router.svelte', () => ({
  router: { current: '/dashboard', replace: vi.fn(), navigate: vi.fn() },
}));

let account = 1;
let elevated = false;
const deletes: number[] = [];

function answer(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

/** The state of account 1 with a DELETE waiting for the dialog. */
async function hold() {
  account = 1;
  elevated = false;
  deletes.length = 0;
  vi.stubGlobal('fetch', async (url: string) => {
    if (url === '/api/v1/principals/9') {
      deletes.push(account);
      return elevated ? answer({}) : answer({ step_up_required: true }, 403);
    }
    if (url === '/api/v1/auth/step-up') {
      elevated = true;
      return answer({ elevation_expires_at: new Date(Date.now() + 600_000).toISOString() });
    }
    return answer({
      principal_id: account,
      email: 'x@example.local',
      scopes: ['admin'],
      roles: ['admin'],
      elevation_expires_at: new Date(Date.now() + 600_000).toISOString(),
    });
  });
  auth.status = 'idle';
  auth.entered = false;
  await auth.bootstrap();
  const held = apiDelete('/api/v1/principals/9');
  await vi.waitFor(() => expect(adminStepUp.visible).toBe(true));
  return { held };
}

afterEach(() => {
  adminStepUp.cancel(false);
  vi.unstubAllGlobals();
});

describe('a held request', () => {
  it.each(['over the page', 'under the lock'])(
    'is not repeated for another account (%s)',
    async (where) => {
      const { held } = await hold();
      account = 2;
      if (where === 'under the lock') auth.status = 'step_up_pending';
      await adminStepUp.submitCode('123456');
      expect((await held).ok).toBe(false);
      expect(deletes).toEqual([1]);
      expect(String(auth.principal?.id)).toBe('2');
    },
  );

  it('is rejected when the session ends', async () => {
    const { held } = await hold();
    auth.handleUnauthorized();
    expect((await held).ok).toBe(false);
    expect(adminStepUp.visible).toBe(false);
    expect(deletes).toEqual([1]);
  });

  it('is repeated for the account that made it', async () => {
    const { held } = await hold();
    await adminStepUp.submitCode('123456');
    expect((await held).ok).toBe(true);
    expect(deletes).toEqual([1, 1]);
  });
});
