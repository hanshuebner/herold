/**
 * Message-research state (REQ-ADM-306).
 *
 * Loads GET /api/v1/admin/message-research with before_us cursor + limit.
 * Supports sender, recipient, message_id, date_from, date_to filters. No
 * subject filter: the surface is envelope metadata and disposition only,
 * never message content (re #143, maintainer finding #4).
 * Default limit 50; "Weitere laden" appends via before_us cursor.
 *
 * Results are returned newest-first by the server.
 * Timestamps (at) are RFC3339 strings.
 */

import { apiGet } from '../api/client';
import { t } from '../i18n/i18n.svelte';

// --- Type definitions -------------------------------------------------------

/** One of the write paths that records a message (re #143). "" means the
 * ingest path was not recorded, either because the row predates the
 * ingest_source column or because the write path has not been updated. */
export type IngestSource =
  | ''
  | 'smtp'
  | 'imap-import'
  | 'jmap-import'
  | 'imap-append'
  | 'imap-copy'
  | 'mailing-list-archive'
  | 'gmail-import';

export interface ReceivedMailbox {
  name: string;
  is_junk: boolean;
}

export interface ReceivedHit {
  source: 'received';
  at: string;
  principal_id: number;
  /** Resolved CanonicalEmail of principal_id, or "" if not resolvable. */
  principal_email: string;
  /**
   * Recorded-at-ingest delivery disposition (re #143): what the SMTP
   * ingest path decided when the message was accepted, immutable
   * regardless of later moves. "" means not recorded (row predates the
   * disposition column, or was written by a non-SMTP-ingest path) --
   * render as "unknown" with an explicit reason, never inferred from
   * mailbox_name/is_junk.
   */
  disposition: '' | 'delivered_inbox' | 'delivered_junk';
  /** Write path that produced this row. "" = not recorded. */
  ingest_source: IngestSource;
  /** Import account name (imap-import) or list address
   * (mailing-list-archive); "" otherwise or when not recorded. */
  ingest_source_ref: string;
  /** LIVE state: every mailbox the message currently sits in ("where is
   * it now"), which can differ from the recorded disposition after a
   * later move/refile (re #143, maintainer finding #1). */
  mailboxes: ReceivedMailbox[];
  mailbox_name: string;
  is_junk: boolean;
  spam_verdict?: string;
  spam_confidence?: number;
  /** Classifier explanation. Always present when spam_verdict is
   * "unclassified" (the classifier-failure reason); may also be set
   * for a genuine verdict. */
  spam_reason?: string;
  envelope: {
    from: string;
    to: string;
    cc: string;
    bcc: string;
    reply_to: string;
    message_id: string;
    in_reply_to: string;
    references: string;
    date?: string;
  };
}

export interface SmtpEventHit {
  source: 'smtp_event';
  at: string;
  action: string;
  actor_id: string;
  /**
   * The event's subject-of-record: "message:<blob hash>" for
   * smtp.accept/<source>.accept, "recipient:<addr>" for
   * smtp.synthetic_accept/smtp.attpol, "rcpt:<addr>" for
   * smtp.rcpt.resolve. Never the email Subject header; render under a
   * "message reference" label, never "Empfaenger"/"Recipient"
   * (re #143, maintainer finding #3).
   */
  ref: string;
  /** smtp.accept carries mail_from and comma-separated rcpt_to here. */
  metadata?: Record<string, string>;
  remote_addr: string;
  outcome: 'success' | 'failure' | 'unknown';
  message: string;
  domain: string;
}

export interface SendOutcomeHit {
  source: 'send_outcome';
  at: string;
  queue_id: number;
  mail_from: string;
  rcpt_to: string;
  envelope_id: string;
  state: string;
  attempts: number;
  last_error?: string;
  last_attempt_at?: string;
}

export type RecipientStatus = 'waiting' | 'accepted' | 'refused' | 'canceled' | 'unknown';

export interface SentRecipient {
  address: string;
  status: RecipientStatus;
  /** A remote server's answer, never a text of this server. */
  reply?: string;
  /** This server's own explanation when no remote server answered. */
  reason?: string;
  attempts?: number;
  last_attempt_at?: string;
  queue_id?: number;
}

/** host names the external server used for this message; it is absent for
 * messages sent before it was recorded. */
export type SentRoute = { kind: 'local' } | { kind: 'external'; host?: string };

