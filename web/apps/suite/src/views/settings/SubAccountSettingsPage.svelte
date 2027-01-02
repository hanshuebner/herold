<script lang="ts">
  /**
   * Submission and import settings of one separated identity (re #636), at
   * `/#/settings/accounts/<accountId>`. A separated identity is listed by its
   * sub-account and not by the signed-in principal, so the sections of the
   * identity editor are offered here, addressed to the sub-account.
   */
  import { untrack } from 'svelte';
  import Button from '@herold/design-system/Button.svelte';
  import ChevronLeftIcon from '../../lib/icons/ChevronLeftIcon.svelte';
  import { auth } from '../../lib/auth/auth.svelte';
  import { hasExternalSubmission, hasIMAPImport } from '../../lib/auth/capabilities';
  import { REPAIR_PARAM } from '../../lib/external-accounts/repair';
  import { identityStatus } from '../../lib/identities/identity-status';
  import { submissionStore } from '../../lib/identities/identity-submission.svelte';
  import { t } from '../../lib/i18n/i18n.svelte';
  import { imapImportStore } from '../../lib/jmap/imap-import-store.svelte';
  import { subAccounts } from '../../lib/mail/sub-accounts.svelte';
  import type { Identity } from '../../lib/mail/types';
  import { router } from '../../lib/router/router.svelte';
  import IdentityImportSection from './IdentityImportSection.svelte';
  import IdentitySubmissionSection from './IdentitySubmissionSection.svelte';

  interface Props {
    /** JMAP accountId of the sub-account. */
    accountId: string;
  }

  let { accountId }: Props = $props();

  let entry = $derived(subAccounts.find(accountId));

  // The entry is replaced on every mail push of the account. The sections
  // take the identity anew only when its content changes, so that a form
  // being filled in keeps its values.
  let identityJson = $derived(JSON.stringify(entry?.identity ?? null));
  let identity = $derived(JSON.parse(identityJson) as Identity | null);

  /** Set once the sub-account was looked for in a fresh session. */
  let searched = $state(false);

  async function findAccount(): Promise<void> {
    // An account separated elsewhere is missing from the session in memory.
    await auth.refreshSession();
    await subAccounts.refresh();
    searched = true;
  }

  $effect(() => {
    void subAccounts.load();
  });

  $effect(() => {
    if (subAccounts.status !== 'ready' || entry || searched) return;
    untrack(() => void findAccount());
  });

  let verified = $derived(identity !== null && identityStatus(identity) === 'verified');
  let submission = $derived(identity ? submissionStore.forIdentity(identity.id) : null);
  let importHandle = $derived(
    identity && hasIMAPImport() ? imapImportStore.forIdentity(identity.id, accountId) : null,
  );

  $effect(() => {
    if (importHandle) void importHandle.load();
  });

  let showImport = $derived(
    importHandle !== null &&
      verified &&
      ((submission?.data?.configured === true && submission.data.state === 'ok') ||
        importHandle.account !== null),
  );

  /** The field or button the refused sign-in notice asks for. */
  let repairing = $derived(router.getParam(REPAIR_PARAM));
  function repairShown(): void {
    router.replace(router.current.split('?')[0] ?? router.current);
  }
</script>

<div class="sub-account" data-testid="sub-account-settings">
  <div>
    <Button variant="ghost" compact onclick={() => router.navigate('/settings/accounts')}>
      <ChevronLeftIcon size={16} />
      {t('settings.accounts.back')}
    </Button>
  </div>

  {#if entry && identity}
    <h2>{entry.name}</h2>
    {#if hasExternalSubmission() && verified}
      <!-- One instance per identity: form state stays with its identity. -->
      {#key identity.id}
  <IdentitySubmissionSection
          {identity}
          onchange={() => void importHandle?.refresh()}
          focusPassword={repairing === 'smtp'}
          onfocused={repairShown}
        />
      {/key}
    {/if}
    {#if showImport}
      <IdentityImportSection
        {identity}
        subAccount={{ accountId, mailboxes: entry.mailboxes }}
        focusCredential={repairing === 'imap' || repairing === 'imap-form'}
        openForm={repairing === 'imap-form'}
        onfocused={repairShown}
      />
    {/if}
  {:else if entry?.loadStatus === 'error' || subAccounts.status === 'error'}
    <p role="alert">
      {t('settings.accounts.loadFailed', {
        error: entry?.errorMessage ?? subAccounts.errorMessage ?? '',
      })}
    </p>
    <div>
      <Button onclick={() => void subAccounts.refresh()}>{t('auth.retry')}</Button>
    </div>
  {:else if searched && !entry}
    <p role="alert" data-testid="sub-account-missing">{t('settings.accounts.notFound')}</p>
  {:else}
    <p role="status">{t('externalAccounts.opening')}</p>
  {/if}
</div>

<style>
  .sub-account {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-04);
  }
  h2 {
    margin: 0;
    overflow-wrap: anywhere;
  }
</style>
