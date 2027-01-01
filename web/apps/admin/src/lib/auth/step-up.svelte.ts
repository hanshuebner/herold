/**
 * Step-up store for the admin SPA: TOTP code or confirmation at an OIDC
 * provider (REQ-AS-20..29, re #79, re #628).
 *
 * Two activation paths:
 *
 *  1. Bootstrap step-up (REQ-AS-21): auth.status transitions to
 *     'step_up_pending'. AuthGate renders AdminStepUpModal which calls
 *     auth.afterStepUp() on success; no promise is used.
 *
 *  2. API interceptor step-up (REQ-AS-20): admin client.ts intercepts a
 *     403 step_up_required on a post-bootstrap API call and invokes
 *     adminStepUp.request(). The returned Promise resolves when elevation
 *     is granted, or rejects when the user cancels.
 *
 * The store's visible state is true when either path is active. The
 * AdminStepUpModal consults auth.status to determine which path is in use
 * and calls the correct completion handler.
 *
 * The step-up endpoint (POST /api/v1/auth/step-up) is called via direct
 * fetch to avoid re-entrant interceptor calls (the endpoint only requires
 * auth1, never authAdmin, so it will not itself trigger step_up_required).
 */

import {
  confirmAtProvider,
  takeStepUpReturn,
  restoreFields,
  forgetKeptInput,
  type ProviderAttempt,
  type StepUpMethods,
  type StepUpOutcome,
  type StepUpReason,
} from '@herold/design-system/step-up';
import { auth } from './auth.svelte';
import { readAdminCsrfToken, setAdminOnStepUpRequired } from '../api/client';
import { t } from '../i18n/i18n.svelte';

interface PendingElevation {
  resolve: () => void;
  reject: () => void;
}

function signedInAccount(): string | null {
  const id = auth.principal?.id;
  return id === undefined ? null : String(id);
}

class AdminStepUpStore {
  /**
   * True when the API interceptor has triggered a step-up (path 2).
   * The bootstrap step-up (path 1) is driven by auth.status === 'step_up_pending'.
   */
  visible = $state(false);
  enrollRequired = $state(false);
  error = $state<string | null>(null);
  submitting = $state(false);
  lockoutUntil = $state<Date | null>(null);
  /** step_up_methods of the request that opened the modal. */
  requestMethods = $state<StepUpMethods | null>(null);
  /** Id of the provider a confirmation is running at. */
  waitingProvider = $state<string | null>(null);
  /** Why the last confirmation at a provider did not succeed. */
  providerReason = $state<StepUpReason | null>(null);
  /** True after a confirmation that went through the full page. */
  returned = $state(false);

  #pending: PendingElevation | null = null;
  #attempt: ProviderAttempt | null = null;

  /** How the account can confirm; null until the server has said. */
  get methods(): StepUpMethods | null {
    return this.requestMethods ?? auth.stepUpMethods;
  }

  /**
   * Show the step-up modal for path 2 (API interceptor).
   * Returns a Promise<void> that resolves when elevation is granted,
   * or rejects when the user cancels.
   *
   * If the modal is already visible (concurrent callers), the new caller
   * joins the same session: both resolve or reject together.
   */
  request(methods: StepUpMethods | null = null): Promise<void> {
    if (methods) this.requestMethods = methods;
    if (this.visible) {
      return new Promise<void>((resolve, reject) => {
        const prev = this.#pending;
        this.#pending = {
          resolve: () => { prev?.resolve(); resolve(); },
          reject: () => { prev?.reject(); reject(); },
        };
      });
    }

    this.visible = true;
    this.requestMethods = methods;
    // The entry modal is the same dialog: a confirmation running in it goes on.
    if (auth.status !== 'step_up_pending') {
      this.enrollRequired = false;
      this.error = null;
      this.submitting = false;
      this.lockoutUntil = null;
      this.#stopProvider();
      this.providerReason = null;
    }

