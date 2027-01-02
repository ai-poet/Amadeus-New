import type { ScenePlace } from '@/app/stage';
import {
  createTouchAggregator,
  type TouchAggregationSummary,
  type TouchAggregator,
} from './touchAggregator';

/**
 * 全端立绘轻点热区与「轻点 vs 600ms 长按独处」手势协调器。
 *
 * - 轻点（duration < 250ms、位移 < 10px）：
 *   - 头部区域（发顶/额头）→ `pet`（摸摸头）
 *   - 脸颊/肩部区域 → `poke`（戳一下，20s 三连戳升级走 stageHandTouch.ts）
 * - 长按（>= 600ms 且位移 < 10px）：触发独处模式（与轻点互斥，绝不双触发）
 * - 拖拽/滚动（位移 >= 10px）或点在交互控件（按钮/输入/浮层/字幕）上：静默忽略
 */

export const STAGE_TAP_MAX_DURATION_MS = 250;
export const STAGE_TAP_MAX_DISTANCE_PX = 10;
export const STAGE_TAP_COOLDOWN_MS = 260;
export const STAGE_LONER_HOLD_MS = 600;
/** 移动端防误触：需要短时间内连续轻点多次才触发表情反应。 */
export const STAGE_MOBILE_TAP_COUNT = 2;
export const STAGE_MOBILE_TAP_WINDOW_MS = 600;

export type StageTapGesture = 'pet' | 'poke';
export type StageTapZone = 'head' | 'cheek';

export interface StageTapRect {
  left: number;
  top: number;
  width: number;
  height: number;
}

export interface StageTapHit {
  gesture: StageTapGesture;
  zone: StageTapZone;
  /** 归一化舞台坐标 [0, 1]（供涟漪贴纸定位） */
  x: number;
  y: number;
}

export interface StageTapEvent extends StageTapHit {
  pointerType: string;
}

export interface StagePointerLike {
  pointerId: number;
  button?: number;
  clientX: number;
  clientY: number;
  pointerType?: string;
  target?: EventTarget | null;
}

const INTERACTIVE_TARGET_SELECTOR = [
  'button',
  'a',
  'input',
  'textarea',
  'select',
  'label',
  '[role="button"]',
  '[role="menuitem"]',
  '[role="dialog"]',
  '[role="switch"]',
  '.stage__listen-trigger',
  '.stage__hud',
  '.stage__focus-dock',
  '.stage__input',
  '.stage__subtitle',
  '.stage__reminder',
  '.stage__side-tools',
  '.stage__skin-trigger',
  '.stage__scene-trigger',
  '.stage__egg-trigger',
].join(', ');

/** 判断指针事件是否命中按钮、输入框、浮层等交互元素（命中时绝不触发立绘热区或长按） */
export function isInteractiveTapTarget(target: EventTarget | null | undefined): boolean {
  if (!target || typeof target !== 'object') return false;
  const el = target as { closest?: (selector: string) => unknown; tagName?: string };
  if (typeof el.closest === 'function') {
    return Boolean(el.closest(INTERACTIVE_TARGET_SELECTOR));
  }
  const tag = typeof el.tagName === 'string' ? el.tagName.toUpperCase() : '';
  return tag === 'BUTTON' || tag === 'A' || tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT';
}

/**
 * 将屏幕坐标映射到立绘热区：
 * - 按立绘在视口中央的实际占位宽度（`min(height * 0.85, width * 0.92)`）归一化横坐标，
 *   兼顾 390px 竖屏手机与 1280px 横屏桌面，点空白背景不会误触发；
 * - 头部区域（`py ∈ [0.06, 0.34)`, `px ∈ [0.18, 0.82]`）→ `pet`（摸摸头）；
 * - 脸颊与肩部区域（`py ∈ [0.34, 0.78]`, `px ∈ [0.12, 0.88]`）→ `poke`（戳一下）。
 */
export function resolveStageTapHotzone(
  clientX: number,
  clientY: number,
  rect: StageTapRect | null | undefined,
): StageTapHit | null {
  if (!rect || rect.width <= 0 || rect.height <= 0) return null;
  const normX = (clientX - rect.left) / rect.width;
  const normY = (clientY - rect.top) / rect.height;
  if (normX < 0 || normX > 1 || normY < 0 || normY > 1) return null;

  const spriteWidth = Math.min(rect.height * 0.85, rect.width * 0.92);
  if (spriteWidth <= 0) return null;
  const spriteLeft = rect.left + (rect.width - spriteWidth) / 2;
  const px = (clientX - spriteLeft) / spriteWidth;
  const py = normY;

  if (px >= 0.18 && px <= 0.82 && py >= 0.06 && py < 0.34) {
    return { gesture: 'pet', zone: 'head', x: normX, y: normY };
  }
  if (px >= 0.12 && px <= 0.88 && py >= 0.34 && py <= 0.78) {
    return { gesture: 'poke', zone: 'cheek', x: normX, y: normY };
  }
  return null;
}

