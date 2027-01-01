/**
 * Pure helpers of the spam filter page (re #626): the page state held in
 * the address, the chart scale and the score distribution bins.
 */

export const OUTCOMES = [
  'refused',
  'junk',
  'delivered',
  'delivered_spam',
  'forwarded',
  'discarded',
  'not_classified',
] as const;
export type Outcome = (typeof OUTCOMES)[number];

/** Why a message with a spam verdict was delivered (REQ-FILT-151). */
export const DELIVERY_CAUSES = ['mailing_list', 'webhook', 'filter'] as const;

export const VERDICTS = ['spam', 'suspect', 'ham', 'unclassified'] as const;
export type Verdict = (typeof VERDICTS)[number];

export type Days = 7 | 30;

export interface SpamQuery {
  days: Days;
  outcome: Outcome | '';
  verdict: Verdict | '';
  senderDomain: string;
  recipient: string;
}

function oneOf<T extends string>(list: readonly T[], value: string | null): T | '' {
  return list.find((v) => v === value) ?? '';
}

export function parseQuery(params: URLSearchParams): SpamQuery {
  return {
    days: params.get('days') === '7' ? 7 : 30,
    outcome: oneOf(OUTCOMES, params.get('outcome')),
    verdict: oneOf(VERDICTS, params.get('verdict')),
    senderDomain: (params.get('sender_domain') ?? '').trim(),
    recipient: (params.get('recipient') ?? '').trim(),
  };
}

export function hasFilters(q: SpamQuery): boolean {
  return q.outcome !== '' || q.verdict !== '' || q.senderDomain !== '' || q.recipient !== '';
}

function filterParams(q: SpamQuery): URLSearchParams {
  const p = new URLSearchParams({ days: String(q.days) });
  if (q.outcome) p.set('outcome', q.outcome);
  if (q.verdict) p.set('verdict', q.verdict);
  if (q.senderDomain) p.set('sender_domain', q.senderDomain);
  if (q.recipient) p.set('recipient', q.recipient);
  return p;
}

/** Router path of the page showing q. */
export function spamPath(q: SpamQuery): string {
  return `/spam?${filterParams(q).toString()}`;
}

/** API request of one log page. */
export function logUrl(q: SpamQuery, tz: string, cursor: string | null = null): string {
  const p = filterParams(q);
  p.set('tz', tz);
  p.set('limit', '50');
  if (cursor !== null) p.set('cursor', cursor);
  return `/api/v1/admin/spam-log?${p.toString()}`;
}

/** Smallest "round" axis maximum at or above n, with an integer midpoint. */
export function niceMax(n: number): number {
  if (n <= 4) return 4;
  const scale = 10 ** Math.floor(Math.log10(n));
  for (const step of [1, 2, 4, 6, 8, 10]) {
    if (step * scale >= n) return step * scale;
  }
  return 10 * scale;
}

export interface ScoreCount {
  score: number;
  count: number;
}

export interface ScoreBin {
  /** Lowest and highest hundredth of the bin; equal for single values. */
  from: number;
  to: number;
  count: number;
}

const MAX_SCORE_ROWS = 25;

/**
 * Rows of the score distribution: one per hundredth, or bins of five
 * hundredths when the observed range is too long for that.
 */
export function scoreBins(scores: readonly ScoreCount[]): ScoreBin[] {
  const width = scores.length > MAX_SCORE_ROWS ? 5 : 1;
  const bins = new Map<number, ScoreBin>();
  for (const s of scores) {
    const h = Math.round(s.score * 100);
    // 1.00 belongs to the top bin 0.95-1.00.
    const from = Math.floor((width > 1 ? Math.min(h, 99) : h) / width) * width;
    const bin = bins.get(from);
    if (bin) {
      bin.count += s.count;
      bin.to = Math.max(bin.to, h);
    } else {
      bins.set(from, { from: h, to: h, count: s.count });
    }
  }
  return [...bins.values()];
}
