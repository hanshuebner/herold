/**
 * The settings page of a separated identity (re #636).
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen } from '@testing-library/svelte';

const mocks = vi.hoisted(() => ({
  entries: [] as Array<Record<string, unknown>>,
  refreshSession: vi.fn(async () => {}),
  refresh: vi.fn(async () => {}),
  forIdentity: vi.fn(),
}));

vi.mock('../../lib/mail/sub-accounts.svelte', () => ({
  subAccounts: {
    status: 'ready',
    errorMessage: null,
    find: (id: string) => mocks.entries.find((e) => e.accountId === id) ?? null,
    load: vi.fn(async () => {}),
    refresh: mocks.refresh,
  },
}));
vi.mock('../../lib/auth/auth.svelte', () => ({
  auth: { refreshSession: mocks.refreshSession },
}));
vi.mock('../../lib/auth/capabilities', () => ({
  hasExternalSubmission: () => false,
  hasIMAPImport: () => true,
}));
vi.mock('../../lib/external-accounts/repair', () => ({ REPAIR_PARAM: 'repair' }));
vi.mock('../../lib/identities/identity-submission.svelte', () => ({
  submissionStore: { forIdentity: () => ({ data: null }) },
}));
vi.mock('../../lib/jmap/imap-import-store.svelte', () => ({
  imapImportStore: { forIdentity: mocks.forIdentity },
}));
vi.mock('../../lib/router/router.svelte', () => ({
  router: { getParam: () => null, navigate: vi.fn(), replace: vi.fn(), current: '' },
}));
vi.mock('./IdentityImportSection.svelte', () => ({ default: () => {} }));
vi.mock('./IdentitySubmissionSection.svelte', () => ({ default: () => {} }));

import SubAccountSettingsPage from './SubAccountSettingsPage.svelte';

beforeEach(() => {
  vi.clearAllMocks();
  mocks.entries = [];
  mocks.forIdentity.mockReturnValue({ account: null, load: vi.fn(), refresh: vi.fn() });
});

describe('SubAccountSettingsPage', () => {
  it('names the account and loads its import under the sub-account id', () => {
    mocks.entries = [
      {
        accountId: 'sub1',
        name: 'club@example.com',
        identity: { id: '99', email: 'club@example.com', verifiedAt: '2026-01-01T00:00:00Z' },
        mailboxes: [],
        loadStatus: 'ready',
      },
    ];
    render(SubAccountSettingsPage, { accountId: 'sub1' });
    expect(screen.getByRole('heading', { name: 'club@example.com' })).toBeInTheDocument();
    expect(mocks.forIdentity).toHaveBeenCalledWith('99', 'sub1');
    expect(mocks.refreshSession).not.toHaveBeenCalled();
  });

  it('looks in a fresh session before saying the account is unknown', async () => {
    render(SubAccountSettingsPage, { accountId: 'nope' });
    expect(await screen.findByTestId('sub-account-missing')).toBeInTheDocument();
    expect(mocks.refreshSession).toHaveBeenCalledTimes(1);
    expect(mocks.refresh).toHaveBeenCalledTimes(1);
  });
});
