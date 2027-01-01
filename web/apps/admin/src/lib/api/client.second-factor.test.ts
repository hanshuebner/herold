/** A change that would take an admin's second factor is explained (re #628). */

import { afterEach, describe, expect, it, vi } from 'vitest';
import { apiDelete, apiPatch } from './client';
import { i18n } from '../i18n/i18n.svelte';

afterEach(() => {
  i18n.locale = 'en';
  vi.unstubAllGlobals();
});

const refused = () =>
  vi.stubGlobal(
    'fetch',
    async () =>
      new Response(
        JSON.stringify({
          type: 'https://netzhansa.com/problems/admin_second_factor_required',
          title: 'an admin would be left without a second factor',
          detail: 'Refused: a@example.local, b@example.local would have neither ...',
          accounts: [
            { id: 1, email: 'a@example.local' },
            { id: 2, email: 'b@example.local' },
          ],
        }),
        { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
      ),
  );

describe('admin_second_factor_required', () => {
  it('names the accounts and what to do, in German', async () => {
    i18n.locale = 'de';
    refused();
    const res = await apiPatch('/api/v1/oidc/providers/p', { second_factor: false });
    expect(res.errorMessage).toContain('a@example.local, b@example.local');
    expect(res.errorMessage).toContain('TOTP ein');
  });

  it('asks for a linked provider when TOTP is switched off', async () => {
    refused();
    const res = await apiDelete('/api/v1/principals/1/totp', { current_password: 'x' });
    expect(res.errorMessage).toContain('First link a sign-in provider');
  });
});
