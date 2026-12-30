import { ref } from 'vue';
import type { Emotion } from '@/app/services/websocket/types';
import { isSingingEmotion, prefersReducedMotion, type PlayClipOptions } from '@/app/stage';
import { stageBus } from '@/app/stage/bus';

/** 冷启动 / 新登录进入舞台入场片段（manifest.clips.enter） */
export const ENTER_CLIP_ID = 'enter';
/** 本次会话首次进入舞台打招呼片段（manifest.clips.wave_hello） */
export const WAVE_HELLO_CLIP_ID = 'wave_hello';
/** 深夜空闲打哈欠片段（manifest.clips.yawn_tired） */
export const YAWN_TIRED_CLIP_ID = 'yawn_tired';
/** 热键唤起 dialog.focusInput 或主窗短时唤起回头片段（manifest.clips.turn_side） */
export const TURN_SIDE_CLIP_ID = 'turn_side';

/** 深夜触发打哈欠所需的舞台无交互空闲时长（3 分钟） */
export const YAWN_TIRED_IDLE_MS = 3 * 60 * 1000;
/** 深夜打哈欠冷却时长（30 分钟，防止反复打扰） */
export const YAWN_TIRED_COOLDOWN_MS = 30 * 60 * 1000;
/** 深夜空闲轮询周期（1 分钟） */
export const YAWN_TIRED_CHECK_INTERVAL_MS = 60 * 1000;
/** turn_side 冷却时长（15 秒，避免热键与主窗唤起连发重复） */
export const TURN_SIDE_COOLDOWN_MS = 15 * 1000;
/** 主窗从后台唤起触发 turn_side 的最短隐藏时长（1 秒，避开瞬时失焦抖动） */
export const TURN_SIDE_MIN_INACTIVE_MS = 1000;

export interface StageClipTriggerEngine {
  playClip?: (id: string, opts?: PlayClipOptions) => unknown;
  isPlayingClip?: () => boolean;
  hasClip?: (id: string) => boolean;
}

export interface StageClipTriggersOptions {
  getEngine?: () => StageClipTriggerEngine | null | undefined;
  isLoggedIn?: () => boolean;
  isConnected?: () => boolean;
  getEmotion?: () => Emotion | null | undefined;
  isSpeaking?: () => boolean;
  isRecording?: () => boolean;
  isAwaitingReply?: () => boolean;
  isFocusing?: () => boolean;
  isVisible?: () => boolean;
  isReducedMotion?: () => boolean;
  /** 开机 AmBootLogo 是否仍在显示（true 时推迟 enter / wave_hello 直到退场） */
  isBootLogoVisible?: () => boolean;
  /** 本次进场是否优先播 enter 片段（冷启动结束 / 登录后首进为 true，否则回落 wave_hello） */
  preferEnterClip?: () => boolean;
  /** 是否启动独立的深夜 yawn_tired 定时轮询；由 stageIdleAmbient 统一调度时传 false 避免双定时器 */
  enableYawnTimer?: boolean;
  now?: () => number;
  yawnIdleMs?: number;
  yawnCooldownMs?: number;
  yawnCheckIntervalMs?: number;
  turnSideCooldownMs?: number;
  turnSideMinInactiveMs?: number;
}

export interface StageClipTriggersController {
  /** 冷启动 AmBootLogo 退场或刚登录首次进入舞台时优先播 enter，缺失或非冷启首登回落 wave_hello */
  tryEntryIntro(): boolean;
  /** 本次会话首次进入舞台（已登录或已连接）播一次 wave_hello */
  tryWaveHello(): boolean;
  /** 引擎就绪时尝试播入场（enter / wave_hello），或消费挂起的 turn_side */
  onEngineReady(): void;
  /** 记录一次舞台交互以刷新深夜空闲计时 */
  recordActivity(): void;
  /** 立即评估是否满足深夜（23:00–02:00）空闲条件并播 yawn_tired */
  checkYawnTired(): boolean;
  /** 收到 dialog.focusInput 或主窗唤起时播 turn_side */
  triggerTurnSide(opts?: { queueIfNotReady?: boolean }): boolean;
  /** 主窗短时后台返回（未触发 wake_up）时播 turn_side */
  onShortWindowReactivate(elapsedMs: number): boolean;
  /** 启动深夜空闲检查定时器（enableYawnTimer=true 时） */
  attach(): () => void;
  /** 清理定时器 */
  dispose(): void;
}

/** 会话级标记：整个 App 会话内入场/打招呼（enter 或 wave_hello）最多触发一次（切页回舞台不重复） */
let waveHelloPlayedInSession = false;

