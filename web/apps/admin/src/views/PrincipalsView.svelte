<script lang="ts">
  import { principals, type CreatePrincipalPayload } from '../lib/principals/principals.svelte';
  import { router } from '../lib/router/router.svelte';
  import Dialog from '../lib/ui/Dialog.svelte';
  import { formatDateOnly } from '../lib/format';
  import { t } from '../lib/i18n/i18n.svelte';

  let createOpen = $state(false);
  let createEmail = $state('');
  let createPassword = $state('');
  let createAutoPassword = $state(false);
  let createDisplayName = $state('');
  let createAdmin = $state(false);
  let createError = $state<string | null>(null);
  let createNotice = $state<string | null>(null);
  let createSubmitting = $state(false);

  $effect(() => {
    if (principals.status === 'idle') {
      void principals.load();
    }
  });

  function openCreate(): void {
    createEmail = '';
    createPassword = '';
    createAutoPassword = false;
    createDisplayName = '';
    createAdmin = false;
    createError = null;
    createNotice = null;
    createOpen = true;
  }

  function formatDate(iso: string): string {
    return formatDateOnly(iso);
  }

  function generatePassword(): string {
    const chars = 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@#$%^&*';
    const arr = new Uint8Array(20);
    crypto.getRandomValues(arr);
    return Array.from(arr, (b) => chars[b % chars.length]).join('');
  }

  $effect(() => {
    if (createAutoPassword) {
      createPassword = generatePassword();
    }
  });

  async function handleCreate(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (createSubmitting) return;
    createError = null;
    createNotice = null;
    createSubmitting = true;

    const payload: CreatePrincipalPayload = {
      email: createEmail.trim(),
      password: createPassword,
      display_name: createDisplayName.trim() || undefined,
      admin: createAdmin || undefined,
    };

    const result = await principals.create(payload);
    createSubmitting = false;

    if (!result.ok) {
      createError = result.errorMessage;
      return;
    }

    if (result.adminPending) {
      createNotice = t('principals.create.adminPending', { email: payload.email });
    }

    // Keep modal open so the operator can create more principals.
    createEmail = '';
    createPassword = '';
    createAutoPassword = false;
    createDisplayName = '';
    createAdmin = false;
    createError = null;
  }
</script>

