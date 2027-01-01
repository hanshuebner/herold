<script lang="ts">
  import {
    domainDetail,
    type AliasRecord,
    type CreateAliasPayload,
    type UpdateAliasPayload,
  } from '../lib/domains/domain-detail.svelte';
  import { router } from '../lib/router/router.svelte';
  import Dialog from '../lib/ui/Dialog.svelte';
  import Tabs from '../lib/ui/Tabs.svelte';
  import { formatDateOnly } from '../lib/format';
  import { t } from '../lib/i18n/i18n.svelte';

  interface Props {
    name: string;
  }
  let { name }: Props = $props();

  $effect(() => {
    void domainDetail.load(name);
  });

  // Addresses up to this length stay on one line; longer ones wrap.
  const SHORT_ADDRESS = 30;

  let activeTab = $state('aliases');
  const tabs = $derived([
    { value: 'aliases', label: t('domainDetail.tabs.aliases') },
    { value: 'domain', label: t('domainDetail.tabs.domain') },
  ]);

  // --- Delete domain ---
  let deleteConfirmName = $state('');
  let deleteError = $state<string | null>(null);
  let deleteSubmitting = $state(false);

  async function deleteDomain(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (deleteSubmitting) return;
    if (deleteConfirmName !== name) {
      deleteError = t('domainDetail.danger.nameMismatch');
      return;
    }
    deleteSubmitting = true;
    deleteError = null;
    const result = await domainDetail.deleteDomain(name);
    deleteSubmitting = false;
    if (!result.ok) {
      deleteError = result.errorMessage;
    } else {
      router.navigate('/domains');
    }
  }

  // --- Alias dialog (create and edit) ---
  // The target is either an internal principal or an arbitrary
  // external email address (re #181); aliasTargetMode selects which
  // input the operator sees.
  type AliasTargetMode = 'principal' | 'external';
  let aliasOpen = $state(false);
  let aliasTargetMode = $state<AliasTargetMode>('principal');
  let aliasLocal = $state('');
  let aliasPrincipalSearch = $state('');
  let aliasPrincipalId = $state<number | null>(null);
  let aliasPrincipalEmail = $state('');
  let aliasExternalAddress = $state('');
  let aliasExpiresAt = $state('');
  let aliasError = $state<string | null>(null);
  let aliasSubmitting = $state(false);
  // The alias being edited; null while the dialog creates one.
  let editing = $state<AliasRecord | null>(null);
  let expiresInput = $state<HTMLInputElement | null>(null);

  // Simple shape check so the submit button can gate on validity without
  // duplicating the server's authoritative net/mail parsing.
  const EMAIL_PATTERN = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
  function isValidExternalAddress(addr: string): boolean {
    return EMAIL_PATTERN.test(addr.trim());
  }

  function setAliasTargetMode(mode: AliasTargetMode): void {
    aliasTargetMode = mode;
    aliasError = null;
  }

  // Simple principal lookup for the autocomplete.
  interface PrincipalOption {
    id: number;
    email: string;
  }
  let principalOptions = $state<PrincipalOption[]>([]);
  let principalSearching = $state(false);
  let principalDropdownOpen = $state(false);

  /** ISO timestamp as a datetime-local value in the browser's time zone. */
  function toLocalInput(iso: string | null | undefined): string {
    if (!iso) return '';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return '';
    return new Date(d.getTime() - d.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
  }

  function openAlias(): void {
    if (principalSearchTimer !== null) clearTimeout(principalSearchTimer);
    editing = null;
    aliasTargetMode = 'principal';
    aliasLocal = '';
    aliasPrincipalSearch = '';
    aliasPrincipalId = null;
    aliasPrincipalEmail = '';
    aliasExternalAddress = '';
    aliasExpiresAt = '';
    aliasError = null;
    principalOptions = [];
    principalDropdownOpen = false;
    aliasOpen = true;
  }

  function openEdit(alias: AliasRecord): void {
    openAlias();
    editing = alias;
    aliasLocal = alias.local;
    aliasExpiresAt = toLocalInput(alias.expires_at);
    if (alias.target_address) {
      aliasTargetMode = 'external';
      aliasExternalAddress = alias.target_address;
    } else if (alias.target_principal_id !== undefined) {
      aliasPrincipalId = alias.target_principal_id;
      aliasPrincipalEmail = alias.target_email ?? '';
      aliasPrincipalSearch = aliasPrincipalEmail;
    }
  }

  let principalSearchTimer: ReturnType<typeof setTimeout> | null = null;

  function onPrincipalInput(): void {
    aliasPrincipalId = null;
    aliasPrincipalEmail = '';
    principalDropdownOpen = false;
    if (principalSearchTimer !== null) {
      clearTimeout(principalSearchTimer);
    }
    if (!aliasPrincipalSearch.trim()) {
      principalOptions = [];
      return;
    }
    principalSearchTimer = setTimeout(() => {
      void fetchPrincipals(aliasPrincipalSearch.trim());
    }, 200);
  }

  async function fetchPrincipals(query: string): Promise<void> {
    principalSearching = true;
    try {
      const res = await fetch(
        `/api/v1/principals?limit=20`,
        { credentials: 'include', headers: { Accept: 'application/json' } },
      );
      if (!res.ok) {
        principalOptions = [];
        return;
      }
      const data = (await res.json()) as { items?: Array<{ id: number; email?: string; canonical_email?: string }> };
      const needle = query.toLowerCase();
      principalOptions = (data.items ?? [])
        .filter((p) => {
          const email = p.email ?? p.canonical_email ?? '';
          return email.toLowerCase().includes(needle);
        })
        .map((p) => ({ id: Number(p.id), email: p.email ?? p.canonical_email ?? '' }))
        .slice(0, 8);
      principalDropdownOpen = principalOptions.length > 0;
    } finally {
      principalSearching = false;
    }
  }

  function selectPrincipal(opt: PrincipalOption): void {
    aliasPrincipalId = opt.id;
    aliasPrincipalEmail = opt.email;
    aliasPrincipalSearch = opt.email;
    principalDropdownOpen = false;
  }

  async function handleSubmitAlias(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    if (aliasSubmitting) return;

    const target: Pick<CreateAliasPayload, 'target_principal_id' | 'target_address'> = {};
    if (aliasTargetMode === 'principal') {
      if (!aliasPrincipalId) {
        aliasError = t('domainDetail.alias.selectPrincipal');
        return;
      }
      target.target_principal_id = aliasPrincipalId;
    } else {
      const addr = aliasExternalAddress.trim().toLowerCase();
      if (!isValidExternalAddress(addr)) {
        aliasError = t('domainDetail.alias.enterExternalAddress');
        return;
      }
      target.target_address = addr;
    }
    // A partly filled datetime field reports an empty value.
    if (expiresInput?.validity?.badInput) {
      aliasError = t('domainDetail.alias.incompleteExpiry');
      return;
    }
    const expiresAt = aliasExpiresAt ? new Date(aliasExpiresAt).toISOString() : null;

    const original = editing;
    let changes: UpdateAliasPayload = {};
    if (original) {
      const targetChanged =
        target.target_address !== undefined
          ? target.target_address !== original.target_address?.toLowerCase()
          : target.target_principal_id !== original.target_principal_id;
      if (targetChanged) changes = { ...target };
      // Compared as field values, which carry minute precision.
      if (aliasExpiresAt !== toLocalInput(original.expires_at)) changes.expires_at = expiresAt;
      if (Object.keys(changes).length === 0) {
        aliasOpen = false;
        return;
      }
    }

    aliasError = null;
    aliasSubmitting = true;

    const result = original
      ? await domainDetail.updateAlias(original.id, changes)
      : await domainDetail.createAlias({
          local: aliasLocal.trim().toLowerCase(),
          domain: name,
          ...target,
          ...(expiresAt ? { expires_at: expiresAt } : {}),
        });
    aliasSubmitting = false;

    if (!result.ok) {
      aliasError = result.errorMessage;
      return;
    }
    aliasOpen = false;
  }

  // --- Inline alias delete confirmation ---
  let deleteAliasConfirmId = $state<string | null>(null);
  let deleteAliasError = $state<string | null>(null);

  async function confirmDeleteAlias(id: string): Promise<void> {
    deleteAliasError = null;
    const result = await domainDetail.deleteAlias(id);
    if (!result.ok) {
      deleteAliasError = result.errorMessage;
    }
    deleteAliasConfirmId = null;
  }

  // The alias whose delete button takes the focus back after a cancel.
  let refocusDeleteId = $state<string | null>(null);

  function focusWhen(node: HTMLElement, wanted: boolean): void {
    if (wanted) node.focus();
  }

  function cancelDeleteAlias(id: string): void {
    refocusDeleteId = id;
    deleteAliasConfirmId = null;
  }
</script>

<div class="detail-page">
  <div class="page-header">
    {#if domainDetail.domain}
      <h1 class="page-title">{domainDetail.domain.name}</h1>
    {:else if domainDetail.status === 'loading'}
      <div class="spinner" role="status" aria-label={t('common.loading')}></div>
    {/if}
  </div>

  {#if domainDetail.status === 'error'}
    <div class="page-error" role="alert">{domainDetail.errorMessage}</div>
  {/if}

  {#if domainDetail.status === 'ready' && domainDetail.domain}
    <Tabs bind:value={activeTab} {tabs}>
    {#if activeTab === 'aliases'}
    <div class="section">
      <div class="section-header">
        <h2 class="section-title">{t('domainDetail.aliases.title')}</h2>
        <button type="button" class="btn-primary" onclick={openAlias}>
          {t('domainDetail.aliases.new')}
        </button>
      </div>

      {#if deleteAliasError}
        <div class="page-error" role="alert">{deleteAliasError}</div>
      {/if}

      <div class="table-wrapper">
        <table class="table">
          <thead>
            <tr>
              <th>{t('domainDetail.aliases.table.local')}</th>
              <th>{t('domainDetail.aliases.table.type')}</th>
              <th>{t('domainDetail.aliases.table.target')}</th>
              <th>{t('domainDetail.aliases.table.expires')}</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            {#each domainDetail.aliases as alias (alias.id)}
              {@const address = `${alias.local}@${alias.domain}`}
              <tr class="table-row">
                <td class="col-local">
                  <span class="mono alias-address" class:short={address.length <= SHORT_ADDRESS}>
                    {address}
                  </span>
                </td>
                <td class="col-type">
                  <span class="type-badge">
                    {alias.target_address
                      ? t('domainDetail.aliases.typeExternal')
                      : t('domainDetail.aliases.typeInternal')}
                  </span>
                </td>
                <td class="col-target">
                  {#if alias.target_address ?? alias.target_email}
                    {@const target = alias.target_address ?? alias.target_email ?? ''}
                    {@const parts = target.split('@')}
                    <!-- A long address breaks after the "@" first. -->
                    <span class="mono" class:short={target.length <= SHORT_ADDRESS}
                      >{parts[0]}@<wbr />{parts.slice(1).join('@')}</span
                    >
                  {:else}
                    <span class="unknown-target">{t('domainDetail.aliases.targetUnknown')}</span>
                  {/if}
                </td>
                <td class="col-expires">{formatDateOnly(alias.expires_at)}</td>
                <td class="col-actions">
                  {#if deleteAliasConfirmId === alias.id}
                    <div class="inline-confirm">
                      <span class="confirm-label">{t('domainDetail.aliases.deleteConfirm')}</span>
                      <button
                        type="button"
                        class="btn-danger-sm"
                        use:focusWhen={true}
                        onclick={() => void confirmDeleteAlias(alias.id)}
                      >
                        {t('domainDetail.aliases.confirm')}
                      </button>
                      <button
                        type="button"
                        class="btn-ghost-sm"
                        onclick={() => cancelDeleteAlias(alias.id)}
                      >
                        {t('common.cancel')}
                      </button>
                    </div>
                  {:else}
                    <div class="row-actions">
                      <button type="button" class="btn-ghost-sm" onclick={() => openEdit(alias)}>
                        {t('domainDetail.aliases.edit')}
                      </button>
                      <button
                        type="button"
                        class="btn-ghost-sm"
                        use:focusWhen={refocusDeleteId === alias.id}
                        onclick={() => {
                          refocusDeleteId = null;
                          deleteAliasConfirmId = alias.id;
                          deleteAliasError = null;
                        }}
                      >
                        {t('domainDetail.aliases.delete')}
                      </button>
                    </div>
                  {/if}
                </td>
              </tr>
            {:else}
              <tr>
                <td colspan="5" class="empty-row">{t('domainDetail.aliases.empty')}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    </div>
    {:else}
    <!-- Delete domain zone -->
    <div class="danger-zone" id="delete-zone">
      <h3 class="danger-title">{t('domainDetail.danger.title')}</h3>
      <p class="danger-desc">
        {t('domainDetail.danger.description')}
      </p>
      <form class="danger-form" onsubmit={deleteDomain} novalidate>
        <label for="dd-confirm" class="label">
          {t('domainDetail.danger.confirmLabel')} <strong class="mono">{domainDetail.domain.name}</strong>
        </label>
        <div class="input-row">
          <input
            id="dd-confirm"
            type="text"
            class="input input-mono"
            placeholder={domainDetail.domain.name}
            bind:value={deleteConfirmName}
            disabled={deleteSubmitting}
            autocomplete="off"
          />
          <button
            type="submit"
            class="btn-danger"
            disabled={deleteSubmitting || deleteConfirmName !== domainDetail.domain.name}
          >
            {deleteSubmitting ? t('domainDetail.danger.deleting') : t('domainDetail.danger.delete')}
          </button>
        </div>
        {#if deleteError}
          <p class="form-error" role="alert">{deleteError}</p>
        {/if}
      </form>
    </div>
    {/if}
    </Tabs>
  {/if}
</div>

<!-- Alias dialog -->
<Dialog
  bind:open={aliasOpen}
  title={editing ? t('domainDetail.alias.editTitle') : t('domainDetail.alias.dialogTitle')}
  width="520px"
>
  <form class="create-form" onsubmit={handleSubmitAlias} novalidate>
    <div class="field">
      <label for="ca-local" class="label">{t('domainDetail.alias.local')}</label>
      <div class="alias-address-row">
        <input
          id="ca-local"
          type="text"
          class="input input-mono"
          placeholder="postmaster"
          required
          bind:value={aliasLocal}
          readonly={editing !== null}
          disabled={aliasSubmitting}
        />
        <span class="at-domain">@{name}</span>
      </div>
    </div>

    <div class="field">
      <span class="label" id="ca-target-label">{t('domainDetail.alias.targetLabel')}</span>
      <div class="target-mode-toggle" role="radiogroup" aria-labelledby="ca-target-label">
        <button
          type="button"
          class="mode-btn"
          class:active={aliasTargetMode === 'principal'}
          role="radio"
          aria-checked={aliasTargetMode === 'principal'}
          onclick={() => setAliasTargetMode('principal')}
          disabled={aliasSubmitting}
        >
          {t('domainDetail.alias.modePrincipal')}
        </button>
        <button
          type="button"
          class="mode-btn"
          class:active={aliasTargetMode === 'external'}
          role="radio"
          aria-checked={aliasTargetMode === 'external'}
          onclick={() => setAliasTargetMode('external')}
          disabled={aliasSubmitting}
        >
          {t('domainDetail.alias.modeExternal')}
        </button>
      </div>

      {#if aliasTargetMode === 'principal'}
        <div class="autocomplete-wrapper">
          <input
            id="ca-principal"
            type="text"
            class="input"
            placeholder={t('domainDetail.alias.searchPlaceholder')}
            autocomplete="off"
            bind:value={aliasPrincipalSearch}
            oninput={onPrincipalInput}
            disabled={aliasSubmitting}
          />
          {#if principalSearching}
            <div class="ac-spinner" aria-label={t('domainDetail.alias.searching')}></div>
          {/if}
          {#if principalDropdownOpen && principalOptions.length > 0}
            <ul class="ac-dropdown" role="listbox" aria-label={t('domainDetail.alias.optionsAriaLabel')}>
              {#each principalOptions as opt (opt.id)}
                <li
                  class="ac-option"
                  role="option"
                  tabindex="0"
                  aria-selected={aliasPrincipalId === opt.id}
                  onclick={() => selectPrincipal(opt)}
                  onkeydown={(e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); selectPrincipal(opt); } }}
                >
                  <span class="ac-email">{opt.email}</span>
                </li>
              {/each}
            </ul>
          {/if}
        </div>
        {#if aliasPrincipalId}
          <p class="field-hint">
            {aliasPrincipalEmail
              ? t('domainDetail.alias.selected', { email: aliasPrincipalEmail })
              : t('domainDetail.alias.keepsAccount')}
          </p>
        {/if}
      {:else}
        <input
          id="ca-external"
          type="email"
          class="input"
          placeholder={t('domainDetail.alias.externalPlaceholder')}
          autocomplete="off"
          bind:value={aliasExternalAddress}
          disabled={aliasSubmitting}
        />
      {/if}
    </div>

    <div class="field">
      <label for="ca-expires" class="label">{t('domainDetail.alias.expiresAt')}</label>
      <input
        id="ca-expires"
        type="datetime-local"
        class="input"
        bind:this={expiresInput}
        bind:value={aliasExpiresAt}
        disabled={aliasSubmitting}
      />
    </div>

    {#if aliasError}
      <p class="form-error" role="alert">{aliasError}</p>
    {/if}

    <div class="form-actions">
      <button
        type="button"
        class="btn-secondary"
        onclick={() => { aliasOpen = false; }}
        disabled={aliasSubmitting}
      >
        {t('common.cancel')}
      </button>
      <button
        type="submit"
        class="btn-primary"
        disabled={aliasSubmitting ||
          !aliasLocal.trim() ||
          (aliasTargetMode === 'principal' ? !aliasPrincipalId : !isValidExternalAddress(aliasExternalAddress))}
      >
        {#if editing}
          {aliasSubmitting ? t('common.saving') : t('common.save')}
        {:else}
          {aliasSubmitting ? t('domainDetail.alias.creating') : t('domainDetail.alias.create')}
        {/if}
      </button>
    </div>
  </form>
</Dialog>

<style>
  .detail-page {
    max-width: 1200px;
  }

  .page-header {
    margin-bottom: var(--spacing-05);
  }

  .page-title {
    font-size: var(--type-heading-03-size);
    line-height: var(--type-heading-03-line);
    font-weight: var(--type-heading-03-weight);
    color: var(--text-primary);
    margin: 0;
    font-family: var(--font-mono);
    word-break: break-all;
  }

  .spinner {
    width: 18px;
    height: 18px;
    border: 2px solid var(--layer-02);
    border-top-color: var(--interactive);
    border-radius: 50%;
    animation: spin 800ms linear infinite;
    flex-shrink: 0;
    margin-top: 6px;
  }
  @keyframes spin {
    to { transform: rotate(360deg); }
  }
  @media (prefers-reduced-motion: reduce) {
    .spinner { animation: none; }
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

  /* Section */
  .section {
    margin-bottom: var(--spacing-08);
  }

  .section-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-04);
    margin-bottom: var(--spacing-05);
  }

  .section-title {
    font-size: var(--type-heading-02-size);
    line-height: var(--type-heading-02-line);
    font-weight: var(--type-heading-02-weight);
    color: var(--text-primary);
    margin: 0;
  }

  /* Table */
  .table-wrapper {
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-lg);
    overflow-x: auto;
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
    padding: var(--spacing-03) var(--spacing-04);
    font-size: var(--type-body-compact-01-size);
    font-weight: 600;
    color: var(--text-secondary);
    white-space: nowrap;
    background: var(--layer-01);
  }

  .table-row {
    border-bottom: 1px solid var(--border-subtle-01);
  }
  .table-row:last-child {
    border-bottom: none;
  }
  .table-row:hover {
    background: var(--layer-02);
  }

  .table td {
    padding: var(--spacing-03) var(--spacing-04);
    font-size: var(--type-body-compact-01-size);
    color: var(--text-primary);
    vertical-align: middle;
  }

  .col-type,
  .col-expires,
  .short {
    white-space: nowrap;
  }
  /* Equal shares of the width the other columns leave. */
  .col-local,
  .col-target {
    width: 40%;
    overflow-wrap: anywhere;
  }
  .col-actions {
    width: 1%;
    white-space: nowrap;
    text-align: right;
  }

  /* Transparent at rest, so the buttons stay focusable and readable. */
  .row-actions {
    display: flex;
    gap: var(--spacing-02);
    justify-content: flex-end;
    opacity: 0;
  }
  .table-row:hover .row-actions,
  .table-row:focus-within .row-actions {
    opacity: 1;
  }
  @media (hover: none) {
    .row-actions {
      opacity: 1;
    }
  }

  /* Stacked buttons leave the width to the addresses. */
  @media (min-width: 641px) and (max-width: 1199px) {
    .row-actions,
    .inline-confirm {
      flex-direction: column;
      align-items: flex-end;
    }
  }

  .unknown-target {
    color: var(--text-helper);
  }

  .mono {
    font-family: var(--font-mono);
    font-size: var(--type-code-01-size);
  }

  .type-badge {
    display: inline-block;
    padding: 1px var(--spacing-02);
    font-size: var(--type-helper-text-01-size);
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.02em;
    color: var(--text-secondary);
    background: var(--layer-02);
    border-radius: var(--radius-sm);
  }

  .empty-row {
    padding: var(--spacing-07) var(--spacing-05) !important;
    text-align: center;
    color: var(--text-helper);
  }

  /* Narrow screens: one block per alias. */
  @media (max-width: 640px) {
    .table,
    .table tbody,
    .table tr,
    .table td {
      display: block;
    }
    .table thead {
      position: absolute;
      width: 1px;
      height: 1px;
      overflow: hidden;
      clip-path: inset(50%);
    }
    .table-row {
      padding: var(--spacing-03) 0;
    }
    .table td {
      padding: var(--spacing-01) var(--spacing-04);
    }
    .alias-address {
      overflow-wrap: anywhere;
    }
    .alias-address:not(.short) {
      white-space: normal;
    }
    .table td.col-expires:empty {
      display: none;
    }
    .col-local,
    .col-target,
    .col-actions {
      width: auto;
    }
    .row-actions,
    .inline-confirm {
      justify-content: flex-start;
    }
  }

  /* Inline confirm */
  .inline-confirm {
    display: flex;
    align-items: center;
    gap: var(--spacing-02);
    justify-content: flex-end;
  }

  .confirm-label {
    font-size: var(--type-body-compact-01-size);
    color: var(--text-secondary);
    white-space: nowrap;
  }

  /* Danger zone */
  .danger-zone {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-04);
    max-width: 520px;
    padding: var(--spacing-05);
    border: 1px solid var(--support-error);
    border-radius: var(--radius-lg);
    background: color-mix(in srgb, var(--support-error) 5%, transparent);
  }

  .danger-title {
    font-size: var(--type-heading-01-size);
    line-height: var(--type-heading-01-line);
    font-weight: var(--type-heading-01-weight);
    color: var(--support-error);
    margin: 0;
  }

  .danger-desc {
    font-size: var(--type-body-compact-01-size);
    color: var(--text-secondary);
    margin: 0;
  }

  .danger-form {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-04);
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
  }

  .input-row {
    display: flex;
    gap: var(--spacing-04);
    align-items: center;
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

  /* Dialog form */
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

  .alias-address-row {
    display: flex;
    align-items: center;
    gap: var(--spacing-02);
  }

  .alias-address-row .input {
    flex: 1;
  }

  .at-domain {
    font-family: var(--font-mono);
    font-size: var(--type-code-01-size);
    color: var(--text-secondary);
    white-space: nowrap;
    flex-shrink: 0;
  }

  /* Alias target mode toggle */
  .target-mode-toggle {
    display: flex;
    gap: var(--spacing-02);
    margin-bottom: var(--spacing-02);
  }

  .mode-btn {
    padding: var(--spacing-02) var(--spacing-04);
    background: var(--layer-02);
    color: var(--text-secondary);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    font-family: var(--font-sans);
    font-size: var(--type-body-compact-01-size);
    font-weight: 500;
    cursor: pointer;
    transition: background var(--duration-fast-02) var(--easing-productive-enter),
      color var(--duration-fast-02) var(--easing-productive-enter);
  }
  .mode-btn:hover:not(:disabled) {
    background: var(--layer-03);
  }
  .mode-btn.active {
    background: var(--interactive);
    color: var(--text-on-color);
    border-color: var(--interactive);
  }
  .mode-btn:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }

  /* Autocomplete */
  .autocomplete-wrapper {
    position: relative;
  }

  .ac-spinner {
    position: absolute;
    right: var(--spacing-04);
    top: 50%;
    transform: translateY(-50%);
    width: 14px;
    height: 14px;
    border: 2px solid var(--layer-02);
    border-top-color: var(--interactive);
    border-radius: 50%;
    animation: spin 800ms linear infinite;
  }

  .ac-dropdown {
    position: absolute;
    top: calc(100% + 2px);
    left: 0;
    right: 0;
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    list-style: none;
    margin: 0;
    padding: var(--spacing-01) 0;
    z-index: 200;
    box-shadow: 0 4px 12px rgba(0, 0, 0, 0.15);
    max-height: 220px;
    overflow-y: auto;
  }

  .ac-option {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-04);
    padding: var(--spacing-02) var(--spacing-04);
    cursor: pointer;
    font-size: var(--type-body-compact-01-size);
    transition: background var(--duration-fast-02) var(--easing-productive-enter);
  }
  .ac-option:hover,
  .ac-option[aria-selected="true"] {
    background: var(--layer-02);
  }

  .ac-email {
    color: var(--text-primary);
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .field-hint {
    font-size: var(--type-body-compact-01-size);
    color: var(--text-helper);
    margin: 0;
  }

  .form-actions {
    display: flex;
    justify-content: flex-end;
    gap: var(--spacing-04);
    padding-top: var(--spacing-02);
  }

  /* Buttons */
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

  .btn-danger {
    padding: var(--spacing-03) var(--spacing-05);
    background: var(--support-error);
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
  .btn-danger:hover:not(:disabled) {
    filter: brightness(0.9);
  }
  .btn-danger:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }

  .btn-danger-sm {
    padding: var(--spacing-01) var(--spacing-03);
    background: var(--support-error);
    color: var(--text-on-color);
    border-radius: var(--radius-md);
    font-family: var(--font-sans);
    font-size: var(--type-body-compact-01-size);
    font-weight: 500;
    cursor: pointer;
    border: none;
    white-space: nowrap;
    transition: filter var(--duration-fast-02) var(--easing-productive-enter);
  }
  .btn-danger-sm:hover {
    filter: brightness(0.9);
  }

  .btn-ghost-sm {
    padding: var(--spacing-01) var(--spacing-03);
    background: none;
    color: var(--text-secondary);
    border-radius: var(--radius-md);
    font-family: var(--font-sans);
    font-size: var(--type-body-compact-01-size);
    font-weight: 500;
    cursor: pointer;
    border: 1px solid var(--border-subtle-01);
    white-space: nowrap;
    transition: background var(--duration-fast-02) var(--easing-productive-enter);
  }
  .btn-ghost-sm:hover {
    background: var(--layer-02);
  }
</style>
