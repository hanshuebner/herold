/**
 * Minimal iCalendar (RFC 5545) reader for the iMIP invitation card
 * (REQ-CAL-01..03).
 *
 * Reads the VCALENDAR METHOD plus the first VEVENT's UID, SEQUENCE,
 * DTSTAMP, DTSTART, DTEND / DURATION, SUMMARY, LOCATION, DESCRIPTION,
 * X-ALT-DESC, ORGANIZER, ATTENDEE, RRULE and STATUS. Anything else is
 * ignored. Throws IcsParseError for input that is not a usable
 * invitation (no VCALENDAR / VEVENT, or a VEVENT without UID or
 * DTSTART).
 */

export class IcsParseError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'IcsParseError';
  }
}

export type Partstat = 'NEEDS-ACTION' | 'ACCEPTED' | 'TENTATIVE' | 'DECLINED' | 'DELEGATED';

export interface InviteAttendee {
  /** Lower-cased address without the `mailto:` prefix. */
  email: string;
  name: string | null;
  partstat: Partstat;
  role: string | null;
  rsvp: boolean;
}

export interface InviteRRule {
  raw: string;
  freq: string;
  interval: number;
  count: number | null;
  /** UNTIL as an instant, or null. */
  until: Date | null;
  /**
   * The LocalDateTime of an UNTIL that names no instant (a date or a
   * floating time): it is read on the clock of the series.
   */
  untilLocal?: string;
  byDay: { day: string; nth: number }[];
  byMonthDay: number[];
  byMonth: number[];
  bySetPos: number[];
  /** Parts the summariser does not understand (BYHOUR, BYWEEKNO, ...). */
  unsupported: string[];
}

export interface ParsedInvite {
  /** Upper-cased VCALENDAR METHOD; empty when absent. */
  method: string;
  uid: string;
  sequence: number;
  dtstamp: Date | null;
  /** Raw RECURRENCE-ID value, or null for a whole-series / non-recurring event. */
  recurrenceId: string | null;
  summary: string;
  description: string;
  /** X-ALT-DESC;FMTTYPE=text/html value, or null. */
  descriptionHtml: string | null;
  location: string;
  /** Upper-cased VEVENT STATUS; empty when absent. */
  status: string;
  allDay: boolean;
  /** Start instant. For all-day events, local midnight of the first day. */
  start: Date;
  /** Exclusive end instant. For all-day events, local midnight after the last day. */
  end: Date;
  /** IANA zone the DTSTART was expressed in; 'UTC' for Z times; null when floating / date-only. */
  tzid: string | null;
  /** Wall-clock DTSTART in `tzid`, `YYYY-MM-DDTHH:mm:ss`. */
  startLocal: string;
  /** Length in whole seconds. */
  durationSeconds: number;
  organizer: { email: string; name: string | null } | null;
  attendees: InviteAttendee[];
  rrule: InviteRRule | null;
}

interface ContentLine {
  name: string;
  params: Record<string, string>;
  value: string;
}

