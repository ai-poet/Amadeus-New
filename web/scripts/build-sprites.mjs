#!/usr/bin/env node
/**
 * 立绘与预制动画素材清单校验工具（P0 工程地基）。
 *
 * 用法：
 *   node web/scripts/build-sprites.mjs --check
 *   node web/scripts/build-sprites.mjs --check --manifest /path/to/manifest.json
 *   node web/scripts/build-sprites.mjs --check --root web/public/sprites
 */

import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

export const MIN_CLIP_FRAMES = 8;
/** 单条 clip 帧总体积上限：1.5 MiB（清晰度优先，960×960 q96@8fps 单条最高 ~1.27MB） */
export const MAX_CLIP_BYTES = Math.floor(1.5 * 1024 * 1024);
/** 单条 windowTransition 视频体积上限：1.0 MiB（1,048,576 字节） */
export const MAX_WINDOW_TRANSITION_BYTES = 1 * 1024 * 1024;

const VALID_CLIP_KINDS = new Set(['frames', 'morph']);
const VALID_WINDOW_TRANSITION_KINDS = new Set(['video', 'frames']);
const VALID_BG_LOOP_KINDS = new Set(['video', 'frames']);
const GAZE_DIRECTIONS = ['left', 'center', 'right', 'up', 'down'];

/**
 * 纯 Node 解析 WebP（VP8X / VP8L / VP8 ）头部尺寸，零第三方依赖。
 * 返回 { width, height, format } 或 null（非法/非 WebP）。
 */
export function readWebpDimensions(buf) {
  if (!Buffer.isBuffer(buf) || buf.length < 30) return null;
  if (buf.toString('ascii', 0, 4) !== 'RIFF' || buf.toString('ascii', 8, 12) !== 'WEBP') {
    return null;
  }
  const chunk = buf.toString('ascii', 12, 16);
  if (chunk === 'VP8X') {
    const width = 1 + (buf[24] | (buf[25] << 8) | (buf[26] << 16));
    const height = 1 + (buf[27] | (buf[28] << 8) | (buf[29] << 16));
    return width > 0 && height > 0 ? { width, height, format: 'VP8X' } : null;
  }
  if (chunk === 'VP8L') {
    if (buf[20] !== 0x2f) return null;
    const bits = buf.readUInt32LE(21);
    const width = (bits & 0x3fff) + 1;
    const height = ((bits >> 14) & 0x3fff) + 1;
    return width > 0 && height > 0 ? { width, height, format: 'VP8L' } : null;
  }
  if (chunk === 'VP8 ') {
    if (buf[23] !== 0x9d || buf[24] !== 0x01 || buf[25] !== 0x2a) return null;
    const width = buf.readUInt16LE(26) & 0x3fff;
    const height = buf.readUInt16LE(28) & 0x3fff;
    return width > 0 && height > 0 ? { width, height, format: 'VP8 ' } : null;
  }
  return null;
}

function resolveSafeRelative(baseDir, relPath) {
  if (typeof relPath !== 'string') return null;
  const trimmed = relPath.trim();
  if (!trimmed || path.isAbsolute(trimmed)) return null;
  const resolved = path.resolve(baseDir, trimmed);
  const rel = path.relative(baseDir, resolved);
  if (rel.startsWith('..') || path.isAbsolute(rel)) return null;
  return resolved;
}

