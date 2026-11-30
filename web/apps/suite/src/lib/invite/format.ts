/**
 * Presentation helpers for the invitation card: local-timezone date /
 * time ranges (REQ-CAL-10..12) and the RRULE summariser (REQ-CAL-13).
 */

import { t, localeTag } from '../i18n/i18n.svelte';
import type { InviteRRule, ParsedInvite } from './ics';

export interface WhenText {
  /** The range in the viewer's local time zone. */
  primary: string;
  /** The range in the event's own zone when it differs from the viewer's; else null. */
  original: string | null;
}

export function localZone(): string {
  return Intl.DateTimeFormat().resolvedOptions().timeZone;
}

function sameLocalDay(a: Date, b: Date): boolean {
  return (
    a.getFullYear() === b.getFullYear() &&
    a.getMonth() === b.getMonth() &&
    a.getDate() === b.getDate()
  );
}

function dayFormat(timeZone?: string): Intl.DateTimeFormat {
  return new Intl.DateTimeFormat(localeTag(), {
    weekday: 'long',
    day: 'numeric',
    month: 'long',
    year: 'numeric',
    timeZone,
  });
}

function timeFormat(timeZone?: string, withZone = false): Intl.DateTimeFormat {
  return new Intl.DateTimeFormat(localeTag(), {
    hour: '2-digit',
    minute: '2-digit',
    timeZone,
    ...(withZone ? { timeZoneName: 'short' as const } : {}),
  });
}

function sameDayIn(a: Date, b: Date, timeZone?: string): boolean {
  const f = new Intl.DateTimeFormat('en-CA', { timeZone, year: 'numeric', month: '2-digit', day: '2-digit' });
  return f.format(a) === f.format(b);
}

/** Formats start..end in `timeZone` (undefined = viewer's zone). */
function formatTimedRange(start: Date, end: Date, timeZone?: string): string {
  const day = dayFormat(timeZone);
  const time = timeFormat(timeZone);
  const timeZ = timeFormat(timeZone, true);
  if (end.getTime() === start.getTime()) {
    return `${day.format(start)}, ${timeZ.format(start)}`;
  }
  // An end exactly at midnight belongs to the previous day's range visually.
  if (sameDayIn(start, end, timeZone)) {
    return `${day.format(start)}, ${time.format(start)}–${timeZ.format(end)}`;
  }
  return `${day.format(start)}, ${time.format(start)} – ${day.format(end)}, ${timeZ.format(end)}`;
}

/** All-day range: no time component (REQ-CAL-12). `end` is exclusive. */
function formatAllDayRange(start: Date, end: Date): string {
  const day = dayFormat();
  const lastDay = new Date(end.getFullYear(), end.getMonth(), end.getDate() - 1);
  if (lastDay.getTime() <= start.getTime() || sameLocalDay(start, lastDay)) {
    return day.format(start);
  }
  return `${day.format(start)} – ${day.format(lastDay)}`;
}

/**
 * The card's "when" line. Timed events render in the viewer's zone with
 * the event's own zone as the tooltip when it differs (REQ-CAL-11).
 */
export function formatWhen(invite: Pick<ParsedInvite, 'allDay' | 'start' | 'end' | 'tzid'>): WhenText {
  if (invite.allDay) {
    return { primary: formatAllDayRange(invite.start, invite.end), original: null };
  }
  const primary = formatTimedRange(invite.start, invite.end);
  let original: string | null = null;
  if (invite.tzid && invite.tzid !== localZone()) {
    original = `${formatTimedRange(invite.start, invite.end, invite.tzid)} (${invite.tzid})`;
  }
  return { primary, original };
}

const DAY_INDEX: Record<string, number> = { MO: 0, TU: 1, WE: 2, TH: 3, FR: 4, SA: 5, SU: 6 };

/** Localised weekday name for an iCalendar day code. */
export function weekdayName(code: string): string {
  // 2024-01-01 is a Monday.
  const d = new Date(Date.UTC(2024, 0, 1 + (DAY_INDEX[code] ?? 0)));
  return new Intl.DateTimeFormat(localeTag(), { weekday: 'long', timeZone: 'UTC' }).format(d);
}

function listJoin(items: string[]): string {
  try {
    return new Intl.ListFormat(localeTag(), { style: 'long', type: 'conjunction' }).format(items);
  } catch {
    return items.join(', ');
  }
}

function untilText(until: Date): string {
  return new Intl.DateTimeFormat(localeTag(), { day: 'numeric', month: 'short', year: 'numeric' }).format(until);
}

/**
 * Plain-text RRULE summary (REQ-CAL-13). Handles FREQ + INTERVAL + BYDAY /
 * BYMONTHDAY + UNTIL + COUNT; anything else yields the custom-recurrence
 * fallback.
 */
export function summarizeRRule(rule: InviteRRule): string {
  const custom = t('invite.rrule.custom');
  if (rule.unsupported.length > 0 || rule.bySetPos.length > 0) return custom;
  const n = rule.interval;
  let base: string | null = null;
  switch (rule.freq) {
    case 'DAILY':
      if (rule.byDay.length || rule.byMonthDay.length || rule.byMonth.length) return custom;
      base = n === 1 ? t('invite.rrule.daily') : t('invite.rrule.dailyN', { n });
      break;
    case 'WEEKLY': {
      if (rule.byMonthDay.length || rule.byMonth.length || rule.byDay.some((d) => d.nth !== 0)) return custom;
      if (rule.byDay.length === 0) {
        base = n === 1 ? t('invite.rrule.weekly') : t('invite.rrule.weeklyN', { n });
      } else {
        const days = listJoin(
          rule.byDay.map((d) => t('invite.rrule.weekdayPlural', { weekday: weekdayName(d.day) })),
        );
        base =
          n === 1
            ? t('invite.rrule.weeklyOn', { days })
            : t('invite.rrule.weeklyNOn', { n, days });
      }
      break;
    }
    case 'MONTHLY': {
      if (rule.byMonth.length) return custom;
      const monthDay = rule.byMonthDay[0];
      const nthDay = rule.byDay[0];
      if (rule.byMonthDay.length === 1 && rule.byDay.length === 0 && monthDay !== undefined && monthDay > 0) {
        const day = monthDay;
        base = n === 1 ? t('invite.rrule.monthlyDay', { day }) : t('invite.rrule.monthlyNDay', { n, day });
      } else if (rule.byDay.length === 1 && nthDay && nthDay.nth !== 0 && rule.byMonthDay.length === 0) {
        const nthKey = `invite.nth.${nthDay.nth}`;
        const nth = t(nthKey);
        if (nth === nthKey) return custom;
        const weekday = weekdayName(nthDay.day);
        base =
          n === 1
            ? t('invite.rrule.monthlyNth', { nth, weekday })
            : t('invite.rrule.monthlyNNth', { n, nth, weekday });
      } else if (rule.byDay.length === 0 && rule.byMonthDay.length === 0) {
        base = n === 1 ? t('invite.rrule.monthly') : t('invite.rrule.monthlyN', { n });
      } else {
        return custom;
      }
      break;
    }
    case 'YEARLY':
      if (rule.byDay.length || rule.byMonthDay.length || rule.byMonth.length > 1) return custom;
      base = n === 1 ? t('invite.rrule.yearly') : t('invite.rrule.yearlyN', { n });
      break;
    default:
      return custom;
  }
  if (rule.until) return t('invite.rrule.until', { base, date: untilText(rule.until) });
  if (rule.count) return t('invite.rrule.count', { base, n: rule.count });
  return base;
}
