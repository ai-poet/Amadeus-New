import type { GazeDirection } from './types';

export const GAZE_THROTTLE_MS = 80;
export const GAZE_HYSTERESIS_MS = 120;
export const GAZE_DEADZONE_HALF = 0.12;
export const GAZE_DEADZONE_Y_HALF = 0.14;
/** 左右为主、上下为次：|dy| > |dx| * 该倍数时才优先判为 up/down */
export const GAZE_HORIZONTAL_PRIORITY = 1.25;
export const GAZE_POINTER_PRIORITY_MS = 1000;
export const GAZE_IDLE_RETURN_MS = 3000;
/** 摄像头手部坐标指数移动平均系数（(0, 1]；越小越平滑，首帧直通零延迟） */
export const GAZE_HAND_SMOOTH_ALPHA = 0.45;

export interface ClassifyGazeOptions {
  /** 角色中心归一化横坐标 [0, 1]，默认 0.5 */
  centerX?: number;
  /** 角色中心归一化纵坐标 [0, 1]，默认 0.5 */
  centerY?: number;
  /** 横向居中死区半宽（归一化），默认 0.12 */
  deadzoneX?: number;
  /** 纵向居中死区半高（归一化），默认 0.14 */
  deadzoneY?: number;
  /** manifest 是否配置了 up 图；false 时绝不返回 'up' */
  allowUp?: boolean;
  /** manifest 是否配置了 down 图；false 时绝不返回 'down' */
  allowDown?: boolean;
  /** 水平优先系数（≥1），默认 1.25 */
  horizontalPriority?: number;
}

export interface GazeControllerOptions {
  /** 指针事件节流间隔（ms），默认 80ms */
  throttleMs?: number;
  /** 切换迟滞时长（ms）：候选方向需稳定至少该时长才真正切换，默认 120ms */
  hysteresisMs?: number;
  /** 角色中心归一化横坐标 [0, 1]，默认 0.5 */
  centerX?: number;
  /** 角色中心归一化纵坐标 [0, 1]，默认 0.5 */
  centerY?: number;
  /** 横向居中死区半宽（归一化），[centerX - deadzone, centerX + deadzone] 视为 center，默认 0.12 */
  deadzone?: number;
  /** 纵向居中死区半高（归一化），默认 0.14 */
  deadzoneY?: number;
  /** 是否启用 up 视线（未配时保持 3 向） */
  allowUp?: boolean;
  /** 是否启用 down 视线（未配时保持 3 向） */
  allowDown?: boolean;
  /** 水平优先系数（≥1），默认 1.25 */
  horizontalPriority?: number;
  /** 指针优先窗口（ms）：最近移动过指针时忽略摄像头指尖输入，默认 1000ms */
  pointerPriorityMs?: number;
  /** 摄像头指尖坐标平滑系数（(0, 1]，默认 0.45；传 1 关闭平滑） */
  handSmoothAlpha?: number;
  /** 无移动后自动回中时长（ms），传 0 禁用自动回中，默认 3000ms */
  idleReturnMs?: number;
  /** 实际方向变化回调 */
  onChange: (direction: GazeDirection) => void;
  /** 自主微视线归位 null（恢复分层静态立绘）回调，可选 */
  onAmbientClear?: () => void;
  /** 自定义时钟（测试用） */
  now?: () => number;
}

export interface AmbientGazeOptions {
  /** 要求指针至少静默多久才允许自主微视线接管（ms），默认 pointerPriorityMs */
  minPointerIdleMs?: number;
  /** 强制设置（例如对话开始强制回中），默认 false */
  force?: boolean;
}

export interface GazeController {
  readonly direction: GazeDirection;
  readonly ambientActive: boolean;
  /** 传入归一化坐标 [0, 1]（normY 可选；未传或未启用 up/down 时保持 3 向行为） */
  onPointerMove(normX: number, normY?: number): void;
  /** 指针离开舞台，经迟滞后回中 */
  onPointerLeave(): void;
  /** E2 摄像头手部追踪指尖坐标（指针最近未移动时生效） */
  onHandCursor(normX: number, visible: boolean, normY?: number): void;
  /** 自主微视线漫游/对话联动：仅当指针与手部追踪静默时生效；传 null 归中并让回静态立绘 */
  setAmbientGaze(dir: GazeDirection | null, opts?: AmbientGazeOptions): boolean;
  /** 距上次真实指针移动的毫秒数（从未移动时为 Infinity） */
  lastPointerAgeMs(): number;
  /** 动态更新是否允许 up/down（切皮肤或重载 manifest 时调用） */
  setAllowedVertical(allowUp: boolean, allowDown: boolean): void;
  /** 立即归位 center 并清理挂起定时器 */
  reset(): void;
  /** 销毁全部定时器 */
  dispose(): void;
}

