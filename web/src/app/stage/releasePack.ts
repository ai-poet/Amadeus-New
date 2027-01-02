import { offlineOnly, type Tier, type VariantIndex, type VerifiedPack } from './assetTier';
import { verifiedGroups } from './manifest';
import { parseVariantIndex, safeAssetPath } from './variantIndex.mjs';
import type { SpriteManifest } from './types';

/**
 * 内置 release 高清档（512 / 2048）的加载与校验。
 *
 * 基包（960 restored）始终可独立运行；这里只负责在资源存在时按需提升，
 * 任何一步读取、摘要或结构校验失败都静默退回基包，不拼接半档或测试资源。
 * 桌面 release 内嵌 web/public/sprites-hd；移动端不内嵌该目录，fetch 404 后回退基包。
 */
export const RELEASE_PACK_BASE = '/sprites-hd';
export const MOBILE_TEXTURE_BUDGET = 64 * 1024 ** 2;
export const DESKTOP_TEXTURE_BUDGET = 192 * 1024 ** 2;

export interface ReleasePackOptions {
  basePath?: string;
  logicalWidth?: number;
  budget?: number;
  fetchImpl?: typeof fetch;
}

interface PreparedReleasePack {
  index: VariantIndex;
  manifests: Map<string, SpriteManifest>;
}

const cache = new Map<string, Promise<PreparedReleasePack | null>>();

export function resetReleasePackCache(): void {
  cache.clear();
}

export function stageTextureBudget(): number {
  if (typeof navigator !== 'undefined') {
    const ua = navigator.userAgent || '';
    if (/android|iphone|ipad|ipod/i.test(ua)) return MOBILE_TEXTURE_BUDGET;
    const memory = (navigator as Navigator & { deviceMemory?: number }).deviceMemory;
    if (typeof memory === 'number' && memory > 0 && memory <= 4) return MOBILE_TEXTURE_BUDGET;
  }
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    try {
      if (window.matchMedia('(pointer: coarse)').matches) return MOBILE_TEXTURE_BUDGET;
    } catch {
      // ignore
    }
  }
  return DESKTOP_TEXTURE_BUDGET;
}

async function sha256Hex(data: Uint8Array): Promise<string | null> {
  const subtle = globalThis.crypto?.subtle;
  if (!subtle || typeof subtle.digest !== 'function') return null;
  try {
    const view = data.buffer.slice(data.byteOffset, data.byteOffset + data.byteLength) as ArrayBuffer;
    const digest = new Uint8Array(await subtle.digest('SHA-256', view));
    return Array.from(digest, (b) => b.toString(16).padStart(2, '0')).join('');
  } catch {
    return null;
  }
}

async function fetchBytes(url: string, fetchImpl: typeof fetch): Promise<Uint8Array | null> {
  try {
    const res = await fetchImpl(url, { cache: 'no-store' });
    if (!res?.ok) return null;
    return new Uint8Array(await res.arrayBuffer());
  } catch {
    return null;
  }
}

