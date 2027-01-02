import { offlineOnly } from './assetTier';
import type { Emotion } from '@/app/services/websocket/types';
import type {
  BgLoopEntry,
  BgLoopKind,
  BgLoopMode,
  ClipEndpoint,
  ClipEntry,
  ClipQaMetrics,
  ClipSuppressLayer,
  GazeConfig,
  SkinId,
  SpriteManifest,
  StageContent,
  WindowTransitionEntry,
  WindowTransitionKind,
} from './types';

/**
 * 立绘素材 manifest 的唯一取数入口。
 *
 * 曾经 StageCanvas / 舞台设置 / 设置页三处各写一遍 fetch + 各一套错误文案，
 * 属于 view 层在做数据访问。manifest 由 scripts/build-sprites.mjs 生成/校验。
 */

export const SPRITES_BASE = '/sprites';
export const CHRISTMAS_SPRITES_BASE = '/sprites/christmas';

export function spritesBase(skin: SkinId = 'default'): string {
  return skin === 'christmas' ? CHRISTMAS_SPRITES_BASE : SPRITES_BASE;
}

const VALID_SUPPRESS: ReadonlySet<string> = new Set(['mouth', 'blink', 'breath']);

function finiteNumber(v: unknown): number | undefined {
  return typeof v === 'number' && Number.isFinite(v) ? v : undefined;
}

function normalizeClipEndpoint(raw: unknown): ClipEndpoint | undefined {
  if (!raw || typeof raw !== 'object') return undefined;
  const obj = raw as Record<string, unknown>;
  const out: ClipEndpoint = {};
  if (typeof obj.expression === 'string' && obj.expression.trim()) {
    out.expression = obj.expression.trim();
  }
  const expressions = toExpressionList(obj.expressions);
  if (expressions.length) out.expressions = expressions;
  if (typeof obj.pose === 'string' && obj.pose.trim()) {
    out.pose = obj.pose.trim();
  } else if (obj.pose === null) {
    out.pose = null;
  }
  const poses = toExpressionList(obj.poses);
  if (poses.length) out.poses = poses;
  return Object.keys(out).length ? out : undefined;
}

function normalizeClipQa(raw: unknown): ClipQaMetrics | undefined {
  if (!raw || typeof raw !== 'object') return undefined;
  const obj = raw as Record<string, unknown>;
  const out: ClipQaMetrics = {};
  for (const key of [
    'iouStart',
    'iouEnd',
    'driftPct',
    'faceSsim',
    'faceSsimStart',
    'faceSsimEnd',
    'alphaJitterPct',
    'alphaAreaJitterPct',
    'bytesTotal',
    'nFrames',
  ] as const) {
    const num = finiteNumber(obj[key]);
    if (num !== undefined) out[key] = num;
  }
  return Object.keys(out).length ? out : undefined;
}