/** 场景快切下一地点（书桌 ↔ 休息角） */
export function getNextScenePlace(place: ScenePlace): ScenePlace {
  return place === 'desk' ? 'lounge' : 'desk';
}

/** 主窗 HUD 场景快切钮的简短展示名 */
export function stageScenePlaceLabel(place: ScenePlace): string {
  return place === 'desk' ? '书桌' : '休息角';
}

export interface StageTapTouchOptions {
  getRect: () => StageTapRect | null | undefined;
  isTapEnabled: () => boolean;
  isBlocked?: () => boolean;
  onHotzoneHit: (hit: StageTapEvent) => void;
  onLongPress: () => void;
  now?: () => number;
  maxTapDurationMs?: number;
  maxTapDistancePx?: number;
  longPressMs?: number;
  tapCooldownMs?: number;
  /** 移动端（Android/iOS）开启多点触发热区，避免单击误触。桌面/Web 保持单击。 */
  requireMultiTap?: () => boolean;
  multiTapCount?: number;
  multiTapWindowMs?: number;
  /** 可选启用 1.5s 静默汇总 + 20s 分区冷却（默认 false 保持向后兼容） */
  enableTouchAggregation?: boolean;
  onSuppressedPoke?: () => void;
  /** 冷却窗内被抑制的轻点（供单槽回执刷新文字/图标，不重播动画片段） */
  onSuppressedTap?: (ev: StageTapEvent) => void;
  onHotzoneAggregate?: (summary: TouchAggregationSummary) => void;
  aggregateSilenceMs?: number;
  aggregateCooldownMs?: number;
}

export interface StageTapTouchController {
  onPointerDown(e: StagePointerLike): boolean;
  onPointerMove(e: StagePointerLike): void;
  onPointerUp(e: StagePointerLike): StageTapEvent | null;
  triggerHit(ev: StageTapEvent): StageTapEvent | null;
  cancel(e?: Pick<StagePointerLike, 'pointerId'>): void;
  reset(): void;
  dispose(): void;
}

