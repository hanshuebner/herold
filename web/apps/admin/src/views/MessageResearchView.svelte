<script lang="ts">
  import {
    messageResearch,
    type ReceivedHit,
    type SmtpEventHit,
    type SendOutcomeHit,
    type SentHit,
    type RecipientStatus,
    type SentRecipient,
    type MessageResearchHit,
  } from '../lib/message-research/message-research.svelte';
  import { formatRelative, formatAbsolute } from '../lib/format';
  import { t } from '../lib/i18n/i18n.svelte';

  // Load recent entries on first visit.
  $effect(() => {
    if (messageResearch.status === 'idle') {
      void messageResearch.load();
    }
  });

  function applyFilters(): void {
    void messageResearch.load();
  }

  function resetFilters(): void {
    messageResearch.resetFilters();
    void messageResearch.load();
  }

  // --- Source-type helpers --------------------------------------------------

  function isReceived(hit: MessageResearchHit): hit is ReceivedHit {
    return hit.source === 'received';
  }

  function isSent(hit: MessageResearchHit): hit is SentHit {
    return hit.source === 'sent';
  }

  /** Border and badge colour of a sent entry, by its worst recipient. */
  function sentClass(hit: SentHit): string {
    const has = (s: RecipientStatus) => hit.recipients.some((r) => r.status === s);
    if (hit.recipients.length === 0) return 'source-grey';
    if (has('refused')) return 'source-error';
    if (has('waiting')) return 'source-info';
    if (has('canceled') || has('unknown')) return 'source-grey';
    return 'source-success';
  }

  function recipientStatusLabel(rcpt: SentRecipient, route: SentHit['route']): string {
    switch (rcpt.status) {
      case 'waiting': return t('messageResearch.recipientStatus.waiting');
      case 'accepted':
        return route.kind === 'external'
          ? t('messageResearch.recipientStatus.acceptedExternal')
          : t('messageResearch.recipientStatus.accepted');
      case 'refused':
        // `reply` is a remote server's answer; without one no server refused.
        return rcpt.reply
          ? t('messageResearch.recipientStatus.refused')
          : t('messageResearch.recipientStatus.failed');
      case 'canceled': return t('messageResearch.recipientStatus.canceled');
      default: return t('messageResearch.recipientStatus.unknown');
    }
  }

  function recipientStatusClass(status: RecipientStatus): string {
    switch (status) {
      case 'waiting': return 'chip-blue';
      case 'accepted': return 'chip-green';
      case 'refused': return 'chip-red';
      default: return 'chip-grey';
    }
  }

  function routeLabel(route: SentHit['route']): string {
    if (route.kind === 'local') return t('messageResearch.route.local');
    return route.host
      ? t('messageResearch.route.externalNamed', { host: route.host })
      : t('messageResearch.route.externalUnnamed');
  }

  /** What is known about an external route once the server has accepted the
   * message for at least one recipient; null otherwise. */
  function externalNote(hit: SentHit): string | null {
    if (hit.route.kind !== 'external') return null;
    const accepted = hit.recipients.filter((r) => r.status === 'accepted').length;
    if (accepted === 0) return null;
    const all = accepted === hit.recipients.length;
    const host = hit.route.host;
    if (!host) {
      return all
        ? t('messageResearch.sent.externalNoteUnnamed')
        : t('messageResearch.sent.externalNotePartialUnnamed');
    }
    return all
      ? t('messageResearch.sent.externalNote', { host })
      : t('messageResearch.sent.externalNotePartial', { host });
  }

  function isSmtpEvent(hit: MessageResearchHit): hit is SmtpEventHit {
    return hit.source === 'smtp_event';
  }

  function isSendOutcome(hit: MessageResearchHit): hit is SendOutcomeHit {
    return hit.source === 'send_outcome';
  }

  /** CSS class for the source badge. */
  function sourceClass(hit: MessageResearchHit): string {
    switch (hit.source) {
      case 'received': return 'source-received';
      case 'sent': return sentClass(hit);
      case 'smtp_event': return smtpOutcomeClass((hit as SmtpEventHit).outcome);
      case 'send_outcome': return sendStateClass((hit as SendOutcomeHit).state);
      default: return 'source-grey';
    }
  }

  /** Label for the source badge. */
  function sourceLabel(hit: MessageResearchHit): string {
    switch (hit.source) {
      case 'received': return t('messageResearch.source.received');
      case 'sent': return t('messageResearch.source.sent');
      case 'smtp_event': return t('messageResearch.source.smtp');
      case 'send_outcome': return t('messageResearch.source.sendOutcome');
      default: return '';
    }
  }

  function smtpOutcomeClass(outcome: string): string {
    switch (outcome) {
      case 'success': return 'source-success';
      case 'failure': return 'source-error';
      default: return 'source-grey';
    }
  }

  function sendStateClass(state: string): string {
    switch (state) {
      case 'done': return 'source-success';
      case 'failed': return 'source-error';
      case 'deferred': return 'source-warning';
      case 'queued': return 'source-info';
      case 'inflight': return 'source-success';
      default: return 'source-grey';
    }
  }

  function outcomeChipClass(outcome: string): string {
    switch (outcome) {
      case 'success': return 'chip-green';
      case 'failure': return 'chip-red';
      default: return 'chip-grey';
    }
  }

  function stateChipClass(state: string): string {
    switch (state) {
      case 'done': return 'chip-green';
      case 'failed': return 'chip-red';
      case 'deferred': return 'chip-amber';
      case 'queued': return 'chip-blue';
      case 'inflight': return 'chip-green';
      default: return 'chip-grey';
    }
  }

  function verdictChipClass(verdict: string): string {
    switch (verdict) {
      case 'ham': return 'chip-green';
      case 'spam': return 'chip-red';
      case 'suspect': return 'chip-amber';
      default: return 'chip-grey';
    }
  }

  /** Percentage text for a classified verdict, or null when the verdict is
   * "unclassified" (a reason, not a score, is shown for those) or the
   * confidence is missing/out of range. */
  function confidencePercent(hit: ReceivedHit): string | null {
    if (hit.spam_verdict === 'unclassified') return null;
    const c = hit.spam_confidence;
    if (typeof c !== 'number' || !Number.isFinite(c) || c < 0 || c > 1) return null;
    return `${Math.round(c * 100)}%`;
  }

  function truncate(s: string, max = 80): string {
    if (!s || s.length <= max) return s;
    return s.slice(0, max) + '...';
  }

  function dispositionLabel(disposition: 'delivered_inbox' | 'delivered_junk'): string {
    return disposition === 'delivered_inbox'
      ? t('messageResearch.disposition.inbox')
      : t('messageResearch.disposition.junk');
  }

  function dispositionChipClass(disposition: string): string {
    switch (disposition) {
      case 'delivered_inbox': return 'chip-green';
      case 'delivered_junk': return 'chip-amber';
      default: return 'chip-grey';
    }
  }

  /** Human label for the ingest source ("Eingangsweg"), the write path
   * that recorded this message (re #143, maintainer finding #2). Null when
   * none was recorded. */
  function ingestSourceLabel(hit: ReceivedHit): string | null {
    if (!hit.ingest_source) return null;
    switch (hit.ingest_source) {
      case 'smtp': return t('messageResearch.ingestSource.smtp');
      case 'imap-import':
        return t('messageResearch.ingestSource.imapImport', { account: hit.ingest_source_ref });
      case 'jmap-import': return t('messageResearch.ingestSource.jmapImport');
      case 'imap-append': return t('messageResearch.ingestSource.imapAppend');
      case 'imap-copy': return t('messageResearch.ingestSource.imapCopy');
      case 'mailing-list-archive':
        return t('messageResearch.ingestSource.mailingListArchive', { account: hit.ingest_source_ref });
      case 'gmail-import': return t('messageResearch.ingestSource.gmailImport');
      default: return hit.ingest_source;
    }
  }

  /** Chip text for one entry in the current-mailboxes list, marking
   * Junk-attributed mailboxes (re #143, maintainer finding #1). */
  function mailboxLabel(mb: { name: string; is_junk: boolean }): string {
    return mb.is_junk ? `${mb.name} (${t('messageResearch.field.junk')})` : mb.name;
  }