export function normalizeClipEntry(raw: unknown): ClipEntry | null {
  if (!raw || typeof raw !== 'object') return null;
  const obj = raw as Record<string, unknown>;
  const frames = toExpressionList(obj.frames);
  if (!frames.length) return null;

  const rawFps = finiteNumber(obj.fps);
  const fps = rawFps && rawFps > 0 ? rawFps : 12;
  const kind: ClipEntry['kind'] = obj.kind === 'morph' ? 'morph' : 'frames';

  const entry: ClipEntry = {
    kind,
    frames,
    fps,
    loop: Boolean(obj.loop),
  };

  if (typeof obj.skin === 'string') entry.skin = obj.skin;
  if (Array.isArray(obj.backgrounds)) entry.backgrounds = toExpressionList(obj.backgrounds);
  if (obj.pingpong) entry.pingpong = true;

  const packWidth = finiteNumber(obj.packWidth);
  if (packWidth && packWidth > 0) entry.packWidth = packWidth;

  const from = normalizeClipEndpoint(obj.from);
  if (from) entry.from = from;

  const to = normalizeClipEndpoint(obj.to);
  if (to) entry.to = to;

  if (Array.isArray(obj.suppress)) {
    const filtered: ClipSuppressLayer[] = [];
    for (const item of obj.suppress) {
      if (typeof item === 'string' && VALID_SUPPRESS.has(item)) {
        const layer = item as ClipSuppressLayer;
        if (!filtered.includes(layer)) filtered.push(layer);
      }
    }
    entry.suppress = filtered;
  }

  if (typeof obj.interruptOnSpeech === 'boolean') {
    entry.interruptOnSpeech = obj.interruptOnSpeech;
  }

  const enterFadeMs = finiteNumber(obj.enterFadeMs);
  if (enterFadeMs !== undefined && enterFadeMs >= 0) entry.enterFadeMs = enterFadeMs;

  const exitFadeMs = finiteNumber(obj.exitFadeMs);
  if (exitFadeMs !== undefined && exitFadeMs >= 0) entry.exitFadeMs = exitFadeMs;

  const cooldownMs = finiteNumber(obj.cooldownMs);
  if (cooldownMs !== undefined && cooldownMs >= 0) entry.cooldownMs = cooldownMs;

  if (typeof obj.source === 'string' && obj.source.trim()) {
    entry.source = obj.source.trim();
  }

  if (obj.fullFrame === true) {
    entry.fullFrame = true;
  }

  const durationMs = finiteNumber(obj.durationMs);
  if (durationMs !== undefined && durationMs > 0) {
    entry.durationMs = durationMs;
  }

  if (typeof obj.description === 'string' && obj.description.trim()) {
    entry.description = obj.description.trim();
  }

  const qa = normalizeClipQa(obj.qa);
  if (qa) entry.qa = qa;

  return entry;
}

/**
 * 合并并归一 manifest 里的 clips 与兼容字段 transitions（同名时 clips 优先）。
 */
export function normalizeClipsMap(
  rawClips?: unknown,
  rawTransitions?: unknown,
): Record<string, ClipEntry> {
  const out: Record<string, ClipEntry> = {};
  const ingest = (source: unknown) => {
    if (!source || typeof source !== 'object') return;
    for (const [rawId, val] of Object.entries(source as Record<string, unknown>)) {
      const id = rawId.trim();
      if (!id) continue;
      const entry = normalizeClipEntry(val);
      if (entry) out[id] = entry;
    }
  };
  ingest(rawTransitions);
  ingest(rawClips);
  return out;
}

export function normalizeGazeConfig(raw: unknown): GazeConfig | undefined {
  if (!raw || typeof raw !== 'object') return undefined;
  const obj = raw as Record<string, unknown>;
  const out: GazeConfig = {};
  for (const dir of ['left', 'center', 'right', 'up', 'down'] as const) {
    if (typeof obj[dir] === 'string' && obj[dir].trim()) {
      out[dir] = obj[dir].trim();
    }
  }
  const packWidth = finiteNumber(obj.packWidth);
  if (packWidth && packWidth > 0) out.packWidth = packWidth;
  if (!out.left && !out.center && !out.right && !out.up && !out.down) return undefined;
  return out;
}

const VALID_WINDOW_TRANSITION_KINDS: ReadonlySet<string> = new Set(['video', 'frames']);

export function normalizeWindowTransitionEntry(raw: unknown): WindowTransitionEntry | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  const obj = raw as Record<string, unknown>;

  if (typeof obj.kind !== 'string' || !VALID_WINDOW_TRANSITION_KINDS.has(obj.kind)) {
    return null;
  }
  const kind = obj.kind as WindowTransitionKind;

  if (typeof obj.src !== 'string' || !obj.src.trim()) {
    return null;
  }
  const src = obj.src.trim();

  const durationMs = finiteNumber(obj.durationMs);
  if (durationMs === undefined || durationMs <= 0) {
    return null;
  }

  const entry: WindowTransitionEntry = {
    kind,
    src,
    durationMs,
  };

  const width = finiteNumber(obj.width);
  if (width !== undefined && width > 0) entry.width = width;

  const height = finiteNumber(obj.height);
  if (height !== undefined && height > 0) entry.height = height;

  const fps = finiteNumber(obj.fps);
  if (fps !== undefined && fps > 0) entry.fps = fps;

  const frames = finiteNumber(obj.frames);
  if (frames !== undefined && frames > 0) entry.frames = frames;

  if (typeof obj.alpha === 'boolean') entry.alpha = obj.alpha;

  const swapAtMs = finiteNumber(obj.swapAtMs);
  if (swapAtMs !== undefined && swapAtMs >= 0) {
    entry.swapAtMs = Math.min(durationMs, swapAtMs);
  }

  return entry;
}

