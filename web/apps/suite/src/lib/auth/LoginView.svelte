<script lang="ts">
  import { onMount, tick, untrack } from 'svelte';
  import { auth } from './auth.svelte';
  import { t } from '../i18n/i18n.svelte';
  import {
    beginSignIn,
    getSignInOptions,
    signInErrorKey,
    takeSignInError,
    type SignInOptions,
    type SignInProvider,
  } from './oidc';
  import {
    autoRedirectProvider,
    DECIDE_DEADLINE_MS,
    holdAutoRedirect,
    NAVIGATE_STALL_MS,
    noteSignInAttempt,
    passwordAddress,
    probeSession,
    redirectBlocker,
    releaseAutoRedirect,
    whenVisible,
  } from './auto-redirect';

  let email = $state('');
  let password = $state('');
  let totpCode = $state('');
  let submitting = $state(false);
  let errorMessage = $state<string | null>(null);
  /** Ref to the TOTP input so we can refocus it after a wrong code (re #29). */
  let totpInputEl = $state<HTMLInputElement | null>(null);

  /** External OIDC providers offered as "Sign in with ..." buttons. */
  let providers = $state<SignInProvider[]>([]);
  /** Provider whose sign-in is being started (disables the buttons). */
  let redirectingTo = $state<string | null>(null);

  // A failed provider sign-in lands here with ?oidc_error=<reason>.
  const signInError = takeSignInError();
  if (signInError !== null) {
    errorMessage = t(signInErrorKey(signInError));
    noteSignInAttempt();
  }

  function blockedNow(): boolean {
    return (
      redirectBlocker({
        search: window.location.search,
        signInError,
        needsStepUp: auth.needsStepUp,
        forcedReason: auth.forcedLoginReason,
      }) !== null
    );
  }

  /**
   * 'deciding' and 'redirecting' belong to the automatic redirect and hide
   * the form; a page that may not redirect starts on the form.
   */
  let phase = $state<'deciding' | 'redirecting' | 'form'>(
    untrack(() => (blockedNow() ? 'form' : 'deciding')),
  );
  /** Provider name shown while redirecting. */
  let targetName = $state('');
  /** Bounds the time the form stays hidden. */
  let formTimer: ReturnType<typeof setTimeout> | undefined;

  function showForm(): void {
    clearTimeout(formTimer);
    phase = 'form';
    redirectingTo = null;
  }

  async function autoRedirect(options: Promise<SignInOptions>): Promise<void> {
    // A background tab waits until it is looked at: several tabs expiring
    // together would overwrite each other's pending provider flow.
    await whenVisible();
    if (phase !== 'deciding') return;
    formTimer = setTimeout(showForm, DECIDE_DEADLINE_MS);
    const provider = autoRedirectProvider(await options);
    if (phase !== 'deciding') return;
    if (provider === null || blockedNow()) return showForm();
    const session = await probeSession();
    if (phase !== 'deciding') return;
    if (session === 'revoked') {
      holdAutoRedirect();
      auth.forcedLoginReason = 'revoked';
      return showForm();
    }
    noteSignInAttempt();
    if (session === 'active') {
      clearTimeout(formTimer);
      auth.resume();
      return;
    }
    targetName = provider.name;
    phase = 'redirecting';
    redirectingTo = provider.id;
    try {
      const url = await beginSignIn(provider.id, window.location.hash);
      if (phase !== 'redirecting') return;
      window.location.assign(url);
      clearTimeout(formTimer);
      formTimer = setTimeout(showForm, NAVIGATE_STALL_MS);
    } catch (err) {
      if (phase !== 'redirecting') return;
      errorMessage = err instanceof Error && err.message ? err.message : t('login.oidc.error.failed');
      showForm();
    }
  }

  onMount(() => {
    const options = getSignInOptions();
    void options.then((o) => {
      providers = o.providers;
    });
    if (phase === 'deciding') void autoRedirect(options);

    // Back from the provider may restore this page as it was left.
    const onPageShow = (e: PageTransitionEvent): void => {
      if (e.persisted) showForm();
    };
    window.addEventListener('pageshow', onPageShow);
    return () => {
      window.removeEventListener('pageshow', onPageShow);
      clearTimeout(formTimer);
      phase = 'form';
    };
  });

  async function signInWith(provider: SignInProvider): Promise<void> {
    if (redirectingTo !== null) return;
    redirectingTo = provider.id;
    errorMessage = null;
    releaseAutoRedirect();
    noteSignInAttempt();
    try {
      window.location.assign(await beginSignIn(provider.id, window.location.hash));
    } catch (err) {
      errorMessage = err instanceof Error && err.message ? err.message : t('login.oidc.error.failed');
      redirectingTo = null;
    }
  }

  /** Core login action shared by the form submit and the auto-submit path. */
  async function doLogin(): Promise<void> {
    if (submitting) return;
    // Client-side validation: require both fields unless TOTP step-up is
    // active (at that point the user already passed the first step and
    // email+password are both in state).
    if (!auth.needsStepUp && (email.trim() === '' || password === '')) {
      errorMessage = t('login.fieldsRequired');
      return;
    }
    submitting = true;
    errorMessage = null;
    // Flag set in catch so the refocus runs after finally clears submitting.
    // We cannot call focus() inside catch because the input is disabled while
    // submitting is true; a disabled element cannot receive focus (re #29).
    let refocusTotp = false;
    // Capture the pre-call step-up state. If needsStepUp was false before the
    // call, this submit is the password step. When auth.login() then throws
    // with needsStepUp=true, step-up was just triggered — no TOTP code was
    // submitted and rejected, so no wrong-code error should appear (re #29).
    const wasStepUp = auth.needsStepUp;
    try {
      await auth.login({
        email,
        password,
        totpCode: auth.needsStepUp && totpCode ? totpCode : undefined,
      });
      // On success auth.bootstrap() ran inside auth.login(); status is 'ready'.
    } catch (err) {
      if (auth.needsStepUp) {
        if (wasStepUp) {
          // A TOTP code was submitted and rejected by the server.
          errorMessage = t('login.totpWrongCode');
          totpCode = '';
          refocusTotp = true;
        }
        // else: step-up just became required; show the TOTP form with no error.
      } else {
        // auth.login() sets auth.errorMessage; mirror it locally for display.
        errorMessage = auth.errorMessage ?? (err instanceof Error ? err.message : t('login.signInFailed'));
      }
    } finally {
      submitting = false;
    }
    // Focus the TOTP input AFTER finally so the input is enabled when
    // focus() is called. tick() waits for Svelte to flush the pending DOM
    // updates — the submitting=false re-enables the input, and on the
    // initial step-up transition the {#if auth.needsStepUp} block renders
    // the input for the first time (setting totpInputEl via bind:this).
    // The native autofocus attribute is not processed for elements that are
    // dynamically inserted by a {#if} block in all browsers (re #68), so
    // we focus programmatically here for both the initial and refocus paths.
    if (auth.needsStepUp && (!wasStepUp || refocusTotp)) {
      await tick();
      totpInputEl?.focus();
    }
  }

  async function handleSubmit(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    await doLogin();
  }

  /**
   * Auto-submit when the user enters all six TOTP digits (re #29).
   * Non-digit characters are stripped so the user can paste
   * space-separated codes from some authenticator apps.
   */
  function onTotpInput(): void {
    const digits = totpCode.replace(/\D/g, '');
    if (digits.length === 6 && !submitting) {
      totpCode = digits;
      void doLogin();
    }
  }
