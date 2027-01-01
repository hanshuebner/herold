<script lang="ts">
  import { strandedAccounts } from '@herold/design-system/step-up';
  /**
   * Security settings panel — Phase 4 (REQ-ADM-203).
   *
   * Three subsections:
   *   1. Change password  -- PUT /api/v1/principals/{pid}/password
   *   2. TOTP             -- POST/DELETE /api/v1/principals/{pid}/totp/...
   *   3. Sign-in providers -- link / unlink external OIDC identities
   *      (GET/DELETE /api/v1/principals/{pid}/oidc-links, POST .../begin);
   *      shown only when the operator configured a provider or a link exists.
   *
   * The principal object (which carries totp_enabled) is fetched once on
   * mount via GET /api/v1/principals/{pid} so the TOTP section renders
   * correctly without depending on the JMAP session. Renders eagerly with
   * a loading spinner while the fetch is in flight (per Phase 4 requirement).
   */
  import QRCode from 'qrcode-svg';
  import { auth } from '../../lib/auth/auth.svelte';
  import { toast } from '../../lib/toast/toast.svelte';
  import { confirm } from '../../lib/dialog/confirm.svelte';
  import { get, put, post, del, ApiError, UnauthenticatedError } from '../../lib/api/client';
  import { t } from '../../lib/i18n/i18n.svelte';
  import { router } from '../../lib/router/router.svelte';
  import {
    beginLink,
    linkOutcomeKey,
    listSignInProviders,
    type OidcLink,
    type SignInProvider,
  } from '../../lib/auth/oidc';
  import Button from '@herold/design-system/Button.svelte';

  // --- Principal fetch ---

  interface PrincipalDTO {
    id: string;
    canonical_email: string;
    display_name: string;
    totp_enabled: boolean;
    flags: string[];
  }

  let principal = $state<PrincipalDTO | null>(null);
  let principalLoading = $state(true);
  let principalError = $state<string | null>(null);

  $effect(() => {
    const pid = auth.principalId;
    if (!pid) return;
    principalLoading = true;
    principalError = null;
    get<PrincipalDTO>(`/api/v1/principals/${pid}`)
      .then((p) => {
        principal = p;
        principalLoading = false;
      })
      .catch((err) => {
        principalError = errorMessage(err);
        principalLoading = false;
      });
  });

  // --- Change password ---

  let pwCurrent = $state('');
  let pwNew = $state('');
  let pwConfirm = $state('');
  let pwSaving = $state(false);
  let pwError = $state<string | null>(null);

  async function changePassword(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    pwError = null;

    if (pwNew !== pwConfirm) {
      pwError = t('settings.security.passwordMismatch');
      return;
    }
    if (pwNew.length < 12) {
      pwError = t('settings.security.passwordTooShort');
      return;
    }

    const pid = auth.principalId;
    if (!pid) {
      pwError = t('settings.security.sessionNotReady');
      return;
    }

    pwSaving = true;
    try {
      await put<void>(`/api/v1/principals/${pid}/password`, {
        current_password: pwCurrent,
        new_password: pwNew,
      });
      toast.show({ message: t('settings.security.passwordChanged'), timeoutMs: 4000 });
      pwCurrent = '';
      pwNew = '';
      pwConfirm = '';
    } catch (err) {
      if (err instanceof UnauthenticatedError) {
        // Session expired or revoked. The global auth handler in client.ts has
        // already called auth.signalUnauthenticated(), so the LoginView will
        // replace the page. No inline error is shown here (REQ-AS-10, re #77).
        auth.signalUnauthenticated();
      } else {
        pwError = errorMessage(err);
      }
    } finally {
      pwSaving = false;
    }
  }

  // --- TOTP ---

  let totpLoading = $state(false);
  let totpProvisioningUri = $state<string | null>(null);
  let totpSecret = $state<string | null>(null);
  let totpQrSvg = $state<string | null>(null);
  let totpCode = $state('');
  let totpConfirmError = $state<string | null>(null);
  let totpDisablePassword = $state('');
  let totpDisableError = $state<string | null>(null);

  // Derived from the fetched principal so it stays in sync after
  // enrol/disable without re-fetching the principal.
  let totpEnabled = $derived(principal?.totp_enabled ?? false);

  async function startEnroll(): Promise<void> {
    const pid = auth.principalId;
    if (!pid) return;
    totpLoading = true;
    totpConfirmError = null;
    try {
      const result = await post<{ secret: string; provisioning_uri: string }>(
        `/api/v1/principals/${pid}/totp/enroll`,
      );
      totpSecret = result.secret;
      totpProvisioningUri = result.provisioning_uri;
      try {
        // qrcode-svg params tuned for reliable phone-camera scanning:
      //
      //  - padding: 4 -- the QR spec's required quiet zone is four
      //    modules; scanners (Google Authenticator, iOS camera)
      //    refuse codes with less.
      //  - width/height: 320 -- a typical otpauth URI is ~120-160
      //    chars, which lands at QR version 6-8 (41-49 modules) on
      //    `ecl: L`. Adding the 8-module quiet zone gives ~49-57
      //    modules to draw; 320 keeps every module at >=5.6 CSS
      //    pixels, the practical lower bound for camera capture at
      //    ~25 cm focus distance.
      //  - ecl: L -- screen-rendered QRs do not need DKIM-style
      //    damage tolerance; L keeps the symbol version (and thus
      //    module density) as low as the content allows, which
      //    gives larger modules at the same canvas size.
      //
      // qrcode-svg emits fractional `x`/`y` rects when the canvas
      // does not divide cleanly into the module count, paired with
      // `shape-rendering: crispEdges`. That combination produces
      // either merged or hair-line-separated modules under the
      // camera's sub-pixel sampling, which is exactly the failure
      // mode reported when GA + the iOS camera refused the prior
      // 200/M/padding-2 QR.
      const qr = new QRCode({
          content: result.provisioning_uri,
          width: 320,
          height: 320,
          color: '#000000',
          background: '#ffffff',
          ecl: 'L',
          padding: 4,
        });
        totpQrSvg = qr.svg();
      } catch {
        // QR generation failure is non-fatal; the provisioning URI is still shown.
        totpQrSvg = null;
      }
    } catch (err) {
      totpConfirmError = errorMessage(err);
    } finally {
      totpLoading = false;
    }
  }

  async function confirmEnroll(): Promise<void> {
    if (!totpCode.trim()) return;
    const pid = auth.principalId;
    if (!pid) return;
    totpLoading = true;
    totpConfirmError = null;
    try {
      await post<void>(`/api/v1/principals/${pid}/totp/confirm`, {
        code: totpCode.trim(),
      });
      // Update local state without re-fetching.
      if (principal) principal = { ...principal, totp_enabled: true };
      totpProvisioningUri = null;
      totpSecret = null;
      totpQrSvg = null;
      totpCode = '';
      toast.show({ message: t('settings.security.twoFactorEnabledToast'), timeoutMs: 4000 });
    } catch (err) {
      totpConfirmError = errorMessage(err);
    } finally {
      totpLoading = false;
    }
  }

  async function disableTOTP(): Promise<void> {
    if (!totpDisablePassword) return;
    const ok = await confirm.ask({
      title: t('settings.security.disable2faTitle'),
      message: t('settings.security.disable2faMessage'),
      confirmLabel: t('settings.security.disable2faConfirm'),
      cancelLabel: t('common.cancel'),
      kind: 'danger',
    });
    if (!ok) return;
    const pid = auth.principalId;
    if (!pid) return;
    totpLoading = true;
    totpDisableError = null;
    try {
      await del<void>(`/api/v1/principals/${pid}/totp`, {
        current_password: totpDisablePassword,
      });
      if (principal) principal = { ...principal, totp_enabled: false };
      totpDisablePassword = '';
      toast.show({ message: t('settings.security.twoFactorDisabledToast'), timeoutMs: 4000 });
    } catch (err) {
      totpDisableError = errorMessage(err, 'settings.security.secondFactorRefused.totp');
    } finally {
      totpLoading = false;
    }
  }

  // --- Sign-in providers (external OIDC) ---

  let oidcProviders = $state<SignInProvider[]>([]);
  let oidcLinks = $state<OidcLink[]>([]);
  let oidcBusy = $state<string | null>(null);
  let oidcError = $state<string | null>(null);
  /** Outcome reported by the link callback, shown once. */
  let oidcOutcome = $state<{ ok: boolean; message: string } | null>(null);

  interface OidcRow {
    id: string;
    name: string;
    link: OidcLink | null;
  }

  /** Every configured provider plus any linked provider no longer offered. */
  let oidcRows = $derived.by((): OidcRow[] => {
    const rows: OidcRow[] = oidcProviders.map((p) => ({
      id: p.id,
      name: p.name,
      link: oidcLinks.find((l) => l.provider_id === p.id) ?? null,
    }));
    for (const l of oidcLinks) {
      if (!rows.some((r) => r.id === l.provider_id)) {
        rows.push({ id: l.provider_id, name: l.provider_id, link: l });
      }
    }
    return rows;
  });

  async function loadOidc(pid: string): Promise<void> {
    oidcProviders = await listSignInProviders();
    try {
      const res = await get<{ items?: OidcLink[] }>(`/api/v1/principals/${pid}/oidc-links`);
      oidcLinks = res?.items ?? [];
    } catch (err) {
      oidcError = errorMessage(err);
    }
  }

  $effect(() => {
    const pid = auth.principalId;
    if (!pid) return;
    void loadOidc(pid);
  });

  // The link callback lands on #/settings/security?oidc_link=<outcome>.
  $effect(() => {
    const outcome = router.getParam('oidc_link');
    if (outcome === null) return;
    oidcOutcome = { ok: outcome === 'linked', message: t(linkOutcomeKey(outcome)) };
    router.replace('/settings/security');
  });

  async function linkProvider(row: OidcRow): Promise<void> {
    const pid = auth.principalId;
    if (!pid || oidcBusy) return;
    oidcBusy = row.id;
    oidcError = null;
    oidcOutcome = null;
    try {
      window.location.assign(await beginLink(pid, row.id));
    } catch (err) {
      oidcError = errorMessage(err);
      oidcBusy = null;
    }
  }

  async function unlinkProvider(row: OidcRow): Promise<void> {
    const pid = auth.principalId;
    if (!pid || oidcBusy) return;
    const ok = await confirm.ask({
      title: t('settings.security.oidc.unlinkTitle', { name: row.name }),
      message: t('settings.security.oidc.unlinkMessage', { name: row.name }),
      confirmLabel: t('settings.security.oidc.unlink'),
      cancelLabel: t('common.cancel'),
      kind: 'danger',
    });
    if (!ok) return;
    oidcBusy = row.id;
    oidcError = null;
    oidcOutcome = null;
    try {
      await del<void>(`/api/v1/principals/${pid}/oidc-links/${encodeURIComponent(row.id)}`);
      oidcLinks = oidcLinks.filter((l) => l.provider_id !== row.id);
      toast.show({ message: t('settings.security.oidc.unlinkedToast', { name: row.name }), timeoutMs: 4000 });
    } catch (err) {
      oidcError = errorMessage(err);
    } finally {
      oidcBusy = null;
    }
  }

  // --- Helpers ---

  /** `refused` words a 409 that keeps an admin's second factor. */
  function errorMessage(err: unknown, refused = 'settings.security.secondFactorRefused.change'): string {
    if (err instanceof ApiError) {
      const stranded = strandedAccounts(err.detail);
      return stranded ? t(refused, { accounts: stranded.join(', ') }) : err.message;
    }
    if (err instanceof Error) return err.message;
    return String(err);
  }
