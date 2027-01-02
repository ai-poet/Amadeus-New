import type { TouchAggregationSummary } from './touchAggregator';
import { playSfx } from '@/app/services/audio/sfx';
import { shouldPlayEasterEggAudio, unlockTriplePokeEasterEgg } from '@/app/services/easterEgg';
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
  type StageTouchMotion,
} from '@/app/composables/useHandTracking';

export const STAGE_PET_TOUCH_CLIP: Readonly<Record<HandGesture, string>> = {
  pet: 'pet_react',
  poke: 'poke_react',
  stroke: 'shy_react',
  wave: 'wave_hello',
  heart: 'shy_react',
  palm_stop: 'arms_crossed',
  look_point: '',
};

/** 连续被戳（20s 窗口内第 2 次）触发抱臂傲娇片段 */
export const STAGE_POKE_REPEAT_CLIP = 'arms_crossed';
/** 连续被戳（20s 窗口内第 3 次及以上）触发傲娇生气片段（缺失时回退 arms_crossed） */
export const STAGE_POKE_ANGRY_CLIP = 'angry_react';
export const STAGE_POKE_REPEAT_WINDOW_MS = 20_000;
/** stroke 连续摸触发 shy_react 的冷却时长（冷却内不重复触发） */
export const STAGE_STROKE_SHY_COOLDOWN_MS = 20_000;

export interface StageHandTouchEngine {
  playMotion: (action: string) => unknown;
  playClip?: (id: string, opts?: { ignoreCooldown?: boolean; ignoreReducedMotion?: boolean }) => unknown;
  stopClip?: () => void;
  isPlayingClip?: () => boolean;
  hasClip?: (id: string) => boolean;
  resetIdleTimer?: () => void;
}

export interface StageHandTouchResult {
  gesture: HandGesture;
  motion: StageTouchMotion;
  emotion: Emotion;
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
  isMuted?: () => boolean;
  /** R01/R02 的片段与静态由回执统一调度，保留原台词、音效、彩蛋和汇总。 */
  receiptOwnsVisuals?: boolean;
  /** 三连戳原声播放前检查（默认遵守静音/免打扰/彩蛋开关；传入 false 跳过三连戳原声） */
  canPlayEasterEggAudio?: () => boolean;
  onTriplePokeUnlock?: (title: string) => void;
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
  countPoke(): void;
  summarize(summary: TouchAggregationSummary): void;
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
  const playAudio = opts.playAudio ?? ((file, options) => playSfx(file, { ...options, egg: true }));
  const nowFn = opts.now ?? (() => Date.now());
  const durationMs = Math.max(800, opts.subtitleDurationMs ?? DEFAULT_SUBTITLE_DURATION_MS);
  const pokeRepeatWindowMs = Math.max(0, opts.pokeRepeatWindowMs ?? STAGE_POKE_REPEAT_WINDOW_MS);
  const strokeShyCooldownMs = Math.max(0, opts.strokeShyCooldownMs ?? STAGE_STROKE_SHY_COOLDOWN_MS);

  const lastQuote: Partial<Record<HandGesture, string>> = {};
  let fadeTimer: ReturnType<typeof setTimeout> | null = null;
  let clearTimer: ReturnType<typeof setTimeout> | null = null;
  let restoreEmotion: Emotion | null = null;
  let appliedEmotion: Emotion | null = null;
  let sequence = 0;
  let lastPokeAt = -Infinity;
  let recentPokes: number[] = [];
  let pokeStreak = 0;
  let lastShyAt = -Infinity;
  let lastTriplePokeFile = '';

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

