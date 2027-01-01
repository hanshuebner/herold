<script lang="ts">
  /**
   * Messages per day as stacked columns (re #626). One tab stop; arrow keys,
   * Home and End move between days. Every column names its numbers, and the
   * table below holds the same data.
   */
  import { t, localeTag } from '../i18n/i18n.svelte';
  import { niceMax, type Outcome } from './spam-query';
  import type { Counts, DayCounts } from './spam.svelte';

  interface Props {
    days: DayCounts[];
    totals: Counts;
  }
  let { days, totals }: Props = $props();

  // Stacking order, baseline upwards.
  const STACK: Outcome[] = [
    'delivered',
    'delivered_spam',
    'forwarded',
    'discarded',
    'junk',
    'refused',
    'not_classified',
  ];

  // These are series only when they occur.
  const OPTIONAL: Outcome[] = ['delivered_spam', 'forwarded', 'discarded'];
  const series = $derived(STACK.filter((o) => !OPTIONAL.includes(o) || totals[o] > 0));
  const topDown = $derived([...series].reverse());
  const newestFirst = $derived([...days].reverse());
  const max = $derived(niceMax(Math.max(0, ...days.map((d) => d.classified))));
  // At most about seven date labels, counted back from today.
  const labelEvery = $derived(Math.ceil(days.length / 7));

  let active = $state<number | null>(null);
  let focused = $state<number | null>(null);
  const tabStop = $derived(focused !== null && focused < days.length ? focused : days.length - 1);
  let plot = $state<HTMLElement | null>(null);

  function formatDate(date: string, long = false): string {
    return new Intl.DateTimeFormat(localeTag(), {
      day: '2-digit',
      month: '2-digit',
      ...(long ? { year: 'numeric' } : {}),
      timeZone: 'UTC',
    }).format(new Date(`${date}T00:00:00Z`));
  }

  function describe(d: DayCounts): string {
    const parts = series
      .filter((o) => d[o] > 0)
      .map((o) => `${t(`spam.outcome.${o}`)}: ${d[o]}`)
      .join(', ');
    return t('spam.chart.day', { date: formatDate(d.date, true), total: d.classified, parts });
  }

  function move(event: KeyboardEvent, index: number): void {
    const targets: Record<string, number> = {
      ArrowLeft: index - 1,
      ArrowRight: index + 1,
      Home: 0,
      End: days.length - 1,
    };
    const target = targets[event.key];
    if (target === undefined) return;
    event.preventDefault();
    const clamped = Math.max(0, Math.min(days.length - 1, target));
    plot?.querySelectorAll<HTMLElement>('.column')[clamped]?.focus();
  }
</script>