function checkClipMap(skinDir, manifestPackWidth, mapName, clipMap, errors) {
  if (clipMap === undefined || clipMap === null) return 0;
  if (typeof clipMap !== 'object' || Array.isArray(clipMap)) {
    errors.push(`${mapName} 必须是对象`);
    return 0;
  }

  let count = 0;
  for (const [clipId, clip] of Object.entries(clipMap)) {
    count += 1;
    const prefix = `${mapName}.${clipId}`;
    if (!clip || typeof clip !== 'object' || Array.isArray(clip)) {
      errors.push(`${prefix}: 条目必须是对象`);
      continue;
    }

    if (clip.kind !== undefined && !VALID_CLIP_KINDS.has(clip.kind)) {
      errors.push(`${prefix}: kind 无效（${String(clip.kind)}），应为 "frames" 或 "morph"`);
    }

    if (clip.fps !== undefined && (typeof clip.fps !== 'number' || !Number.isFinite(clip.fps) || clip.fps <= 0)) {
      errors.push(`${prefix}: fps 必须是正数（当前: ${String(clip.fps)}）`);
    } else if (clip.fps === undefined) {
      errors.push(`${prefix}: fps 必须是正数（当前: undefined）`);
    }

    if (clip.interruptOnSpeech !== undefined && typeof clip.interruptOnSpeech !== 'boolean') {
      errors.push(`${prefix}: interruptOnSpeech 必须是 boolean（当前: ${String(clip.interruptOnSpeech)}）`);
    }

    if (clip.fullFrame !== undefined && typeof clip.fullFrame !== 'boolean') {
      errors.push(`${prefix}: fullFrame 必须是 boolean（当前: ${String(clip.fullFrame)}）`);
    }

    if (
      clip.durationMs !== undefined &&
      (typeof clip.durationMs !== 'number' || !Number.isFinite(clip.durationMs) || clip.durationMs <= 0)
    ) {
      errors.push(`${prefix}: durationMs 必须是正数（当前: ${String(clip.durationMs)}）`);
    }

    if (clip.description !== undefined && typeof clip.description !== 'string') {
      errors.push(`${prefix}: description 必须是字符串（当前: ${String(clip.description)}）`);
    }

    let expectedWidth = manifestPackWidth;
    if (clip.packWidth !== undefined) {
      if (
        typeof clip.packWidth !== 'number' ||
        !Number.isInteger(clip.packWidth) ||
        clip.packWidth <= 0
      ) {
        errors.push(`${prefix}: packWidth 必须是正整数（当前: ${String(clip.packWidth)}）`);
      } else {
        expectedWidth = clip.packWidth;
      }
    }

    if (!Array.isArray(clip.frames)) {
      errors.push(`${prefix}: frames 必须是数组`);
      continue;
    }

    if (clip.frames.length < MIN_CLIP_FRAMES) {
      errors.push(
        `${prefix}: 帧数不足（当前 ${clip.frames.length} 帧，要求至少 ${MIN_CLIP_FRAMES} 帧）`,
      );
    }

    let totalBytes = 0;
    let firstDims = null;

    for (let i = 0; i < clip.frames.length; i += 1) {
      const rel = clip.frames[i];
      const fullPath = resolveSafeRelative(skinDir, rel);
      if (!fullPath) {
        errors.push(`${prefix}.frames[${i}]: 非法相对路径 "${String(rel)}"`);
        continue;
      }
      if (!existsSync(fullPath)) {
        errors.push(`${prefix}.frames[${i}]: 帧文件不存在 (${rel})`);
        continue;
      }
      const st = statSync(fullPath);
      if (!st.isFile() || st.size === 0) {
        errors.push(`${prefix}.frames[${i}]: 帧文件为空或不是普通文件 (${rel})`);
        continue;
      }
      totalBytes += st.size;

      const buf = readFileSync(fullPath);
      const dims = readWebpDimensions(buf);
      if (!dims) {
        errors.push(`${prefix}.frames[${i}]: 不是合法 WebP 文件 (${rel})`);
        continue;
      }
      if (expectedWidth && dims.width !== expectedWidth) {
        errors.push(
          `${prefix}.frames[${i}]: 宽度 ${dims.width} 与 packWidth=${expectedWidth} 不一致 (${rel})`,
        );
      }
      if (!firstDims) {
        firstDims = dims;
      } else if (dims.width !== firstDims.width || dims.height !== firstDims.height) {
        errors.push(
          `${prefix}.frames[${i}]: 尺寸 ${dims.width}x${dims.height} 与首帧 ${firstDims.width}x${firstDims.height} 不一致 (${rel})`,
        );
      }
    }

    if (totalBytes > MAX_CLIP_BYTES) {
      const mb = (totalBytes / (1024 * 1024)).toFixed(2);
      errors.push(
        `${prefix}: 单条总体积 ${mb}MB（${totalBytes} bytes）超过上限 1.5MB（${MAX_CLIP_BYTES} bytes）`,
      );
    }
  }
  return count;
}

