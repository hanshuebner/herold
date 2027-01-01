/**
 * The elevation lock (re #106) keeps the views mounted but hidden and out of
 * reach, and activity moves the deadline as the server moves it (re #628).
 */

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { createRawSnippet, tick } from 'svelte';
import { auth } from './auth.svelte';
import AuthGate from './AuthGate.svelte';

vi.mock('./AdminStepUpModal.svelte', () => ({ default: () => {} }));
vi.mock('../../views/LoginView.svelte', () => ({ default: () => {} }));
vi.mock('../router/router.svelte', () => ({
  router: { current: '/dashboard', replace: vi.fn(), navigate: vi.fn() },
}));

const children = createRawSnippet(() => ({ render: () => '<input data-testid="edit" />' }));

let account = 1;
let deadline = 0;
let calls: string[] = [];

function answer(body: unknown): Response {
  return new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date('2030-01-01T00:00:00Z'));
  account = 1;
  deadline = Date.now() + 600_000;
  calls = [];
  vi.stubGlobal('fetch', async (url: string) => {
    calls.push(url);
    return answer({
      principal_id: account,
      email: 'a@example.local',
      scopes: ['admin'],
      roles: ['admin'],
      elevation_expires_at: new Date(deadline).toISOString(),
    });
  });
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  document.body.innerHTML = '';
});

async function enter() {
  auth.status = 'idle';
  auth.entered = false;
  auth.principal = null;
  const view = render(AuthGate, { props: { children } });
  await vi.advanceTimersByTimeAsync(0);
  expect(auth.status).toBe('ready');
  const input = view.getByTestId('edit') as HTMLInputElement;
  input.value = 'unsaved';
  return { auth, input, ...view };
}

describe('elevation lock', () => {
  it('hides the kept views and portalled content, and gives them back', async () => {
    const { auth, input, queryByTestId } = await enter();
    const portal = document.body.appendChild(document.createElement('div'));
    input.focus();

    auth.status = 'step_up_pending';
    await tick();
    const views = input.closest('.views') as HTMLElement;
    expect(queryByTestId('edit')).toBe(input);
    expect(views.inert).toBe(true);
    expect(views.getAttribute('aria-hidden')).toBe('true');
    expect(portal.inert).toBe(true);
    expect(portal.hasAttribute('data-app-hidden')).toBe(true);

    await auth.afterStepUp();
    await tick();
    expect(auth.status).toBe('ready');
    expect(queryByTestId('edit')).toBe(input);
    expect(input.value).toBe('unsaved');
    expect(views.inert).toBe(false);
    expect(portal.inert).toBe(false);
    await vi.advanceTimersByTimeAsync(0);
    expect(document.activeElement).toBe(input);
  });

  it('discards the views when another account confirms', async () => {
    const { auth, queryByTestId } = await enter();
    auth.status = 'step_up_pending';
    await tick();
    account = 2;
    await auth.afterStepUp();
    await tick();
    expect(auth.status).toBe('ready');
    expect((queryByTestId('edit') as HTMLInputElement).value).toBe('');
  });

  it('discards the views when the session ends', async () => {
    const { auth, queryByTestId } = await enter();
    auth.status = 'step_up_pending';
    await tick();
    auth.handleUnauthorized();
    await tick();
    expect(queryByTestId('edit')).toBeNull();
  });

  it('does not lock someone who is working', async () => {
    const { auth } = await enter();
    await vi.advanceTimersByTimeAsync(500_000);
    deadline = Date.now() + 600_000;
    calls = [];
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'a' }));
    await vi.advanceTimersByTimeAsync(0);
    expect(calls).toEqual(['/api/v1/server/status', '/api/v1/auth/me']);
    await vi.advanceTimersByTimeAsync(300_000);
    expect(auth.status).toBe('ready');
  });

  it('follows a deadline another tab moved, and locks when it did not move', async () => {
    const { auth } = await enter();
    deadline += 600_000;
    await vi.advanceTimersByTimeAsync(700_000);
    expect(auth.status).toBe('ready');
    await vi.advanceTimersByTimeAsync(600_000);
    expect(auth.status).toBe('step_up_pending');
    expect(auth.locked).toBe(true);
  });

  it('counts keys and clicks as use, not the pointer or the wheel', async () => {
    // Later than any activity the other tests reported.
    vi.setSystemTime(new Date('2031-01-01T00:00:00Z'));
    deadline = Date.now() + 600_000;
    await enter();
    await vi.advanceTimersByTimeAsync(100_000);
    calls = [];
    for (const type of ['wheel', 'pointermove', 'mousemove', 'scroll']) {
      document.dispatchEvent(new Event(type, { bubbles: true }));
    }
    await vi.advanceTimersByTimeAsync(0);
    expect(calls).toEqual([]);
    document.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    await vi.advanceTimersByTimeAsync(0);
    expect(calls[0]).toBe('/api/v1/server/status');
  });
});
