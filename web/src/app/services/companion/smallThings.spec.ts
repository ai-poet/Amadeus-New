// @vitest-environment happy-dom
import { createPinia, setActivePinia } from 'pinia';
import { bindQuotes, contactProfile } from '@/app/platform/quoteProjection';
import { profilePort } from '@/app/platform/profile';
import * as companion from '@/app/stores/companion';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { getActiveFestival } from '@/app/services/anniversary/anniversary';
import { getRelationshipSummary, INITIAL_AFFINITY, INITIAL_TRUST } from '@/app/services/relationship/relationship';
import {
  DAILY_SMALL_THING_COUNT,
  SMALL_THING_POOL,
  completeSmallThing,
  getIsoWeekKey,
  getSmallThingsBundle,
  loadSmallThingsState,
  markSmallThingsShown,
  pickDailySmallThings,
} from './smallThings';

describe('重复耐玩底座 smallThings', () => {
  beforeEach(() => {
    localStorage.clear();
    setActivePinia(createPinia());
    bindQuotes('alice', 0);
  });
  afterEach(() => {
    profilePort.value = undefined;
    bindQuotes('', 0);
    vi.restoreAllMocks();
  });

  it('每日三件小事按日期确定性稳定，连续 7 天（21 项）绝不重复，且支持最近队列去重', () => {
    expect(SMALL_THING_POOL.length).toBeGreaterThanOrEqual(21);

    const dayA = pickDailySmallThings('2027-01-02');
    const dayAAgain = pickDailySmallThings('2027-01-02');
    expect(dayA).toHaveLength(DAILY_SMALL_THING_COUNT);
    expect(dayA.map((i) => i.id)).toEqual(dayAAgain.map((i) => i.id));

    // 连续 7 天内所有抽出的 21 件小事互不重复
    const seen = new Set<string>();
    for (let d = 1; d <= 7; d++) {
      const day = `2027-02-${String(d).padStart(2, '0')}`;
      const picks = pickDailySmallThings(day);
      expect(picks).toHaveLength(3);
      for (const item of picks) {
        expect(seen.has(item.id), `第 ${d} 天出现重复小事 ${item.id}`).toBe(false);
        seen.add(item.id);
      }
    }
    expect(seen.size).toBe(21);

    // 显式注入最近使用队列：若某项在 7 天冷却内已使用，自动跳过挑选下一项
    const forcedRecent = [{ id: dayA[0].id, day: '2027-01-01' }];
    const avoided = pickDailySmallThings('2027-01-02', { recentQueue: forcedRecent });
    expect(avoided.map((i) => i.id)).not.toContain(dayA[0].id);
  });

  it('支持每周小事件与节日限定（复用 anniversary.getActiveFestival），缺图安全回退文字', () => {
    const newYear = getSmallThingsBundle({ localDayOverride: '2027-01-01', profile: 'p1', enabled: true });
    expect(newYear.weekly).not.toBeNull();
    expect(newYear.festival).not.toBeNull();
    expect(newYear.festival?.festivalId).toBe(getActiveFestival('2027-01-01')?.id);
    expect(newYear.daily.every((d) => d.icon.path?.startsWith('/alpha8/meiju/'))).toBe(true);

    // 非节日无节日卡；跨周周事件 key 切换
    const normal = getSmallThingsBundle({
      localDayOverride: '2027-04-12',
      profile: 'p1',
      enabled: true,
      iconAvailable: () => false,
    });
    expect(normal.festival).toBeNull();
    expect(normal.daily.every((d) => d.icon.path === null && d.icon.textOnly)).toBe(true);
    expect(getIsoWeekKey('2027-01-04')).not.toBe(getIsoWeekKey('2027-01-11'));
  });

  it('完成小事写入现有 recordActivity 且严格幂等，并与好感/信任联动；不完成无惩罚', async () => {
    const store = companion.useCompanionStore();
    await store.control('resume');
    const profile = contactProfile();
    const recordSpy = vi.spyOn(companion, 'recordActivity');
    const now = new Date(2027, 0, 2, 15, 0).getTime();
    const bundle = getSmallThingsBundle({ localDayOverride: '2027-01-02', profile, enabled: true });
    const firstItem = bundle.daily[0];

    const done1 = await completeSmallThing({
      scope: 'daily',
      id: firstItem.id,
      now,
      localDayOverride: '2027-01-02',
      profile,
      enabled: true,
    });
    expect(done1.ok).toBe(true);
    expect(done1.newlyCompleted).toBe(true);
    expect(done1.activityId).toBe(`smallthing-2027-01-02-${firstItem.id}`);
    expect(recordSpy).toHaveBeenCalledTimes(1);
    expect(recordSpy).toHaveBeenCalledWith('egg', done1.activityId, 1, now);

    // 好感/信任同步增长
    const relAfter1 = getRelationshipSummary({ profile });
    expect(relAfter1.affinity).toBeGreaterThan(INITIAL_AFFINITY);
    expect(relAfter1.trust).toBeGreaterThan(INITIAL_TRUST);

    // 幂等重复完成：不重复写活动、不重复加分
    const done2 = await completeSmallThing({
      scope: 'daily',
      id: firstItem.id,
      now: now + 120_000,
      localDayOverride: '2027-01-02',
      profile,
      enabled: true,
    });
    expect(done2.ok).toBe(true);
    expect(done2.newlyCompleted).toBe(false);
    expect(recordSpy).toHaveBeenCalledTimes(1);
    const relAfter2 = getRelationshipSummary({ profile });
    expect(relAfter2.affinity).toBe(relAfter1.affinity);
    expect(relAfter2.trust).toBe(relAfter1.trust);

    // 每周与节日小事件同样可完成并写入真实活动
    const weekRes = await completeSmallThing({
      scope: 'weekly',
      id: bundle.weekly!.id,
      now: now + 240_000,
      localDayOverride: '2027-01-02',
      profile,
      enabled: true,
    });
    expect(weekRes.newlyCompleted).toBe(true);
    const festRes = await completeSmallThing({
      scope: 'festival',
      id: bundle.festival!.festivalId,
      now: now + 360_000,
      localDayOverride: '2027-01-02',
      profile,
      enabled: true,
    });
    expect(festRes.newlyCompleted).toBe(true);
    expect(store.state.activities?.map(a => a.id)).toEqual([done1.activityId, weekRes.activityId, festRes.activityId]);
    const again = getSmallThingsBundle({ now: new Date(2027, 0, 3), profile, enabled: true });
    expect(again.weekly?.completed).toBe(true);
    expect(again.festival?.completed).toBe(true);
    expect((await completeSmallThing({ scope: 'festival', id: again.festival!.festivalId, now: new Date(2027, 0, 3), profile })).newlyCompleted).toBe(false);
    expect(recordSpy).toHaveBeenCalledTimes(3);

    // 跳过未完成的几天也不扣分、不记假完成
    const nextWeekBundle = getSmallThingsBundle({ localDayOverride: '2027-01-10', profile, enabled: true });
    expect(nextWeekBundle.daily.every((d) => !d.completed)).toBe(true);
    const relLater = getRelationshipSummary({ profile });
    expect(relLater.affinity).toBeGreaterThanOrEqual(relAfter1.affinity);
    expect(relLater.trust).toBeGreaterThanOrEqual(relAfter1.trust);
  });

  it('支持关闭开关、按 profile 隔离与损坏存储安全恢复', async () => {
    const offBundle = getSmallThingsBundle({ localDayOverride: '2027-01-02', profile: 'off-u', enabled: false });
    expect(offBundle.enabled).toBe(false);
    expect(offBundle.daily).toEqual([]);
    expect(
      (await completeSmallThing({
        scope: 'daily',
        id: 'st-music-favorite',
        localDayOverride: '2027-01-02',
        profile: 'off-u',
        enabled: false,
      })).reason,
    ).toBe('disabled');

    // profile 隔离
    const day = '2027-01-02';
    const store = companion.useCompanionStore();
    await store.control('resume');
    const profile = contactProfile();
    const bA = getSmallThingsBundle({ localDayOverride: day, profile, enabled: true });
    await completeSmallThing({ scope: 'daily', id: bA.daily[0].id, now: new Date(2027, 0, 2, 12), localDayOverride: day, profile, enabled: true });
    expect(getSmallThingsBundle({ localDayOverride: day, profile, enabled: true }).daily[0].completed).toBe(true);
    expect(getSmallThingsBundle({ localDayOverride: day, profile: 'uB', enabled: true }).daily[0].completed).toBe(false);

    // 损坏恢复
    localStorage.setItem('amadeus.smallthings.v1.broken', '{not-valid-json');
    const loaded = loadSmallThingsState({ profile: 'broken' });
    expect(loaded.recovered).toBe(true);
    expect(loaded.state).toEqual({ version: 1, recentQueue: [] });
    expect(getSmallThingsBundle({ profile: 'broken', enabled: true, localDayOverride: day }).daily.every(d => !d.completed)).toBe(true);
  });

  it('跨年连续推荐，过去七个日历日逐项冷却，周一轮换，未完成也不会次日重抽', () => {
    const profile = contactProfile();
    const recent: string[][] = [];
    let previousWeek = '';
    let previousEvent = '';
    for (let i = 0; i < 60; i++) {
      const now = new Date(2026, 11, 15 + i, 10);
      const bundle = getSmallThingsBundle({ now, profile });
      const ids = bundle.daily.map(t => t.id);
      expect(new Set(ids).size).toBe(3);
      expect(ids.some(id => recent.flat().includes(id))).toBe(false);
      recent.push(ids);
      if (recent.length > 7) recent.shift();
      markSmallThingsShown(bundle.day, { profile });
      expect(getSmallThingsBundle({ now, profile }).daily.map(t => t.id)).toEqual(ids);
      if (previousWeek && bundle.weekKey !== previousWeek) {
        expect(now.getDay()).toBe(1);
        expect(bundle.weekly?.id).not.toBe(previousEvent);
      }
      previousWeek = bundle.weekKey;
      previousEvent = bundle.weekly!.id;
    }
    expect(loadSmallThingsState({ profile }).state.recentQueue).toHaveLength(60);
    const day = '2027-01-09';
    const id = pickDailySmallThings(day)[0].id;
    expect(pickDailySmallThings(day, { recentQueue: [{ id, day: '2027-01-02' }] })[0].id).not.toBe(id);
    expect(pickDailySmallThings(day, { recentQueue: [{ id, day: '2027-01-01' }] })[0].id).toBe(id);
  });

  it('未开启、暂停、写入失败、跨档案与跨日均不计完成，连点只结算一次', async () => {
    const store = companion.useCompanionStore();
    await store.refresh();
    const now = new Date(2027, 0, 2, 13);
    const input = { scope: 'daily' as const, id: getSmallThingsBundle({ now }).daily[0].id, now };
    expect((await completeSmallThing(input)).ok).toBe(false);
    expect(store.pending).toBeUndefined();
    await store.control('resume');
    await store.control('pause');
    expect((await completeSmallThing(input)).ok).toBe(false);
    await store.control('resume');
    expect((await completeSmallThing({ ...input, profile: 'other' })).ok).toBe(false);
    expect((await completeSmallThing({ ...input, localDayOverride: '2027-01-01' })).ok).toBe(false);
    vi.spyOn(companion, 'recordActivity').mockResolvedValueOnce(false);
    expect((await completeSmallThing(input)).ok).toBe(false);
    expect(store.state.activities).toEqual([]);
    expect(getRelationshipSummary().totalPoints).toBe(0);
    expect(getSmallThingsBundle({ now }).daily[0].completed).toBe(false);
    const results = await Promise.all([completeSmallThing(input), completeSmallThing(input)]);
    expect(results.filter(r => r.newlyCompleted)).toHaveLength(1);
    expect(store.state.activities).toHaveLength(1);
    expect(getRelationshipSummary().totalEvents).toBe(1);
    localStorage.removeItem('amadeus.smallthings.v1.' + contactProfile());
    expect(getSmallThingsBundle({ now }).daily[0].completed).toBe(true);
    await store.control('delete', results[0].activityId);
    expect((await completeSmallThing(input)).ok).toBe(false);
    expect(store.state.activities).toEqual([]);
    expect(getRelationshipSummary().totalEvents).toBe(1);
  });

  it('宿主快照的最近 32 项之外仍能认出真实完成，换档后不沿用旧完成状态', async () => {
    const now = new Date(2027, 0, 2, 13);
    const { daily, weekly, festival, weekKey, day } = getSmallThingsBundle({ now });
    const smallThingIds = ['smallthing-' + day + '-' + daily[0].id,
      'smallthing-weekly-' + weekKey + '-' + weekly!.id, 'smallthing-festival-' + festival!.festivalId];
    const requests: string[] = [];
    profilePort.value = async <T>(action: string) => {
      requests.push(action);
      return { revision: 91, days: { revision: 91 }, paused: false, closed: false, activities: [], smallThingIds } as T;
    };
    const store = companion.useCompanionStore();
    await store.refresh();
    const loaded = getSmallThingsBundle({ now });
    expect(loaded.daily.map(item => item.completed)).toEqual([true, false, false]);
    expect(loaded.weekly?.completed).toBe(true);
    expect(loaded.festival?.completed).toBe(true);
    expect(await completeSmallThing({ scope: 'daily', id: daily[0].id, now })).toMatchObject({
      ok: true, newlyCompleted: false, reason: 'already-completed',
    });
    expect(requests).not.toContain('settle');
    expect(getRelationshipSummary().totalEvents).toBe(0);
    bindQuotes('bob', 0);
    expect(getSmallThingsBundle({ now }).daily.every(item => !item.completed)).toBe(true);
  });
});
