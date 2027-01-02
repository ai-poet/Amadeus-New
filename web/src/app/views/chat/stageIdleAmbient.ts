import { IdlePolicy, frameDelay, type IdleScene } from '@/app/stage/idlePolicy';
import type { ClipEntry } from '@/app/stage/types';
import { defaultIsVisible } from '@/app/platform/visibility';
import type { Emotion } from '@/app/services/websocket/types';
import {
  isSingingEmotion,
  prefersReducedMotion,
  type ClipEndReason,
  type GazeConfig,
  type GazeController,
  type GazeDirection,
  type PlayClipOptions,
  type ScenePlace,
} from '@/app/stage';
import { stageBus } from '@/app/stage/bus';

/** 交互后进入 READY 态所需的最短静默冷静期（45s） */
export const IDLE_AMBIENT_MIN_IDLE_MS = 45_000;

/** Layer 1：微视线漫游周期与停留时长（ms） */
export const IDLE_GAZE_MIN_INTERVAL_MS = 10_000;
export const IDLE_GAZE_MAX_INTERVAL_MS = 22_000;
export const IDLE_GAZE_HOLD_MIN_MS = 1_200;
export const IDLE_GAZE_HOLD_MAX_MS = 2_200;
/** 鼠标/指尖最近移动过该时长内不主动抢夺视线 */
export const IDLE_GAZE_POINTER_IDLE_MS = 6_000;

/** 对话微视线联动参数 */
export const DIALOGUE_TYPING_GAZE_HOLD_MS = 1_500;
export const DIALOGUE_TYPING_GAZE_COOLDOWN_MS = 4_000;
export const DIALOGUE_THINKING_GAZE_HOLD_MS = 1_200;

/** Layer 3：AI 闲时片段抽检周期（55–135s） */
export const IDLE_CLIP_MIN_INTERVAL_MS = 55_000;
export const IDLE_CLIP_MAX_INTERVAL_MS = 135_000;

/** 沉默余韵与久坐阈值 */
export const IDLE_SILENCE_WARM_MS = 3 * 60 * 1000;
export const IDLE_SILENCE_LONG_MS = 15 * 60 * 1000;

/** 控制器级冷却（避免深夜打哈欠与白天伸懒腰滥用） */
export const IDLE_YAWN_COOLDOWN_LATE_MS = 30 * 60 * 1000;
export const IDLE_YAWN_COOLDOWN_DAWN_MS = 45 * 60 * 1000;
export const IDLE_STRETCH_COOLDOWN_MORNING_MS = 15 * 60 * 1000;
export const IDLE_STRETCH_COOLDOWN_DAY_MS = 20 * 60 * 1000;

/** 闲时片段默认淡入/淡出时长（柔和跨过站姿手臂差异） */
export const IDLE_CLIP_ENTER_FADE_MS = 140;
export const IDLE_CLIP_EXIT_FADE_MS = 180;

/** 强情绪（happy/annoyed/blush 等）静置无交互后自动淡回中性表情的时长（默认 3 分钟） */
export const STRONG_EMOTION_AUTO_RELAX_MS = 3 * 60 * 1000;

export const IDLE_AMBIENT_CLIP_IDS = [
  'idle_glance',
  'idle_hum',
  'idle_fidget',
  'idle_sigh',
  'yawn_tired',
  'stretch',
] as const;

export type IdleAmbientClipId = (typeof IDLE_AMBIENT_CLIP_IDS)[number];

export type IdleAmbientState =
  | 'SUSPENDED'
  | 'COOLING'
  | 'BUSY'
  | 'READY'
  | 'PLAYING_GAZE'
  | 'PLAYING_CLIP';

export type IdleTimeSlot = 'morning' | 'day' | 'evening' | 'late' | 'dawn';

export type AmbientCompatibility = 'full' | 'sigh-only' | 'none';

export type DialogueGazeTrigger = 'typing' | 'thinking' | 'speaking' | 'reply';

const BLACKLISTED_POSES: ReadonlySet<string> = new Set(['pose-sit', 'pose-sit-desk']);

const FULL_AMBIENT_EXPRESSIONS: ReadonlySet<string> = new Set([
  'normal',
  'eyes_closed',
  'sided_pleasant',
  'side',
  'indifferent',
]);

const SIGH_ONLY_EXPRESSIONS: ReadonlySet<string> = new Set([
  'sad',
  'disappointed',
  'sided_worried',
]);

export interface StageIdleAmbientEngine {
  readonly currentExpression?: string;
  readonly currentPose?: string | null;
  readonly currentClip?: string | null;
  readonly loadingClip?: string | null;
  playClip?: (id: string, opts?: PlayClipOptions) => unknown;
  stopClip?: () => void;
  isPlayingClip?: () => boolean;
  hasClip?: (id: string) => boolean;
  getClips?: () => Record<string, unknown>;
  isClipOnCooldown?: (id: string, nowMs?: number) => boolean;
  hasGaze?: () => boolean;
  getGazeConfig?: () => GazeConfig | null;
  setGaze?: (dir: GazeDirection | null) => unknown;
  setExpression?: (name: string) => unknown;
}

