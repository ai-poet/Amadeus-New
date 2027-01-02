#!/usr/bin/env node
/**
 * Alpha8 A–J 美术交付校验，含 public/dist、回执图标和 R01–R12 交接映射。
 *
 * 用法：
 *   node web/scripts/check-alpha8-art.mjs --check
 *   (或在 web/ 目录下) node scripts/check-alpha8-art.mjs --check
 */

import { createHash } from 'node:crypto';
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { readWebpDimensions } from './build-sprites.mjs';

const EXPECTED_ICON_IDS = ['pet', 'tap', 'wave', 'heart', 'move'];
// 固定 alpha8-meiju-p0 交付清单。摘要锁定已解码核对过的图像，防止同时改图和 public/dist 清单绕过校验。
const MEIJU_DELIVERY = {
  'listen-music': { bytes: 6470, bbox: [2, 6, 94, 88], sha256: '25754605c84f21df4bacd47231dbb1ca4c23aef333c9594cd063b6cc694a3186' },
  'heart-bond': { bytes: 5114, bbox: [2, 6, 94, 88], sha256: 'be67a4c7edeb6f1674efc0c9a3155772a2a7b02ad171076ef046d06b5a734d4b' },
  'diary': { bytes: 5458, bbox: [8, 3, 88, 93], sha256: '1465df6b9991d76fb54aa982b49e23ea9bff0e2a5edc75709a181bfae92452cd' },
  'board-game': { bytes: 3852, bbox: [3, 2, 93, 89], sha256: 'b4e19e92d243031cb1b64b40ae1506aabdaa8aa7785dbc265a6d3d99a6e0f676' },
  'story-book': { bytes: 4140, bbox: [3, 3, 93, 91], sha256: '3f8c947dbcd44c3435a03e92c68909d85e6e859546e30eb07a4b71c2b4062b08' },
  'window-idle': { bytes: 4592, bbox: [3, 7, 93, 88], sha256: 'ad96154e1d667a53836952c45729889a96d983d3d0d5c8b0f55ae8f4a5bf3667' },
  'trust-shield': { bytes: 5676, bbox: [6, 3, 90, 92], sha256: 'c88c299df5553b574a0f09d545d7a3d2ec80efd5bc0b2b64b2bf6625bca858c3' },
  'memory-map': { bytes: 5352, bbox: [3, 2, 93, 93], sha256: '8cdb0542124e68e30634e690031a10df844385a54fbe77af7102b1371d999afd' },
};
const EXPECTED_MEIJU_ICON_IDS = Object.keys(MEIJU_DELIVERY);
const EXPECTED_INTERACTION_IDS = [
  'R01', 'R02', 'R03', 'R04', 'R05', 'R06',
  'R07', 'R08', 'R09', 'R10', 'R11', 'R12',
];
const EXPECTED_WIDTH = 96;
const EXPECTED_HEIGHT = 96;

function sha256Hex(buf) {
  return createHash('sha256').update(buf).digest('hex');
}

function mapPackageIconPathToReceiptFile(relPath, receiptDir) {
  if (typeof relPath !== 'string') return null;
  const match = /^icons\/([a-z0-9_-]+\.webp)$/.exec(relPath.trim());
  if (!match) return null;
  return path.join(receiptDir, match[1]);
}

const packages = {
  A: ['icons', EXPECTED_ICON_IDS],
  B: ['widgets', ['frame-tall']],
  C: ['widgets', ['widget-small', 'widget-medium']],
  D: ['states', ['d-locked', 'd-scanning', 'd-confirmed', 'd-retry']],
  E: ['states', ['e-sharing', 'e-stopped', 'e-restricted']],
  F: ['quiz', ['start', 'pause', 'resume', 'retry', 'score', 'result']],
  G: ['cards', ['card-normal', 'card-locked', 'card-commemorative']],
  H: ['states', ['h-pending', 'h-received']],
  I: ['desk', ['book', 'cup', 'lamp', 'keyboard']],
  J: ['festival', ['corner', 'stamp']],
};

function files(root, prefix = '') {
  return readdirSync(path.join(root, prefix), { withFileTypes: true }).flatMap(entry => {
    const name = prefix + entry.name;
    if (entry.isDirectory()) return files(root, name + '/');
    if (!entry.isFile()) throw Error('不是普通文件 ' + name);
    return [name];
  });
}

