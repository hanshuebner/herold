/**
 * A request waiting for the step-up dialog belongs to the account that made
 * it (re #628).
 */

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { auth } from './auth.svelte';
import { stepUp } from './step-up.svelte';
import { del, StepUpCancelledError } from '../api/client';

vi.mock('../debug-ring/debug-ring', () => ({ appendEvent: vi.fn() }));

let account = 1;
let elevated = false;
const deletes: number[] = [];
const reload = vi.fn();

function answer(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

beforeEach(() => {
  account = 1;
  elevated = false;
  deletes.length = 0;
  reload.mockReset();
  vi.spyOn(window.location, 'reload').mockImplementation(reload);
  vi.stubGlobal('fetch', async (url: string) => {
    if (url === '/api/v1/thing') {
      deletes.push(account);
      return elevated ? answer({}) : answer({ step_up_required: true }, 403);
    }
    if (url === '/api/v1/auth/step-up') {
      elevated = true;
      return answer({ elevation_expires_at: null });
    }
    return answer({ principal_id: account });
  });
  auth.status = 'ready';
  auth.principalId = '1';
});

afterEach(() => {
  stepUp.cancel();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function hold(): Promise<{ held: Promise<unknown> }> {
  const held = del('/api/v1/thing').catch((err: unknown) => err);
  await vi.waitFor(() => expect(stepUp.visible).toBe(true));
  return { held };
}

describe('a held request', () => {
  it('is not repeated for another account, and the app starts over', async () => {
    const { held } = await hold();
    account = 2;
    await stepUp.submitCode('123456');
    expect(await held).toBeInstanceOf(StepUpCancelledError);
    expect(deletes).toEqual([1]);
    expect(reload).toHaveBeenCalled();
  });

  it('is rejected when the session ends', async () => {
    const { held } = await hold();
    auth.signalUnauthenticated('revoked');
    expect(await held).toBeInstanceOf(StepUpCancelledError);
    expect(stepUp.visible).toBe(false);
    expect(deletes).toEqual([1]);
  });

  it('is repeated for the account that made it', async () => {
    const { held } = await hold();
    await stepUp.submitCode('123456');
    await held;
    expect(deletes).toEqual([1, 1]);
    expect(reload).not.toHaveBeenCalled();
  });
});