export interface StageIdleAmbientOptions {
  policy?: IdlePolicy;
  onHistory?: () => void;
  ownsStage?: () => boolean;
  getSkin?: () => string;
  getSceneFeatures?: () => IdleScene;
  isLowEnd?: () => boolean;
  getEngine?: () => StageIdleAmbientEngine | null | undefined;
  getGazeController?: () => GazeController | null | undefined;
  isEnabled?: () => boolean;
  isReducedMotion?: () => boolean;
  isVisible?: () => boolean;
  isFocusing?: () => boolean;
  isRealtimeCall?: () => boolean;
  hasCallNotice?: () => boolean;
  isScreenWatching?: () => boolean;
  isSpeaking?: () => boolean;
  isRecording?: () => boolean;
  isAwaitingReply?: () => boolean;
  getEmotion?: () => Emotion | null | undefined;
  isLoner?: () => boolean;
  hasTransientSubtitle?: () => boolean;
  isOverlayOpen?: () => boolean;
  getPlace?: () => ScenePlace;
  now?: () => number;
  random?: () => number;
  minIdleMs?: number;
  gazeMinIntervalMs?: number;
  gazeMaxIntervalMs?: number;
  gazeHoldMinMs?: number;
  gazeHoldMaxMs?: number;
  gazePointerIdleMs?: number;
  clipMinIntervalMs?: number;
  clipMaxIntervalMs?: number;
  /** 强情绪自动淡回中性表情的静置时长（ms），默认 3 分钟；传负数禁用 */
  emotionRelaxMs?: number;
  /** 强情绪自动回归完成触发（用于同步桌宠等旁路，不走 chat.setEmotion 以免冲回 eyes_closed） */
  onEmotionRelax?: (fromExpression: string, toExpression: string) => void;
}

export interface StageIdleAmbientController {
  readonly state: IdleAmbientState;
  readonly lastClipId: string | null;
  /** 同步全部外部抑制信号与状态机转移（供 Vue watch 与内部事件调用） */
  sync(): void;
  /** 记录显式用户交互；interrupt=true 时立即打断正在播的闲时片段并重计 45s 冷静期 */
  recordInteraction(opts?: { interrupt?: boolean }): void;
  /** 舞台 pointermove 通知：立刻把微视线交还给指针，但不打断正在播的闲时片段 */
  onPointerMove(): void;
  /** 对话微视线联动（打字轻看下 / 思考轻看上 / 说话或收到回复立即回中） */
  nudgeDialogueGaze(trigger: DialogueGazeTrigger): boolean;
  /** 挂载 visibilitychange / amadeus:appstate 监听并启动调度器 */
  attach(): () => void;
  /** 清理全部定时器、监听器并停止本调度器触发的片段与视线 */
  dispose(): void;
}

/** 根据本地小时划分时段槽位 */
export function resolveIdleTimeSlot(ts: number): IdleTimeSlot {
  const hour = new Date(ts).getHours();
  if (hour >= 6 && hour < 10) return 'morning';
  if (hour >= 10 && hour < 18) return 'day';
  if (hour >= 18 && hour < 23) return 'evening';
  if (hour >= 23 || hour < 2) return 'late';
  return 'dawn';
}

/** 各时段单拍抽检命中 AI 片段的概率 */
export function idleClipHitChanceForSlot(slot: IdleTimeSlot): number {
  if (slot === 'late') return 0.25;
  if (slot === 'dawn') return 0.15;
  return 0.42;
}

function stripSkinPrefix(expr: string): string {
  const trimmed = expr.trim();
  if (!trimmed) return '';
  if (FULL_AMBIENT_EXPRESSIONS.has(trimmed) || SIGH_ONLY_EXPRESSIONS.has(trimmed)) {
    return trimmed;
  }
  const idx = trimmed.indexOf('_');
  if (idx > 0) {
    const rest = trimmed.slice(idx + 1);
    if (FULL_AMBIENT_EXPRESSIONS.has(rest) || SIGH_ONLY_EXPRESSIONS.has(rest)) {
      return rest;
    }
  }
  return trimmed;
}

/**
 * 判定当前表情 + 姿态的闲时片段兼容性（§6.4）：
 * - pose-sit / pose-sit-desk 黑名单直接跳过（常规站姿如 pose-folded-arms 允许触发）
 * - 中性/放松族允许全量池；低落族仅允许 idle_sigh；强情绪族跳过
 */
export function resolveAmbientCompatibility(
  expression: string | null | undefined,
  pose: string | null | undefined,
): AmbientCompatibility {
  if (pose && BLACKLISTED_POSES.has(pose)) return 'none';
  if (!expression) return 'full';
  const bare = stripSkinPrefix(expression);
  if (FULL_AMBIENT_EXPRESSIONS.has(bare)) return 'full';
  if (SIGH_ONLY_EXPRESSIONS.has(bare)) return 'sigh-only';
  return 'none';
}

/**
 * 判定当前表情是否属于需要静置自动淡回中性的强情绪（如 happy / annoyed / blush）：
 * - 坐姿黑名单（专注中）与唱歌表情不回归
 * - 已在 FULL_AMBIENT_EXPRESSIONS 或 SIGH_ONLY_EXPRESSIONS 内的表情不需要回归
 */
export function isAutoRelaxableStrongExpression(
  expression: string | null | undefined,
  pose: string | null | undefined,
): boolean {
  if (pose && BLACKLISTED_POSES.has(pose)) return false;
  if (!expression) return false;
  const trimmed = expression.trim();
  if (!trimmed) return false;
  const bare = trimmed.startsWith('xmas_') ? trimmed.slice(5) : stripSkinPrefix(trimmed);
  if (bare === 'singing') return false;
  return resolveAmbientCompatibility(trimmed, pose) === 'none';
}

/** 自动回归目标中性表情（保留圣诞皮肤前缀，防止切回默认白大褂） */
export function resolveRelaxTargetExpression(expression: string | null | undefined): string {
  const trimmed = (expression ?? '').trim();
  if (trimmed.startsWith('xmas_')) return 'xmas_normal';
  return 'normal';
}

