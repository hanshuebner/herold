<script lang="ts">
  /**
   * One iMIP invitation (REQ-CAL-10..15, REQ-CAL-20..22, REQ-CAL-31).
   *
   * The card reflects the calendar entry the server's imip worker already
   * created for this UID, offers "Add to calendar" when it is missing, and
   * sends the REPLY from separate Accept / Tentative / Decline buttons; with an
   * active Google grant the same buttons carry the answer to Google Calendar.
   * "Add to calendar" renders one button per available `CalendarTarget`;
   * the herold target is the only one wired today.
   */
  import { untrack } from 'svelte';
  import Button from '@herold/design-system/Button.svelte';
  import { t } from '../i18n/i18n.svelte';
  import { router } from '../router/router.svelte';
  import { mail } from '../mail/store.svelte';
  import { buildSelfEmailSet } from '../mail/identity-match';
  import TextBody from '../mail/TextBody.svelte';
  import HtmlBody from '../mail/HtmlBody.svelte';
  import type { Email, Identity } from '../mail/types';
  import type { ParsedInvite, Partstat } from './ics';
  import { formatWhen, summarizeRRule } from './format';
  import {
    addToCalendar,
    findEntry,
    hasCalendars,
    heroldCalendarTarget,
    recordOwnPartstat,
    removeFromCalendar,
    type CalendarTarget,
  } from './calendar';
  import type { CalendarEntry } from './jscalendar';
  import { buildReplyMessage, sendReply, type ReplyPartstat } from './reply';

  import {
    rsvpToGoogle,
    type GoogleResponseStatus,
    connectGoogle,
    loadGoogleGrantState,
    NeedsConsentError,
    NotConfiguredError,
    type GoogleGrantState,
  } from './google';
  import { sync } from '../jmap/sync.svelte';

  interface Props {
    email: Email;
    invite: ParsedInvite;
    /** JMAP part id of the invitation part; the Google target needs it. */
    partId?: string | null;
  }
  let { email, invite, partId = null }: Props = $props();

  const targets: CalendarTarget[] = [heroldCalendarTarget];

  let selfEmails = $derived(buildSelfEmailSet(mail.identities.values()));
  let calendarsAvailable = $derived(hasCalendars());
  let when = $derived(formatWhen(invite));
  let rrule = $derived(invite.rrule ? summarizeRRule(invite.rrule) : null);

  let cancelled = $derived(invite.method === 'CANCEL' || invite.status === 'CANCELLED');
  let isRequest = $derived(invite.method === 'REQUEST' || invite.method === '');
  let isPublish = $derived(invite.method === 'PUBLISH');
  let isReply = $derived(invite.method === 'REPLY');
  let userIsOrganizer = $derived(
    invite.organizer !== null && selfEmails.has(invite.organizer.email),
  );

  /** The attendee row addressed to this user, if any. */
  let myRow = $derived(invite.attendees.find((a) => selfEmails.has(a.email)) ?? null);

  let entry = $state<CalendarEntry | null>(null);
  let entryLoaded = $state(false);
  let adding = $state(false);
  let removing = $state(false);
  let sending = $state<ReplyPartstat | null>(null);
  let responded = $state<ReplyPartstat | null>(null);
  let errorText = $state<string | null>(null);
  let showAttendees = $state(false);

  let googleState = $state<GoogleGrantState>('unknown');
  let googleSynced = $state<GoogleResponseStatus | null>(null);
  let connecting = $state(false);

  // The Google target follows the server-side grant; the grants endpoint
  // answers 404 / 503 when no Google OAuth client is configured.
  $effect(() => {
    let live = true;
    const load = (): void => {
      void loadGoogleGrantState().then((s) => {
        if (live) googleState = s;
      });
    };
    untrack(load);
    // A revoked or renewed grant moves the external account state.
    const unsubscribe = sync.on('ExternalAccount', load);
    return () => {
      live = false;
      unsubscribe();
    };
  });

  // The consent callback returns here with ?calendar_grant=<outcome> in the
  // hash route. Report a failed outcome on the card, then drop the parameter
  // so a reload does not repeat the message.
  $effect(() => {
    const outcome = router.getParam('calendar_grant');
    if (outcome === null) return;
    untrack(() => {
      router.replace(router.current.replace(/[?&]calendar_grant=[^&]*/, '').replace(/^([^?]*)&/, '$1?'));
      if (outcome === 'connected') return;
      const key = `invite.error.grant.${outcome}`;
      const text = t(key);
      errorText = text === key ? t('invite.error.grant.unknown', { outcome }) : text;
    });
  });

  const googleStatus: Record<ReplyPartstat, GoogleResponseStatus> = {
    ACCEPTED: 'accepted',
    TENTATIVE: 'tentative',
    DECLINED: 'declined',
  };

  /**
   * Carries a sent RSVP to the connected Google calendar. The REPLY is already
   * out, so a failure shows Google's message and leaves the RSVP state alone.
   */
  async function syncGoogle(partstat: ReplyPartstat): Promise<void> {
    if (googleState !== 'active' || !partId) return;
    googleSynced = null;
    try {
      const status = googleStatus[partstat];
      await rsvpToGoogle(email.id, partId, status);
      googleSynced = status;
    } catch (err) {
      if (err instanceof NeedsConsentError) {
        googleState = 'needs-consent';
      } else if (err instanceof NotConfiguredError) {
        googleState = 'unavailable';
      } else {
        errorText = t('invite.error.google', { reason: errMessage(err) });
      }
    }
  }

  async function onConnectGoogle(): Promise<void> {
    connecting = true;
    errorText = null;
    try {
      await connectGoogle();
    } catch (err) {
      if (err instanceof NotConfiguredError) {
        googleState = 'unavailable';
      } else {
        errorText = t('invite.error.googleConnect', { reason: errMessage(err) });
      }
      connecting = false;
    }
  }

  // Look the event up by UID so the card reflects what the imip worker
  // already stored.
  $effect(() => {
    const uid = invite.uid;
    if (!untrack(() => hasCalendars())) {
      entryLoaded = true;
      return;
    }
    let live = true;
    void findEntry(uid)
      .then((e) => {
        if (live) entry = e;
      })
      .catch(() => {
        // A failed lookup leaves the add button available.
      })
      .finally(() => {
        if (live) entryLoaded = true;
      });
    return () => {
      live = false;
    };
  });

  let onCalendar = $derived(entry !== null);

  /** The user's current PARTSTAT: this session's reply, the stored entry, then the invitation. */
  let myPartstat = $derived<Partstat>(
    responded ??
      (() => {
        const stored = entry?.participants.find((p) => selfEmails.has(p.email));
        if (stored && stored.partstat !== 'NEEDS-ACTION') return stored.partstat;
        return myRow?.partstat ?? 'NEEDS-ACTION';
      })(),
  );

  let headingText = $derived.by(() => {
    if (cancelled) return t('invite.heading.cancel');
    const who = invite.attendees[0]?.name ?? invite.attendees[0]?.email ?? invite.organizer?.email ?? '';
    switch (invite.method) {
      case 'REPLY': {
        const key = `invite.heading.reply.${invite.attendees[0]?.partstat ?? ''}`;
        const text = t(key, { who });
        return text === key ? t('invite.heading.reply.other', { who }) : text;
      }
      case 'COUNTER':
        return t('invite.heading.counter', { who });
      case 'REFRESH':
        return t('invite.heading.refresh', { who });
      case 'PUBLISH':
        return t('invite.heading.publish');
      default:
        return t('invite.heading.request');
    }
  });

  function personLabel(p: { email: string; name: string | null }): string {
    return p.name ? `${p.name} <${p.email}>` : p.email;
  }

  function errMessage(err: unknown): string {
    return err instanceof Error ? err.message : String(err);
  }

  async function onAdd(): Promise<void> {
    adding = true;
    errorText = null;
    try {
      entry = await addToCalendar(invite);
    } catch (err) {
      errorText = t('invite.error.add', { reason: errMessage(err) });
    } finally {
      adding = false;
    }
  }

  async function onRemove(): Promise<void> {
    if (!entry) return;
    removing = true;
    errorText = null;
    try {
      await removeFromCalendar(entry);
      entry = null;
    } catch (err) {
      errorText = t('invite.error.remove', { reason: errMessage(err) });
    } finally {
      removing = false;
    }
  }

  /** The identity a reply is sent as: the one the invitation was addressed to. */
  function replyIdentity(): { identity: Identity; email: string } | null {
    const ids = Array.from(mail.identities.values());
    const candidates = [
      ...invite.attendees.map((a) => a.email),
      ...(email.to ?? []).map((a) => a.email),
      ...(email.cc ?? []).map((a) => a.email),
    ].map((e) => e.trim().toLowerCase());
    for (const addr of candidates) {
      const hit = ids.find(
        (i) =>
          i.email.trim().toLowerCase() === addr ||
          (i.aliases ?? []).some((al) => al.trim().toLowerCase() === addr),
      );
      if (hit) return { identity: hit, email: addr };
    }
    const primary = mail.primaryIdentity;
    return primary ? { identity: primary, email: primary.email.toLowerCase() } : null;
  }

  async function onRespond(partstat: ReplyPartstat): Promise<void> {
    errorText = null;
    if (!invite.organizer) {
      errorText = t('invite.error.noOrganizer');
      return;
    }
    const who = replyIdentity();
    const accountId = mail.mailAccountId;
    const drafts = mail.drafts;
    if (!who || !accountId || !drafts) {
      errorText = t('invite.error.reply', { reason: 'no identity or Drafts mailbox' });
      return;
    }
    sending = partstat;
    try {
      const message = buildReplyMessage({
        invite,
        partstat,
        attendeeEmail: who.email,
        attendeeName: myRow?.name ?? who.identity.name ?? null,
        now: new Date(),
        fromEmail: who.identity.email,
        fromName: who.identity.name || null,
        toEmail: invite.organizer.email,
        toName: invite.organizer.name,
        inReplyTo: email.messageId ?? null,
        references: email.references ?? null,
      });
      await sendReply(
        {
          accountId,
          draftsMailboxId: drafts.id,
          sentMailboxId: mail.sent?.id ?? null,
          identity: who.identity,
        },
        message,
        invite.organizer.email,
      );
      responded = partstat;
      await syncGoogle(partstat);
      if (entry) {
        try {
          await recordOwnPartstat(entry, new Set([who.email, ...selfEmails]), partstat);
          entry = await findEntry(invite.uid);
        } catch {
          // The reply was sent; a stale local PARTSTAT is not fatal.
        }
      }
    } catch (err) {
      errorText = t('invite.error.reply', { reason: errMessage(err) });
    } finally {
      sending = null;
    }
  }

  const replyButtons: { partstat: ReplyPartstat; key: string; variant: 'primary' | 'secondary' }[] = [
    { partstat: 'ACCEPTED', key: 'invite.action.accept', variant: 'primary' },
    { partstat: 'TENTATIVE', key: 'invite.action.tentative', variant: 'secondary' },
    { partstat: 'DECLINED', key: 'invite.action.decline', variant: 'secondary' },
  ];

  let showRsvp = $derived(isRequest && !cancelled && !userIsOrganizer);
  let showAdd = $derived(!cancelled && !isReply && invite.method !== 'COUNTER' && invite.method !== 'REFRESH');
  let attendeeCountText = $derived(
    invite.attendees.length === 1
      ? t('invite.attendees.one')
      : t('invite.attendees.many', { count: invite.attendees.length }),
  );
