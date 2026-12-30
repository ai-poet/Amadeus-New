import { computed, reactive } from 'vue';
import { SPRITES_BASE } from '@/app/stage/manifest';
import { prefersReducedMotion } from '@/app/stage/singingFx';
import type { WindowTransitionEntry } from '@/app/stage/types';

/** 未显式指定 swapAtMs 时，默认在转场 55% 峰值处切换底图/状态 */
export const DEFAULT_SWAP_RATIO = 0.55;

/** Safari 不支持 VP9+alpha 时的轻量淡入淡出兜底时长（ms） */
export const FALLBACK_FADE_DURATION_MS = 200;

export type WindowTransitionMode = 'video' | 'fade';

export type WindowTransitionEndReason =
  | 'completed'
  | 'skipped'
  | 'replaced'
  | 'reduced-motion'
  | 'missing';

export interface WindowTransitionState {
  /** 当前播放中的转场 id；空闲时为 null */
  activeId: string | null;
  /** 当前播放中的转场条目；空闲时为 null */
  activeEntry: WindowTransitionEntry | null;
  /** 当前视频完整路径（如 /sprites/transition/scene_switch.webm）；fade 模式或空闲时为 null */
  srcUrl: string | null;
  /** 渲染模式：video=播放 WebM+alpha，fade=不支持 VP9 alpha 时的 200ms 淡入兜底 */
  mode: WindowTransitionMode | null;
  /** 当前播放总时长（ms） */
  durationMs: number;
  /** 本次转场的 onSwap 是否已执行 */
  swapped: boolean;
  /** 单调递增播放序号：供 overlay 重启 <video> 与 @ended 去重 */
  playSeq: number;
}

export interface PlayWindowTransitionOptions {
  /** 覆盖 manifest 中的 swapAtMs（ms）；缺省取 entry.swapAtMs ?? Math.round(durationMs * 0.55) */
  swapAtMs?: number;
  /** 在遮蔽峰值（或降级立即）执行的切换回调；保证至多调用一次 */
  onSwap?: () => void;
  /** 显式传入转场条目（优先于全局注册表，方便单测或调用方直传） */
  entry?: WindowTransitionEntry;
  /** 素材根路径（缺省取注册的 baseUrl，默认 '/sprites'） */
  baseUrl?: string;
  /** 测试注入：覆盖 prefersReducedMotion 判断 */
  isReducedMotion?: () => boolean;
  /** 测试注入：覆盖 VP9 alpha 播放能力判断 */
  isVp9AlphaSupported?: () => boolean;
}

interface ActiveRun {
  seq: number;
  id: string;
  onSwap?: () => void;
  swapped: boolean;
  settled: boolean;
  swapTimer: ReturnType<typeof setTimeout> | null;
  endTimer: ReturnType<typeof setTimeout> | null;
  resolve: (reason: WindowTransitionEndReason) => void;
}

/**
 * 全局主窗口转场响应式状态（纯状态机，不依赖 DOM 挂载，可在 Node Vitest 直接单测）。
 */
export const windowTransitionState = reactive<WindowTransitionState>({
  activeId: null,
  activeEntry: null,
  srcUrl: null,
  mode: null,
  durationMs: 0,
  swapped: false,
  playSeq: 0,
});

let registeredTransitions: Record<string, WindowTransitionEntry> | undefined;
let registeredBaseUrl = SPRITES_BASE;
let currentRun: ActiveRun | null = null;
let seqCounter = 0;

function normalizeBaseUrl(baseUrl?: string): string {
  const cleaned = (baseUrl ?? SPRITES_BASE).trim().replace(/\/+$/, '');
  return cleaned || SPRITES_BASE;
}

function clampMs(value: number, max: number): number {
  if (!Number.isFinite(value) || value <= 0) return 0;
  return Math.min(max, Math.round(value));
}

function safeCallSwap(fn?: () => void): void {
  if (!fn) return;
  try {
    fn();
  } catch {
    // 切换回调异常不得阻塞 overlay 清理
  }
}

