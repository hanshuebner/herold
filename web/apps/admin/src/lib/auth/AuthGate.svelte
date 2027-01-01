<script lang="ts">
  import { auth } from './auth.svelte';
  import LoginView from '../../views/LoginView.svelte';
  import AdminStepUpModal from './AdminStepUpModal.svelte';
  import { t } from '../i18n/i18n.svelte';

  interface Props {
    children?: import('svelte').Snippet;
  }
  let { children }: Props = $props();

  let views = $state<HTMLDivElement | null>(null);

  // Where the focus was before the lock took it.
  let focused: HTMLElement | null = null;
  $effect.pre(() => {
    if (auth.locked) focused = document.activeElement as HTMLElement | null;
  });

  // While locked, what dialogs have put next to the application in the body
  // is hidden and out of reach as well. Focus comes back afterwards.
  $effect(() => {
    if (!auth.locked || !views) return;
    const own = views;
    const hidden = new Set<HTMLElement>();
    const hide = (): void => {
      for (const el of document.body.children) {
        if (!(el instanceof HTMLElement) || el.contains(own) || el.inert) continue;
        el.inert = true;
        el.setAttribute('data-app-hidden', '');
        hidden.add(el);
      }
    };
    hide();
    const observer = new MutationObserver(hide);
    observer.observe(document.body, { childList: true });
    return () => {
      observer.disconnect();
      for (const el of hidden) {
        el.inert = false;
        el.removeAttribute('data-app-hidden');
      }
      const back = focused;
      // After the views are reachable again.
      setTimeout(() => {
        if (back?.isConnected) back.focus();
      });
    };
  });

  // Kick off bootstrap once; the auth singleton is idempotent.
  $effect(() => {
    if (auth.status === 'idle') {
      void auth.bootstrap();
    }
  });
</script>

{#if auth.status === 'ready' || auth.locked}
  <!-- Kept mounted under the lock; rebuilt when the account changes. -->
  <div
    class="views"
    bind:this={views}
    inert={auth.locked}
    aria-hidden={auth.locked ? 'true' : undefined}
    data-app-locked={auth.locked ? '' : undefined}
  >
    {#key String(auth.principal?.id ?? '')}
      {@render children?.()}
    {/key}
  </div>
{:else if auth.status === 'unauthenticated'}
  <LoginView />
{/if}
{#if auth.status !== 'ready' && auth.status !== 'unauthenticated' && !auth.locked}
  <!-- bootstrapping / step_up_pending: show centered spinner -->
  <div class="splash" role="status" aria-live="polite">
    <div class="card">
      <h1 class="wordmark">{t('shell.wordmark')}</h1>
      <p class="message">{t('auth.connecting')}</p>
      <div class="spinner" aria-hidden="true"></div>
    </div>
  </div>
{/if}

<!-- AdminStepUpModal is always mounted so the step-up store registers its
     callback with the API client at module init. Visibility is gated inside
     the component on auth.status === 'step_up_pending' or adminStepUp.visible. -->
<AdminStepUpModal />

<style>
  .views {
    display: contents;
  }
  .views[data-app-locked],
  .views[data-app-locked] :global(*),
  :global([data-app-hidden]),
  :global([data-app-hidden] *) {
    visibility: hidden !important;
  }

  .splash {
    display: flex;
    align-items: center;
    justify-content: center;
    min-height: 100vh;
    min-height: 100dvh;
    background: var(--background);
    padding: var(--spacing-06);
  }
  .card {
    text-align: center;
    max-width: 28rem;
  }
  .wordmark {
    font-family: var(--font-sans);
    font-size: var(--type-heading-03-size);
    line-height: var(--type-heading-03-line);
    font-weight: 600;
    letter-spacing: -0.02em;
    margin: 0 0 var(--spacing-05);
    color: var(--text-primary);
  }
  .message {
    font-size: var(--type-body-01-size);
    line-height: var(--type-body-01-line);
    margin: 0 0 var(--spacing-04);
    color: var(--text-secondary);
  }
  .spinner {
    width: 24px;
    height: 24px;
    border: 2px solid var(--layer-02);
    border-top-color: var(--interactive);
    border-radius: 50%;
    margin: 0 auto;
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
</style>
