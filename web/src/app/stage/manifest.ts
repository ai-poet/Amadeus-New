import type { Emotion } from '@/app/services/websocket/types';
import type { SkinId, SpriteManifest, StageContent } from './types';

/**
 * 立绘素材 manifest 的唯一取数入口。
 *
 * 曾经 StageCanvas / 舞台设置 / 设置页三处各写一遍 fetch + 各一套错误文案，
 * 属于 view 层在做数据访问。manifest 由 scripts/build-sprites.mjs 生成、
 * 不入库，改素材后重跑 pnpm sprites。
 */

export const SPRITES_BASE = '/sprites';
export const CHRISTMAS_SPRITES_BASE = '/sprites/christmas';

export function spritesBase(skin: SkinId = 'default'): string {
  return skin === 'christmas' ? CHRISTMAS_SPRITES_BASE : SPRITES_BASE;
}

/**
 * 旧素材包（没有 content 字段）的兜底。
 *
 * 值取自 2026-08 那次实测。**宁可用一份过时的常量也不能抛异常** ——
 * 素材包正在重做的那段时间里，工程必须一直能跑起来。
 */
const LEGACY_CONTENT: StageContent = {
  widthRatio: 0.637,
  heightRatio: 0.993,
  centerXRatio: 0.492,
  topYRatio: 0.007,
  bottomYRatio: 1,
  mouthYRatio: 0.466,
  mouthOpenRatioMax: 0.196,
  heightSpread: 0.098,
  headWidthSpread: 0.184,
  topYSpread: 0.088,
  centerXSpread: 0.038,
};

/** 将单字符串或候选数组统一归一为去空后的字符串数组（兼容旧 manifest 与混写格式）。 */
export function toExpressionList(value: unknown): string[] {
  if (typeof value === 'string') {
    const trimmed = value.trim();
    return trimmed ? [trimmed] : [];
  }
  if (Array.isArray(value)) {
    const out: string[] = [];
    for (const item of value) {
      if (typeof item === 'string') {
        const trimmed = item.trim();
        if (trimmed) out.push(trimmed);
      }
    }
    return out;
  }
  return [];
}

/**
 * 归一运行时 manifest：
 * - emotionMap 的单字符串值统一转成 string[]（向后兼容旧版 manifest）
 * - 缺少 content 时补 LEGACY_CONTENT
 * - 附带实际命中的 baseUrl（供调用方与 StageEngine 对齐资源根目录）
 */
export function normalizeSpriteManifest(raw: unknown, baseUrl?: string): SpriteManifest {
  const input = (raw && typeof raw === 'object' ? raw : {}) as Partial<SpriteManifest> & {
    emotionMap?: Record<string, unknown>;
  };

  const normalizedEmotionMap: Record<string, string[]> = {};
  if (input.emotionMap && typeof input.emotionMap === 'object') {
    for (const [emotion, val] of Object.entries(input.emotionMap)) {
      normalizedEmotionMap[emotion] = toExpressionList(val);
    }
  }

  return {
    version: input.version ?? 2,
    canvas: input.canvas ?? { width: 1024, height: 1024 },
    packWidth: input.packWidth ?? 768,
    layerOrder: input.layerOrder ?? ['underlay', 'body', 'head', 'mouth'],
    fallback: input.fallback ?? { expression: 'eyes_closed', eye: 'open', mouth: 'closed' },
    emotionMap: normalizedEmotionMap as Record<Emotion, string[]>,
    motionMap: input.motionMap ?? {},
    expressions: input.expressions ?? {},
    backgrounds: input.backgrounds ?? {},
    content: input.content ?? LEGACY_CONTENT,
    ...(baseUrl ? { baseUrl } : {}),
  };
}

function manifestUrl(base: string, version?: number | string): string {
  if (version === undefined || version === null || version === '') {
    return `${base}/manifest.json`;
  }
  return `${base}/manifest.json?v=${encodeURIComponent(String(version))}`;
}

export async function loadSpriteManifest(
  skin: SkinId = 'default',
  version?: number | string,
): Promise<SpriteManifest> {
  const base = spritesBase(skin);
  const url = manifestUrl(base, version);

  if (skin === 'christmas') {
    try {
      const r = await fetch(url, { cache: 'no-cache' });
      if (r.ok) {
        return normalizeSpriteManifest(await r.json(), base);
      }
    } catch {
      // 圣诞包缺失或拉取失败时静默回落 default 包，避免白屏
    }
    return loadSpriteManifest('default', version);
  }

  const r = await fetch(url, { cache: 'no-cache' });
  if (!r.ok) throw new Error(`素材包未生成（${r.status}）。先跑 pnpm sprites`);
  return normalizeSpriteManifest(await r.json(), base);
}