/** One submission: the Sent copy and its queue rows belong to this entry. */
export interface SentHit {
  source: 'sent';
  at: string;
  principal_id: number;
  principal_email: string;
  message_id?: string;
  envelope_id?: string;
  mail_from: string;
  envelope: Partial<ReceivedHit['envelope']>;
  /** Where the copy is now; absent without a copy. */
  mailboxes?: ReceivedMailbox[];
  route: SentRoute;
  /** One per envelope recipient, in envelope order. */
  recipients: SentRecipient[];
}

export type MessageResearchHit = ReceivedHit | SentHit | SmtpEventHit | SendOutcomeHit;

export type MessageResearchStatus = 'idle' | 'loading' | 'ready' | 'error';

// --- Helpers ----------------------------------------------------------------

/**
 * Convert a datetime-local input value ("YYYY-MM-DDTHH:MM") to RFC3339.
 * The input is treated as UTC. Returns null if the input does not parse.
 *
 * Exported for unit testing.
 */
export function toRFC3339(raw: string): string | null {
  const d = new Date(raw.includes(':') ? raw + ':00Z' : raw + 'T00:00:00Z');
  if (isNaN(d.getTime())) return null;
  return d.toISOString().replace('.000Z', 'Z');
}

// --- State class ------------------------------------------------------------

const PAGE_LIMIT = 50;

/** Empty pages followed in one request before "Load more" is handed back. */
const MAX_EMPTY_PAGES = 20;

type Page = { items: MessageResearchHit[]; next: string | null };

class MessageResearchState {
  status = $state<MessageResearchStatus>('idle');
  items = $state<MessageResearchHit[]>([]);
  cursor = $state<string | null>(null);
  hasMore = $state(false);
  errorMessage = $state<string | null>(null);

  senderFilter = $state('');
  recipientFilter = $state('');
  messageIdFilter = $state('');
  dateFromFilter = $state('');
  dateToFilter = $state('');

  buildUrl(beforeUs?: string): string {
    const params = new URLSearchParams();
    params.set('limit', String(PAGE_LIMIT));
    if (this.senderFilter.trim()) {
      params.set('sender', this.senderFilter.trim());
    }
    if (this.recipientFilter.trim()) {
      params.set('recipient', this.recipientFilter.trim());
    }
    if (this.messageIdFilter.trim()) {
      params.set('message_id', this.messageIdFilter.trim());
    }
    if (this.dateFromFilter.trim()) {
      const dateFrom = toRFC3339(this.dateFromFilter.trim());
      if (dateFrom) params.set('date_from', dateFrom);
    }
    if (this.dateToFilter.trim()) {
      const dateTo = toRFC3339(this.dateToFilter.trim());
      if (dateTo) params.set('date_to', dateTo);
    }
    if (beforeUs) {
      params.set('before_us', beforeUs);
    }
    return `/api/v1/admin/message-research?${params.toString()}`;
  }

  async load(): Promise<void> {
    this.status = 'loading';
    this.errorMessage = null;
    this.cursor = null;
    this.items = [];
    this.hasMore = false;

    const result = await this.fetchPage();

    if (!result.ok || result.data === null) {
      this.errorMessage = result.errorMessage ?? t('messageResearch.error.loadFailed');
      this.status = 'error';
      return;
    }

    this.items = result.data.items ?? [];
    this.cursor = result.data.next ?? null;
    this.hasMore = this.cursor !== null;
    this.status = 'ready';
  }

  async loadMore(): Promise<void> {
    if (!this.hasMore || this.status === 'loading' || this.cursor === null) return;
    this.status = 'loading';

    const result = await this.fetchPage(this.cursor);

    if (!result.ok || result.data === null) {
      this.errorMessage = result.errorMessage ?? t('messageResearch.error.loadMoreFailed');
      this.status = 'ready';
      return;
    }

    this.items = [...this.items, ...(result.data.items ?? [])];
    this.cursor = result.data.next ?? null;
    this.hasMore = this.cursor !== null;
    this.status = 'ready';
  }

  /** The next page that holds entries. The server may answer with a short or
   * empty page and still name a cursor. */
  private async fetchPage(beforeUs?: string) {
    let result = await apiGet<Page>(this.buildUrl(beforeUs));
    for (let n = 1; n < MAX_EMPTY_PAGES; n++) {
      const next = result.data?.next;
      if (!result.ok || !next || result.data?.items?.length) break;
      result = await apiGet<Page>(this.buildUrl(next));
    }
    return result;
  }

  resetFilters(): void {
    this.senderFilter = '';
    this.recipientFilter = '';
    this.messageIdFilter = '';
    this.dateFromFilter = '';
    this.dateToFilter = '';
  }
}

export const messageResearch = new MessageResearchState();
