import type { Emotion } from '@/app/services/websocket/types';

/**
 * 舞台触摸聚合与分区冷却器（A5-4a，纯函数/可注入时钟）。
 *
 * 交互设计：
 * - 分区为 `head`（摸摸头 / pet）与 `cheek`（戳脸颊或肩部 / poke），各自独立 20s 冷却；
 * - 冷却外第一下轻点立刻放行（`immediate: true`），保持现有即时手势反馈不迟钝；
 * - 后续连续摸/戳在 20s 冷却窗内不再刷屏，而是静默累计，在最后一次触摸静默 1.5s 后
 *   补发**至多一次**汇总反应（带 `count`/`zone`/`startedAt` 与现有表情/片段/台词）；
 * - 若汇总已触发且仍在同一次 20s 冷却窗内，继续触摸只累计次数不再重复打扰；
 * - 拖拽、滚动、长按独处或位移超 slop 不计入（且取消未结算的临时突发）。
 */

export type TouchZone = 'head' | 'cheek';
export type TouchGesture = 'pet' | 'poke';

export const TOUCH_AGGREGATE_SILENCE_MS = 1_500;
export const TOUCH_ZONE_COOLDOWN_MS = 20_000;

export interface TouchAggregationSummary {
  zone: TouchZone;
  gesture: TouchGesture;
  count: number;
  startedAt: number;
  endedAt: number;
  text: string;
  emotion: Emotion;
  clip: string;
  fallbackClips: readonly string[];
  motion: 'cheer' | 'surprise';
}

export interface TouchRecordResult {
  /** true = 首个有效触摸，调用方照常执行即时反馈；false = 处于冷却/聚合窗口内，抑制刷屏 */
  immediate: boolean;
  zone: TouchZone;
  gesture: TouchGesture;
  /** 本次冷却周期内该分区已累计的触摸次数 */
  count: number;
  coolingDown: boolean;
}

export interface TouchAggregatorOptions {
  onSummary?: (summary: TouchAggregationSummary) => void;
  now?: () => number;
  random?: () => number;
  silenceMs?: number;
  cooldownMs?: number;
}

export interface TouchAggregator {
  record(zone: TouchZone, gesture?: TouchGesture): TouchRecordResult;
  cancel(zone?: TouchZone): void;
  reset(): void;
  dispose(): void;
  getZoneState(zone: TouchZone): {
    count: number;
    coolingDown: boolean;
    summaryFired: boolean;
    startedAt: number;
  };
}

interface ZoneBucket {
  cooldownUntil: number;
  summaryFired: boolean;
  count: number;
  startedAt: number;
  lastAt: number;
  gesture: TouchGesture;
  timer: ReturnType<typeof setTimeout> | null;
}

const SUMMARY_QUOTES: Readonly<Record<TouchZone, readonly string[]>> = Object.freeze({
  head: Object.freeze([
    '连着摸了这么多下…头发真的要乱成鸡窝了啦。',
    '喂喂、摸够了没有？手再不拿开我可要抗议了。',
    '哼…一直摸头也太犯规了吧，下不为例哦。',
  ]),
  cheek: Object.freeze([
    '连着戳这么多下，你到底想干嘛啦！',
    '好啦好啦我知道你在旁边，别一直戳脸了！',
    '再这样戳来戳去，我可真要假装不理你了哦。',
  ]),
});

export function gestureForTouchZone(zone: TouchZone): TouchGesture {
  return zone === 'head' ? 'pet' : 'poke';
}

function pickSummaryLine(zone: TouchZone, count: number, random: () => number): string {
  const pool = SUMMARY_QUOTES[zone] ?? SUMMARY_QUOTES.head;
  const raw = random();
  const idx = Number.isFinite(raw) ? Math.floor(Math.min(0.999999, Math.max(0, raw)) * pool.length) : 0;
  const line = pool[idx] ?? pool[0];
  return count >= 5 && zone === 'head'
    ? `摸了 ${count} 下啦…${line}`
    : count >= 5 && zone === 'cheek'
      ? `戳了 ${count} 下啦…${line}`
      : line;
}

function makeBucket(zone: TouchZone): ZoneBucket {
  return {
    cooldownUntil: -Infinity,
    summaryFired: false,
    count: 0,
    startedAt: 0,
    lastAt: 0,
    gesture: gestureForTouchZone(zone),
    timer: null,
  };
}

