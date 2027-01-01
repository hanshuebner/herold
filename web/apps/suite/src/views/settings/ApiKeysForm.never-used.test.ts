/**
 * A key that was never used says so; the server sends Go's zero time.
 */

import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, waitFor } from '@testing-library/svelte';
import ApiKeysForm from './ApiKeysForm.svelte';
import { i18n } from '../../lib/i18n/i18n.svelte';

vi.mock('../../lib/auth/auth.svelte', () => ({ auth: { principalId: '1' } }));
vi.mock('../../lib/api/client', () => ({
  get: vi.fn(async () => ({
    items: [
      {
        id: 1,
        label: 'fresh',
        created_at: '2026-05-01T10:00:00Z',
        last_used_at: '0001-01-01T00:00:00Z',
      },
    ],
  })),
  post: vi.fn(),
  del: vi.fn(),
  ApiError: class extends Error {},
}));

afterEach(() => {
  i18n.locale = 'en';
  cleanup();
});

describe('API key that was never used', () => {
  it.each([
    ['en', 'Last used: never'],
    ['de', 'Zuletzt verwendet: nie'],
  ] as const)('%s', async (locale, text) => {
    i18n.locale = locale;
    const { getByText, container } = render(ApiKeysForm);
    await waitFor(() => expect(getByText(text)).toBeInTheDocument());
    expect(container.textContent).not.toContain(' 1 00:');
  });
});