    return new Promise<void>((resolve, reject) => {
      this.#pending = { resolve, reject };
    });
  }

  /**
   * Confirm at a provider (REQ-AS-29). Call from the click handler itself:
   * the popup is opened synchronously.
   */
  confirmProvider(providerId: string): void {
    if (this.waitingProvider === providerId && this.#attempt?.focus()) return;
    this.#stopProvider();
    this.providerReason = null;
    this.error = null;
    this.waitingProvider = providerId;
    this.#attempt = confirmAtProvider({
      providerId,
      csrfToken: readAdminCsrfToken,
      account: signedInAccount,
      onOutcome: (o) => void this.#providerOutcome(o),
    });
  }

  async #providerOutcome(outcome: StepUpOutcome): Promise<void> {
    this.waitingProvider = null;
    if (!outcome.ok) {
      this.providerReason = outcome.reason;
      return;
    }
    this.#attempt = null;
    auth.updateElevation(outcome.elevationExpiresAt);
    await this.#grant();
  }

  #stopProvider(): void {
    this.#attempt?.cancel();
    this.#attempt = null;
    this.waitingProvider = null;
  }

  /**
   * Take up the result of a confirmation that went through the full page.
   * Call once the session state is known.
   */
  resumeReturn(): void {
    const back = takeStepUpReturn(signedInAccount());
    if (!back) return;
    restoreFields(back.fields);
    if (back.outcome.ok) {
      auth.updateElevation(back.outcome.elevationExpiresAt);
      this.returned = true;
      return;
    }
    // Without elevation the entry modal is already up; otherwise open it.
    if (auth.status !== 'step_up_pending') void this.request().catch(() => {});
    this.providerReason = back.outcome.reason;
  }

  /**
   * Submit a TOTP code to POST /api/v1/auth/step-up.
   * On 200: updates auth elevation state.
   *   In the entry modal auth.afterStepUp() makes the app ready; waiting
   *   requests resolve so client.ts can retry them.
   * On 401 (wrong code): shows inline error.
   * On 400 enroll_required: switches to enrollment prompt (REQ-AS-25).
   * On 429 (lockout): sets lockoutUntil for the countdown (REQ-AS-23).
   */
  async submitCode(code: string): Promise<void> {
    if (this.submitting) return;
    this.error = null;
    this.submitting = true;

    try {
      const csrf = readAdminCsrfToken();
      const headers: Record<string, string> = {
        'Content-Type': 'application/json',
        Accept: 'application/json',
      };
      if (csrf) headers['X-CSRF-Token'] = csrf;

      const response = await fetch('/api/v1/auth/step-up', {
        method: 'POST',
        credentials: 'include',
        headers,
        body: JSON.stringify({ totp_code: code }),
      });

      if (response.status === 200) {
        const body = (await response.json()) as { elevation_expires_at: string };
        auth.updateElevation(body.elevation_expires_at ?? null);
        await this.#grant();
        return;
      }

      if (response.status === 400) {
        try {
          const body = (await response.json()) as { enroll_required?: boolean; message?: string };
          if (body.enroll_required) {
            this.enrollRequired = true;
            return;
          }
          this.error = body.message ?? t('stepup.error.invalidRequest');
        } catch {
          this.error = t('stepup.error.invalidRequest');
        }
        return;
      }

      if (response.status === 401) {
        this.error = t('stepup.error.wrongCode');
        return;
      }

      if (response.status === 429) {
        const retryAfter = response.headers.get('Retry-After');
        const secs = retryAfter ? parseInt(retryAfter, 10) : 60;
        this.lockoutUntil = new Date(Date.now() + (Number.isNaN(secs) ? 60 : secs) * 1000);
        this.error = null;
        return;
      }

      this.error = t('stepup.error.unexpectedResponse', { status: response.status });
    } catch {
      this.error = t('stepup.error.networkError');
    } finally {
      this.submitting = false;
    }
  }

  /** Cancel the step-up. On bootstrap path: transitions to unauthenticated. */
  cancel(isBootstrap: boolean): void {
    this.#stopProvider();
    this.#closeModal();
    const pending = this.#pending;
    this.#pending = null;
    pending?.reject();
    if (isBootstrap) auth.handleUnauthorized();
  }

  /** Clear lockout state (called when the countdown reaches zero). */
  clearLockout(): void {
    this.lockoutUntil = null;
    this.error = null;
  }

  async #grant(): Promise<void> {
    this.#stopProvider();
    const pending = this.#pending;
    this.#pending = null;
    this.#closeModal();
    if (auth.status === 'step_up_pending') await auth.afterStepUp();
    pending?.resolve();
  }

  #closeModal(): void {
    this.visible = false;
    this.enrollRequired = false;
    this.error = null;
    this.providerReason = null;
    this.requestMethods = null;
    this.lockoutUntil = null;
  }
}

export const adminStepUp = new AdminStepUpStore();

// Register the step-up callback with the REST client. Runs once at module
// init. The client calls this callback when a post-bootstrap API request
// returns 403 step_up_required. The callback returns a Promise<void> that
// resolves when the user completes elevation and rejects when they cancel.
setAdminOnStepUpRequired(async (methods, account) => {
  await adminStepUp.request(methods);
  // Another account may have signed in while the dialog was up.
  if (!(await auth.confirmAccount(account))) throw new Error('account changed');
}, signedInAccount);

auth.onSessionEnd(() => {
  adminStepUp.cancel(false);
  forgetKeptInput();
});