export function createStageTapTouchController(
  opts: StageTapTouchOptions,
): StageTapTouchController {
  const nowFn = opts.now ?? (() => Date.now());
  const maxDurationMs = Math.max(50, opts.maxTapDurationMs ?? STAGE_TAP_MAX_DURATION_MS);
  const maxDistancePx = Math.max(1, opts.maxTapDistancePx ?? STAGE_TAP_MAX_DISTANCE_PX);
  const longPressMs = Math.max(250, opts.longPressMs ?? STAGE_LONER_HOLD_MS);
  const cooldownMs = Math.max(0, opts.tapCooldownMs ?? STAGE_TAP_COOLDOWN_MS);
  const multiTapCount = Math.max(2, opts.multiTapCount ?? STAGE_MOBILE_TAP_COUNT);
  const multiTapWindowMs = Math.max(50, opts.multiTapWindowMs ?? STAGE_MOBILE_TAP_WINDOW_MS);

  let activePointerId: number | null = null;
  let startX = 0;
  let startY = 0;
  let startAt = 0;
  let startZone: StageTapZone | undefined;
  let stroked = false;
  let moved = false;
  let longPressFired = false;
  let lastTapAt = -Infinity;
  let burstZone: StageTapZone | undefined;
  let burstCount = 0;
  let burstStartedAt = -Infinity;
  let lonerTimer: ReturnType<typeof setTimeout> | null = null;
  const aggregator: TouchAggregator | null = opts.enableTouchAggregation
    ? createTouchAggregator({
        now: nowFn,
        silenceMs: opts.aggregateSilenceMs,
        cooldownMs: opts.aggregateCooldownMs,
        onSummary: summary => {
          if (activePointerId === null && opts.isTapEnabled() && !opts.isBlocked?.()) {
            opts.onHotzoneAggregate?.(summary);
          }
        },
      })
    : null;

  function resetBurst(): void {
    burstZone = undefined;
    burstCount = 0;
    burstStartedAt = -Infinity;
  }

  function clearLonerTimer(): void {
    if (lonerTimer !== null) {
      clearTimeout(lonerTimer);
      lonerTimer = null;
    }
  }

  function resetActive(): void {
    clearLonerTimer();
    activePointerId = null;
    moved = false;
    longPressFired = false;
  }

  function onPointerDown(e: StagePointerLike): boolean {
    if (typeof e.button === 'number' && e.button !== 0) return false;
    if (isInteractiveTapTarget(e.target) || opts.isBlocked?.()) {
      cancel();
      return false;
    }

    // 多指触控（如缩放/误触）立即取消当前手势
    if (activePointerId !== null) {
      cancel();
      return false;
    }

    activePointerId = e.pointerId;
    startX = e.clientX;
    startY = e.clientY;
    startAt = nowFn();
    startZone = resolveStageTapHotzone(startX, startY, opts.getRect())?.zone;
    stroked = false;
    moved = false;
    longPressFired = false;

    lonerTimer = setTimeout(() => {
      lonerTimer = null;
      if (activePointerId === null || moved) return;
      longPressFired = true;
      resetBurst();
      aggregator?.cancel();
      if (!opts.isBlocked?.()) opts.onLongPress();
    }, longPressMs);

    return true;
  }

  function onPointerMove(e: StagePointerLike): void {
    if (activePointerId === null || e.pointerId !== activePointerId) return;
    if (moved) return;
    const dist = Math.hypot(e.clientX - startX, e.clientY - startY);
    if (dist >= 1) stroked = true;
    if (dist >= maxDistancePx || (startZone && resolveStageTapHotzone(e.clientX, e.clientY, opts.getRect())?.zone !== startZone)) {
      moved = true;
      clearLonerTimer();
      // 拖动/滑动不累计点击数，也不触发未结算的触摸汇总
      resetBurst();
      aggregator?.cancel();
    }
  }

  function onPointerUp(e: StagePointerLike): StageTapEvent | null {
    if (activePointerId === null || e.pointerId !== activePointerId) return null;
    const multiTapRequired = Boolean(opts.requireMultiTap?.());
    const endDist = Math.hypot(e.clientX - startX, e.clientY - startY);
    const wasMoved = moved || endDist >= maxDistancePx;
    const wasLongPress = longPressFired;
    const elapsed = nowFn() - startAt;
    resetActive();

    if (wasMoved || wasLongPress) {
      resetBurst();
      aggregator?.cancel();
      return null;
    }
    const hit = resolveStageTapHotzone(e.clientX, e.clientY, opts.getRect());
    // 头部轻抚可持续至长按前，静止按压仍沿用原轻点时限。
    const limit = startZone === 'head' && (stroked || endDist >= 1) ? longPressMs : maxDurationMs;
    if (!hit || hit.zone !== startZone || !Number.isFinite(elapsed) || elapsed < 0 || elapsed >= limit ||
        isInteractiveTapTarget(e.target) || !opts.isTapEnabled() || opts.isBlocked?.()) {
      resetBurst();
      return null;
    }

    const now = nowFn();
    if (multiTapRequired) {
      // 移动端：单击只计数不触发；窗口内累计到阈值才触发一次并清空计数。
      // 不套用单击冷却，否则第二次快速轻点会被冷却吞掉。
      if (burstZone !== hit.zone || burstCount === 0 || now < burstStartedAt || now - burstStartedAt > multiTapWindowMs) {
        burstCount = 0;
        burstZone = hit.zone;
        burstStartedAt = now;
      }
      burstCount++;
      if (burstCount < multiTapCount) return null;
      burstCount = 0;
      burstStartedAt = -Infinity;
    } else if (!aggregator && cooldownMs > 0 && now >= lastTapAt && now - lastTapAt < cooldownMs) {
      return null;
    }

    lastTapAt = now;
    const ev: StageTapEvent = {
      ...hit,
      pointerType: e.pointerType || 'mouse',
    };
    return triggerHit(ev);
  }

  function triggerHit(ev: StageTapEvent): StageTapEvent | null {
    if (opts.isBlocked?.()) return null;
    if (aggregator) {
      const aggRes = aggregator.record(ev.zone, ev.gesture);
      if (!aggRes.immediate) {
        if (ev.gesture === 'poke') opts.onSuppressedPoke?.();
        opts.onSuppressedTap?.(ev);
        return null;
      }
    }
    opts.onHotzoneHit(ev);
    return ev;
  }

  function cancel(e?: Pick<StagePointerLike, 'pointerId'>): void {
    // 正常 pointerup 之后也会收到 lostpointercapture，不能误清刚排好的汇总。
    if (e && e.pointerId !== activePointerId) return;
    resetBurst();
    aggregator?.cancel();
    resetActive();
  }

  function reset(): void {
    cancel();
    lastTapAt = -Infinity;
    aggregator?.reset();
  }

  function dispose(): void {
    resetActive();
    aggregator?.dispose();
  }

  return {
    onPointerDown,
    onPointerMove,
    onPointerUp,
    triggerHit,
    cancel,
    reset,
    dispose,
  };
}
