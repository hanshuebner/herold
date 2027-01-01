<script lang="ts">
  /**
   * Google calendar import settings (re #595): connect, the imported
   * calendars with a switch each, last sync, errors and disconnect.
   */
  import { onDestroy, onMount, untrack } from 'svelte';
  import Button from '@herold/design-system/Button.svelte';
  import { confirm } from '../../lib/dialog/confirm.svelte';
  import { sync } from '../../lib/jmap/sync.svelte';
  import { router } from '../../lib/router/router.svelte';
  import { connectGoogle } from '../../lib/invite/google';
  import { focusInView } from '../../lib/external-accounts/bring-to-view';
  import {
    disconnectGoogleCalendar,
    loadGoogleGrant,
    setCalendarEnabled,
    type GoogleGrantView,
    type ImportedCalendar,
  } from '../../lib/calendar/grants';
  import { localeTag, t } from '../../lib/i18n/i18n.svelte';

  /** Poll interval and bound while the first import runs. */
  const POLL_MS = 2000;
  const MAX_POLLS = 30;

  let view = $state<GoogleGrantView | null>(null);
  let error = $state<string | null>(null);
  let outcome = $state<string | null>(null);
  let busy = $state(false);
  let pending = $state<Record<string, boolean>>({});
  let timer: ReturnType<typeof setTimeout> | undefined;
  let polls = 0;
  let alive = true;

  function message(err: unknown): string {
    return err instanceof Error ? err.message : String(err);
  }

  async function load(): Promise<void> {
    clearTimeout(timer);
    try {
      const next = await loadGoogleGrant();
      if (!alive) return;
      view = next;
      if (
        next.kind === 'connected' &&
        next.grant.status === 'active' &&
        !next.grant.last_error &&
        !next.grant.calendars?.some((c) => c.last_sync_at) &&
        polls < MAX_POLLS
      ) {
        polls += 1;
        timer = setTimeout(() => void load(), POLL_MS);
      }
    } catch (err) {
      if (alive) error = message(err);
    }
  }

  const unsubscribe = sync.on('Calendar', () => void load());
  // The last sync time and errors also follow changes to events.
  const unsubscribeEvents = sync.on('CalendarEvent', () => void load());
  // A revoked or renewed grant moves the external account state.
  const unsubscribeAccounts = sync.on('ExternalAccount', () => void load());

  onMount(() => {
    untrack(() => {
      const result = router.getParam('calendar_grant');
      if (result) {
        outcome = result;
        router.setParam('calendar_grant', null);
      }
      void load();
    });
  });

  onDestroy(() => {
    alive = false;
    clearTimeout(timer);
    unsubscribe();
    unsubscribeEvents();
    unsubscribeAccounts();
  });

  /**
   * The repair the refused sign-in route asks for (re #602): the connect or
   * reconnect button takes the focus.
   */
  let section = $state<HTMLElement | null>(null);
  // The effect below runs again once the focus is set, so the hold on the
  // control ends with the view.
  let endFocus: (() => void) | undefined;
  onDestroy(() => endFocus?.());
  $effect(() => {
    if (router.getParam('repair') !== 'calendar' || !view || !section) return;
    const button = section.querySelector<HTMLButtonElement>(
      '[data-testid="calendar-reconnect"], [data-testid="calendar-connect"]',
    );
    if (button) endFocus = focusInView(button);
    untrack(() => router.replace('/settings/calendar'));
  });

  async function connect(): Promise<void> {
    busy = true;
    error = null;
    try {
      await connectGoogle();
    } catch (err) {
      error = message(err);
      busy = false;
    }
  }

  async function toggle(cal: ImportedCalendar, enabled: boolean): Promise<void> {
    error = null;
    pending[cal.id] = true;
    cal.enabled = enabled;
    try {
      await setCalendarEnabled(cal.id, enabled);
    } catch (err) {
      cal.enabled = !enabled;
      error = message(err);
    } finally {
      pending[cal.id] = false;
    }
  }

  async function disconnect(): Promise<void> {
    const ok = await confirm.ask({
      title: t('settings.calendar.disconnectTitle'),
      message: t('settings.calendar.disconnectMessage'),
      confirmLabel: t('settings.calendar.disconnect'),
      cancelLabel: t('common.cancel'),
      kind: 'danger',
    });
    if (!ok) return;
    busy = true;
    error = null;
    try {
      await disconnectGoogleCalendar();
      outcome = null;
      await load();
    } catch (err) {
      error = message(err);
    } finally {
      busy = false;
    }
  }

  function when(iso: string): string {
    return new Intl.DateTimeFormat(localeTag(), {
      dateStyle: 'medium',
      timeStyle: 'short',
    }).format(new Date(iso));
  }
