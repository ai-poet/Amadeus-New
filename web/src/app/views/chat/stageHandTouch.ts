import { playSfx } from '@/app/services/audio/sfx';
import type { Emotion } from '@/app/services/websocket/types';
import { isSingingEmotion, prefersReducedMotion } from '@/app/stage';
import { stageBus } from '@/app/stage/bus';
import {
  pickPetTouchQuote,
  STAGE_PET_TOUCH_EMOTION,
  STAGE_PET_TOUCH_MOTION,
  STAGE_PET_TOUCH_SFX,
  type HandGesture,
  type HandTrackingSample,
} from '@/app/composables/useHandTracking';

export const STAGE_PET_TOUCH_CLIP: Readonly<Record<HandGesture, string>> = {
  pet: 'pet_react',
  poke: 'poke_react',
  stroke: 'shy_react',
};

/** 连续被戳（冷却/重复窗口内再戳）触发抱臂傲娇片段 */
export const STAGE_POKE_REPEAT_CLIP = 'arms_crossed';
export const STAGE_POKE_REPEAT_WINDOW_MS = 20_000;
/** stroke 连续摸触发 shy_react 的冷却时长（冷却内不重复触发） */
export const STAGE_STROKE_SHY_COOLDOWN_MS = 20_000;

export interface StageHandTouchEngine {
  playMotion: (action: string) => unknown;
  playClip?: (id: string, opts?: { ignoreCooldown?: boolean; ignoreReducedMotion?: boolean }) => unknown;
  isPlayingClip?: () => boolean;
  resetIdleTimer?: () => void;
}

export interface StageHandTouchResult {
  gesture: HandGesture;
  motion: 'cheer' | 'surprise';
  emotion: 'happy' | 'angry';
  text: string;
  sfx: string;
  /** 本次尝试播放的 AI 预制片段 ID（冷却/受限时为 null） */
  clipId?: string | null;
}

export interface StageHandTouchOptions {
  getEngine?: () => StageHandTouchEngine | null | undefined;
  getEmotion: () => Emotion;
  setEmotion: (emotion: Emotion) => void;
  isSpeaking: () => boolean;
  isRecording: () => boolean;
  onSubtitle: (text: string, fading: boolean) => void;
  onRipple?: (ripple: { x: number; y: number; gesture: HandGesture }) => void;
  playAudio?: (file: string, opts?: { volume?: number }) => void;
  random?: () => number;
  now?: () => number;
  subtitleDurationMs?: number;
  /** 连续被戳判定窗口（ms），默认 20s（与 poke_react 冷却对齐） */
  pokeRepeatWindowMs?: number;
  /** stroke 触发 shy_react 的冷却时长（ms），默认 20s */
  strokeShyCooldownMs?: number;
}

export interface StageHandTouchHandler {
  trigger(sample: Pick<HandTrackingSample, 'gesture' | 'x' | 'y'>): StageHandTouchResult | null;
  dispose(): void;
}

const DEFAULT_SUBTITLE_DURATION_MS = 4000;
const SUBTITLE_FADE_TAIL_MS = 450;

/**
 * 主窗舞台「摄像头摸立绘」命中处理器：
 * 1. 优先播放 AI 预制片段：pet → pet_react、poke → poke_react（窗口内连续再戳 → arms_crossed）、
 *    stroke → shy_react（冷却内不重复）；片段缺失/冷却/reduced-motion 时优雅回落 playMotion('cheer' | 'surprise')
 * 2. 经 chat.setEmotion 切表情（happy / angry），~4s 无人打断时恢复原表情
 * 3. 在舞台字幕（stage__say）显示红莉栖口吻台词（随机不重复），~4s 淡出
 * 4. 播放轻音量现有语音/音效（说话或录音中自动跳过）
 */