export function checkAlpha8Bundle(webDir) {
  const src = path.join(webDir, 'public', 'alpha8');
  const dist = path.join(webDir, 'dist', 'alpha8');
  const manifest = JSON.parse(readFileSync(path.join(src, 'manifest.json'), 'utf8'));
  const expected = new Set(['manifest.json']);
  if (manifest.schemaVersion !== 1 || manifest.release !== 'alpha8' || manifest.project !== 'Amadeus' ||
      Object.keys(manifest.groups).sort().join('') !== 'ABCDEFGHIJ') throw Error('alpha8 清单标头或分组不完整');
  let bytes = 0;
  for (const [group, [folder, ids]] of Object.entries(packages)) {
    let groupBytes = 0;
    for (const id of ids) {
      const asset = manifest.assets.find(a => a.id === id);
      const file = folder + '/' + id + '.webp';
      if (!asset || asset.group !== group || asset.relativePath !== file || asset.path !== '/alpha8/' + file ||
          ![asset.sourcePackage, asset.stateName, asset.phrase, asset.fallbackText].every(v => typeof v === 'string' && v.trim())) {
        throw Error('alpha8 条目或映射缺失 ' + file);
      }
      expected.add(file);
      const buf = readFileSync(path.join(src, file));
      const dims = readWebpDimensions(buf);
      if (!dims || dims.width !== asset.width || dims.height !== asset.height || asset.bytes !== buf.length ||
          !Number.isInteger(asset.maxBytes) || buf.length > Math.min(102400, asset.maxBytes) ||
          sha256Hex(buf) !== asset.sha256) throw Error('alpha8 尺寸、预算或摘要错误 ' + file);
      if (group === 'A' && !buf.equals(readFileSync(path.join(webDir, 'public/stickers/receipt', id + '.webp')))) {
        throw Error('回执图标与 A 组不一致 ' + id);
      }
      groupBytes += buf.length;
    }
    const info = manifest.groups[group];
    if (info.count !== ids.length || info.bytes !== groupBytes || !Number.isInteger(info.maxBytes) ||
        groupBytes > info.maxBytes) throw Error('alpha8 分组预算或数量错误 ' + group);
    bytes += groupBytes;
  }
  const ajCount = expected.size - 1;
  if (manifest.assets.length !== ajCount || manifest.totalAssets !== ajCount ||
      manifest.totalBytes !== bytes) throw Error('alpha8 资产重复或总数、字节不符');

  // 校验独立 meiju 分组（8 枚 96x96 透明 WebP），不改变现有 A–J 32 枚统计口径
  const meiju = manifest.meiju;
  if (!meiju || typeof meiju !== 'object' || meiju.package !== 'alpha8-meiju-p0' ||
      meiju.count !== EXPECTED_MEIJU_ICON_IDS.length || meiju.width !== EXPECTED_WIDTH ||
      meiju.height !== EXPECTED_HEIGHT || meiju.maxBytesPerIcon !== 16384 || meiju.maxTotalBytes !== 131072 ||
      meiju.bboxDefinition !== 'Decoded alpha > 0, top-left origin, [left, top, right, bottom] in px, right and bottom exclusive.' ||
      !Array.isArray(meiju.icons)) {
    throw Error('alpha8 meiju 清单标头或图标列表缺失');
  }
  const meijuActualIds = meiju.icons.map((it) => it?.id);
  if (
    meijuActualIds.length !== EXPECTED_MEIJU_ICON_IDS.length ||
    EXPECTED_MEIJU_ICON_IDS.some((id, idx) => meijuActualIds[idx] !== id)
  ) {
    throw Error(`alpha8 meiju 图标清单不匹配: 期望 [${EXPECTED_MEIJU_ICON_IDS.join(', ')}]`);
  }
  let meijuBytes = 0;
  for (const id of EXPECTED_MEIJU_ICON_IDS) {
    const item = meiju.icons.find((it) => it.id === id);
    const file = 'meiju/' + id + '.webp';
    const original = MEIJU_DELIVERY[id];
    const bbox = item?.bbox;
    const validBbox =
      Array.isArray(bbox) &&
      bbox.length === 4 &&
      bbox.every((n) => Number.isInteger(n) && n >= 0 && n <= EXPECTED_WIDTH) &&
      bbox[0] < bbox[2] &&
      bbox[1] < bbox[3];
    if (
      !item ||
      item.relativePath !== file ||
      item.path !== '/alpha8/' + file ||
      !validBbox || !original.bbox.every((n, i) => n === bbox[i]) ||
      ![item.label, item.fallbackText].every((v) => typeof v === 'string' && v.trim())
    ) {
      throw Error('alpha8 meiju 条目或映射缺失 ' + file);
    }
    expected.add(file);
    const buf = readFileSync(path.join(src, file));
    const dims = readWebpDimensions(buf);
    if (
      !dims ||
      dims.width !== EXPECTED_WIDTH ||
      dims.height !== EXPECTED_HEIGHT ||
      item.width !== EXPECTED_WIDTH ||
      item.height !== EXPECTED_HEIGHT ||
      item.bytes !== buf.length || item.bytes !== original.bytes || item.sha256 !== original.sha256 ||
      item.maxBytes !== meiju.maxBytesPerIcon || buf.length > item.maxBytes ||
      sha256Hex(buf) !== item.sha256
    ) {
      throw Error('alpha8 meiju 尺寸、预算或摘要错误 ' + file);
    }
    meijuBytes += buf.length;
  }
  if (
    meijuBytes !== meiju.totalBytes ||
    !Number.isInteger(meiju.maxTotalBytes) ||
    meijuBytes > meiju.maxTotalBytes
  ) {
    throw Error('alpha8 meiju 总字节数或预算不符');
  }

  for (const base of [src, dist]) {
    const actual = files(base);
    if (actual.length !== expected.size || actual.some(f => !expected.has(f))) throw Error('文件清单不一致 ' + base);
  }
  for (const file of expected) {
    if (!readFileSync(path.join(src, file)).equals(readFileSync(path.join(dist, file)))) {
      throw Error('public/dist 内容不一致 ' + file);
    }
  }
  return { count: manifest.totalAssets, bytes, meijuCount: EXPECTED_MEIJU_ICON_IDS.length, meijuBytes };
}