export interface IdleClipWeightInput {
  slot: IdleTimeSlot;
  place: ScenePlace;
  silenceMs: number;
  compat: AmbientCompatibility;
}

/** 计算给定「时段 × 场景 × 沉默时长 × 表情兼容」下各候选闲时片段的权重 */
export function computeIdleClipWeights(
  input: IdleClipWeightInput,
): Record<IdleAmbientClipId, number> {
  const { slot, place, silenceMs, compat } = input;
  if (compat === 'none') {
    return {
      idle_glance: 0,
      idle_hum: 0,
      idle_fidget: 0,
      idle_sigh: 0,
      yawn_tired: 0,
      stretch: 0,
    };
  }

  let weights: Record<IdleAmbientClipId, number>;
  switch (slot) {
    case 'morning':
      weights = {
        idle_glance: 35,
        idle_hum: 25,
        idle_fidget: 15,
        idle_sigh: 5,
        yawn_tired: 0,
        stretch: 20,
      };
      break;
    case 'day':
      if (place === 'lounge') {
        weights = {
          idle_glance: 45,
          idle_hum: 35,
          idle_fidget: 15,
          idle_sigh: 5,
          yawn_tired: 0,
          stretch: silenceMs >= IDLE_SILENCE_LONG_MS ? 10 : 0,
        };
      } else {
        weights = {
          idle_glance: 25,
          idle_hum: 20,
          idle_fidget: 35,
          idle_sigh: 15,
          yawn_tired: 0,
          stretch: silenceMs >= IDLE_SILENCE_LONG_MS ? 15 : 5,
        };
      }
      break;
    case 'evening':
      weights = {
        idle_glance: 25,
        idle_hum: 30,
        idle_fidget: 20,
        idle_sigh: 25,
        yawn_tired: 0,
        stretch: 0,
      };
      break;
    case 'late':
      weights = {
        idle_glance: 10,
        idle_hum: 0,
        idle_fidget: 10,
        idle_sigh: 45,
        yawn_tired: 35,
        stretch: 0,
      };
      break;
    case 'dawn':
      weights = {
        idle_glance: 10,
        idle_hum: 0,
        idle_fidget: 10,
        idle_sigh: 60,
        yawn_tired: 20,
        stretch: 0,
      };
      break;
  }

  // 沉默时长修饰：刚交互余韵期不急着烦躁/叹气；久坐 ≥15min 更易微动
  if (silenceMs < IDLE_SILENCE_WARM_MS) {
    weights.idle_fidget *= 0.5;
    weights.idle_sigh *= 0.5;
  } else if (silenceMs >= IDLE_SILENCE_LONG_MS) {
    weights.idle_fidget *= 1.5;
  }

  if (compat === 'sigh-only') {
    return {
      idle_glance: 0,
      idle_hum: 0,
      idle_fidget: 0,
      idle_sigh: weights.idle_sigh * 0.6,
      yawn_tired: 0,
      stretch: 0,
    };
  }

  return weights;
}

function engineHasClip(engine: StageIdleAmbientEngine, id: string): boolean {
  if (typeof engine.hasClip === 'function') return engine.hasClip(id);
  if (typeof engine.getClips === 'function') {
    const map = engine.getClips();
    return Boolean(map && Object.prototype.hasOwnProperty.call(map, id));
  }
  return false;
}

function pickWeighted<T>(
  items: ReadonlyArray<{ item: T; weight: number }>,
  rand: () => number,
): T | null {
  let total = 0;
  for (const entry of items) {
    if (entry.weight > 0) total += entry.weight;
  }
  if (total <= 0) return null;
  let roll = Math.min(0.999999999, Math.max(0, rand())) * total;
  for (const entry of items) {
    if (entry.weight <= 0) continue;
    roll -= entry.weight;
    if (roll < 0) return entry.item;
  }
  return items[items.length - 1]?.item ?? null;
}

/**
 * 舞台闲时行为调度器（§6）：
 * - 三层节律：高频微视线（10–22s）+ 中频姿态轮换（由 StageEngine 50s 协同）+ 低频 AI 片段（55–135s）
 * - 完整抑制矩阵 + 表情白名单/姿态黑名单 + 时段×场景×沉默时长加权 + 严格防连播
 * - 缺素材（如新 idle_* 未落库或圣诞皮肤 clips:{}）时自动静默跳过，绝不抛错或死循环
 */