function checkGaze(skinDir, manifestPackWidth, gaze, errors) {
  if (gaze === undefined || gaze === null) return 0;
  if (typeof gaze !== 'object' || Array.isArray(gaze)) {
    errors.push('gaze 必须是对象');
    return 0;
  }

  let expectedWidth = null;
  if (gaze.packWidth !== undefined) {
    if (
      typeof gaze.packWidth !== 'number' ||
      !Number.isInteger(gaze.packWidth) ||
      gaze.packWidth <= 0
    ) {
      errors.push(`gaze.packWidth 必须是正整数（当前: ${String(gaze.packWidth)}）`);
    } else {
      expectedWidth = gaze.packWidth;
    }
  }

  let count = 0;
  for (const dir of GAZE_DIRECTIONS) {
    if (!(dir in gaze) || gaze[dir] === undefined || gaze[dir] === null) continue;
    const rel = gaze[dir];
    const fullPath = resolveSafeRelative(skinDir, rel);
    if (!fullPath) {
      errors.push(`gaze.${dir}: 非法相对路径 "${String(rel)}"`);
      continue;
    }
    if (!existsSync(fullPath)) {
      errors.push(`gaze.${dir}: 文件不存在 (${rel})`);
      continue;
    }
    const st = statSync(fullPath);
    if (!st.isFile() || st.size === 0) {
      errors.push(`gaze.${dir}: 文件为空或不是普通文件 (${rel})`);
      continue;
    }
    if (fullPath.toLowerCase().endsWith('.webp')) {
      const dims = readWebpDimensions(readFileSync(fullPath));
      if (!dims) {
        errors.push(`gaze.${dir}: 不是合法 WebP 文件 (${rel})`);
        continue;
      }
      const targetWidth = expectedWidth ?? (manifestPackWidth || null);
      if (expectedWidth && dims.width !== targetWidth) {
        errors.push(
          `gaze.${dir}: 宽度 ${dims.width} 与 gaze.packWidth=${targetWidth} 不一致 (${rel})`,
        );
      }
    }
    count += 1;
  }
  return count;
}

function checkWindowTransitions(skinDir, windowTransitions, errors) {
  if (windowTransitions === undefined || windowTransitions === null) return 0;
  if (typeof windowTransitions !== 'object' || Array.isArray(windowTransitions)) {
    errors.push('windowTransitions 必须是对象');
    return 0;
  }

  let count = 0;
  for (const [id, entry] of Object.entries(windowTransitions)) {
    count += 1;
    const prefix = `windowTransitions.${id}`;
    if (!entry || typeof entry !== 'object' || Array.isArray(entry)) {
      errors.push(`${prefix}: 条目必须是对象`);
      continue;
    }

    if (typeof entry.kind !== 'string' || !VALID_WINDOW_TRANSITION_KINDS.has(entry.kind)) {
      errors.push(`${prefix}: kind 无效（${String(entry.kind)}），应为 "video" 或 "frames"`);
    }

    if (
      typeof entry.durationMs !== 'number' ||
      !Number.isFinite(entry.durationMs) ||
      entry.durationMs <= 0
    ) {
      errors.push(`${prefix}: durationMs 必须是正数（当前: ${String(entry.durationMs)}）`);
    }

    if (entry.swapAtMs !== undefined) {
      if (
        typeof entry.swapAtMs !== 'number' ||
        !Number.isFinite(entry.swapAtMs) ||
        entry.swapAtMs < 0 ||
        (typeof entry.durationMs === 'number' &&
          Number.isFinite(entry.durationMs) &&
          entry.durationMs > 0 &&
          entry.swapAtMs > entry.durationMs)
      ) {
        errors.push(
          `${prefix}: swapAtMs 必须在 [0, durationMs] 范围内（当前: ${String(entry.swapAtMs)}）`,
        );
      }
    }

    const fullPath = resolveSafeRelative(skinDir, entry.src);
    if (!fullPath) {
      errors.push(`${prefix}.src: 非法相对路径 "${String(entry.src)}"`);
      continue;
    }
    if (!existsSync(fullPath)) {
      errors.push(`${prefix}.src: 文件不存在 (${entry.src})`);
      continue;
    }
    const st = statSync(fullPath);
    if (!st.isFile() || st.size === 0) {
      errors.push(`${prefix}.src: 文件为空或不是普通文件 (${entry.src})`);
    } else if (st.size > MAX_WINDOW_TRANSITION_BYTES) {
      const mb = (st.size / (1024 * 1024)).toFixed(2);
      errors.push(
        `${prefix}.src: 单条体积 ${mb}MB（${st.size} bytes）超过上限 1.0MB（${MAX_WINDOW_TRANSITION_BYTES} bytes）`,
      );
    }
  }
  return count;
}

