import type { MouthState, SpriteManifest } from './types';

export function mouthOffsetFor(
  manifest: SpriteManifest,
  expression: string,
  state: MouthState,
  pose?: string | null,
): { x: number; y: number } {
  if (state === 'closed') return { x: 0, y: 0 };
  const entry = manifest.expressions[expression];
  const posed = pose ? entry?.poses[pose] : undefined;
  const offset = posed?.mouthOffsets?.[state] ?? entry?.mouthOffsets?.[state];
  if (!offset) return { x: 0, y: 0 };

  const size = manifest.packWidth ?? manifest.canvas.width;
  return { x: offset.x * size, y: offset.y * size };
}
