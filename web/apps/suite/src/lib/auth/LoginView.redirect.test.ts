/**
 * LoginView.svelte — the automatic redirect to the only OIDC provider
 * (REQ-AUTH-59): what the page shows and when it leaves.
 */

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, fireEvent, waitFor, screen } from '@testing-library/svelte';
import LoginView from './LoginView.svelte';
import { DECIDE_DEADLINE_MS, holdAutoRedirect, noteSignInAttempt } from './auto-redirect';

const { mockAuth, mockGet, mockPost } = vi.hoisted(() => ({
  mockAuth: {
    status: 'unauthenticated' as const,
    needsStepUp: false,
    errorMessage: null as string | null,
    forcedLoginReason: null as 'expired' | 'revoked' | null,
    login: vi.fn(),
    resume: vi.fn(),
  },
  mockGet: vi.fn(),
  mockPost: vi.fn(),
}));

vi.mock('./auth.svelte', () => ({ auth: mockAuth, registerAccountResetCallback: vi.fn() }));
vi.mock('../api/client', () => ({
  get: (...args: unknown[]) => mockGet(...args),
  post: (...args: unknown[]) => mockPost(...args),
}));
vi.mock('../i18n/i18n.svelte', () => ({
  t: (key: string, params?: Record<string, string>): string =>
    params ? `${key}:${Object.values(params).join(',')}` : key,
}));

const AUTH_URL = 'https://login.example/authorize?state=s';
const options = (n = 1, on = true) => ({
  items: Array.from({ length: n }, (_, i) => ({ id: `p${i}`, name: `p${i}` })),
  auto_redirect: on,
});

let assign: ReturnType<typeof vi.fn>;
let probe: ReturnType<typeof vi.fn>;

function stubPage(search = '', hash = '#/mail/thread/7'): void {
  vi.stubGlobal('location', { ...window.location, assign, search, pathname: '/', hash });
}

