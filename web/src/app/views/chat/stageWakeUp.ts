import type { Emotion } from '@/app/services/websocket/types';
import { isSingingEmotion, prefersReducedMotion } from '@/app/stage';
import { stageBus } from '@/app/stage/bus';

/** 「她醒来」AI 预制片段 ID（manifest.clips.wake_up：eyes_closed → normal） */
export const WAKE_UP_CLIP_ID = 'wake_up';

/** 页面/窗口不活跃超过该时长后恢复可见时触发一次 wake_up（默认 5 分钟） */
export const WAKE_UP_INACTIVE_THRESHOLD_MS = 5 * 60 * 1000;

export interface StageWakeUpEngine {
  playClip?: (id: string, opts?: { ignoreCooldown?: boolean; ignoreReducedMotion?: boolean }) => unknown;
  isPlayingClip?: () => boolean;
}

export interface StageWakeUpOptions {
  getEngine?: () => StageWakeUpEngine | null | undefined;
  getEmotion?: () => Emotion | null | undefined;
  isSpeaking?: () => boolean;
  isRecording?: () => boolean;
  /** 触发唤醒所需的最短不活跃时长（毫秒），默认 5 分钟 */
  thresholdMs?: number;
  /** 未达到 wake_up 阈值就恢复可见时的回调（供主窗被唤起播 turn_side 使用，不与 wake_up 冲突） */
  onShortReactivate?: (elapsedMs: number) => void;
  now?: () => number;
  isReducedMotion?: () => boolean;
}

export interface StageWakeUpController {
  /** 记录页面进入隐藏/最小化/后台状态 */
  markInactive(): void;
  /** 记录页面恢复可见或主窗重新展示；达到阈值且满足条件时触发 wake_up */
  markActive(): boolean;
  /** 绑定 document visibilitychange 与 window amadeus:appstate 监听，返回解绑函数 */
  attach(): () => void;
  /** 解绑所有监听并重置状态 */
  dispose(): void;
}

/**
 * 舞台「她醒来」触发器：
 * - 页面隐藏 / 主窗最小化或切到后台时记下开始不活跃时间戳
 * - 恢复可见（`visibilitychange` visible 或主窗 show 对应的 `amadeus:appstate` active）
 *   且不活跃时长 ≥ 5 分钟时，调用 `engine.playClip('wake_up')`
 * - `prefersReducedMotion`、说话中、录音中、唱歌中、或已有片段播放时跳过
 * - 重复触发由单次消费 `inactiveSince` + manifest `cooldownMs`（20s）双保险防抖
 */
export function createStageWakeUpController(
  opts: StageWakeUpOptions = {},
): StageWakeUpController {
  const getEngine = opts.getEngine ?? (() => stageBus.engine);
  const getEmotion = opts.getEmotion ?? (() => 'neutral');
  const isSpeaking = opts.isSpeaking ?? (() => false);
  const isRecording = opts.isRecording ?? (() => false);
  const thresholdMs = Math.max(0, opts.thresholdMs ?? WAKE_UP_INACTIVE_THRESHOLD_MS);
  const now = opts.now ?? (() => Date.now());
  const isReducedMotion = opts.isReducedMotion ?? prefersReducedMotion;

  let inactiveSince: number | null = null;
  let detachListeners: (() => void) | null = null;

  function markInactive(): void {
    if (inactiveSince === null) {
      inactiveSince = now();
    }
  }

  function markActive(): boolean {
    if (inactiveSince === null) return false;
    const elapsed = now() - inactiveSince;
    inactiveSince = null;
    if (elapsed < thresholdMs) {
      try {
        opts.onShortReactivate?.(elapsed);
      } catch {
        // ignore
      }
      return false;
    }
    if (isReducedMotion()) return false;
    if (isSpeaking() || isRecording() || isSingingEmotion(getEmotion())) return false;

    const engine = getEngine();
    if (!engine || typeof engine.playClip !== 'function') return false;
    if (engine.isPlayingClip?.()) return false;

    try {
      void Promise.resolve(engine.playClip(WAKE_UP_CLIP_ID)).catch(() => {});
      return true;
    } catch {
      return false;
    }
  }

  function attach(): () => void {
    detachListeners?.();

    if (typeof document !== 'undefined' && document.visibilityState === 'hidden') {
      markInactive();
    }

    const onVisibilityChange = () => {
      if (typeof document === 'undefined') return;
      if (document.visibilityState === 'hidden') {
        markInactive();
      } else if (document.visibilityState === 'visible') {
        markActive();
      }
    };

    const onAppState = (e: Event) => {
      const active = (e as CustomEvent<{ active?: boolean }>).detail?.active;
      if (active === false) {
        markInactive();
      } else if (active === true) {
        markActive();
      }
    };

    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', onVisibilityChange);
    }
    if (typeof window !== 'undefined') {
      window.addEventListener('amadeus:appstate', onAppState);
    }

    const detach = () => {
      if (typeof document !== 'undefined') {
        document.removeEventListener('visibilitychange', onVisibilityChange);
      }
      if (typeof window !== 'undefined') {
        window.removeEventListener('amadeus:appstate', onAppState);
      }
      if (detachListeners === detach) {
        detachListeners = null;
      }
    };
    detachListeners = detach;
    return detach;
  }

  function dispose(): void {
    detachListeners?.();
    detachListeners = null;
    inactiveSince = null;
  }

  return {
    markInactive,
    markActive,
    attach,
    dispose,
  };
}