/** Windows time-zone names mailers emit in TZID, mapped to IANA. */
const WINDOWS_TZ: Record<string, string> = {
  'UTC': 'UTC',
  'GMT Standard Time': 'Europe/London',
  'W. Europe Standard Time': 'Europe/Berlin',
  'Central Europe Standard Time': 'Europe/Budapest',
  'Central European Standard Time': 'Europe/Warsaw',
  'Romance Standard Time': 'Europe/Paris',
  'E. Europe Standard Time': 'Europe/Chisinau',
  'FLE Standard Time': 'Europe/Kiev',
  'GTB Standard Time': 'Europe/Bucharest',
  'Russian Standard Time': 'Europe/Moscow',
  'Eastern Standard Time': 'America/New_York',
  'Central Standard Time': 'America/Chicago',
  'Mountain Standard Time': 'America/Denver',
  'Pacific Standard Time': 'America/Los_Angeles',
  'US Mountain Standard Time': 'America/Phoenix',
  'Alaskan Standard Time': 'America/Anchorage',
  'Hawaiian Standard Time': 'Pacific/Honolulu',
  'Atlantic Standard Time': 'America/Halifax',
  'Canada Central Standard Time': 'America/Regina',
  'Tokyo Standard Time': 'Asia/Tokyo',
  'Korea Standard Time': 'Asia/Seoul',
  'China Standard Time': 'Asia/Shanghai',
  'Singapore Standard Time': 'Asia/Singapore',
  'India Standard Time': 'Asia/Kolkata',
  'Arabian Standard Time': 'Asia/Dubai',
  'Israel Standard Time': 'Asia/Jerusalem',
  'Turkey Standard Time': 'Europe/Istanbul',
  'South Africa Standard Time': 'Africa/Johannesburg',
  'AUS Eastern Standard Time': 'Australia/Sydney',
  'New Zealand Standard Time': 'Pacific/Auckland',
  'E. South America Standard Time': 'America/Sao_Paulo',
};

