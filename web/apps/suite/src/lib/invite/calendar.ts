/**
 * herold JMAP Calendars operations for the invitation card.
 *
 * The server's imip worker already materialises an inbound REQUEST /
 * CANCEL in the recipient's default calendar, so the card first looks the
 * event up by UID (`CalendarEvent/query` filter `uid`) and reflects what
 * is there. "Add to calendar" creates the entry when it is missing;
 * Accept / Decline never create one (decision 5 of #574).
 *
 * This module is the herold calendar target. A second target (Google
 * Calendar) plugs in beside it through the `CalendarTarget` interface.
 */

import { jmap, strict } from '../jmap/client';
import { Capability, type Invocation } from '../jmap/types';
import { entryFromJs, inviteToJsCalendar, toJsPartstat, type CalendarEntry } from './jscalendar';
import type { ParsedInvite, Partstat } from './ics';

/** A place an invitation can be added to. The card renders one button per target. */
export interface CalendarTarget {
  id: string;
  /** i18n key of the target's "add" label. */
  labelKey: string;
  /** True when the target is usable for this user right now. */
  available(): boolean;
}

export const heroldCalendarTarget: CalendarTarget = {
  id: 'herold',
  labelKey: 'invite.action.add',
  available: hasCalendars,
};

export function hasCalendars(): boolean {
  return jmap.hasCapability(Capability.Calendars) && calendarAccountId() !== null;
}

export function calendarAccountId(): string | null {
  return jmap.session?.primaryAccounts?.[Capability.Calendars] ?? null;
}

function resultArgs<T>(inv: Invocation | undefined): T {
  return (inv?.[1] ?? {}) as T;
}

export class CalendarError extends Error {}

/** Looks the event up by iCalendar UID; null when it is not on the calendar. */
export async function findEntry(uid: string): Promise<CalendarEntry | null> {
  const accountId = calendarAccountId();
  if (!accountId) return null;
  const { responses } = await jmap.batch((b) => {
    const q = b.call(
      'CalendarEvent/query',
      { accountId, filter: { uid } },
      [Capability.Core, Capability.Calendars],
    );
    b.call(
      'CalendarEvent/get',
      { accountId, '#ids': q.ref('/ids') },
      [Capability.Calendars],
    );
    b.call('Calendar/get', { accountId, ids: null }, [Capability.Calendars]);
  });
  strict(responses);
  const list = resultArgs<{ list?: Record<string, unknown>[] }>(responses[1]).list ?? [];
  const imported = new Set(
    (resultArgs<{ list?: CalendarRow[] }>(responses[2]).list ?? [])
      .filter((c) => c.source)
      .map((c) => c.id),
  );
  // An entry of the user's own calendar takes the card's writes, so it wins.
  const own = list.find((e) => !imported.has(String(e.calendarId)));
  if (own) return entryFromJs(own);
  return list[0] ? { ...entryFromJs(list[0]), readOnly: true } : null;
}

interface CalendarRow {
  id: string;
  isDefault?: boolean;
  /** Set on imported calendars. */
  source?: unknown;
  myRights?: { mayAddItems?: boolean };
}

async function defaultCalendarId(accountId: string): Promise<string> {
  const { responses } = await jmap.batch((b) => {
    b.call('Calendar/get', { accountId, ids: null }, [Capability.Calendars]);
  });
  strict(responses);
  const list = (resultArgs<{ list?: CalendarRow[] }>(responses[0]).list ?? []).filter(
    (c) => !c.source && c.myRights?.mayAddItems !== false,
  );
  const pick = list.find((c) => c.isDefault) ?? list[0];
  if (pick) return pick.id;
  const created = await jmap.batch((b) => {
    b.call(
      'Calendar/set',
      { accountId, create: { c1: { name: 'Calendar', isDefault: true } } },
      [Capability.Calendars],
    );
  });
  strict(created.responses);
  const res = resultArgs<{ created?: Record<string, { id: string }>; notCreated?: Record<string, { description?: string }> }>(
    created.responses[0],
  );
  const id = res.created?.c1?.id;
  if (!id) throw new CalendarError(res.notCreated?.c1?.description ?? 'could not create a calendar');
  return id;
}

/**
 * Creates the calendar entry for `invite`. When an entry with this UID
 * already exists (the imip worker won the race) the existing one is
 * returned.
 */
export async function addToCalendar(invite: ParsedInvite): Promise<CalendarEntry> {
  const accountId = calendarAccountId();
  if (!accountId) throw new CalendarError('no calendar account');
  const calendarId = await defaultCalendarId(accountId);
  const { responses } = await jmap.batch((b) => {
    b.call(
      'CalendarEvent/set',
      { accountId, create: { e1: inviteToJsCalendar(invite, calendarId) } },
      [Capability.Calendars],
    );
  });
  strict(responses);
  const res = resultArgs<{
    created?: Record<string, Record<string, unknown>>;
    notCreated?: Record<string, { description?: string }>;
  }>(responses[0]);
  const made = res.created?.e1;
  if (made) return entryFromJs(made);
  const existing = await findEntry(invite.uid);
  if (existing) return existing;
  throw new CalendarError(res.notCreated?.e1?.description ?? 'the event was not created');
}

export async function removeFromCalendar(entry: CalendarEntry): Promise<void> {
  const accountId = calendarAccountId();
  if (!accountId) throw new CalendarError('no calendar account');
  const { responses } = await jmap.batch((b) => {
    b.call('CalendarEvent/set', { accountId, destroy: [entry.id] }, [Capability.Calendars]);
  });
  strict(responses);
  const res = resultArgs<{ notDestroyed?: Record<string, { description?: string; type?: string }> }>(responses[0]);
  const bad = res.notDestroyed?.[entry.id];
  if (bad && bad.type !== 'notFound') throw new CalendarError(bad.description ?? bad.type ?? 'not removed');
}

/** Records `partstat` on the user's own participant row of a stored entry (REQ-CAL-23). */
export async function recordOwnPartstat(
  entry: CalendarEntry,
  selfEmails: ReadonlySet<string>,
  partstat: Partstat,
): Promise<void> {
  const accountId = calendarAccountId();
  if (!accountId || entry.readOnly) return;
  const mine = entry.participants.find((p) => selfEmails.has(p.email));
  if (!mine) return;
  const participants = { ...entry.rawParticipants };
  participants[mine.key] = { ...participants[mine.key], participationStatus: toJsPartstat(partstat) };
  const { responses } = await jmap.batch((b) => {
    b.call(
      'CalendarEvent/set',
      { accountId, update: { [entry.id]: { participants } } },
      [Capability.Calendars],
    );
  });
  strict(responses);
}
