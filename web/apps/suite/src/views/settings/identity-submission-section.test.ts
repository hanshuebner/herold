/**
 * IdentitySubmissionSection.svelte component tests.
 *
 * REQ-MAIL-SUBMIT-01..03: toggle, OAuth buttons, manual entry probe failure.
 * re #73: OAuth buttons gated on available_oauth_providers from the server.
 * re #74: foreign-domain identities force external submission; local-server
 *         option is not offered.
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/svelte';

// ── Mock dependencies ─────────────────────────────────────────────────────

vi.mock('../../lib/api/identity-submission', () => ({
  getSubmission: vi.fn(async () => ({
    configured: false,
    available_oauth_providers: [],
    domain_authoritative: true,
  })),
  putSubmission: vi.fn(async () => undefined),
  deleteSubmission: vi.fn(async () => undefined),
  startOAuth: vi.fn(async () => undefined),
  testSubmission: vi.fn(async () => ({ ok: true, detail: 'message queued' })),
}));

vi.mock('../../lib/identities/identity-submission.svelte', () => {
  const mockHandle = {
    status: 'ready',
    data: {
      configured: false,
      available_oauth_providers: [] as string[],
      domain_authoritative: true,
    },
    error: null,
    load: vi.fn(async () => undefined),
    refresh: vi.fn(async () => undefined),
  };
  return {
    submissionStore: {
      forIdentity: vi.fn(() => mockHandle),
      evict: vi.fn(),
    },
    _mockHandle: mockHandle,
  };
});

vi.mock('../../lib/dialog/confirm.svelte', () => ({
  confirm: {
    ask: vi.fn(async () => true),
  },
}));

vi.mock('../../lib/dialog/connection-test.svelte', () => ({
  connectionTest: {
    show: vi.fn(async () => undefined),
    close: vi.fn(),
    pending: null,
  },
}));

vi.mock('../../lib/toast/toast.svelte', () => ({
  toast: {
    show: vi.fn(),
    dismiss: vi.fn(),
    current: null,
  },
}));

vi.mock('../../lib/auth/auth.svelte', () => ({
  auth: {
    session: {
      username: 'alice@example.local',
    },
    status: 'ready',
  },
}));

const { deleteSubmission, startOAuth, putSubmission, testSubmission } = await import('../../lib/api/identity-submission');
const { connectionTest } = await import('../../lib/dialog/connection-test.svelte') as unknown as {
  connectionTest: { show: ReturnType<typeof vi.fn>; close: ReturnType<typeof vi.fn>; pending: null }
};
const submissionModule = await import('../../lib/identities/identity-submission.svelte') as unknown as {
  submissionStore: { forIdentity: ReturnType<typeof vi.fn>; evict: ReturnType<typeof vi.fn> };
  _mockHandle: {
    status: string;
    data: {
      configured: boolean;
      state?: string;
      submit_host?: string;
      submit_port?: number;
      submit_security?: string;
      submit_auth_method?: string;
      available_oauth_providers: string[];
      domain_authoritative: boolean;
    };
    error: string | null;
    load: ReturnType<typeof vi.fn>;
    refresh: ReturnType<typeof vi.fn>;
  };
};
const { submissionStore, _mockHandle } = submissionModule;

// Minimal Identity fixture.
const IDENTITY = {
  id: 'ident-1',
  name: 'Alice',
  email: 'alice@example.com',
  replyTo: null,
  bcc: null,
  textSignature: '',
  htmlSignature: '',
  mayDelete: false,
};

// ── Component import (after mocks) ────────────────────────────────────────

import IdentitySubmissionSection from './IdentitySubmissionSection.svelte';
import { confirm } from '../../lib/dialog/confirm.svelte';

describe('IdentitySubmissionSection', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    // Reset mock handle to unconfigured default with no OAuth providers and
    // authoritative domain.
    _mockHandle.status = 'ready';
    _mockHandle.data = {
      configured: false,
      available_oauth_providers: [],
      domain_authoritative: true,
    };
    _mockHandle.error = null;
  });

  it('renders the toggle radio group for an authoritative domain', async () => {
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    expect(screen.getByText('Use this server')).toBeInTheDocument();
    expect(screen.getByText('Use an external SMTP server')).toBeInTheDocument();
  });

  it('does not show the external panel when "Use this server" is selected', () => {
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // When unconfigured and "Use this server" is selected, the
    // manual-entry fields and OAuth buttons should not be visible.
    expect(screen.queryByLabelText('Host')).not.toBeInTheDocument();
    expect(screen.queryByText('Sign in with Google')).not.toBeInTheDocument();
  });

  it('reveals the external panel when the toggle is switched', async () => {
    // Give the server both OAuth providers so we can verify button rendering.
    _mockHandle.data.available_oauth_providers = ['gmail', 'm365'];

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    // Host field and OAuth buttons now visible.
    expect(screen.getByText('Sign in with Google')).toBeInTheDocument();
    expect(screen.getByText('Sign in with Microsoft')).toBeInTheDocument();
  });

  // ── #73: OAuth button gating ─────────────────────────────────────────────

  it('#73: when available_oauth_providers is empty, no OAuth buttons are shown', async () => {
    // Default mock data has available_oauth_providers = [].
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    expect(screen.queryByText('Sign in with Google')).not.toBeInTheDocument();
    expect(screen.queryByText('Sign in with Microsoft')).not.toBeInTheDocument();
  });

  it('#73: when available_oauth_providers is ["gmail"], only Google button is shown', async () => {
    _mockHandle.data.available_oauth_providers = ['gmail'];

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    expect(screen.getByText('Sign in with Google')).toBeInTheDocument();
    expect(screen.queryByText('Sign in with Microsoft')).not.toBeInTheDocument();
  });

  it('#73: when available_oauth_providers is ["m365"], only Microsoft button is shown', async () => {
    _mockHandle.data.available_oauth_providers = ['m365'];

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    expect(screen.queryByText('Sign in with Google')).not.toBeInTheDocument();
    expect(screen.getByText('Sign in with Microsoft')).toBeInTheDocument();
  });

  it('#73: when available_oauth_providers has both providers, both buttons are shown', async () => {
    _mockHandle.data.available_oauth_providers = ['gmail', 'm365'];

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    expect(screen.getByText('Sign in with Google')).toBeInTheDocument();
    expect(screen.getByText('Sign in with Microsoft')).toBeInTheDocument();
  });

  it('#73: clicking the Google button calls startOAuth with gmail', async () => {
    _mockHandle.data.available_oauth_providers = ['gmail'];

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    const gmailBtn = screen.getByText('Sign in with Google');
    await fireEvent.click(gmailBtn);

    expect(startOAuth).toHaveBeenCalledWith('ident-1', 'gmail');
  });

  it('#73: clicking the Microsoft button calls startOAuth with m365', async () => {
    _mockHandle.data.available_oauth_providers = ['m365'];

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    const msBtn = screen.getByText('Sign in with Microsoft');
    await fireEvent.click(msBtn);

    expect(startOAuth).toHaveBeenCalledWith('ident-1', 'm365');
  });

  // ── #125: oauthHint adapts to configured providers; no "one click" claim ────

  it('#125: when only gmail is configured, shows the Google hint and not the Microsoft hint', async () => {
    _mockHandle.data.available_oauth_providers = ['gmail'];

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    // Google hint must be visible.
    expect(screen.getByText(/hosted on Google/)).toBeInTheDocument();
    // Microsoft hint must be absent.
    expect(screen.queryByText(/hosted on Microsoft/)).not.toBeInTheDocument();
    // The old "one click" claim must not appear anywhere.
    expect(screen.queryByText(/one click/i)).not.toBeInTheDocument();
  });

  it('#125: when only m365 is configured, shows the Microsoft hint and not the Google hint', async () => {
    _mockHandle.data.available_oauth_providers = ['m365'];

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    // Microsoft hint must be visible.
    expect(screen.getByText(/hosted on Microsoft/)).toBeInTheDocument();
    // Google hint must be absent.
    expect(screen.queryByText(/hosted on Google/)).not.toBeInTheDocument();
    // No "one click" claim.
    expect(screen.queryByText(/one click/i)).not.toBeInTheDocument();
  });

  it('#125: when both gmail and m365 are configured, shows both hints in one paragraph', async () => {
    _mockHandle.data.available_oauth_providers = ['gmail', 'm365'];

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    // Both hints must appear.
    expect(screen.getByText(/hosted on Google/)).toBeInTheDocument();
    expect(screen.getByText(/hosted on Microsoft/)).toBeInTheDocument();
    // No "one click" claim.
    expect(screen.queryByText(/one click/i)).not.toBeInTheDocument();
  });

  it('#125: when only an unknown provider is configured, no oauth-hint paragraph is shown', async () => {
    _mockHandle.data.available_oauth_providers = ['fakeidp'];

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    // No hint paragraph for an unknown provider id.
    expect(document.querySelector('.oauth-hint')).not.toBeInTheDocument();
    // The OAuth button for the unknown provider is still present.
    expect(screen.getByText('fakeidp')).toBeInTheDocument();
  });

  // ── #74: foreign-domain gating ───────────────────────────────────────────

  it('#74: when domain_authoritative is false, "Use this server" radio is not shown', async () => {
    _mockHandle.data.domain_authoritative = false;

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    expect(screen.queryByText('Use this server')).not.toBeInTheDocument();
    expect(screen.queryByRole('radiogroup')).not.toBeInTheDocument();
  });

  it('#74: when domain_authoritative is false, no explanatory notice is shown', async () => {
    _mockHandle.data.domain_authoritative = false;

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // No role="note" element — the DKIM/DMARC notice was removed (re #74 comment 911).
    expect(screen.queryByRole('note')).not.toBeInTheDocument();
    // No DKIM text anywhere.
    expect(screen.queryByText(/DKIM/)).not.toBeInTheDocument();
  });

  it('#74: when domain_authoritative is false, the external panel is shown directly', async () => {
    _mockHandle.data.domain_authoritative = false;

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // The manual entry host field should be visible without clicking a radio.
    expect(screen.getByPlaceholderText('smtp.gmail.com')).toBeInTheDocument();
  });

  it('#74: when domain_authoritative is false and OAuth providers are available, OAuth buttons show', async () => {
    _mockHandle.data.domain_authoritative = false;
    _mockHandle.data.available_oauth_providers = ['gmail'];

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // OAuth button should be visible immediately (external panel is forced open).
    expect(screen.getByText('Sign in with Google')).toBeInTheDocument();
  });

  it('#74: when domain_authoritative is true, "Use this server" remains the default', async () => {
    // Default mock data has domain_authoritative: true.
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // "Use this server" radio should be checked.
    const radios = screen.getAllByRole('radio');
    expect(radios[0]).toBeChecked();
    expect(radios[1]).not.toBeChecked();

    // No foreign domain notice.
    expect(screen.queryByRole('note')).not.toBeInTheDocument();
  });

  // ── Username (auth_user) field (re #118) ─────────────────────────────────

  it('#118: username field is present when external panel is open', async () => {
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    expect(screen.getByLabelText('Username')).toBeInTheDocument();
  });

  it('#118: username field defaults to the identity email', async () => {
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    const usernameInput = screen.getByLabelText('Username') as HTMLInputElement;
    expect(usernameInput.value).toBe(IDENTITY.email);
  });

  it('#118: username value is sent as auth_user in the PUT body', async () => {
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    const hostInput = screen.getByPlaceholderText('smtp.gmail.com');
    await fireEvent.input(hostInput, { target: { value: 'smtp.example.com' } });

    const usernameInput = screen.getByLabelText('Username');
    await fireEvent.input(usernameInput, { target: { value: 'custom@provider.com' } });

    const saveBtn = screen.getByRole('button', { name: 'Save and test connection' });
    await fireEvent.click(saveBtn);

    expect(putSubmission).toHaveBeenCalledWith('ident-1', expect.objectContaining({
      auth_user: 'custom@provider.com',
    }));
  });

  it('#118: auth_user defaults to identity email when username field is not changed', async () => {
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    const hostInput = screen.getByPlaceholderText('smtp.gmail.com');
    await fireEvent.input(hostInput, { target: { value: 'smtp.example.com' } });

    const saveBtn = screen.getByRole('button', { name: 'Save and test connection' });
    await fireEvent.click(saveBtn);

    expect(putSubmission).toHaveBeenCalledWith('ident-1', expect.objectContaining({
      auth_user: IDENTITY.email,
    }));
  });

  // ── Manual form and probe failure ────────────────────────────────────────

  it('submitting password mode issues correct PUT body shape', async () => {
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    // Fill in fields.
    const hostInput = screen.getByPlaceholderText('smtp.gmail.com');
    await fireEvent.input(hostInput, { target: { value: 'smtp.example.com' } });

    // Submit the form.
    const saveBtn = screen.getByRole('button', { name: 'Save and test connection' });
    await fireEvent.click(saveBtn);

    expect(putSubmission).toHaveBeenCalledWith('ident-1', expect.objectContaining({
      submit_auth_method: 'password',
      submit_host: 'smtp.example.com',
    }));
  });

  it('422 probe failure renders inline error without closing', async () => {
    // Make putSubmission throw a 422 ApiError.
    const { ApiError } = await import('../../lib/api/client');
    vi.mocked(putSubmission).mockRejectedValueOnce(
      new ApiError(422, 'probe failed', {
        type: 'external_submission_probe_failed',
        category: 'auth-failed',
        diagnostic: '535 Bad credentials',
      }),
    );

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    const hostInput = screen.getByPlaceholderText('smtp.gmail.com');
    await fireEvent.input(hostInput, { target: { value: 'smtp.example.com' } });

    const saveBtn = screen.getByRole('button', { name: 'Save and test connection' });
    await fireEvent.click(saveBtn);

    // The inline error should be visible.
    expect(screen.getByRole('alert')).toBeInTheDocument();
    expect(screen.getByRole('alert').textContent).toContain('535 Bad credentials');

    // The form should still be present (dialog did not close).
    expect(screen.getByText('Save and test connection')).toBeInTheDocument();
  });

  it('cancel after probe failure does not call DELETE', async () => {
    const { ApiError } = await import('../../lib/api/client');
    const { deleteSubmission } = await import('../../lib/api/identity-submission');

    vi.mocked(putSubmission).mockRejectedValueOnce(
      new ApiError(422, 'probe failed', {
        type: 'external_submission_probe_failed',
        category: 'unreachable',
        diagnostic: 'connection refused',
      }),
    );

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    const hostInput = screen.getByPlaceholderText('smtp.gmail.com');
    await fireEvent.input(hostInput, { target: { value: 'smtp.example.com' } });

    const saveBtn = screen.getByRole('button', { name: 'Save and test connection' });
    await fireEvent.click(saveBtn);

    // Toggle back to "Use this server" (effectively cancelling).
    const localRadio = screen.getAllByRole('radio')[0]!;
    await fireEvent.click(localRadio);

    // DELETE should not have been called (no row was created on probe failure).
    expect(deleteSubmission).not.toHaveBeenCalled();
  });

  it('OAuth 503 error shows inline error without navigating', async () => {
    const { ApiError } = await import('../../lib/api/client');
    vi.mocked(startOAuth).mockRejectedValueOnce(
      new ApiError(503, 'oauth_provider_not_configured', {
        message: 'Gmail OAuth not configured',
      }),
    );

    _mockHandle.data.available_oauth_providers = ['gmail'];

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    const gmailBtn = screen.getByText('Sign in with Google');
    await fireEvent.click(gmailBtn);

    // Inline error should appear.
    const alerts = screen.queryAllByRole('alert');
    const hasProviderError = alerts.some((a) => a.textContent?.includes('not configured'));
    expect(hasProviderError).toBe(true);
  });

  // ── OAuth2-configured state (re #105) ─────────────────────────────────────

  // ── #121: OAuth button gating on isConfigured, not isOAuthConfigured ────────

  it('#121: hides OAuth sign-in buttons when submission is already configured with password auth', async () => {
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.example.com',
      submit_port: 587,
      submit_security: 'starttls',
      submit_auth_method: 'password',
      state: 'ok',
      available_oauth_providers: ['gmail', 'm365'],
      domain_authoritative: false, // forces external panel open
    };

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // Even though providers are available, the identity is already configured
    // with password auth, so the OAuth sign-in buttons must NOT appear.
    expect(screen.queryByText('Sign in with Google')).not.toBeInTheDocument();
    expect(screen.queryByText('Sign in with Microsoft')).not.toBeInTheDocument();
  });

  it('#121: hides OAuth sign-in buttons when submission is configured with password auth on authoritative domain', async () => {
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.example.com',
      submit_port: 587,
      submit_security: 'starttls',
      submit_auth_method: 'password',
      state: 'ok',
      available_oauth_providers: ['gmail'],
      domain_authoritative: true,
    };

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // The "Use an external SMTP server" radio is the active one (configured=true
    // seeds useExternal=true); the OAuth button must still be suppressed.
    expect(screen.queryByText('Sign in with Google')).not.toBeInTheDocument();
  });

  it('hides OAuth sign-in buttons when submission is already configured with oauth2', async () => {
    // Simulate an existing oauth2 submission for smtp.gmail.com.
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.gmail.com',
      submit_port: 465,
      submit_security: 'implicit_tls',
      submit_auth_method: 'oauth2',
      state: 'ok',
      available_oauth_providers: ['gmail'],
      domain_authoritative: false, // external domain forces external mode
    };

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // The OAuth "Sign in with Google" button must NOT appear when oauth2 is
    // already configured — it is only shown for initial setup (re #105).
    expect(screen.queryByText('Sign in with Google')).not.toBeInTheDocument();
  });

  it('shows "Test connection" button when submission is already configured with oauth2 and provider is known', async () => {
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.gmail.com',
      submit_port: 465,
      submit_security: 'implicit_tls',
      submit_auth_method: 'oauth2',
      state: 'ok',
      available_oauth_providers: ['gmail'],
      domain_authoritative: false,
    };

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // A "Test connection" button must appear to re-run the OAuth flow (re #105).
    expect(screen.getByText('Test connection')).toBeInTheDocument();
    // The disabled "Save and test connection" submit button must NOT appear.
    expect(screen.queryByText('Save and test connection')).not.toBeInTheDocument();
  });

  it('runs a silent probe and shows the result modal when "Test connection" is clicked for an oauth2-configured submission (re #131)', async () => {
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.gmail.com',
      submit_port: 465,
      submit_security: 'implicit_tls',
      submit_auth_method: 'oauth2',
      state: 'ok',
      available_oauth_providers: ['gmail'],
      domain_authoritative: false,
    };

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const testBtn = screen.getByText('Test connection');
    await fireEvent.click(testBtn);

    // The new flow calls testSubmission (silent probe) and shows the
    // connection test modal, instead of triggering a full-page OAuth
    // redirect via startOAuth.
    await vi.waitFor(() => {
      expect(vi.mocked(testSubmission)).toHaveBeenCalledWith(IDENTITY.id);
      expect(vi.mocked(connectionTest.show)).toHaveBeenCalledWith(
        expect.objectContaining({
          ok: true,
          isOAuth: true,
          provider: 'gmail',
          identityId: IDENTITY.id,
        }),
      );
    });
    // startOAuth must NOT be called (no full-page redirect).
    expect(vi.mocked(startOAuth)).not.toHaveBeenCalled();
  });

  // ── On-demand SMTP probe button (re #113, re #115) ─────────────────────────

  it('shows "Send test message" button when submission is configured (password)', async () => {
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.example.com',
      submit_port: 587,
      submit_security: 'starttls',
      submit_auth_method: 'password',
      state: 'ok',
      available_oauth_providers: [],
      domain_authoritative: true,
    };

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    expect(screen.getByText('Send test message')).toBeInTheDocument();
  });

  it('shows "Send test message" button when submission is oauth2-configured', async () => {
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.gmail.com',
      submit_port: 465,
      submit_security: 'implicit_tls',
      submit_auth_method: 'oauth2',
      state: 'ok',
      available_oauth_providers: ['gmail'],
      domain_authoritative: false,
    };

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // Both "Send test message" (SMTP probe) and "Test connection" (OAuth re-auth)
    // must be visible — they are distinct buttons.
    expect(screen.getByText('Send test message')).toBeInTheDocument();
    expect(screen.getByText('Test connection')).toBeInTheDocument();
  });

  it('does not show "Send test message" button when submission is not configured', async () => {
    // Default mock: configured: false.
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // Toggle to external panel.
    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    expect(screen.queryByText('Send test message')).not.toBeInTheDocument();
  });

  it('clicking "Send test message" shows inline prompt before sending', async () => {
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.example.com',
      submit_port: 587,
      submit_security: 'starttls',
      submit_auth_method: 'password',
      state: 'ok',
      available_oauth_providers: [],
      domain_authoritative: true,
    };

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const btn = screen.getByText('Send test message');
    await fireEvent.click(btn);

    // Prompt is shown with the recipient input pre-filled with the user's
    // primary email (from mocked auth.session.username = 'alice@example.local').
    const recipientInput = screen.getByLabelText('Recipient address') as HTMLInputElement;
    expect(recipientInput).toBeInTheDocument();
    expect(recipientInput.value).toBe('alice@example.local');

    // testSubmission must NOT have been called yet (prompt is still open).
    expect(vi.mocked(testSubmission)).not.toHaveBeenCalled();
  });

  it('clicking "Send test message" calls testSubmission with recipient and shows success result', async () => {
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.example.com',
      submit_port: 587,
      submit_security: 'starttls',
      submit_auth_method: 'password',
      state: 'ok',
      available_oauth_providers: [],
      domain_authoritative: true,
    };

    vi.mocked(testSubmission).mockResolvedValueOnce({
      ok: true,
      detail: 'message queued',
    });

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // Step 1: click the button to open the prompt.
    const btn = screen.getByText('Send test message');
    await fireEvent.click(btn);

    // Step 2: confirm by clicking the "Send" button in the prompt.
    const sendBtn = screen.getByRole('button', { name: 'Send' });
    await fireEvent.click(sendBtn);

    // testSubmission is called with the identity id and the recipient.
    await vi.waitFor(() => {
      expect(vi.mocked(testSubmission)).toHaveBeenCalledWith(
        IDENTITY.id,
        { to: 'alice@example.local' },
      );
    });

    // Success message renders inline with the recipient address.
    await vi.waitFor(() => {
      const status = screen.queryByRole('status');
      expect(status).toBeTruthy();
      expect(status!.textContent).toContain('alice@example.local');
    });
  });

  it('clicking "Send test message" shows failure result with diagnostic detail', async () => {
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.example.com',
      submit_port: 587,
      submit_security: 'starttls',
      submit_auth_method: 'password',
      state: 'ok',
      available_oauth_providers: [],
      domain_authoritative: true,
    };

    vi.mocked(testSubmission).mockResolvedValueOnce({
      ok: false,
      detail: '535 Authentication failed',
    });

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // Step 1: open the prompt.
    const btn = screen.getByText('Send test message');
    await fireEvent.click(btn);

    // Step 2: confirm send.
    const sendBtn = screen.getByRole('button', { name: 'Send' });
    await fireEvent.click(sendBtn);

    await vi.waitFor(() => {
      // There should be an alert that is the test-result failure (distinct from
      // any probeError alert which would say 'Authentication failed' without the
      // 'Connection failed:' prefix).
      const testFail = Array.from(document.querySelectorAll('[role=alert]')).find(
        (el) => el.textContent?.includes('Connection failed:'),
      );
      expect(testFail).toBeTruthy();
      expect(testFail!.textContent).toContain('535 Authentication failed');
    });
  });

  // ── #123: saveAndTestHint copy and updated toast (re #123) ─────────────────

  it('#123: saveAndTestHint paragraph is shown when the password save+test button is rendered', async () => {
    // External panel open, unconfigured — the "Save and test connection" submit
    // button is present and the hint must appear below the form-actions.
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    // The hint p.save-test-hint must be in the document.
    const hint = document.querySelector('.save-test-hint');
    expect(hint).toBeInTheDocument();
    // Content must mention that no message is delivered.
    expect(hint!.textContent).toContain('No message is delivered');
  });

  it('#123: saveAndTestHint paragraph is absent when the OAuth "Test connection" button replaces save+test', async () => {
    // oauth2 + known provider (gmail) → isOAuthConfigured=true,
    // oauthConfiguredProvider='gmail' → hint is suppressed.
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.gmail.com',
      submit_port: 465,
      submit_security: 'implicit_tls',
      submit_auth_method: 'oauth2',
      state: 'ok',
      available_oauth_providers: ['gmail'],
      domain_authoritative: false,
    };

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // The "Test connection" OAuth re-auth button is shown in place of save+test.
    expect(screen.getByText('Test connection')).toBeInTheDocument();
    expect(screen.queryByText('Save and test connection')).not.toBeInTheDocument();

    // The hint must NOT appear.
    const hint = document.querySelector('.save-test-hint');
    expect(hint).not.toBeInTheDocument();
  });

  it('#123: successful save shows updated toast confirming save and connection verification', async () => {
    const toastModule = (await import('../../lib/toast/toast.svelte')) as unknown as {
      toast: { show: ReturnType<typeof vi.fn>; dismiss: ReturnType<typeof vi.fn>; current: null };
    };
    const { toast } = toastModule;

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    const externalRadio = screen.getAllByRole('radio')[1]!;
    await fireEvent.click(externalRadio);

    const hostInput = screen.getByPlaceholderText('smtp.gmail.com');
    await fireEvent.input(hostInput, { target: { value: 'smtp.example.com' } });

    const saveBtn = screen.getByRole('button', { name: 'Save and test connection' });
    await fireEvent.click(saveBtn);

    await vi.waitFor(() => {
      expect(vi.mocked(toast.show)).toHaveBeenCalledWith(
        expect.objectContaining({
          message: 'External submission saved — connection verified.',
        }),
      );
    });
  });

  it('test result is cleared when the toggle is switched', async () => {
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.example.com',
      submit_port: 587,
      submit_security: 'starttls',
      submit_auth_method: 'password',
      state: 'ok',
      available_oauth_providers: [],
      domain_authoritative: true,
    };

    vi.mocked(testSubmission).mockResolvedValueOnce({
      ok: true,
      detail: 'ok',
    });

    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    // Open prompt, then confirm send.
    const btn = screen.getByText('Send test message');
    await fireEvent.click(btn);
    const sendBtn = screen.getByRole('button', { name: 'Send' });
    await fireEvent.click(sendBtn);

    await vi.waitFor(() => {
      expect(screen.queryByRole('status')).toBeTruthy();
    });

    // Toggle back to "Use this server".
    const localRadio = screen.getAllByRole('radio')[0]!;
    await fireEvent.click(localRadio);

    // The success status should be gone.
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
  });
});

describe('IdentitySubmissionSection stored password (re #605)', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    _mockHandle.status = 'ready';
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.example.com',
      submit_port: 587,
      submit_security: 'starttls',
      submit_auth_method: 'password',
      auth_user: 'stored@provider.example',
      available_oauth_providers: [],
      domain_authoritative: true,
    } as typeof _mockHandle.data;
    _mockHandle.error = null;
  });

  const save = () =>
    fireEvent.click(screen.getByRole('button', { name: 'Save and test connection' }));

  it('sends the stored user name and an empty password', async () => {
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });
    expect(screen.getByText('(leave blank to keep existing)')).toBeInTheDocument();
    await save();
    expect(putSubmission).toHaveBeenCalledWith('ident-1', expect.objectContaining({
      auth_user: 'stored@provider.example',
      password: '',
    }));
  });

  it('asks for the password again when the host changes', async () => {
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });
    await fireEvent.input(screen.getByLabelText('Host'), { target: { value: 'smtp.other.example' } });
    expect(screen.queryByText('(leave blank to keep existing)')).not.toBeInTheDocument();
    expect(screen.getByText(/enter the password again\.$/)).toBeInTheDocument();
  });

  it.each([
    ['password_required', 'A password is needed: none is stored for this identity. Enter the password.'],
    ['password_required_server_changed', 'Enter the password again. The stored password is only used with the server, port and security it was saved for.'],
    ['validation_failed', 'The server refused the settings: submit_port 0 is out of range'],
  ])('shows a readable message for %s', async (slug, message) => {
    const { ApiError } = await import('../../lib/api/client');
    vi.mocked(putSubmission).mockRejectedValueOnce(
      new ApiError(400, 'HTTP 400', {
        type: `https://netzhansa.com/problems/${slug}`,
        detail: 'submit_port 0 is out of range',
      }),
    );
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });
    await save();
    expect((await screen.findByRole('alert')).textContent).toBe(message);
  });
});

describe('IdentitySubmissionSection OAuth to password (re #605)', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    _mockHandle.status = 'ready';
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.example.com',
      submit_port: 587,
      submit_security: 'starttls',
      submit_auth_method: 'oauth2',
      available_oauth_providers: [],
      domain_authoritative: true,
    };
    _mockHandle.error = null;
  });

  it('offers saving once the password method is selected', async () => {
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });
    const saveName = { name: 'Save and test connection' };
    expect(screen.queryByRole('button', saveName)).not.toBeInTheDocument();

    await fireEvent.change(screen.getByLabelText('Authentication method'), {
      target: { value: 'password' },
    });
    expect(screen.queryByRole('button', { name: 'Test connection' })).not.toBeInTheDocument();
    await fireEvent.input(screen.getByLabelText('Password'), { target: { value: 'secret' } });
    await fireEvent.click(screen.getByRole('button', saveName));

    expect(putSubmission).toHaveBeenCalledWith('ident-1', expect.objectContaining({
      submit_auth_method: 'password',
      password: 'secret',
    }));
  });
});

describe('IdentitySubmissionSection changed elsewhere (re #611)', () => {
  const configured = {
    configured: true,
    submit_host: 'smtp.example.com',
    submit_port: 587,
    submit_security: 'starttls',
    submit_auth_method: 'password',
    available_oauth_providers: [] as string[],
    domain_authoritative: true,
  };

  beforeEach(() => {
    vi.clearAllMocks();
    _mockHandle.status = 'ready';
    _mockHandle.data = { ...configured, domain_authoritative: false };
    _mockHandle.error = null;
  });

  async function saveIntoConflict(current: typeof _mockHandle.data): Promise<void> {
    const { ApiError } = await import('../../lib/api/client');
    vi.mocked(putSubmission).mockRejectedValueOnce(
      new ApiError(409, 'HTTP 409', { type: 'https://netzhansa.com/problems/submission_changed' }),
    );
    _mockHandle.refresh.mockImplementationOnce(async () => {
      _mockHandle.data = current;
    });
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });
    await fireEvent.input(screen.getByLabelText('Host'), { target: { value: 'smtp.typed.example' } });
    await fireEvent.input(screen.getByLabelText(/^Password/), { target: { value: 'typed' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Save and test connection' }));
    await screen.findByText(/configuration changed while the connection was tested/);
  }

  it('reads the configuration again after a 409', async () => {
    await saveIntoConflict({ ...configured, domain_authoritative: false });
    expect(_mockHandle.refresh).toHaveBeenCalledTimes(1);
    expect(screen.getByLabelText(/^Password/)).toHaveValue('');
  });

  it('empties the fields when the configuration was removed', async () => {
    await saveIntoConflict({
      configured: false,
      available_oauth_providers: [],
      domain_authoritative: false,
    });
    expect(screen.getByLabelText('Host')).toHaveValue('');
  });
});

describe('IdentitySubmissionSection password focus (re #602)', () => {
  it('focuses the password field when the notice asks for it', async () => {
    const mod = (await import('../../lib/identities/identity-submission.svelte')) as unknown as {
      _mockHandle: { data: Record<string, unknown> };
    };
    const before = mod._mockHandle.data;
    mod._mockHandle.data = {
      configured: true,
      submit_auth_method: 'password',
      submit_host: 'smtp.foreign.example',
      submit_port: 587,
      submit_security: 'starttls',
      domain_authoritative: false,
      available_oauth_providers: [],
    };
    const onfocused = vi.fn();
    const identity = { id: 'id1', name: 'A', email: 'a@foreign.example' };
    const { container } = render(IdentitySubmissionSection, {
      props: { identity: identity as never, focusPassword: true, onfocused },
    });
    await vi.waitFor(() => expect(onfocused).toHaveBeenCalled());
    expect(container.querySelector('input[type="password"]')).toHaveFocus();
    mod._mockHandle.data = before;
  });
});

// ── re #647: "Use this server" with an existing configuration ─────────────

describe('IdentitySubmissionSection route choice (re #647)', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    _mockHandle.status = 'ready';
    _mockHandle.data = {
      configured: false,
      available_oauth_providers: [],
      domain_authoritative: true,
    };
    _mockHandle.error = null;
  });


  function configured(): void {
    _mockHandle.data = {
      configured: true,
      submit_host: 'smtp.example.com',
      submit_port: 587,
      submit_security: 'starttls',
      submit_auth_method: 'password',
      state: 'ok',
      available_oauth_providers: [],
      domain_authoritative: true,
    } as typeof _mockHandle.data;
  }

  const localRadio = () => screen.getByRole('radio', { name: /Use this server/ });
  const externalRadio = () => screen.getByRole('radio', { name: 'Use an external SMTP server' });

  it('#647: confirming "Use this server" removes the configuration', async () => {
    configured();
    let answer!: (ok: boolean) => void;
    vi.mocked(confirm.ask).mockImplementationOnce(
      () => new Promise<boolean>((resolve) => (answer = resolve)),
    );
    const onchange = vi.fn();
    render(IdentitySubmissionSection, { props: { identity: IDENTITY, onchange } });

    await fireEvent.click(localRadio());

    expect(confirm.ask).toHaveBeenCalledWith(
      expect.objectContaining({ title: 'Remove external submission config?', kind: 'danger' }),
    );
    // While the question is open, mail still takes the external route.
    expect(externalRadio()).toBeChecked();
    expect(deleteSubmission).not.toHaveBeenCalled();

    answer(true);
    await waitFor(() => expect(onchange).toHaveBeenCalled());
    expect(deleteSubmission).toHaveBeenCalledWith('ident-1');
    expect(localRadio()).toBeChecked();
    expect(externalRadio()).not.toBeChecked();
  });

  it('#647: cancelling keeps the external server chosen', async () => {
    configured();
    vi.mocked(confirm.ask).mockResolvedValueOnce(false);
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    await fireEvent.click(localRadio());

    expect(confirm.ask).toHaveBeenCalledTimes(1);
    expect(deleteSubmission).not.toHaveBeenCalled();
    expect(externalRadio()).toBeChecked();
    expect(localRadio()).not.toBeChecked();
    expect(screen.getByLabelText('Host')).toBeInTheDocument();
  });

  it('#647: a failed removal keeps the external server chosen and says why', async () => {
    configured();
    vi.mocked(deleteSubmission).mockRejectedValueOnce(new Error('removal failed'));
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    await fireEvent.click(localRadio());

    expect(await screen.findByRole('alert')).toHaveTextContent('removal failed');
    expect(deleteSubmission).toHaveBeenCalledWith('ident-1');
    expect(externalRadio()).toBeChecked();
    expect(localRadio()).not.toBeChecked();
  });

  it('#647: an unsaved external choice says mail still goes through this server', async () => {
    render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    expect(screen.queryByTestId('submission-external-pending')).not.toBeInTheDocument();
    await fireEvent.click(externalRadio());
    expect(screen.getByTestId('submission-external-pending')).toHaveTextContent(
      'Mail goes out through this server until the external server is saved.',
    );

    await fireEvent.click(localRadio());
    expect(confirm.ask).not.toHaveBeenCalled();
    expect(screen.queryByTestId('submission-external-pending')).not.toBeInTheDocument();
  });

  // The question is answered "yes" only after another identity is on screen.
  for (const [control, open] of [
    ['radio', () => localRadio()],
    ['button', () => screen.getByRole('button', { name: 'Remove external configuration' })],
  ] as const) {
    it(`#647: a confirmation asked by the ${control} dies with its identity`, async () => {
      configured();
      let answer!: (ok: boolean) => void;
      vi.mocked(confirm.ask).mockImplementationOnce(
        () => new Promise<boolean>((resolve) => (answer = resolve)),
      );
      const { rerender } = render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

      await fireEvent.click(open());
      const request = vi.mocked(confirm.ask).mock.calls[0]![0];
      expect(request.focusCancel).toBe(true);
      // The same identity in a fresh object leaves the question open.
      await rerender({ identity: { ...IDENTITY } });
      expect(request.signal!.aborted).toBe(false);
      await rerender({ identity: { ...IDENTITY, id: 'ident-2' } });
      expect(request.signal!.aborted).toBe(true);

      answer(true);
      await Promise.resolve();
      await Promise.resolve();
      expect(deleteSubmission).not.toHaveBeenCalled();
    });
  }

  it('#647: leaving the section withdraws the question', async () => {
    configured();
    vi.mocked(confirm.ask).mockImplementationOnce(() => new Promise<boolean>(() => {}));
    const { unmount } = render(IdentitySubmissionSection, { props: { identity: IDENTITY } });

    await fireEvent.click(localRadio());
    unmount();

    expect(vi.mocked(confirm.ask).mock.calls[0]![0].signal!.aborted).toBe(true);
  });
});
