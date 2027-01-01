#!/usr/bin/env node
import { identicalEndpoints, inspectDelivery } from './inspect-delivery.mjs';
import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync, realpathSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { checkManifestFile, MAX_CLIP_BYTES, readWebpDimensions } from './build-sprites.mjs';
import { parseVariantIndex, safeAssetPath } from '../src/app/stage/variantIndex.mjs';

const MiB = 1024 ** 2;
const hash = data => createHash('sha256').update(data).digest('hex');
function check(condition, message) {
  if (!condition) throw new Error(message);
}
function resolve(root, rel) {
  check(safeAssetPath(rel), '非法相对路径 ' + rel);
  const file = path.join(root, rel);
  check(realpathSync(file) === path.join(realpathSync(root), rel), '禁止链接 ' + file);
  return file;
}
function dimensions(file, data) {
  if (file.endsWith('.webp')) return readWebpDimensions(data);
  check(file.endsWith('.webm'), '不支持的资源 ' + file);
  return JSON.parse(execFileSync('ffprobe', ['-v','error','-protocol_whitelist','file',
    '-f','matroska','-select_streams','v:0','-show_entries','stream=width,height',
    '-of','json',file], {encoding:'utf8',timeout:5000})).streams[0];
}

export function checkClipBudget(width, size) {
  const max = width === 2048 ? 6 * MiB : MAX_CLIP_BYTES;
  check(size <= max, '片段超过硬限 ' + max);
  return width === 2048 && size > 4.5 * MiB;
}

function checkClip(id, clip, width, files) {
  check(clip.packWidth === width && clip.fps > 0 && Array.isArray(clip.frames) &&
    clip.frames.length >= 8 && new Set(clip.frames).size === clip.frames.length, id + ' 帧序或档位无效');
  let bytes = 0;
  for (const [i, file] of clip.frames.entries()) {
    const suffix = /(\d+)\.webp$/.exec(file);
    check(files[file] && suffix && Number(suffix[1]) === i, id + ' 文件缺失或乱序 ' + file);
    bytes += files[file].bytes;
  }
  if (checkClipBudget(width, bytes)) console.warn(id, '超过 4.5 MiB 目标');
  if (!['idle_window','idle_hair'].includes(id)) return;
  const window = id === 'idle_window';
  const q = clip.qa;
  check(clip.frames.length === (window ? 24 : 20) && clip.fps === 8 && clip.loop === false &&
    clip.durationMs === clip.frames.length * 125 && clip.from?.expression && clip.to?.expression &&
    ['mouth','blink','breath'].every(k => clip.suppress?.includes(k)) &&
    clip.cooldownMs === (window ? 480000 : 420000) && clip.skin &&
    clip.content?.widthRatio > 0 && clip.content.heightRatio > 0 &&
    clip.backgrounds?.length && clip.bounds?.length === clip.frames.length &&
    clip.bounds.every(b => Array.isArray(b) && b.length === 4 &&
      b.every(x => Number.isFinite(x) && x >= 0 && x <= width) && b[0] < b[2] && b[1] < b[3]),
    id + ' 缺动作元数据或边界错误');
  if (clip.skin === 'original_test' && clip[identicalEndpoints]) return;
  check(q?.iouStart >= .99 && q.iouEnd >= .99 && q.faceSsimStart >= .90 &&
    q.faceSsimEnd >= .90 && q.driftPct >= 0 && q.driftPct <= 1, id + ' QA 未通过');
}

function references(t, m) {
  const refs = [];
  switch (t.group) {
    case 'rig':
      for (const [name, expr] of Object.entries(m.expressions)) {
        const rig = expr.rig;
        check(rig.body && rig.headOpen && rig.headClosed && rig.mouthClosed && rig.mouthSmall && rig.mouthOpen,
          name + ' 缺少分层');
        const layers = [expr.underlay,...Object.values(rig)];
        for (const pose of Object.values(expr.poses ?? {})) layers.push(...Object.values(pose.files));
        refs.push(...layers.filter(Boolean).map(file => 'sprites/' + name + '/' + file));
      }
      break;
    case 'clips':
      for (const [id, clip] of Object.entries(m.clips)) {
        check(!clip.skin || clip.skin === t.skin, id + ' 皮肤不匹配');
        checkClip(id, clip, t.packWidth, m.files);
        refs.push(...clip.frames);
      }
      break;
    case 'gaze':
      check(m.gaze.packWidth === t.packWidth, 'gaze 档位错误');
      for (const dir of ['left','center','right','up','down']) refs.push(m.gaze[dir]);
      break;
    case 'background':
      for (const scene of Object.values(m.backgrounds)) refs.push(...Object.values(scene));
      break;
    case 'transition':
      for (const item of Object.values({...m.windowTransitions,...m.bgLoops})) {
        check(item.width === m.files[item.src]?.width && item.height === m.files[item.src]?.height, '视频尺寸不匹配');
        refs.push(item.src);
      }
  }
  check(refs.length && refs.every(rel => Object.hasOwn(m.files,rel)), '资源未列入清单');
}

