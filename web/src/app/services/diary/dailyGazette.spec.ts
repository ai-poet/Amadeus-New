import { describe, expect, it } from 'vitest';
import type { Activity } from '@/app/stores/companion';
import { buildDailyGazette } from './dailyGazette';

describe('C3 我们的小日报 dailyGazette', () => {
  it('无活动时返回 null，不写任何额外存储', () => {
    expect(buildDailyGazette({ day: '2027-01-02', activities: [] })).toBeNull();
    const otherDay: Activity[] = [
      { id: 'x1', kind: 'focus', at: 1000, result: 900, day: '2027-01-01' },
    ];
    expect(buildDailyGazette({ day: '2027-01-02', activities: otherDay })).toBeNull();
  });

  it('有活动时生成 2–4 行纯文字摘要，只读现有数据且无好感/金币文案', () => {
    const acts: Activity[] = [
      { id: 'a1', kind: 'focus', at: 1000, result: 1500, day: '2027-01-02' },
      { id: 'a2', kind: 'music', at: 2000, result: 180, day: '2027-01-02' },
      { id: 'a3', kind: 'pet', at: 3000, result: 2, day: '2027-01-02' },
    ];
    const res = buildDailyGazette({ day: '2027-01-02', activities: acts });
    expect(res).not.toBeNull();
    expect(res!.bullets.length).toBeGreaterThanOrEqual(2);
    expect(res!.bullets.length).toBeLessThanOrEqual(4);
    expect(res!.activityIds).toEqual(['a1', 'a2', 'a3']);
    const text = [res!.headline, ...res!.bullets].join('');
    expect(text).toContain('25 分钟');
    expect(text).toContain('3 分钟');
    for (const bad of ['金币', '好感', '等级', '买房', '断签']) {
      expect(text).not.toContain(bad);
    }
  });

  it('只有 1 条活动时仍补齐为 2 行，多于 4 类活动时封顶 4 行', () => {
    const single = buildDailyGazette({
      day: '2027-01-02',
      activities: [{ id: 's1', kind: 'outfit', at: 1000, result: 1, day: '2027-01-02' }],
    });
    expect(single?.bullets).toHaveLength(2);

    const many: Activity[] = [
      { id: '1', kind: 'focus', at: 1, result: 600, day: '2027-01-02' },
      { id: '2', kind: 'music', at: 2, result: 120, day: '2027-01-02' },
      { id: '3', kind: 'answered', at: 3, result: 1, day: '2027-01-02' },
      { id: '4', kind: 'pet', at: 4, result: 1, day: '2027-01-02' },
      { id: '5', kind: 'outfit', at: 5, result: 1, day: '2027-01-02' },
      { id: '6', kind: 'egg', at: 6, result: 1, day: '2027-01-02' },
    ];
    const capped = buildDailyGazette({ day: '2027-01-02', activities: many });
    expect(capped?.bullets).toHaveLength(4);
  });
});

it('一条通话小结即使包含分钟数也只计一次，未来活动暂不计入', () => {
  const day = '2027-01-02';
  const report = buildDailyGazette({ day, now: 2000, activities: [
    { id: 'call-summary-one', kind: 'answered', day, at: 1000, result: 25 },
    { id: 'later', kind: 'music', day, at: 3000, result: 120 },
  ] });
  expect(report?.bullets[0]).toContain('接通了 1 次');
  expect(report?.activityIds).toEqual(['call-summary-one']);
});
