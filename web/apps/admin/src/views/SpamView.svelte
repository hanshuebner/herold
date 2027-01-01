<script lang="ts">
  /**
   * Spam filter statistics and log (re #626, REQ-ADM-330..332). Period and
   * log filters live in the address.
   */
  import { tick, untrack } from 'svelte';
  import { router } from '../lib/router/router.svelte';
  import { superAdminState } from '../lib/auth/superadmin.svelte';
  import { t, localeTag } from '../lib/i18n/i18n.svelte';
  import { spam, type SpamLogItem } from '../lib/spam/spam.svelte';
  import {
    DELIVERY_CAUSES,
    OUTCOMES,
    VERDICTS,
    hasFilters,
    parseQuery,
    scoreBins,
    spamPath,
    type SpamQuery,
    type Days,
  } from '../lib/spam/spam-query';
  import DailyChart from '../lib/spam/DailyChart.svelte';
  import '../lib/spam/series.css';

  const query = $derived(parseQuery(router.query));
  const days = $derived(query.days);
  const queryKey = $derived(spamPath(query));
  const filtered = $derived(hasFilters(query));

  const stats = $derived(spam.stats && spam.stats.days === days ? spam.stats : null);
  const bins = $derived(scoreBins(stats?.score_distribution ?? []));
  const binMax = $derived(Math.max(1, ...bins.map((b) => b.count)));

  // The filter form, refilled whenever the address changes.
  let draft = $state<SpamQuery>(parseQuery(new URLSearchParams()));
  $effect(() => {
    draft = { ...query };
  });

  $effect(() => {
    const d = days;
    untrack(() => void spam.loadStats(d));
  });
  $effect(() => {
    void queryKey;
    untrack(() => void spam.loadLog(query));
  });
  $effect(() => {
    untrack(() => void superAdminState.check());
  });

  // A link into the filtered log brings the log into view; going back to the
  // unfiltered page returns to where the link was followed.
  let logHeading = $state<HTMLElement | null>(null);
  let root = $state<HTMLElement | null>(null);
  const scrollPositions = new Map<string, number>();
  let shownKey = '';
  $effect(() => {
    const key = queryKey;
    if (spam.statsStatus === 'loading' || spam.logStatus === 'loading') return;
    if (key === shownKey) return;
    shownKey = key;
    const saved = scrollPositions.get(key);
    const show = filtered;
    void tick().then(() => {
      const scroller = root?.closest('main');
      if (saved !== undefined && scroller) {
        scrollPositions.delete(key);
        scroller.scrollTop = saved;
      } else if (show) {
        logHeading?.scrollIntoView({ block: 'start' });
        logHeading?.focus({ preventScroll: true });
      }
    });
  });

  function rememberScroll(): void {
    const scroller = root?.closest('main');
    if (scroller) scrollPositions.set(queryKey, scroller.scrollTop);
  }

  function setDays(d: Days): void {
    router.navigate(spamPath({ ...query, days: d }));
  }

  function applyFilters(event: SubmitEvent): void {
    event.preventDefault();
    router.navigate(spamPath(parseQuery(new URLSearchParams(spamPath(draft).split('?')[1]))));
  }

  function topHref(patch: Partial<SpamQuery>): string {
    return `#${spamPath({ days, outcome: '', verdict: 'spam', senderDomain: '', recipient: '', ...patch })}`;
  }

  function percent(share: number): string {
    return new Intl.NumberFormat(localeTag(), {
      style: 'percent',
      maximumFractionDigits: 1,
    }).format(share);
  }

  function score(value: number): string {
    return new Intl.NumberFormat(localeTag(), {
      minimumFractionDigits: 2,
      maximumFractionDigits: 2,
    }).format(value);
  }

  function formatDay(date: string): string {
    return new Intl.DateTimeFormat(localeTag(), {
      day: '2-digit',
      month: '2-digit',
      year: 'numeric',
      timeZone: 'UTC',
    }).format(new Date(`${date}T00:00:00Z`));
  }

  function formatTime(at: string): string {
    return new Intl.DateTimeFormat(localeTag(), {
      day: '2-digit',
      month: '2-digit',
      year: 'numeric',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    }).format(new Date(at));
  }

  function causeText(item: SpamLogItem): string {
    const cause = DELIVERY_CAUSES.find((c) => c === item.delivery_cause);
    return cause ? t(`spam.cause.${cause}`) : '';
  }

  // A delivered message under suspicion says so in the log; the figures
  // count it with "delivered".
  function outcomeText(item: SpamLogItem): string {
    if (item.outcome === 'delivered' && item.verdict === 'suspect') {
      return t('spam.log.suspectDelivered');
    }
    return t(`spam.outcome.${item.outcome}`);
  }

  function hidesSubject(item: SpamLogItem): boolean {
    return item.subject === '' && !superAdminState.isSuperAdmin;
  }
