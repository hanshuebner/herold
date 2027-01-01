<script lang="ts">
  import { onMount, untrack } from 'svelte';
  import {
    autoRedirectRunner,
    noteSignInAttempt,
    passwordAddress,
    redirectBlocker,
    releaseAutoRedirect,
    signInErrorKey,
    takeSignInError,
    isPasswordAddress,
    type SignInProvider,
  } from '@herold/design-system/signin';
  import { beginAdminSignIn, getSignInOptions } from '../lib/auth/oidc';
  import { auth } from '../lib/auth/auth.svelte';
  import { t } from '../lib/i18n/i18n.svelte';

  let email = $state('');
  let password = $state('');
  let totpCode = $state('');
  let showTotp = $state(false);
  let submitting = $state(false);
  // A non-admin account that signed in lands here with auth.errorMessage.
  let errorMessage = $state<string | null>(untrack(() => auth.errorMessage));

  /** External providers offered as "Sign in with ..." buttons. */
  let providers = $state<SignInProvider[]>([]);
  let redirectingTo = $state<string | null>(null);
  let targetName = $state('');
  let providerList = $state<HTMLDivElement | null>(null);

  const signInError = takeSignInError();
  if (signInError !== null) {
    errorMessage = t(signInErrorKey(signInError));
    noteSignInAttempt();
  }

  function blockedNow(): boolean {
    return (
      redirectBlocker({
        search: window.location.search,
        signInError: signInError ?? auth.errorMessage,
        needsStepUp: showTotp,
        forcedReason: null,
      }) !== null
    );
  }

  /** 'deciding' and 'redirecting' belong to the automatic redirect and hide the form. */
  let phase = $state<'deciding' | 'redirecting' | 'form'>(
    untrack(() => (blockedNow() ? 'form' : 'deciding')),
  );

  function showForm(): void {
    redirect.stop();
    phase = 'form';
    redirectingTo = null;
  }

  const redirect = autoRedirectRunner({
    phase: () => phase,
    blocked: blockedNow,
    showForm,
    revoked: () => {
      errorMessage = t('auth.error.sessionRevoked');
      showForm();
    },
    resume: () => void auth.bootstrap(),
    redirecting: (provider) => {
      targetName = provider.name;
      phase = 'redirecting';
      redirectingTo = provider.id;
    },
    begin: beginAdminSignIn,
    failed: (err) => {
      errorMessage = err instanceof Error && err.message ? err.message : t('login.oidc.error.failed');
      showForm();
    },
  });

  onMount(() => {
    const options = getSignInOptions();
    void options.then((o) => {
      providers = o.providers;
    });
    if (phase === 'deciding') void redirect.run(options);
    // Back from the provider may restore this page as it was left.
    const onPageShow = (e: PageTransitionEvent): void => {
      if (e.persisted) showForm();
    };
    window.addEventListener('pageshow', onPageShow);
    return () => {
      window.removeEventListener('pageshow', onPageShow);
      redirect.stop();
      phase = 'form';
    };
  });

  // Enter starts the provider sign-in, except at the password form's address.
  $effect(() => {
    if (providerList && !isPasswordAddress(window.location.search)) {
      providerList.querySelector('button')?.focus();
    }
  });

  async function signInWith(provider: SignInProvider): Promise<void> {
    if (redirectingTo !== null) return;
    redirectingTo = provider.id;
    errorMessage = null;
    releaseAutoRedirect();
    noteSignInAttempt();
    try {
      window.location.assign(await beginAdminSignIn(provider.id));
    } catch (err) {
      errorMessage = err instanceof Error && err.message ? err.message : t('login.oidc.error.failed');
      redirectingTo = null;
    }
  }

  async function handleSubmit(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (submitting) return;
    submitting = true;
    errorMessage = null;

    const result = await auth.login({
      email,
      password,
      totp_code: showTotp && totpCode ? totpCode : undefined,
    });

    submitting = false;

    if (result.ok) {
      // auth.login() already called router.replace('/dashboard'); nothing to do.
      return;
    }

    if (result.stepUpRequired && !showTotp) {
      showTotp = true;
      errorMessage = t('login.stepUpRequired');
      return;
    }

    errorMessage = result.errorMessage;
  }
</script>

<div class="login-page">
  <div class="login-card">
    <h1 class="wordmark">{t('shell.wordmark')}</h1>

    {#if phase !== 'form'}
      <div class="handover" role="status" aria-live="polite">
        <p>
          {phase === 'redirecting'
            ? t('login.oidc.redirectingTo', { name: targetName })
            : t('auth.connecting')}
        </p>
        {#if phase === 'redirecting'}
          <a class="password-link" href={passwordAddress()}>{t('login.oidc.usePassword')}</a>
        {/if}
      </div>
    {:else}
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

      {#if showTotp}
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

    {#if providers.length > 0}
      <div class="providers" bind:this={providerList}>
        <p class="divider">{t('login.or')}</p>
        {#each providers as provider (provider.id)}
          <button
            type="button"
            class="provider-btn"
            disabled={redirectingTo !== null}
            onclick={() => void signInWith(provider)}
          >
            {t('login.oidc.signInWith', { name: provider.name })}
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
    transition: border-color var(--duration-fast-02) var(--easing-productive-enter),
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
    transition: filter var(--duration-fast-02) var(--easing-productive-enter),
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
    text-align: center;
    color: var(--text-secondary);
  }

  .password-link {
    color: var(--interactive);
  }

  .providers {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-04);
    margin-top: var(--spacing-05);
  }

  .divider {
    margin: 0;
    text-align: center;
    color: var(--text-helper);
    font-size: var(--type-body-compact-01-size);
  }

  .provider-btn {
    width: 100%;
    min-height: var(--touch-min);
    padding: var(--spacing-04) var(--spacing-05);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    color: var(--text-primary);
    font-family: var(--font-sans);
    font-size: var(--type-body-01-size);
    font-weight: 600;
    cursor: pointer;
  }

  .provider-btn:focus-visible {
    outline: 2px solid var(--focus);
    outline-offset: 2px;
  }

  .provider-btn:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }
</style>
