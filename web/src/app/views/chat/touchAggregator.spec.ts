import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  createTouchAggregator,
  resetTouchAggregator,
  TOUCH_AGGREGATE_SILENCE_MS,
  TOUCH_ZONE_COOLDOWN_MS,
  type TouchAggregationSummary,
} from './touchAggregator';

describe('舞台触摸聚合与 20s 分区冷却（touchAggregator）', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2027, 0, 2, 12, 0, 0, 0));
  });

  afterEach(() => {
    resetTouchAggregator();
    vi.useRealTimers();
  });

  it('单次轻点立刻响应，不补发额外汇总；连摸 5 下在静默 1.5s 后只补发 1 次汇总', () => {
    const summaries: TouchAggregationSummary[] = [];
    const agg = createTouchAggregator({
      now: () => Date.now(),
      random: () => 0,
      onSummary: (s) => summaries.push(s),
    });

    // 第 1 下立刻响应
    const r1 = agg.record('head', 'pet');
    expect(r1.immediate).toBe(true);
    expect(r1.count).toBe(1);

    // 单独摸 1 下并等待 1.5s，不补发额外汇总
    vi.advanceTimersByTime(TOUCH_AGGREGATE_SILENCE_MS + 100);
    expect(summaries).toHaveLength(0);

    // 仍在 20s 冷却内：连摸 4 下（总计 5 下），不即时刷屏
    const startTs = agg.getZoneState('head').startedAt;
    for (let i = 0; i < 4; i++) {
      vi.advanceTimersByTime(300);
      const r = agg.record('head', 'pet');
      expect(r.immediate).toBe(false);
      expect(r.coolingDown).toBe(true);
    }
    expect(summaries).toHaveLength(0);

    // 静默 1.5s 后补发唯一一次汇总
    vi.advanceTimersByTime(TOUCH_AGGREGATE_SILENCE_MS);
    expect(summaries).toHaveLength(1);
    expect(summaries[0].zone).toBe('head');
    expect(summaries[0].gesture).toBe('pet');
    expect(summaries[0].count).toBe(5);
    expect(summaries[0].startedAt).toBe(startTs);
    expect(summaries[0].clip).toBe('shy_react');

    // 仍在同一 20s 冷却内继续摸：只累计不重复触发即时或汇总
    vi.advanceTimersByTime(500);
    const r6 = agg.record('head', 'pet');
    expect(r6.immediate).toBe(false);
    expect(r6.count).toBe(6);
    vi.advanceTimersByTime(TOUCH_AGGREGATE_SILENCE_MS + 100);
    expect(summaries).toHaveLength(1);

    agg.dispose();
  });

  it('head 与 cheek 分区冷却相互独立，越过 20s 冷却后可开启新一轮', () => {
    const summaries: TouchAggregationSummary[] = [];
    const agg = createTouchAggregator({
      now: () => Date.now(),
      random: () => 0,
      onSummary: (s) => summaries.push(s),
    });

    // head 摸一下进入 head 20s 冷却，但 cheek 仍可立即响应
    expect(agg.record('head', 'pet').immediate).toBe(true);
    expect(agg.record('cheek', 'poke').immediate).toBe(true);

    // cheek 连戳 3 次（含首下共 4 次）→ 静默 1.5s 触发 angry_react 汇总
    vi.advanceTimersByTime(200);
    expect(agg.record('cheek', 'poke').immediate).toBe(false);
    vi.advanceTimersByTime(200);
    expect(agg.record('cheek', 'poke').immediate).toBe(false);
    vi.advanceTimersByTime(200);
    expect(agg.record('cheek', 'poke').immediate).toBe(false);
    vi.advanceTimersByTime(TOUCH_AGGREGATE_SILENCE_MS);
    expect(summaries).toHaveLength(1);
    expect(summaries[0].zone).toBe('cheek');
    expect(summaries[0].count).toBe(4);
    expect(summaries[0].clip).toBe('angry_react');

    // 越过 20s 冷却，head 可重新立即响应
    vi.advanceTimersByTime(TOUCH_ZONE_COOLDOWN_MS);
    expect(agg.record('head', 'pet').immediate).toBe(true);

    resetTouchAggregator(agg);
    expect(agg.getZoneState('head').count).toBe(0);
    expect(agg.getZoneState('head').coolingDown).toBe(false);
    agg.dispose();
  });

  it('cancel 取消待触发的汇总计时器（如拖拽/长按打断）', () => {
    const onSummary = vi.fn();
    const agg = createTouchAggregator({ now: () => Date.now(), onSummary });
    agg.record('head', 'pet');
    vi.advanceTimersByTime(300);
    agg.record('head', 'pet');
    agg.cancel('head');
    vi.advanceTimersByTime(TOUCH_AGGREGATE_SILENCE_MS + 500);
    expect(onSummary).not.toHaveBeenCalled();
    agg.dispose();
  });
});
