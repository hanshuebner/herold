import { describe, it, expect, beforeEach } from 'vitest';
import { i18n } from '../i18n/i18n.svelte';
import { formatWhen, summarizeRRule } from './format';
import { parseRRule } from './ics';

describe('summarizeRRule', () => {
  beforeEach(() => {
    i18n.locale = 'en';
  });

  it('summarises the common patterns', () => {
    expect(summarizeRRule(parseRRule('FREQ=DAILY'))).toBe('Daily');
    expect(summarizeRRule(parseRRule('FREQ=WEEKLY;BYDAY=TU'))).toBe('Weekly on Tuesdays');
    expect(summarizeRRule(parseRRule('FREQ=WEEKLY;BYDAY=MO,WE,FR'))).toBe(
      'Weekly on Mondays, Wednesdays and Fridays',
    );
    expect(summarizeRRule(parseRRule('FREQ=WEEKLY;INTERVAL=2'))).toBe('Every 2 weeks');
    expect(summarizeRRule(parseRRule('FREQ=MONTHLY;BYMONTHDAY=5'))).toBe('Monthly on day 5');
    expect(summarizeRRule(parseRRule('FREQ=MONTHLY;BYDAY=1TU'))).toBe('Monthly on the first Tuesday');
    expect(summarizeRRule(parseRRule('FREQ=MONTHLY;BYDAY=-1FR'))).toBe('Monthly on the last Friday');
    expect(summarizeRRule(parseRRule('FREQ=YEARLY'))).toBe('Yearly');
  });

  it('appends COUNT and UNTIL', () => {
    expect(summarizeRRule(parseRRule('FREQ=WEEKLY;COUNT=4'))).toBe('Weekly, 4 times');
    expect(summarizeRRule(parseRRule('FREQ=WEEKLY;INTERVAL=2;UNTIL=20261231T000000Z'))).toMatch(
      /^Every 2 weeks until 3[01] Dec 2026$|^Every 2 weeks until 31 Dec 2026$/,
    );
  });

  it('falls back for uncommon patterns', () => {
    expect(summarizeRRule(parseRRule('FREQ=DAILY;BYHOUR=9,10'))).toBe('Custom recurrence - see message');
    expect(summarizeRRule(parseRRule('FREQ=MONTHLY;BYDAY=MO,TU;BYSETPOS=-1'))).toBe(
      'Custom recurrence - see message',
    );
    expect(summarizeRRule(parseRRule('FREQ=SECONDLY'))).toBe('Custom recurrence - see message');
  });

  it('speaks German', () => {
    i18n.locale = 'de';
    expect(summarizeRRule(parseRRule('FREQ=WEEKLY;BYDAY=TU'))).toBe('Wöchentlich am Dienstag');
  });
});

describe('formatWhen', () => {
  beforeEach(() => {
    i18n.locale = 'en';
  });

  it('renders all-day events without a time component', () => {
    const w = formatWhen({
      allDay: true,
      start: new Date(2026, 4, 12),
      end: new Date(2026, 4, 13),
      tzid: null,
    });
    expect(w.primary).toBe('Tuesday, 12 May 2026');
    expect(w.original).toBeNull();
  });

  it('renders a multi-day all-day range', () => {
    const w = formatWhen({
      allDay: true,
      start: new Date(2026, 4, 12),
      end: new Date(2026, 4, 15),
      tzid: null,
    });
    expect(w.primary).toContain('Tuesday, 12 May 2026');
    expect(w.primary).toContain('Thursday, 14 May 2026');
  });

  it('shows the original zone as the tooltip when it differs', () => {
    const w = formatWhen({
      allDay: false,
      start: new Date('2026-12-15T13:00:00Z'),
      end: new Date('2026-12-15T14:30:00Z'),
      tzid: 'Pacific/Auckland',
    });
    expect(w.original).toContain('Pacific/Auckland');
    expect(w.primary).not.toContain('Pacific/Auckland');
  });
});
