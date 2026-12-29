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

export const STAGE_PET_TOUCH_CLIP: Partial<Record<HandGesture, string>> = {
  pet: 'pet_react',
  stroke: 'pet_react',
};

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
  subtitleDurationMs?: number;
}

export interface StageHandTouchHandler {
  trigger(sample: Pick<HandTrackingSample, 'gesture' | 'x' | 'y'>): StageHandTouchResult | null;
  dispose(): void;
}

const DEFAULT_SUBTITLE_DURATION_MS = 4000;
const SUBTITLE_FADE_TAIL_MS = 450;

/**
 * 主窗舞台「摄像头摸立绘」命中处理器：
 * 1. 调 stageBus.engine?.playMotion('cheer' | 'surprise')
 * 2. 经 chat.setEmotion 切表情（happy / angry），~4s 无人打断时恢复原表情
 * 3. 在舞台字幕（stage__say）显示红莉栖口吻台词（随机不重复），~4s 淡出
 * 4. 播放轻音量现有语音/音效（说话或录音中自动跳过）
 */
export function createStageHandTouchHandler(opts: StageHandTouchOptions): StageHandTouchHandler {
  const getEngine = opts.getEngine ?? (() => stageBus.engine);
  const playAudio = opts.playAudio ?? playSfx;
  const durationMs = Math.max(800, opts.subtitleDurationMs ?? DEFAULT_SUBTITLE_DURATION_MS);

  const lastQuote: Partial<Record<HandGesture, string>> = {};
  let fadeTimer: ReturnType<typeof setTimeout> | null = null;
  let clearTimer: ReturnType<typeof setTimeout> | null = null;
  let restoreEmotion: Emotion | null = null;
  let appliedEmotion: Emotion | null = null;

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

  function trigger(
    sample: Pick<HandTrackingSample, 'gesture' | 'x' | 'y'>,
  ): StageHandTouchResult | null {
    const gesture = sample.gesture;
    if (!gesture) return null;

    const text = pickPetTouchQuote(gesture, lastQuote[gesture] ?? '', opts.random);
    if (!text) return null;
    lastQuote[gesture] = text;

    const motion = STAGE_PET_TOUCH_MOTION[gesture];
    const clipId = STAGE_PET_TOUCH_CLIP[gesture];
    const emotion = STAGE_PET_TOUCH_EMOTION[gesture];
    const sfx = STAGE_PET_TOUCH_SFX[gesture];

    const curEmotion = opts.getEmotion();
    const canPlayClip =
      Boolean(clipId) &&
      !opts.isSpeaking() &&
      !isSingingEmotion(curEmotion) &&
      !prefersReducedMotion();

    const engine = getEngine();
    if (engine) {
      let clipAttempted = false;
      if (canPlayClip && clipId && typeof engine.playClip === 'function') {
        clipAttempted = true;
        try {
          if (!engine.isPlayingClip?.()) {
            void Promise.resolve(engine.playClip(clipId))
              .then((played) => {
                if (
                  played === false &&
                  !engine.isPlayingClip?.() &&
                  typeof engine.playMotion === 'function'
                ) {
                  void Promise.resolve(engine.playMotion(motion)).catch(() => {});
                }
              })
              .catch(() => {
                if (!engine.isPlayingClip?.() && typeof engine.playMotion === 'function') {
                  void Promise.resolve(engine.playMotion(motion)).catch(() => {});
                }
              });
          }
        } catch {
          clipAttempted = false;
        }
      }
      if (!clipAttempted && typeof engine.playMotion === 'function') {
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

    if (!opts.isSpeaking() && !isSingingEmotion(curEmotion)) {
      if (restoreEmotion === null) {
        restoreEmotion = curEmotion;
      }
      appliedEmotion = emotion;
      opts.setEmotion(emotion);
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

    return { gesture, motion, emotion, text, sfx };
  }

  function dispose() {
    clearTimers();
    restoreEmotion = null;
    appliedEmotion = null;
    opts.onSubtitle('', false);
  }

  return { trigger, dispose };
}