function checkBgLoopEntry(skinDir, prefix, bgLoop, errors) {
  if (!bgLoop || typeof bgLoop !== 'object' || Array.isArray(bgLoop)) {
    errors.push(`${prefix} 必须是对象`);
    return 0;
  }

  if (typeof bgLoop.kind !== 'string' || !VALID_BG_LOOP_KINDS.has(bgLoop.kind)) {
    errors.push(`${prefix}: kind 无效（${String(bgLoop.kind)}），应为 "video" 或 "frames"`);
  }

  if (
    bgLoop.durationMs !== undefined &&
    (typeof bgLoop.durationMs !== 'number' || !Number.isFinite(bgLoop.durationMs) || bgLoop.durationMs <= 0)
  ) {
    errors.push(`${prefix}: durationMs 必须是正数（当前: ${String(bgLoop.durationMs)}）`);
  }

  if (
    bgLoop.fps !== undefined &&
    (typeof bgLoop.fps !== 'number' || !Number.isFinite(bgLoop.fps) || bgLoop.fps <= 0)
  ) {
    errors.push(`${prefix}: fps 必须是正数（当前: ${String(bgLoop.fps)}）`);
  }

  if (
    bgLoop.frames !== undefined &&
    (typeof bgLoop.frames !== 'number' || !Number.isInteger(bgLoop.frames) || bgLoop.frames <= 0)
  ) {
    errors.push(`${prefix}: frames 必须是正整数（当前: ${String(bgLoop.frames)}）`);
  }

  const fullPath = resolveSafeRelative(skinDir, bgLoop.src);
  if (!fullPath) {
    errors.push(`${prefix}.src: 非法相对路径 "${String(bgLoop.src)}"`);
  } else if (!existsSync(fullPath)) {
    errors.push(`${prefix}.src: 文件不存在 (${bgLoop.src})`);
  } else {
    const st = statSync(fullPath);
    if (!st.isFile() || st.size === 0) {
      errors.push(`${prefix}.src: 文件为空或不是普通文件 (${bgLoop.src})`);
    }
  }

  return 1;
}

function checkBgLoop(skinDir, bgLoop, errors) {
  if (bgLoop === undefined || bgLoop === null) return 0;
  return checkBgLoopEntry(skinDir, 'bgLoop', bgLoop, errors);
}

function checkBgLoops(skinDir, bgLoops, errors) {
  if (bgLoops === undefined || bgLoops === null) return 0;
  if (typeof bgLoops !== 'object' || Array.isArray(bgLoops)) {
    errors.push('bgLoops 必须是对象');
    return 0;
  }
  let count = 0;
  for (const [sceneKey, entry] of Object.entries(bgLoops)) {
    count += checkBgLoopEntry(skinDir, `bgLoops.${sceneKey}`, entry, errors);
  }
  return count;
}

function checkMotionMapClipRefs(manifest, errors) {
  const motionMap = manifest.motionMap;
  if (!motionMap || typeof motionMap !== 'object' || Array.isArray(motionMap)) return;

  const knownClips = new Set();
  for (const map of [manifest.clips, manifest.transitions]) {
    if (map && typeof map === 'object' && !Array.isArray(map)) {
      for (const id of Object.keys(map)) {
        const trimmed = id.trim();
        if (trimmed) knownClips.add(trimmed);
      }
    }
  }

  for (const [action, spec] of Object.entries(motionMap)) {
    if (!spec || typeof spec !== 'object' || Array.isArray(spec)) continue;
    for (const field of ['clip', 'transition']) {
      if (!(field in spec) || spec[field] === undefined || spec[field] === null) continue;
      const ref = spec[field];
      if (typeof ref !== 'string' || !ref.trim()) {
        errors.push(`motionMap.${action}.${field}: 必须是非空字符串（当前: ${String(ref)}）`);
      } else if (!knownClips.has(ref.trim())) {
        errors.push(`motionMap.${action}.${field}: 引用了不存在的片段 "${ref}"`);
      }
    }
  }
}

