import { describe, it, expect } from 'vitest';
import { hasFilters, logUrl, niceMax, parseQuery, scoreBins, spamPath } from './spam-query';

describe('parseQuery', () => {
  it('defaults to 30 days without filters', () => {
    const q = parseQuery(new URLSearchParams(''));
    expect(q).toEqual({ days: 30, outcome: '', verdict: '', senderDomain: '', recipient: '' });
    expect(hasFilters(q)).toBe(false);
  });

  it('ignores unknown values', () => {
    const q = parseQuery(new URLSearchParams('days=90&outcome=x&verdict=y'));
    expect(q.days).toBe(30);
    expect(hasFilters(q)).toBe(false);
  });

  it('round-trips through the address', () => {
    const q = parseQuery(
      new URLSearchParams('days=7&outcome=junk&verdict=spam&sender_domain=a.test&recipient=%40b.test'),
    );
    const path = spamPath(q);
    expect(path.startsWith('/spam?')).toBe(true);
    expect(parseQuery(new URLSearchParams(path.slice('/spam?'.length)))).toEqual(q);
  });
});

describe('logUrl', () => {
  it('carries period, zone, filters and cursor', () => {
    const q = parseQuery(new URLSearchParams('days=7&recipient=x%40y.test'));
    const url = new URL(logUrl(q, 'Europe/Berlin', '5-2'), 'http://h');
    expect(url.pathname).toBe('/api/v1/admin/spam-log');
    expect(Object.fromEntries(url.searchParams)).toEqual({
      days: '7',
      recipient: 'x@y.test',
      tz: 'Europe/Berlin',
      limit: '50',
      cursor: '5-2',
    });
  });
});

describe('niceMax', () => {
  it.each([
    [0, 4],
    [3, 4],
    [7, 8],
    [10, 10],
    [11, 20],
    [61, 80],
    [370, 400],
  ])('%i -> %i', (n, want) => {
    expect(niceMax(n)).toBe(want);
  });
});

describe('scoreBins', () => {
  it('keeps hundredths for a short range', () => {
    expect(scoreBins([{ score: 0.9, count: 3 }, { score: 0.91, count: 0 }])).toEqual([
      { from: 90, to: 90, count: 3 },
      { from: 91, to: 91, count: 0 },
    ]);
  });

  it('bins a long range by five and keeps the total', () => {
    const scores = Array.from({ length: 51 }, (_, i) => ({ score: (50 + i) / 100, count: 1 }));
    const bins = scoreBins(scores);
    expect(bins).toHaveLength(10);
    expect(bins[0]).toEqual({ from: 50, to: 54, count: 5 });
    expect(bins[9]).toEqual({ from: 95, to: 100, count: 6 });
    expect(bins.reduce((n, b) => n + b.count, 0)).toBe(51);
  });
});