export function createStageIdleAmbientController(
  opts: StageIdleAmbientOptions = {},
): StageIdleAmbientController {
  const getEngine = opts.getEngine ?? (() => stageBus.engine);
  const getGazeController = opts.getGazeController ?? (() => null);
  const isEnabled = opts.isEnabled ?? (() => stageBus.display.idleAmbient !== false);
  const isReducedMotion = opts.isReducedMotion ?? prefersReducedMotion;
  const isVisibleOpt = opts.isVisible ?? defaultIsVisible;
  const isFocusing = opts.isFocusing ?? (() => false);
  const isRealtimeCall = opts.isRealtimeCall ?? (() => false);
  const hasCallNotice = opts.hasCallNotice ?? (() => false);
  const isScreenWatching = opts.isScreenWatching ?? (() => false);
  const isSpeaking = opts.isSpeaking ?? (() => false);
  const isRecording = opts.isRecording ?? (() => false);
  const isAwaitingReply = opts.isAwaitingReply ?? (() => false);
  const getEmotion = opts.getEmotion ?? (() => 'neutral');
  const isLoner = opts.isLoner ?? (() => false);
  const hasTransientSubtitle = opts.hasTransientSubtitle ?? (() => false);
  const isOverlayOpen = opts.isOverlayOpen ?? (() => false);
  const getPlace = opts.getPlace ?? (() => stageBus.scene.place);
  const nowFn = opts.now ?? (() => Date.now());
  const policy = opts.policy ?? new IdlePolicy();
  const randomFn = opts.random ?? policy.random;

  const minIdleMs = Math.max(0, opts.minIdleMs ?? IDLE_AMBIENT_MIN_IDLE_MS);
  const gazeMinMs = Math.max(500, opts.gazeMinIntervalMs ?? IDLE_GAZE_MIN_INTERVAL_MS);
  const gazeMaxMs = Math.max(gazeMinMs, opts.gazeMaxIntervalMs ?? IDLE_GAZE_MAX_INTERVAL_MS);
  const gazeHoldMinMs = Math.max(200, opts.gazeHoldMinMs ?? IDLE_GAZE_HOLD_MIN_MS);
  const gazeHoldMaxMs = Math.max(gazeHoldMinMs, opts.gazeHoldMaxMs ?? IDLE_GAZE_HOLD_MAX_MS);
  const gazePointerIdleMs = Math.max(0, opts.gazePointerIdleMs ?? IDLE_GAZE_POINTER_IDLE_MS);
  const clipMinMs = Math.max(1000, opts.clipMinIntervalMs ?? IDLE_CLIP_MIN_INTERVAL_MS);
  const clipMaxMs = Math.max(clipMinMs, opts.clipMaxIntervalMs ?? IDLE_CLIP_MAX_INTERVAL_MS);
  const emotionRelaxMs = opts.emotionRelaxMs ?? STRONG_EMOTION_AUTO_RELAX_MS;
  const onEmotionRelax = opts.onEmotionRelax;

  type ActiveGazeSource = 'none' | 'ambient' | 'typing' | 'thinking';

  let state: IdleAmbientState = 'SUSPENDED';
  let appActive = true;
  let disposed = false;
  let attached = false;
  let lastActivityAt = nowFn();
  let lastClipId: string | null = null;
  let lastAmbientGazeDir: GazeDirection | null = null;
  let silentSince = lastActivityAt;
  let headTimer: ReturnType<typeof setTimeout> | undefined;
  let lastTypingGazeAt = -Infinity;
  let playingOwnClipId: string | null = null;
  let playingOwnEngine: StageIdleAmbientEngine | null = null;
  let ownClipStarted = false;
  let activeGazeSource: ActiveGazeSource = 'none';
  let playSeq = 0;
  let wasBusyWithReset = false;

  let coolingTimer: ReturnType<typeof setTimeout> | null = null;
  let gazeTimer: ReturnType<typeof setTimeout> | null = null;
  let gazeHoldTimer: ReturnType<typeof setTimeout> | null = null;
  let dialogueGazeTimer: ReturnType<typeof setTimeout> | null = null;
  let clipTimer: ReturnType<typeof setTimeout> | null = null;
  let emotionRelaxTimer: ReturnType<typeof setTimeout> | null = null;
  let emotionRelaxTargetAt: number | null = null;
  let detachListeners: (() => void) | null = null;

  function randomBetween(min: number, max: number): number {
    if (max <= min) return min;
    const r = Math.min(0.999999999, Math.max(0, randomFn()));
    return Math.round(min + r * (max - min));
  }

  function clearCoolingTimer(): void {
    if (coolingTimer !== null) {
      clearTimeout(coolingTimer);
      coolingTimer = null;
    }
  }

  function clearGazeHoldTimer(): void {
    if (gazeHoldTimer !== null) {
      clearTimeout(gazeHoldTimer);
      gazeHoldTimer = null;
    }
  }

  function clearGazeTimers(): void {
    if (gazeTimer !== null) {
      clearTimeout(gazeTimer);
      gazeTimer = null;
    }
    clearGazeHoldTimer();
  }

  function clearDialogueGazeTimer(): void {
    if (dialogueGazeTimer !== null) {
      clearTimeout(dialogueGazeTimer);
      dialogueGazeTimer = null;
    }
  }

  function clearClipTimer(): void {
    if (clipTimer !== null) {
      clearTimeout(clipTimer);
      clipTimer = null;
    }
  }

  function clearEmotionRelaxTimer(): void {
    if (emotionRelaxTimer !== null) {
      clearTimeout(emotionRelaxTimer);
      emotionRelaxTimer = null;
    }
    emotionRelaxTargetAt = null;
  }

  function clearAmbientTimers(): void {
    clearCoolingTimer();
    clearGazeTimers();
    clearClipTimer();
    clearEmotionRelaxTimer();
  }

  function clearAllTimers(): void {
    clearAmbientTimers();
    clearDialogueGazeTimer();
  }

  function isVisible(): boolean {
    return appActive && isVisibleOpt() && (opts.ownsStage?.() ?? true);
  }

  function isHardSuspended(): boolean {
    return disposed || !isEnabled() || isReducedMotion() || !isVisible();
  }

  function isNonThinkingHardBusy(): boolean {
    return (
      isFocusing() ||
      isRealtimeCall() ||
      hasCallNotice() ||
      isScreenWatching() ||
      isSpeaking() ||
      isRecording() ||
      isSingingEmotion(getEmotion())
    );
  }

  function isHardBusy(): boolean {
    return isNonThinkingHardBusy() || isAwaitingReply();
  }

  function allowsThinkingDialogueGaze(): boolean {
    return isAwaitingReply() && !isNonThinkingHardBusy();
  }

  function isSoftBusyWithReset(): boolean {
    return isLoner() || hasTransientSubtitle();
  }

  function isSoftBlockedNoReset(): boolean {
    return isOverlayOpen();
  }

  function clearOwnClipTracking(): void {
    playingOwnClipId = null;
    playingOwnEngine = null;
    ownClipStarted = false;
  }

  function isPlayingOwnClip(): boolean {
    if (state !== 'PLAYING_CLIP' || playingOwnClipId === null) {
      return false;
    }
    const eng = getEngine();
    if (!eng || (playingOwnEngine !== null && eng !== playingOwnEngine)) {
      ++playSeq;
      clearOwnClipTracking();
      return false;
    }
    if (ownClipStarted && eng.currentClip !== undefined && eng.currentClip !== playingOwnClipId) {
      ++playSeq;
      clearOwnClipTracking();
      return false;
    }
    return true;
  }

  function clearAmbientGazeNow(force = false): void {
    clearDialogueGazeTimer();
    clearGazeHoldTimer();
    activeGazeSource = 'none';
    const gazeCtrl = getGazeController();
    const eng = getEngine();
    if (gazeCtrl) {
      const cleared = gazeCtrl.setAmbientGaze(null, { force });
      if (cleared && eng?.hasGaze?.()) {
        void Promise.resolve(eng.setGaze?.(null)).catch(() => {});
      }
    } else if (force && eng?.hasGaze?.()) {
      void Promise.resolve(eng.setGaze?.(null)).catch(() => {});
    }
  }

  function stopOwnClipIfPlaying(): void {
    const ownId = playingOwnClipId;
    const ownEng = playingOwnEngine;
    clearOwnClipTracking();
    if (ownId) {
      clearTimeout(headTimer);
      policy.settle(ownId, nowFn(), false, 0);
      opts.onHistory?.();
      ++playSeq;
    }
    if (state === 'PLAYING_CLIP') {
      state = 'COOLING';
    }
    if (!ownId) return;
    const eng = getEngine();
    if (eng && (!ownEng || eng === ownEng) && typeof eng.stopClip === 'function') {
      // 只打断自己触发的闲时片段，绝不误停高优互动/专注/唤醒片段
      const pendingId = eng.loadingClip ?? null;
      if ((!eng.currentClip && !pendingId) || eng.currentClip === ownId || pendingId === ownId) {
        try {
          eng.stopClip();
        } catch {
          // ignore
        }
      }
    }
  }

  function enterCooling(resetActivity: boolean): void {
    clearGazeTimers();
    clearClipTimer();
    if (resetActivity) {
      lastActivityAt = silentSince = nowFn();
    }
    state = 'COOLING';
    const remaining = Math.max(0, minIdleMs - (nowFn() - lastActivityAt));
    clearCoolingTimer();
    coolingTimer = setTimeout(() => {
      coolingTimer = null;
      sync();
    }, remaining);
    reconcileEmotionRelaxTimer();
  }

  function relaxStrongEmotionNow(): void {
    clearEmotionRelaxTimer();
    if (disposed || emotionRelaxMs < 0) return;
    if (isHardSuspended() || isHardBusy() || isSoftBusyWithReset() || isSoftBlockedNoReset()) {
      return;
    }
    const eng = getEngine();
    if (!eng || typeof eng.setExpression !== 'function' || eng.isPlayingClip?.()) {
      return;
    }
    const fromExpr = eng.currentExpression ?? '';
    if (!isAutoRelaxableStrongExpression(fromExpr, eng.currentPose)) {
      return;
    }
    const elapsed = nowFn() - lastActivityAt;
    if (elapsed < emotionRelaxMs) {
      reconcileEmotionRelaxTimer();
      return;
    }
    const targetExpr = resolveRelaxTargetExpression(fromExpr);
    try {
      void Promise.resolve(eng.setExpression(targetExpr))
        .then(() => {
          onEmotionRelax?.(fromExpr, targetExpr);
          if (!disposed) {
            sync();
          }
        })
        .catch(() => {});
    } catch {
      // 引擎切表情异常不影响闲时调度
    }
  }

  function reconcileEmotionRelaxTimer(): void {
    if (disposed || emotionRelaxMs < 0) {
      clearEmotionRelaxTimer();
      return;
    }
    if (isHardSuspended() || isHardBusy() || isSoftBusyWithReset() || isSoftBlockedNoReset()) {
      clearEmotionRelaxTimer();
      return;
    }
    const eng = getEngine();
    if (
      !eng ||
      typeof eng.setExpression !== 'function' ||
      eng.isPlayingClip?.() ||
      !isAutoRelaxableStrongExpression(eng.currentExpression, eng.currentPose)
    ) {
      clearEmotionRelaxTimer();
      return;
    }
    const now = nowFn();
    const targetAt = lastActivityAt + emotionRelaxMs;
    const remaining = Math.max(0, targetAt - now);
    if (remaining <= 0) {
      relaxStrongEmotionNow();
      return;
    }
    if (
      emotionRelaxTimer !== null &&
      emotionRelaxTargetAt !== null &&
      Math.abs(targetAt - emotionRelaxTargetAt) <= 50
    ) {
      return;
    }
    clearEmotionRelaxTimer();
    emotionRelaxTargetAt = targetAt;
    emotionRelaxTimer = setTimeout(() => {
      emotionRelaxTimer = null;
      emotionRelaxTargetAt = null;
      relaxStrongEmotionNow();
    }, remaining);
  }

  function armReadyTimers(): void {
    if (gazeTimer === null && gazeHoldTimer === null) {
      gazeTimer = setTimeout(() => {
        gazeTimer = null;
        runMicroGazeBeat();
      }, randomBetween(gazeMinMs, gazeMaxMs));
    }
    if (clipTimer === null) {
      clipTimer = setTimeout(() => {
        clipTimer = null;
        runClipBeat();
      }, randomBetween(clipMinMs, clipMaxMs) * (nowFn() - silentSince > IDLE_SILENCE_LONG_MS ? 1.5 : 1));
    }
  }

  function pickMicroGazeDirection(eng: StageIdleAmbientEngine): GazeDirection | null {
    const cfg = eng.getGazeConfig?.();
    if (!cfg) return null;
    const place = getPlace();
    const base: Array<{ item: GazeDirection; weight: number }> =
      place === 'lounge'
        ? [
            { item: 'left', weight: 35 },
            { item: 'right', weight: 35 },
            { item: 'up', weight: 25 },
            { item: 'down', weight: 5 },
          ]
        : [
            { item: 'down', weight: 40 },
            { item: 'left', weight: 25 },
            { item: 'right', weight: 25 },
            { item: 'up', weight: 10 },
          ];

    const available = base.filter((entry) => Boolean(cfg[entry.item]));
    if (!available.length) return null;
    const nonRepeat = available.filter((entry) => entry.item !== lastAmbientGazeDir);
    const pool = nonRepeat.length ? nonRepeat : available;
    return pickWeighted(pool, randomFn);
  }

  function runMicroGazeBeat(): void {
    if (disposed || state !== 'READY') return;
    if (isHardSuspended() || isHardBusy() || isSoftBusyWithReset() || isSoftBlockedNoReset()) {
      sync();
      return;
    }

    if (activeGazeSource === 'typing' || activeGazeSource === 'thinking') {
      armReadyTimers();
      return;
    }

    const eng = getEngine();
    const gazeCtrl = getGazeController();
    if (
      !eng ||
      !eng.hasGaze?.() ||
      eng.isPlayingClip?.() ||
      !gazeCtrl ||
      gazeCtrl.lastPointerAgeMs() < gazePointerIdleMs
    ) {
      armReadyTimers();
      return;
    }

    const dir = pickMicroGazeDirection(eng);
    if (!dir) {
      armReadyTimers();
      return;
    }

    const applied = gazeCtrl.setAmbientGaze(dir, { minPointerIdleMs: gazePointerIdleMs });
    if (!applied) {
      armReadyTimers();
      return;
    }

    activeGazeSource = 'ambient';
    lastAmbientGazeDir = dir;
    state = 'PLAYING_GAZE';
    gazeHoldTimer = setTimeout(() => {
      gazeHoldTimer = null;
      if (disposed) return;
      if (activeGazeSource === 'ambient') {
        clearAmbientGazeNow(false);
      }
      if (state === 'PLAYING_GAZE') {
        state = 'READY';
        sync();
      }
    }, randomBetween(gazeHoldMinMs, gazeHoldMaxMs));
  }

  function runClipBeat(): void {
    if (disposed || (state !== 'READY' && state !== 'PLAYING_GAZE')) return;
    if (isHardSuspended() || isHardBusy() || isSoftBusyWithReset() || isSoftBlockedNoReset()) {
      sync();
      return;
    }

    const eng = getEngine();
    if (!eng || typeof eng.playClip !== 'function' || eng.isPlayingClip?.() || eng.loadingClip) {
      armReadyTimers();
      return;
    }

    const ts = nowFn();
    const slot = resolveIdleTimeSlot(ts);
    const hitChance = idleClipHitChanceForSlot(slot);
    if (randomFn() >= hitChance) {
      armReadyTimers();
      return;
    }

    // 坐姿仅放行明确支持当前坐姿的整理头发片段，具体匹配由策略执行。
    const seated = eng.currentPose && BLACKLISTED_POSES.has(eng.currentPose);
    const compat = resolveAmbientCompatibility(eng.currentExpression, seated ? null : eng.currentPose);
    if (compat === 'none') {
      reconcileEmotionRelaxTimer();
      armReadyTimers();
      return;
    }

    const silenceMs = Math.max(0, ts - silentSince);
    const weights = computeIdleClipWeights({
      slot,
      place: getPlace(),
      silenceMs,
      compat,
    });

    const clips = eng.getClips?.();
    const skin = opts.getSkin?.() ?? (eng.currentExpression?.startsWith('xmas_') ? 'christmas' : 'default');
    const choice = policy.pick({
      now: ts, silenceMs, slot, place: getPlace(), legacy: weights, compat, skin, pose: eng.currentPose,
      scene: opts.getSceneFeatures?.() ?? {}, lowEnd: opts.isLowEnd?.(), visible: isVisible(),
      owner: opts.ownsStage?.() ?? true, busy: isHardBusy(),
      available: id => {
        if (!engineHasClip(eng,id) || eng.isClipOnCooldown?.(id,ts)) return;
        const entry = clips?.[id] as ClipEntry | undefined;
        return { ...entry, skin: entry?.skin ?? (skin === 'default' ? skin : undefined) };
      },
    }, randomFn);
    if (!choice) {
      armReadyTimers();
      return;
    }
    const picked = choice.item;
    let cooldown = choice.cooldownMs;
    if (picked === 'yawn_tired') cooldown = slot === 'dawn' ? IDLE_YAWN_COOLDOWN_DAWN_MS : IDLE_YAWN_COOLDOWN_LATE_MS;
    if (picked === 'stretch') cooldown = slot === 'morning' ? IDLE_STRETCH_COOLDOWN_MORNING_MS : IDLE_STRETCH_COOLDOWN_DAY_MS;

    // 播放闲时片段前交出微视线
    clearAmbientGazeNow(false);
    clearGazeTimers();
    clearClipTimer();

    const seq = ++playSeq;
    playingOwnClipId = picked;
    playingOwnEngine = eng;
    ownClipStarted = false;
    state = 'PLAYING_CLIP';

    const settleOwnClip = (result: { completed: boolean; resetCooldown: boolean }) => {
      clearOwnClipTracking();
      if (state === 'PLAYING_CLIP') {
        state = 'COOLING';
      }
      if (result.completed) {
        lastClipId = picked;
        const doneAt = nowFn();
        policy.settle(picked, doneAt, true, cooldown);
        opts.onHistory?.();
        lastActivityAt = doneAt;
      } else if (result.resetCooldown) {
        policy.settle(picked, nowFn(), false, 0);
        lastActivityAt = nowFn() - Math.max(0, minIdleMs - 15000);
        opts.onHistory?.();
      }
      if (!disposed) {
        sync();
      }
    };

    const onFinished = (reason: ClipEndReason) => {
      if (seq !== playSeq) return;
      ++playSeq;
      settleOwnClip({
        completed: reason === 'finished',
        resetCooldown: true,
      });
    };

    const pickedEntry = clips?.[picked] as ClipEntry | undefined;
    const play = () => {
      if (disposed || seq !== playSeq) return;
      if (isHardBusy() || isHardSuspended() || isSoftBusyWithReset() || isSoftBlockedNoReset() ||
          eng.isPlayingClip?.() || eng.loadingClip || getEngine() !== eng) {
        settleOwnClip({ completed: false, resetCooldown: true });
        return;
      }
      try {
        const playOpts: PlayClipOptions = {
          managedCooldown: true,
          interruptOnSpeech: true,
          enterFadeMs: IDLE_CLIP_ENTER_FADE_MS,
          exitFadeMs: IDLE_CLIP_EXIT_FADE_MS,
          onComplete: onFinished,
        };
        if (pickedEntry?.fullFrame && pickedEntry?.loop) {
          playOpts.loop = false;
        }
        void Promise.resolve(eng.playClip!(picked, playOpts))
          .then((started) => {
            if (seq !== playSeq) return;
            if (started === false) {
              ++playSeq;
              settleOwnClip({ completed: false, resetCooldown: false });
              return;
            }
            ownClipStarted = true;
            if (!isPlayingOwnClip() && !disposed) {
              settleOwnClip({ completed: false, resetCooldown: true });
            }
          })
          .catch(() => {
            if (seq !== playSeq) return;
            ++playSeq;
            settleOwnClip({ completed: false, resetCooldown: false });
          });
      } catch {
        if (seq === playSeq) {
          ++playSeq;
          settleOwnClip({ completed: false, resetCooldown: false });
        }
      }
    };
    if ((picked === 'idle_window' || picked === 'idle_light' || picked === 'window_idle') && eng.hasGaze?.()) {
      getGazeController()?.setAmbientGaze('right', { minPointerIdleMs: gazePointerIdleMs });
      headTimer = setTimeout(() => { clearAmbientGazeNow(false); play(); }, frameDelay(randomFn));
    } else play();
  }

  function sync(): void {
    if (disposed) {
      state = 'SUSPENDED';
      return;
    }

    // 1. P0 硬暂停：关开关 / 减动效 / 窗口隐藏
    if (isHardSuspended()) {
      clearAllTimers();
      clearAmbientGazeNow(true);
      stopOwnClipIfPlaying();
      wasBusyWithReset = false;
      state = 'SUSPENDED';
      return;
    }

    // 2. P1/P2 硬忙碌：立刻打断闲时片段与微视线，退出时重置 45s 冷静期；
    //    等待回复主动触发的思索视线（up，1.2s）在纯等待回复窗口内保持对话控制权，不被同 tick 误清
    if (isHardBusy()) {
      const keepThinkingGaze = activeGazeSource === 'thinking' && allowsThinkingDialogueGaze();
      if (keepThinkingGaze) {
        clearAmbientTimers();
      } else {
        clearAllTimers();
        clearAmbientGazeNow(false);
      }
      stopOwnClipIfPlaying();
      wasBusyWithReset = true;
      state = 'BUSY';
      return;
    }

    // 3. 软忙碌（独处 / 舞台瞬时字幕）：不打断已播片段，但阻断新启动并在退出时重置 45s
    if (isSoftBusyWithReset()) {
      wasBusyWithReset = true;
      clearEmotionRelaxTimer();
      if (isPlayingOwnClip()) return;
      clearGazeTimers();
      clearClipTimer();
      clearAmbientGazeNow(false);
      state = 'BUSY';
      return;
    }

    // 4. 刚从忙碌态退出：重置 45s 冷静期（退出等待回复后残留的思索视线同步归位）
    if (wasBusyWithReset) {
      wasBusyWithReset = false;
      if (activeGazeSource === 'thinking') {
        clearAmbientGazeNow(false);
      }
      enterCooling(true);
      return;
    }

    // 5. 软暂停（登录弹窗 / 换装面板）：不打断已播片段，也不重置 45s 计时
    if (isSoftBlockedNoReset()) {
      clearEmotionRelaxTimer();
      if (isPlayingOwnClip()) return;
      clearGazeTimers();
      clearClipTimer();
      clearAmbientGazeNow(false);
      state = 'BUSY';
      return;
    }

    // 6. 正在播自己的闲时片段或微视线：保持当前态
    if (isPlayingOwnClip() || (state === 'PLAYING_GAZE' && activeGazeSource === 'ambient' && gazeHoldTimer !== null)) {
      return;
    }

    // 7. 判断是否已过 45s 冷静期
    const idleElapsed = nowFn() - lastActivityAt;
    if (idleElapsed < minIdleMs) {
      enterCooling(false);
      return;
    }

    clearCoolingTimer();
    state = 'READY';
    armReadyTimers();
    reconcileEmotionRelaxTimer();
  }

  function recordInteraction(interactionOpts?: { interrupt?: boolean }): void {
    if (disposed) return;
    lastActivityAt = silentSince = nowFn();
    clearAmbientGazeNow(false);
    if (interactionOpts?.interrupt) {
      stopOwnClipIfPlaying();
    }
    if (isHardSuspended()) {
      clearAllTimers();
      state = 'SUSPENDED';
      return;
    }
    if (isHardBusy() || isSoftBusyWithReset()) {
      clearAmbientTimers();
      wasBusyWithReset = true;
      state = 'BUSY';
      return;
    }
    if (!isPlayingOwnClip()) {
      enterCooling(false);
    }
  }

  function onPointerMove(): void {
    if (disposed) return;
    clearDialogueGazeTimer();
    clearGazeHoldTimer();
    activeGazeSource = 'none';
    if (state === 'PLAYING_GAZE') {
      state = 'READY';
      armReadyTimers();
    }
  }

  function nudgeDialogueGaze(trigger: DialogueGazeTrigger): boolean {
    if (disposed || !isEnabled() || isReducedMotion() || !isVisible()) return false;
    const eng = getEngine();
    const gazeCtrl = getGazeController();
    if (!eng?.hasGaze?.() || !gazeCtrl) return false;

    if (trigger === 'speaking' || trigger === 'reply') {
      const wasPlayingGaze = state === 'PLAYING_GAZE';
      clearAmbientGazeNow(true);
      if (wasPlayingGaze) {
        state = 'READY';
        sync();
      }
      return true;
    }

    if (trigger === 'typing') {
      if (eng.isPlayingClip?.() || isSpeaking() || isSingingEmotion(getEmotion())) {
        return false;
      }
      const ts = nowFn();
      if (ts - lastTypingGazeAt < DIALOGUE_TYPING_GAZE_COOLDOWN_MS) return false;
      const applied = gazeCtrl.setAmbientGaze('down', { minPointerIdleMs: 1_500 });
      if (!applied) return false;
      clearGazeHoldTimer();
      if (state === 'PLAYING_GAZE') {
        state = 'READY';
        armReadyTimers();
      }
      activeGazeSource = 'typing';
      lastTypingGazeAt = ts;
      clearDialogueGazeTimer();
      dialogueGazeTimer = setTimeout(() => {
        dialogueGazeTimer = null;
        if (activeGazeSource === 'typing') {
          clearAmbientGazeNow(false);
        }
      }, DIALOGUE_TYPING_GAZE_HOLD_MS);
      return true;
    }

    if (trigger === 'thinking') {
      if (isPlayingOwnClip()) {
        stopOwnClipIfPlaying();
        lastActivityAt = silentSince = nowFn();
        sync();
      }
      if (eng.isPlayingClip?.() || isNonThinkingHardBusy()) {
        return false;
      }
      const applied = gazeCtrl.setAmbientGaze('up', { minPointerIdleMs: 1_000 });
      if (!applied) return false;
      clearGazeHoldTimer();
      if (state === 'PLAYING_GAZE') {
        state = 'READY';
        armReadyTimers();
      }
      activeGazeSource = 'thinking';
      clearDialogueGazeTimer();
      dialogueGazeTimer = setTimeout(() => {
        dialogueGazeTimer = null;
        if (activeGazeSource === 'thinking') {
          clearAmbientGazeNow(false);
        }
      }, DIALOGUE_THINKING_GAZE_HOLD_MS);
      return true;
    }

    return false;
  }

  function attach(): () => void {
    detachListeners?.();
    attached = true;
    lastActivityAt = silentSince = nowFn();

    const onVisibility = () => {
      if (typeof document === 'undefined') return;
      if (document.visibilityState === 'hidden') {
        sync();
      } else if (document.visibilityState === 'visible') {
        // 回到前台后重置冷静期，把首帧让给 wake_up / turn_side
        lastActivityAt = silentSince = nowFn();
        sync();
      }
    };

    const onAppState = (e: Event) => {
      const active = (e as CustomEvent<{ active?: boolean }>).detail?.active;
      if (active === false) {
        appActive = false;
        sync();
      } else if (active === true) {
        appActive = true;
        lastActivityAt = silentSince = nowFn();
        sync();
      }
    };

    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', onVisibility);
    }
    if (typeof window !== 'undefined') {
      window.addEventListener('amadeus:appstate', onAppState);
    }

    sync();

    const detach = () => {
      if (typeof document !== 'undefined') {
        document.removeEventListener('visibilitychange', onVisibility);
      }
      if (typeof window !== 'undefined') {
        window.removeEventListener('amadeus:appstate', onAppState);
      }
      if (detachListeners === detach) {
        detachListeners = null;
      }
      attached = false;
    };
    detachListeners = detach;
    return detach;
  }

  function dispose(): void {
    if (disposed) return;
    disposed = true;
    detachListeners?.();
    detachListeners = null;
    clearAllTimers();
    clearAmbientGazeNow(false);
    stopOwnClipIfPlaying();
    state = 'SUSPENDED';
    attached = false;
  }

  // 未显式 attach 前（单测直接调用 sync 时）也可直接驱动
  void attached;

  return {
    get state(): IdleAmbientState {
      return state;
    },
    get lastClipId(): string | null {
      return lastClipId;
    },
    sync,
    recordInteraction,
    onPointerMove,
    nudgeDialogueGaze,
    attach,
    dispose,
  };
}
