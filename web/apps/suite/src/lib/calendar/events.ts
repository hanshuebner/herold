/**
 * JMAP reads of the calendar view: the calendars and the event occurrences
 * of a span of days.
 */

import { jmap, strict } from '../jmap/client';
import { Capability, type Invocation } from '../jmap/types';
import { calendarAccountId } from '../invite/calendar';

export interface CalendarInfo {
  id: string;
  name: string;
  color: string | null;
  isVisible: boolean;
  /** Where an imported calendar comes from; null for the user's own. */
  source: { provider: string; account: string; remoteId: string } | null;
  myRights?: { mayUpdateAll?: boolean; mayRemoveAll?: boolean; mayAddItems?: boolean };
}

export interface AgendaEvent {
  /** CalendarEvent id; an occurrence of a series has its own. */
  id: string;
  calendarId: string;
  title: string;
  start: Date;
  end: Date;
  allDay: boolean;
  recurring: boolean;
  cancelled: boolean;
  location: string;
  description: string;
}

const EVENT_PROPERTIES = [
  'id',
  'calendarId',
  'title',
  'start',
  'duration',
  'showWithoutTime',
  'locations',
  'description',
  'status',
  'recurrenceId',
  'recurrenceRules',
  'utcStart',
  'utcEnd',
];

/** The server's bound on the ids of one /get. */
const PAGE = 500;

/** `date` at local midnight, as a JMAP LocalDateTime. */
export function localDateTime(date: Date): string {
  const two = (n: number): string => String(n).padStart(2, '0');
  return `${date.getFullYear()}-${two(date.getMonth() + 1)}-${two(date.getDate())}T00:00:00`;
}

export function addDays(date: Date, days: number): Date {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate() + days);
}

/** Whole days of an ISO 8601 duration of an all-day event; at least one. */
function durationDays(duration: unknown): number {
  const m = /^P(?:(\d+)W)?(?:(\d+)D)?/.exec(typeof duration === 'string' ? duration : '');
  return Math.max(1, Number(m?.[1] ?? 0) * 7 + Number(m?.[2] ?? 0));
}

export function eventFromJs(raw: Record<string, unknown>): AgendaEvent {
  const allDay = raw.showWithoutTime === true;
  let start: Date;
  let end: Date;
  if (allDay) {
    // An all-day event names calendar dates, the same in every time zone.
    const [y, mo, d] = String(raw.start).slice(0, 10).split('-').map(Number);
    start = new Date(y!, mo! - 1, d!);
    end = addDays(start, durationDays(raw.duration));
  } else {
    start = new Date(String(raw.utcStart));
    end = new Date(String(raw.utcEnd));
  }
  const locations = Object.values((raw.locations ?? {}) as Record<string, { name?: string }>);
  return {
    id: String(raw.id),
    calendarId: String(raw.calendarId),
    title: typeof raw.title === 'string' ? raw.title : '',
    start,
    end,
    allDay,
    recurring: Boolean(raw.recurrenceId) || Array.isArray(raw.recurrenceRules),
    cancelled: raw.status === 'cancelled',
    location: locations
      .map((l) => l.name ?? '')
      .filter(Boolean)
      .join(', '),
    description: typeof raw.description === 'string' ? raw.description : '',
  };
}

function args<T>(inv: Invocation | undefined): T {
  return (inv?.[1] ?? {}) as T;
}

/** The calendars and the occurrences overlapping [from, to). */
export async function loadAgenda(
  from: Date,
  to: Date,
): Promise<{ calendars: CalendarInfo[]; events: AgendaEvent[] }> {
  const accountId = calendarAccountId();
  if (!accountId) return { calendars: [], events: [] };
  const timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  let calendars: CalendarInfo[] = [];
  const events: AgendaEvent[] = [];
  for (let position = 0; ; position += PAGE) {
    const { responses } = await jmap.batch((b) => {
      b.call('Calendar/get', { accountId, ids: null }, [Capability.Calendars]);
      const q = b.call(
        'CalendarEvent/query',
        {
          accountId,
          filter: { after: localDateTime(from), before: localDateTime(to) },
          expandRecurrences: true,
          timeZone,
          position,
          limit: PAGE,
        },
        [Capability.Calendars],
      );
      b.call(
        'CalendarEvent/get',
        { accountId, '#ids': q.ref('/ids'), properties: EVENT_PROPERTIES, timeZone },
        [Capability.Calendars],
      );
    });
    strict(responses);
    calendars = args<{ list?: CalendarInfo[] }>(responses[0]).list ?? [];
    const ids = args<{ ids?: string[] }>(responses[1]).ids ?? [];
    const list = args<{ list?: Record<string, unknown>[] }>(responses[2]).list ?? [];
    events.push(...list.map(eventFromJs));
    if (ids.length < PAGE) break;
  }
  events.sort((a, b) => a.start.getTime() - b.start.getTime() || a.title.localeCompare(b.title));
  return { calendars, events };
}

export interface AgendaDay {
  day: Date;
  events: AgendaEvent[];
}

/** Groups events by day within [from, to); an event spanning days lists on each. */
export function groupByDay(events: AgendaEvent[], from: Date, to: Date): AgendaDay[] {
  const out: AgendaDay[] = [];
  for (let day = from; day < to; day = addDays(day, 1)) {
    const next = addDays(day, 1);
    const hits = events.filter(
      (e) => e.start < next && (e.end > day || e.start >= day),
    );
    if (hits.length) out.push({ day, events: hits });
  }
  return out;
}
