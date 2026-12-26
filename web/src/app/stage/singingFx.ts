import type { Emotion } from '@/app/services/websocket/types';

/** 服务端的 sing 经 manifest.emotionMap 映射到 StageEngine 的 singing 表情。 */
export const SINGING_EMOTION = 'sing' as const;

export function isSingingEmotion(emotion: Emotion | null | undefined): boolean {
  return emotion === SINGING_EMOTION;
}

export function singingFxState(
  emotion: Emotion | null | undefined,
  reducedMotion = false,
): { active: boolean; animated: boolean } {
  const active = isSingingEmotion(emotion);
  return { active, animated: active && !reducedMotion };
}

export function prefersReducedMotion(): boolean {
  return globalThis.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false;
}