<div class="principals-page">
  <div class="page-header">
    <div class="page-header-left">
      <h1 class="page-title">{t('principals.title')}</h1>
      {#if principals.status === 'loading'}
        <div class="spinner" role="status" aria-label={t('common.loading')}></div>
      {/if}
    </div>
    <div class="page-header-right">
      <input
        type="search"
        class="search-input"
        placeholder={t('principals.filterPlaceholder')}
        bind:value={principals.search}
        aria-label={t('principals.filterAriaLabel')}
      />
      <button type="button" class="btn-primary" onclick={openCreate}>
        {t('principals.newPrincipal')}
      </button>
    </div>
  </div>

  {#if principals.errorMessage && principals.status === 'error'}
    <div class="page-error" role="alert">{principals.errorMessage}</div>
  {/if}

  {#if principals.status === 'ready' || principals.items.length > 0}
    <div class="table-wrapper">
      <table class="table">
        <thead>
          <tr>
            <th class="col-email">{t('principals.table.email')}</th>
            <th class="col-name">{t('principals.table.displayName')}</th>
            <th class="col-flags">{t('principals.table.flags')}</th>
            <th class="col-created">{t('principals.table.created')}</th>
          </tr>
        </thead>
        <tbody>
          {#each principals.filtered as p (p.id)}
            <tr class="table-row" onclick={() => router.navigate(`/principals/${p.id}`)}>
              <td class="col-email">
                <span class="email-text">{p.canonical_email}</span>
              </td>
              <td class="col-name">{p.display_name || ''}</td>
              <td class="col-flags">
                <div class="chips">
                  {#if p.flags.includes('admin')}
                    <span class="chip chip-admin">{t('principals.flag.admin')}</span>
                  {/if}
                  {#if p.flags.includes('totp_enabled')}
                    <span class="chip chip-totp">{t('principals.flag.totp')}</span>
                  {/if}
                  {#if p.flags.includes('disabled')}
                    <span class="chip chip-disabled">{t('principals.flag.disabled')}</span>
                  {/if}
                </div>
              </td>
              <td class="col-created">{formatDate(p.created_at)}</td>
            </tr>
          {:else}
            <tr>
              <td colspan="4" class="empty-row">
                {principals.search ? t('principals.noMatch') : t('principals.empty')}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>

    {#if principals.hasMore}
      <div class="load-more">
        <button
          type="button"
          class="btn-secondary"
          onclick={() => void principals.loadMore()}
          disabled={principals.status === 'loading'}
        >
          {principals.status === 'loading' ? t('common.loading') : t('principals.loadMore')}
        </button>
      </div>
    {/if}
  {:else if principals.status !== 'loading' && principals.status !== 'idle'}
    <p class="empty-state">{t('principals.empty')}</p>
  {/if}
</div>

<!-- Create principal dialog -->
<Dialog bind:open={createOpen} title={t('principals.create.title')} width="520px">
  <form class="create-form" onsubmit={handleCreate} novalidate>
    <div class="field">
      <label for="cp-email" class="label">{t('principals.create.email')}</label>
      <input
        id="cp-email"
        data-stepup-keep
        type="email"
        class="input"
        autocomplete="off"
        required
        bind:value={createEmail}
        disabled={createSubmitting}
      />
    </div>

    <div class="field">
      <label for="cp-display-name" class="label">{t('principals.create.displayName')}</label>
      <input
        id="cp-display-name"
        data-stepup-keep
        type="text"
        class="input"
        bind:value={createDisplayName}
        disabled={createSubmitting}
      />
    </div>

    <div class="field">
      <div class="password-header">
        <label for="cp-password" class="label">{t('principals.create.password')}</label>
        <label class="auto-label">
          <input
            type="checkbox"
            bind:checked={createAutoPassword}
            disabled={createSubmitting}
          />
          {t('principals.create.autoGenerate')}
        </label>
      </div>
      <input
        id="cp-password"
        type={createAutoPassword ? 'text' : 'password'}
        class="input input-mono"
        autocomplete="new-password"
        required
        readonly={createAutoPassword}
        bind:value={createPassword}
        disabled={createSubmitting}
      />
    </div>

    <div class="field-check">
      <label class="check-label">
        <input
          type="checkbox"
          bind:checked={createAdmin}
          disabled={createSubmitting}
        />
        {t('principals.create.grantAdmin')}
      </label>
    </div>

    {#if createError}
      <p class="form-error" role="alert">{createError}</p>
    {/if}
    {#if createNotice}
      <p class="form-notice" role="status">{createNotice}</p>
    {/if}

    <div class="form-actions">
      <button
        type="button"
        class="btn-secondary"
        onclick={() => { createOpen = false; }}
        disabled={createSubmitting}
      >
        {t('common.cancel')}
      </button>
      <button type="submit" class="btn-primary" disabled={createSubmitting}>
        {createSubmitting ? t('principals.create.submitting') : t('principals.create.submit')}
      </button>
    </div>
  </form>
</Dialog>

<style>
  .principals-page {
    max-width: 1100px;
  }

  .page-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-05);
    flex-wrap: wrap;
    margin-bottom: var(--spacing-06);
  }

  .page-header-left {
    display: flex;
    align-items: center;
    gap: var(--spacing-04);
  }

  .page-header-right {
    display: flex;
    align-items: center;
    gap: var(--spacing-04);
  }

  .page-title {
    font-size: var(--type-heading-03-size);
    line-height: var(--type-heading-03-line);
    font-weight: var(--type-heading-03-weight);
    color: var(--text-primary);
    margin: 0;
  }

  .spinner {
    width: 18px;
    height: 18px;
    border: 2px solid var(--layer-02);
    border-top-color: var(--interactive);
    border-radius: 50%;
    animation: spin 800ms linear infinite;
    flex-shrink: 0;
  }
  @keyframes spin {
    to { transform: rotate(360deg); }
  }
  @media (prefers-reduced-motion: reduce) {
    .spinner { animation: none; }
  }

  .search-input {
    padding: var(--spacing-02) var(--spacing-04);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    color: var(--text-primary);
    font-family: var(--font-sans);
    font-size: var(--type-body-compact-01-size);
    min-height: var(--touch-min);
    width: 220px;
    transition: border-color var(--duration-fast-02) var(--easing-productive-enter);
  }
  .search-input:focus {
    outline: 2px solid var(--focus);
    outline-offset: -2px;
    border-color: var(--interactive);
  }

  .page-error {
    font-size: var(--type-body-compact-01-size);
    color: var(--support-error);
    padding: var(--spacing-03) var(--spacing-04);
    background: color-mix(in srgb, var(--support-error) 10%, transparent);
    border-radius: var(--radius-md);
    border-left: 3px solid var(--support-error);
    margin-bottom: var(--spacing-06);
  }

  .table-wrapper {
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-lg);
    overflow: hidden;
  }

  .table {
    width: 100%;
    border-collapse: collapse;
  }

  .table thead tr {
    border-bottom: 1px solid var(--border-subtle-01);
  }

  .table th {
    text-align: left;
    padding: var(--spacing-03) var(--spacing-05);
    font-size: var(--type-body-compact-01-size);
    font-weight: 600;
    color: var(--text-secondary);
    white-space: nowrap;
    background: var(--layer-01);
  }

  .table-row {
    cursor: pointer;
    border-bottom: 1px solid var(--border-subtle-01);
    transition: background var(--duration-fast-02) var(--easing-productive-enter);
  }
  .table-row:last-child {
    border-bottom: none;
  }
  .table-row:hover {
    background: var(--layer-02);
  }

  .table td {
    padding: var(--spacing-03) var(--spacing-05);
    font-size: var(--type-body-compact-01-size);
    color: var(--text-primary);
    vertical-align: middle;
  }

  .col-email { width: 40%; }
  .col-name { width: 25%; }
  .col-flags { width: 20%; }
  .col-created { width: 15%; white-space: nowrap; }

  .email-text {
    font-family: var(--font-mono);
    font-size: var(--type-code-01-size);
  }

  .chips {
    display: flex;
    gap: var(--spacing-02);
    flex-wrap: wrap;
  }

  .chip {
    display: inline-block;
    padding: 1px var(--spacing-02);
    border-radius: var(--radius-pill);
    font-size: 11px;
    font-weight: 600;
    line-height: 18px;
  }

  .chip-admin {
    background: color-mix(in srgb, var(--interactive) 15%, transparent);
    color: var(--interactive);
  }

  .chip-totp {
    background: color-mix(in srgb, var(--support-success) 15%, transparent);
    color: var(--support-success);
  }

  .chip-disabled {
    background: color-mix(in srgb, var(--support-warning) 15%, transparent);
    color: var(--support-warning);
  }

  .empty-row {
    padding: var(--spacing-07) var(--spacing-05) !important;
    text-align: center;
    color: var(--text-helper);
  }

  .empty-state {
    color: var(--text-helper);
    font-size: var(--type-body-01-size);
  }

  .load-more {
    margin-top: var(--spacing-05);
    text-align: center;
  }

  /* Create form */
  .create-form {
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
    font-weight: 600;
    color: var(--text-secondary);
  }

  .input {
    width: 100%;
    box-sizing: border-box;
    padding: var(--spacing-03) var(--spacing-04);
    background: var(--layer-02);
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
  .input-mono {
    font-family: var(--font-mono);
    font-size: var(--type-code-02-size);
    letter-spacing: 0.05em;
  }

  .password-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-04);
  }

  .auto-label {
    display: flex;
    align-items: center;
    gap: var(--spacing-02);
    font-size: var(--type-body-compact-01-size);
    color: var(--text-secondary);
    cursor: pointer;
  }

  .field-check {
    display: flex;
    align-items: center;
  }

  .check-label {
    display: flex;
    align-items: center;
    gap: var(--spacing-03);
    font-size: var(--type-body-compact-01-size);
    color: var(--text-secondary);
    cursor: pointer;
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

  .form-notice {
    font-size: var(--type-body-compact-01-size);
    color: var(--text-primary);
    padding: var(--spacing-03) var(--spacing-04);
    background: var(--layer-01);
    border-left: 3px solid var(--interactive);
    border-radius: var(--radius-md);
    margin: 0;
  }

  .form-actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--spacing-04);
    padding-top: var(--spacing-02);
  }

  .btn-primary {
    padding: var(--spacing-03) var(--spacing-06);
    background: var(--interactive);
    color: var(--text-on-color);
    border-radius: var(--radius-md);
    font-family: var(--font-sans);
    font-size: var(--type-body-compact-01-size);
    font-weight: 600;
    min-height: var(--touch-min);
    cursor: pointer;
    border: none;
    transition: filter var(--duration-fast-02) var(--easing-productive-enter),
      opacity var(--duration-fast-02) var(--easing-productive-enter);
    white-space: nowrap;
  }
  .btn-primary:hover:not(:disabled) {
    filter: brightness(1.1);
  }
  .btn-primary:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }

  .btn-secondary {
    padding: var(--spacing-03) var(--spacing-06);
    background: var(--layer-02);
    color: var(--text-primary);
    border-radius: var(--radius-md);
    font-family: var(--font-sans);
    font-size: var(--type-body-compact-01-size);
    font-weight: 500;
    min-height: var(--touch-min);
    cursor: pointer;
    border: 1px solid var(--border-subtle-01);
    transition: background var(--duration-fast-02) var(--easing-productive-enter);
    white-space: nowrap;
  }
  .btn-secondary:hover:not(:disabled) {
    background: var(--layer-03);
  }
  .btn-secondary:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }
</style>
