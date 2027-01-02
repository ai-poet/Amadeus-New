// @vitest-environment happy-dom
import { beforeEach, describe, expect, it } from 'vitest';
import { bindQuotes, contactProfile } from '@/app/platform/quoteProjection';
import { setPrefs } from '@/app/platform/prefs';
import { excludeDiaryDay, loadDiaries } from './dailyDiary';
import { hideTimelineItem } from './timelineVisibility';
import type { DailyDiaryEntry } from './dailyDiary';
import { loadPromises, type PromiseItem } from '@/app/services/notebook/promiseBook';
import type { Activity } from '@/app/stores/companion';
import {
  dismissMemoryCallback,
  loadMemoryCallbackState,
  markMemoryCallbackShown,
  selectMemoryCallback,
} from './memoryCallback';

describe('记忆回扣 memoryCallback', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  const makeActivity = (id: string, day: string, hour = 14): Activity => {
    const [y, m, d] = day.split('-').map(Number);
    return {
      id,
      kind: 'focus',
      at: new Date(y, m - 1, d, hour, 0).getTime(),
      result: 1500,
      day,
    };
  };

  const makeDiary = (day: string): DailyDiaryEntry => {
    const [y, m, d] = day.split('-').map(Number);
    return {
      version: 2,
      sourceActivityIds: ['a-3d'],
      day,
      lines: ['我今天安静陪你专注了 25 分钟。', '节奏挺稳的。', '晚安。'],
      mood: 'proud',
      highlight: '一起专注了 25 分钟',
      generatedAt: new Date(y, m - 1, d, 21, 0).getTime(),
    };
  };

  const makePromise = (id: string, text: string, createdAt: number, done = false): PromiseItem => ({
    id,
    kind: 'userPromise',
    text,
    done,
    createdAt,
    doneAt: done ? createdAt + 3600_000 : null,
    askedAt: null,
    confirmation: 'confirmed',
    source: 'manual',
  });

  it('无真实来源时返回 null，绝不编造记忆', () => {
    const cb = selectMemoryCallback({
      diaries: [],
      activities: [],
      promises: [],
      now: new Date(2027, 0, 5, 10, 0),
      profile: 'empty',
    });
    expect(cb).toBeNull();
  });

  it('严格遵守 1–3 天本地日窗口（0 天、4 天及未来均不入选，1/2/3 天精确入选）', () => {
    const now = new Date(2027, 0, 10, 10, 0); // 2027-01-10

    // 0 天前（今天）不入选
    expect(
      selectMemoryCallback({
        activities: [makeActivity('a-today', '2027-01-10', 8)],
        now,
        profile: 'win',
      }),
    ).toBeNull();

    // 4 天前（2027-01-06）不入选
    expect(
      selectMemoryCallback({
        activities: [makeActivity('a-4d', '2027-01-06', 12)],
        now,
        profile: 'win',
      }),
    ).toBeNull();

    // 未来日期（2027-01-11）不入选
    expect(
      selectMemoryCallback({
        activities: [makeActivity('a-future', '2027-01-11', 12)],
        now,
        profile: 'win',
      }),
    ).toBeNull();

    // 恰好 1 天前（2027-01-09）入选
    const d1 = selectMemoryCallback({
      activities: [makeActivity('a-1d', '2027-01-09', 15)],
      now,
      profile: 'win',
    });
    expect(d1?.sourceId).toBe('activity:a-1d');
    expect(d1?.daysAgo).toBe(1);
    expect(d1?.sourceDay).toBe('2027-01-09');
    expect(d1?.text).toContain('昨天');

    // 恰好 3 天前（2027-01-07）入选
    const d3 = selectMemoryCallback({
      diaries: [makeDiary('2027-01-07')],
      activities: [makeActivity('a-3d', '2027-01-07')],
      now,
      profile: 'win',
    });
    expect(d3?.sourceId).toBe('diary:2027-01-07');
    expect(d3?.daysAgo).toBe(3);
    expect(d3?.sourceLabel).toBe('她的轻日记');
    expect(d3?.sourceSummary).toContain('25 分钟');
  });

  it('只引用真实承诺/日记/活动，支持去重、冷却与已读关闭永不复活', () => {
    const p1 = makePromise('p-1', '整理物理笔记', new Date(2027, 0, 8, 10, 0).getTime(), true);
    const act1 = makeActivity('act-1', '2027-01-09', 11);
    const day10 = new Date(2027, 0, 10, 10, 0);

    // 承诺优先级高于活动，必须携带可核对 sourceId 与摘要
    const first = selectMemoryCallback({
      promises: [p1],
      activities: [act1],
      now: day10,
      profile: 'u1',
    });
    expect(first?.sourceId).toBe('promise:p-1');
    expect(first?.sourceType).toBe('promise');
    expect(first?.sourceSummary).toContain('整理物理笔记');

    // 标记已读/关闭后立即消失，且进入 3 天冷却期（10/11/12 号都不再打扰）
    expect(dismissMemoryCallback(first!.sourceId, { now: day10, profile: 'u1' })).toBe(true);
    expect(
      selectMemoryCallback({ promises: [p1], activities: [act1], now: day10, profile: 'u1' }),
    ).toBeNull();
    expect(
      selectMemoryCallback({
        promises: [p1],
        activities: [act1],
        now: new Date(2027, 0, 12, 10, 0),
        profile: 'u1',
      }),
    ).toBeNull();

    // 3 天冷却结束（13 号），新的 1–3 天内来源可以展示，但已关闭的 p-1 绝不复活
    const act2 = makeActivity('act-2', '2027-01-12', 11);
    const afterCooldown = selectMemoryCallback({
      promises: [p1],
      activities: [act1, act2],
      now: new Date(2027, 0, 13, 10, 0),
      profile: 'u1',
    });
    expect(afterCooldown?.sourceId).toBe('activity:act-2');

    // 跨天同来源去重：act-2 在 13 号展示过，14 号不再重复展示同一个 act-2
    markMemoryCallbackShown('activity:act-2', { now: new Date(2027, 0, 13, 10, 0), profile: 'u1' });
    expect(
      selectMemoryCallback({
        activities: [act2],
        now: new Date(2027, 0, 14, 10, 0),
        profile: 'u1',
      }),
    ).toBeNull();
  });

  it('前天的回扣绑定真实来源，同日稳定，次日不从日记重复引用，隐藏和删除立即生效', () => {
    const now = new Date(2027, 0, 10, 10);
    const day = '2027-01-08';
    const activity = makeActivity('a-3d', day);
    const diary = makeDiary(day);
    const profile = 'checked';
    const opts = { profile, now };
    const source = { ...opts, diaries: [diary], activities: [activity] };
    expect(selectMemoryCallback({ ...opts, diaries: [diary] })).toBeNull();
    expect(selectMemoryCallback({ ...opts, diaries: [{ ...diary, sourceActivityIds: [] }] })).toBeNull();
    expect(selectMemoryCallback({ ...source, activities: [makeActivity('a-3d', '2027-01-06')] })).toBeNull();
    expect(selectMemoryCallback(source)).toMatchObject({ sourceId: 'diary:' + day, daysAgo: 2 });
    expect(markMemoryCallbackShown('diary:' + day, opts)).toBe(true);
    expect(markMemoryCallbackShown('activity:a-3d', opts)).toBe(false);
    const newer = makePromise('new', '买一支铅笔', +new Date(2027, 0, 9, 10));
    expect(selectMemoryCallback({ ...source, promises: [newer] })?.sourceId).toBe('diary:' + day);
    expect(selectMemoryCallback({ ...source, now: new Date(2027, 0, 11, 12) })).toBeNull();
    expect(hideTimelineItem('activity:a-3d', profile)).toBe(true);
    expect(selectMemoryCallback(source)).toBeNull();
    expect(excludeDiaryDay(day, { profile: 'deleted' })).toBe(true);
    expect(selectMemoryCallback({ ...source, profile: 'deleted' })).toBeNull();
  });

  it('承诺须已确认且时间可信，过滤存储路径，聊天来源只展示时间和类型，已读后再完成不复活', () => {
    const opts = { profile: 'promises', now: new Date(2027, 0, 10, 10) };
    const manual = makePromise('confirmed', '整理笔记', +new Date(2027, 0, 8, 9));
    const pending = { ...manual, confirmation: 'proposed' as const };
    for (const promise of [
      pending, { ...manual, done: true, doneAt: null }, { ...manual, done: true, doneAt: manual.createdAt - 1 },
      { ...manual, text: '请查看/home/user/private/a' }, { ...manual, text: 'amadeus.diary.entries.v1.test' },
    ]) expect(selectMemoryCallback({ ...opts, promises: [promise] })).toBeNull();
    const chat = { ...manual, source: 'chat' as const, text: '只留在原小本本的聊天原句' };
    const cb = selectMemoryCallback({ ...opts, promises: [chat] })!;
    expect(cb.text).toContain('前天');
    expect(cb.sourceSummary).toContain('09:00');
    expect(JSON.stringify(cb)).not.toContain(chat.text);
    expect(dismissMemoryCallback(cb.sourceId, opts)).toBe(true);
    expect(JSON.stringify(loadMemoryCallbackState(opts))).not.toContain(chat.text);
    expect(selectMemoryCallback({
      ...opts, now: new Date(2027, 0, 21),
      promises: [{ ...chat, done: true, doneAt: +new Date(2027, 0, 20, 9) }],
    })).toBeNull();
  });

  it('小本本来源损坏时不能把未知来源按手写内容公开', () => {
    const opts = { profile: 'damaged-source', now: new Date(2027, 0, 10, 10) };
    const item = makePromise('p1', '只应留在原小本本的原句', +new Date(2027, 0, 9, 14));
    const key = 'amadeus.notebook.promises.v1.' + opts.profile;
    for (const patch of [{ source: undefined }, { source: 'invalid' }, { kind: 'unknown' }, { id: 'folder/invalid' }]) {
      localStorage.setItem(key, JSON.stringify([{ ...item, ...patch }]));
      const promises = loadPromises({ profile: opts.profile });
      expect(selectMemoryCallback({ ...opts, promises })).toBeNull();
    }
  });

  it('新版日记丢失版本或迁移标志异常时不能冒充无来源的旧日记', () => {
    const opts = { profile: 'broken-version', now: new Date(2027, 0, 10) };
    const key = 'amadeus.diary.entries.v1.' + opts.profile;
    const diary = { ...makeDiary('2027-01-09'), innerThoughts: ['我很开心。'], sourceActivityIds: [] };
    for (const patch of [{ version: undefined }, { version: 1 }, { migratedFromV1: true }]) {
      localStorage.setItem(key, JSON.stringify([{ ...diary, ...patch }]));
      const diaries = loadDiaries(opts);
      expect(diaries[0].lines).toEqual(diary.lines);
      expect(selectMemoryCallback({ ...opts, diaries })).toBeNull();
    }
  });

  it('状态自相矛盾的承诺和包含短来源 ID 的正文都不展示', () => {
    const opts = { profile: 'invalid-promise', now: new Date(2027, 0, 10) };
    const item = makePromise('p1', '整理笔记', +new Date(2027, 0, 9, 14));
    const pick = (patch: Partial<PromiseItem>) => selectMemoryCallback({ ...opts, promises: [{ ...item, ...patch }] });
    expect(pick({ text: '整理 p10' })?.sourceType).toBe('promise');
    expect(pick({ text: '查看 p1。' })).toBeNull();
    expect(pick({ doneAt: item.createdAt })).toBeNull();
  });

  it('回扣不展示相对路径、内部标识或编辑时写入的活动原始 ID', () => {
    const opts = { profile: 'private', now: new Date(2027, 0, 10, 10) };
    const day = '2027-01-09';
    const item = makePromise('p-private', '普通手写承诺', +new Date(2027, 0, 9, 14));
    for (const text of ['看一下 memories/notes.md', '打开 ..\\private.txt', '核对 activity:pet-1', '查看 p-private']) {
      expect(selectMemoryCallback({ ...opts, promises: [{ ...item, text }] })).toBeNull();
    }
    const diary = { ...makeDiary(day), lines: ['来源为 a-3d。'] };
    const cb = selectMemoryCallback({ ...opts, diaries: [diary], activities: [makeActivity('a-3d', day)] });
    expect(cb?.sourceType).toBe('activity');
    expect(cb?.text).not.toContain('a-3d');
  });

  it('损坏的已读键不能绕过去重', () => {
    const opts = { profile: 'broken-ack', now: new Date(2027, 0, 10) };
    const key = 'amadeus.memorycallback.v1.' + opts.profile;
    const state = loadMemoryCallbackState(opts);
    localStorage.setItem(key, JSON.stringify({
      ...state, dismissedIds: ['activity:'], lastAckDay: '2027-01-03', lastAckAt: +new Date(2027, 0, 3),
    }));
    expect(selectMemoryCallback({ ...opts, activities: [makeActivity('a', '2027-01-09')] })).toBeNull();
  });

  it('切账号和角色隔离，关闭回扣、损坏字段和未绑定时不展示', () => {
    const input = { now: new Date(2027, 0, 10), activities: [makeActivity('a', '2027-01-09')] };
    try {
      bindQuotes('alice/agent-a', 0);
      const profile = contactProfile();
      expect(dismissMemoryCallback('activity:a', input)).toBe(true);
      for (const key of ['alice/agent-b', 'bob/agent-a']) {
        bindQuotes(key, 0);
        expect(selectMemoryCallback(input)?.sourceId).toBe('activity:a');
      }
      setPrefs({ memoryCallback: false });
      expect(selectMemoryCallback(input)).toBeNull();
      setPrefs({ memoryCallback: true });
      bindQuotes('alice/agent-a', 0);
      expect(contactProfile()).toBe(profile);
      expect(selectMemoryCallback(input)).toBeNull();
      const state = loadMemoryCallbackState();
      localStorage.setItem('amadeus.memorycallback.v1.' + profile, JSON.stringify({ ...state, dismissedIds: [null] }));
      expect(loadMemoryCallbackState().blocked).toBe(true);
      expect(selectMemoryCallback(input)).toBeNull();
    } finally {
      setPrefs({ memoryCallback: true });
      bindQuotes('', 0);
    }
    expect(selectMemoryCallback(input)).toBeNull();
  });

  it('按 profile 严格隔离；存储损坏时安全阻断绝不生成假内容', () => {
    const act = makeActivity('a1', '2027-01-09', 14);
    const now = new Date(2027, 0, 10, 10, 0);

    dismissMemoryCallback('activity:a1', { now, profile: 'alice' });
    expect(selectMemoryCallback({ activities: [act], now, profile: 'alice' })).toBeNull();
    expect(selectMemoryCallback({ activities: [act], now, profile: 'bob' })?.sourceId).toBe('activity:a1');

    // 损坏数据不崩溃也不生成假内容
    localStorage.setItem('amadeus.memorycallback.v1.corrupt', '{bad-json');
    expect(loadMemoryCallbackState({ profile: 'corrupt' }).blocked).toBe(true);
    expect(selectMemoryCallback({ activities: [act], now, profile: 'corrupt' })).toBeNull();
  });
});