function validGroupManifest(raw: unknown, t: Tier, logicalWidth: number): raw is SpriteManifest {
  const m = raw as Partial<SpriteManifest> & {
    skin?: string; group?: string; source?: string; logicalWidth?: number;
    bytes?: number; fileCount?: number; testOnly?: boolean;
    files?: Record<string, unknown>;
    gaze?: Record<string, unknown> & { packWidth?: number };
    expressions?: Record<string, unknown>;
    clips?: Record<string, unknown>;
  };
  if (!m || m.version !== 3 || m.packWidth !== t.packWidth) return false;
  if (m.canvas?.width !== logicalWidth || m.canvas?.height !== logicalWidth) return false;
  if (offlineOnly(m) || m.skin !== t.skin || m.group !== t.group || m.assetRevision !== t.assetRevision ||
      m.logicalWidth !== logicalWidth || m.source !== t.source || m.bytes !== t.bytes ||
      t.manifest !== [t.skin, t.group, t.packWidth, t.assetRevision, t.group + '.json'].join('/')) return false;
  if (!m.files || typeof m.files !== 'object' || Array.isArray(m.files)) return false;
  if (m.fileCount !== Object.keys(m.files).length) return false;
  let total = 0;
  for (const [rel, meta] of Object.entries(m.files)) {
    if (!safeAssetPath(rel) || !rel.endsWith('.webp')) return false;
    const file = meta as { width?: number; height?: number; bytes?: number; sha256?: string };
    if (file.width !== t.packWidth || file.height !== t.packWidth ||
        !Number.isSafeInteger(file.bytes) || (file.bytes as number) <= 0 ||
        !/^[0-9a-f]{64}$/.test(file.sha256 ?? '')) return false;
    total += file.bytes as number;
  }
  if (total !== t.bytes) return false;
  if (t.group === 'rig') {
    if (!m.expressions || !Object.keys(m.expressions).length) return false;
    for (const [name, value] of Object.entries(m.expressions)) {
      const expr = value as {
        underlay?: string | null;
        rig?: Record<string, string>;
        poses?: Record<string, { files?: Record<string, string | null> }>;
      };
      if (name.startsWith('xmas_') !== (t.skin === 'christmas') ||
          !['body','headOpen','headClosed','mouthOpen','mouthSmall','mouthClosed'].every(k => expr.rig?.[k])) return false;
      const slots: Array<string | null | undefined> = [expr.underlay, ...Object.values(expr.rig ?? {})];
      for (const pose of Object.values(expr.poses ?? {})) {
        if (!pose.files?.full) return false;
        slots.push(...Object.values(pose.files ?? {}));
      }
      for (const file of slots) {
        if (!file) continue;
        if (!Object.prototype.hasOwnProperty.call(m.files, `sprites/${name}/${file}`)) return false;
      }
    }
    return true;
  }
  if (t.group === 'gaze') {
    if (m.gaze?.packWidth !== t.packWidth) return false;
    for (const dir of ['left', 'center', 'right', 'up', 'down']) {
      const rel = m.gaze[dir];
      if (typeof rel !== 'string' || !Object.prototype.hasOwnProperty.call(m.files, rel)) return false;
    }
    return true;
  }
  if (t.group === 'clips') {
    if (!m.clips || typeof m.clips !== 'object' || Array.isArray(m.clips) || !Object.keys(m.clips).length) {
      return false;
    }
    for (const value of Object.values(m.clips)) {
      if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
      const clip = value as {
        skin?: unknown;
        packWidth?: number;
        fps?: number;
        frames?: unknown;
      };
      if (clip.skin !== undefined && clip.skin !== t.skin) {
        return false;
      }
      if (clip.packWidth !== t.packWidth ||
          typeof clip.fps !== 'number' || !Number.isFinite(clip.fps) || clip.fps <= 0 ||
          !Array.isArray(clip.frames) || clip.frames.length < 8) {
        return false;
      }
      const seen = new Set<string>();
      let clipBytes = 0;
      for (const [i, frame] of clip.frames.entries()) {
        if (typeof frame !== 'string' || seen.has(frame) || !Object.prototype.hasOwnProperty.call(m.files, frame)) {
          return false;
        }
        const suffix = /(\d+)\.webp$/.exec(frame);
        if (!suffix || Number(suffix[1]) !== i) return false;
        seen.add(frame);
        clipBytes += (m.files[frame] as { bytes: number }).bytes;
      }
      if (clipBytes > 6 * 1024 ** 2 || (t.packWidth !== 2048 && clipBytes > 1536 * 1024)) {
        return false;
      }
    }
    return true;
  }
  return false;
}

// Check actual WebP headers without allocating hundreds of decoded bitmaps.
function squareWebp(b: Uint8Array, width: number) {
  if (b.length < 30) return false;
  const tag = (i: number) => String.fromCharCode(...b.subarray(i, i + 4));
  if (tag(0) !== 'RIFF' || tag(8) !== 'WEBP') return false;
  const v = new DataView(b.buffer, b.byteOffset, b.byteLength);
  switch (tag(12)) {
    case 'VP8X': return (v.getUint32(24, true) & 0xffffff) + 1 === width &&
      (v.getUint32(26, true) >>> 8) + 1 === width;
    case 'VP8L': {
      const bits = v.getUint32(21, true);
      return b[20] === 47 && (bits & 16383) + 1 === width && ((bits >>> 14) & 16383) + 1 === width;
    }
    case 'VP8 ': return (v.getUint16(26, true) & 16383) === width && (v.getUint16(28, true) & 16383) === width;
    default: return false;
  }
}

