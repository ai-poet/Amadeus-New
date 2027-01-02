import type { Texture } from 'pixi8';
import type { ClipEntry, ClipSuppressLayer } from './types';

export type ClipEndReason = 'finished' | 'stopped' | 'cancelled' | 'error';

/**
 * 情绪 → AI 预制过渡片段映射（可选开关式；仅当 manifest 存在对应 clip 且满足防循环规则时触发）。
 * 兼容直接传表情名 'blush' 以及映射到 blush 表情的 embarrassed / loving。
 */
export const EMOTION_TRANSITION_CLIPS: Readonly<Record<string, string>> = Object.freeze({
  happy: 'happy_react',
  laughing: 'happy_react',
  funny: 'happy_react',
  surprised: 'surprised_react',
  blush: 'shy_react',
  embarrassed: 'shy_react',
  loving: 'shy_react',
  sad: 'sad_react',
  crying: 'sad_react',
  angry: 'angry_react',
  silly: 'angry_react',
});

/** 任意片段结束后允许自动触发情绪过渡片段的最小间隔（ms），避免片段背靠背连播 */
export const EMOTION_CLIP_MIN_INTERVAL_MS = 3000;
/** 刚播完某片段落定目标表情后，阻止同目标情绪重复触发过渡片段的保护窗（ms） */
export const EMOTION_CLIP_SETTLE_GUARD_MS = 10_000;

export interface PlayClipOptions {
  /** 忽略 cooldownMs（调试或显式重放时使用） */
  ignoreCooldown?: boolean;
  elapsedMs?: number;
  /** 闲时调度器只在完成后记冷却。 */
  managedCooldown?: boolean;
  /** 忽略系统 prefers-reduced-motion 跳过规则 */
  ignoreReducedMotion?: boolean;
  /** 覆盖 manifest 中 clip.loop */
  loop?: boolean;
  /** 覆盖 manifest 中 clip.pingpong */
  pingpong?: boolean;
  /** 覆盖 manifest 中 clip.interruptOnSpeech（开口说话时立即取消并让位给实时口型） */
  interruptOnSpeech?: boolean;
  /** manifest 未声明 enterFadeMs 时的默认淡入时长（ms） */
  enterFadeMs?: number;
  /** manifest 未声明 exitFadeMs 时的默认淡出时长（ms） */
  exitFadeMs?: number;
  /** 播放结束、手动停止或被打断时的回调 */
  onComplete?: (reason: ClipEndReason) => void;
}

export interface TryEmotionClipOptions {
  /** 覆盖最小间隔（ms），默认 EMOTION_CLIP_MIN_INTERVAL_MS */
  minIntervalMs?: number;
  /** 覆盖落定保护窗（ms），默认 EMOTION_CLIP_SETTLE_GUARD_MS */
  settleGuardMs?: number;
}

export interface ActiveClipState {
  id: string;
  entry: ClipEntry;
  token: number;
  seq: number;
  phase: 'entering' | 'playing' | 'exiting';
  sequence: number[];
  currentSeqPos: number;
  currentFrameIdx: number;
  elapsedMs: number;
  originMs: number;
  enterElapsedMs: number;
  enterFadeMs: number;
  exitElapsedMs: number;
  exitFadeMs: number;
  fps: number;
  loop: boolean;
  interruptOnSpeech: boolean;
  fullFrame: boolean;
  suppress: Set<ClipSuppressLayer>;
  hidesBaseLayers: boolean;
  loadedFrames: Map<number, { url: string; texture: Texture }>;
  inFlightFrames: Set<number>;
  missed: number;
  pressure: boolean;
  settled: boolean;
  forEmotion: string | null;
  onComplete?: (reason: ClipEndReason) => void;
}

export const DEFAULT_CLIP_SUPPRESS: readonly ClipSuppressLayer[] = ['mouth', 'blink', 'breath'];
export const DEFAULT_CLIP_EXIT_FADE_MS = 160;
export const CLIP_PREFETCH_AHEAD = 2;

/** 序列位置与文件编号分开，反向段和跨周期可能共用一张图。按加载优先级返回。 */
export function clipWindow(sequence: number[], pos: number, loop: boolean, pressure = false) {
  const keep = new Set<number>();
  const n = sequence.length;
  if (!n) return keep;
  for (const offset of pressure ? [0, 1] : [0, 1, CLIP_PREFETCH_AHEAD, -1]) {
    const i = pos + offset;
    if (loop || (i >= 0 && i < n)) keep.add(sequence[(i + n) % n]);
  }
  return keep;
}
