import { describe, it, expect } from 'vitest';
import { IcsParseError, parseIcs, parseRRule, wallClockToInstant } from './ics';

const REQUEST = [
  'BEGIN:VCALENDAR',
  'PRODID:-//Example//Cal//EN',
  'VERSION:2.0',
  'METHOD:REQUEST',
  'BEGIN:VTIMEZONE',
  'TZID:W. Europe Standard Time',
  'BEGIN:STANDARD',
  'DTSTART:16011028T030000',
  'END:STANDARD',
  'END:VTIMEZONE',
  'BEGIN:VEVENT',
  'UID:abc-123@example.local',
  'SEQUENCE:2',
  'DTSTAMP:20261130T090000Z',
  'DTSTART;TZID=Europe/Berlin:20261215T140000',
  'DTEND;TZID=Europe/Berlin:20261215T153000',
  'SUMMARY:Roadmap\\, review',
  'LOCATION:Room 4',
  'DESCRIPTION:Line one\\nLine two',
  'ORGANIZER;CN="Bob Builder":mailto:Bob@Example.local',
  'ATTENDEE;CN=Alice;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:alice@example.local',
  'ATTENDEE;PARTSTAT=ACCEPTED:mailto:filip@example.local',
  'RRULE:FREQ=WEEKLY;COUNT=4;BYDAY=TU',
  'STATUS:CONFIRMED',
  'BEGIN:VALARM',
  'ACTION:DISPLAY',
  'DESCRIPTION:alarm text must not win',
  'END:VALARM',
  'END:VEVENT',
  'END:VCALENDAR',
].join('\r\n');

describe('parseIcs', () => {
  it('reads the VEVENT properties the card needs', () => {
    const inv = parseIcs(REQUEST);
    expect(inv.method).toBe('REQUEST');
    expect(inv.uid).toBe('abc-123@example.local');
    expect(inv.sequence).toBe(2);
    expect(inv.summary).toBe('Roadmap, review');
    expect(inv.location).toBe('Room 4');
    expect(inv.description).toBe('Line one\nLine two');
    expect(inv.status).toBe('CONFIRMED');
    expect(inv.organizer).toEqual({ email: 'bob@example.local', name: 'Bob Builder' });
    expect(inv.attendees).toHaveLength(2);
    expect(inv.attendees[0]).toMatchObject({
      email: 'alice@example.local',
      name: 'Alice',
      partstat: 'NEEDS-ACTION',
      rsvp: true,
    });
    expect(inv.attendees[1]?.partstat).toBe('ACCEPTED');
    expect(inv.rrule?.freq).toBe('WEEKLY');
    expect(inv.rrule?.count).toBe(4);
    expect(inv.recurrenceId).toBeNull();
  });

  it('resolves a TZID time to the right instant', () => {
    const inv = parseIcs(REQUEST);
    // 14:00 CET (UTC+1) in December.
    expect(inv.start.toISOString()).toBe('2026-12-15T13:00:00.000Z');
    expect(inv.end.toISOString()).toBe('2026-12-15T14:30:00.000Z');
    expect(inv.tzid).toBe('Europe/Berlin');
    expect(inv.startLocal).toBe('2026-12-15T14:00:00');
    expect(inv.durationSeconds).toBe(90 * 60);
    expect(inv.allDay).toBe(false);
  });

  it('maps Windows zone names', () => {
    const inv = parseIcs(
      REQUEST.replace('TZID=Europe/Berlin:20261215T140000', 'TZID=W. Europe Standard Time:20261215T140000'),
    );
    expect(inv.tzid).toBe('Europe/Berlin');
    expect(inv.start.toISOString()).toBe('2026-12-15T13:00:00.000Z');
  });

  it('handles UTC times and DURATION', () => {
    const inv = parseIcs(
      [
        'BEGIN:VCALENDAR',
        'METHOD:PUBLISH',
        'BEGIN:VEVENT',
        'UID:u1',
        'DTSTART:20260601T080000Z',
        'DURATION:PT45M',
        'END:VEVENT',
        'END:VCALENDAR',
      ].join('\n'),
    );
    expect(inv.tzid).toBe('UTC');
    expect(inv.end.getTime() - inv.start.getTime()).toBe(45 * 60 * 1000);
  });

  it('marks all-day events and treats DTEND as exclusive', () => {
    const inv = parseIcs(
      [
        'BEGIN:VCALENDAR',
        'BEGIN:VEVENT',
        'UID:u2',
        'DTSTART;VALUE=DATE:20260512',
        'DTEND;VALUE=DATE:20260513',
        'SUMMARY:Holiday',
        'END:VEVENT',
        'END:VCALENDAR',
      ].join('\r\n'),
    );
    expect(inv.allDay).toBe(true);
    expect(inv.method).toBe('');
    expect(inv.startLocal).toBe('2026-05-12T00:00:00');
    expect(inv.end.getDate()).toBe(13);
  });

  it('unfolds continuation lines', () => {
    const inv = parseIcs(
      ['BEGIN:VCALENDAR', 'BEGIN:VEVENT', 'UID:u3', 'DTSTART:20260101T000000Z', 'SUMMARY:A very', ' long title', 'END:VEVENT', 'END:VCALENDAR'].join('\r\n'),
    );
    expect(inv.summary).toBe('A verylong title');
  });

  it('keeps RECURRENCE-ID and X-ALT-DESC', () => {
    const inv = parseIcs(
      [
        'BEGIN:VCALENDAR',
        'BEGIN:VEVENT',
        'UID:u4',
        'RECURRENCE-ID:20260105T090000Z',
        'DTSTART:20260105T100000Z',
        'X-ALT-DESC;FMTTYPE=text/html:<p>Hello</p>',
        'END:VEVENT',
        'END:VCALENDAR',
      ].join('\r\n'),
    );
    expect(inv.recurrenceId).toBe('20260105T090000Z');
    expect(inv.descriptionHtml).toBe('<p>Hello</p>');
  });

  it('rejects input that is not an invitation', () => {
    expect(() => parseIcs('hello')).toThrow(IcsParseError);
    expect(() => parseIcs('BEGIN:VCALENDAR\r\nEND:VCALENDAR')).toThrow(IcsParseError);
    expect(() =>
      parseIcs('BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nDTSTART:20260101T000000Z\r\nEND:VEVENT\r\nEND:VCALENDAR'),
    ).toThrow(/UID/);
    expect(() =>
      parseIcs('BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:x\r\nEND:VEVENT\r\nEND:VCALENDAR'),
    ).toThrow(/DTSTART/);
  });
});

describe('wallClockToInstant', () => {
  it('honours daylight saving time', () => {
    expect(wallClockToInstant(2026, 7, 1, 12, 0, 0, 'Europe/Berlin').toISOString()).toBe(
      '2026-07-01T10:00:00.000Z',
    );
    expect(wallClockToInstant(2026, 12, 1, 12, 0, 0, 'America/New_York').toISOString()).toBe(
      '2026-12-01T17:00:00.000Z',
    );
  });
});

describe('parseRRule', () => {
  it('parses ordinal weekdays and UNTIL', () => {
    const r = parseRRule('FREQ=MONTHLY;BYDAY=-1FR;UNTIL=20261231T000000Z');
    expect(r.byDay).toEqual([{ day: 'FR', nth: -1 }]);
    expect(r.until?.toISOString()).toBe('2026-12-31T00:00:00.000Z');
  });

  it('records parts it cannot summarise', () => {
    expect(parseRRule('FREQ=DAILY;BYHOUR=9,10').unsupported).toEqual(['BYHOUR']);
  });
});
