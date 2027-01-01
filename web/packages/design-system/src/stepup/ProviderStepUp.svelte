<script lang="ts">
  /**
   * The provider buttons of a step-up dialog (REQ-AS-28). The first button
   * holds the focus, so Enter starts the confirmation.
   */
  import type { StepUpProvider } from './provider-step-up';

  interface Props {
    providers: StepUpProvider[];
    /** Id of the provider a confirmation is running at, or null. */
    waiting: string | null;
    /** Text of a refusal or failure, or null. */
    error: string | null;
    label: (name: string) => string;
    waitingText: string;
    onconfirm: (providerId: string) => void;
  }

  let { providers, waiting, error, label, waitingText, onconfirm }: Props = $props();

  let list = $state<HTMLDivElement | null>(null);

  // On opening, and again after a failure.
  $effect(() => {
    void error;
    list?.querySelector('button')?.focus();
  });
</script>

<div class="providers" bind:this={list}>
  {#each providers as provider (provider.id)}
    <button
      type="button"
      class="provider"
      data-testid="step-up-provider"
      onclick={() => onconfirm(provider.id)}
    >
      {label(provider.name)}
    </button>
  {/each}
  {#if waiting !== null}
    <p class="note" role="status" aria-live="polite">{waitingText}</p>
  {:else if error !== null}
    <p class="note error" role="alert">{error}</p>
  {/if}
</div>

<style>
  .providers {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-03);
  }

  .provider {
    font-family: var(--font-sans);
    font-size: var(--type-body-01-size);
    line-height: var(--type-body-01-line);
    font-weight: 600;
    width: 100%;
    min-height: var(--touch-min);
    padding: var(--spacing-03) var(--spacing-05);
    border: none;
    border-radius: var(--radius-md);
    background: var(--interactive);
    color: var(--text-on-color);
    cursor: pointer;
  }

  .provider:hover {
    filter: brightness(1.1);
  }

  .provider:focus-visible {
    outline: 2px solid var(--focus);
    outline-offset: 2px;
  }

  .note {
    margin: 0;
    font-size: var(--type-body-compact-01-size);
    line-height: var(--type-body-compact-01-line);
    color: var(--text-secondary);
  }

  .error {
    color: var(--support-error);
  }
</style>