/** 全局响应态：开机 AmBootLogo 是否仍在屏幕上（AppShell 驱动，避免 enter 在黑屏 logo 下白播） */
export const bootLogoVisible = ref(false);
/** 冷启动（播过 bootLogo）或刚从登录页登录成功进入舞台时置 true，优先播一次 enter 片段 */
let enterIntroPreferred = false;

export function markBootLogoActive(active: boolean): void {
  bootLogoVisible.value = active;
  if (active) {
    enterIntroPreferred = true;
  }
}

export function markFreshLoginEntry(): void {
  enterIntroPreferred = true;
}

export function isBootLogoActive(): boolean {
  return bootLogoVisible.value;
}

export function shouldPreferEnterClip(): boolean {
  return enterIntroPreferred;
}

export function resetStageWaveHelloSessionForTests(): void {
  waveHelloPlayedInSession = false;
  bootLogoVisible.value = false;
  enterIntroPreferred = false;
}

/**
 * 判断本地时间是否处于深夜打哈欠窗口：23:00–02:00（即 23:00:00 至次日 01:59:59）。
 */
export function isLateNightYawnTime(nowOrDate: number | Date = Date.now()): boolean {
  const d = nowOrDate instanceof Date ? nowOrDate : new Date(nowOrDate);
  const hour = d.getHours();
  return hour >= 23 || hour < 2;
}

function defaultIsVisible(): boolean {
  if (typeof document === 'undefined') return true;
  return document.visibilityState !== 'hidden';
}

/**
 * 舞台批次 A/B 场景触发控制器（纯逻辑，不依赖 DOM）：
 * - wave_hello：本次会话首次进入舞台（已登录/已连接且引擎就绪，一次）
 * - yawn_tired：本地时间 23:00–02:00 且舞台可见并空闲 ≥ 3 分钟，30 分钟冷却
 * - turn_side：热键唤起（dialog.focusInput）或主窗短时唤起（未触发 wake_up），15 秒冷却
 *
 * 所有片段统一走 engine.playClip()，素材未落库时静默返回 false，绝不抛错。
 */