  function resolveClipsForGesture(
    gesture: HandGesture,
    ts: number,
  ): { clipIds: string[]; isShy: boolean } {
    if (gesture === 'poke') {
      if (pokeRepeatWindowMs > 0 && ts >= lastPokeAt && ts - lastPokeAt < pokeRepeatWindowMs) {
        pokeStreak += 1;
      } else {
        pokeStreak = 1;
      }
      lastPokeAt = ts;
      if (pokeStreak >= 3) {
        return {
          clipIds: [STAGE_POKE_ANGRY_CLIP, STAGE_POKE_REPEAT_CLIP, STAGE_PET_TOUCH_CLIP.poke],
          isShy: false,
        };
      }
      if (pokeStreak === 2) {
        return {
          clipIds: [STAGE_POKE_REPEAT_CLIP, STAGE_PET_TOUCH_CLIP.poke],
          isShy: false,
        };
      }
      return { clipIds: [STAGE_PET_TOUCH_CLIP.poke], isShy: false };
    }
    if (gesture === 'stroke') {
      if (strokeShyCooldownMs > 0 && ts - lastShyAt < strokeShyCooldownMs) {
        return { clipIds: [], isShy: true };
      }
      return { clipIds: [STAGE_PET_TOUCH_CLIP.stroke], isShy: true };
    }
    if (gesture === 'wave') {
      return { clipIds: ['wave_hello', 'happy_react'], isShy: false };
    }
    if (gesture === 'heart') {
      return { clipIds: ['shy_react'], isShy: false };
    }
    if (gesture === 'palm_stop') {
      return { clipIds: ['arms_crossed'], isShy: false };
    }
    const primary = STAGE_PET_TOUCH_CLIP[gesture];
    return { clipIds: primary ? [primary] : [], isShy: false };
  }

  // 被聚合的戳击仍参与三连戳解锁，不重复播放音效或台词。
  function countPoke(ts = nowFn()) {
    recentPokes = recentPokes.filter(at => ts >= at && ts - at < pokeRepeatWindowMs);
    recentPokes.push(ts);
    if (recentPokes.length < 3) return;
    recentPokes = [];
    const triple = unlockTriplePokeEasterEgg(lastTriplePokeFile, opts.random, ts);
    lastTriplePokeFile = triple.line.file;
    if (triple.newlyUnlocked) opts.onTriplePokeUnlock?.('三连戳警戒线');
    return triple.line.file;
  }

  function summarize(summary: TouchAggregationSummary) {
    trigger({ gesture: summary.gesture, x: 0, y: 0 }, summary);
  }

