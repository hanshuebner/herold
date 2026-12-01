<script lang="ts">
  /**
   * Detects the calendar parts of a message and renders one
   * InvitationCard per distinct invitation (REQ-CAL-01..03). Renders
   * nothing for a message without calendar parts.
   */
  import { untrack } from 'svelte';
  import { t } from '../i18n/i18n.svelte';
  import { auth } from '../auth/auth.svelte';
  import type { Email } from '../mail/types';
  import { candidateParts, detectInvites, partDownloadUrl, type DetectResult } from './detect';
  import InvitationCard from './InvitationCard.svelte';

  interface Props {
    email: Email;
  }
  let { email }: Props = $props();

  let accountId = $derived<string | null>(
    auth.session?.primaryAccounts['urn:ietf:params:jmap:mail'] ?? null,
  );
  let parts = $derived(candidateParts(email));
  let result = $state<DetectResult | null>(null);

  $effect(() => {
    const list = parts;
    const account = accountId;
    if (!account || list.length === 0) {
      result = null;
      return;
    }
    let live = true;
    untrack(() => {
      void detectInvites(account, list).then((r) => {
        if (live) result = r;
      });
    });
    return () => {
      live = false;
    };
  });
</script>

{#if result}
  {#each result.invites as item (item.part.partId ?? item.part.blobId)}
    <InvitationCard {email} invite={item.invite} partId={item.part.partId ?? null} />
  {/each}
  {#each result.failures as f (f.part.partId ?? f.part.blobId)}
    {@const url = accountId ? partDownloadUrl(accountId, f.part) : null}
    <div class="invite-chip" role="status" data-testid="invite-unreadable">
      <span>{t('invite.unreadable')}</span>
      {#if url}
        <a href={url} download={f.part.name ?? 'invite.ics'}>{t('invite.downloadRaw')}</a>
      {/if}
    </div>
  {/each}
{/if}

<style>
  .invite-chip {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-04);
    margin: 0 0 var(--spacing-03);
    padding: var(--spacing-03) var(--spacing-04);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    color: var(--text-secondary);
    font-size: var(--type-body-compact-01-size);
  }
  .invite-chip a {
    color: var(--interactive);
    font-weight: 600;
  }
</style>