</script>

<div class="research-page">
  <div class="page-header">
    <div class="page-header-left">
      <h1 class="page-title">{t('messageResearch.title')}</h1>
      {#if messageResearch.status === 'loading'}
        <div class="spinner" role="status" aria-label={t('common.loading')}></div>
      {/if}
    </div>
  </div>

  <!-- Search form -->
  <div class="filter-grid">
    <div class="filter-field">
      <label for="mr-sender" class="filter-label">{t('messageResearch.filter.sender')}</label>
      <input
        id="mr-sender"
        type="text"
        class="input"
        placeholder={t('messageResearch.filter.senderPlaceholder')}
        bind:value={messageResearch.senderFilter}
        onkeydown={(e) => { if (e.key === 'Enter') applyFilters(); }}
        aria-label={t('messageResearch.filter.senderAriaLabel')}
      />
    </div>
    <div class="filter-field">
      <label for="mr-recipient" class="filter-label">{t('messageResearch.filter.recipient')}</label>
      <input
        id="mr-recipient"
        type="text"
        class="input"
        placeholder={t('messageResearch.filter.recipientPlaceholder')}
        bind:value={messageResearch.recipientFilter}
        onkeydown={(e) => { if (e.key === 'Enter') applyFilters(); }}
        aria-label={t('messageResearch.filter.recipientAriaLabel')}
      />
    </div>
    <div class="filter-field">
      <label for="mr-message-id" class="filter-label">{t('messageResearch.filter.messageId')}</label>
      <input
        id="mr-message-id"
        type="text"
        class="input"
        placeholder={t('messageResearch.filter.messageIdPlaceholder')}
        bind:value={messageResearch.messageIdFilter}
        onkeydown={(e) => { if (e.key === 'Enter') applyFilters(); }}
        aria-label={t('messageResearch.filter.messageIdAriaLabel')}
      />
    </div>
    <div class="filter-field filter-date">
      <label for="mr-date-from" class="filter-label">{t('messageResearch.filter.from')}</label>
      <input
        id="mr-date-from"
        type="datetime-local"
        class="input"
        bind:value={messageResearch.dateFromFilter}
        aria-label={t('messageResearch.filter.fromAriaLabel')}
      />
    </div>
    <div class="filter-field filter-date">
      <label for="mr-date-to" class="filter-label">{t('messageResearch.filter.to')}</label>
      <input
        id="mr-date-to"
        type="datetime-local"
        class="input"
        bind:value={messageResearch.dateToFilter}
        aria-label={t('messageResearch.filter.toAriaLabel')}
      />
    </div>
    <div class="filter-actions">
      <button
        type="button"
        class="btn-primary"
        onclick={applyFilters}
        disabled={messageResearch.status === 'loading'}
      >
        {messageResearch.status === 'loading' ? t('common.loading') : t('messageResearch.filter.search')}
      </button>
      <button
        type="button"
        class="btn-secondary"
        onclick={resetFilters}
        disabled={messageResearch.status === 'loading'}
      >
        {t('messageResearch.filter.reset')}
      </button>
    </div>
  </div>

  {#if messageResearch.errorMessage && messageResearch.status === 'error'}
    <div class="page-error" role="alert">{messageResearch.errorMessage}</div>
  {/if}

  {#if messageResearch.status === 'ready' || messageResearch.items.length > 0}
    {#if messageResearch.items.length === 0}
      <p class="empty-state">{messageResearch.hasMore
        ? t('messageResearch.emptySoFar')
        : t('messageResearch.empty')}</p>
    {:else}
      <div class="timeline">
        {#each messageResearch.items as hit, i (hit.at + i)}
          <div class="timeline-entry {sourceClass(hit)}">
            <div class="entry-header">
              <span class="source-badge {sourceClass(hit)}">{sourceLabel(hit)}</span>
              <span
                class="entry-time"
                title={formatAbsolute(hit.at)}
              >{formatRelative(hit.at)}</span>
            </div>

            {#if isReceived(hit)}
              <!-- Received mail disposition -->
              <div class="entry-body">
                {#if hit.envelope.from}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.from')}</span>
                    <span class="entry-val mono-sm">{hit.envelope.from}</span>
                  </div>
                {/if}
                {#if hit.envelope.to}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.to')}</span>
                    <span class="entry-val mono-sm">{hit.envelope.to}</span>
                  </div>
                {/if}
                {#if ingestSourceLabel(hit)}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.ingestSource')}</span>
                    <span class="entry-val mono-sm">{ingestSourceLabel(hit)}</span>
                  </div>
                {/if}
                {#if hit.principal_email}
                  <div class="entry-row">
                    <span class="entry-key">{hit.ingest_source === 'smtp'
                      ? t('messageResearch.field.deliveredTo')
                      : t('messageResearch.field.principal')}</span>
                    <span class="entry-val mono-sm">{hit.principal_email}</span>
                  </div>
                {/if}
                {#if hit.disposition}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.disposition')}</span>
                    <span class="chip {dispositionChipClass(hit.disposition)}">{dispositionLabel(hit.disposition)}</span>
                  </div>
                {/if}
                {#if hit.mailboxes?.length}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.mailboxes')}</span>
                    <span class="entry-val mailbox-list">
                      {#each hit.mailboxes as mb (mb.name)}
                        <span class="chip {mb.is_junk ? 'chip-amber' : 'chip-grey'}">{mailboxLabel(mb)}</span>
                      {/each}
                    </span>
                  </div>
                {/if}
                {#if hit.spam_verdict}
                  {@const conf = confidencePercent(hit)}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.spamVerdict')}</span>
                    <span>
                      <span class="chip {verdictChipClass(hit.spam_verdict)}">{hit.spam_verdict}</span>
                      {#if conf}
                        <span class="confidence">({conf})</span>
                      {/if}
                    </span>
                  </div>
                  {#if hit.spam_verdict === 'unclassified' && hit.spam_reason}
                    <div class="entry-row">
                      <span class="entry-key">{t('messageResearch.field.spamReason')}</span>
                      <span class="entry-val">{hit.spam_reason}</span>
                    </div>
                  {/if}
                {/if}
                {#if hit.envelope.message_id}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.messageId')}</span>
                    <span class="entry-val mono-sm">{truncate(hit.envelope.message_id, 60)}</span>
                  </div>
                {/if}
              </div>

            {:else if isSent(hit)}
              {@const note = externalNote(hit)}
              <div class="entry-body">
                {#if hit.envelope.from || hit.mail_from}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.from')}</span>
                    <span class="entry-val mono-sm">{hit.envelope.from || hit.mail_from}</span>
                  </div>
                {/if}
                <div class="entry-row">
                  <span class="entry-key">{t('messageResearch.field.route')}</span>
                  <span class="entry-val">{routeLabel(hit.route)}</span>
                </div>
                {#if hit.recipients.length > 0}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.recipients')}</span>
                    <ul class="entry-val recipient-list">
                      {#each hit.recipients as rcpt, n (n)}
                        <li class="recipient">
                          <div class="recipient-line">
                            <span class="mono-sm">{rcpt.address}</span>
                            <span class="chip {recipientStatusClass(rcpt.status)}">{recipientStatusLabel(rcpt, hit.route)}</span>
                          </div>
                          {#if (rcpt.reply || rcpt.reason) && (rcpt.status === 'refused' || rcpt.status === 'waiting')}
                            <div class="recipient-detail">
                              {rcpt.reply
                                ? t('messageResearch.sent.reply')
                                : t('messageResearch.sent.reason')}
                              <span class={rcpt.status === 'refused' ? 'error-text' : 'mono-sm'}>{rcpt.reply || rcpt.reason}</span>
                            </div>
                          {/if}
                          {#if rcpt.status === 'waiting' && rcpt.last_attempt_at}
                            <div class="recipient-detail" title={formatAbsolute(rcpt.last_attempt_at)}>
                              {t('messageResearch.sent.lastAttempt', { time: formatRelative(rcpt.last_attempt_at) })}
                            </div>
                          {/if}
                        </li>
                      {/each}
                    </ul>
                  </div>
                {:else}
                  {#each [
                    { label: 'messageResearch.field.to', value: hit.envelope.to },
                    { label: 'messageResearch.field.cc', value: hit.envelope.cc },
                    { label: 'messageResearch.field.bcc', value: hit.envelope.bcc },
                  ] as header (header.label)}
                    {#if header.value}
                      <div class="entry-row">
                        <span class="entry-key">{t(header.label)}</span>
                        <span class="entry-val mono-sm">{header.value}</span>
                      </div>
                    {/if}
                  {/each}
                  <p class="route-note">{t('messageResearch.sent.outcomeGone')}</p>
                {/if}
                {#if note}
                  <p class="route-note">{note}</p>
                {/if}
                {#if hit.mailboxes?.length}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.sentCopy')}</span>
                    <span class="entry-val mailbox-list">
                      {#each hit.mailboxes as mb (mb.name)}
                        <span class="chip {mb.is_junk ? 'chip-amber' : 'chip-grey'}">{mailboxLabel(mb)}</span>
                      {/each}
                    </span>
                  </div>
                {/if}
                {#if hit.message_id || hit.envelope.message_id}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.messageId')}</span>
                    <span class="entry-val mono-sm">{truncate(hit.message_id || hit.envelope.message_id || '', 60)}</span>
                  </div>
                {/if}
              </div>

            {:else if isSmtpEvent(hit)}
              <!-- SMTP event (accept/reject/defer at SMTP time) -->
              <div class="entry-body">
                {#if hit.action}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.action')}</span>
                    <span class="entry-val mono-sm">{hit.action}</span>
                  </div>
                {/if}
                {#if hit.metadata?.mail_from}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.from')}</span>
                    <span class="entry-val mono-sm">{hit.metadata.mail_from}</span>
                  </div>
                {/if}
                {#if hit.metadata?.rcpt_to}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.recipient')}</span>
                    <span class="entry-val mono-sm">{hit.metadata.rcpt_to}</span>
                  </div>
                {/if}
                {#if hit.outcome}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.outcome')}</span>
                    <span class="chip {outcomeChipClass(hit.outcome)}">{hit.outcome}</span>
                  </div>
                {/if}
                {#if hit.actor_id}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.principal')}</span>
                    <span class="entry-val mono-sm">{hit.actor_id}</span>
                  </div>
                {/if}
                {#if hit.domain}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.domain')}</span>
                    <span class="entry-val mono-sm">{hit.domain}</span>
                  </div>
                {/if}
                {#if hit.message}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.message')}</span>
                    <span class="entry-val">{truncate(hit.message)}</span>
                  </div>
                {/if}
                {#if hit.remote_addr}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.ipAddress')}</span>
                    <span class="entry-val mono-sm">{hit.remote_addr}</span>
                  </div>
                {/if}
                {#if hit.ref}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.messageRef')}</span>
                    <span class="entry-val mono-sm">{truncate(hit.ref, 60)}</span>
                  </div>
                {/if}
              </div>

            {:else if isSendOutcome(hit)}
              <!-- Outbound send outcome -->
              <div class="entry-body">
                {#if hit.mail_from}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.from')}</span>
                    <span class="entry-val mono-sm">{hit.mail_from}</span>
                  </div>
                {/if}
                {#if hit.rcpt_to}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.to')}</span>
                    <span class="entry-val mono-sm">{hit.rcpt_to}</span>
                  </div>
                {/if}
                {#if hit.state}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.state')}</span>
                    <span class="chip {stateChipClass(hit.state)}">{hit.state}</span>
                  </div>
                {/if}
                {#if hit.attempts != null}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.attempts')}</span>
                    <span class="entry-val">{hit.attempts}</span>
                  </div>
                {/if}
                {#if hit.last_error}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.lastError')}</span>
                    <span class="entry-val error-text">{truncate(hit.last_error)}</span>
                  </div>
                {/if}
                {#if hit.envelope_id}
                  <div class="entry-row">
                    <span class="entry-key">{t('messageResearch.field.envelopeId')}</span>
                    <span class="entry-val mono-sm">{hit.envelope_id}</span>
                  </div>
                {/if}
              </div>
            {/if}
          </div>
        {/each}
      </div>
    {/if}

    {#if messageResearch.hasMore}
      <div class="load-more">
        <button
          type="button"
          class="btn-secondary"
          onclick={() => void messageResearch.loadMore()}
          disabled={messageResearch.status === 'loading'}
        >
          {messageResearch.status === 'loading' ? t('common.loading') : t('messageResearch.loadMore')}
        </button>
      </div>
    {/if}
  {:else if messageResearch.status !== 'loading' && messageResearch.status !== 'idle'}
    <p class="empty-state">{t('messageResearch.empty')}</p>
  {/if}
</div>

<style>
  .research-page {
    /* Fits the longest field label in either language. */
    --key-width: 180px;
    max-width: 900px;
  }

  /* ---- Page header ---- */
  .page-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-05);
    flex-wrap: wrap;
    margin-bottom: var(--spacing-05);
  }

  .page-header-left {
    display: flex;
    align-items: center;
    gap: var(--spacing-04);
  }

  .page-title {
    font-size: var(--type-heading-03-size);
    line-height: var(--type-heading-03-line);
    font-weight: var(--type-heading-03-weight);
    color: var(--text-primary);
    margin: 0;
  }

  .spinner {
    width: 18px;
    height: 18px;
    border: 2px solid var(--layer-02);
    border-top-color: var(--interactive);
    border-radius: 50%;
    animation: spin 800ms linear infinite;
    flex-shrink: 0;
  }
  @keyframes spin {
    to { transform: rotate(360deg); }
  }
  @media (prefers-reduced-motion: reduce) {
    .spinner { animation: none; }
  }

  /* ---- Filter grid ---- */
  .filter-grid {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: var(--spacing-04);
    margin-bottom: var(--spacing-05);
    padding: var(--spacing-05);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-lg);
  }

  .filter-field {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-02);
  }

  .filter-label {
    font-size: var(--type-body-compact-01-size);
    font-weight: 600;
    color: var(--text-secondary);
  }

  .input {
    padding: var(--spacing-02) var(--spacing-04);
    background: var(--background);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-md);
    color: var(--text-primary);
    font-family: var(--font-sans);
    font-size: var(--type-body-compact-01-size);
    min-height: var(--touch-min);
    transition: border-color var(--duration-fast-02) var(--easing-productive-enter);
  }
  .input:focus {
    outline: 2px solid var(--focus);
    outline-offset: -2px;
    border-color: var(--interactive);
  }

  .filter-actions {
    grid-column: 1 / -1;
    display: flex;
    gap: var(--spacing-03);
    align-items: center;
  }

  .page-error {
    font-size: var(--type-body-compact-01-size);
    color: var(--support-error);
    padding: var(--spacing-03) var(--spacing-04);
    background: color-mix(in srgb, var(--support-error) 10%, transparent);
    border-radius: var(--radius-md);
    border-left: 3px solid var(--support-error);
    margin-bottom: var(--spacing-05);
  }

  /* ---- Timeline ---- */
  .timeline {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-03);
  }

  .timeline-entry {
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-radius: var(--radius-lg);
    border-left-width: 4px;
    padding: var(--spacing-04) var(--spacing-05);
  }

  /* Left-border color per source */
  .source-received { border-left-color: var(--support-success); }
  .source-success   { border-left-color: var(--support-success); }
  .source-error     { border-left-color: var(--support-error); }
  .source-warning   { border-left-color: var(--support-warning); }
  .source-info      { border-left-color: var(--interactive); }
  .source-grey      { border-left-color: var(--text-helper); }

  /* ---- Entry header ---- */
  .entry-header {
    display: flex;
    align-items: center;
    gap: var(--spacing-03);
    margin-bottom: var(--spacing-03);
  }

  .source-badge {
    display: inline-block;
    padding: 1px var(--spacing-03);
    border-radius: var(--radius-pill);
    font-size: 11px;
    font-weight: 700;
    line-height: 18px;
    letter-spacing: 0.02em;
    text-transform: uppercase;
  }

  .source-badge.source-received {
    background: color-mix(in srgb, var(--support-success) 18%, transparent);
    color: var(--support-success);
  }
  .source-badge.source-success {
    background: color-mix(in srgb, var(--support-success) 18%, transparent);
    color: var(--support-success);
  }
  .source-badge.source-error {
    background: color-mix(in srgb, var(--support-error) 18%, transparent);
    color: var(--support-error);
  }
  .source-badge.source-warning {
    background: color-mix(in srgb, var(--support-warning) 18%, transparent);
    color: var(--support-warning);
  }
  .source-badge.source-info {
    background: color-mix(in srgb, var(--interactive) 18%, transparent);
    color: var(--interactive);
  }
  .source-badge.source-grey {
    background: color-mix(in srgb, var(--text-helper) 18%, transparent);
    color: var(--text-helper);
  }

  .entry-time {
    font-size: var(--type-body-compact-01-size);
    color: var(--text-secondary);
    cursor: default;
  }

  /* ---- Entry body ---- */
  .entry-body {
    display: flex;
    flex-direction: column;
    gap: var(--spacing-02);
  }

  .entry-row {
    display: flex;
    align-items: baseline;
    gap: var(--spacing-03);
    font-size: var(--type-body-compact-01-size);
  }

  .entry-key {
    flex: 0 0 var(--key-width, 180px);
    font-size: var(--type-body-compact-01-size);
    font-weight: 600;
    color: var(--text-secondary);
    overflow-wrap: anywhere;
  }

  .entry-val {
    color: var(--text-primary);
    overflow-wrap: anywhere;
    min-width: 0;
  }

  .recipient-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    flex: 1;
  }

  /* A rule and space between recipients keep each status and answer with its
   * own address, also when the status wraps below it. */
  .recipient + .recipient {
    margin-top: var(--spacing-03);
    padding-top: var(--spacing-03);
    border-top: 1px solid var(--border-subtle-01);
  }

  .recipient-line {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    column-gap: var(--spacing-03);
  }

  .recipient-detail {
    color: var(--text-secondary);
  }

  .route-note {
    margin: var(--spacing-04) 0 var(--spacing-02);
    padding-left: calc(var(--key-width, 180px) + var(--spacing-03));
    color: var(--text-secondary);
    font-size: var(--type-body-compact-01-size);
  }

  .mailbox-list {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-02);
  }

  .mono-sm {
    font-family: var(--font-mono);
    font-size: var(--type-code-01-size);
    color: var(--text-primary);
    word-break: break-all;
  }

  .error-text {
    color: var(--support-error);
    font-family: var(--font-mono);
    font-size: var(--type-code-01-size);
    word-break: break-all;
  }

  .confidence {
    font-size: var(--type-body-compact-01-size);
    color: var(--text-helper);
    margin-left: var(--spacing-02);
  }

  /* ---- Chips ---- */
  .chip {
    display: inline-block;
    padding: 1px var(--spacing-02);
    border-radius: var(--radius-pill);
    font-size: 11px;
    font-weight: 600;
    line-height: 18px;
  }
  .chip-blue {
    background: color-mix(in srgb, var(--interactive) 15%, transparent);
    color: var(--interactive);
  }
  .chip-amber {
    background: color-mix(in srgb, var(--support-warning) 15%, transparent);
    color: var(--support-warning);
  }
  .chip-grey {
    background: color-mix(in srgb, var(--text-helper) 15%, transparent);
    color: var(--text-helper);
  }
  .chip-red {
    background: color-mix(in srgb, var(--support-error) 15%, transparent);
    color: var(--support-error);
  }
  .chip-green {
    background: color-mix(in srgb, var(--support-success) 15%, transparent);
    color: var(--support-success);
  }

  .empty-state {
    color: var(--text-helper);
    font-size: var(--type-body-01-size);
    margin-top: var(--spacing-05);
  }

  .load-more {
    margin-top: var(--spacing-05);
    text-align: center;
  }

  /* ---- Narrow screens: labels sit above their values ---- */
  @media (max-width: 600px) {
    .filter-grid {
      grid-template-columns: minmax(0, 1fr);
    }
    .entry-row {
      flex-direction: column;
      align-items: flex-start;
      gap: 0;
    }
    .entry-key {
      flex-basis: auto;
    }
    .entry-val {
      max-width: 100%;
    }
    .recipient-list {
      width: 100%;
    }
    .route-note {
      padding-left: 0;
    }
  }

  /* ---- Buttons ---- */
  .btn-primary {
    padding: var(--spacing-03) var(--spacing-06);
    background: var(--interactive);
    color: var(--text-on-color);
    border-radius: var(--radius-md);
    font-family: var(--font-sans);
    font-size: var(--type-body-compact-01-size);
    font-weight: 600;
    min-height: var(--touch-min);
    cursor: pointer;
    border: none;
    transition: filter var(--duration-fast-02) var(--easing-productive-enter),
      opacity var(--duration-fast-02) var(--easing-productive-enter);
    white-space: nowrap;
  }
  .btn-primary:hover:not(:disabled) {
    filter: brightness(1.1);
  }
  .btn-primary:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }

  .btn-secondary {
    padding: var(--spacing-03) var(--spacing-06);
    background: var(--layer-02);
    color: var(--text-primary);
    border-radius: var(--radius-md);
    font-family: var(--font-sans);
    font-size: var(--type-body-compact-01-size);
    font-weight: 500;
    min-height: var(--touch-min);
    cursor: pointer;
    border: 1px solid var(--border-subtle-01);
    transition: background var(--duration-fast-02) var(--easing-productive-enter);
    white-space: nowrap;
  }
  .btn-secondary:hover:not(:disabled) {
    background: var(--layer-03);
  }
  .btn-secondary:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }
</style>
