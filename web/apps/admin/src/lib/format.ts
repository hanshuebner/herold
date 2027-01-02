/**
 * Locale-aware formatting helpers for the admin SPA.
 *
 * All formatters use the page's language (localeTag()), so the text around a
 * time and the time itself match. The locale is reactive state: a template
 * that calls a formatter re-renders on a language change. Time zone is always
 * browser-resolved (no timeZone key in any format options object).
 * Hour-bearing format presets force a 24-hour clock via hour12:false
 * regardless of locale.
 *
 * A zero date (a time that never happened) formats as the empty string.
 */

import { isZeroDate } from '@herold/design-system/dates';
import { localeTag } from './i18n/i18n.svelte';

/**
 * Format an ISO 8601 timestamp as a relative time string in the page's
 * language (e.g. "3 minutes ago", "in 2 hours", "yesterday").
 *
 * Returns an empty string for null/undefined input. Returns the raw value if
 * parsing fails.
 */
export function formatRelative(iso: string | null | undefined): string {
  if (!iso || isZeroDate(iso)) return '';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;

  const diffMs = d.getTime() - Date.now();
  const absMs = Math.abs(diffMs);

  const rtf = new Intl.RelativeTimeFormat(localeTag(), { numeric: 'auto' });

  if (absMs < 60_000) {
    return rtf.format(Math.round(diffMs / 1000), 'second');
  }
  if (absMs < 3_600_000) {
    return rtf.format(Math.round(diffMs / 60_000), 'minute');
  }
  if (absMs < 86_400_000) {
    return rtf.format(Math.round(diffMs / 3_600_000), 'hour');
  }
  return rtf.format(Math.round(diffMs / 86_400_000), 'day');
}

/**
 * Format options for a date+time display with hour and minute precision
 * (no seconds). Suitable for event timestamps and log entries.
 *
 * hour12:false forces a 24-hour clock regardless of locale. Without this,
 * en-US defaults to a 12-hour AM/PM format.
 */
export const DATE_TIME_SHORT: Intl.DateTimeFormatOptions = {
  year: 'numeric',
  month: 'short',
  day: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
  hour12: false,
};

/**
 * Format options for a date+time display with second precision. Suitable for
 * queue items and other high-resolution timestamps.
 *
 * hour12:false forces a 24-hour clock regardless of locale. Without this,
 * en-US defaults to a 12-hour AM/PM format.
 */
export const DATE_TIME_WITH_SECONDS: Intl.DateTimeFormatOptions = {
  year: 'numeric',
  month: 'short',
  day: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hour12: false,
};

/**
 * Format options for a date-only display (no time). Suitable for creation
 * dates on list views.
 */
export const DATE_ONLY: Intl.DateTimeFormatOptions = {
  year: 'numeric',
  month: 'short',
  day: 'numeric',
};

/**
 * Format an ISO 8601 timestamp as an absolute date/time string in the page's
 * language and the browser's time zone.
 *
 * @param iso    ISO 8601 string, or null/undefined.
 * @param opts   Intl.DateTimeFormatOptions. Defaults to DATE_TIME_WITH_SECONDS.
 *
 * Returns an empty string for null/undefined input. Returns the raw value if
 * parsing fails.
 */
export function formatAbsolute(
  iso: string | null | undefined,
  opts: Intl.DateTimeFormatOptions = DATE_TIME_WITH_SECONDS,
): string {
  if (!iso || isZeroDate(iso)) return '';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  return d.toLocaleString(localeTag(), opts);
}

/**
 * Format an ISO 8601 timestamp as a date-only string in the page's language
 * and the browser's time zone (e.g. "28 Jun 2026" in English).
 *
 * Returns an empty string for null/undefined input. Returns the raw value if
 * parsing fails.
 */
export function formatDateOnly(iso: string | null | undefined): string {
  if (!iso || isZeroDate(iso)) return '';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  return d.toLocaleDateString(localeTag(), DATE_ONLY);
}