function normalizeReleaseManifest(raw, t, manifestDir, resolve) {
  const first = raw.files[0]?.path ?? '';
  const skinRootStyle = first.startsWith(t.packWidth + '/');
  const files = {};
  check(raw.fileCount === raw.files.length, '文件数与清单不一致 ' + t.manifest);
  for (const f of raw.files) {
    let rel = f.path;
    if (skinRootStyle) {
      check(rel.startsWith(t.packWidth + '/'), '圣诞资源路径基准异常 ' + rel);
      rel = rel.slice(String(t.packWidth).length + 1);
    }
    check(safeAssetPath(rel), '非法资源路径 ' + rel);
    check(typeof f.width === 'number' && f.width > 0 && typeof f.height === 'number' && f.height > 0 &&
      Number.isSafeInteger(f.bytes) && f.bytes > 0 && /^[0-9a-f]{64}$/.test(f.sha256 ?? ''), '资源元数据缺失 ' + rel);
    check(!Object.hasOwn(files, rel), '重复资源路径 ' + rel);
    files[rel] = { width: f.width, height: f.height, bytes: f.bytes, sha256: f.sha256 };
  }
  for (const key of ['skin', 'group', 'packWidth', 'assetRevision', 'source', 'bytes']) {
    if (raw[key] !== undefined) check(raw[key] === t[key], key + ' 与档位不一致');
  }
  return { ...raw, version: 3, files };
}

export function checkVariants(file) {
  if (!existsSync(file)) return 0;
  const input = JSON.parse(readFileSync(file,'utf8'));
  if (input.version === 3) {
    const legacy = checkManifestFile(file);
    check(legacy.ok, legacy.errors.join('\n'));
    return 1;
  }
  if (input.kind === 'independent-skin-indexes') {
    check(input.version === 1 && input.logicalWidth === 1024 && input.source === 'restored' &&
      Array.isArray(input.entries) && input.entries.length > 0, '双入口索引无效');
    const seen = new Set();
    let total = 0;
    for (const entry of input.entries) {
      check(entry && typeof entry.skin === 'string' && !seen.has(entry.skin), '重复或缺失皮肤入口');
      seen.add(entry.skin);
      check(['default', 'christmas'].includes(entry.skin), '不支持的皮肤入口 ' + entry.skin);
      check(typeof entry.assetRevision === 'string' && entry.assetRevision.length > 0, '缺少资产版本');
      const full = resolve(path.dirname(file), entry.path);
      const data = readFileSync(full);
      check(data.length === entry.bytes && hash(data) === entry.sha256, '子索引字节或摘要不匹配 ' + entry.path);
      total += checkVariants(full);
    }
    return total;
  }
  const index = parseVariantIndex(input);
  if (index.testOnly) {
    check(index.skin === 'original_test' && !index.autoLoad && !index.productionReady &&
      index.tiers.map(t => t.packWidth).sort((a,b) => a-b).join() === '512,960,2048', '试片必须隔离且齐三档');
    console.log('仅离线验证 original_test，禁止进入生产皮肤');
  }
  let total = 0;
  for (const t of index.tiers) {
    const manifest = resolve(path.dirname(file), t.manifest);
    const data = readFileSync(manifest);
    check(hash(data) === t.sha256, '清单 sha256 不匹配 ' + manifest);
    const raw = JSON.parse(data);
    const firstPath = Array.isArray(raw.files) ? raw.files[0]?.path ?? '' : '';
    let m;
    if (Array.isArray(raw.files) && firstPath.startsWith(t.skin + '/' + t.packWidth + '/')) {
      m = inspectDelivery(raw,t,path.dirname(file),resolve);
    } else if (Array.isArray(raw.files)) {
      m = normalizeReleaseManifest(raw,t,path.dirname(manifest),resolve);
    } else if (Array.isArray(raw.clips)) {
      m = inspectDelivery(raw,t,path.dirname(file),resolve);
    } else {
      m = raw;
    }
    check((m.version === 3 || (m.version === 1 && m.baseVersion === 3)) &&
      m.canvas?.width === index.logicalWidth && m.canvas?.height === index.logicalWidth &&
      m.packWidth === t.packWidth && m.files && (!m.skin || m.skin === t.skin), '逻辑画布或档位不匹配');
    if (m.version !== 3) m.version = 3;
    let bytes = 0;
    for (const [rel, meta] of Object.entries(m.files)) {
      const full = resolve(path.dirname(manifest),rel);
      const buf = readFileSync(full);
      check(hash(buf) === meta.sha256 && buf.length === meta.bytes, '摘要或字节数不匹配 ' + rel);
      const size = dimensions(full, buf);
      check(size && size.width === meta.width && size.height === meta.height, '实际尺寸不符 ' + rel);
      if (['rig','clips','gaze'].includes(t.group)) {
        check(size.width === t.packWidth && size.height === t.packWidth && rel.endsWith('.webp'), '混档 ' + rel);
        if (t.group === 'clips') check((size.format === 'VP8X' && (buf[20] & 16)) ||
          (size.format === 'VP8L' && (buf[24] & 16)), '缺 alpha ' + rel);
      }
      bytes += buf.length;
    }
    references(t, m);
    check(bytes === t.bytes, '档位总字节数不匹配');
    total += bytes + data.length;
  }
  check(total <= 150 * MiB && (!input.sample || total <= 25 * MiB), '独立包超预算');
  return index.tiers.length;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const builtin = fileURLToPath(new URL('../public/sprites-hd/variants.v1.json', import.meta.url));
  const file = process.argv.slice(2).find(s => !s.startsWith('--')) ??
    (existsSync(builtin) ? builtin : fileURLToPath(new URL('../../contracts/variants.v1.json', import.meta.url)));
  const count = checkVariants(path.resolve(file));
  console.log(count ? '已验证档位或基包清单 ' + count : '可选档位为空或未交付，继续使用基包');
}