/** Resolves a TZID to an IANA zone the runtime knows, or null. */
export function resolveTzid(tzid: string): string | null {
  const cleaned = tzid.trim().replace(/^\//, '');
  if (!cleaned) return null;
  const candidates = [cleaned, WINDOWS_TZ[cleaned]].filter((c): c is string => !!c);
  for (const c of candidates) {
    try {
      new Intl.DateTimeFormat('en-US', { timeZone: c });
      return c;
    } catch {
      // not an IANA zone this runtime knows
    }
  }
  return null;
}

/** Offset in ms of `tz` from UTC at `instantMs` (wall clock minus UTC). */
function zoneOffsetMs(instantMs: number, tz: string): number {
  const fmt = new Intl.DateTimeFormat('en-US', {
    timeZone: tz,
    hourCycle: 'h23',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
  const parts: Record<string, number> = {};
  for (const p of fmt.formatToParts(new Date(instantMs))) {
    if (p.type !== 'literal') parts[p.type] = Number(p.value);
  }
  const asUtc = Date.UTC(
    parts['year'] ?? 0,
    (parts['month'] ?? 1) - 1,
    parts['day'] ?? 1,
    parts['hour'] ?? 0,
    parts['minute'] ?? 0,
    parts['second'] ?? 0,
  );
  return asUtc - Math.floor(instantMs / 1000) * 1000;
}

/** Converts a wall-clock time in IANA zone `tz` to an instant. */
export function wallClockToInstant(
  y: number,
  mo: number,
  d: number,
  h: number,
  mi: number,
  s: number,
  tz: string,
): Date {
  const guess = Date.UTC(y, mo - 1, d, h, mi, s);
  const first = guess - zoneOffsetMs(guess, tz);
  const second = guess - zoneOffsetMs(first, tz);
  return new Date(second);
}

function unfold(text: string): string[] {
  const raw = text.split(/\r\n|\n|\r/);
  const out: string[] = [];
  for (const line of raw) {
    if ((line.startsWith(' ') || line.startsWith('\t')) && out.length > 0) {
      out[out.length - 1] += line.slice(1);
    } else {
      out.push(line);
    }
  }
  return out.filter((l) => l.length > 0);
}

/** Index of the first `c` outside double quotes, or -1. */
function indexUnquoted(s: string, c: string, from = 0): number {
  let quoted = false;
  for (let i = from; i < s.length; i++) {
    const ch = s[i];
    if (ch === '"') quoted = !quoted;
    else if (ch === c && !quoted) return i;
  }
  return -1;
}

function parseContentLine(line: string): ContentLine | null {
  const colon = indexUnquoted(line, ':');
  if (colon < 0) return null;
  const head = line.slice(0, colon);
  const value = line.slice(colon + 1);
  const params: Record<string, string> = {};
  const segments: string[] = [];
  let start = 0;
  for (;;) {
    const semi = indexUnquoted(head, ';', start);
    if (semi < 0) {
      segments.push(head.slice(start));
      break;
    }
    segments.push(head.slice(start, semi));
    start = semi + 1;
  }
  let name = (segments[0] ?? '').trim().toUpperCase();
  const dot = name.lastIndexOf('.');
  if (dot >= 0) name = name.slice(dot + 1);
  if (!name) return null;
  for (const seg of segments.slice(1)) {
    const eq = seg.indexOf('=');
    if (eq < 0) continue;
    const k = seg.slice(0, eq).trim().toUpperCase();
    let v = seg.slice(eq + 1).trim();
    if (v.startsWith('"') && v.endsWith('"') && v.length >= 2) v = v.slice(1, -1);
    params[k] = v;
  }
  return { name, params, value };
}

function unescapeText(s: string): string {
  return s.replace(/\\([\\;,nN])/g, (_m, c: string) => (c === 'n' || c === 'N' ? '\n' : c));
}

interface DateParts {
  y: number;
  mo: number;
  d: number;
  h: number;
  mi: number;
  s: number;
  dateOnly: boolean;
  utc: boolean;
}

function parseDateParts(value: string): DateParts | null {
  const m = /^(\d{4})(\d{2})(\d{2})(?:T(\d{2})(\d{2})(\d{2})?(Z)?)?$/i.exec(value.trim());
  if (!m) return null;
  return {
    y: Number(m[1]),
    mo: Number(m[2]),
    d: Number(m[3]),
    h: m[4] ? Number(m[4]) : 0,
    mi: m[5] ? Number(m[5]) : 0,
    s: m[6] ? Number(m[6]) : 0,
    dateOnly: m[4] === undefined,
    utc: !!m[7],
  };
}

interface ResolvedTime {
  instant: Date;
  allDay: boolean;
  tzid: string | null;
  local: string;
}

function pad(n: number, w = 2): string {
  return String(n).padStart(w, '0');
}

function resolveTime(line: ContentLine): ResolvedTime | null {
  const p = parseDateParts(line.value);
  if (!p) return null;
  const dateOnly = p.dateOnly || line.params['VALUE'] === 'DATE';
  const local = dateOnly
    ? `${pad(p.y, 4)}-${pad(p.mo)}-${pad(p.d)}T00:00:00`
    : `${pad(p.y, 4)}-${pad(p.mo)}-${pad(p.d)}T${pad(p.h)}:${pad(p.mi)}:${pad(p.s)}`;
  if (dateOnly) {
    return { instant: new Date(p.y, p.mo - 1, p.d), allDay: true, tzid: null, local };
  }
  if (p.utc) {
    return {
      instant: new Date(Date.UTC(p.y, p.mo - 1, p.d, p.h, p.mi, p.s)),
      allDay: false,
      tzid: 'UTC',
      local,
    };
  }
  const tzParam = line.params['TZID'];
  const tz = tzParam ? resolveTzid(tzParam) : null;
  if (tz) {
    return {
      instant: wallClockToInstant(p.y, p.mo, p.d, p.h, p.mi, p.s, tz),
      allDay: false,
      tzid: tz,
      local,
    };
  }
  // Floating (or unknown TZID): the wall clock is read in the viewer's zone.
  return {
    instant: new Date(p.y, p.mo - 1, p.d, p.h, p.mi, p.s),
    allDay: false,
    tzid: null,
    local,
  };
}

function parseDuration(value: string): number | null {
  const m = /^([+-])?P(?:(\d+)W)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$/i.exec(value.trim());
  if (!m) return null;
  const sign = m[1] === '-' ? -1 : 1;
  const sec =
    Number(m[2] ?? 0) * 604800 +
    Number(m[3] ?? 0) * 86400 +
    Number(m[4] ?? 0) * 3600 +
    Number(m[5] ?? 0) * 60 +
    Number(m[6] ?? 0);
  return sign * sec;
}

const DAYS = ['MO', 'TU', 'WE', 'TH', 'FR', 'SA', 'SU'];

function intList(v: string): number[] {
  return v
    .split(',')
    .map((x) => Number(x.trim()))
    .filter((n) => Number.isFinite(n));
}

export function parseRRule(raw: string): InviteRRule {
  const rule: InviteRRule = {
    raw,
    freq: '',
    interval: 1,
    count: null,
    until: null,
    byDay: [],
    byMonthDay: [],
    byMonth: [],
    bySetPos: [],
    unsupported: [],
  };
  for (const part of raw.split(';')) {
    const eq = part.indexOf('=');
    if (eq < 0) continue;
    const key = part.slice(0, eq).trim().toUpperCase();
    const val = part.slice(eq + 1).trim();
    switch (key) {
      case 'FREQ':
        rule.freq = val.toUpperCase();
        break;
      case 'INTERVAL':
        rule.interval = Math.max(1, Number(val) || 1);
        break;
      case 'COUNT':
        rule.count = Number(val) || null;
        break;
      case 'UNTIL': {
        const p = parseDateParts(val);
        if (p) {
          rule.until = p.utc
            ? new Date(Date.UTC(p.y, p.mo - 1, p.d, p.h, p.mi, p.s))
            : new Date(p.y, p.mo - 1, p.d, p.h, p.mi, p.s);
          if (!p.utc) {
            const time = p.dateOnly ? '00:00:00' : `${pad(p.h)}:${pad(p.mi)}:${pad(p.s)}`;
            rule.untilLocal = `${pad(p.y, 4)}-${pad(p.mo)}-${pad(p.d)}T${time}`;
          }
        }
        break;
      }
      case 'BYDAY':
        for (const tok of val.split(',')) {
          const m = /^([+-]?\d+)?([A-Z]{2})$/i.exec(tok.trim());
          const day = m?.[2]?.toUpperCase();
          if (m && day && DAYS.includes(day)) {
            rule.byDay.push({ day, nth: m[1] ? Number(m[1]) : 0 });
          }
        }
        break;
      case 'BYMONTHDAY':
        rule.byMonthDay = intList(val);
        break;
      case 'BYMONTH':
        rule.byMonth = intList(val);
        break;
      case 'BYSETPOS':
        rule.bySetPos = intList(val);
        break;
      case 'WKST':
        break;
      default:
        rule.unsupported.push(key);
    }
  }
  return rule;
}

function mailtoAddress(value: string): string {
  return value.trim().replace(/^mailto:/i, '').toLowerCase();
}

function normalizePartstat(v: string | undefined): Partstat {
  switch ((v ?? '').toUpperCase()) {
    case 'ACCEPTED':
      return 'ACCEPTED';
    case 'TENTATIVE':
      return 'TENTATIVE';
    case 'DECLINED':
      return 'DECLINED';
    case 'DELEGATED':
      return 'DELEGATED';
    default:
      return 'NEEDS-ACTION';
  }
}

/** Parses the iMIP message body (iCalendar text) into the first VEVENT. */
export function parseIcs(text: string): ParsedInvite {
  const lines = unfold(text);
  let method = '';
  const stack: string[] = [];
  let sawCalendar = false;
  let event: ContentLine[] | null = null;
  let firstEvent: ContentLine[] | null = null;
  for (const raw of lines) {
    const line = parseContentLine(raw);
    if (!line) continue;
    if (line.name === 'BEGIN') {
      const comp = line.value.trim().toUpperCase();
      if (comp === 'VCALENDAR') sawCalendar = true;
      stack.push(comp);
      if (comp === 'VEVENT' && stack.length === 2 && firstEvent === null) event = [];
      continue;
    }
    if (line.name === 'END') {
      const comp = line.value.trim().toUpperCase();
      if (comp === 'VEVENT' && stack.length === 2 && event) {
        firstEvent = event;
        event = null;
      }
      const idx = stack.lastIndexOf(comp);
      if (idx >= 0) stack.length = idx;
      continue;
    }
    if (stack.length === 1 && stack[0] === 'VCALENDAR' && line.name === 'METHOD') {
      method = line.value.trim().toUpperCase();
    } else if (event && stack.length === 2 && stack[1] === 'VEVENT') {
      event.push(line);
    }
  }
  if (!sawCalendar) throw new IcsParseError('no VCALENDAR');
  if (!firstEvent) throw new IcsParseError('no VEVENT');
  const props = firstEvent;
  const first = (name: string): ContentLine | undefined => props.find((p) => p.name === name);

  const uid = first('UID')?.value.trim() ?? '';
  if (!uid) throw new IcsParseError('VEVENT has no UID');
  const dtstartLine = first('DTSTART');
  if (!dtstartLine) throw new IcsParseError('VEVENT has no DTSTART');
  const startR = resolveTime(dtstartLine);
  if (!startR) throw new IcsParseError('unreadable DTSTART');

  let end: Date | null = null;
  const dtendLine = first('DTEND');
  if (dtendLine) {
    const e = resolveTime(dtendLine);
    if (e) end = e.instant;
  }
  if (!end) {
    const dur = first('DURATION');
    const sec = dur ? parseDuration(dur.value) : null;
    if (sec !== null) {
      end = new Date(startR.instant.getTime() + sec * 1000);
    }
  }
  if (!end) {
    end = startR.allDay
      ? new Date(startR.instant.getFullYear(), startR.instant.getMonth(), startR.instant.getDate() + 1)
      : new Date(startR.instant.getTime());
  }
  if (end.getTime() < startR.instant.getTime()) end = new Date(startR.instant.getTime());

  const organizerLine = first('ORGANIZER');
  const organizer = organizerLine
    ? { email: mailtoAddress(organizerLine.value), name: organizerLine.params['CN'] || null }
    : null;

  const attendees: InviteAttendee[] = props
    .filter((p) => p.name === 'ATTENDEE')
    .map((p) => ({
      email: mailtoAddress(p.value),
      name: p.params['CN'] || null,
      partstat: normalizePartstat(p.params['PARTSTAT']),
      role: p.params['ROLE'] ? p.params['ROLE'].toUpperCase() : null,
      rsvp: (p.params['RSVP'] ?? '').toUpperCase() === 'TRUE',
    }))
    .filter((a) => a.email.length > 0);

  const altDesc = props.find(
    (p) => p.name === 'X-ALT-DESC' && (p.params['FMTTYPE'] ?? '').toLowerCase() === 'text/html',
  );
  const rruleLine = first('RRULE');
  const dtstampLine = first('DTSTAMP');
  const stampR = dtstampLine ? resolveTime(dtstampLine) : null;

  return {
    method,
    uid,
    sequence: Number(first('SEQUENCE')?.value ?? 0) || 0,
    dtstamp: stampR ? stampR.instant : null,
    recurrenceId: first('RECURRENCE-ID')?.value.trim() ?? null,
    summary: unescapeText(first('SUMMARY')?.value ?? ''),
    description: unescapeText(first('DESCRIPTION')?.value ?? ''),
    descriptionHtml: altDesc ? unescapeText(altDesc.value) : null,
    location: unescapeText(first('LOCATION')?.value ?? ''),
    status: (first('STATUS')?.value ?? '').trim().toUpperCase(),
    allDay: startR.allDay,
    start: startR.instant,
    end,
    tzid: startR.tzid,
    startLocal: startR.local,
    durationSeconds: Math.round((end.getTime() - startR.instant.getTime()) / 1000),
    organizer,
    attendees,
    rrule: rruleLine ? parseRRule(rruleLine.value.trim()) : null,
  };
}