/**
 * 检测当前浏览器是否支持带 alpha 通道的 VP9 WebM 播放。
 * - Safari（含 iOS WebKit）虽可解码普通 VP9，但不支持 VP9 alpha（会渲染出黑底），返回 false 走 200ms 淡入兜底
 * - Node / 非浏览器测试环境无 HTMLVideoElement，默认返回 true 以便单测验证视频转场时序
 */
export function supportsWebmVp9Alpha(): boolean {
  const ua = typeof navigator !== 'undefined' ? navigator.userAgent : '';
  const isSafari =
    /Safari/i.test(ua) &&
    !/Chrome|Chromium|CriOS|Edg|OPR|Firefox|FxiOS|Android/i.test(ua);
  if (isSafari) return false;

  if (
    typeof document === 'undefined' ||
    typeof document.createElement !== 'function' ||
    typeof HTMLVideoElement === 'undefined'
  ) {
    return true;
  }

  try {
    const video = document.createElement('video');
    if (!video || typeof video.canPlayType !== 'function') return true;
    const support = video.canPlayType('video/webm; codecs="vp9"');
    return support === 'probably' || support === 'maybe';
  } catch {
    return false;
  }
}

/**
 * 由 manifest 加载流程（如 useStageEngine）登记当前可用的主窗口转场清单。
 */
export function registerWindowTransitions(
  transitions?: Record<string, WindowTransitionEntry>,
  baseUrl: string = SPRITES_BASE,
): void {
  registeredBaseUrl = normalizeBaseUrl(baseUrl);
  registeredTransitions =
    transitions && Object.keys(transitions).length > 0 ? { ...transitions } : undefined;
}

export function getWindowTransitionEntry(
  id: string,
): { entry: WindowTransitionEntry; baseUrl: string } | null {
  const key = id.trim();
  if (!key || !registeredTransitions) return null;
  const entry = registeredTransitions[key];
  if (!entry) return null;
  return { entry, baseUrl: registeredBaseUrl };
}

export function hasWindowTransition(id: string): boolean {
  return getWindowTransitionEntry(id) !== null;
}

function clearRunTimers(run: ActiveRun): void {
  if (run.swapTimer !== null) {
    clearTimeout(run.swapTimer);
    run.swapTimer = null;
  }
  if (run.endTimer !== null) {
    clearTimeout(run.endTimer);
    run.endTimer = null;
  }
}

function clearActiveState(): void {
  windowTransitionState.activeId = null;
  windowTransitionState.activeEntry = null;
  windowTransitionState.srcUrl = null;
  windowTransitionState.mode = null;
  windowTransitionState.durationMs = 0;
  windowTransitionState.swapped = false;
}

function runSwapOnce(run: ActiveRun): void {
  if (run.swapped) return;
  run.swapped = true;
  if (run.swapTimer !== null) {
    clearTimeout(run.swapTimer);
    run.swapTimer = null;
  }
  if (currentRun === run) {
    windowTransitionState.swapped = true;
  }
  safeCallSwap(run.onSwap);
}

function finishRun(run: ActiveRun, reason: WindowTransitionEndReason): void {
  if (run.settled) return;
  run.settled = true;
  clearRunTimers(run);
  // 无论正常结束、跳过、提前 @ended 还是被新转场替换，尚未执行的 onSwap 都必须补跑一次
  runSwapOnce(run);
  if (currentRun === run) {
    currentRun = null;
    clearActiveState();
  }
  run.resolve(reason);
}

/**
 * 播放主窗口全屏转场。
 *
 * 并发策略（**替换**）：若有任意转场（同 id 或不同 id）正在播放，先清理旧定时器、
 * 立即补执行旧转场尚未触发的 `onSwap` 并以 `'replaced'` 结束旧 Promise，随后立即开始新转场。
 *
 * 降级策略：
 * - manifest 缺失该 id：不激活 overlay，直接同步执行 `onSwap?.()` 并返回 `'missing'`
 * - `prefers-reduced-motion` 开启：不激活 overlay，直接同步执行 `onSwap?.()` 并返回 `'reduced-motion'`
 * - Safari 等不支持 VP9+alpha 的环境：走 200ms 轻量淡入兜底（`mode: 'fade'`），中点触发 `onSwap`
 */
