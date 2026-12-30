import type { Emotion } from '@/app/services/websocket/types';
import {
  isSingingEmotion,
  prefersReducedMotion,
  type ClipEndReason,
  type PlayClipOptions,
} from '@/app/stage';
import { stageBus } from '@/app/stage/bus';

/** 实时通话 / 聆听录音期间的闭嘴倾听循环（manifest.clips.listen_tilt） */
export const VOICE_LISTEN_TILT_CLIP = 'listen_tilt';
/** 发送消息后等待回复（闭嘴窗口）的思考循环（manifest.clips.thinking_loop） */
export const VOICE_THINKING_LOOP_CLIP = 'thinking_loop';
/** 等待回复进入 thinking_loop 前的防抖延迟（400ms，避免秒回闪烁） */
export const VOICE_THINKING_DEBOUNCE_MS = 400;

export type VoicePresenceMode = 'idle' | 'listening' | 'thinking';

export interface StageVoicePresenceEngine {
  readonly currentClip?: string | null;
  playClip?: (id: string, opts?: PlayClipOptions) => unknown;
  stopClip?: () => void;
  isPlayingClip?: () => boolean;
  hasClip?: (id: string) => boolean;
  getClips?: () => Record<string, unknown>;
}

export interface StageVoicePresenceOptions {
  getEngine?: () => StageVoicePresenceEngine | null | undefined;
  isRecording: () => boolean;
  isMuted?: () => boolean;
  isSpeaking: () => boolean;
  isAwaitingReply: () => boolean;
  isFocusing?: () => boolean;
  getEmotion?: () => Emotion | null | undefined;
  isVisible?: () => boolean;
  isReducedMotion?: () => boolean;
  thinkingDebounceMs?: number;
}

export interface StageVoicePresenceController {
  readonly mode: VoicePresenceMode;
  readonly activeClipId: string | null;
  /** 根据最新录音/静音/说话/思考/专注态同步播或停 listen_tilt / thinking_loop */
  sync(): void;
  /** 引擎挂载就绪后立刻按当前状态对齐 */
  onEngineReady(): void;
  /** 清理防抖定时器并停止本控制器正在播放的循环片段 */
  dispose(): void;
}

function defaultIsVisible(): boolean {
  if (typeof document === 'undefined') return true;
  return document.visibilityState !== 'hidden';
}

function engineSupportsClip(engine: StageVoicePresenceEngine, id: string): boolean {
  if (typeof engine.hasClip === 'function') return engine.hasClip(id);
  if (typeof engine.getClips === 'function') {
    const map = engine.getClips();
    return Boolean(map && Object.prototype.hasOwnProperty.call(map, id));
  }
  return true;
}

/**
 * 对话/通话体态控制器（供 StageView 与 TogetherView 共用，§7.1）：
 * - `awaitingReply && !speaking && !recording` 持续超过 400ms → 播 `thinking_loop`（loop + interruptOnSpeech）
 * - `recording && !muted && !speaking && !awaitingReply` → 播 `listen_tilt`（loop + interruptOnSpeech）
 * - 开口说话 / 静音 / 专注 / 唱歌 / 减动效 / 隐藏时立即停止自身循环让位实时口型
 * - manifest 未提供 `listen_tilt` 或 `thinking_loop` 时静默降级，不改变静态立绘、绝不抛错
 */