async function verifyMedia(root: string, manifest: SpriteManifest, fetchImpl: typeof fetch) {
  const files = (manifest as SpriteManifest & { files: Record<string, { bytes: number; sha256: string }> }).files;
  const entries = Object.entries(files);
  // Bound requests and transient buffers. Never publish part of a group.
  for (let i = 0; i < entries.length; i += 4) {
    const ok = await Promise.all(entries.slice(i, i + 4).map(async ([name, meta]) => {
      const bytes = await fetchBytes(root + '/' + name, fetchImpl);
      return bytes && bytes.length === meta.bytes && squareWebp(bytes, manifest.packWidth) &&
        await sha256Hex(bytes) === meta.sha256;
    }));
    if (!ok.every(Boolean)) return false;
  }
  return true;
}

function prepareReleasePack(
  skin: string,
  basePath: string,
  logicalWidth: number,
  fetchImpl: typeof fetch,
): Promise<PreparedReleasePack | null> {
  const key = `${basePath}|${skin}|${logicalWidth}`;
  const cached = cache.get(key);
  if (cached) return cached;
  const pending = (async (): Promise<PreparedReleasePack | null> => {
    if (!['default', 'christmas'].includes(skin)) return null;
    const indexBytes = await fetchBytes(`${basePath}/variants.v1.json`, fetchImpl);
    if (!indexBytes) return null;
    let raw: unknown;
    try {
      raw = JSON.parse(new TextDecoder().decode(indexBytes));
    } catch {
      return null;
    }
    let index: VariantIndex;
    try {
      index = parseVariantIndex(raw);
    } catch {
      return null;
    }
    if (offlineOnly(index) || index.logicalWidth !== logicalWidth) return null;
    const totalBytes = index.tiers.reduce((sum, t) => sum + t.bytes, 0);
    if (totalBytes > 150 * 1024 ** 2) return null;
    const validTiers: Tier[] = [];
    const manifests = new Map<string, SpriteManifest>();
    for (const t of index.tiers) {
      if (offlineOnly(t) || t.skin !== skin || (t.group !== 'rig' && t.group !== 'gaze' && t.group !== 'clips')) continue;
      const bytes = await fetchBytes(`${basePath}/${t.manifest}`, fetchImpl);
      if (!bytes) continue;
      const digest = await sha256Hex(bytes);
      if (!digest || digest !== t.sha256) continue;
      let manifest: unknown;
      try {
        manifest = JSON.parse(new TextDecoder().decode(bytes));
      } catch {
        continue;
      }
      try {
        if (!validGroupManifest(manifest, t, logicalWidth) ||
            !await verifyMedia(basePath + '/' + t.manifest.slice(0, t.manifest.lastIndexOf('/')), manifest, fetchImpl)) continue;
      } catch {
        continue;
      }
      manifests.set(t.manifest, manifest);
      validTiers.push(t);
    }
    if (!validTiers.length) return null;
    return { index: { ...index, tiers: validTiers }, manifests };
  })();
  cache.set(key, pending);
  return pending;
}

export async function loadReleasePack(
  skin: string,
  opts: ReleasePackOptions = {},
): Promise<VerifiedPack | undefined> {
  const basePath = (opts.basePath ?? RELEASE_PACK_BASE).replace(/\/+$/, '');
  const logicalWidth = opts.logicalWidth ?? 1024;
  const budget = opts.budget ?? stageTextureBudget();
  const fetchImpl = opts.fetchImpl ?? (typeof fetch === 'function' ? fetch : undefined);
  if (!fetchImpl) return undefined;
  const prepared = await prepareReleasePack(skin, basePath, logicalWidth, fetchImpl);
  if (!prepared) return undefined;
  try {
    const pack = verifiedGroups(prepared.index, basePath, prepared.manifests, skin, budget);
    return pack.groups.size ? pack : undefined;
  } catch {
    return undefined;
  }
}
