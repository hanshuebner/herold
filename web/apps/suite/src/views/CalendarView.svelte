<script lang="ts">
  /**
   * Calendar view (re #595): the occurrences of four weeks as a list by day,
   * with a read-only detail panel. Imported calendars are marked with their
   * provider. A narrow window shows the detail panel as a full-screen layer
   * over the list, which keeps its scroll position.
   */
  import { onDestroy, tick, untrack } from 'svelte';
  import Button from '@herold/design-system/Button.svelte';
  import { sync } from '../lib/jmap/sync.svelte';
  import { keyboard } from '../lib/keyboard/engine.svelte';
  import { loadGoogleGrant } from '../lib/calendar/grants';
  import {
    addDays,
    groupByDay,
    loadAgenda,
    type AgendaEvent,
    type CalendarInfo,
  } from '../lib/calendar/events';
  import { localeTag, t } from '../lib/i18n/i18n.svelte';

  const SPAN = 28;

  const now = new Date();
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  let from = $state(today);
  let to = $derived(addDays(from, SPAN));
  let calendars = $state<CalendarInfo[]>([]);
  let events = $state<AgendaEvent[]>([]);
  let loading = $state(true);
  let error = $state<string | null>(null);
  let selectedId = $state<string | null>(null);
  /** Imported calendars whose import is switched off. */
  let switchedOff = $state<ReadonlySet<string>>(new Set<string>());
  let request = 0;
  let panel = $state<HTMLElement | null>(null);
  let opener: HTMLElement | null = null;

  /** The width up to which the Shell uses its phone layout. */
  const media = window.matchMedia?.('(max-width: 768px)');
  let narrow = $state(media?.matches ?? false);
  const onMedia = (): void => {
    narrow = media?.matches ?? false;
  };
  media?.addEventListener('change', onMedia);

  let byId = $derived(new Map(calendars.map((c) => [c.id, c])));
  let shown = $derived(calendars.filter((c) => c.isVisible !== false && !switchedOff.has(c.id)));
  let days = $derived(
    groupByDay(
      events.filter(
        (e) => byId.get(e.calendarId)?.isVisible !== false && !switchedOff.has(e.calendarId),
      ),
      from,
      to,
    ),
  );
  let selected = $derived(events.find((e) => e.id === selectedId) ?? null);
  let open = $derived(selected !== null);
  let modal = $derived(open && narrow);

  async function load(): Promise<void> {
    const mine = ++request;
    try {
      const [agenda, google] = await Promise.all([
        loadAgenda(from, to),
        // The calendars show without the grant view when it cannot be read.
        loadGoogleGrant().catch(() => null),
      ]);
      if (mine !== request) return;
      const imported = google?.kind === 'connected' ? (google.grant.calendars ?? []) : [];
      switchedOff = new Set(imported.filter((c) => !c.enabled).map((c) => c.id));
      calendars = agenda.calendars;
      events = agenda.events;
      error = null;
    } catch (err) {
      if (mine === request) error = err instanceof Error ? err.message : String(err);
    } finally {
      if (mine === request) loading = false;
    }
  }

  $effect(() => {
    void from;
    untrack(() => void load());
  });

  const unsubscribe = sync.on('Calendar', () => void load());
  const unsubscribeEvents = sync.on('CalendarEvent', () => void load());
  async function show(id: string, from: HTMLElement): Promise<void> {
    opener = from;
    selectedId = id;
    await tick();
    panel?.querySelector('button')?.focus({ preventScroll: true });
  }

  async function close(): Promise<void> {
    selectedId = null;
    // The list is inert while the layer covers it; focus it once it is not.
    await tick();
    opener?.focus({ preventScroll: true });
  }

  $effect(() => {
    if (!open) return;
    return keyboard.pushLayer([
      { key: 'Escape', description: t('calendar.close'), action: () => void close() },
    ]);
  });

  onDestroy(() => {
    media?.removeEventListener('change', onMedia);
    unsubscribe();
    unsubscribeEvents();
  });

  function format(date: Date, options: Intl.DateTimeFormatOptions): string {
    return new Intl.DateTimeFormat(localeTag(), options).format(date);
  }

  const dayOptions: Intl.DateTimeFormatOptions = {
    weekday: 'long',
    day: 'numeric',
    month: 'long',
  };

  function timeRange(e: AgendaEvent): string {
    if (e.allDay) return t('calendar.allDay');
    const time: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit' };
    return `${format(e.start, time)} - ${format(e.end, time)}`;
  }

  function sourceLabel(c: CalendarInfo | undefined): string | null {
    if (!c?.source) return null;
    return c.source.provider === 'google' ? t('calendar.google') : c.source.provider;
  }
</script>

