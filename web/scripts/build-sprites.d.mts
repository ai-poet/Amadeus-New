export const MIN_CLIP_FRAMES: number;
export const MAX_CLIP_BYTES: number;
export const MAX_WINDOW_TRANSITION_BYTES: number;

export interface WebpDimensions {
  width: number;
  height: number;
  format: 'VP8X' | 'VP8L' | 'VP8 ';
}

export interface SpriteCheckResult {
  ok: boolean;
  manifestPath: string;
  errors: string[];
  stats: {
    expressions: number;
    backgrounds: number;
    clips: number;
    gaze: number;
    windowTransitions: number;
    bgLoop: number;
  };
}

export function readWebpDimensions(buf: Buffer): WebpDimensions | null;
export function checkManifestFile(manifestPath: string): SpriteCheckResult;
export function discoverManifests(spritesRoot: string): string[];
