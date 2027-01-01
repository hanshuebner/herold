/**
 * Admin step-up at a provider that counts as a second factor (REQ-AS-28,
 * REQ-AS-29, re #628).
 */

import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { tick } from 'svelte';
import AdminStepUpModal from './AdminStepUpModal.svelte';
import { adminStepUp } from './step-up.svelte';
import { i18n } from '../i18n/i18n.svelte';

const state = vi.hoisted(() => ({
  status: 'ready',
  stepUpMethods: null as unknown,
}));

vi.mock('./auth.svelte', () => ({
  auth: {
    get status() {
      return state.status;
    },
    get stepUpMethods() {
      return state.stepUpMethods;
    },
    updateElevation: vi.fn(),
    afterStepUp: vi.fn(),
    handleUnauthorized: vi.fn(),
    onSessionEnd: vi.fn(),
  },
}));

const providers = [{ id: 'pocket', name: 'Pocket ID' }];

afterEach(() => {
  adminStepUp.cancel(false);
  state.status = 'ready';
  state.stepUpMethods = null;
  i18n.locale = 'en';
  cleanup();
});

function codeBoxes(c: HTMLElement): number {
  return c.querySelectorAll('[data-testid^="su-code-"]').length;
}

describe('admin step-up at a provider', () => {
  it('offers the provider, not TOTP enrolment, to an admin without TOTP on entry', async () => {
    i18n.locale = 'de';
    state.status = 'step_up_pending';
    state.stepUpMethods = { totp: false, providers };
    const { getByTestId, container } = render(AdminStepUpModal);
    await tick();
    await tick();
    const button = getByTestId('step-up-provider');
    expect(button).toHaveTextContent('Mit Pocket ID bestätigen');
    expect(document.activeElement).toBe(button);
    expect(codeBoxes(container)).toBe(0);
  });

  it('takes the methods of the refused request and keeps TOTP below', async () => {
    const { getByTestId, container } = render(AdminStepUpModal);
    const done = adminStepUp.request({ totp: true, providers }).catch(() => 'cancelled');
    await tick();
    await tick();
    expect(getByTestId('step-up-provider')).toBeInTheDocument();
    expect(codeBoxes(container)).toBe(6);
    adminStepUp.cancel(false);
    await expect(done).resolves.toBe('cancelled');
  });

  it('shows the enrolment prompt when neither way exists', async () => {
    state.status = 'step_up_pending';
    state.stepUpMethods = { totp: false, providers: [] };
    const { queryByTestId, container } = render(AdminStepUpModal);
    await tick();
    expect(queryByTestId('step-up-provider')).toBeNull();
    expect(codeBoxes(container)).toBe(0);
    expect(container.querySelector('[role="dialog"]')).toHaveTextContent('TOTP');
  });
});