export function normalizeWindowTransitions(
  raw: unknown,
): Record<string, WindowTransitionEntry> | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined;
  const out: Record<string, WindowTransitionEntry> = {};
  for (const [rawId, val] of Object.entries(raw as Record<string, unknown>)) {
    const id = rawId.trim();
    if (!id) continue;
    const entry = normalizeWindowTransitionEntry(val);
    if (entry) out[id] = entry;
  }
  return Object.keys(out).length ? out : undefined;
}

const VALID_BG_LOOP_KINDS: ReadonlySet<string> = new Set(['video', 'frames']);
const VALID_BG_LOOP_MODES: ReadonlySet<string> = new Set(['seamless', 'pingpong']);

export function normalizeBgLoop(raw: unknown): BgLoopEntry | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined;
  const obj = raw as Record<string, unknown>;

  if (typeof obj.kind !== 'string' || !VALID_BG_LOOP_KINDS.has(obj.kind)) {
    return undefined;
  }
  const kind = obj.kind as BgLoopKind;

  if (typeof obj.src !== 'string' || !obj.src.trim()) {
    return undefined;
  }
  const src = obj.src.trim();

  const entry: BgLoopEntry = {
    kind,
    src,
  };

  const width = finiteNumber(obj.width);
  if (width !== undefined && width > 0) entry.width = width;

  const height = finiteNumber(obj.height);
  if (height !== undefined && height > 0) entry.height = height;

  const fps = finiteNumber(obj.fps);
  if (fps !== undefined && fps > 0) entry.fps = fps;

  const durationMs = finiteNumber(obj.durationMs);
  if (durationMs !== undefined && durationMs > 0) entry.durationMs = durationMs;

  const frames = finiteNumber(obj.frames);
  if (frames !== undefined && frames > 0) entry.frames = frames;

  if (typeof obj.loop === 'boolean') entry.loop = obj.loop;

  if (typeof obj.loopMode === 'string' && VALID_BG_LOOP_MODES.has(obj.loopMode)) {
    entry.loopMode = obj.loopMode as BgLoopMode;
  }

  if (typeof obj.alpha === 'boolean') entry.alpha = obj.alpha;

  if (typeof obj.scene === 'string' && obj.scene.trim()) {
    entry.scene = obj.scene.trim();
  }

  return entry;
}

/**
 * 归一多场景 bgLoops 映射，并向下兼容合并单条 bgLoop（同名场景时 bgLoops 优先）。
 */
