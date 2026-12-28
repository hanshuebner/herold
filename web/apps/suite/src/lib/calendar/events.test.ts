import { describe, it, expect, vi } from 'vitest';

const batch = vi.fn();
vi.mock('../jmap/client', () => ({
  jmap: { batch: (...a: unknown[]) => batch(...a) },
  strict: () => {},
}));
vi.mock('../invite/calendar', () => ({ calendarAccountId: () => 'a1' }));

import { addDays, eventFromJs, groupByDay, loadAgenda } from './events';

describe('eventFromJs', () => {
  it('places a timed occurrence by its UTC instants', () => {
    const e = eventFromJs({
      id: '7_20261228T090000',
      calendarId: '2',
      title: 'Standup',
      start: '2026-12-28T09:00:00',
      utcStart: '2026-12-28T08:00:00Z',
      utcEnd: '2026-12-28T09:00:00Z',
      recurrenceId: '2026-12-28T09:00:00',
    });
    expect(e.start.toISOString()).toBe('2026-12-28T08:00:00.000Z');
    expect(e.recurring).toBe(true);
    expect(e.allDay).toBe(false);
  });

  it('keeps the dates of an all-day event', () => {
    const e = eventFromJs({
      id: '1',
      calendarId: '2',
      start: '2026-12-28T00:00:00',
      duration: 'P2D',
      showWithoutTime: true,
      locations: { l: { name: 'Berlin' } },
    });
    expect([e.start.getDate(), e.end.getDate()]).toEqual([28, 30]);
    expect(e.location).toBe('Berlin');
    const from = new Date(2026, 11, 28);
    const days = groupByDay([e], from, addDays(from, 7));
    expect(days.map((d) => d.day.getDate())).toEqual([28, 29]);
  });
});

describe('loadAgenda', () => {
  it('queries expanded occurrences of the span and reads them by reference', async () => {
    const calls: [string, Record<string, unknown>][] = [];
    batch.mockImplementation(async (build: (b: unknown) => void) => {
      build({
        call: (name: string, a: Record<string, unknown>) => {
          calls.push([name, a]);
          return { ref: (path: string) => ({ path }) };
        },
      });
      return {
        responses: [
          ['Calendar/get', { list: [] }, 'c0'],
          ['CalendarEvent/query', { ids: [] }, 'c1'],
          ['CalendarEvent/get', { list: [] }, 'c2'],
        ],
      };
    });
    await loadAgenda(new Date(2026, 11, 28), new Date(2027, 0, 25));
    const query = calls.find(([n]) => n === 'CalendarEvent/query')![1];
    expect(query.filter).toEqual({
      after: '2026-12-28T00:00:00',
      before: '2027-01-25T00:00:00',
    });
    expect(query.expandRecurrences).toBe(true);
    const got = calls.find(([n]) => n === 'CalendarEvent/get')![1];
    expect(got['#ids']).toEqual({ path: '/ids' });
    expect(got.properties).toContain('utcStart');
  });
});