export function createStageVoicePresenceController(
  opts: StageVoicePresenceOptions,
): StageVoicePresenceController {
  const getEngine = opts.getEngine ?? (() => stageBus.engine);
  const isMuted = opts.isMuted ?? (() => false);
  const isFocusing = opts.isFocusing ?? (() => false);
  const getEmotion = opts.getEmotion ?? (() => 'neutral');
  const isVisible = opts.isVisible ?? defaultIsVisible;
  const isReducedMotion = opts.isReducedMotion ?? prefersReducedMotion;
  const thinkingDebounceMs = Math.max(0, opts.thinkingDebounceMs ?? VOICE_THINKING_DEBOUNCE_MS);

  let mode: VoicePresenceMode = 'idle';
  let activeClipId: string | null = null;
  let thinkingTimer: ReturnType<typeof setTimeout> | null = null;
  let playSeq = 0;
  let disposed = false;

  function clearThinkingTimer(): void {
    if (thinkingTimer !== null) {
      clearTimeout(thinkingTimer);
      thinkingTimer = null;
    }
  }

  function stopOwnClip(): void {
    if (!activeClipId) return;
    const ownId = activeClipId;
    activeClipId = null;
    ++playSeq;
    const eng = getEngine();
    if (eng && typeof eng.stopClip === 'function') {
      if (!eng.currentClip || eng.currentClip === ownId) {
        try {
          eng.stopClip();
        } catch {
          // ignore
        }
      }
    }
  }

  function isBlocked(): boolean {
    return (
      disposed ||
      isReducedMotion() ||
      !isVisible() ||
      isFocusing() ||
      opts.isSpeaking() ||
      isSingingEmotion(getEmotion())
    );
  }

  function startPresenceClip(clipId: string, nextMode: 'listening' | 'thinking'): void {
    if (isBlocked()) return;
    const eng = getEngine();
    if (!eng || typeof eng.playClip !== 'function') return;
    if (!engineSupportsClip(eng, clipId)) return;

    // 切到另一条体态片段前先停掉本控制器自己的前一条
    if (activeClipId && activeClipId !== clipId) {
      stopOwnClip();
    }
    if (activeClipId === clipId && eng.currentClip === clipId) {
      mode = nextMode;
      return;
    }
    // 绝不抢占外部高优片段（如专注/手势/唤醒）
    if (eng.isPlayingClip?.() && eng.currentClip !== activeClipId) {
      return;
    }

    const seq = ++playSeq;
    activeClipId = clipId;
    mode = nextMode;

    const onComplete = (_reason: ClipEndReason) => {
      if (seq !== playSeq) return;
      activeClipId = null;
      mode = 'idle';
    };

    try {
      void Promise.resolve(
        eng.playClip(clipId, {
          loop: true,
          interruptOnSpeech: true,
          onComplete,
        }),
      )
        .then((started) => {
          if (seq !== playSeq) return;
          if (started === false) {
            activeClipId = null;
            mode = 'idle';
          }
        })
        .catch(() => {
          if (seq !== playSeq) return;
          activeClipId = null;
          mode = 'idle';
        });
    } catch {
      if (seq === playSeq) {
        activeClipId = null;
        mode = 'idle';
      }
    }
  }

  function sync(): void {
    if (isBlocked()) {
      clearThinkingTimer();
      stopOwnClip();
      mode = 'idle';
      return;
    }

    const awaiting = opts.isAwaitingReply();
    const recording = opts.isRecording();
    const muted = isMuted();

    // 思考窗口优先（用户发完消息等待首字）
    if (awaiting && !recording) {
      if (activeClipId === VOICE_LISTEN_TILT_CLIP) {
        stopOwnClip();
      }
      if (activeClipId === VOICE_THINKING_LOOP_CLIP) {
        mode = 'thinking';
        return;
      }
      if (thinkingTimer === null) {
        if (thinkingDebounceMs === 0) {
          startPresenceClip(VOICE_THINKING_LOOP_CLIP, 'thinking');
        } else {
          thinkingTimer = setTimeout(() => {
            thinkingTimer = null;
            if (!isBlocked() && opts.isAwaitingReply() && !opts.isRecording()) {
              startPresenceClip(VOICE_THINKING_LOOP_CLIP, 'thinking');
            }
          }, thinkingDebounceMs);
        }
      }
      return;
    }

    clearThinkingTimer();

    // 倾听窗口（录音未静音、未说话、未等回复）
    if (recording && !muted && !awaiting) {
      if (activeClipId === VOICE_THINKING_LOOP_CLIP) {
        stopOwnClip();
      }
      startPresenceClip(VOICE_LISTEN_TILT_CLIP, 'listening');
      return;
    }

    // 其他情况（空闲 / 已静音 / 同时录音且等回复）：退出体态循环
    stopOwnClip();
    mode = 'idle';
  }

  function onEngineReady(): void {
    if (!disposed) sync();
  }

  function dispose(): void {
    if (disposed) return;
    disposed = true;
    clearThinkingTimer();
    stopOwnClip();
    mode = 'idle';
  }

  return {
    get mode(): VoicePresenceMode {
      return mode;
    },
    get activeClipId(): string | null {
      return activeClipId;
    },
    sync,
    onEngineReady,
    dispose,
  };
}
