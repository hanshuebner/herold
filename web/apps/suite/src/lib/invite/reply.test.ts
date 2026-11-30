import { describe, it, expect, beforeEach } from 'vitest';
import { i18n } from '../i18n/i18n.svelte';
import { parseIcs } from './ics';
import { buildReplyIcs, buildReplyMessage, encodeHeaderText } from './reply';
import { entryFromJs, inviteToJsCalendar } from './jscalendar';

const REQUEST = [
  'BEGIN:VCALENDAR',
  'METHOD:REQUEST',
  'BEGIN:VEVENT',
  'UID:abc-123@example.local',
  'SEQUENCE:2',
  'DTSTAMP:20261130T090000Z',
  'DTSTART;TZID=Europe/Berlin:20261215T140000',
  'DTEND;TZID=Europe/Berlin:20261215T153000',
  'SUMMARY:Roadmap review',
  'LOCATION:Room 4',
  'ORGANIZER;CN=Bob Builder:mailto:bob@example.local',
  'ATTENDEE;CN=Alice;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:alice@example.local',
  'RRULE:FREQ=WEEKLY;COUNT=4;BYDAY=TU',
  'END:VEVENT',
  'END:VCALENDAR',
].join('\r\n');

const NOW = new Date('2026-11-30T12:00:00Z');

describe('buildReplyIcs', () => {
  it('keeps UID and SEQUENCE and sets the attendee PARTSTAT (REQ-CAL-20)', () => {
    const ics = buildReplyIcs({
      invite: parseIcs(REQUEST),
      partstat: 'ACCEPTED',
      attendeeEmail: 'alice@example.local',
      attendeeName: 'Alice',
      now: NOW,
    });
    expect(ics).toContain('METHOD:REPLY');
    expect(ics).toContain('UID:abc-123@example.local');
    expect(ics).toContain('SEQUENCE:2');
    expect(ics).toContain('DTSTAMP:20261130T120000Z');
    expect(ics).toContain('DTSTART;TZID=Europe/Berlin:20261215T140000');
    expect(ics).toContain('ORGANIZER;CN="Bob Builder":mailto:bob@example.local');
    expect(ics).toContain('ATTENDEE;CN="Alice";PARTSTAT=ACCEPTED:mailto:alice@example.local');
    expect(ics.endsWith('\r\n')).toBe(true);
    // The reply must parse back as an invitation reply.
    const back = parseIcs(ics);
    expect(back.method).toBe('REPLY');
    expect(back.attendees[0]?.partstat).toBe('ACCEPTED');
  });

  it('carries RECURRENCE-ID for a single occurrence (REQ-CAL-50)', () => {
    const inv = parseIcs(REQUEST.replace('DTSTART;', 'RECURRENCE-ID:20261215T130000Z\r\nDTSTART;'));
    const ics = buildReplyIcs({
      invite: inv,
      partstat: 'DECLINED',
      attendeeEmail: 'alice@example.local',
      attendeeName: null,
      now: NOW,
    });
    expect(ics).toContain('RECURRENCE-ID:20261215T130000Z');
    expect(ics).toContain('PARTSTAT=DECLINED');
  });
});

