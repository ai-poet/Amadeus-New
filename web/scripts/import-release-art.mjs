#!/usr/bin/env node
/**
 * Import the artist's alpha6 static release delivery into the embedded packs.
 *
 * Input is the external delivery release root (dual-entry variants.v1.json).
 * Output:
 *   web/public/sprites/            default + christmas 960 restored base pack
 *   web/public/sprites-hd/         built-in desktop HD pack (512 / 2048 tiers)
 *
 * The source delivery is read-only. This script only copies verified bytes and
 * rewrites manifests into the repository's v3 group format so Web and Go share
 * one parser. Run it from the repository root or via `node web/scripts/import-release-art.mjs`.
 */
import { createHash } from 'node:crypto';
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const scriptDir = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(scriptDir, '..', '..');
const publicSprites = path.join(repoRoot, 'web', 'public', 'sprites');
const publicHD = path.join(repoRoot, 'web', 'public', 'sprites-hd');
const inputRoot = process.argv[2] || process.env.AMADEUS_ART_RELEASE || '';
if (!inputRoot) {
  throw new Error('用法: node web/scripts/import-release-art.mjs <alpha6-delivery/release 目录>（或设置 AMADEUS_ART_RELEASE）');
}
const releaseRoot = path.resolve(inputRoot);
const LOGICAL_WIDTH = 1024;
const BASE_WIDTH = 960;
const HD_WIDTHS = [512, 2048];

const sha256 = (data) => createHash('sha256').update(data).digest('hex');
const readJson = (file) => JSON.parse(readFileSync(file, 'utf8'));
const writeJson = (file, value) => writeFileSync(file, JSON.stringify(value, null, 2) + '\n');
const fail = (message) => {
  throw new Error(message);
};
function safeJoin(root, rel) {
  if (typeof rel !== 'string' || !rel || path.isAbsolute(rel)) fail('非法相对路径 ' + rel);
  const full = path.resolve(root, rel);
  const relative = path.relative(root, full);
  if (relative.startsWith('..') || path.isAbsolute(relative)) fail('越界路径 ' + rel);
  return full;
}
function verifyFile(full, meta, label) {
  if (!existsSync(full)) fail('缺少文件 ' + label);
  const data = readFileSync(full);
  if (data.length !== meta.bytes) fail('字节数不匹配 ' + label);
  if (sha256(data) !== meta.sha256) fail('摘要不匹配 ' + label);
  return data;
}
function normalizeKey(raw, tier, f) {
  let key = f.path;
  if ((raw.version === 1 || raw.baseVersion === 3 || raw.pathsRelativeTo?.includes('variants.v1.json')) &&
      key.startsWith(`${tier.packWidth}/`)) {
    key = key.slice(String(tier.packWidth).length + 1);
  }
  if (!key || key.startsWith('/') || key.split('/').includes('..')) fail('异常资源路径 ' + f.path);
  return key;
}

if (!existsSync(releaseRoot)) fail('release 目录不存在: ' + releaseRoot);
const rootIndexPath = path.join(releaseRoot, 'variants.v1.json');
const rootIndex = readJson(rootIndexPath);
if (rootIndex.kind !== 'independent-skin-indexes' || rootIndex.version !== 1 ||
    rootIndex.logicalWidth !== LOGICAL_WIDTH || rootIndex.source !== 'restored') {
  fail('release 根索引不符合双入口契约');
}
const skins = {};
for (const entry of rootIndex.entries ?? []) {
  const file = safeJoin(releaseRoot, entry.path);
  const data = verifyFile(file, entry, entry.path);
  const idx = JSON.parse(data.toString('utf8'));
  if (idx.version !== 1 || idx.logicalWidth !== LOGICAL_WIDTH || !Array.isArray(idx.tiers)) {
    fail('子索引无效 ' + entry.path);
  }
  skins[entry.skin] = { dir: path.dirname(file), index: idx, file, entry };
}
for (const skin of ['default', 'christmas']) {
  if (!skins[skin]) fail('缺少皮肤索引 ' + skin);
}
function findTier(skin, packWidth, group) {
  const tier = skins[skin].index.tiers.find((t) => t.packWidth === packWidth && t.group === group);
  if (!tier) fail(`缺少档位 ${skin}/${group}/${packWidth}`);
  if (tier.skin !== skin || tier.source !== 'restored') fail('档位来源或皮肤异常 ' + tier.manifest);
  return tier;
}
function loadTier(skin, packWidth, group) {
  const tier = findTier(skin, packWidth, group);
  const manifestPath = safeJoin(skins[skin].dir, tier.manifest);
  const manifestBytes = readFileSync(manifestPath);
  if (tier.sha256 && sha256(manifestBytes) !== tier.sha256) fail('组清单摘要不匹配 ' + tier.manifest);
  if (tier.manifestBytes !== undefined && manifestBytes.length !== tier.manifestBytes) {
    fail('组清单字节数不匹配 ' + tier.manifest);
  }
  const raw = JSON.parse(manifestBytes.toString('utf8'));
  if (!Array.isArray(raw.files)) fail('交付组清单不是 files 数组: ' + tier.manifest);
  const manifestDir = path.dirname(manifestPath);
  const files = new Map();
  for (const f of raw.files) {
    const key = normalizeKey(raw, tier, f);
    const source = path.join(manifestDir, key);
    verifyFile(source, f, `${skin}/${group}/${packWidth}/${key}`);
    files.set(key, { f, source });
  }
  return { tier, raw, files, manifestDir };
}