</script>

{#if !auth.principalId}
  <p class="muted">{t('settings.security.loadingSession')}</p>
{:else if principalLoading}
  <div class="spinner" role="status" aria-label={t('settings.security.loadingAria')}></div>
{:else if principalError}
  <p class="form-error" role="alert">{principalError}</p>
{:else}

  <!-- Introductory copy -->
  <div class="intro">
    <p>
      {t('settings.security.intro')}
    </p>
    <p class="intro-hint">
      {t('settings.security.introHint')}
    </p>
  </div>

  <!-- Change password -->
  <h3>{t('settings.security.changePassword')}</h3>
  <form class="sec-form" onsubmit={changePassword} novalidate>
    <!-- Hidden username field so password managers associate the new
         credential with this account (Chrome DOM warning, re #322). -->
    <input
      type="text"
      class="sr-only"
      autocomplete="username"
      value={principal?.canonical_email ?? ''}
      tabindex="-1"
      aria-hidden="true"
      readonly
    />

    <div class="field">
      <label for="sec-pw-current" class="label">{t('settings.security.currentPassword')}</label>
      <input
        id="sec-pw-current"
        type="password"
        class="input"
        autocomplete="current-password"
        bind:value={pwCurrent}
        disabled={pwSaving}
        required
      />
    </div>

    <div class="field">
      <label for="sec-pw-new" class="label">{t('settings.security.newPassword')}</label>
      <input
        id="sec-pw-new"
        type="password"
        class="input"
        autocomplete="new-password"
        bind:value={pwNew}
        disabled={pwSaving}
        required
      />
    </div>

    <div class="field">
      <label for="sec-pw-confirm" class="label">{t('settings.security.confirmNewPassword')}</label>
      <input
        id="sec-pw-confirm"
        type="password"
        class="input"
        autocomplete="new-password"
        bind:value={pwConfirm}
        disabled={pwSaving}
        required
      />
    </div>

    {#if pwError}
      <p class="form-error" role="alert">{pwError}</p>
    {/if}

    <div class="form-actions">
      <Button
        type="submit"
        variant="primary"
        disabled={pwSaving || !pwCurrent || !pwNew || !pwConfirm}
      >
        {pwSaving ? t('common.saving') : t('settings.security.changePwSubmit')}
      </Button>
    </div>
  </form>

  <!-- Two-factor authentication -->
  <h3>{t('settings.security.twoFactorHeading')}</h3>

  {#if totpEnabled}
    <!-- Enrolled state -->
    <div class="totp-status totp-on">
      {t('settings.security.twoFactorEnabled')}
    </div>

    <form
      class="field totp-disable-form"
      onsubmit={(e: SubmitEvent) => {
        e.preventDefault();
        void disableTOTP();
      }}
      novalidate
    >
      <label for="sec-totp-disable-pw" class="label">{t('settings.security.disable2faLabel')}</label>
      <div class="input-row">
        <input
          id="sec-totp-disable-pw"
          type="password"
          class="input"
          autocomplete="current-password"
          bind:value={totpDisablePassword}
          disabled={totpLoading}
        />
        <Button
          type="submit"
          variant="danger"
          disabled={totpLoading || !totpDisablePassword}
        >
          {totpLoading ? t('settings.security.disabling') : t('settings.security.disable2fa')}
        </Button>
      </div>
      {#if totpDisableError}
        <p class="form-error" role="alert">{totpDisableError}</p>
      {/if}
    </form>
  {:else}
    <!-- Not enrolled state -->
    <div class="totp-status">
      {t('settings.security.twoFactorDisabled')}
    </div>

    {#if !totpProvisioningUri}
      <div class="form-actions">
        <Button variant="primary" onclick={startEnroll} disabled={totpLoading}>
          {totpLoading ? t('settings.security.starting') : t('settings.security.enable2fa')}
        </Button>
      </div>
      {#if totpConfirmError}
        <p class="form-error" role="alert">{totpConfirmError}</p>
      {/if}
    {:else}
      <!-- Enrolment flow: QR + secret + confirm code -->
      <div class="totp-enroll">
        <p class="hint">
          {t('settings.security.scanHint')}
        </p>

        {#if totpQrSvg}
          <div class="totp-qr" aria-label={t('settings.security.qrAriaLabel')}>
            <!-- eslint-disable-next-line svelte/no-at-html-tags -->
            {@html totpQrSvg}
          </div>
        {/if}

        {#if totpSecret}
          <div class="field">
            <span class="label">{t('settings.security.manualEntryKey')}</span>
            <input
              type="text"
              class="input mono"
              readonly
              value={totpSecret}
              onclick={(e) => (e.currentTarget as HTMLInputElement).select()}
              aria-label={t('settings.security.totpSecretAria')}
            />
          </div>
        {/if}

        <div class="field">
          <label for="sec-totp-uri" class="label">{t('settings.security.provisioningUri')}</label>
          <input
            id="sec-totp-uri"
            type="text"
            class="input mono"
            readonly
            value={totpProvisioningUri}
            onclick={(e) => (e.currentTarget as HTMLInputElement).select()}
            aria-label={t('settings.security.provisioningUriAria')}
          />
        </div>

        <div class="totp-confirm-row">
          <input
            type="text"
            class="input input-narrow"
            inputmode="numeric"
            autocomplete="one-time-code"
            pattern="[0-9]*"
            placeholder={t('settings.security.codePlaceholder')}
            bind:value={totpCode}
            disabled={totpLoading}
            aria-label={t('settings.security.codeAria')}
          />
          <Button
            variant="primary"
            onclick={confirmEnroll}
            disabled={totpLoading || !totpCode}
          >
            {totpLoading ? t('settings.security.confirming') : t('settings.security.confirmEnroll')}
          </Button>
        </div>

        {#if totpConfirmError}
          <p class="form-error" role="alert">{totpConfirmError}</p>
        {/if}
      </div>
    {/if}
  {/if}

  {#if oidcRows.length > 0}
    <h3>{t('settings.security.oidc.heading')}</h3>
    <p class="hint oidc-hint">{t('settings.security.oidc.intro')}</p>

    {#if oidcOutcome}
      <p
        class={oidcOutcome.ok ? 'oidc-outcome' : 'form-error'}
        role={oidcOutcome.ok ? 'status' : 'alert'}
        data-testid="oidc-link-outcome"
      >
        {oidcOutcome.message}
      </p>
    {/if}

    <ul class="oidc-list" data-testid="oidc-provider-list">
      {#each oidcRows as row (row.id)}
        <li class="oidc-row">
          <div class="oidc-info">
            <span class="oidc-name">{row.name}</span>
            <span class="oidc-state">
              {#if row.link}
                {row.link.email_at_provider
                  ? t('settings.security.oidc.linkedAs', { account: row.link.email_at_provider })
                  : t('settings.security.oidc.linked')}
              {:else}
                {t('settings.security.oidc.notLinked')}
              {/if}
            </span>
          </div>
          {#if row.link}
            <Button
              variant="danger"
              onclick={() => void unlinkProvider(row)}
              disabled={oidcBusy !== null}
            >
              {t('settings.security.oidc.unlink')}
            </Button>
          {:else}
            <Button
              variant="primary"
              onclick={() => void linkProvider(row)}
              disabled={oidcBusy !== null}
            >
              {oidcBusy === row.id
                ? t('settings.security.oidc.redirecting')
                : t('settings.security.oidc.link')}
            </Button>
          {/if}
        </li>
      {/each}
    </ul>

    {#if oidcError}
      <p class="form-error" role="alert">{oidcError}</p>
    {/if}
  {/if}

{/if}

<style>
  .sec-form {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-04);
    max-width: 480px;
    margin-bottom: var(--spacing-06);
  }

  .field {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-02);
  }

  .label {
    font-size: var(--type-body-compact-01-size);
    font-weight: 600;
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
    min-height: var(--touch-min);
    transition: border-color var(--duration-fast-02) var(--easing-productive-enter);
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
  .mono {
    font-family: var(--font-mono);
    font-size: var(--type-code-01-size);
    letter-spacing: 0.03em;
  }
  .input-narrow {
    width: 140px;
    min-width: 0;
  }

  .form-error {
    font-size: var(--type-body-compact-01-size);
    color: var(--support-error);
    margin: 0;
    padding: var(--spacing-03) var(--spacing-04);
    background: color-mix(in srgb, var(--support-error) 10%, transparent);
    border-radius: var(--radius-md);
    border-left: 3px solid var(--support-error);
  }

  .form-actions {
    display: flex;
    justify-content: flex-start;
    gap: var(--spacing-04);
    margin-top: var(--spacing-02);
  }

  .totp-status {
    font-size: var(--type-body-compact-01-size);
    color: var(--text-secondary);
    padding: var(--spacing-03) var(--spacing-04);
    border-radius: var(--radius-md);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    margin-bottom: var(--spacing-04);
  }
  .totp-on {
    border-color: var(--support-success);
    color: var(--support-success);
    background: color-mix(in srgb, var(--support-success) 8%, transparent);
  }

  .totp-disable-form {
    max-width: 480px;
    margin-bottom: var(--spacing-04);
  }

  .totp-enroll {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-04);
    max-width: 480px;
  }

  .totp-qr {
    /* qrcode-svg emits a <svg width="320" height="320"> with no
     * viewBox -- the inner <rect> coords are in absolute "user
     * units" mapped 1:1 to those 320 px. A CSS-driven shrink would
     * clip the content rather than scale it. We render at natural
     * size (320 px) so every QR module gets ~5.6 px and the code
     * stays scannable for Google Authenticator + the iOS camera
     * (see SecurityForm's startEnroll() comment on the qrcode-svg
     * params). The panel has room: .totp-enroll caps at 480 px.
     */
    display: inline-block;
    background: #fff;
    padding: var(--spacing-03);
    border-radius: var(--radius-md);
  }
  :global(.totp-qr svg) {
    display: block;
  }

  .totp-confirm-row {
    display: flex;
    align-items: center;
    gap: var(--spacing-04);
  }

  .input-row {
    display: flex;
    gap: var(--spacing-04);
    align-items: center;
  }

  .spinner {
    width: 18px;
    height: 18px;
    border: 2px solid var(--layer-02);
    border-top-color: var(--interactive);
    border-radius: 50%;
    animation: spin 800ms linear infinite;
  }
  @keyframes spin {
    to { transform: rotate(360deg); }
  }
  @media (prefers-reduced-motion: reduce) {
    .spinner { animation: none; }
  }

  .intro {
    max-width: 720px;
    margin-bottom: var(--spacing-05);
    padding: var(--spacing-04) var(--spacing-05);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
  }
  .intro p {
    margin: 0;
    color: var(--text-secondary);
    font-size: var(--type-body-01-size);
    line-height: var(--type-body-01-line);
  }
  .intro p + p {
    margin-top: var(--spacing-03);
  }
  .intro .intro-hint {
    color: var(--text-helper);
    font-size: var(--type-body-compact-01-size);
    line-height: var(--type-body-compact-01-line);
  }

  .muted {
    color: var(--text-helper);
    font-style: italic;
  }

  .hint {
    color: var(--text-helper);
    font-size: var(--type-body-compact-01-size);
    margin: 0;
  }

  .oidc-hint {
    max-width: 720px;
    margin-bottom: var(--spacing-04);
  }

  .oidc-outcome {
    max-width: 720px;
    font-size: var(--type-body-compact-01-size);
    color: var(--support-success);
    margin: 0 0 var(--spacing-04);
    padding: var(--spacing-03) var(--spacing-04);
    background: color-mix(in srgb, var(--support-success) 8%, transparent);
    border-radius: var(--radius-md);
    border-left: 3px solid var(--support-success);
  }

  .oidc-list {
    list-style: none;
    margin: 0 0 var(--spacing-04);
    padding: 0;
    max-width: 720px;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-03);
  }

  .oidc-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-04);
    padding: var(--spacing-03) var(--spacing-04);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
  }

  .oidc-info {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-01);
    min-width: 0;
  }

  .oidc-name {
    font-weight: 600;
    color: var(--text-primary);
  }

  .oidc-state {
    font-size: var(--type-body-compact-01-size);
    color: var(--text-secondary);
    overflow-wrap: anywhere;
  }

  .sr-only {
    position: absolute;
    width: 1px;
    height: 1px;
    padding: 0;
    margin: -1px;
    overflow: hidden;
    clip: rect(0, 0, 0, 0);
    white-space: nowrap;
    border: 0;
  }

</style>