export function createStageClipTriggersController(
  opts: StageClipTriggersOptions = {},
): StageClipTriggersController {
  const getEngine = opts.getEngine ?? (() => stageBus.engine);
  const isLoggedIn = opts.isLoggedIn ?? (() => false);
  const isConnected = opts.isConnected ?? (() => false);
  const getEmotion = opts.getEmotion ?? (() => 'neutral');
  const isSpeaking = opts.isSpeaking ?? (() => false);
  const isRecording = opts.isRecording ?? (() => false);
  const isAwaitingReply = opts.isAwaitingReply ?? (() => false);
  const isFocusing = opts.isFocusing ?? (() => false);
  const isVisible = opts.isVisible ?? defaultIsVisible;
  const isReducedMotion = opts.isReducedMotion ?? prefersReducedMotion;
  const isBootLogoVisible = opts.isBootLogoVisible ?? isBootLogoActive;
  const preferEnterClip = opts.preferEnterClip ?? shouldPreferEnterClip;
  const enableYawnTimer = opts.enableYawnTimer ?? true;
  const now = opts.now ?? (() => Date.now());

  const yawnIdleMs = Math.max(0, opts.yawnIdleMs ?? YAWN_TIRED_IDLE_MS);
  const yawnCooldownMs = Math.max(0, opts.yawnCooldownMs ?? YAWN_TIRED_COOLDOWN_MS);
  const yawnCheckIntervalMs = Math.max(1000, opts.yawnCheckIntervalMs ?? YAWN_TIRED_CHECK_INTERVAL_MS);
  const turnSideCooldownMs = Math.max(0, opts.turnSideCooldownMs ?? TURN_SIDE_COOLDOWN_MS);
  const turnSideMinInactiveMs = Math.max(0, opts.turnSideMinInactiveMs ?? TURN_SIDE_MIN_INACTIVE_MS);

  let lastActivityAt = now();
  let lastYawnAt = -Infinity;
  let lastTurnSideAt = -Infinity;
  let pendingTurnSide = false;
  let yawnTimer: ReturnType<typeof setInterval> | null = null;
  let disposed = false;

  function isStageBusyForAmbientClip(): boolean {
    return (
      disposed ||
      isReducedMotion() ||
      isSpeaking() ||
      isRecording() ||
      isAwaitingReply() ||
      isFocusing() ||
      isSingingEmotion(getEmotion())
    );
  }

  function safePlayClip(clipId: string): boolean {
    const engine = getEngine();
    if (!engine || typeof engine.playClip !== 'function') return false;
    if (engine.isPlayingClip?.()) return false;
    try {
      void Promise.resolve(engine.playClip(clipId)).catch(() => {});
      return true;
    } catch {
      return false;
    }
  }

  function tryWaveHello(): boolean {
    if (waveHelloPlayedInSession) return false;
    if (isBootLogoVisible()) return false;
    if (!isLoggedIn() && !isConnected()) return false;
    if (isStageBusyForAmbientClip()) return false;
    const engine = getEngine();
    if (!engine || typeof engine.playClip !== 'function') return false;
    if (engine.isPlayingClip?.()) return false;

    waveHelloPlayedInSession = true;
    enterIntroPreferred = false;
    pendingTurnSide = false;
    try {
      void Promise.resolve(engine.playClip(WAVE_HELLO_CLIP_ID)).catch(() => {});
      return true;
    } catch {
      return false;
    }
  }

  function tryEntryIntro(): boolean {
    if (waveHelloPlayedInSession) return false;
    if (isBootLogoVisible()) return false;
    if (!isLoggedIn() && !isConnected()) return false;
    if (isStageBusyForAmbientClip()) return false;
    const engine = getEngine();
    if (!engine || typeof engine.playClip !== 'function') return false;
    if (engine.isPlayingClip?.()) return false;

    const wantEnter = preferEnterClip();
    const canEnter =
      wantEnter &&
      (typeof engine.hasClip !== 'function' || engine.hasClip(ENTER_CLIP_ID));

    if (canEnter) {
      waveHelloPlayedInSession = true;
      enterIntroPreferred = false;
      pendingTurnSide = false;
      try {
        void Promise.resolve(engine.playClip(ENTER_CLIP_ID))
          .then((played) => {
            if (played === false && !disposed && !engine.isPlayingClip?.() && !isStageBusyForAmbientClip()) {
              void Promise.resolve(engine.playClip?.(WAVE_HELLO_CLIP_ID)).catch(() => {});
            }
          })
          .catch(() => {
            if (!disposed && !engine.isPlayingClip?.() && !isStageBusyForAmbientClip()) {
              void Promise.resolve(engine.playClip?.(WAVE_HELLO_CLIP_ID)).catch(() => {});
            }
          });
        return true;
      } catch {
        return false;
      }
    }

    return tryWaveHello();
  }

  function recordActivity(): void {
    lastActivityAt = now();
  }

  function checkYawnTired(): boolean {
    const ts = now();
    if (!isVisible()) return false;
    if (!isLateNightYawnTime(ts)) return false;
    if (ts - lastActivityAt < yawnIdleMs) return false;
    if (yawnCooldownMs > 0 && ts - lastYawnAt < yawnCooldownMs) return false;
    if (isStageBusyForAmbientClip()) return false;

    if (!safePlayClip(YAWN_TIRED_CLIP_ID)) return false;
    lastYawnAt = ts;
    return true;
  }

  function triggerTurnSide(triggerOpts?: { queueIfNotReady?: boolean }): boolean {
    const ts = now();
    if (turnSideCooldownMs > 0 && ts - lastTurnSideAt < turnSideCooldownMs) return false;
    if (isStageBusyForAmbientClip()) return false;

    const engine = getEngine();
    if (!engine || typeof engine.playClip !== 'function') {
      if (triggerOpts?.queueIfNotReady) pendingTurnSide = true;
      return false;
    }
    if (engine.isPlayingClip?.()) return false;

    pendingTurnSide = false;
    lastTurnSideAt = ts;
    try {
      void Promise.resolve(engine.playClip(TURN_SIDE_CLIP_ID)).catch(() => {});
      return true;
    } catch {
      return false;
    }
  }

  function onShortWindowReactivate(elapsedMs: number): boolean {
    if (elapsedMs < turnSideMinInactiveMs) return false;
    return triggerTurnSide();
  }

  function onEngineReady(): void {
    if (tryEntryIntro()) return;
    if (pendingTurnSide) {
      pendingTurnSide = false;
      triggerTurnSide();
    }
  }

  function attach(): () => void {
    if (yawnTimer !== null) {
      clearInterval(yawnTimer);
      yawnTimer = null;
    }
    lastActivityAt = now();
    if (!enableYawnTimer) {
      return () => {};
    }
    yawnTimer = setInterval(() => {
      checkYawnTired();
    }, yawnCheckIntervalMs);
    return () => {
      if (yawnTimer !== null) {
        clearInterval(yawnTimer);
        yawnTimer = null;
      }
    };
  }

  function dispose(): void {
    disposed = true;
    pendingTurnSide = false;
    if (yawnTimer !== null) {
      clearInterval(yawnTimer);
      yawnTimer = null;
    }
  }

  return {
    tryEntryIntro,
    tryWaveHello,
    onEngineReady,
    recordActivity,
    checkYawnTired,
    triggerTurnSide,
    onShortWindowReactivate,
    attach,
    dispose,
  };
}