export function checkAlpha8Art(repoRoot) {
  const errors = [];
  let bundle;
  try { bundle = checkAlpha8Bundle(path.join(repoRoot, 'web')); }
  catch (err) { errors.push(err.message); }
  const artDocsDir = path.join(repoRoot, 'docs', 'art', 'alpha8-p0-a');
  const mappingDir = path.join(artDocsDir, 'mapping');
  const receiptDir = path.join(repoRoot, 'web', 'public', 'stickers', 'receipt');
  const iconsJsonPath = path.join(artDocsDir, 'icons.json');
  const mapJsonPath = path.join(mappingDir, 'interaction-map.json');

  // 1) 核对交接文档齐备
  for (const rel of [
    'icons.json',
    'icon-qa.json',
    path.join('mapping', 'HANDOFF.md'),
    path.join('mapping', 'interaction-map.json'),
    path.join('mapping', 'interaction-map.csv'),
    path.join('mapping', 'VALIDATION.md'),
  ]) {
    const p = path.join(artDocsDir, rel);
    if (!existsSync(p)) {
      errors.push(`缺少交接文件: docs/art/alpha8-p0-a/${rel}`);
    } else {
      const st = statSync(p);
      if (!st.isFile() || st.size === 0) {
        errors.push(`交接文件为空或不是普通文件: docs/art/alpha8-p0-a/${rel}`);
      }
    }
  }

  // 2) 解析 icons.json 并校验五枚图标字节数、sha256 与 96x96 WebP 头
  let iconsManifest = null;
  if (existsSync(iconsJsonPath)) {
    try {
      iconsManifest = JSON.parse(readFileSync(iconsJsonPath, 'utf8'));
    } catch (err) {
      errors.push(`icons.json 解析失败: ${err instanceof Error ? err.message : String(err)}`);
    }
  }

  const verifiedIcons = new Map();
  let totalBytes = 0;

  if (!iconsManifest) errors.push('icons.json 缺少有效清单');
  if (iconsManifest) {
    const qa = JSON.parse(readFileSync(path.join(artDocsDir, 'icon-qa.json'), 'utf8'));
    if (qa?.result !== 'pass' || qa.manifest?.sha256 !== sha256Hex(readFileSync(iconsJsonPath))) {
      errors.push('icons.json 与 icon-qa.json 的验收摘要不一致');
    }
    if (iconsManifest.width !== EXPECTED_WIDTH || iconsManifest.height !== EXPECTED_HEIGHT) {
      errors.push(
        `icons.json 声明尺寸应为 ${EXPECTED_WIDTH}x${EXPECTED_HEIGHT}，实际 ${String(iconsManifest.width)}x${String(iconsManifest.height)}`,
      );
    }
    const list = Array.isArray(iconsManifest.icons) ? iconsManifest.icons : [];
    const ids = list.map((it) => it?.id);
    if (
      ids.length !== EXPECTED_ICON_IDS.length ||
      EXPECTED_ICON_IDS.some((id, idx) => ids[idx] !== id)
    ) {
      errors.push(`icons.json 图标列表异常: 期望 [${EXPECTED_ICON_IDS.join(', ')}]，实际 [${ids.join(', ')}]`);
    }

    for (const item of list) {
      const id = String(item?.id ?? '');
      const rel = String(item?.file ?? '');
      const destPath = mapPackageIconPathToReceiptFile(rel, receiptDir);
      if (!destPath || rel !== `icons/${id}.webp`) {
        errors.push(`icons.json 条目 ${id} 路径非法: ${rel}`);
        continue;
      }
      if (!existsSync(destPath)) {
        errors.push(`缺少落库图标: ${path.relative(repoRoot, destPath)}`);
        continue;
      }
      const buf = readFileSync(destPath);
      totalBytes += buf.length;
      if (buf.length !== item.bytes) {
        errors.push(
          `图标字节数不一致 (${id}): 期望 ${String(item.bytes)} B，实际 ${buf.length} B`,
        );
      }
      const actualSha = sha256Hex(buf);
      if (actualSha !== item.sha256) {
        errors.push(
          `图标 sha256 不一致 (${id}): 期望 ${String(item.sha256)}，实际 ${actualSha}`,
        );
      }
      const dims = readWebpDimensions(buf);
      if (!dims) {
        errors.push(`图标不是合法 WebP (${id}): ${path.relative(repoRoot, destPath)}`);
      } else if (dims.width !== EXPECTED_WIDTH || dims.height !== EXPECTED_HEIGHT) {
        errors.push(
          `图标 WebP 尺寸错误 (${id}): 期望 ${EXPECTED_WIDTH}x${EXPECTED_HEIGHT}，实际 ${dims.width}x${dims.height}`,
        );
      }
      verifiedIcons.set(id, {
        id,
        file: rel,
        destPath,
        bytes: buf.length,
        sha256: actualSha,
        dims,
      });
    }

    if (totalBytes !== iconsManifest.total_bytes) {
      errors.push(
        `图标总字节数不一致: 期望 ${iconsManifest.total_bytes} B，实际 ${totalBytes} B`,
      );
    }

    // 同步核对 Go 内嵌的 move 图标副本（若存在）
    const goMoveAsset = path.join(repoRoot, 'cmd', 'amadeus-nsgo', 'assets', 'receipt_move.webp');
    const moveInfo = verifiedIcons.get('move');
    if (moveInfo && existsSync(goMoveAsset)) {
      const goBuf = readFileSync(goMoveAsset);
      const goSha = sha256Hex(goBuf);
      if (goSha !== moveInfo.sha256 || goBuf.length !== moveInfo.bytes) {
        errors.push(
          `cmd/amadeus-nsgo/assets/receipt_move.webp 与 icons/move.webp 不一致 (sha256=${goSha})`,
        );
      }
    }
  }

  // 3) 解析 interaction-map.json 并校验 icons 与 R01–R12 映射
  let interactionMap = null;
  if (existsSync(mapJsonPath)) {
    try {
      interactionMap = JSON.parse(readFileSync(mapJsonPath, 'utf8'));
    } catch (err) {
      errors.push(`interaction-map.json 解析失败: ${err instanceof Error ? err.message : String(err)}`);
    }
  }

  let interactionCount = 0;
  let iconBoundCount = 0;

  if (!interactionMap) errors.push('interaction-map.json 缺少有效映射');
  if (interactionMap) {
    const mapIcons = interactionMap.icons && typeof interactionMap.icons === 'object'
      ? interactionMap.icons
      : null;
    if (!mapIcons) {
      errors.push('interaction-map.json 缺少 icons 对象');
    } else {
      for (const [id, entry] of Object.entries(mapIcons)) {
        const rel = entry?.path;
        const destPath = mapPackageIconPathToReceiptFile(rel, receiptDir);
        if (!destPath) {
          errors.push(`interaction-map.json icons.${id}.path 非法: ${String(rel)}`);
          continue;
        }
        if (!existsSync(destPath)) {
          errors.push(`interaction-map.json icons.${id} 对应文件未落库: ${path.relative(repoRoot, destPath)}`);
        }
        if (verifiedIcons.get(id)?.file !== rel) {
          errors.push(`interaction-map.json icons.${id} 未在 icons.json 中登记`);
        }
      }
      for (const id of EXPECTED_ICON_IDS) {
        if (!Object.prototype.hasOwnProperty.call(mapIcons, id)) {
          errors.push(`interaction-map.json icons 缺少 ${id}`);
        }
      }
    }

    const interactions = Array.isArray(interactionMap.interactions)
      ? interactionMap.interactions
      : null;
    if (!interactions) {
      errors.push('interaction-map.json 缺少 interactions 数组');
    } else {
      interactionCount = interactions.length;
      const actualIds = interactions.map((it) => it?.id);
      if (
        actualIds.length !== EXPECTED_INTERACTION_IDS.length ||
        EXPECTED_INTERACTION_IDS.some((id, idx) => actualIds[idx] !== id)
      ) {
        errors.push(
          `interaction-map.json 条目编号异常: 期望 [${EXPECTED_INTERACTION_IDS.join(', ')}]，实际 [${actualIds.join(', ')}]`,
        );
      }

      for (const [index, row] of interactions.entries()) {
        const expected = EXPECTED_ICON_IDS[index] ?? null;
        if (row?.iconId !== expected || row?.iconPath !== (expected ? `icons/${expected}.webp` : null)) {
          errors.push(`${row?.id}: 固定图标应为 ${expected ?? '无'}`);
        }
        const id = String(row?.id ?? '');
        const hasIconPath = row?.iconPath !== null && row?.iconPath !== undefined && row?.iconPath !== '';
        const hasIconId = row?.iconId !== null && row?.iconId !== undefined && row?.iconId !== '';
        if (hasIconPath !== hasIconId) {
          errors.push(`${id}: iconId (${String(row?.iconId)}) 与 iconPath (${String(row?.iconPath)}) 不一致`);
        }
        if (hasIconPath) {
          iconBoundCount += 1;
          const destPath = mapPackageIconPathToReceiptFile(row.iconPath, receiptDir);
          if (!destPath || !existsSync(destPath)) {
            errors.push(`${id}: iconPath 指向的文件不存在 (${String(row.iconPath)})`);
          }
          const expectedRel = `icons/${String(row.iconId)}.webp`;
          if (row.iconPath !== expectedRel) {
            errors.push(`${id}: iconPath 应为 ${expectedRel}，实际 ${String(row.iconPath)}`);
          }
        }
        if (!Array.isArray(row?.default) || !Array.isArray(row?.christmas)) {
          errors.push(`${id}: default / christmas 候选必须是数组`);
        }
        if (!row?.feedback || typeof row.feedback !== 'string') {
          errors.push(`${id}: 缺少有效 feedback 短句`);
        }
      }
    }
  }

  return {
    ok: errors.length === 0,
    errors,
    summary: {
      bundle,
      iconCount: verifiedIcons.size,
      totalBytes,
      interactionCount,
      iconBoundCount,
      icons: [...verifiedIcons.values()],
    },
  };
}