/**
 * 校验单个皮肤 manifest.json 及其引用的立绘、背景、clips（含兼容 transitions）、gaze、windowTransitions 与 bgLoop 文件。
 */
export function checkManifestFile(manifestPath) {
  const resolvedManifest = path.resolve(manifestPath);
  const skinDir = path.dirname(resolvedManifest);
  const errors = [];
  const stats = { expressions: 0, backgrounds: 0, clips: 0, gaze: 0, windowTransitions: 0, bgLoop: 0 };

  if (!existsSync(resolvedManifest)) {
    return {
      ok: false,
      manifestPath: resolvedManifest,
      errors: [`manifest 不存在: ${resolvedManifest}`],
      stats,
    };
  }

  let manifest;
  try {
    manifest = JSON.parse(readFileSync(resolvedManifest, 'utf8'));
  } catch (err) {
    return {
      ok: false,
      manifestPath: resolvedManifest,
      errors: [`manifest JSON 解析失败: ${err instanceof Error ? err.message : String(err)}`],
      stats,
    };
  }

  const manifestPackWidth =
    typeof manifest.packWidth === 'number' && Number.isInteger(manifest.packWidth) && manifest.packWidth > 0
      ? manifest.packWidth
      : 0;
  if (!manifestPackWidth) {
    errors.push(`packWidth 必须是正整数（当前: ${String(manifest.packWidth)}）`);
  }

  // 1. 校验现有静态立绘表情与姿势引用（尺寸与 packWidth 一致，避免整包档位混用）
  const checkStaticWebp = (file, label) => {
    const p = resolveSafeRelative(skinDir, file);
    if (!p || !existsSync(p)) {
      errors.push(`${label} 不存在 (${file})`);
      return;
    }
    if (!p.toLowerCase().endsWith('.webp')) return;
    const dims = readWebpDimensions(readFileSync(p));
    if (!dims) {
      errors.push(`${label} 不是合法 WebP (${file})`);
      return;
    }
    if (manifestPackWidth && (dims.width !== manifestPackWidth || dims.height !== manifestPackWidth)) {
      errors.push(`${label} 尺寸 ${dims.width}x${dims.height} 与 packWidth=${manifestPackWidth} 不一致 (${file})`);
    }
  };
  if (manifest.expressions && typeof manifest.expressions === 'object') {
    for (const [expr, entry] of Object.entries(manifest.expressions)) {
      stats.expressions += 1;
      if (entry?.underlay) checkStaticWebp(`sprites/${expr}/${entry.underlay}`, `expressions.${expr}.underlay`);
      if (entry?.rig && typeof entry.rig === 'object') {
        for (const [slot, file] of Object.entries(entry.rig)) {
          if (!file) continue;
          checkStaticWebp(`sprites/${expr}/${file}`, `expressions.${expr}.rig.${slot}`);
        }
      }
      if (entry?.poses && typeof entry.poses === 'object') {
        for (const [poseId, pose] of Object.entries(entry.poses)) {
          if (!pose?.files || typeof pose.files !== 'object') continue;
          for (const [slot, file] of Object.entries(pose.files)) {
            if (!file) continue;
            checkStaticWebp(`sprites/${expr}/${file}`, `expressions.${expr}.poses.${poseId}.${slot}`);
          }
        }
      }
    }
  }

  // 2. 校验背景引用
  if (manifest.backgrounds && typeof manifest.backgrounds === 'object') {
    for (const [place, times] of Object.entries(manifest.backgrounds)) {
      if (!times || typeof times !== 'object') continue;
      for (const [time, file] of Object.entries(times)) {
        if (!file) continue;
        stats.backgrounds += 1;
        const p = resolveSafeRelative(skinDir, file);
        if (!p || !existsSync(p)) {
          errors.push(`backgrounds.${place}.${time} 不存在 (${file})`);
        }
      }
    }
  }

  // 3. 校验 clips 与兼容 transitions（缺省或空对象直接通过）
  stats.clips += checkClipMap(skinDir, manifestPackWidth, 'clips', manifest.clips, errors);
  stats.clips += checkClipMap(skinDir, manifestPackWidth, 'transitions', manifest.transitions, errors);

  // 3.5 校验 motionMap.*.clip / transition 引用有效性
  checkMotionMapClipRefs(manifest, errors);

  // 4. 校验 gaze 引用（缺省直接通过）
  stats.gaze = checkGaze(skinDir, manifestPackWidth, manifest.gaze, errors);

  // 5. 校验 windowTransitions 引用（缺省直接通过）
  stats.windowTransitions = checkWindowTransitions(skinDir, manifest.windowTransitions, errors);

  // 6. 校验 bgLoop 与多场景 bgLoops 引用（缺省直接通过）
  stats.bgLoop = checkBgLoop(skinDir, manifest.bgLoop, errors) + checkBgLoops(skinDir, manifest.bgLoops, errors);

  return {
    ok: errors.length === 0,
    manifestPath: resolvedManifest,
    errors,
    stats,
  };
}

