/**
 * StepUpModal with a provider that counts as a second factor (REQ-AS-28,
 * REQ-AS-29, re #628).
 */

import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { tick } from 'svelte';
import StepUpModal from './StepUpModal.svelte';
import { stepUp } from './step-up.svelte';
import { i18n } from '../i18n/i18n.svelte';

vi.mock('./auth.svelte', () => ({
  auth: { updateElevation: vi.fn() },
  registerAccountResetCallback: vi.fn(),
}));

const providers = [{ id: 'pocket', name: 'Pocket ID' }];

function codeBoxes(c: HTMLElement): number {
  return c.querySelectorAll('[data-testid^="stepup-code-"]').length;
}

async function open(totp: boolean, list = providers) {
  const view = render(StepUpModal);
  const done = stepUp.request({ totp, providers: list }).catch(() => 'cancelled');
  await tick();
  await tick();
  return { ...view, done };
}

afterEach(() => {
  stepUp.cancel();
  i18n.locale = 'en';
  cleanup();
});

describe('StepUpModal with a provider', () => {
  it('shows the provider button with the focus above the code field', async () => {
    i18n.locale = 'de';
    const { getByTestId, container } = await open(true);
    const button = getByTestId('step-up-provider');
    expect(button).toHaveTextContent('Mit Pocket ID bestätigen');
    expect(document.activeElement).toBe(button);
    expect(codeBoxes(container)).toBe(6);
  });

  it('shows no code field for an account without TOTP and no enrolment prompt', async () => {
    const { getByTestId, queryByText, container } = await open(false);
    expect(getByTestId('step-up-provider')).toBeInTheDocument();
    expect(codeBoxes(container)).toBe(0);
    expect(queryByText('Set up now')).toBeNull();
  });

  it('prompts for enrolment when neither way exists', async () => {
    const { queryByTestId, getByText } = await open(false, []);
    expect(queryByTestId('step-up-provider')).toBeNull();
    expect(getByText('Set up now')).toBeInTheDocument();
  });

  it('shows the reason of a refusal and keeps the dialog open', async () => {
    const { getByRole, getByTestId } = await open(true);
    stepUp.providerReason = 'weak_method';
    await tick();
    expect(getByRole('alert')).toHaveTextContent('passkey');
    expect(document.activeElement).toBe(getByTestId('step-up-provider'));
    expect(stepUp.visible).toBe(true);
  });
});
