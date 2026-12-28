import { describe, it, expect, beforeAll, afterAll } from 'vitest';
import { parseIcs } from './ics';
import { inviteToJsCalendar } from './jscalendar';

function invite(dtstart: string, rrule: string): string {
  return [
    'BEGIN:VCALENDAR',
    'METHOD:REQUEST',
    'BEGIN:VEVENT',
    'UID:series@example.local',
    'DTSTAMP:20260201T100000Z',
    dtstart,
    'SUMMARY:Series',
    `RRULE:${rrule}`,
    'END:VEVENT',
    'END:VCALENDAR',
  ].join('\r\n');
}

function until(dtstart: string, rrule: string): unknown {
  const body = inviteToJsCalendar(parseIcs(invite(dtstart, rrule)), 'c1');
  return (body.recurrenceRules as Record<string, unknown>[])[0]!.until;
}

describe('inviteToJsCalendar recurrence until', () => {
  const before = process.env.TZ;
  beforeAll(() => {
    process.env.TZ = 'Europe/Berlin';
  });
  afterAll(() => {
    process.env.TZ = before;
  });

  it('sends a date-only UNTIL of an all-day series as that date', () => {
    expect(new Date(2026, 2, 4).getTimezoneOffset()).toBe(-60);
    expect(until('DTSTART;VALUE=DATE:20260302', 'FREQ=DAILY;UNTIL=20260304')).toBe('2026-03-04T00:00:00');
  });

  it('sends a floating UNTIL as the clock reading it names', () => {
    expect(until('DTSTART;TZID=America/New_York:20260302T090000', 'FREQ=DAILY;UNTIL=20260304T090000')).toBe(
      '2026-03-04T09:00:00',
    );
  });

  it('sends a UTC UNTIL as an instant', () => {
    expect(until('DTSTART;TZID=Europe/Berlin:20260302T090000', 'FREQ=DAILY;UNTIL=20260304T080000Z')).toBe(
      '2026-03-04T08:00:00Z',
    );
  });
});