/**
 * 将归一化横坐标映射为 3 向视线方向（含居中死区）。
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
 * 根据指针相对立绘中心的方向判定 5 向视线（左右为主、上下为次，带双向死区）：
 * - 当 allowUp 与 allowDown 均为 false，或未提供有效 normY 时，保持原有 3 向行为
 * - 仅当纵向偏移超过 deadzoneY 且显著大于横向偏移（|dy| > |dx| * horizontalPriority）时，
 *   优先选中已配置的 'up' 或 'down'；否则按横向偏移判定 'left' / 'right' / 'center'
 */
export function classifyGaze(
  normX: number,
  normY?: number,
  opts: ClassifyGazeOptions = {},
): GazeDirection {
  if (!Number.isFinite(normX)) return 'center';
  const centerX = opts.centerX ?? 0.5;
  const deadzoneX = Math.max(0, opts.deadzoneX ?? GAZE_DEADZONE_HALF);
  const clampedX = Math.max(0, Math.min(1, normX));
  const dx = clampedX - centerX;

  const allowUp = Boolean(opts.allowUp);
  const allowDown = Boolean(opts.allowDown);
  if ((allowUp || allowDown) && typeof normY === 'number' && Number.isFinite(normY)) {
    const centerY = opts.centerY ?? 0.5;
    const deadzoneY = Math.max(0, opts.deadzoneY ?? GAZE_DEADZONE_Y_HALF);
    const horizontalPriority = Math.max(1, opts.horizontalPriority ?? GAZE_HORIZONTAL_PRIORITY);
    const clampedY = Math.max(0, Math.min(1, normY));
    const dy = clampedY - centerY;
    const absX = Math.abs(dx);
    const absY = Math.abs(dy);

    if (absY > deadzoneY && absY > absX * horizontalPriority) {
      if (dy < 0 && allowUp) return 'up';
      if (dy > 0 && allowDown) return 'down';
    }
  }

  if (dx < -deadzoneX) return 'left';
  if (dx > deadzoneX) return 'right';
  return 'center';
}

/**
 * 纯逻辑视线状态机（不依赖 DOM，便于单测）：
 * - 支持 3 向（left/center/right）与 5 向（+ up/down），左右为主、上下为次
 * - 未配置 up/down 时严格保持 3 向行为
 * - pointermove 节流（~80ms，带尾触发不丢最后落点）
 * - 120ms 迟滞防抖（短时间晃过边界不闪烁）
 * - 居中死区（人物中轴附近保持 center）
 * - E2 手部追踪指尖作为备选指针源（指针最近移动时指针优先）
 */
