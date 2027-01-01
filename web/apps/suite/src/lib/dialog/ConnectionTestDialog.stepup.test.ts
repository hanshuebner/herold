/**
 * Re-authorizing after a step-up: the consent window is requested too long
 * after the click, so the browser blocks it (re #628).
 */

import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render } from '@testing-library/svelte';
import ConnectionTestDialog from './ConnectionTestDialog.svelte';
import { connectionTest } from './connection-test.svelte';
import { setOnStepUpRequired } from '../api/client';

vi.mock('../debug-ring/debug-ring', () => ({ appendEvent: vi.fn() }));

const answer = (status: number, body: unknown): Response =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

afterEach(() => {
  connectionTest.close();
  vi.unstubAllGlobals();
  cleanup();
});

describe('a blocked consent window', () => {
  it('confirms, asks again and offers a button that opens it', async () => {
    let elevated = false;
    setOnStepUpRequired(async () => {
      elevated = true;
    });
    vi.stubGlobal('fetch', async () =>
      elevated
        ? answer(200, { auth_url: 'https://idp.example/consent' })
        : answer(403, { step_up_required: true }),
    );
    const popup = { closed: false } as Window;
    const open = vi.fn<() => Window | null>().mockReturnValueOnce(null).mockReturnValue(popup);
    vi.stubGlobal('open', open);

    const { findByRole, queryByRole } = render(ConnectionTestDialog);
    void connectionTest.show({
      ok: false,
      detail: 'token expired',
      isOAuth: true,
      provider: 'gmail',
      identityId: '7',
    });
    await fireEvent.click(await findByRole('button', { name: 'Re-authorize' }));

    const button = await findByRole('button', { name: 'Open the sign-in window' });
    expect(elevated).toBe(true);
    await fireEvent.click(button);
    expect(open).toHaveBeenLastCalledWith(
      'https://idp.example/consent',
      'herold-oauth',
      expect.any(String),
    );
    expect(queryByRole('button', { name: 'Open the sign-in window' })).toBeNull();
  });
});