</script>

<section
  class="invite-card"
  class:cancelled
  data-testid="invite-card"
  data-method={invite.method || 'REQUEST'}
  aria-label={headingText}
>
  <div class="head">
    <span class="heading" data-testid="invite-heading">{headingText}</span>
    {#if onCalendar && !cancelled}
      <span class="on-calendar" data-testid="invite-on-calendar">{t('invite.action.onCalendar')}</span>
    {/if}
  </div>

  <h3 class="title" class:struck={cancelled}>{invite.summary || t('invite.untitled')}</h3>

  <dl class="fields" class:struck={cancelled}>
    <dt>{t('invite.when')}</dt>
    <dd data-testid="invite-when">
      <span title={when.original ?? undefined}>{when.primary}</span>
      {#if rrule}
        <span class="rrule" data-testid="invite-rrule">{rrule}</span>
      {/if}
    </dd>
    {#if invite.location}
      <dt>{t('invite.where')}</dt>
      <dd data-testid="invite-location">{invite.location}</dd>
    {/if}
    {#if invite.organizer}
      <dt>{t('invite.organizer')}</dt>
      <dd data-testid="invite-organizer">{personLabel(invite.organizer)}</dd>
    {/if}
  </dl>

  {#if invite.attendees.length > 0}
    <div class="attendees">
      <button
        type="button"
        class="link-btn"
        aria-expanded={showAttendees}
        data-testid="invite-attendees-toggle"
        onclick={() => (showAttendees = !showAttendees)}
      >
        {isReply && userIsOrganizer ? t('invite.attendees.responses') : attendeeCountText}
      </button>
      {#if myRow && isRequest}
        <span class="my-status" data-testid="invite-my-status">
          {t('invite.myResponse', { status: t(`invite.partstat.${myPartstat}`) })}
        </span>
      {/if}
      {#if showAttendees}
        <ul class="attendee-list" data-testid="invite-attendee-list">
          {#each invite.attendees as a (a.email)}
            <li>
              <span class="who">{a.name ?? a.email}</span>
              {#if a.name}<span class="addr">{a.email}</span>{/if}
              {#if selfEmails.has(a.email)}<span class="addr">({t('invite.you')})</span>{/if}
              <span class="partstat">{t(`invite.partstat.${a.partstat}`)}</span>
            </li>
          {/each}
        </ul>
      {/if}
    </div>
  {/if}

  {#if invite.descriptionHtml}
    <div class="description"><HtmlBody html={invite.descriptionHtml} loadImages={false} /></div>
  {:else if invite.description}
    <div class="description" data-testid="invite-description"><TextBody text={invite.description} /></div>
  {/if}

  {#if invite.recurrenceId && showRsvp}
    <p class="note">{t('invite.occurrence')}</p>
  {:else if invite.rrule && showRsvp}
    <p class="note">{t('invite.series')}</p>
  {/if}

  <div class="actions">
    {#if showRsvp}
      {#each replyButtons as b (b.partstat)}
        <Button
          variant={myPartstat === b.partstat ? 'primary' : 'secondary'}
          compact
          disabled={sending !== null}
          testid={`invite-${b.partstat.toLowerCase()}`}
          onclick={() => void onRespond(b.partstat)}
        >
          {t(b.key)}
        </Button>
      {/each}
    {/if}

    {#if cancelled}
      {#if onCalendar && !entry?.readOnly}
        <Button
          variant="secondary"
          compact
          disabled={removing}
          testid="invite-remove"
          onclick={() => void onRemove()}
        >
          {removing ? t('invite.action.removing') : t('invite.action.remove')}
        </Button>
      {/if}
    {:else if showAdd && calendarsAvailable && entryLoaded}
      {#each targets as target (target.id)}
        {#if target.available() && !onCalendar}
          <Button
            variant="secondary"
            compact
            disabled={adding}
            testid={`invite-add-${target.id}`}
            onclick={() => void onAdd()}
          >
            {adding ? t('invite.action.adding') : t(target.labelKey)}
          </Button>
        {/if}
      {/each}
    {/if}
    {#if showAdd && !cancelled && googleState === 'needs-consent' && partId}
      <Button
        variant="secondary"
        compact
        disabled={connecting}
        testid="invite-connect-google"
        onclick={() => void onConnectGoogle()}
      >
        {t('invite.action.connectGoogle')}
      </Button>
    {/if}
  </div>

  {#if sending}
    <p class="status" role="status">{t('invite.sending')}</p>
  {:else if responded}
    <p class="status" role="status" data-testid="invite-sent">{t(`invite.sent.${responded}`)}</p>
  {/if}
  {#if googleSynced}
    <p class="status" role="status" data-testid="invite-google-synced">
      {t(googleSynced === 'declined' ? 'invite.action.googleRemoved' : 'invite.action.googleAdded')}
    </p>
  {/if}
  {#if errorText}
    <p class="error" role="alert" data-testid="invite-error">{errorText}</p>
  {/if}
  {#if !calendarsAvailable && (isRequest || isPublish) && !cancelled}
    <p class="footer-note" data-testid="invite-no-calendar">{t('invite.footer.noCalendar')}</p>
  {/if}
</section>

<style>
  .invite-card {
    margin: 0 0 var(--spacing-04);
    padding: var(--spacing-04) var(--spacing-05);
    background: var(--layer-01);
    border: 1px solid var(--border-subtle-01);
    border-left: 4px solid var(--interactive);
    border-radius: var(--radius-md);
    color: var(--text-primary);
    font-size: var(--type-body-compact-01-size);
  }
  .invite-card.cancelled {
    border-left-color: var(--support-error);
  }
  .head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--spacing-04);
    color: var(--text-secondary);
    font-size: var(--type-label-01-size, 0.75rem);
    text-transform: uppercase;
    letter-spacing: 0.04em;
  }
  .on-calendar {
    color: var(--support-success);
    font-weight: 600;
  }
  .title {
    margin: var(--spacing-02) 0 var(--spacing-03);
    font-size: var(--type-heading-03-size, 1.125rem);
    font-weight: 600;
  }
  .struck {
    text-decoration: line-through;
    color: var(--text-secondary);
  }
  .fields {
    display: grid;
    grid-template-columns: max-content 1fr;
    gap: var(--spacing-02) var(--spacing-04);
    margin: 0 0 var(--spacing-03);
  }
  .fields dt {
    color: var(--text-secondary);
  }
  .fields dd {
    margin: 0;
    overflow-wrap: anywhere;
  }
  .rrule {
    display: block;
    color: var(--text-secondary);
  }
  .attendees {
    margin-bottom: var(--spacing-03);
  }
  .link-btn {
    color: var(--interactive);
    font-weight: 600;
    padding: 0;
  }
  .link-btn:hover {
    text-decoration: underline;
  }
  .my-status {
    margin-left: var(--spacing-04);
    color: var(--text-secondary);
  }
  .attendee-list {
    list-style: none;
    margin: var(--spacing-02) 0 0;
    padding: 0;
  }
  .attendee-list li {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-03);
    padding: var(--spacing-01) 0;
  }
  .attendee-list .addr {
    color: var(--text-secondary);
  }
  .attendee-list .partstat {
    margin-left: auto;
    color: var(--text-secondary);
  }
  .description {
    margin: 0 0 var(--spacing-03);
    padding-top: var(--spacing-03);
    border-top: 1px solid var(--border-subtle-01);
  }
  .note,
  .status,
  .footer-note {
    margin: var(--spacing-02) 0 0;
    color: var(--text-secondary);
  }
  .error {
    margin: var(--spacing-02) 0 0;
    color: var(--support-error);
  }
  .actions {
    display: flex;
    flex-wrap: wrap;
    gap: var(--spacing-03);
    margin-top: var(--spacing-03);
  }
  @media print {
    .actions {
      display: none;
    }
  }
</style>