const activeAggregators = new Set<TouchAggregator>();

export function createTouchAggregator(opts: TouchAggregatorOptions = {}): TouchAggregator {
  const nowFn = opts.now ?? (() => Date.now());
  const randomFn = opts.random ?? Math.random;
  const silenceMs = Math.max(50, opts.silenceMs ?? TOUCH_AGGREGATE_SILENCE_MS);
  const cooldownMs = Math.max(0, opts.cooldownMs ?? TOUCH_ZONE_COOLDOWN_MS);

  const buckets: Record<TouchZone, ZoneBucket> = {
    head: makeBucket('head'),
    cheek: makeBucket('cheek'),
  };

  function clearZoneTimer(zone: TouchZone) {
    const b = buckets[zone];
    if (b.timer !== null) {
      clearTimeout(b.timer);
      b.timer = null;
    }
  }

  function buildSummary(zone: TouchZone, b: ZoneBucket): TouchAggregationSummary {
    const isHead = zone === 'head';
    return {
      zone,
      gesture: b.gesture,
      count: b.count,
      startedAt: b.startedAt,
      endedAt: b.lastAt,
      text: pickSummaryLine(zone, b.count, randomFn),
      emotion: isHead ? 'embarrassed' : 'angry',
      clip: isHead ? 'shy_react' : b.count >= 3 ? 'angry_react' : 'arms_crossed',
      fallbackClips: isHead
        ? ['shy_react', 'pet_react']
        : ['angry_react', 'arms_crossed', 'poke_react'],
      motion: isHead ? 'cheer' : 'surprise',
    };
  }

  function scheduleSummary(zone: TouchZone) {
    const b = buckets[zone];
    clearZoneTimer(zone);
    if (b.summaryFired || b.count < 2) return;
    b.timer = setTimeout(() => {
      b.timer = null;
      if (b.summaryFired || b.count < 2) return;
      const now = nowFn();
      if (now < b.lastAt || now >= b.cooldownUntil) return;
      b.summaryFired = true;
      opts.onSummary?.(buildSummary(zone, b));
    }, silenceMs);
  }

  function record(zone: TouchZone, gesture: TouchGesture = gestureForTouchZone(zone)): TouchRecordResult {
    const now = nowFn();
    const b = buckets[zone];
    const inCooldown = cooldownMs > 0 && now >= b.lastAt && now < b.cooldownUntil;

    if (!inCooldown) {
      clearZoneTimer(zone);
      b.cooldownUntil = now + cooldownMs;
      b.summaryFired = false;
      b.count = 1;
      b.startedAt = now;
      b.lastAt = now;
      b.gesture = gesture;
      return {
        immediate: true,
        zone,
        gesture,
        count: 1,
        coolingDown: false,
      };
    }

    // 冷却窗口内的连续触摸：只累计、不刷屏，静默 1.5s 后最多补发一次汇总
    b.count += 1;
    b.lastAt = now;
    b.gesture = gesture;
    if (!b.summaryFired) {
      scheduleSummary(zone);
    }
    return {
      immediate: false,
      zone,
      gesture,
      count: b.count,
      coolingDown: true,
    };
  }

  function cancel(zone?: TouchZone) {
    const zones: TouchZone[] = zone ? [zone] : ['head', 'cheek'];
    for (const z of zones) {
      clearZoneTimer(z);
    }
  }

  function reset() {
    for (const z of ['head', 'cheek'] as TouchZone[]) {
      clearZoneTimer(z);
      buckets[z] = makeBucket(z);
    }
  }

  function dispose() {
    reset();
    activeAggregators.delete(api);
  }

  function getZoneState(zone: TouchZone) {
    const b = buckets[zone];
    const now = nowFn();
    return {
      count: b.count,
      coolingDown: cooldownMs > 0 && now >= b.lastAt && now < b.cooldownUntil,
      summaryFired: b.summaryFired,
      startedAt: b.startedAt,
    };
  }

  const api: TouchAggregator = {
    record,
    cancel,
    reset,
    dispose,
    getZoneState,
  };
  activeAggregators.add(api);
  return api;
}

/** 重置指定聚合器或全部活跃聚合器（便于假钟测试与页面重置） */
export function resetTouchAggregator(aggregator?: TouchAggregator): void {
  if (aggregator) {
    aggregator.reset();
    return;
  }
  for (const agg of activeAggregators) {
    agg.reset();
  }
}