</script>

<div class="login-page">
  <div class="login-card">
    <h1 class="wordmark">Herold</h1>

    {#if phase !== 'form'}
      <div class="handover" role="status" aria-live="polite">
        <p class="handover-message">
          {phase === 'redirecting'
            ? t('login.oidc.redirectingTo', { name: targetName })
            : t('auth.connecting')}
        </p>
        <div class="spinner" aria-hidden="true"></div>
        {#if phase === 'redirecting'}
          <a class="password-link" href={passwordAddress()}>{t('login.oidc.usePassword')}</a>
        {/if}
      </div>
    {:else}
    {#if auth.forcedLoginReason === 'expired'}
      <p class="session-notice" role="status">
        {t('login.sessionExpired')}
      </p>
    {:else if auth.forcedLoginReason === 'revoked'}
      <p class="session-notice session-notice--revoked" role="status">
        {t('login.sessionRevoked')}
      </p>
    {/if}

    <form class="form" onsubmit={handleSubmit} novalidate>
      <div class="field">
        <label for="email" class="label">{t('login.email')}</label>
        <input
          id="email"
          type="email"
          name="email"
          class="input"
          autocomplete="username"
          required
          bind:value={email}
          disabled={submitting}
        />
      </div>

      <div class="field">
        <label for="password" class="label">{t('login.password')}</label>
        <input
          id="password"
          type="password"
          name="password"
          class="input"
          autocomplete="current-password"
          required
          bind:value={password}
          disabled={submitting}
        />
      </div>

      {#if auth.needsStepUp}
        <div class="field">
          <label for="totp-code" class="label">{t('login.totpCode')}</label>
          <input
            id="totp-code"
            type="text"
            name="totp_code"
            class="input"
            inputmode="numeric"
            autocomplete="one-time-code"
            pattern="[0-9]*"
            placeholder={t('login.totpPlaceholder')}
            bind:value={totpCode}
            bind:this={totpInputEl}
            oninput={onTotpInput}
            disabled={submitting}
          />
        </div>
      {/if}

      {#if errorMessage}
        <p class="error" role="alert">{errorMessage}</p>
      {/if}

      <button type="submit" class="submit-btn" disabled={submitting}>
        {submitting ? t('login.signingIn') : t('login.signIn')}
      </button>
    </form>

    {#if providers.length > 0 && !auth.needsStepUp}
      <div class="oidc" data-testid="oidc-providers">
        <p class="oidc-divider"><span>{t('login.oidc.or')}</span></p>
        {#each providers as provider (provider.id)}
          <button
            type="button"
            class="oidc-btn"
            disabled={submitting || redirectingTo !== null}
            onclick={() => void signInWith(provider)}
          >
            {redirectingTo === provider.id
              ? t('login.oidc.redirecting')
              : t('login.oidc.signInWith', { name: provider.name })}
          </button>
        {/each}
      </div>
    {/if}
    {/if}
  </div>
</div>

<style>
  .login-page {
    display: flex;
    align-items: center;
    justify-content: center;
    min-height: 100vh;
    min-height: 100dvh;
    background: var(--background);
    padding: var(--spacing-06);
  }

  .login-card {
    width: 100%;
    max-width: 400px;
  }

  .wordmark {
    font-family: var(--font-sans);
    font-size: var(--type-heading-03-size);
    line-height: var(--type-heading-03-line);
    font-weight: 600;
    letter-spacing: -0.02em;
    color: var(--text-primary);
    margin: 0 0 var(--spacing-07);
    text-align: center;
  }

  .form {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-05);
  }

  .field {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-02);
  }

  .label {
    font-size: var(--type-body-compact-01-size);
    line-height: var(--type-body-compact-01-line);
    font-weight: var(--type-heading-compact-01-weight);
    color: var(--text-secondary);
  }

  .input {
    width: 100%;
    box-sizing: border-box;
    padding: var(--spacing-03) var(--spacing-04);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    color: var(--text-primary);
    font-family: var(--font-sans);
    font-size: var(--type-body-01-size);
    line-height: var(--type-body-01-line);
    min-height: var(--touch-min);
    transition:
      border-color var(--duration-fast-02) var(--easing-productive-enter),
      background var(--duration-fast-02) var(--easing-productive-enter);
  }
  .input:focus {
    outline: 2px solid var(--focus);
    outline-offset: -2px;
    border-color: var(--interactive);
  }
  .input:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .session-notice {
    font-size: var(--type-body-compact-01-size);
    line-height: var(--type-body-compact-01-line);
    color: var(--text-secondary);
    margin: 0 0 var(--spacing-05);
    padding: var(--spacing-03) var(--spacing-04);
    background: color-mix(in srgb, var(--support-warning) 12%, transparent);
    border-radius: var(--radius-md);
    border-left: 3px solid var(--support-warning);
  }
  .session-notice--revoked {
    background: color-mix(in srgb, var(--support-error) 10%, transparent);
    border-left-color: var(--support-error);
    color: var(--support-error);
  }

  .error {
    font-size: var(--type-body-compact-01-size);
    color: var(--support-error);
    margin: 0;
    padding: var(--spacing-03) var(--spacing-04);
    background: color-mix(in srgb, var(--support-error) 10%, transparent);
    border-radius: var(--radius-md);
    border-left: 3px solid var(--support-error);
  }

  .submit-btn {
    width: 100%;
    padding: var(--spacing-04) var(--spacing-05);
    background: var(--interactive);
    color: var(--text-on-color);
    border-radius: var(--radius-md);
    font-family: var(--font-sans);
    font-size: var(--type-body-01-size);
    font-weight: 600;
    min-height: var(--touch-min);
    transition:
      filter var(--duration-fast-02) var(--easing-productive-enter),
      opacity var(--duration-fast-02) var(--easing-productive-enter);
  }
  .submit-btn:hover:not(:disabled) {
    filter: brightness(1.1);
  }
  .submit-btn:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }

  .handover {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--spacing-05);
    color: var(--text-secondary);
    text-align: center;
  }
  .handover-message {
    margin: 0;
  }
  .spinner {
    width: 24px;
    height: 24px;
    border: 2px solid var(--layer-02);
    border-top-color: var(--interactive);
    border-radius: 50%;
    animation: spin 800ms linear infinite;
  }
  @keyframes spin {
    to {
      transform: rotate(360deg);
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .spinner {
      animation: none;
    }
  }
  .password-link {
    color: var(--interactive);
    text-decoration: underline;
    min-height: var(--touch-min);
    display: inline-flex;
    align-items: center;
  }

  .oidc {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-03);
    margin-top: var(--spacing-06);
  }

  .oidc-divider {
    display: flex;
    align-items: center;
    gap: var(--spacing-04);
    margin: 0 0 var(--spacing-02);
    color: var(--text-helper);
    font-size: var(--type-body-compact-01-size);
  }
  .oidc-divider::before,
  .oidc-divider::after {
    content: '';
    flex: 1;
    border-top: 1px solid var(--border-subtle-01);
  }

  .oidc-btn {
    width: 100%;
    padding: var(--spacing-04) var(--spacing-05);
    background: var(--layer-01);
    color: var(--text-primary);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    font-family: var(--font-sans);
    font-size: var(--type-body-01-size);
    font-weight: 600;
    min-height: var(--touch-min);
    transition: background var(--duration-fast-02) var(--easing-productive-enter);
  }
  .oidc-btn:hover:not(:disabled) {
    background: var(--layer-02);
  }
  .oidc-btn:focus-visible {
    outline: 2px solid var(--focus);
    outline-offset: -2px;
  }
  .oidc-btn:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }
</style>