</script>

<div class="calendar-section" bind:this={section}>
<h3>{t('settings.calendar.google')}</h3>

{#if outcome}
  <p class="notice" role="status" data-testid="calendar-grant-outcome">
    {outcome === 'connected'
      ? t('settings.calendar.outcome.connected')
      : outcome === 'cancelled'
        ? t('settings.calendar.outcome.cancelled')
        : t('settings.calendar.outcome.failed')}
  </p>
{/if}
{#if error}
  <p class="error" role="alert">{error}</p>
{/if}

{#if view === null}
  <p class="muted">{t('settings.calendar.loading')}</p>
{:else if view.kind === 'unavailable'}
  <p class="muted" data-testid="calendar-unavailable">{view.message}</p>
{:else if view.kind === 'disconnected'}
  <p class="hint">{t('settings.calendar.hint')}</p>
  <div>
    <Button variant="primary" onclick={() => void connect()} disabled={busy} testid="calendar-connect">
      {t('settings.calendar.connect')}
    </Button>
  </div>
{:else}
  {@const grant = view.grant}
  <p data-testid="calendar-account">
    {t('settings.calendar.connectedAs', { account: grant.account_email ?? '' })}
  </p>
  {#if grant.status === 'needs-consent'}
    <p class="error" role="alert">{t('settings.calendar.needsConsent')}</p>
    <div>
      <Button variant="primary" onclick={() => void connect()} disabled={busy} testid="calendar-reconnect">
        {t('settings.calendar.reconnect')}
      </Button>
    </div>
  {/if}
  {#if grant.last_error}
    <p class="error" role="alert" data-testid="calendar-grant-error">{grant.last_error}</p>
  {/if}
  {#if !grant.calendars?.length}
    <p class="muted">{t('settings.calendar.none')}</p>
  {:else}
    <ul class="calendars">
      {#each grant.calendars as cal (cal.id)}
        <li data-testid="imported-calendar">
          <span class="swatch" style:background={cal.color ?? 'var(--border-strong-01)'}></span>
          <span class="text">
            <span class="name">{cal.name}</span>
            <span class="meta">
              {!cal.enabled
                ? t('settings.calendar.off')
                : cal.last_sync_at
                  ? t('settings.calendar.lastSync', { when: when(cal.last_sync_at) })
                  : t('settings.calendar.notSynced')}
            </span>
            {#if cal.last_error && cal.last_error !== grant.last_error}
              <span class="error">{cal.last_error}</span>
            {/if}
          </span>
          <input
            type="checkbox"
            role="switch"
            aria-label={t('settings.calendar.show', { name: cal.name })}
            checked={cal.enabled}
            disabled={pending[cal.id]}
            onchange={(e) => void toggle(cal, (e.currentTarget as HTMLInputElement).checked)}
          />
        </li>
      {/each}
    </ul>
  {/if}
  <div>
    <Button
      variant="secondary"
      onclick={() => void disconnect()}
      disabled={busy}
      testid="calendar-disconnect"
    >
      {t('settings.calendar.disconnect')}
    </Button>
  </div>
{/if}
</div>

<style>
  /* The section's children lay out in the settings column itself. */
  .calendar-section {
    display: contents;
  }
  .calendars {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .calendars li {
    display: flex;
    align-items: center;
    gap: var(--spacing-04);
    padding: var(--spacing-03) 0;
    border-bottom: 1px solid var(--border-subtle-01);
  }
  .swatch {
    width: 12px;
    height: 12px;
    border-radius: 50%;
    flex: 0 0 auto;
  }
  .text {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-width: 0;
  }
  .meta,
  .hint,
  .muted {
    color: var(--text-secondary);
    font-size: var(--type-body-compact-01-size);
  }
  .error {
    color: var(--support-error);
  }
  input {
    width: 20px;
    height: 20px;
  }
</style>
