// @vitest-environment happy-dom
import { beforeEach, describe, expect, it } from 'vitest';
import type { Activity } from '@/app/stores/companion';
import type { DailyDiaryEntry } from './dailyDiary';
import {
  buildTimeline,
  clearHiddenTimelineIds,
  groupTimelineByDay,
  hideTimelineItem,
  loadHiddenTimelineIds,
} from './memoryBook';

describe('A3 回忆册时间线 memoryBook', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  const activities: Activity[] = [
    { id: 'act-1', kind: 'focus', at: new Date(2026, 11, 20, 10, 0).getTime(), result: 1500, day: '2026-12-20' },
    { id: 'act-2', kind: 'answered', at: new Date(2026, 11, 20, 18, 0).getTime(), result: 1, day: '2026-12-20' },
    { id: 'act-3', kind: 'music', at: new Date(2027, 0, 2, 15, 0).getTime(), result: 300, day: '2027-01-02' },
  ];

  const diaries: DailyDiaryEntry[] = [
    {
      day: '2027-01-02',
      lines: ['我今天陪你听了一段歌。', '节奏挺舒服的。', '晚安。'],
      mood: 'happy',
      generatedAt: new Date(2027, 0, 2, 21, 0).getTime(),
    },
  ];

  it('按天分组整合活动、轻日记与可推导里程碑，跳过中间空白天也不清零', () => {
    const items = buildTimeline({
      activities,
      diaries,
      now: new Date(2027, 0, 2, 22, 0),
    });

    const ids = items.map((i) => i.id);
    expect(ids).toContain('diary:2027-01-02');
    expect(ids).toContain('activity:act-1');
    expect(ids).toContain('milestone:first-call');
    expect(ids).toContain('milestone:first-focus');
    expect(ids).toContain('milestone:first-music');
    // 2026-12-20 至 2027-01-02 共 14 天，中间空了十几天仍保留认识第 7 天里程碑
    expect(ids).toContain('milestone:day-7');
    expect(ids).not.toContain('milestone:day-30');

    const groups = groupTimelineByDay(items);
    expect(groups[0].day).toBe('2027-01-02');
    expect(groups[groups.length - 1].day).toBe('2026-12-20');
  });

  it('隐藏单条后绝不复活，且支持 limit 限制与清空隐藏记录', () => {
    hideTimelineItem('milestone:first-call', 'alice');
    const hidden = loadHiddenTimelineIds('alice');
    expect(hidden.has('milestone:first-call')).toBe(true);

    const items = buildTimeline({
      activities,
      diaries,
      now: new Date(2027, 0, 2, 22, 0),
      hiddenIds: hidden,
    });
    expect(items.some((i) => i.id === 'milestone:first-call')).toBe(false);

    const limited = buildTimeline({
      activities,
      diaries,
      now: new Date(2027, 0, 2, 22, 0),
      limit: 2,
    });
    expect(limited).toHaveLength(2);

    clearHiddenTimelineIds('alice');
    expect(loadHiddenTimelineIds('alice').size).toBe(0);
  });

  it('日记 2.0 在时间线中携带结构化标签与真实来源摘要，不编造不存在的来源', () => {
    const v2Diaries: DailyDiaryEntry[] = [
      {
        version: 2,
        day: '2027-01-02',
        lines: ['我今天陪你听了一段歌。', '心情很轻松。', '晚安。'],
        innerThoughts: ['有旋律的时候空气都柔和了。'],
        tags: [
          { type: 'event', label: '一起听歌' },
          { type: 'concept', label: '旋律时光' },
        ],
        sourceActivityIds: ['act-3', 'ghost-act-id'],
        mood: 'happy',
        generatedAt: new Date(2027, 0, 2, 21, 0).getTime(),
      },
    ];
    const items = buildTimeline({
      activities,
      diaries: v2Diaries,
      now: new Date(2027, 0, 2, 22, 0),
    });
    const diaryItem = items.find((i) => i.id === 'diary:2027-01-02');
    expect(diaryItem?.tags).toHaveLength(2);
    expect(diaryItem?.remembered).toEqual(['一起听歌 5 分钟']);
  });
});
