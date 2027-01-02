// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { getSmallThingsBundle } from '@/app/services/companion/smallThings';
import { setPrefs } from '@/app/platform/prefs';
import { getRelationshipSummary } from '@/app/services/relationship/relationship';
import type { PromiseItem } from '@/app/services/notebook/promiseBook';
import type { Activity } from '@/app/stores/companion';
import {
  clearAllDiaries, composeDiary, deleteDiary, editDiary, ensureRecentDiary, isDiaryDayExcluded,
  listDiaries, resolveDiaryRememberedItems, saveDiary,
} from './dailyDiary';
import { buildDailyGazette } from './dailyGazette';
import { buildTimeline, hideTimelineItem, loadHiddenTimelineIds } from './memoryBook';
import { markMemoryCallbackShown, selectMemoryCallback } from './memoryCallback';

const profile = 'journal-test';
const day = '2027-01-01';
const at = +new Date(2027, 0, 1, 15);
const now = new Date(2027, 0, 2, 9);
const real: Activity = { id: 'music-1', day, at, result: 180, kind: 'music' };
const entry = composeDiary({ day, now: at, activities: [real] })!;
const input = { profile, now, activities: [real], diaries: [entry] };
const entriesKey = 'amadeus.diary.entries.v1.' + profile;
const deletedKey = 'amadeus.diary.deleted.v1.' + profile;

