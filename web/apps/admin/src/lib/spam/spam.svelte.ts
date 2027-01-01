/**
 * Spam filter statistics and log (re #626, REQ-ADM-330..332).
 *
 * GET /api/v1/admin/spam-log/stats and GET /api/v1/admin/spam-log. Days are
 * calendar days of the browser's time zone. A response that a later request
 * has overtaken is dropped.
 */

import { apiGet } from '../api/client';
import { t } from '../i18n/i18n.svelte';
import { logUrl, type Days, type Outcome, type ScoreCount, type SpamQuery } from './spam-query';

export interface Counts {
  classified: number;
  refused: number;
  junk: number;
  delivered: number;
  delivered_spam: number;
  forwarded: number;
  discarded: number;
  not_classified: number;
}

export interface DayCounts extends Counts {
  date: string;
}

export interface SpamStats {
  days: number;
  timezone: string;
  since: string;
  /** Time of the oldest record, in the requested time zone. */
  recording_since: string | null;
  retention_days: number;
  totals: Counts;
  refused_share: number;
  per_day: DayCounts[];
  top_sender_domains: { domain: string; count: number }[];
  top_recipients: { address: string; count: number }[];
  score_distribution: ScoreCount[];
}

export interface SpamLogItem {
  id: string;
  at: string;
  source: string;
  verdict: string;
  score: number | null;
  outcome: Outcome;
  reason: string;
  delivery_override?: string;
  delivery_cause?: string;
  sender: string;
  sender_domain: string;
  recipients: string[];
  subject: string;
  message_id: string;
}

interface LogPage {
  items: SpamLogItem[];
  next: string | null;
}

export type LoadStatus = 'loading' | 'ready' | 'error';

function timeZone(): string {
  return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
}

class SpamState {
  stats = $state<SpamStats | null>(null);
  statsStatus = $state<LoadStatus>('loading');
  statsError = $state<string | null>(null);

  items = $state<SpamLogItem[]>([]);
  next = $state<string | null>(null);
  logStatus = $state<LoadStatus>('loading');
  logError = $state<string | null>(null);

  #statsSeq = 0;
  #logSeq = 0;

  async loadStats(days: Days): Promise<void> {
    const seq = ++this.#statsSeq;
    this.statsStatus = 'loading';
    this.statsError = null;
    const params = new URLSearchParams({ days: String(days), tz: timeZone() });
    const res = await apiGet<SpamStats>(`/api/v1/admin/spam-log/stats?${params.toString()}`);
    if (seq !== this.#statsSeq) return;
    if (!res.ok || res.data === null) {
      this.stats = null;
      this.statsError = res.errorMessage ?? t('spam.error.stats');
      this.statsStatus = 'error';
      return;
    }
    this.stats = res.data;
    this.statsStatus = 'ready';
  }

  async loadLog(query: SpamQuery): Promise<void> {
    const seq = ++this.#logSeq;
    this.logStatus = 'loading';
    this.logError = null;
    this.next = null;
    const res = await apiGet<LogPage>(logUrl(query, timeZone()));
    if (seq !== this.#logSeq) return;
    if (!res.ok || res.data === null) {
      this.items = [];
      this.logError = res.errorMessage ?? t('spam.error.log');
      this.logStatus = 'error';
      return;
    }
    this.items = res.data.items;
    this.next = res.data.next;
    this.logStatus = 'ready';
  }

  async loadMore(query: SpamQuery): Promise<void> {
    if (this.next === null || this.logStatus === 'loading') return;
    const seq = ++this.#logSeq;
    this.logStatus = 'loading';
    this.logError = null;
    const res = await apiGet<LogPage>(logUrl(query, timeZone(), this.next));
    if (seq !== this.#logSeq) return;
    if (!res.ok || res.data === null) {
      this.logError = res.errorMessage ?? t('spam.error.log');
    } else {
      this.items = [...this.items, ...res.data.items];
      this.next = res.data.next;
    }
    this.logStatus = 'ready';
  }
}

export const spam = new SpamState();
