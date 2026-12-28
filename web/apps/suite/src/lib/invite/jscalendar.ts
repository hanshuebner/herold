/**
 * Maps a parsed invitation onto the JSCalendar (RFC 8984) Event body
 * herold's `CalendarEvent/set` stores, and reads the stored shape back.
 *
 * The shapes match internal/protojmap/calendars/jscalendar: lower-case
 * participation statuses, `sendTo.imip` addresses, lower-case two-letter
 * weekday codes, numeric `byMonth`, and `until` as a LocalDateTime or an
 * RFC 3339 instant.
 */

import type { InviteAttendee, InviteRRule, ParsedInvite, Partstat } from './ics';
import { localZone } from './format';

export type JsPartstat = 'needs-action' | 'accepted' | 'declined' | 'tentative' | 'delegated';

export function toJsPartstat(p: Partstat): JsPartstat {
  return p.toLowerCase() as JsPartstat;
}

export function fromJsPartstat(p: string | undefined): Partstat {
  switch ((p ?? '').toLowerCase()) {
    case 'accepted':
      return 'ACCEPTED';
    case 'declined':
      return 'DECLINED';
    case 'tentative':
      return 'TENTATIVE';
    case 'delegated':
      return 'DELEGATED';
    default:
      return 'NEEDS-ACTION';
  }
}

function isoDuration(seconds: number, allDay: boolean): string {
  if (allDay) {
    const days = Math.max(1, Math.round(seconds / 86400));
    return `P${days}D`;
  }
  let s = Math.max(0, Math.round(seconds));
  const days = Math.floor(s / 86400);
  s -= days * 86400;
  const h = Math.floor(s / 3600);
  s -= h * 3600;
  const m = Math.floor(s / 60);
  s -= m * 60;
  let out = 'P';
  if (days) out += `${days}D`;
  if (h || m || s || !days) {
    out += 'T';
    if (h) out += `${h}H`;
    if (m) out += `${m}M`;
    if (s || (!h && !m)) out += `${s}S`;
  }
  return out;
}

function ruleToJs(rule: InviteRRule): Record<string, unknown> {
  const out: Record<string, unknown> = {
    '@type': 'RecurrenceRule',
    frequency: rule.freq.toLowerCase(),
  };
  if (rule.interval > 1) out.interval = rule.interval;
  if (rule.count) out.count = rule.count;
  // A date or floating UNTIL goes as that LocalDateTime, a UTC one as an
  // instant, which the server places on the clock of the event's zone.
  if (rule.untilLocal) out.until = rule.untilLocal;
  else if (rule.until) out.until = rule.until.toISOString().replace(/\.\d{3}Z$/, 'Z');
  if (rule.byDay.length) {
    out.byDay = rule.byDay.map((d) => ({
      '@type': 'NDay',
      day: d.day.toLowerCase(),
      ...(d.nth ? { nthOfPeriod: d.nth } : {}),
    }));
  }
  if (rule.byMonthDay.length) out.byMonthDay = rule.byMonthDay;
  if (rule.byMonth.length) out.byMonth = rule.byMonth;
  if (rule.bySetPos.length) out.bySetPosition = rule.bySetPos;
  return out;
}

function participantToJs(a: InviteAttendee, owner: boolean): Record<string, unknown> {
  const roles: Record<string, true> = owner ? { owner: true } : { attendee: true };
  if (!owner && a.role === 'OPT-PARTICIPANT') roles.optional = true;
  if (!owner && a.role === 'CHAIR') roles.chair = true;
  return {
    '@type': 'Participant',
    ...(a.name ? { name: a.name } : {}),
    kind: 'individual',
    sendTo: { imip: `mailto:${a.email}` },
    roles,
    participationStatus: toJsPartstat(a.partstat),
    ...(a.rsvp ? { expectReply: true } : {}),
  };
}

/** The CalendarEvent/set `create` body for `invite` in calendar `calendarId`. */
export function inviteToJsCalendar(invite: ParsedInvite, calendarId: string): Record<string, unknown> {
  const participants: Record<string, unknown> = {};
  if (invite.organizer) {
    participants.organizer = participantToJs(
      {
        email: invite.organizer.email,
        name: invite.organizer.name,
        partstat: 'ACCEPTED',
        role: null,
        rsvp: false,
      },
      true,
    );
  }
  invite.attendees.forEach((a, i) => {
    participants[`a${i + 1}`] = participantToJs(a, false);
  });
  const status =
    invite.method === 'CANCEL' || invite.status === 'CANCELLED'
      ? 'cancelled'
      : invite.status === 'TENTATIVE'
        ? 'tentative'
        : 'confirmed';
  const body: Record<string, unknown> = {
    '@type': 'Event',
    calendarId,
    uid: invite.uid,
    title: invite.summary || undefined,
    status,
    sequence: invite.sequence,
    start: invite.startLocal,
    duration: isoDuration(invite.durationSeconds, invite.allDay),
  };
  if (invite.allDay) {
    body.showWithoutTime = true;
  } else {
    body.timeZone = invite.tzid ?? localZone();
  }
  if (invite.description) body.description = invite.description;
  if (invite.location) body.locations = { loc1: { '@type': 'Location', name: invite.location } };
  if (Object.keys(participants).length > 0) body.participants = participants;
  if (invite.rrule) body.recurrenceRules = [ruleToJs(invite.rrule)];
  if (invite.dtstamp) body.updated = invite.dtstamp.toISOString().replace(/\.\d{3}Z$/, 'Z');
  for (const k of Object.keys(body)) if (body[k] === undefined) delete body[k];
  return body;
}

export interface StoredParticipant {
  key: string;
  email: string;
  name: string | null;
  partstat: Partstat;
}

export interface CalendarEntry {
  /** CalendarEvent id. */
  id: string;
  calendarId: string;
  /** True for an entry of an imported calendar, which the server keeps as is. */
  readOnly?: boolean;
  /** JSCalendar status: confirmed | tentative | cancelled. */
  status: string;
  sequence: number;
  participants: StoredParticipant[];
  /** The `participants` object as stored, for write-back. */
  rawParticipants: Record<string, Record<string, unknown>>;
}

/** Reads a CalendarEvent/get list entry. */
export function entryFromJs(raw: Record<string, unknown>): CalendarEntry {
  const rawParticipants = (raw.participants ?? {}) as Record<string, Record<string, unknown>>;
  const participants: StoredParticipant[] = Object.entries(rawParticipants).map(([key, p]) => {
    const sendTo = (p.sendTo ?? {}) as Record<string, string>;
    const email = String(p.email ?? sendTo.imip ?? '')
      .replace(/^mailto:/i, '')
      .toLowerCase();
    return {
      key,
      email,
      name: typeof p.name === 'string' && p.name ? p.name : null,
      partstat: fromJsPartstat(p.participationStatus as string | undefined),
    };
  });
  return {
    id: String(raw.id),
    calendarId: String(raw.calendarId),
    status: typeof raw.status === 'string' ? raw.status : 'confirmed',
    sequence: typeof raw.sequence === 'number' ? raw.sequence : 0,
    participants,
    rawParticipants,
  };
}