<div class="calendar">
  <header inert={modal}>
    <h1>{t('app.calendar')}</h1>
    <div class="nav">
      <Button variant="secondary" compact onclick={() => (from = addDays(from, -SPAN))}>
        {t('calendar.previous')}
      </Button>
      <Button variant="secondary" compact onclick={() => (from = today)}>
        {t('calendar.today')}
      </Button>
      <Button variant="secondary" compact onclick={() => (from = addDays(from, SPAN))}>
        {t('calendar.next')}
      </Button>
    </div>
  </header>
  <p class="muted">
    {format(from, { dateStyle: 'medium' })} - {format(addDays(to, -1), { dateStyle: 'medium' })}
  </p>

  {#if shown.length}
    <ul class="legend" aria-label={t('calendar.calendars')}>
      {#each shown as c (c.id)}
        <li data-testid="calendar-legend">
          <span class="swatch" style:background={c.color ?? 'var(--border-strong-01)'}></span>
          {c.name}
          {#if sourceLabel(c)}<span class="tag">{sourceLabel(c)}</span>{/if}
        </li>
      {/each}
    </ul>
  {/if}

  {#if error}
    <p class="error" role="alert">{error}</p>
  {/if}

  <div class="body">
    <div class="agenda" inert={modal}>
      {#if loading}
        <p class="muted">{t('calendar.loading')}</p>
      {:else if !days.length}
        <p class="muted">{t('calendar.empty')}</p>
      {:else}
        {#each days as group (group.day.getTime())}
          <h2>{format(group.day, dayOptions)}</h2>
          <ul>
            {#each group.events as e (e.id)}
              {@const c = byId.get(e.calendarId)}
              <li>
                <button
                  type="button"
                  class="event"
                  class:selected={e.id === selectedId}
                  class:cancelled={e.cancelled}
                  data-testid="calendar-event"
                  onclick={(ev) => void show(e.id, ev.currentTarget)}
                >
                  <span class="swatch" style:background={c?.color ?? 'var(--border-strong-01)'}
                  ></span>
                  <span class="time">{timeRange(e)}</span>
                  <span class="title">{e.title || t('calendar.untitled')}</span>
                  {#if sourceLabel(c)}<span class="tag">{sourceLabel(c)}</span>{/if}
                </button>
              </li>
            {/each}
          </ul>
        {/each}
      {/if}
    </div>

    {#if selected}
      {@const c = byId.get(selected.calendarId)}
      <aside
        bind:this={panel}
        data-testid="calendar-detail"
        role={narrow ? 'dialog' : undefined}
        aria-modal={narrow ? 'true' : undefined}
        aria-label={t('calendar.detail')}
      >
        <h2>{selected.title || t('calendar.untitled')}</h2>
        <p>{format(selected.start, dayOptions)}, {timeRange(selected)}</p>
        {#if selected.recurring}<p class="muted">{t('calendar.recurring')}</p>{/if}
        {#if selected.location}<p>{selected.location}</p>{/if}
        {#if selected.description}<p class="description">{selected.description}</p>{/if}
        <p class="muted">{c?.name ?? ''}</p>
        {#if c?.source}
          <p class="notice" data-testid="calendar-readonly">
            {t('calendar.readOnly', { provider: sourceLabel(c) ?? '', account: c.source.account })}
          </p>
        {/if}
        <Button variant="secondary" compact onclick={() => void close()}>
          {t('calendar.close')}
        </Button>
      </aside>
    {/if}
  </div>
</div>

<style>
  .calendar {
    padding: var(--spacing-06) var(--spacing-07);
    height: 100%;
    overflow: auto;
  }
  header {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-04);
  }
  h1 {
    margin: 0;
    font-size: var(--type-heading-03-size);
  }
  .nav {
    display: flex;
    gap: var(--spacing-02);
  }
  ul {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .legend {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-05);
  }
  .legend li {
    display: flex;
    align-items: center;
    gap: var(--spacing-02);
  }
  .body {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-start;
    gap: var(--spacing-06);
  }
  .agenda {
    flex: 2 1 320px;
    min-width: 0;
    container-type: inline-size;
  }
  .agenda h2 {
    font-size: var(--type-heading-compact-02-size);
    color: var(--text-secondary);
    margin: var(--spacing-05) 0 var(--spacing-02);
  }
  .event {
    display: grid;
    grid-template-columns: 10px 9em minmax(0, 1fr) auto;
    grid-template-areas: 'swatch time title tag';
    align-items: center;
    column-gap: var(--spacing-04);
    width: 100%;
    min-height: var(--touch-min);
    padding: var(--spacing-02) var(--spacing-03);
    border-bottom: 1px solid var(--border-subtle-01);
    text-align: left;
    color: var(--text-primary);
  }
  .event:hover,
  .event.selected {
    background: var(--layer-02);
  }
  .event.cancelled .title {
    text-decoration: line-through;
  }
  .swatch {
    width: 10px;
    height: 10px;
    border-radius: 50%;
    flex: 0 0 auto;
  }
  .event .swatch {
    grid-area: swatch;
  }
  .time {
    grid-area: time;
    color: var(--text-secondary);
  }
  .title {
    grid-area: title;
    overflow-wrap: anywhere;
  }
  .event .tag {
    grid-area: tag;
    justify-self: end;
  }
  @container (max-width: 520px) {
    .event {
      grid-template-columns: 10px minmax(0, 1fr) auto;
      grid-template-areas:
        'swatch time tag'
        '. title title';
    }
  }
  .tag {
    font-size: var(--type-body-compact-01-size);
    color: var(--text-secondary);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    padding: 0 var(--spacing-02);
  }
  aside {
    flex: 1 1 260px;
    position: sticky;
    top: 0;
    padding: var(--spacing-05);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
  }
  aside h2 {
    margin: 0;
    font-size: var(--type-heading-02-size);
  }
  .description {
    white-space: pre-wrap;
  }
  aside p,
  aside h2 {
    overflow-wrap: anywhere;
  }
  @media (max-width: 768px) {
    aside {
      position: fixed;
      inset: 0;
      z-index: 300;
      overflow: auto;
      border: 0;
      border-radius: 0;
    }
  }
  .muted {
    color: var(--text-secondary);
  }
  .error {
    color: var(--support-error);
  }
</style>
