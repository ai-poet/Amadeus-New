import { isClosedEyesExpression } from './closedEyes';
import type { MouthState } from './types';

/**
 * 每个情绪的姿态池，**按贴合度降序**。
 *
 * 第 0 个是这个情绪的代表姿态：情绪一变就摆它，永远确定 ——
 * 「她的姿态是情绪的延伸，不是随机表演」这条没变。后两个只在**同一情绪
 * 持续很久**时才轮到：人站久了会换个站姿，那不是表演，是没在演。
 */
export const EMOTION_POSE_POOL: Record<string, readonly string[]> = {
  eyes_closed: ['pose-clasped-hands', 'pose-relaxed-folded-arms', 'pose-hand-on-heart'],
  normal: ['pose-folded-arms', 'pose-explain', 'pose-hand-on-hip'],
  happy: ['pose-clasped-hands', 'pose-welcome', 'pose-wave'],
  sad: ['pose-low-clasp', 'pose-hold-opposite-arm', 'pose-hand-on-heart'],
  annoyed: ['pose-folded-arms', 'pose-dismissive-wave', 'pose-hand-on-hip'],
  blush: ['pose-shy-clasp', 'pose-fingertips-together', 'pose-small-wave'],
  disappointed: ['pose-loose-folded-arms', 'pose-low-clasp', 'pose-hold-opposite-arm'],
  indifferent: ['pose-folded-arms', 'pose-hand-on-hip', 'pose-dismissive-wave'],
  side: ['pose-folded-arms', 'pose-hand-on-hip', 'pose-explain'],
  sided_blush: ['pose-shy-clasp', 'pose-fingertips-together', 'pose-small-wave'],
  sided_eyes_closed: ['pose-clasped-hands', 'pose-relaxed-folded-arms', 'pose-hand-on-heart'],
  sided_pleasant: ['pose-clasped-hands', 'pose-welcome', 'pose-wave'],
  sided_surprised: ['pose-hand-on-chest', 'pose-raised-palms', 'pose-raised-hand'],
  sided_thinking: ['pose-hand-to-chin', 'pose-support-elbow', 'pose-questioning-palm'],
  sided_worried: ['pose-hand-on-heart', 'pose-hold-opposite-arm', 'pose-low-clasp'],
  singing: [],
  winking: ['pose-hand-on-hip', 'pose-v-sign', 'pose-wave'],
};

const ALL_ENTRY_EXPRESSIONS: readonly string[] = [
  'eyes_closed', 'normal', 'sided_eyes_closed', 'sided_pleasant', 'indifferent', 'side',
];

export const ENTRY_EXPRESSIONS: readonly string[] = ALL_ENTRY_EXPRESSIONS.filter(
  (expr) => !isClosedEyesExpression(expr),
);

/**
 * 某表情的姿态池：先按原名查；皮肤包的表情名带前缀（christmas 的 xmas_<name>），
 * 查不到时逐个剥掉前缀再查（xmas_sided_eyes_closed → sided_eyes_closed）。
 */
export function posePoolFor(expression: string): readonly string[] {
  let name = expression;
  while (name) {
    const direct = EMOTION_POSE_POOL[name];
    if (direct) return direct;
    const cut = name.indexOf('_');
    if (cut <= 0) break;
    name = name.slice(cut + 1);
  }
  return [];
}

/** 上次开场用过的「表情#姿态下标」（模块级：跨引擎实例避免连续重复）。 */
let lastEntryLook: string | null = null;

export function getLastEntryLook(): string | null {
  return lastEntryLook;
}

export function setLastEntryLook(look: string | null): void {
  lastEntryLook = look;
}

/** 忘掉「上次开场用过什么」（供单测确定化挂载）。 */
export function resetEntryMemory(): void {
  lastEntryLook = null;
}

export function mouthKey(s: MouthState): 'mouthClosed' | 'mouthSmall' | 'mouthOpen' {
  return s === 'open' ? 'mouthOpen' : s === 'small' ? 'mouthSmall' : 'mouthClosed';
}

export function mulberry32(seed: number): () => number {
  let t = seed >>> 0;
  return () => {
    t = (t + 0x6D2B79F5) >>> 0;
    let x = Math.imul(t ^ (t >>> 15), 1 | t);
    x ^= x + Math.imul(x ^ (x >>> 7), 61 | x);
    return ((x ^ (x >>> 14)) >>> 0) / 4294967296;
  };
}
