/**
 * `/settings/external-accounts/<kind>/<id>` (re #602).
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen } from '@testing-library/svelte';

const mocks = vi.hoisted(() => ({
  get: vi.fn(),
  replace: vi.fn(),
  settingsPathFor: vi.fn(),
  parts: ['settings', 'external-accounts', 'smtp', 'a%2Fb'],
}));

vi.mock('../api/client', () => ({ get: mocks.get }));
vi.mock('../router/router.svelte', () => ({
  router: {
    get parts() {
      return mocks.parts;
    },
    replace: mocks.replace,
    navigate: vi.fn(),
  },
}));
vi.mock('./repair', () => ({ settingsPathFor: mocks.settingsPathFor }));

import ExternalAccountRoute from './ExternalAccountRoute.svelte';

beforeEach(() => {
  vi.clearAllMocks();
  mocks.get.mockResolvedValue({ items: [{ kind: 'smtp', id: 'a/b', state: 'refused' }] });
});

describe('ExternalAccountRoute', () => {
  it('replaces itself with the settings location of the account', async () => {
    mocks.settingsPathFor.mockResolvedValue('/settings/identities/a%2Fb?repair=smtp');
    render(ExternalAccountRoute);
    await vi.waitFor(() =>
      expect(mocks.replace).toHaveBeenCalledWith('/settings/identities/a%2Fb?repair=smtp'),
    );
  });

  it('says so for an account that is not listed', async () => {
    mocks.get.mockResolvedValue({ items: [] });
    render(ExternalAccountRoute);
    expect(await screen.findByTestId('external-account-missing')).toHaveTextContent(
      'This external account was not found.',
    );
    expect(mocks.replace).not.toHaveBeenCalled();
  });

  it('shows a failed load', async () => {
    mocks.get.mockRejectedValue(new Error('offline'));
    render(ExternalAccountRoute);
    expect(await screen.findByRole('alert')).toHaveTextContent('offline');
  });
});