function formShown(container: HTMLElement): boolean {
  return container.querySelector('form') !== null;
}

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
  mockAuth.forcedLoginReason = null;
  mockAuth.resume.mockReset();
  mockGet.mockReset().mockResolvedValue(options());
  mockPost.mockReset().mockResolvedValue({ auth_url: AUTH_URL });
  assign = vi.fn();
  probe = vi.fn().mockResolvedValue(new Response('{}', { status: 401 }));
  vi.stubGlobal('fetch', probe);
  stubPage();
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('LoginView — automatic redirect', () => {
  it('leaves for the only provider without showing the form, and names the way out', async () => {
    const { container } = render(LoginView);
    expect(formShown(container)).toBe(false);
    await waitFor(() => expect(assign).toHaveBeenCalledWith(AUTH_URL));
    expect(formShown(container)).toBe(false);
    expect(mockPost).toHaveBeenCalledWith('/api/v1/auth/oidc/begin', {
      provider_id: 'p0',
      return_fragment: '#/mail/thread/7',
    });
    expect(screen.getByRole('link', { name: 'login.oidc.usePassword' })).toHaveAttribute(
      'href',
      '/?signin=password#/mail/thread/7',
    );
  });

  it('redirects again after the session expired', async () => {
    mockAuth.forcedLoginReason = 'expired';
    render(LoginView);
    await waitFor(() => expect(assign).toHaveBeenCalled());
  });

  it.each([
    ['the option is off', () => mockGet.mockResolvedValue(options(1, false))],
    ['two providers are offered', () => mockGet.mockResolvedValue(options(2))],
    ['no provider is offered', () => mockGet.mockResolvedValue(options(0))],
    ['the providers request fails', () => mockGet.mockRejectedValue(new Error('down'))],
    ['the user signed out', () => holdAutoRedirect()],
    ['the session was revoked', () => (mockAuth.forcedLoginReason = 'revoked')],
    ['a sign-in was just attempted', () => noteSignInAttempt()],
    ['the address is the password form', () => stubPage('?signin=password')],
    ['the provider sign-in failed', () => stubPage('?oidc_error=not_linked')],
  ])('shows the form when %s', async (_name, arrange) => {
    arrange();
    const { container } = render(LoginView);
    await waitFor(() => expect(formShown(container)).toBe(true));
    await new Promise((r) => setTimeout(r, 10));
    expect(assign).not.toHaveBeenCalled();
    expect(mockPost).not.toHaveBeenCalled();
  });

  it('learns from the server that the session was revoked and holds', async () => {
    probe.mockResolvedValue(
      new Response(JSON.stringify({ type: 'https://netzhansa.com/problems/session_revoked' }), {
        status: 401,
      }),
    );
    const first = render(LoginView);
    await waitFor(() => expect(formShown(first.container)).toBe(true));
    expect(assign).not.toHaveBeenCalled();
    expect(mockAuth.forcedLoginReason).toBe('revoked');

    // The page is reloaded: the reason is gone from memory, the hold is not.
    first.unmount();
    mockAuth.forcedLoginReason = null;
    probe.mockResolvedValue(new Response('{}', { status: 401 }));
    const again = render(LoginView);
    await waitFor(() => expect(formShown(again.container)).toBe(true));
    expect(assign).not.toHaveBeenCalled();
  });

  it('resumes the session instead of leaving when the cookie works', async () => {
    probe.mockResolvedValue(new Response('{}', { status: 200 }));
    render(LoginView);
    await waitFor(() => expect(mockAuth.resume).toHaveBeenCalled());
    expect(assign).not.toHaveBeenCalled();
  });

  it('shows the form with the error when the flow cannot start, also on reload', async () => {
    mockPost.mockRejectedValue(new Error('provider unavailable'));
    const first = render(LoginView);
    expect(await screen.findByRole('alert')).toHaveTextContent('provider unavailable');
    expect(formShown(first.container)).toBe(true);
    first.unmount();

    mockPost.mockClear();
    const again = render(LoginView);
    await waitFor(() => expect(formShown(again.container)).toBe(true));
    expect(mockPost).not.toHaveBeenCalled();
  });

  it.each(['providers', 'begin'])('shows the form in bounded time when %s hangs', async (which) => {
    vi.useFakeTimers();
    const never = new Promise(() => {});
    if (which === 'providers') mockGet.mockReturnValue(never);
    else mockPost.mockReturnValue(never);
    const { container } = render(LoginView);
    await vi.advanceTimersByTimeAsync(DECIDE_DEADLINE_MS - 100);
    expect(formShown(container)).toBe(false);
    await vi.advanceTimersByTimeAsync(200);
    expect(formShown(container)).toBe(true);
    expect(assign).not.toHaveBeenCalled();
  });

  it('does not leave once the deadline has passed', async () => {
    vi.useFakeTimers();
    let answer!: (v: unknown) => void;
    mockPost.mockReturnValue(new Promise((r) => (answer = r)));
    render(LoginView);
    await vi.advanceTimersByTimeAsync(DECIDE_DEADLINE_MS + 100);
    answer({ auth_url: AUTH_URL });
    await vi.advanceTimersByTimeAsync(10);
    expect(assign).not.toHaveBeenCalled();
  });

  it('returns to the form when the browser restores the page from its cache', async () => {
    const { container } = render(LoginView);
    await waitFor(() => expect(assign).toHaveBeenCalled());
    window.dispatchEvent(Object.assign(new Event('pageshow'), { persisted: true }));
    await waitFor(() => expect(formShown(container)).toBe(true));
    expect(screen.getByRole('button', { name: 'login.oidc.signInWith:p0' })).toBeEnabled();
  });

  it('lets a click on the provider button through after a sign-out, and releases the hold', async () => {
    holdAutoRedirect();
    render(LoginView);
    await fireEvent.click(await screen.findByRole('button', { name: 'login.oidc.signInWith:p0' }));
    await waitFor(() => expect(assign).toHaveBeenCalledWith(AUTH_URL));
    expect(window.localStorage.length).toBe(0);
  });
});