  function trigger(
    sample: Pick<HandTrackingSample, 'gesture' | 'x' | 'y'>,
    summary?: TouchAggregationSummary,
  ): StageHandTouchResult | null {
    const gesture = sample.gesture;
    if (!gesture) return null;
    const text = summary?.text ?? pickPetTouchQuote(gesture, lastQuote[gesture] ?? '', opts.random);
    if (!text) return null;
    if (!summary) lastQuote[gesture] = text;
    const run = summary ? ++sequence : sequence;
    const ts = nowFn();
    const motion = summary?.motion ?? STAGE_PET_TOUCH_MOTION[gesture];
    const emotion = summary?.emotion ?? STAGE_PET_TOUCH_EMOTION[gesture];
    const tripleSound = !summary && gesture === 'poke' ? countPoke(ts) : undefined;
    const isTriplePoke = !!tripleSound;
    const sfx = summary ? '' : tripleSound ?? STAGE_PET_TOUCH_SFX[gesture];
    const { clipIds, isShy } = summary
      ? { clipIds: [...new Set([summary.clip, ...summary.fallbackClips])], isShy: false }
      : resolveClipsForGesture(gesture, ts);

    const curEmotion = opts.getEmotion();
    const canPlayClip =
      clipIds.length > 0 &&
      !opts.isSpeaking() &&
      !isSingingEmotion(curEmotion) &&
      !prefersReducedMotion();

    const receiptOwned = opts.receiptOwnsVisuals && (gesture === 'pet' || gesture === 'poke');
    const engine = receiptOwned ? null : getEngine();
    let attemptedClipId: string | null = null;
    let deferEmotionToFallback = false;

    if (engine) {
      // palm_stop：停止当前非必要舞台表演片段（不打断正在说话或录音），随后切 arms_crossed / annoyed
      if (
        gesture === 'palm_stop' &&
        !opts.isSpeaking() &&
        !opts.isRecording() &&
        engine.isPlayingClip?.() &&
        typeof engine.stopClip === 'function'
      ) {
        try {
          engine.stopClip();
        } catch {
          // ignore stopClip errors
        }
      }
      let clipAttempted = false;
      const availableClips =
        typeof engine.hasClip === 'function'
          ? clipIds.filter((id) => engine.hasClip!(id))
          : clipIds;

      if (canPlayClip && availableClips.length > 0 && typeof engine.playClip === 'function') {
        clipAttempted = true;
        try {
          if (!engine.isPlayingClip?.()) {
            attemptedClipId = availableClips[0];
            deferEmotionToFallback = true;
            const prevShyAt = lastShyAt;
            if (isShy) lastShyAt = ts;

            const tryNext = (idx: number): void => {
              if (run !== sequence || getEngine() !== engine || opts.isSpeaking() || opts.isRecording()) return;
              if (idx >= availableClips.length) {
                if (isShy && lastShyAt === ts) lastShyAt = prevShyAt;
                if (!engine.isPlayingClip?.()) {
                  if (typeof engine.playMotion === 'function') {
                    void Promise.resolve(engine.playMotion(motion)).catch(() => {});
                  }
                  applyFallbackEmotion(emotion);
                }
                return;
              }
              const cid = availableClips[idx];
              void Promise.resolve(engine.playClip!(cid))
                .then((played) => {
                  if (played === false) {
                    if (!engine.isPlayingClip?.()) {
                      tryNext(idx + 1);
                    }
                  }
                })
                .catch(() => {
                  if (!engine.isPlayingClip?.()) {
                    tryNext(idx + 1);
                  }
                });
            };

            tryNext(0);
          }
        } catch {
          clipAttempted = false;
          attemptedClipId = null;
          deferEmotionToFallback = false;
        }
      }
      if (!clipAttempted && (!summary || !prefersReducedMotion()) && !engine.isPlayingClip?.() && typeof engine.playMotion === 'function') {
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

    if (!receiptOwned && !deferEmotionToFallback && !engine?.isPlayingClip?.()) {
      applyFallbackEmotion(emotion);
    }

    if (!summary) opts.onRipple?.({ x: sample.x, y: sample.y, gesture });

    clearTimers();
    opts.onSubtitle(text, false);

    const fadeAt = Math.max(0, durationMs - SUBTITLE_FADE_TAIL_MS);
    fadeTimer = setTimeout(() => {
      fadeTimer = null;
      opts.onSubtitle(text, true);
    }, fadeAt);

    clearTimer = setTimeout(() => {
      clearTimer = null;
      sequence++;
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

    const muted = Boolean(opts.isMuted?.());
    const allowSfx = isTriplePoke
      ? (opts.canPlayEasterEggAudio
          ? opts.canPlayEasterEggAudio()
          : shouldPlayEasterEggAudio({
              muted,
              speaking: opts.isSpeaking(),
              recording: opts.isRecording(),
            }))
      : !muted && !opts.isSpeaking() && !opts.isRecording();

    if (allowSfx && sfx) {
      try {
        playAudio(sfx, { volume: isTriplePoke ? 0.48 : 0.32 });
      } catch {
        // 音效失败不影响交互
      }
    }

    return { gesture, motion, emotion, text, sfx, clipId: attemptedClipId };
  }

  function dispose() {
    sequence++;
    clearTimers();
    restoreEmotion = null;
    appliedEmotion = null;
    lastPokeAt = -Infinity;
    pokeStreak = 0;
    recentPokes = [];
    lastShyAt = -Infinity;
    lastTriplePokeFile = '';
    opts.onSubtitle('', false);
  }

  return { trigger, countPoke, summarize, dispose };
}