function main() {
  const args = process.argv.slice(2);
  if (args.length === 0 || (args.length === 1 && args[0] === '--check')) {
    const scriptDir = path.dirname(fileURLToPath(import.meta.url));
    const repoRoot = path.resolve(scriptDir, '..', '..');
    const result = checkAlpha8Art(repoRoot);
    if (!result.ok) {
      console.error('[check-alpha8-art] FAILED:');
      for (const err of result.errors) {
        console.error(`  - ${err}`);
      }
      process.exit(1);
    }
    const { bundle } = result.summary;
    console.log('[check-alpha8-art] A-J public/dist OK', bundle.count, 'WebP,', bundle.bytes, 'bytes + manifest');
    console.log(
      `[check-alpha8-art] meiju public/dist OK ${bundle.meijuCount}/8 WebP (96x96, ${bundle.meijuBytes} bytes, sha256 match)`,
    );
    const { iconCount, totalBytes, interactionCount, iconBoundCount } = result.summary;
    console.log(
      `[check-alpha8-art] OK: ${iconCount}/5 icons verified (96x96 WebP, ${totalBytes} B, sha256 match); ` +
        `${interactionCount}/12 interactions (R01-R12), ${iconBoundCount} icon-bound slots verified.`,
    );
    process.exit(0);
  }
  console.error('Usage: node web/scripts/check-alpha8-art.mjs --check');
  process.exit(1);
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main();
}