<div class="chart spam-viz">
  <div class="frame">
    <div class="y-axis" aria-hidden="true">
      <span style:bottom="100%">{max}</span>
      <span style:bottom="50%">{max / 2}</span>
      <span style:bottom="0%">0</span>
    </div>
    <div class="plot" role="group" aria-label={t('spam.chart.label')} bind:this={plot}>
      <div class="gridline" style:bottom="100%"></div>
      <div class="gridline" style:bottom="50%"></div>
      {#each days as day, i (day.date)}
        <button
          type="button"
          class="column"
          tabindex={i === tabStop ? 0 : -1}
          aria-label={describe(day)}
          onpointerenter={() => (active = i)}
          onpointerleave={() => (active = null)}
          onfocus={() => {
            focused = i;
            active = i;
          }}
          onblur={() => (active = null)}
          onclick={() => (active = i)}
          onkeydown={(e) => move(e, i)}
        >
          <span class="stack" style:height="{(day.classified / max) * 100}%">
            {#each series as o (o)}
              {#if day[o] > 0}
                <span class="segment" style:flex-grow={day[o]} style:background="var(--spam-{o})"
                ></span>
              {/if}
            {/each}
          </span>
        </button>
      {/each}

      {#if active !== null && days[active]}
        {@const day = days[active]!}
        <div
          class="tooltip"
          class:left={active >= days.length / 2}
          style:--at="{((active + 0.5) / days.length) * 100}%"
          aria-hidden="true"
        >
          <strong>{formatDate(day.date, true)}</strong>
          {#each topDown as o (o)}
            <span class="tip-row">
              <span class="key" style:background="var(--spam-{o})"></span>
              <b>{day[o]}</b>
              {t(`spam.outcome.${o}`)}
            </span>
          {/each}
          <span class="tip-row total"><b>{day.classified}</b> {t('spam.chart.total')}</span>
        </div>
      {/if}
    </div>
  </div>
  <div class="x-axis" class:dense={days.length > 7} aria-hidden="true">
    {#each days as day, i (day.date)}
      {@const fromEnd = days.length - 1 - i}
      <span class="x-slot">
        {#if fromEnd % labelEvery === 0}
          <span class="x-label" class:minor={fromEnd % (labelEvery * 2) !== 0}
            >{formatDate(day.date)}</span
          >
        {/if}
      </span>
    {/each}
  </div>

  <ul class="legend">
    {#each topDown as o (o)}
      <li><span class="key" style:background="var(--spam-{o})"></span>{t(`spam.outcome.${o}`)}</li>
    {/each}
  </ul>

  <details>
    <summary>{t('spam.chart.table')}</summary>
    <div class="table-scroll">
      <table>
        <thead>
          <tr>
            <th scope="col">{t('spam.chart.date')}</th>
            {#each series as o (o)}
              <th scope="col">{t(`spam.outcome.${o}`)}</th>
            {/each}
            <th scope="col">{t('spam.chart.total')}</th>
          </tr>
        </thead>
        <tbody>
          {#each newestFirst as day (day.date)}
            <tr>
              <th scope="row">{formatDate(day.date, true)}</th>
              {#each series as o (o)}
                <td>{day[o]}</td>
              {/each}
              <td>{day.classified}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  </details>
</div>

<style>
  .chart {
    font-size: var(--type-helper-text-01-size);
    color: var(--text-secondary);
  }
  .frame {
    display: flex;
    gap: var(--spacing-03);
    padding-top: var(--spacing-03);
  }
  .y-axis {
    position: relative;
    width: 3ch;
    height: 200px;
    font-variant-numeric: tabular-nums;
  }
  .y-axis span {
    position: absolute;
    right: 0;
    transform: translateY(50%);
    line-height: 1;
  }
  .plot {
    position: relative;
    flex: 1;
    min-width: 0;
    height: 200px;
    display: flex;
    align-items: stretch;
    border-bottom: 1px solid var(--border-strong-01);
  }
  .gridline {
    position: absolute;
    left: 0;
    right: 0;
    height: 1px;
    background: var(--border-subtle-01);
    pointer-events: none;
  }
  .column {
    position: relative;
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: flex-end;
    justify-content: center;
    padding: 0 1px;
    background: none;
    border: none;
    cursor: default;
  }
  .column:hover,
  .column:focus-visible {
    background: color-mix(in srgb, var(--text-primary) 8%, transparent);
  }
  .column:focus-visible {
    outline: 2px solid var(--focus);
    outline-offset: -2px;
  }
  .stack {
    display: flex;
    flex-direction: column-reverse;
    gap: 2px;
    width: 100%;
    max-width: 24px;
    border-radius: 4px 4px 0 0;
    overflow: hidden;
  }
  .segment {
    flex-basis: 0;
    min-height: 1px;
  }
  .tooltip {
    position: absolute;
    top: 0;
    left: calc(var(--at, 0%) + var(--spacing-04));
    z-index: 2;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-01);
    padding: var(--spacing-03) var(--spacing-04);
    background: var(--background);
    border: 1px solid var(--border-strong-01);
    border-radius: var(--radius-md);
    box-shadow: var(--shadow-lg);
    color: var(--text-secondary);
    white-space: nowrap;
    pointer-events: none;
  }
  .tooltip.left {
    left: auto;
    right: calc(100% - var(--at, 0%) + var(--spacing-04));
  }
  .tooltip strong,
  .tooltip b {
    color: var(--text-primary);
  }
  .tip-row {
    display: flex;
    align-items: center;
    gap: var(--spacing-02);
  }
  .tip-row .key {
    width: 10px;
    height: 3px;
  }
  .total {
    border-top: 1px solid var(--border-subtle-01);
    padding-top: var(--spacing-01);
  }
  .x-axis {
    display: flex;
    margin-left: calc(3ch + var(--spacing-03));
    height: 20px;
    padding-top: var(--spacing-02);
  }
  .x-slot {
    flex: 1;
    min-width: 0;
    position: relative;
  }
  .x-label {
    position: absolute;
    left: 50%;
    transform: translateX(-50%);
    white-space: nowrap;
  }
  .dense .x-slot:last-child .x-label {
    left: auto;
    right: 0;
    transform: none;
  }
  .legend {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-02) var(--spacing-05);
    list-style: none;
    margin: var(--spacing-04) 0;
    padding: 0;
  }
  .legend li {
    display: flex;
    align-items: center;
    gap: var(--spacing-02);
  }
  .legend .key {
    width: 10px;
    height: 10px;
    border-radius: var(--radius-sm);
  }
  summary {
    cursor: pointer;
    color: var(--interactive);
    min-height: var(--touch-min);
    display: list-item;
    line-height: var(--touch-min);
  }
  .table-scroll {
    overflow: auto;
    max-height: 320px;
  }
  table {
    border-collapse: collapse;
    font-variant-numeric: tabular-nums;
  }
  th,
  td {
    padding: var(--spacing-02) var(--spacing-04);
    text-align: right;
    border-bottom: 1px solid var(--border-subtle-01);
  }
  th:first-child {
    text-align: left;
    white-space: nowrap;
  }
  td {
    color: var(--text-primary);
  }

  /* Narrow screens show every second date. */
  @media (max-width: 640px) {
    .x-label.minor {
      display: none;
    }
  }
</style>