export function playWindowTransition(
  id: string,
  opts?: PlayWindowTransitionOptions,
): Promise<WindowTransitionEndReason> {
  const key = id.trim();
  const resolved = opts?.entry
    ? { entry: opts.entry, baseUrl: normalizeBaseUrl(opts.baseUrl ?? registeredBaseUrl) }
    : getWindowTransitionEntry(key);

  if (!resolved) {
    safeCallSwap(opts?.onSwap);
    return Promise.resolve('missing');
  }

  const isReduced = (opts?.isReducedMotion ?? prefersReducedMotion)();
  if (isReduced) {
    safeCallSwap(opts?.onSwap);
    return Promise.resolve('reduced-motion');
  }

  if (currentRun) {
    finishRun(currentRun, 'replaced');
  }

  const { entry, baseUrl } = resolved;
  const vp9AlphaSupported = (opts?.isVp9AlphaSupported ?? supportsWebmVp9Alpha)();
  const useFadeFallback = entry.kind === 'video' && entry.alpha === true && !vp9AlphaSupported;

  const mode: WindowTransitionMode = useFadeFallback ? 'fade' : 'video';
  const durationMs = useFadeFallback ? FALLBACK_FADE_DURATION_MS : entry.durationMs;
  const rawSwapAtMs = useFadeFallback
    ? (opts?.swapAtMs !== undefined ? opts.swapAtMs : Math.round(durationMs * 0.5))
    : (opts?.swapAtMs ?? entry.swapAtMs ?? Math.round(durationMs * DEFAULT_SWAP_RATIO));
  const effectiveSwapAtMs = clampMs(rawSwapAtMs, durationMs);

  const srcUrl =
    mode === 'video' ? `${baseUrl}/${entry.src.replace(/^\/+/, '')}` : null;

  const seq = ++seqCounter;

  return new Promise<WindowTransitionEndReason>((resolve) => {
    const run: ActiveRun = {
      seq,
      id: key,
      onSwap: opts?.onSwap,
      swapped: false,
      settled: false,
      swapTimer: null,
      endTimer: null,
      resolve,
    };

    currentRun = run;
    windowTransitionState.activeId = key;
    windowTransitionState.activeEntry = entry;
    windowTransitionState.srcUrl = srcUrl;
    windowTransitionState.mode = mode;
    windowTransitionState.durationMs = durationMs;
    windowTransitionState.swapped = false;
    windowTransitionState.playSeq = seq;

    if (opts?.onSwap) {
      if (effectiveSwapAtMs === 0) {
        runSwapOnce(run);
      } else {
        run.swapTimer = setTimeout(() => {
          runSwapOnce(run);
        }, effectiveSwapAtMs);
      }
    }

    run.endTimer = setTimeout(() => {
      finishRun(run, 'completed');
    }, durationMs);
  });
}

/**
 * 跳过当前播放中的转场：立即清理 overlay，并补执行尚未触发的 `onSwap`。
 */
export function skipWindowTransition(): boolean {
  if (!currentRun) return false;
  finishRun(currentRun, 'skipped');
  return true;
}

/**
 * 由 `<video @ended>` 调用完成/清理；通过 `settled` 与 `expectedPlaySeq` 与 `durationMs` 定时器严格去重。
 */
export function completeWindowTransition(expectedPlaySeq?: number): void {
  if (!currentRun) return;
  if (expectedPlaySeq !== undefined && currentRun.seq !== expectedPlaySeq) return;
  finishRun(currentRun, 'completed');
}

export function useWindowTransition() {
  return {
    state: windowTransitionState,
    isActive: computed(() => windowTransitionState.activeId !== null),
    play: playWindowTransition,
    skip: skipWindowTransition,
    complete: completeWindowTransition,
    has: hasWindowTransition,
    getEntry: getWindowTransitionEntry,
  };
}

/** 测试辅助：清理当前转场、定时器与全局注册表。 */
export function resetWindowTransitionForTests(): void {
  if (currentRun) {
    clearRunTimers(currentRun);
    const prev = currentRun;
    currentRun = null;
    prev.settled = true;
    prev.resolve('skipped');
  }
  clearActiveState();
  windowTransitionState.playSeq = 0;
  seqCounter = 0;
  registeredTransitions = undefined;
  registeredBaseUrl = SPRITES_BASE;
}
