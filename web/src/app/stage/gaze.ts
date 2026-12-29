import type { GazeDirection } from './types';

export const GAZE_THROTTLE_MS = 80;
export const GAZE_HYSTERESIS_MS = 120;
export const GAZE_DEADZONE_HALF = 0.12;
export const GAZE_POINTER_PRIORITY_MS = 1000;
export const GAZE_IDLE_RETURN_MS = 3000;

export interface GazeControllerOptions {
  /** 指针事件节流间隔（ms），默认 80ms */
  throttleMs?: number;
  /** 切换迟滞时长（ms）：候选方向需稳定至少该时长才真正切换，默认 120ms */
  hysteresisMs?: number;
  /** 角色中心归一化横坐标 [0, 1]，默认 0.5 */
  centerX?: number;
  /** 居中死区半宽（归一化），[centerX - deadzone, centerX + deadzone] 视为 center，默认 0.12 */
  deadzone?: number;
  /** 指针优先窗口（ms）：最近移动过指针时忽略摄像头指尖输入，默认 1000ms */
  pointerPriorityMs?: number;
  /** 无移动后自动回中时长（ms），传 0 禁用自动回中，默认 3000ms */
  idleReturnMs?: number;
  /** 实际方向变化回调 */
  onChange: (direction: GazeDirection) => void;
  /** 自定义时钟（测试用） */
  now?: () => number;
}

export interface GazeController {
  readonly direction: GazeDirection;
  /** 传入归一化横坐标 [0, 1]（如 (clientX - rect.left) / rect.width） */
  onPointerMove(normX: number): void;
  /** 指针离开舞台，经迟滞后回中 */
  onPointerLeave(): void;
  /** E2 摄像头手部追踪指尖坐标（指针最近未移动时生效） */
  onHandCursor(normX: number, visible: boolean): void;
  /** 立即归位 center 并清理挂起定时器 */
  reset(): void;
  /** 销毁全部定时器 */
  dispose(): void;
}

/**
 * 将归一化横坐标映射为视线方向（含居中死区）。
 * normX < centerX - deadzone → 'left'
 * normX > centerX + deadzone → 'right'
 * 其余（含 NaN / 死区内） → 'center'
 */
export function classifyGazeX(
  normX: number,
  centerX = 0.5,
  deadzone = GAZE_DEADZONE_HALF,
): GazeDirection {
  if (!Number.isFinite(normX)) return 'center';
  const clamped = Math.max(0, Math.min(1, normX));
  const dz = Math.max(0, deadzone);
  if (clamped < centerX - dz) return 'left';
  if (clamped > centerX + dz) return 'right';
  return 'center';
}

/**
 * 纯逻辑视线状态机（不依赖 DOM，便于单测）：
 * - pointermove 节流（~80ms，带尾触发不丢最后落点）
 * - 120ms 迟滞防抖（短时间晃过边界不闪烁）
 * - 居中死区（人物中轴附近保持 center）
 * - E2 手部追踪指尖作为备选指针源（指针最近移动时指针优先）
 */