export function normalizeBgLoops(
  rawBgLoops?: unknown,
  rawBgLoop?: unknown,
): Record<string, BgLoopEntry> | undefined {
  const out: Record<string, BgLoopEntry> = {};

  const single = normalizeBgLoop(rawBgLoop);
  if (single) {
    const key = (single.scene ?? 'desk-night').trim() || 'desk-night';
    out[key] = { ...single, scene: key };
  }

  if (rawBgLoops && typeof rawBgLoops === 'object' && !Array.isArray(rawBgLoops)) {
    for (const [rawKey, val] of Object.entries(rawBgLoops as Record<string, unknown>)) {
      const entry = normalizeBgLoop(val);
      if (!entry) continue;
      const key = rawKey.trim() || (entry.scene ?? '').trim();
      if (!key) continue;
      out[key] = { ...entry, scene: entry.scene ?? key };
    }
  }

  return Object.keys(out).length ? out : undefined;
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
    clips?: unknown;
    transitions?: unknown;
    gaze?: unknown;
    windowTransitions?: unknown;
    bgLoop?: unknown;
    bgLoops?: unknown;
  };

  const normalizedEmotionMap: Record<string, string[]> = {};
  if (input.emotionMap && typeof input.emotionMap === 'object') {
    for (const [emotion, val] of Object.entries(input.emotionMap)) {
      normalizedEmotionMap[emotion] = toExpressionList(val);
    }
  }

  const clips = normalizeClipsMap(input.clips, input.transitions);
  const gaze = normalizeGazeConfig(input.gaze);
  const windowTransitions = normalizeWindowTransitions(input.windowTransitions);
  const bgLoop = normalizeBgLoop(input.bgLoop);
  const bgLoops = normalizeBgLoops(input.bgLoops, input.bgLoop);

  return {
    version: input.version ?? 2,
    assetRevision: input.assetRevision,
    canvas: input.canvas ?? { width: 1024, height: 1024 },
    packWidth: input.packWidth ?? 768,
    layerOrder: input.layerOrder ?? ['underlay', 'body', 'head', 'mouth'],
    fallback: input.fallback ?? { expression: 'eyes_closed', eye: 'open', mouth: 'closed' },
    emotionMap: normalizedEmotionMap as Record<Emotion, string[]>,
    motionMap: input.motionMap ?? {},
    expressions: input.expressions ?? {},
    backgrounds: input.backgrounds ?? {},
    clips,
    ...(gaze ? { gaze } : {}),
    ...(windowTransitions ? { windowTransitions } : {}),
    ...(bgLoop ? { bgLoop } : {}),
    ...(bgLoops ? { bgLoops } : {}),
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
  sameSkinOnly = false,
): Promise<SpriteManifest> {
  const base = spritesBase(skin);
  const url = manifestUrl(base, version);

  if (!sameSkinOnly && skin === 'christmas') {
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
  const manifest = normalizeSpriteManifest(await r.json(), base);
  if (sameSkinOnly) {
    const christmas = skin === 'christmas';
    const neutral = manifest.expressions[christmas ? 'xmas_normal' : 'normal'];
    if (!neutral?.rig || !neutral.rig.body || !neutral.rig.headOpen || !neutral.rig.mouthClosed ||
        manifest.packWidth !== 960 || manifest.canvas.width !== 1024 || manifest.canvas.height !== 1024 ||
        Object.keys(manifest.expressions).some(key => key.startsWith('xmas_') !== christmas)) {
      throw new Error('衣装素材不完整');
    }
    if (christmas) {
      manifest.clips = {};
      delete manifest.gaze;
      delete manifest.windowTransitions;
      delete manifest.bgLoop;
      delete manifest.bgLoops;
    }
  }
  return manifest;
}

/** 用户可见页面只读目标分装。旧版清单工具仍支持跨包查询。 */
export function loadSameSkinManifest(skin: SkinId, version?: number | string) {
  return loadSpriteManifest(skin, version, true);
}

/** 仅供已验签并原子激活的本地包注入。根路径含版本，Pixi URL 也随 revision 隔离。 */
export function verifiedGroups(index: import('./assetTier').VariantIndex, root: string,
  manifests: Map<string, SpriteManifest>, skin: string, budget: number): import('./assetTier').VerifiedPack {
  const groups = new Map<string, SpriteManifest>();
  for (const t of index.tiers) {
    const m = manifests.get(t.manifest);
    if (!m || offlineOnly(index) || offlineOnly(t) || !['default','christmas'].includes(skin) || t.skin !== skin || m.version !== 3 || m.canvas.width !== index.logicalWidth ||
      m.canvas.height !== index.logicalWidth || m.packWidth !== t.packWidth) continue;
    const baseUrl = root.replace(/\/$/, '') + '/' + [t.skin, t.group, t.packWidth, t.assetRevision].join('/');
    const normalized = normalizeSpriteManifest(m, baseUrl);
    if (t.group === 'rig') {
      for (const entry of Object.values(normalized.expressions)) entry.poses ??= {};
    }
    if (t.group === 'clips' && Object.values(normalized.clips ?? {}).some(c =>
      c.packWidth !== t.packWidth || (c.skin && c.skin !== skin))) continue;
    if (t.group === 'gaze' && normalized.gaze?.packWidth !== t.packWidth) continue;
    groups.set(t.manifest, normalized);
  }
  return { index, groups, skin, budget };
}