/** 扫描 sprites 根目录（default + 一级皮肤子目录）下的所有 manifest.json。 */
export function discoverManifests(spritesRoot) {
  const root = path.resolve(spritesRoot);
  const found = [];
  const rootManifest = path.join(root, 'manifest.json');
  if (existsSync(rootManifest)) found.push(rootManifest);

  if (existsSync(root)) {
    for (const entry of readdirSync(root, { withFileTypes: true })) {
      if (!entry.isDirectory()) continue;
      const sub = path.join(root, entry.name, 'manifest.json');
      if (existsSync(sub)) found.push(sub);
    }
  }
  return found;
}

function parseArgs(argv) {
  const opts = { check: false, help: false, root: null, manifests: [] };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === '--check') {
      opts.check = true;
    } else if (arg === '-h' || arg === '--help') {
      opts.help = true;
    } else if (arg === '--root' && argv[i + 1]) {
      opts.root = argv[++i];
    } else if (arg === '--manifest' && argv[i + 1]) {
      opts.manifests.push(argv[++i]);
    }
  }
  return opts;
}

function main() {
  const opts = parseArgs(process.argv.slice(2));
  if (opts.help || !opts.check) {
    console.log(
      [
        '用法: node web/scripts/build-sprites.mjs --check [--root <spritesDir>] [--manifest <path>]',
        '',
        '校验 manifest.json 中引用的立绘、背景、clips（含兼容 transitions）、gaze、windowTransitions 与 bgLoop 素材：',
        `  - clips 帧文件全部存在、帧数 >= ${MIN_CLIP_FRAMES}、单条总体积 <= 1.5MB、帧宽与 packWidth 一致`,
        '  - gaze.left/center/right/up/down 引用文件存在',
        '  - windowTransitions.<id>.src 引用文件存在且 kind/durationMs 合法',
        '  - bgLoop.src 引用文件存在且 kind 合法',
        '  - 无 clips / gaze / windowTransitions / bgLoop 时直接通过',
      ].join('\n'),
    );
    process.exit(opts.help ? 0 : 1);
  }

  const scriptDir = path.dirname(fileURLToPath(import.meta.url));
  const defaultRoot = path.resolve(scriptDir, '..', 'public', 'sprites');
  const manifests = opts.manifests.length
    ? opts.manifests.map((m) => path.resolve(m))
    : discoverManifests(opts.root ?? defaultRoot);

  if (manifests.length === 0) {
    console.error(`[build-sprites] 未找到任何 manifest.json（目录: ${opts.root ?? defaultRoot}）`);
    process.exit(1);
  }

  let hasFailure = false;
  for (const manifestPath of manifests) {
    const res = checkManifestFile(manifestPath);
    const label = path.relative(process.cwd(), res.manifestPath) || res.manifestPath;
    if (res.ok) {
      console.log(
        `[OK] ${label} (expressions=${res.stats.expressions}, backgrounds=${res.stats.backgrounds}, clips=${res.stats.clips}, gaze=${res.stats.gaze}, windowTransitions=${res.stats.windowTransitions}, bgLoop=${res.stats.bgLoop})`,
      );
    } else {
      hasFailure = true;
      console.error(`[FAIL] ${label}`);
      for (const err of res.errors) {
        console.error(`  - ${err}`);
      }
    }
  }

  process.exit(hasFailure ? 1 : 0);
}

const isDirectRun =
  process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);
if (isDirectRun) {
  main();
}