export function createGazeController(opts: GazeControllerOptions): GazeController {
  const throttleMs = Math.max(0, opts.throttleMs ?? GAZE_THROTTLE_MS);
  const hysteresisMs = Math.max(0, opts.hysteresisMs ?? GAZE_HYSTERESIS_MS);
  const centerX = opts.centerX ?? 0.5;
  const deadzone = Math.max(0, opts.deadzone ?? GAZE_DEADZONE_HALF);
  const pointerPriorityMs = Math.max(0, opts.pointerPriorityMs ?? GAZE_POINTER_PRIORITY_MS);
  const idleReturnMs = Math.max(0, opts.idleReturnMs ?? GAZE_IDLE_RETURN_MS);
  const nowFn = opts.now ?? (() => Date.now());

  let current: GazeDirection = 'center';
  let pending: GazeDirection | null = null;
  let hysteresisTimer: ReturnType<typeof setTimeout> | null = null;
  let throttleTimer: ReturnType<typeof setTimeout> | null = null;
  let idleTimer: ReturnType<typeof setTimeout> | null = null;
  let lastSampleAt = -Infinity;
  let trailingX: number | null = null;
  let lastPointerAt = -Infinity;
  let handActive = false;
  let disposed = false;

  function clearHysteresis(): void {
    if (hysteresisTimer !== null) {
      clearTimeout(hysteresisTimer);
      hysteresisTimer = null;
    }
    pending = null;
  }

  function clearThrottle(): void {
    if (throttleTimer !== null) {
      clearTimeout(throttleTimer);
      throttleTimer = null;
    }
    trailingX = null;
  }

  function clearIdle(): void {
    if (idleTimer !== null) {
      clearTimeout(idleTimer);
      idleTimer = null;
    }
  }

  function commit(next: GazeDirection): void {
    if (disposed) return;
    pending = null;
    hysteresisTimer = null;
    if (next === current) return;
    current = next;
    opts.onChange(next);
  }

  function scheduleTarget(target: GazeDirection): void {
    if (disposed) return;
    if (target === current) {
      clearHysteresis();
      return;
    }
    if (target === pending && hysteresisTimer !== null) {
      return;
    }
    clearHysteresis();
    if (hysteresisMs === 0) {
      commit(target);
      return;
    }
    pending = target;
    hysteresisTimer = setTimeout(() => {
      commit(target);
    }, hysteresisMs);
  }

  function bumpIdleTimer(target: GazeDirection): void {
    clearIdle();
    if (idleReturnMs <= 0 || target === 'center') return;
    idleTimer = setTimeout(() => {
      idleTimer = null;
      scheduleTarget('center');
    }, idleReturnMs);
  }

  function ingestSample(normX: number): void {
    if (disposed) return;
    lastSampleAt = nowFn();
    const target = classifyGazeX(normX, centerX, deadzone);
    scheduleTarget(target);
    bumpIdleTimer(target);
  }

  function feedThrottled(normX: number): void {
    if (disposed) return;
    const elapsed = nowFn() - lastSampleAt;
    if (throttleMs === 0 || elapsed >= throttleMs) {
      clearThrottle();
      ingestSample(normX);
      return;
    }
    trailingX = normX;
    if (throttleTimer === null) {
      const wait = Math.max(0, throttleMs - elapsed);
      throttleTimer = setTimeout(() => {
        throttleTimer = null;
        if (trailingX !== null && !disposed) {
          const x = trailingX;
          trailingX = null;
          ingestSample(x);
        }
      }, wait);
    }
  }

  return {
    get direction(): GazeDirection {
      return current;
    },

    onPointerMove(normX: number): void {
      if (disposed || !Number.isFinite(normX)) return;
      lastPointerAt = nowFn();
      feedThrottled(normX);
    },

    onPointerLeave(): void {
      if (disposed) return;
      clearThrottle();
      clearIdle();
      scheduleTarget('center');
    },

    onHandCursor(normX: number, visible: boolean): void {
      if (disposed) return;
      const pointerRecent = nowFn() - lastPointerAt < pointerPriorityMs;
      if (pointerRecent) return;
      if (!visible) {
        if (handActive) {
          handActive = false;
          clearThrottle();
          clearIdle();
          scheduleTarget('center');
        }
        return;
      }
      if (!Number.isFinite(normX)) return;
      handActive = true;
      feedThrottled(normX);
    },

    reset(): void {
      clearThrottle();
      clearHysteresis();
      clearIdle();
      handActive = false;
      lastSampleAt = -Infinity;
      if (current !== 'center') {
        current = 'center';
        if (!disposed) opts.onChange('center');
      }
    },

    dispose(): void {
      disposed = true;
      clearThrottle();
      clearHysteresis();
      clearIdle();
    },
  };
}