</script>

<div class="spam-page spam-viz" bind:this={root}>
  <div class="page-header">
    <h1 class="page-title">{t('spam.title')}</h1>
    <div class="period" role="group" aria-label={t('spam.period')}>
      {#each [7, 30] as const as d (d)}
        <button type="button" aria-pressed={days === d} onclick={() => setDays(d)}>
          {t('spam.period.days', { days: d })}
        </button>
      {/each}
    </div>
    {#if spam.statsStatus === 'loading'}
      <div class="spinner" role="status" aria-label={t('common.loading')}></div>
    {/if}
  </div>

  {#if spam.statsStatus === 'error'}
    <div class="page-error" role="alert">{spam.statsError}</div>
  {/if}

  {#if stats}
    <p class="note" data-testid="records-note">
      {#if stats.recording_since === null}
        {t('spam.records.none')}
      {:else}
        {t('spam.records.since', { date: formatDay(stats.recording_since.slice(0, 10)) })}
        {#if stats.totals.classified === 0}
          {t('spam.records.noneInPeriod')}
        {/if}
      {/if}
      {t('spam.records.retention', { days: stats.retention_days })}
    </p>

    <ul class="figures">
      <li class="figure">
        <span class="value">{stats.totals.classified}</span>
        <span class="label">{t('spam.figure.classified')}</span>
      </li>
      <li class="figure" style:--edge="var(--spam-refused, #dc3c3d)">
        <span class="value">{stats.totals.refused}</span>
        <span class="label"
          >{t('spam.figure.refused', { share: percent(stats.refused_share) })}</span
        >
      </li>
      <li class="figure" style:--edge="var(--spam-junk, #d28e05)">
        <span class="value">{stats.totals.junk}</span>
        <span class="label">{t('spam.figure.junk')}</span>
      </li>
      <li class="figure" style:--edge="var(--spam-delivered_spam, #d65a9f)">
        <span class="value">{stats.totals.delivered_spam}</span>
        <span class="label">{t('spam.outcome.delivered_spam')}</span>
      </li>
      <li class="figure" style:--edge="var(--spam-not_classified, #8d8d8d)">
        <span class="value">{stats.totals.not_classified}</span>
        <span class="label">{t('spam.figure.notClassified')}</span>
      </li>
    </ul>

    {#if stats.totals.classified > 0}
      <section class="panel" aria-labelledby="spam-chart-title">
        <h2 id="spam-chart-title">{t('spam.chart.title')}</h2>
        <DailyChart days={stats.per_day} totals={stats.totals} />
      </section>

      <div class="columns">
        <section class="panel" aria-labelledby="spam-domains-title">
          <h2 id="spam-domains-title">{t('spam.top.domains')}</h2>
          {#if stats.top_sender_domains.length === 0}
            <p class="note">{t('spam.top.empty')}</p>
          {:else}
            <table class="ranking">
              <thead class="sr-only">
                <tr><th>{t('spam.top.domain')}</th><th>{t('spam.top.count')}</th></tr>
              </thead>
              <tbody>
                {#each stats.top_sender_domains as row (row.domain)}
                  <tr>
                    <td>
                      {#if row.domain}
                        <a href={topHref({ senderDomain: row.domain })} onclick={rememberScroll}
                          >{row.domain}</a
                        >
                      {:else}
                        -
                      {/if}
                    </td>
                    <td class="num">{row.count}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          {/if}
        </section>

        <section class="panel" aria-labelledby="spam-recipients-title">
          <h2 id="spam-recipients-title">{t('spam.top.recipients')}</h2>
          {#if stats.top_recipients.length === 0}
            <p class="note">{t('spam.top.empty')}</p>
          {:else}
            <table class="ranking">
              <thead class="sr-only">
                <tr><th>{t('spam.top.recipient')}</th><th>{t('spam.top.count')}</th></tr>
              </thead>
              <tbody>
                {#each stats.top_recipients as row (row.address)}
                  <tr>
                    <td>
                      <a href={topHref({ recipient: row.address })} onclick={rememberScroll}
                        >{row.address}</a
                      >
                    </td>
                    <td class="num">{row.count}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          {/if}
        </section>

        <section class="panel" aria-labelledby="spam-scores-title">
          <h2 id="spam-scores-title">{t('spam.scores.title')}</h2>
          {#if bins.length === 0}
            <p class="note">{t('spam.top.empty')}</p>
          {:else}
            <table class="scores">
              <thead class="sr-only">
                <tr>
                  <th>{t('spam.scores.score')}</th>
                  <th aria-hidden="true"></th>
                  <th>{t('spam.scores.count')}</th>
                </tr>
              </thead>
              <tbody>
                {#each bins as bin (bin.from)}
                  <tr>
                    <th scope="row">
                      {score(bin.from / 100)}{#if bin.to !== bin.from}&ndash;{score(bin.to / 100)}{/if}
                    </th>
                    <td class="bar-cell" aria-hidden="true">
                      {#if bin.count > 0}
                        <span class="bar" style:width="{(bin.count / binMax) * 100}%"></span>
                      {/if}
                    </td>
                    <td class="num">{bin.count}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          {/if}
        </section>
      </div>
    {/if}
  {/if}

  <section class="log" aria-labelledby="spam-log-title">
    <h2 id="spam-log-title" tabindex="-1" bind:this={logHeading}>{t('spam.log.title')}</h2>
    <p class="note period-note">{t('spam.subtitle', { days })}</p>

    <form class="filters" onsubmit={applyFilters}>
      <label>
        <span>{t('spam.log.filter.outcome')}</span>
        <select bind:value={draft.outcome}>
          <option value="">{t('spam.log.filter.all')}</option>
          {#each OUTCOMES as o (o)}
            <option value={o}>{t(`spam.outcome.${o}`)}</option>
          {/each}
        </select>
      </label>
      <label>
        <span>{t('spam.log.filter.verdict')}</span>
        <select bind:value={draft.verdict}>
          <option value="">{t('spam.log.filter.all')}</option>
          {#each VERDICTS as v (v)}
            <option value={v}>{t(`spam.verdict.${v}`)}</option>
          {/each}
        </select>
      </label>
      <label>
        <span>{t('spam.log.filter.senderDomain')}</span>
        <input type="text" autocapitalize="none" spellcheck="false" bind:value={draft.senderDomain} />
      </label>
      <label>
        <span>{t('spam.log.filter.recipient')}</span>
        <input
          type="text"
          autocapitalize="none"
          spellcheck="false"
          placeholder={t('spam.log.filter.recipientPlaceholder')}
          bind:value={draft.recipient}
        />
      </label>
      <button type="submit" class="btn primary">{t('spam.log.filter.apply')}</button>
      {#if filtered}
        <a
          class="btn"
          href="#{spamPath({ days, outcome: '', verdict: '', senderDomain: '', recipient: '' })}"
          >{t('spam.log.filter.clear')}</a
        >
      {/if}
    </form>

    {#if spam.logError}
      <div class="page-error" role="alert">{spam.logError}</div>
    {/if}

    {#if spam.items.length > 0}
      {#if !superAdminState.isSuperAdmin && spam.items.every((i) => i.subject === '')}
        <p class="note">{t('spam.log.subjectsHidden')}</p>
      {/if}
      <div class="log-wrapper" class:stale={spam.logStatus === 'loading'}>
        <table class="log-table">
          <thead>
            <tr>
              <th>{t('spam.log.col.time')}</th>
              <th>{t('spam.log.col.sender')}</th>
              <th>{t('spam.log.col.recipient')}</th>
              <th>{t('spam.log.col.subject')}</th>
              <th>{t('spam.log.col.score')}</th>
              <th>{t('spam.log.col.outcome')}</th>
              <th>{t('spam.log.col.reason')}</th>
            </tr>
          </thead>
          <tbody>
            {#each spam.items as item (item.id)}
              <tr>
                <td data-label={t('spam.log.col.time')} class="time">{formatTime(item.at)}</td>
                <td data-label={t('spam.log.col.sender')} class="address"><span>{item.sender || '-'}</span></td>
                <td data-label={t('spam.log.col.recipient')} class="address">
                  <span>{item.recipients.join(', ')}</span>
                </td>
                <td data-label={t('spam.log.col.subject')}>
                  <span
                    >{item.subject ||
                      (hidesSubject(item) ? '-' : t('spam.log.noSubject'))}</span
                  >
                </td>
                <td data-label={t('spam.log.col.score')} class="num">
                  <span>{item.score === null ? '-' : score(item.score)}</span>
                </td>
                <td data-label={t('spam.log.col.outcome')} class="result">
                  <span class="outcome">
                    <span class="key" style:background="var(--spam-{item.outcome})"></span>
                    {outcomeText(item)}
                  </span>
                </td>
                <td data-label={t('spam.log.col.reason')} class="reason">
                  <span>
                    {item.reason}
                    {#if causeText(item)}
                      <em>{causeText(item)}</em>
                    {/if}
                    {#if item.delivery_override}
                      <em>{t('spam.log.override', { rule: item.delivery_override })}</em>
                    {/if}
                  </span>
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
      {#if spam.next !== null}
        <div class="load-more">
          <button
            type="button"
            class="btn"
            disabled={spam.logStatus === 'loading'}
            onclick={() => void spam.loadMore(query)}
          >
            {spam.logStatus === 'loading' ? t('common.loading') : t('spam.log.more')}
          </button>
        </div>
      {/if}
    {:else if spam.logStatus === 'ready'}
      <p class="note">{filtered ? t('spam.log.emptyFiltered') : t('spam.log.empty')}</p>
    {:else if spam.logStatus === 'loading'}
      <p class="note" role="status">{t('common.loading')}</p>
    {/if}
  </section>
</div>

<style>
  .spam-page {
    max-width: 1200px;
    display: flex;
    flex-direction: column;
    gap: var(--spacing-05);
  }
  .page-header {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--spacing-05);
  }
  .page-title {
    font-size: var(--type-heading-03-size);
    line-height: var(--type-heading-03-line);
    font-weight: var(--type-heading-03-weight);
    margin: 0;
  }
  h2 {
    font-size: var(--type-heading-02-size);
    line-height: var(--type-heading-02-line);
    font-weight: var(--type-heading-02-weight);
    margin: 0 0 var(--spacing-04);
  }
  .period {
    display: flex;
    border: 1px solid var(--border-strong-01);
    border-radius: var(--radius-md);
    overflow: hidden;
  }
  .period button {
    min-height: var(--touch-min);
    padding: 0 var(--spacing-05);
    background: none;
    border: none;
    color: var(--text-secondary);
    cursor: pointer;
    font: inherit;
  }
  .period button[aria-pressed='true'] {
    background: var(--interactive);
    color: var(--text-on-color);
    font-weight: 600;
  }
  .spinner {
    width: 18px;
    height: 18px;
    border: 2px solid var(--layer-02);
    border-top-color: var(--interactive);
    border-radius: 50%;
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
  .note {
    margin: 0;
    font-size: var(--type-body-compact-01-size);
    color: var(--text-secondary);
  }
  .page-error {
    font-size: var(--type-body-compact-01-size);
    color: var(--support-error);
    padding: var(--spacing-03) var(--spacing-04);
    background: color-mix(in srgb, var(--support-error) 10%, transparent);
    border-radius: var(--radius-md);
    border-left: 3px solid var(--support-error);
  }
  .figures {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
    gap: var(--spacing-04);
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .figure,
  .panel {
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-lg);
    padding: var(--spacing-05);
    min-width: 0;
  }
  .figure {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-02);
    border-left: 3px solid var(--edge, var(--border-strong-01));
  }
  .value {
    font-size: 28px;
    line-height: 32px;
    font-weight: 600;
  }
  .label {
    font-size: var(--type-body-compact-01-size);
    color: var(--text-secondary);
  }
  .columns {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(260px, 1fr));
    gap: var(--spacing-04);
    align-items: start;
  }
  table {
    width: 100%;
    border-collapse: collapse;
    font-size: var(--type-body-compact-01-size);
  }
  .sr-only {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }
  .ranking td {
    padding: var(--spacing-02) 0;
    border-bottom: 1px solid var(--border-subtle-01);
    overflow-wrap: anywhere;
  }
  .ranking a {
    color: var(--interactive);
    display: inline-block;
    padding: var(--spacing-02) 0;
  }
  .num {
    text-align: right;
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }
  .ranking td.num,
  .scores td.num {
    padding-left: var(--spacing-04);
    width: 1%;
  }
  .scores th {
    text-align: left;
    font-weight: 400;
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
    width: 1%;
    padding: var(--spacing-02) var(--spacing-04) var(--spacing-02) 0;
    color: var(--text-secondary);
  }
  .bar-cell {
    border-left: 1px solid var(--border-strong-01);
  }
  .bar {
    display: block;
    height: 12px;
    min-width: 2px;
    border-radius: 0 4px 4px 0;
    background: var(--spam-refused, #dc3c3d);
  }
  .log h2 {
    margin: var(--spacing-04) 0 var(--spacing-02);
    scroll-margin-top: var(--spacing-05);
  }
  .period-note {
    margin-bottom: var(--spacing-04);
  }
  .filters {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-end;
    gap: var(--spacing-04);
    margin-bottom: var(--spacing-05);
  }
  .filters label {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-02);
    font-size: var(--type-helper-text-01-size);
    color: var(--text-secondary);
  }
  .filters select,
  .filters input {
    min-height: var(--touch-min);
    padding: var(--spacing-02) var(--spacing-04);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-02);
    border-radius: var(--radius-md);
    color: var(--text-primary);
    font: inherit;
    font-size: var(--type-body-compact-01-size);
  }
  .btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-height: var(--touch-min);
    padding: 0 var(--spacing-05);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-02);
    border-radius: var(--radius-md);
    color: var(--text-primary);
    font: inherit;
    font-size: var(--type-body-compact-01-size);
    text-decoration: none;
    cursor: pointer;
  }
  .btn.primary {
    background: var(--interactive);
    border-color: var(--interactive);
    color: var(--text-on-color);
    font-weight: 600;
  }
  .btn:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }
  .log-wrapper {
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-lg);
    overflow-x: auto;
  }
  .log-wrapper.stale {
    opacity: 0.6;
  }
  .log-table th,
  .log-table td {
    text-align: left;
    vertical-align: top;
    padding: var(--spacing-03) var(--spacing-03);
    border-bottom: 1px solid var(--border-subtle-01);
    overflow-wrap: anywhere;
  }
  .log-table th {
    color: var(--text-secondary);
    white-space: nowrap;
  }
  .log-table td.num {
    text-align: right;
  }
  .log-table td.time {
    font-variant-numeric: tabular-nums;
    min-width: 10ch;
  }
  .address {
    min-width: 21ch;
  }
  .log-table td.result {
    overflow-wrap: normal;
  }
  .reason {
    color: var(--text-secondary);
    min-width: 18ch;
  }
  .reason em {
    display: block;
  }
  .outcome {
    display: inline-flex;
    align-items: baseline;
    gap: var(--spacing-02);
  }
  .key {
    flex: none;
    width: 10px;
    height: 10px;
    border-radius: var(--radius-sm);
  }
  .load-more {
    text-align: center;
    margin-top: var(--spacing-05);
  }

  /* Narrow screens: one block per record, each value with its column name. */
  @media (max-width: 800px) {
    .log-table thead {
      position: absolute;
      width: 1px;
      height: 1px;
      overflow: hidden;
      clip-path: inset(50%);
    }
    .log-table,
    .log-table tbody,
    .log-table tr {
      display: block;
    }
    .log-table tr {
      padding: var(--spacing-03) 0;
      border-bottom: 1px solid var(--border-subtle-02);
    }
    .log-table td,
    .log-table td.num,
    .log-table td.time,
    .log-table td.address,
    .log-table td.result,
    .log-table td.reason {
      display: grid;
      grid-template-columns: 8.5em minmax(0, 1fr);
      gap: var(--spacing-03);
      text-align: left;
      border: none;
      padding: var(--spacing-01) var(--spacing-04);
      min-width: 0;
    }
    .log-table td::before {
      content: attr(data-label);
      color: var(--text-helper);
    }
  }
</style>