export function createGazeController(opts: GazeControllerOptions): GazeController {
  const throttleMs = Math.max(0, opts.throttleMs ?? GAZE_THROTTLE_MS);
  const hysteresisMs = Math.max(0, opts.hysteresisMs ?? GAZE_HYSTERESIS_MS);
  const centerX = opts.centerX ?? 0.5;
  const centerY = opts.centerY ?? 0.5;
  const deadzone = Math.max(0, opts.deadzone ?? GAZE_DEADZONE_HALF);
  const deadzoneY = Math.max(0, opts.deadzoneY ?? GAZE_DEADZONE_Y_HALF);
  const horizontalPriority = Math.max(1, opts.horizontalPriority ?? GAZE_HORIZONTAL_PRIORITY);
  const pointerPriorityMs = Math.max(0, opts.pointerPriorityMs ?? GAZE_POINTER_PRIORITY_MS);
  const rawAlpha = opts.handSmoothAlpha ?? GAZE_HAND_SMOOTH_ALPHA;
  const handSmoothAlpha = Number.isFinite(rawAlpha) ? Math.min(1, Math.max(0.05, rawAlpha)) : GAZE_HAND_SMOOTH_ALPHA;
  const idleReturnMs = Math.max(0, opts.idleReturnMs ?? GAZE_IDLE_RETURN_MS);
  const nowFn = opts.now ?? (() => Date.now());

  let allowUp = Boolean(opts.allowUp);
  let allowDown = Boolean(opts.allowDown);
  let current: GazeDirection = 'center';
  let pending: GazeDirection | null = null;
  let hysteresisTimer: ReturnType<typeof setTimeout> | null = null;
  let throttleTimer: ReturnType<typeof setTimeout> | null = null;
  let idleTimer: ReturnType<typeof setTimeout> | null = null;
  let lastSampleAt = -Infinity;
  let trailingSample: { x: number; y?: number } | null = null;
  let lastPointerAt = -Infinity;
  let handActive = false;
  let handSmoothX: number | null = null;
  let handSmoothY: number | null = null;
  let ambientActive = false;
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
    trailingSample = null;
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

  function ingestSample(normX: number, normY?: number): void {
    if (disposed) return;
    lastSampleAt = nowFn();
    const target = classifyGaze(normX, normY, {
      centerX,
      centerY,
      deadzoneX: deadzone,
      deadzoneY,
      allowUp,
      allowDown,
      horizontalPriority,
    });
    scheduleTarget(target);
    bumpIdleTimer(target);
  }

  function feedThrottled(normX: number, normY?: number): void {
    if (disposed) return;
    const elapsed = nowFn() - lastSampleAt;
    if (throttleMs === 0 || elapsed >= throttleMs) {
      clearThrottle();
      ingestSample(normX, normY);
      return;
    }
    trailingSample = { x: normX, y: normY };
    if (throttleTimer === null) {
      const wait = Math.max(0, throttleMs - elapsed);
      throttleTimer = setTimeout(() => {
        throttleTimer = null;
        if (trailingSample !== null && !disposed) {
          const sample = trailingSample;
          trailingSample = null;
          ingestSample(sample.x, sample.y);
        }
      }, wait);
    }
  }

  return {
    get direction(): GazeDirection {
      return current;
    },

    get ambientActive(): boolean {
      return ambientActive;
    },

    lastPointerAgeMs(): number {
      if (lastPointerAt === -Infinity) return Infinity;
      return Math.max(0, nowFn() - lastPointerAt);
    },

    onPointerMove(normX: number, normY?: number): void {
      if (disposed || !Number.isFinite(normX)) return;
      ambientActive = false;
      handActive = false;
      handSmoothX = null;
      handSmoothY = null;
      lastPointerAt = nowFn();
      feedThrottled(normX, normY);
    },

    onPointerLeave(): void {
      if (disposed) return;
      ambientActive = false;
      clearThrottle();
      clearIdle();
      scheduleTarget('center');
    },

    onHandCursor(normX: number, visible: boolean, normY?: number): void {
      if (disposed) return;
      const pointerRecent = nowFn() - lastPointerAt < pointerPriorityMs;
      if (!visible) {
        handSmoothX = null;
        handSmoothY = null;
        const wasHand = handActive;
        handActive = false;
        if (wasHand && !pointerRecent) {
          clearThrottle();
          clearIdle();
          scheduleTarget('center');
        }
        return;
      }
      if (pointerRecent) {
        handSmoothX = null;
        handSmoothY = null;
        return;
      }
      if (!Number.isFinite(normX)) return;
      const clampedX = Math.max(0, Math.min(1, normX));
      const smoothX =
        handSmoothX === null
          ? clampedX
          : handSmoothX + handSmoothAlpha * (clampedX - handSmoothX);
      handSmoothX = smoothX;

      let smoothY: number | undefined;
      if (typeof normY === 'number' && Number.isFinite(normY)) {
        const clampedY = Math.max(0, Math.min(1, normY));
        smoothY =
          handSmoothY === null
            ? clampedY
            : handSmoothY + handSmoothAlpha * (clampedY - handSmoothY);
        handSmoothY = smoothY;
      } else {
        handSmoothY = null;
      }

      ambientActive = false;
      handActive = true;
      feedThrottled(smoothX, smoothY);
    },

    setAmbientGaze(dir: GazeDirection | null, ambientOpts?: AmbientGazeOptions): boolean {
      if (disposed) return false;
      if (dir === null) {
        const wasAmbient = ambientActive;
        ambientActive = false;
        if (!wasAmbient && !ambientOpts?.force) return false;
        clearThrottle();
        clearHysteresis();
        clearIdle();
        if (opts.onAmbientClear) {
          current = 'center';
          opts.onAmbientClear();
        } else {
          commit('center');
        }
        return true;
      }
      if ((dir === 'up' && !allowUp) || (dir === 'down' && !allowDown)) {
        return false;
      }
      if (!ambientOpts?.force) {
        const minIdle = Math.max(0, ambientOpts?.minPointerIdleMs ?? pointerPriorityMs);
        if (handActive) return false;
        if (lastPointerAt !== -Infinity && nowFn() - lastPointerAt < minIdle) {
          return false;
        }
      }
      clearThrottle();
      clearHysteresis();
      clearIdle();
      ambientActive = true;
      commit(dir);
      return true;
    },

    setAllowedVertical(nextUp: boolean, nextDown: boolean): void {
      allowUp = Boolean(nextUp);
      allowDown = Boolean(nextDown);
      if ((current === 'up' && !allowUp) || (current === 'down' && !allowDown)) {
        ambientActive = false;
        clearHysteresis();
        commit('center');
      } else if ((pending === 'up' && !allowUp) || (pending === 'down' && !allowDown)) {
        clearHysteresis();
      }
    },

    reset(): void {
      clearThrottle();
      clearHysteresis();
      clearIdle();
      handActive = false;
      handSmoothX = null;
      handSmoothY = null;
      ambientActive = false;
      lastSampleAt = -Infinity;
      if (current !== 'center') {
        current = 'center';
        if (!disposed) opts.onChange('center');
      }
    },

    dispose(): void {
      disposed = true;
      handActive = false;
      handSmoothX = null;
      handSmoothY = null;
      ambientActive = false;
      clearThrottle();
      clearHysteresis();
      clearIdle();
    },
  };
}
