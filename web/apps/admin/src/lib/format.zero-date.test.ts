import { describe, expect, it } from 'vitest';
import { formatAbsolute, formatDateOnly, formatRelative } from './format';

describe('a zero date', () => {
  it('formats as nothing', () => {
    const zero = '0001-01-01T00:00:00Z';
    expect([formatAbsolute(zero), formatDateOnly(zero), formatRelative(zero)]).toEqual(['', '', '']);
  });
});