export function createStageHandTouchHandler(opts: StageHandTouchOptions): StageHandTouchHandler {
  const getEngine = opts.getEngine ?? (() => stageBus.engine);
  const playAudio = opts.playAudio ?? playSfx;
  const nowFn = opts.now ?? (() => Date.now());
  const durationMs = Math.max(800, opts.subtitleDurationMs ?? DEFAULT_SUBTITLE_DURATION_MS);
  const pokeRepeatWindowMs = Math.max(0, opts.pokeRepeatWindowMs ?? STAGE_POKE_REPEAT_WINDOW_MS);
  const strokeShyCooldownMs = Math.max(0, opts.strokeShyCooldownMs ?? STAGE_STROKE_SHY_COOLDOWN_MS);

  const lastQuote: Partial<Record<HandGesture, string>> = {};
  let fadeTimer: ReturnType<typeof setTimeout> | null = null;
  let clearTimer: ReturnType<typeof setTimeout> | null = null;
  let restoreEmotion: Emotion | null = null;
  let appliedEmotion: Emotion | null = null;
  let lastPokeAt = -Infinity;
  let lastShyAt = -Infinity;

  function clearTimers() {
    if (fadeTimer !== null) {
      clearTimeout(fadeTimer);
      fadeTimer = null;
    }
    if (clearTimer !== null) {
      clearTimeout(clearTimer);
      clearTimer = null;
    }
  }

  function applyFallbackEmotion(emotion: Emotion) {
    const cur = opts.getEmotion();
    if (!opts.isSpeaking() && !isSingingEmotion(cur)) {
      if (restoreEmotion === null) {
        restoreEmotion = cur;
      }
      appliedEmotion = emotion;
      opts.setEmotion(emotion);
    }
  }

  function resolveClipForGesture(gesture: HandGesture, ts: number): { clipId: string | null; isShy: boolean } {
    if (gesture === 'poke') {
      const isRepeat = pokeRepeatWindowMs > 0 && ts - lastPokeAt < pokeRepeatWindowMs;
      lastPokeAt = ts;
      return {
        clipId: isRepeat ? STAGE_POKE_REPEAT_CLIP : STAGE_PET_TOUCH_CLIP.poke,
        isShy: false,
      };
    }
    if (gesture === 'stroke') {
      if (strokeShyCooldownMs > 0 && ts - lastShyAt < strokeShyCooldownMs) {
        return { clipId: null, isShy: true };
      }
      return { clipId: STAGE_PET_TOUCH_CLIP.stroke, isShy: true };
    }
    return { clipId: STAGE_PET_TOUCH_CLIP[gesture] ?? null, isShy: false };
  }

  function trigger(
    sample: Pick<HandTrackingSample, 'gesture' | 'x' | 'y'>,
  ): StageHandTouchResult | null {
    const gesture = sample.gesture;
    if (!gesture) return null;

    const text = pickPetTouchQuote(gesture, lastQuote[gesture] ?? '', opts.random);
    if (!text) return null;
    lastQuote[gesture] = text;

    const ts = nowFn();
    const motion = STAGE_PET_TOUCH_MOTION[gesture];
    const emotion = STAGE_PET_TOUCH_EMOTION[gesture];
    const sfx = STAGE_PET_TOUCH_SFX[gesture];
    const { clipId, isShy } = resolveClipForGesture(gesture, ts);

    const curEmotion = opts.getEmotion();
    const canPlayClip =
      Boolean(clipId) &&
      !opts.isSpeaking() &&
      !isSingingEmotion(curEmotion) &&
      !prefersReducedMotion();

    const engine = getEngine();
    let attemptedClipId: string | null = null;
    let deferEmotionToFallback = false;

    if (engine) {
      let clipAttempted = false;
      if (canPlayClip && clipId && typeof engine.playClip === 'function') {
        clipAttempted = true;
        try {
          if (!engine.isPlayingClip?.()) {
            attemptedClipId = clipId;
            deferEmotionToFallback = true;
            const prevShyAt = lastShyAt;
            if (isShy) lastShyAt = ts;
            void Promise.resolve(engine.playClip(clipId))
              .then((played) => {
                if (played === false) {
                  if (isShy && lastShyAt === ts) lastShyAt = prevShyAt;
                  if (!engine.isPlayingClip?.()) {
                    if (typeof engine.playMotion === 'function') {
                      void Promise.resolve(engine.playMotion(motion)).catch(() => {});
                    }
                    applyFallbackEmotion(emotion);
                  }
                }
              })
              .catch(() => {
                if (isShy && lastShyAt === ts) lastShyAt = prevShyAt;
                if (!engine.isPlayingClip?.()) {
                  if (typeof engine.playMotion === 'function') {
                    void Promise.resolve(engine.playMotion(motion)).catch(() => {});
                  }
                  applyFallbackEmotion(emotion);
                }
              });
          }
        } catch {
          clipAttempted = false;
          attemptedClipId = null;
          deferEmotionToFallback = false;
        }
      }
      if (!clipAttempted && !engine.isPlayingClip?.() && typeof engine.playMotion === 'function') {
        try {
          void Promise.resolve(engine.playMotion(motion)).catch(() => {});
        } catch {
          // 引擎异常不影响气泡与表情反馈
        }
      }
      try {
        engine.resetIdleTimer?.();
      } catch {
        // ignore
      }
    }

    if (!deferEmotionToFallback && !engine?.isPlayingClip?.()) {
      applyFallbackEmotion(emotion);
    }

    opts.onRipple?.({ x: sample.x, y: sample.y, gesture });

    clearTimers();
    opts.onSubtitle(text, false);

    const fadeAt = Math.max(0, durationMs - SUBTITLE_FADE_TAIL_MS);
    fadeTimer = setTimeout(() => {
      fadeTimer = null;
      opts.onSubtitle(text, true);
    }, fadeAt);

    clearTimer = setTimeout(() => {
      clearTimer = null;
      opts.onSubtitle('', false);
      if (
        restoreEmotion !== null &&
        appliedEmotion !== null &&
        opts.getEmotion() === appliedEmotion &&
        !opts.isSpeaking() &&
        !isSingingEmotion(opts.getEmotion())
      ) {
        opts.setEmotion(restoreEmotion);
      }
      restoreEmotion = null;
      appliedEmotion = null;
    }, durationMs);

    if (!opts.isSpeaking() && !opts.isRecording() && sfx) {
      try {
        playAudio(sfx, { volume: 0.32 });
      } catch {
        // 音效失败不影响交互
      }
    }

    return { gesture, motion, emotion, text, sfx, clipId: attemptedClipId };
  }

  function dispose() {
    clearTimers();
    restoreEmotion = null;
    appliedEmotion = null;
    lastPokeAt = -Infinity;
    lastShyAt = -Infinity;
    opts.onSubtitle('', false);
  }

  return { trigger, dispose };
}
