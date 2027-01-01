<script lang="ts">
  /**
   * Notice of the external accounts whose sign-in is refused (re #602). It
   * sits above the current view, takes at most a part of its height, and
   * stays until the server reports the account as working again.
   */
  import { onMount, untrack } from 'svelte';
  import Button from '@herold/design-system/Button.svelte';
  import { t } from '../i18n/i18n.svelte';
  import { router } from '../router/router.svelte';
  import { toast } from '../toast/toast.svelte';
  import { externalAccounts, type ExternalAccount } from './external-accounts.svelte';
  import {
    CALENDAR_REPAIR_KEY,
    IMAP_OUTCOME_PARAM,
    repair,
    repairAction,
  } from './repair';

  let busy = $state<string | null>(null);

  const IMAP_OUTCOMES = {
    connected: 'externalAccounts.imapOutcome.connected',
    cancelled: 'externalAccounts.imapOutcome.cancelled',
    expired: 'externalAccounts.imapOutcome.expired',
    removed: 'externalAccounts.imapOutcome.removed',
    no_refresh_token: 'externalAccounts.imapOutcome.noRefreshToken',
    signin_refused: 'externalAccounts.imapOutcome.signinRefused',
    server_unreachable: 'externalAccounts.imapOutcome.serverUnreachable',
    failed: 'externalAccounts.imapOutcome.failed',
  } as const;

  /** Reports the outcome an IMAP import consent returned with, once. */
  function reportImportOutcome(): void {
    const outcome = router.getParam(IMAP_OUTCOME_PARAM);
    if (!outcome) return;
    const key = Object.hasOwn(IMAP_OUTCOMES, outcome)
      ? IMAP_OUTCOMES[outcome as keyof typeof IMAP_OUTCOMES]
      : IMAP_OUTCOMES.failed;
    toast.show({
      message: t(key),
      kind: outcome === 'connected' ? undefined : 'error',
      timeoutMs: outcome === 'connected' ? 6000 : 15000,
    });
    router.replace(
      router.current
        .replace(new RegExp(`([?&])${IMAP_OUTCOME_PARAM}=[^&]*&?`), '$1')
        .replace(/[?&]$/, ''),
    );
  }

  onMount(() => {
    untrack(() => {
      reportImportOutcome();
      if (!sessionStorage.getItem(CALENDAR_REPAIR_KEY)) return;
      const outcome = router.getParam('calendar_grant');
      if (!outcome) return;
      sessionStorage.removeItem(CALENDAR_REPAIR_KEY);
      // The calendar settings report the outcome themselves.
      if (router.matches('settings', 'calendar')) return;
      toast.show({
        message:
          outcome === 'connected'
            ? t('settings.calendar.outcome.connected')
            : outcome === 'cancelled'
              ? t('settings.calendar.outcome.cancelled')
              : t('settings.calendar.outcome.failed'),
        kind: outcome === 'connected' ? undefined : 'error',
        timeoutMs: 6000,
      });
      router.replace(
        router.current.replace(/([?&])calendar_grant=[^&]*&?/, '$1').replace(/[?&]$/, ''),
      );
    });
  });

  function providerName(provider: string | undefined): string {
    if (provider === 'google' || provider === 'gmail') return 'Google';
    if (provider === 'm365') return 'Microsoft';
    return provider ?? '';
  }

  /**
   * What has stopped, led by the sub-account's name when there is one. An
   * account that bears the sub-account's name is named once.
   */
  function description(a: ExternalAccount): string {
    const message = stopped(a);
    if (!a.sub_account) return message;
    return a.account === a.sub_account.name
      ? t('externalAccounts.subAccountOwn', { message })
      : t('externalAccounts.subAccount', { name: a.sub_account.name, message });
  }

  function stopped(a: ExternalAccount): string {
    const params = { account: a.account, provider: providerName(a.provider) };
    if (a.kind === 'calendar') return t('externalAccounts.calendar', params);
    if (a.kind === 'smtp') return t('externalAccounts.smtp', params);
    return t('externalAccounts.imap', params);
  }

  function label(a: ExternalAccount): string {
    const action = repairAction(a);
    if (action === 'password') return t('externalAccounts.enterPassword');
    return t('externalAccounts.reconnect');
  }

  /** Enter and Space press the focused button; the list bindings of the view
   *  below leave them alone. */
  function keepActivationKeys(e: KeyboardEvent): void {
    if (e.key === 'Enter' || e.key === ' ') e.stopPropagation();
  }

  async function start(a: ExternalAccount): Promise<void> {
    busy = `${a.kind}:${a.id}`;
    try {
      await repair(a);
    } catch (err) {
      toast.show({
        message: t('externalAccounts.repairFailed', {
          error: err instanceof Error ? err.message : String(err),
        }),
        kind: 'error',
        timeoutMs: 8000,
      });
    } finally {
      busy = null;
    }
  }
</script>

<!-- The live region is always in the document so that a notice appearing in
     it is announced. -->
<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="external-accounts" aria-live="polite" onkeydown={keepActivationKeys}>
  {#if externalAccounts.refused.length > 0}
    <section aria-labelledby="external-accounts-title" data-testid="external-account-notice">
      <h2 id="external-accounts-title">{t('externalAccounts.title')}</h2>
      <ul>
        {#each externalAccounts.refused as a (`${a.kind}:${a.id}`)}
          <li data-testid="external-account-{a.kind}">
            <span class="text">{description(a)}</span>
            <Button
              compact
              ariaLabel={`${label(a)}: ${description(a)}`}
              disabled={busy === `${a.kind}:${a.id}`}
              testid="external-account-repair"
              onclick={() => void start(a)}
            >
              {label(a)}
            </Button>
          </li>
        {/each}
      </ul>
    </section>
  {/if}
</div>

<style>
  .external-accounts {
    flex: 0 0 auto;
  }
  section {
    /* The view below keeps most of the height however many accounts there
       are; the list scrolls. */
    max-height: 35vh;
    max-height: 35dvh;
    overflow-y: auto;
    padding: var(--spacing-03) var(--spacing-05);
    background: var(--layer-01);
    border-left: 4px solid var(--support-error);
    border-bottom: 1px solid var(--border-subtle-01);
    color: var(--text-primary);
  }
  h2 {
    margin: 0 0 var(--spacing-02);
    font-size: var(--type-body-compact-01-size);
    font-weight: 600;
  }
  ul {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  li {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-02) var(--spacing-04);
    padding: var(--spacing-02) 0;
    font-size: var(--type-body-compact-01-size);
  }
  .text {
    flex: 1 1 16rem;
    min-width: 0;
    overflow-wrap: anywhere;
  }
</style>
