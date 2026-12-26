import { describe, expect, it } from 'vitest';
import {
  defaultLocalDateTimeInput,
  formatNextAt,
  localInputToRFC3339,
  repeatLabel,
} from './nsgoReminders';

describe('platform/nsgoReminders', () => {
  it('converts local datetime-local string to RFC3339 with offset', () => {
    const now = new Date(2026, 11, 25, 10, 0, 0);
    const iso = localInputToRFC3339('2026-12-25T10:30', now);
    expect(iso).toMatch(/^2026-12-25T10:30:00[+-]\d{2}:\d{2}$/);
    expect(new Date(iso).getTime()).toBe(new Date(2026, 11, 25, 10, 30, 0).getTime());
  });

  it('rejects invalid or past datetime-local values', () => {
    const now = new Date(2026, 11, 25, 10, 0, 0);
    expect(() => localInputToRFC3339('bad', now)).toThrow('有效');
    expect(() => localInputToRFC3339('2026-12-25T09:59', now)).toThrow('之后');
  });

  it('formats repeat labels and nextAt timestamps', () => {
    expect(repeatLabel('once')).toBe('仅一次');
    expect(repeatLabel('daily')).toBe('每天');
    expect(repeatLabel('weekly', 1)).toBe('每周一');
    expect(repeatLabel('weekly', 7)).toBe('每周日');
    expect(formatNextAt(undefined)).toBe('已停用');
    expect(formatNextAt('2026-12-25T10:30:00Z')).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/);
    expect(defaultLocalDateTimeInput(new Date(2026, 11, 25, 10, 0, 0), 15)).toBe('2026-12-25T10:15');
  });
});
