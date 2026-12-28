import { describe, it, expect, vi } from 'vitest';

const batch = vi.fn();
vi.mock('../jmap/client', () => ({
  jmap: {
    batch: (...a: unknown[]) => batch(...a),
    hasCapability: () => true,
    session: { primaryAccounts: { 'urn:ietf:params:jmap:calendars': 'a1' } },
  },
  strict: () => {},
}));

import { addToCalendar, findEntry } from './calendar';
import type { ParsedInvite } from './ics';

vi.mock('./jscalendar', async (original) => ({
  ...(await original<typeof import('./jscalendar')>()),
  inviteToJsCalendar: (_i: unknown, calendarId: string) => ({ calendarId }),
}));

const calendars = [
  { id: '1', isDefault: true, source: null },
  { id: '2', source: { provider: 'google' } },
];

function answer(events: Record<string, unknown>[]): void {
  batch.mockResolvedValue({
    responses: [
      ['CalendarEvent/query', {}, 'c0'],
      ['CalendarEvent/get', { list: events }, 'c1'],
      ['Calendar/get', { list: calendars }, 'c2'],
    ],
  });
}

describe('findEntry', () => {
  it('prefers the entry of an own calendar', async () => {
    answer([
      { id: '5', calendarId: '2' },
      { id: '6', calendarId: '1' },
    ]);
    const entry = await findEntry('u');
    expect(entry?.id).toBe('6');
    expect(entry?.readOnly).toBeUndefined();
  });

  it('marks an entry of an imported calendar read-only', async () => {
    answer([{ id: '5', calendarId: '2' }]);
    expect((await findEntry('u'))?.readOnly).toBe(true);
  });
});

describe('addToCalendar', () => {
  it('creates the event in a calendar the user may write to', async () => {
    const rows = [
      // Imported and read-only, listed first; no calendar is the default.
      { id: '2', source: { provider: 'google' }, myRights: { mayAddItems: false } },
      { id: '3', source: null, myRights: { mayAddItems: false } },
      { id: '4', source: null, myRights: { mayAddItems: true } },
    ];
    const sent: Record<string, unknown>[] = [];
    batch.mockImplementation(async (build: (b: unknown) => void) => {
      let name = '';
      build({
        call: (n: string, a: Record<string, unknown>) => {
          name = n;
          sent.push(a);
          return { ref: () => ({}) };
        },
      });
      return {
        responses: [
          name === 'Calendar/get'
            ? [name, { list: rows }, 'c0']
            : [name, { created: { e1: { id: '9', calendarId: '4' } } }, 'c0'],
        ],
      };
    });
    await addToCalendar({ uid: 'u' } as ParsedInvite);
    expect(sent.at(-1)).toMatchObject({ create: { e1: { calendarId: '4' } } });
  });
});
