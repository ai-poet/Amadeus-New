import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import {
  localDateTimeMinuteOf,
  localDateTimeOf,
  localDayOf,
  parseServerTime,
  timeOf,
} from './format';

// 固定一个非 UTC 时区（东八区），验证 UTC 串按本地时区换算（DEF-06）
const ORIGINAL_TZ = process.env.TZ;
beforeEach(() => {
  process.env.TZ = 'Asia/Shanghai';
});
afterEach(() => {
  if (ORIGINAL_TZ === undefined) delete process.env.TZ;
  else process.env.TZ = ORIGINAL_TZ;
});

describe('DEF-06 timeOf/localDayOf 按本地时区换算', () => {
  it('UTC 04:18 → 东八区 12:18（与 /history、/usage 一致）', () => {
    expect(timeOf('2026-12-29T04:18:00Z')).toBe('12:18');
    expect(timeOf('2026-12-29T04:18:00+00:00')).toBe('12:18');
    expect(timeOf('2026-12-29 04:18:00')).toBe('12:18');
    expect(timeOf('2026-12-28 18:18:00')).toBe('02:18');
  });

  it('已是本地格式（无日期只有 HH:mm）与脏数据不回退成乱码', () => {
    expect(timeOf('12:18')).toBe('12:18');
    expect(timeOf(null)).toBe('—');
    expect(timeOf(undefined)).toBe('—');
    expect(timeOf('bad-data')).toBe('—');
  });

  it('带显式偏移的 ISO 串按绝对时刻换算', () => {
    expect(timeOf('2026-12-29T04:18:00-05:00')).toBe('17:18');
  });

  it('跨零点：UTC 前一天 16:30 → 本地次日 00:30', () => {
    expect(timeOf('2026-12-28T16:30:00')).toBe('00:30');
    const d = parseServerTime('2026-12-28T16:30:00')!;
    expect(`${d.getFullYear()}-${d.getMonth() + 1}-${d.getDate()}`).toBe('2026-12-29');
    expect(localDayOf('2026-12-28T16:30:00')).toBe('12月29日');
  });

  it('localDateTimeOf / localDateTimeMinuteOf 输出本地时刻', () => {
    expect(localDateTimeOf('2026-12-29T04:18:00Z')).toBe('2026-12-29 12:18:00');
    expect(localDateTimeMinuteOf('2026-12-29T04:18:00Z')).toBe('2026-12-29 12:18');
    expect(localDateTimeOf(null)).toBe('—');
    expect(localDateTimeMinuteOf(null)).toBe('—');
  });

  it('parseServerTime：无时区日期时间按 UTC 解析，非时间串返回 null', () => {
    const d = parseServerTime('2026-12-29 04:18:00')!;
    expect(d.toISOString()).toBe('2026-12-29T04:18:00.000Z');
    expect(parseServerTime('12:18')).toBeNull();
    expect(parseServerTime('')).toBeNull();
    expect(parseServerTime(null)).toBeNull();
  });
});


describe('DEF-06 会话档案/会话详情/订单页统一走本地时区格式化', () => {
  const read = (rel: string) => readFileSync(new URL(rel, import.meta.url), 'utf8');

  it('SessionArchiveView 用 timeOf 与 parseServerTime 分组', () => {
    const sfc = read('../views/chat/SessionArchiveView.vue');
    expect(sfc).toContain("import { parseServerTime, timeOf } from '@/app/platform/format'");
    expect(sfc).toContain('{{ timeOf(s.createdAt) }}');
    expect(sfc).toContain('const t = parseServerTime(d);');
    expect(sfc).not.toContain("new Date(d.replace(' ', 'T'))");
  });

  it('TranscriptView 分隔行与钟点都按本地时区', () => {
    const sfc = read('../views/chat/TranscriptView.vue');
    expect(sfc).toContain("import { parseServerTime, timeOf } from '@/app/platform/format'");
    expect(sfc).toContain('const day = localDayKey(createdAt);');
    expect(sfc).toContain('time: timeOf(createdAt)');
  });

  it('OrdersView / OrderDetailView 不再直截 UTC 字符串', () => {
    const orders = read('../views/account/OrdersView.vue');
    expect(orders).toContain('localDateTimeMinuteOf(d)');
    expect(orders).not.toContain("d.replace('T', ' ').slice(0, 16)");
    const detail = read('../views/account/OrderDetailView.vue');
    expect(detail).toContain('localDateTimeOf(date)');
    expect(detail).not.toContain("date.replace('T', ' ').slice(0, 19)");
  });
});
