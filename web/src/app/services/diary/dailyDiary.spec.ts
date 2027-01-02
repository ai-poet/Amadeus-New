// @vitest-environment happy-dom
import { beforeEach, describe, expect, it } from 'vitest';
import type { Activity } from '@/app/stores/companion';
import {
  DIARY_SCHEMA_VERSION,
  composeDiary,
  deleteDiary,
  editDiary,
  ensureRecentDiary,
  excludeDiaryDay,
  isDiaryDayExcluded,
  listDiaries,
  loadDiaries,
  resolveDiaryRememberedItems,
  saveDiary,
} from './dailyDiary';

describe('A3 轻日记 dailyDiary', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  const sampleActivities: Activity[] = [
    { id: 'a1', kind: 'focus', at: new Date(2027, 0, 1, 10, 0).getTime(), result: 1800, day: '2027-01-01' },
    { id: 'a2', kind: 'music', at: new Date(2027, 0, 1, 20, 0).getTime(), result: 240, day: '2027-01-01' },
    { id: 'a3', kind: 'pet', at: new Date(2027, 0, 1, 21, 0).getTime(), result: 2, day: '2027-01-01' },
  ];

  it('无活动时返回 null，绝不瞎编', () => {
    expect(composeDiary({ day: '2027-01-02', activities: sampleActivities })).toBeNull();
    expect(composeDiary({ day: '2027-01-02', activities: [] })).toBeNull();
  });

  it('有活动时生成 3–4 句第一人称轻日记，只写真实记录，不含监控词与内疚施压文案', () => {
    const entry = composeDiary({
      day: '2027-01-01',
      activities: sampleActivities,
      now: new Date(2027, 0, 1, 22, 0),
      seed: 42,
    });
    expect(entry).not.toBeNull();
    expect(entry!.lines.length).toBeGreaterThanOrEqual(3);
    expect(entry!.lines.length).toBeLessThanOrEqual(4);
    expect(entry!.lines[0]).toMatch(/^我/);
    expect(entry!.mood).toBe('proud');
    const joined = entry!.lines.join('');
    expect(joined).toContain('30 分钟');
    expect(joined).toContain('听');
    for (const bad of ['检测到', '记录到', '用户行为', '系统日志', '你忘了我', '断签', '不打卡', '好感']) {
      expect(joined).not.toContain(bad);
    }
  });

  it('支持按 profile 隔离存储、编辑、删除不复活与上限裁剪', () => {
    const entry = composeDiary({ day: '2027-01-01', activities: sampleActivities, now: new Date(2027, 0, 1, 22), seed: 1 })!;
    saveDiary(entry, { profile: 'alice' });
    expect(listDiaries({ profile: 'alice' })).toHaveLength(1);
    expect(listDiaries({ profile: 'bob' })).toHaveLength(0);

    const edited = editDiary('2027-01-01', ['我今天很开心。', '一起听完了喜欢的歌。', '明天继续。'], {
      profile: 'alice',
      now: () => 123456,
    });
    expect(edited?.editedAt).toBe(123456);
    expect(loadDiaries({ profile: 'alice' })[0].lines[0]).toBe('我今天很开心。');

    // 删除后不再出现，且 ensureRecentDiary 不会复活被删掉的那一天
    expect(deleteDiary('2027-01-01', { profile: 'alice' })).toBe(true);
    expect(listDiaries({ profile: 'alice' })).toHaveLength(0);

    const afterDelete = ensureRecentDiary({
      activities: sampleActivities,
      now: new Date(2027, 0, 2, 9, 0),
      profile: 'alice',
      enabled: true,
    });
    expect(afterDelete).toBeNull();
    expect(listDiaries({ profile: 'alice' })).toHaveLength(0);
  });

  it('开关关闭时不生成新日记；开启时每天最多生成一次', () => {
    const off = ensureRecentDiary({
      activities: sampleActivities,
      now: new Date(2027, 0, 2, 9, 0),
      profile: 'toggle-test',
      enabled: false,
    });
    expect(off).toBeNull();
    expect(listDiaries({ profile: 'toggle-test' })).toHaveLength(0);

    const on = ensureRecentDiary({
      activities: sampleActivities,
      now: new Date(2027, 0, 2, 9, 0),
      profile: 'toggle-test',
      enabled: true,
    });
    expect(on?.day).toBe('2027-01-01');
    expect(listDiaries({ profile: 'toggle-test' })).toHaveLength(1);

    // 同一天再次触发即使今天也有活动，也不会在当天生成第二篇
    const more = [
      ...sampleActivities,
      { id: 'a4', kind: 'pet' as const, at: new Date(2027, 0, 2, 11, 0).getTime(), result: 1, day: '2027-01-02' },
    ];
    ensureRecentDiary({
      activities: more,
      now: new Date(2027, 0, 2, 12, 0),
      profile: 'toggle-test',
      enabled: true,
    });
    expect(listDiaries({ profile: 'toggle-test' })).toHaveLength(1);
  });

  it('超过 400 天上限时按最新日期安全裁剪', () => {
    for (let i = 0; i < 405; i++) {
      const d = new Date(2026, 0, 1 + i);
      const day = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
      saveDiary(
        { day, lines: ['我今天记了一笔。', '一切顺利。', '晚安。'], mood: 'calm', generatedAt: d.getTime() },
        { profile: 'cap-test', maxDays: 400 },
      );
    }
    expect(listDiaries({ profile: 'cap-test' })).toHaveLength(400);
  });

  it('日记 2.0：支持 v1→v2 兼容读取不丢历史、内心活动、结构化标签与真实来源校验', () => {
    // 写入旧版 v1 存档（无 version / innerThoughts / tags / sourceActivityIds）
    localStorage.setItem(
      'amadeus.diary.entries.v1.v1-user',
      JSON.stringify([
        {
          day: '2026-12-30',
          lines: ['我今天安静专注了 25 分钟。', '节奏很稳。', '晚安。'],
          mood: 'proud',
          highlight: '一起专注了 25 分钟',
          generatedAt: new Date(2026, 11, 30, 21, 0).getTime(),
        },
      ]),
    );
    const loadedV1 = loadDiaries({ profile: 'v1-user' });
    expect(loadedV1).toHaveLength(1);
    expect(loadedV1[0].version).toBe(DIARY_SCHEMA_VERSION);
    expect(loadedV1[0].day).toBe('2026-12-30');
    expect(loadedV1[0].innerThoughts).toEqual([]);
    expect(loadedV1[0].tags).toEqual([]);
    expect(loadedV1[0].sourceActivityIds).toEqual([]);

    // 写入一篇新的 v2 日记后，旧历史不会丢失
    const v2 = composeDiary({
      day: '2027-01-01',
      activities: sampleActivities,
      now: new Date(2027, 0, 1, 22, 0),
      seed: 7,
    })!;
    expect(v2.version).toBe(2);
    expect(v2.innerThoughts!.length).toBeGreaterThanOrEqual(1);
    expect(v2.innerThoughts!.length).toBeLessThanOrEqual(2);
    expect(v2.tags!.some((t) => t.type === 'event')).toBe(true);
    expect(v2.tags!.some((t) => t.type === 'person')).toBe(true);
    expect(v2.tags!.some((t) => t.type === 'concept')).toBe(true);
    expect(v2.sourceActivityIds).toEqual(['a1', 'a2', 'a3']);

    // 「她今天记住了什么」只列出真实存在的活动，过滤伪造/不存在的 ID，不暴露原串
    const remembered = resolveDiaryRememberedItems(
      { day: '2027-01-01', sourceActivityIds: ['a1', 'fake-id-999', 'a2'] },
      sampleActivities, +new Date(2027, 0, 1, 22),
    );
    expect(remembered.map((r) => r.activityId)).toEqual(['a1', 'a2']);
    expect(remembered.map((r) => r.label).join(' ')).toContain('30 分钟');
    expect(remembered.map((r) => r.label).join(' ')).not.toContain('fake-id-999');

    saveDiary(v2, { profile: 'v1-user' });
    expect(loadDiaries({ profile: 'v1-user' }).map((d) => d.day)).toEqual(['2027-01-01', '2026-12-30']);
  });

  it('真实来源须发生在生成前、日期相同且只记一次，禁止插入虚构来源或跨日挪用', () => {
    const opts = { profile: 'sources' };
    const now = new Date(2027, 0, 1, 20, 30);
    const activities = [...sampleActivities, sampleActivities[0],
      { ...sampleActivities[0], day: '2026-12-31', id: 'previous', at: +new Date(2026, 11, 31, 10) },
      { ...sampleActivities[0], id: 'bad/id' }, { ...sampleActivities[0], id: 'empty', result: 0 }];
    const entry = composeDiary({ activities, day: '2027-01-01', now })!;
    expect(entry.sourceActivityIds).toEqual(['a1', 'a2']);
    const extra = { ...entry, sourceActivityIds: ['a1', 'a2', 'previous', 'a3', 'made-up'] };
    expect(resolveDiaryRememberedItems(extra, activities).map(a => a.activityId)).toEqual(['a1', 'a2']);
    expect(saveDiary(extra, opts)).toBeNull();
    expect(saveDiary({ ...entry, day: '2027-01-02' }, opts)).toBeNull();
    expect(saveDiary(entry, opts)).toMatchObject({ sourceActivityIds: ['a1', 'a2'] });
    entry.sourceActivityIds!.push('made-up');
    expect(saveDiary(entry, opts)).toBeNull();
    expect(loadDiaries(opts)[0].sourceActivityIds).toEqual(['a1', 'a2']);
  });

  it('支持「今日不记」排除某一天（事前/事后均生效且绝不复活）', () => {
    expect(excludeDiaryDay('2027-01-01', { profile: 'excl' })).toBe(true);
    expect(isDiaryDayExcluded('2027-01-01', { profile: 'excl' })).toBe(true);

    // 即使有真实活动，ensureRecentDiary 与 saveDiary 均不会重建被排除的日子
    const res = ensureRecentDiary({
      activities: sampleActivities,
      now: new Date(2027, 0, 1, 21, 0),
      profile: 'excl',
      enabled: true,
    });
    expect(res).toBeNull();
    expect(loadDiaries({ profile: 'excl' })).toHaveLength(0);
  });
});

it('三晚日记只计已发生的活动，删除、回拨、暂停和换号不重建', () => {
  localStorage.clear();
  const activities: Activity[] = [1, 2, 3].map(day => ({
    id: String(day), day: '2027-01-0' + day, kind: 'pet', result: 1,
    at: +new Date(2027, 0, day, 19),
  }));
  const run = (day: number, hour: number, enabled = true) => ensureRecentDiary({
    profile: 'a', now: new Date(2027, 0, day, hour), activities, enabled,
  });
  expect(run(1, 18)).toBeNull();
  expect(run(1, 21, false)).toBeNull();
  for (const day of [1, 2, 3]) expect(run(day, 21)?.day).toBe('2027-01-0' + day);
  expect(loadDiaries({ profile: 'a' })).toHaveLength(3);
  expect(deleteDiary('2027-01-02', { profile: 'a' })).toBe(true);
  run(2, 21);
  run(4, 9);
  expect(loadDiaries({ profile: 'a' }).map(d => d.day)).toEqual(['2027-01-03', '2027-01-01']);
  expect(loadDiaries({ profile: 'b' })).toEqual([]);
});
