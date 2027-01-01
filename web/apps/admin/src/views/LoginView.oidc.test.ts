/**
 * Provider sign-in on the admin sign-in page (re #628).
 */

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, waitFor } from '@testing-library/svelte';
import { holdAutoRedirect } from '@herold/design-system/signin';
import { adminSignInTarget, noteAdminReturn } from '@herold/design-system/admin-return';
import LoginView from './LoginView.svelte';
import { i18n } from '../lib/i18n/i18n.svelte';

vi.mock('../lib/auth/auth.svelte', () => ({
  auth: { errorMessage: null, login: vi.fn(), bootstrap: vi.fn() },
}));

const calls: Array<{ url: string; body: unknown }> = [];
let autoRedirect = false;
const assign = vi.fn();

function answer(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

beforeEach(() => {
  calls.length = 0;
  autoRedirect = false;
  assign.mockReset();
  window.localStorage.clear();
  window.sessionStorage.clear();
  window.history.replaceState(null, '', '/admin/#/domains');
  vi.spyOn(window.location, 'assign').mockImplementation(assign);
  vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
    calls.push({ url, body: init?.body ? JSON.parse(init.body as string) : null });
    if (url === '/api/v1/auth/oidc/providers') {
      return answer({ items: [{ id: 'pocket', name: 'Pocket ID' }], auto_redirect: autoRedirect });
    }
    if (url === '/api/v1/auth/me') return answer({}, 401);
    return answer({ auth_url: 'https://idp.example/a' });
  });
});

afterEach(() => {
  i18n.locale = 'en';
  vi.unstubAllGlobals();
  cleanup();
});

describe('admin sign-in page with a provider', () => {
  it('offers the provider with the focus and returns to the asked page', async () => {
    i18n.locale = 'de';
    const { findByRole } = render(LoginView);
    const button = await findByRole('button', { name: 'Mit Pocket ID anmelden' });
    await waitFor(() => expect(document.activeElement).toBe(button));
    await fireEvent.click(button);
    await waitFor(() => expect(assign).toHaveBeenCalledWith('https://idp.example/a'));
    expect(calls.at(-1)!.body).toEqual({ provider_id: 'pocket', return_fragment: '#/admin-signin' });
    expect(adminSignInTarget({ search: '', hash: '#/admin-signin' })).toBe('/admin/#/domains');
  });

  it('redirects by itself when the operator asks for it', async () => {
    autoRedirect = true;
    render(LoginView);
    await waitFor(() => expect(assign).toHaveBeenCalledWith('https://idp.example/a'));
  });

  it.each([
    ['at the password address', () => window.history.replaceState(null, '', '/admin/?signin=password')],
    ['after a sign-out', () => holdAutoRedirect()],
    ['after an error', () => window.history.replaceState(null, '', '/admin/?oidc_error=not_linked')],
  ])('shows the form %s', async (_name, arrange) => {
    autoRedirect = true;
    arrange();
    const { findByRole } = render(LoginView);
    await findByRole('button', { name: 'Sign in with Pocket ID' });
    expect(assign).not.toHaveBeenCalled();
  });
});

describe('the landing of an admin sign-in', () => {
  it('leaves ordinary suite addresses alone', () => {
    noteAdminReturn({ pathname: '/admin/', hash: '#/queue' });
    expect(adminSignInTarget({ search: '', hash: '#/mail' })).toBeNull();
  });

  it('carries a refusal back, with and without the fragment', () => {
    noteAdminReturn({ pathname: '/admin/', hash: '#/queue' });
    const target = '/admin/?oidc_error=cancelled#/queue';
    expect(adminSignInTarget({ search: '?oidc_error=cancelled', hash: '#/admin-signin' })).toBe(target);
    expect(adminSignInTarget({ search: '?oidc_error=cancelled', hash: '' })).toBe(target);
  });

  it('forgets an old note and never leaves the admin app', () => {
    noteAdminReturn({ pathname: '/admin/', hash: '#/queue' }, 0);
    expect(adminSignInTarget({ search: '?oidc_error=x', hash: '' })).toBeNull();
    noteAdminReturn({ pathname: '//evil.example/', hash: '' });
    expect(adminSignInTarget({ search: '', hash: '#/admin-signin' })).toBe('/admin/');
  });
});