describe('日记、回忆册与回扣共享真实来源与移除状态', () => {
  beforeEach(() => localStorage.clear());
  afterEach(() => setPrefs({ diary: true, memoryCallback: true }));

  it('回拨后补写的日期在 400 天保留范围外，不应报告已保存、消耗生成机会或加分', () => {
    const newer = Array.from({ length: 400 }, (_, i) => {
      const day = new Date(Date.UTC(2027, 0, 2 + i)).toISOString().slice(0, 10);
      return { day, lines: ['我记下了这一天。'], mood: 'calm', generatedAt: +new Date(day + 'T20:00:00') };
    });
    localStorage.setItem(entriesKey, JSON.stringify(newer));
    expect(ensureRecentDiary(input)).toBeNull();
    expect(getRelationshipSummary({ profile }).totalEvents).toBe(0);
    expect(localStorage.getItem('amadeus.diary.checked.v1.' + profile)).toBeNull();
    expect(listDiaries({ profile }).map(d => d.day)).toEqual(newer.map(d => d.day).reverse());
  });

  it('来源超过 64 条不截断，混合活动仍保留概念，未来、重复和无效记录不计入', () => {
    const activities = Array.from({ length: 72 }, (_, i): Activity => ({
      ...real, id: 'a-' + i, kind: (['focus', 'music', 'pet', 'egg', 'missed', 'answered', 'video', 'outfit'] as const)[i % 8],
    }));
    const mixed = [...activities, activities[0], { ...real, id: ' ' }, { ...real, at: at + 1 }, { ...real, result: 0 }];
    const diary = saveDiary(composeDiary({ day, now: at, activities: mixed })!, { profile })!;
    expect(diary.sourceActivityIds).toEqual(activities.map(a => a.id));
    expect(resolveDiaryRememberedItems(diary, mixed)).toHaveLength(activities.length);
    expect(diary.tags?.map(t => t.type)).toEqual(expect.arrayContaining(['event', 'person', 'concept']));
    expect(diary.lines[0]).toMatch(/^我/);
    expect(composeDiary({ day, now: at - 1, activities: [real] })).toBeNull();
    expect(composeDiary({ day: '2027-02-30', activities, now })).toBeNull();
  });

  it('小事标记、周事件和节日纪念各自核对，不虚构听歌、棋局或彩蛋', () => {
    const bundle = getSmallThingsBundle({ now: at, profile });
    const ids = [...bundle.daily.map(t => 'smallthing-' + day + '-' + t.id),
      'smallthing-weekly-' + bundle.weekKey + '-' + bundle.weekly!.id,
      'smallthing-festival-' + bundle.festival!.festivalId];
    const activities = ids.map((id): Activity => ({ ...real, id, kind: 'egg', result: 1 }));
    const diary = composeDiary({ activities, day, now })!;
    const labels = resolveDiaryRememberedItems(diary, activities).map(i => i.label).join(' ');
    expect(labels).toContain(bundle.daily[0].title);
    expect(labels).toContain(bundle.weekly!.title);
    expect(labels).toContain(bundle.festival!.title);
    expect(diary.tags?.filter(t => t.type === 'event').map(t => t.label)).toEqual(['每日小事', '本周小事件', '节日纪念']);
    const text = buildDailyGazette({ activities, day, now: +now })!.bullets.join(' ');
    expect(text).toContain('3 件');
    expect(text).toContain('本周小事件');
    expect(text).toContain('节日纪念');
    expect(text).not.toMatch(/5 件|彩蛋|听了|离线小游戏/);
    expect(buildTimeline({ activities, diaries: [], now }).some(i => i.id === 'milestone:first-egg')).toBe(false);
  });

  it.each(['diary:' + day, 'activity:' + real.id])('隐藏 %s 后不再显示、重建或透过回扣复述', id => {
    saveDiary(entry, { profile });
    expect(selectMemoryCallback(input)?.sourceType).toBe('diary');
    expect(hideTimelineItem(id, profile)).toBe(true);
    expect(listDiaries({ profile })).toEqual([]);
    expect(ensureRecentDiary(input)).toBeNull();
    expect(selectMemoryCallback(input)).toBeNull();
    const timeline = buildTimeline({ ...input, hiddenIds: loadHiddenTimelineIds(profile) });
    expect(timeline.some(i => i.kind === 'diary')).toBe(false);
    expect(selectMemoryCallback({ ...input, profile: 'other' })?.sourceType).toBe('diary');
  });

  it.each(['delete', 'clear', 'excluded'])('%s 后同日活动不可绕过删除集合，即使仍持有旧日记对象', action => {
    saveDiary(entry, { profile });
    if (action === 'delete') expect(deleteDiary(day, { profile })).toBe(true);
    if (action === 'clear') expect(clearAllDiaries({ profile })).toBe(true);
    if (action === 'excluded') saveDiary({ ...entry, excluded: true }, { profile });
    expect(isDiaryDayExcluded(day, { profile })).toBe(true);
    expect(saveDiary(entry, { profile })).toBeNull();
    expect(ensureRecentDiary(input)).toBeNull();
    expect(selectMemoryCallback(input)).toBeNull();
    expect(selectMemoryCallback({ ...input, diaries: [] })).toBeNull();
  });

  it('旧存档同日 excluded 优先，重写其他日期时保留排除状态，并且不覆盖受损存档', () => {
    localStorage.setItem(entriesKey, JSON.stringify([entry, { day, excluded: true }]));
    expect(listDiaries({ profile })).toEqual([]);
    expect(selectMemoryCallback(input)).toBeNull();
    const legacy = { day: '2026-12-31', mood: entry.mood, lines: ['我记下了年末的心情。'], generatedAt: at - 86400000 };
    expect(saveDiary(legacy, { profile })).toMatchObject({ version: 2, sourceActivityIds: [] });
    expect(JSON.parse(localStorage.getItem(deletedKey)!)).toEqual([day]);
    expect(selectMemoryCallback({ profile, now, diaries: listDiaries({ profile }) })?.sourceSummary).toBe(legacy.lines[0]);
    const before = localStorage.getItem(entriesKey);
    localStorage.setItem(deletedKey, '{');
    expect(ensureRecentDiary(input)).toBeNull();
    expect(selectMemoryCallback(input)).toBeNull();
    expect(localStorage.getItem(entriesKey)).toBe(before);
    expect(localStorage.getItem(deletedKey)).toBe('{');
  });

  it('编辑后不引用旧摘要，v2 缺少关联、关联活动时间不符或已撤销时不能引用日记', () => {
    saveDiary(entry, { profile });
    const edited = editDiary(day, ['我改写了这一页。'], { profile, now: () => at + 60_000 })!;
    expect(edited.highlight).toBeUndefined();
    expect(selectMemoryCallback({ ...input, diaries: [edited] })?.sourceSummary).toBe(edited.lines[0]);
    expect(selectMemoryCallback({ ...input, activities: [] })).toBeNull();
    expect(selectMemoryCallback({ ...input, diaries: [{ ...entry, sourceActivityIds: [] }], activities: [] })).toBeNull();
    expect(selectMemoryCallback({ ...input, activities: [{ ...real, at: at + 1 }] })?.sourceType).toBe('activity');
    expect(selectMemoryCallback({ ...input, diaries: [{ ...entry, excluded: true }] })).toBeNull();
    expect(selectMemoryCallback({ ...input, activities: [], diaries: [{ ...edited, version: 1, generatedAt: 0 }] })).toBeNull();
  });

  it('不展示聊天原句、敏感内容、未确认或时间不成立的承诺，不为未绑定主体写入', () => {
    const promise: PromiseItem = { id: 'reminder', kind: 'userPromise', text: '整理笔记', source: 'chat',
      confirmation: 'confirmed', done: false, createdAt: at, askedAt: null };
    const pick = (patch: Partial<PromiseItem>) => selectMemoryCallback({ profile, now, promises: [{ ...promise, ...patch }] });
    expect(pick({})?.sourceId).toBe('promise:reminder');
    expect(JSON.stringify(pick({}))).not.toContain(promise.text);
    expect(pick({ done: true })).toBeNull();
    expect(pick({ done: true, doneAt: at - 1 })).toBeNull();
    expect(pick({ confirmation: 'proposed' })).toBeNull();
    expect(pick({ source: 'manual', text: '验证码 123456' })).toBeNull();
    expect(pick({ source: 'manual', text: '/home/test/private' })).toBeNull();
    expect(saveDiary(entry, { profile: '' })).toBeNull();
    expect(ensureRecentDiary({ ...input, profile: '' })).toBeNull();
    expect(selectMemoryCallback({ ...input, profile: '' })).toBeNull();
    expect(localStorage.length).toBe(0);
  });

  it('当天锁定一个来源，隐藏后不补推，第二天不可透过关联日记重放，关闭开关立即生效', () => {
    const source = 'activity:' + real.id;
    expect(markMemoryCallbackShown(source, input)).toBe(true);
    expect(markMemoryCallbackShown('diary:' + day, input)).toBe(false);
    expect(selectMemoryCallback(input)?.sourceId).toBe(source);
    expect(selectMemoryCallback({ ...input, hiddenIds: new Set([source]) })).toBeNull();
    expect(selectMemoryCallback({ ...input, now: new Date(2027, 0, 3, 9) })).toBeNull();
    setPrefs({ memoryCallback: false });
    expect(selectMemoryCallback(input)).toBeNull();
  });
});