describe('buildReplyMessage', () => {
  beforeEach(() => {
    i18n.locale = 'en';
  });

  it('is a multipart/alternative with a text/calendar; method=REPLY part (REQ-CAL-21)', () => {
    const msg = buildReplyMessage({
      invite: parseIcs(REQUEST),
      partstat: 'TENTATIVE',
      attendeeEmail: 'alice@example.local',
      attendeeName: 'Alice',
      now: NOW,
      fromEmail: 'alice@example.local',
      fromName: 'Alice',
      toEmail: 'bob@example.local',
      toName: 'Bob Builder',
      inReplyTo: ['orig@example.local'],
      references: null,
    });
    const sep = msg.indexOf('\r\n\r\n');
    const head = msg.slice(0, sep);
    const body = msg.slice(sep + 4);
    expect(head).toContain('To: "Bob Builder" <bob@example.local>');
    expect(head).toContain('Subject: Tentative: Roadmap review');
    expect(head).toContain('In-Reply-To: <orig@example.local>');
    expect(head).toMatch(/Content-Type: multipart\/alternative; boundary="[^"]+"/);
    expect(body).toContain('Content-Type: text/plain; charset=utf-8');
    expect(body).toContain('Content-Type: text/calendar; charset=utf-8; method=REPLY');
    // Decode the calendar part.
    const calPart = body.split('Content-Type: text/calendar')[1] ?? '';
    const b64 = (calPart.split('\r\n\r\n')[1] ?? '').split('\r\n--')[0] ?? '';
    const decoded = new TextDecoder().decode(
      Uint8Array.from(atob(b64.replace(/\r\n/g, '')), (c) => c.charCodeAt(0)),
    );
    expect(decoded).toContain('PARTSTAT=TENTATIVE');
  });

  it('RFC 2047-encodes non-ASCII subjects', () => {
    expect(encodeHeaderText('Zugesagt: Besprechung')).toBe('Zugesagt: Besprechung');
    const enc = encodeHeaderText('Zugesagt: Überblick');
    expect(enc).toMatch(/^=\?UTF-8\?B\?[A-Za-z0-9+/=]+\?=$/);
  });
});

describe('inviteToJsCalendar', () => {
  it('maps the invitation onto the JSCalendar shape the server stores', () => {
    const js = inviteToJsCalendar(parseIcs(REQUEST), '7');
    expect(js).toMatchObject({
      '@type': 'Event',
      calendarId: '7',
      uid: 'abc-123@example.local',
      title: 'Roadmap review',
      status: 'confirmed',
      sequence: 2,
      start: '2026-12-15T14:00:00',
      timeZone: 'Europe/Berlin',
      duration: 'PT1H30M',
    });
    expect(js.locations).toEqual({ loc1: { '@type': 'Location', name: 'Room 4' } });
    const parts = js.participants as Record<string, Record<string, unknown>>;
    expect(parts.organizer).toMatchObject({ roles: { owner: true }, sendTo: { imip: 'mailto:bob@example.local' } });
    expect(parts.a1).toMatchObject({
      participationStatus: 'needs-action',
      sendTo: { imip: 'mailto:alice@example.local' },
      expectReply: true,
    });
    expect(js.recurrenceRules).toEqual([
      { '@type': 'RecurrenceRule', frequency: 'weekly', count: 4, byDay: [{ '@type': 'NDay', day: 'tu' }] },
    ]);
  });

  it('marks all-day events with showWithoutTime and a day duration', () => {
    const inv = parseIcs(
      'BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:x\r\nDTSTART;VALUE=DATE:20260512\r\nDTEND;VALUE=DATE:20260514\r\nEND:VEVENT\r\nEND:VCALENDAR',
    );
    const js = inviteToJsCalendar(inv, '1');
    expect(js.showWithoutTime).toBe(true);
    expect(js.duration).toBe('P2D');
    expect(js.timeZone).toBeUndefined();
  });

  it('marks a CANCEL as cancelled', () => {
    const js = inviteToJsCalendar(parseIcs(REQUEST.replace('REQUEST', 'CANCEL')), '1');
    expect(js.status).toBe('cancelled');
  });
});

describe('entryFromJs', () => {
  it('reads participants back from the stored shape', () => {
    const e = entryFromJs({
      id: '9',
      calendarId: '2',
      status: 'cancelled',
      sequence: 3,
      participants: {
        a1: { sendTo: { imip: 'mailto:Alice@Example.local' }, participationStatus: 'accepted', name: 'Alice' },
      },
    });
    expect(e.id).toBe('9');
    expect(e.status).toBe('cancelled');
    expect(e.participants[0]).toEqual({ key: 'a1', email: 'alice@example.local', name: 'Alice', partstat: 'ACCEPTED' });
  });
});
