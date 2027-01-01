<script lang="ts">
  /**
   * `/settings/external-accounts/<kind>/<id>` (re #602): opens the settings
   * view that holds the repair of one external account. The Android app and
   * the push notification link here. It never leaves for a provider by itself.
   */
  import { onDestroy, untrack } from 'svelte';
  import Button from '@herold/design-system/Button.svelte';
  import { get } from '../api/client';
  import { t } from '../i18n/i18n.svelte';
  import { router } from '../router/router.svelte';
  import type { ExternalAccount } from './external-accounts.svelte';
  import { settingsPathFor } from './repair';
  import { bringToView } from './bring-to-view';

  let missing = $state(false);
  let error = $state<string | null>(null);
  let request = 0;

  function decoded(part: string | undefined): string {
    try {
      return decodeURIComponent(part ?? '');
    } catch {
      return part ?? '';
    }
  }

  let kind = $derived(decoded(router.parts[2]));
  let id = $derived(decoded(router.parts[3]));

  async function open(wantKind: string, wantId: string): Promise<void> {
    const mine = ++request;
    missing = false;
    error = null;
    try {
      const page = await get<{ items: ExternalAccount[] | null }>(
        '/api/v1/me/external-accounts',
      );
      if (mine !== request) return;
      const account = page?.items?.find((a) => a.kind === wantKind && a.id === wantId);
      const path = account ? await settingsPathFor(account) : null;
      if (mine !== request) return;
      if (path) router.replace(path);
      else missing = true;
    } catch (err) {
      if (mine === request) error = err instanceof Error ? err.message : String(err);
    }
  }

  /** The message may sit below the settings navigation at phone width. */
  let message = $state<HTMLElement | null>(null);
  $effect(() => {
    if (message && (missing || error)) return bringToView(message);
  });

  $effect(() => {
    const wantKind = kind;
    const wantId = id;
    untrack(() => void open(wantKind, wantId));
  });

  onDestroy(() => {
    request += 1;
  });
</script>

<div data-testid="external-account-route" bind:this={message}>
  {#if missing}
    <p role="alert" data-testid="external-account-missing">{t('externalAccounts.notFound')}</p>
    <Button onclick={() => router.navigate('/settings/account')}>
      {t('externalAccounts.toSettings')}
    </Button>
  {:else if error}
    <p role="alert">{t('externalAccounts.loadFailed', { error })}</p>
    <Button onclick={() => void open(kind, id)}>{t('auth.retry')}</Button>
  {:else}
    <p role="status">{t('externalAccounts.opening')}</p>
  {/if}
</div>