// 1) Replace the built-in 960 base static pack with the delivered 960 restored files.
for (const skin of ['default', 'christmas']) {
  const rig = loadTier(skin, BASE_WIDTH, 'rig');
  const skinRoot = skin === 'default' ? publicSprites : path.join(publicSprites, 'christmas');
  rmSync(path.join(skinRoot, 'sprites'), { recursive: true, force: true });
  for (const [key, { source }] of rig.files) {
    if (!key.startsWith('sprites/')) fail('基础 rig 资源路径异常 ' + key);
    const dest = safeJoin(skinRoot, key);
    mkdirSync(path.dirname(dest), { recursive: true });
    copyFileSync(source, dest);
  }

  let gaze = null;
  if (skin === 'default') {
    gaze = loadTier(skin, BASE_WIDTH, 'gaze');
    rmSync(path.join(skinRoot, 'gaze'), { recursive: true, force: true });
    for (const [key, { source }] of gaze.files) {
      if (!key.startsWith('gaze/')) fail('gaze 资源路径异常 ' + key);
      const dest = safeJoin(skinRoot, key);
      mkdirSync(path.dirname(dest), { recursive: true });
      copyFileSync(source, dest);
    }
  }

  const manifestPath = path.join(skinRoot, 'manifest.json');
  const manifest = readJson(manifestPath);
  manifest.version = 3;
  manifest.packWidth = BASE_WIDTH;
  manifest.logicalWidth = LOGICAL_WIDTH;
  manifest.source = 'restored';
  manifest.assetRevision = rig.tier.assetRevision;
  manifest.expressions = rig.raw.expressions;
  manifest.content = rig.raw.content;
  manifest.emotionMap = rig.raw.emotionMap;
  manifest.fallback = rig.raw.fallback;
  manifest.layerOrder = rig.raw.layerOrder;
  if (gaze) {
    manifest.gaze = {
      left: 'gaze/left.webp',
      center: 'gaze/center.webp',
      right: 'gaze/right.webp',
      up: 'gaze/up.webp',
      down: 'gaze/down.webp',
      packWidth: BASE_WIDTH,
    };
  }
  writeJson(manifestPath, manifest);
  console.log(`[base] ${skin}: ${rig.files.size} rig files${gaze ? ` + ${gaze.files.size} gaze` : ''} -> packWidth ${BASE_WIDTH} (${rig.tier.assetRevision})`);
}

// 2) Build the built-in desktop HD pack (512 + 2048) as normalized v3 groups.
rmSync(publicHD, { recursive: true, force: true });
mkdirSync(publicHD, { recursive: true });
const tiers = [];
for (const skin of ['default', 'christmas']) {
  const groups = skin === 'default' ? ['rig', 'gaze'] : ['rig'];
  for (const group of groups) {
    for (const width of HD_WIDTHS) {
      const loaded = loadTier(skin, width, group);
      const { tier, raw, files } = loaded;
      const destDir = path.join(publicHD, skin, group, String(width), tier.assetRevision);
      mkdirSync(destDir, { recursive: true });
      const manifestFiles = {};
      let total = 0;
      for (const [key, { f, source }] of files) {
        const dest = safeJoin(destDir, key);
        mkdirSync(path.dirname(dest), { recursive: true });
        copyFileSync(source, dest);
        manifestFiles[key] = {
          width: f.width,
          height: f.height,
          bytes: f.bytes,
          sha256: f.sha256,
        };
        total += f.bytes;
      }
      if (total !== tier.bytes) fail('档位字节数不匹配 ' + tier.manifest);
      const manifest = {
        version: 3,
        skin,
        group,
        source: tier.source,
        assetRevision: tier.assetRevision,
        logicalWidth: LOGICAL_WIDTH,
        packWidth: width,
        bytes: total,
        fileCount: files.size,
        canvas: raw.canvas,
        files: manifestFiles,
      };
      for (const key of ['layerOrder', 'content', 'fallback', 'emotionMap', 'motionMap', 'expressions', 'gaze']) {
        if (raw[key] !== undefined) manifest[key] = raw[key];
      }
      if (group === 'gaze') {
        manifest.gaze = { ...raw.gaze, packWidth: width };
      }
      const manifestName = `${group}.json`;
      const manifestPath = path.join(destDir, manifestName);
      writeJson(manifestPath, manifest);
      const manifestBytes = readFileSync(manifestPath);
      tiers.push({
        skin,
        group,
        packWidth: width,
        bytes: total,
        fileCount: files.size,
        manifest: `${skin}/${group}/${width}/${tier.assetRevision}/${manifestName}`,
        manifestBytes: manifestBytes.length,
        sha256: sha256(manifestBytes),
        assetRevision: tier.assetRevision,
        source: tier.source,
      });
      console.log(`[hd] ${skin}/${group}/${width}: ${files.size} files, ${(total / 1048576).toFixed(2)} MiB`);
    }
  }
}
tiers.sort((a, b) =>
  a.skin.localeCompare(b.skin) || a.group.localeCompare(b.group) || a.packWidth - b.packWidth);
const hdIndex = {
  version: 1,
  logicalWidth: LOGICAL_WIDTH,
  source: 'restored',
  builtin: true,
  tiers,
};
writeJson(path.join(publicHD, 'variants.v1.json'), hdIndex);
const totalBytes = tiers.reduce((n, t) => n + t.bytes, 0);
console.log(`[done] ${tiers.length} HD tiers, ${(totalBytes / 1048576).toFixed(2)} MiB -> ${path.relative(repoRoot, publicHD)}`);
