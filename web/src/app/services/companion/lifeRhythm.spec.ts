import { describe, expect, it } from 'vitest';
import { getActiveFestival } from '@/app/services/anniversary/anniversary';
import {
  DAYPART_BOUNDARIES,
  getDaypart,
  getSeason,
  isWeekendDay,
  resolveTodayLifeState,
} from './lifeRhythm';

describe('现实生活感 lifeRhythm', () => {
  it('daypart 小时边界精确划分早/午/晚/深夜', () => {
    expect(DAYPART_BOUNDARIES.morning).toEqual({ startHour: 5, endHour: 11 });
    expect(DAYPART_BOUNDARIES.afternoon).toEqual({ startHour: 11, endHour: 18 });
    expect(DAYPART_BOUNDARIES.evening).toEqual({ startHour: 18, endHour: 22 });
    expect(DAYPART_BOUNDARIES.lateNight).toEqual({ startHour: 22, endHour: 5 });

    expect(getDaypart(4)).toBe('late-night');
    expect(getDaypart(5)).toBe('morning');
    expect(getDaypart(10)).toBe('morning');
    expect(getDaypart(11)).toBe('afternoon');
    expect(getDaypart(17)).toBe('afternoon');
    expect(getDaypart(18)).toBe('evening');
    expect(getDaypart(21)).toBe('evening');
    expect(getDaypart(22)).toBe('late-night');
    expect(getDaypart(0)).toBe('late-night');
  });

  it('季节与周末判断准确', () => {
    expect(getSeason(3)).toBe('spring');
    expect(getSeason(5)).toBe('spring');
    expect(getSeason(6)).toBe('summer');
    expect(getSeason(8)).toBe('summer');
    expect(getSeason(9)).toBe('autumn');
    expect(getSeason(11)).toBe('autumn');
    expect(getSeason(12)).toBe('winter');
    expect(getSeason(1)).toBe('winter');
    expect(getSeason(2)).toBe('winter');

    // 2027-01-01 周五, 2027-01-02 周六, 2027-01-03 周日, 2027-01-04 周一
    expect(isWeekendDay('2027-01-01')).toBe(false);
    expect(isWeekendDay('2027-01-02')).toBe(true);
    expect(isWeekendDay('2027-01-03')).toBe(true);
    expect(isWeekendDay('2027-01-04')).toBe(false);
  });

  it('复用 anniversary.getActiveFestival，节日与非节日产出准确', () => {
    const newYear = resolveTodayLifeState({ localDayOverride: '2027-01-01', localHourOverride: 9 });
    expect(newYear.festival).toEqual(getActiveFestival('2027-01-01'));
    expect(newYear.festival?.id).toBe('festival-new-year-2027');
    expect(newYear.greeting).toContain('2027 新年伊始');
    expect(newYear.season).toBe('winter');

    const christmas = resolveTodayLifeState({ localDayOverride: '2027-12-25', localHourOverride: 20 });
    expect(christmas.festival).toEqual(getActiveFestival('2027-12-25'));
    expect(christmas.festival?.skinHint).toBe('christmas');

    const normalDay = resolveTodayLifeState({ localDayOverride: '2027-05-12', localHourOverride: 14 });
    expect(normalDay.festival).toBeNull();
    expect(normalDay.season).toBe('spring');
    expect(normalDay.daypart).toBe('afternoon');
  });

  it('支持注入固定时间与时区切换，跨时区正确映射日期与时段', () => {
    // UTC 2027-01-02T20:00:00Z -> Asia/Tokyo 为 2027-01-03 05:00（周日清晨）
    // America/New_York (EST, UTC-5) 为 2027-01-02 15:00（周六午后）
    const instant = new Date('2027-01-02T20:00:00Z');
    const tokyo = resolveTodayLifeState({ now: instant, timeZone: 'Asia/Tokyo' });
    const ny = resolveTodayLifeState({ now: instant, timeZone: 'America/New_York' });

    expect(tokyo.day).toBe('2027-01-03');
    expect(tokyo.hour).toBe(5);
    expect(tokyo.daypart).toBe('morning');
    expect(tokyo.isWeekend).toBe(true);

    expect(ny.day).toBe('2027-01-02');
    expect(ny.hour).toBe(15);
    expect(ny.daypart).toBe('afternoon');
    expect(ny.isWeekend).toBe(true);
  });

  it('同日期同时段确定性稳定；跨天或跨时段自然变化；缺图安全回退纯文字', () => {
    const a1 = resolveTodayLifeState({ localDayOverride: '2027-04-10', localHourOverride: 9 });
    const a2 = resolveTodayLifeState({ localDayOverride: '2027-04-10', localHourOverride: 10 });
    expect(a1.greeting).toBe(a2.greeting);
    expect(a1.activity.id).toBe(a2.activity.id);
    expect(a1.activity.propPath).toMatch(/^\/alpha8\/(desk|meiju)\/.+\.webp$/);
    expect(a1.activity.textOnly).toBe(false);

    // 跨时段变化
    const evening = resolveTodayLifeState({ localDayOverride: '2027-04-10', localHourOverride: 20 });
    expect(evening.daypart).toBe('evening');
    expect(evening.activity.id).not.toBe(a1.activity.id);

    // 跨天切换（覆盖多天确认会产出不同状态与活动）
    const seenActivities = new Set<string>();
    for (let d = 1; d <= 10; d++) {
      const day = `2027-04-${String(d).padStart(2, '0')}`;
      seenActivities.add(resolveTodayLifeState({ localDayOverride: day, localHourOverride: 9 }).activity.id);
    }
    expect(seenActivities.size).toBeGreaterThanOrEqual(2);

    // 缺图回退纯文字
    const fallback = resolveTodayLifeState({
      localDayOverride: '2027-04-10',
      localHourOverride: 9,
      assetAvailable: () => false,
    });
    expect(fallback.activity.propPath).toBeNull();
    expect(fallback.activity.textOnly).toBe(true);
    expect(fallback.activity.fallbackText.length).toBeGreaterThan(0);

    // 文案不含监控词/施压词/禁忌词
    const allText = `${a1.greeting}${a1.activity.description}${a1.summaryLine}`;
    for (const bad of ['检测到', '用户行为', '断签', '打卡', '好感', '金币', '等级', '剧情', '歌名', '报告', '200', '一起看']) {
      expect(allText).not.toContain(bad);
    }
  });
});

it('同一时刻的节日、周末和日期跟随指定时区，跨年即切换', () => {
  const before = new Date('2026-12-31T14:59:59.999Z');
  const after = new Date(+before + 1);
  const timeZone = 'Asia/Tokyo';
  expect(resolveTodayLifeState({ timeZone, now: before })).toMatchObject({
    day: '2026-12-31', daypart: 'late-night', festival: null,
  });
  expect(resolveTodayLifeState({ timeZone, now: after })).toMatchObject({
    day: '2027-01-01', hour: 0, daypart: 'late-night', festival: getActiveFestival('2027-01-01'),
  });
  expect(resolveTodayLifeState({ timeZone: 'America/New_York', now: after })).toMatchObject({
    day: '2026-12-31', daypart: 'morning', festival: null,
  });
  expect(resolveTodayLifeState({ timeZone: 'America/New_York', now: new Date('2027-03-14T07:00Z') }))
    .toMatchObject({ day: '2027-03-14', hour: 3, daypart: 'late-night', isWeekend: true, season: 'spring' });
});
