import { createHash } from 'node:crypto';
import { existsSync, readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  classifyPointerSequence,
  createReceiptRuntime,
  defaultReceiptRuntime,
  executeStageReceiptAction,
  isFullOnlyPose,
  poseOverlayPolicy,
  RECEIPT_CLIP_COOLDOWN_MS,
  RECEIPT_ICON_IDS,
  RECEIPT_IDS,
  RECEIPT_MAP,
  RECEIPTS,
  resetReceiptRuntime,
  resolveConditionalReuseIcon,
  resolveReceipt,
  toReceiptWebIconPath,
  type ReceiptId,
  type ReceiptSkin,
} from './receipts';

const INTERACTION_MAP_URL = new URL(
  '../../../../../docs/art/alpha8-p0-a/mapping/interaction-map.json',
  import.meta.url,
);
const ICONS_JSON_URL = new URL(
  '../../../../../docs/art/alpha8-p0-a/icons.json',
  import.meta.url,
);
const DEFAULT_MANIFEST_URL = new URL(
  '../../../../public/sprites/manifest.json',
  import.meta.url,
);
const RECEIPT_PUBLIC_DIR = new URL('../../../../public/stickers/receipt/', import.meta.url);

interface RawInteractionRow {
  id: ReceiptId;
  title: string;
  trigger: string;
  feedback: string;
  iconId: string | null;
  iconPath: string | null;
  iconReuse: string | null;
  reuseFrom: ReceiptId[];
  default: string[];
  christmas: string[];
  clipCooldownMs: Record<string, number>;
  usage: string;
  fallback: string;
  interrupt: string;
  cooldown: string;
  placement: string;
}

function readWebpSize(buf: Buffer): { width: number; height: number } | null {
  if (buf.length < 30) return null;
  if (buf.toString('ascii', 0, 4) !== 'RIFF' || buf.toString('ascii', 8, 12) !== 'WEBP') {
    return null;
  }
  const chunk = buf.toString('ascii', 12, 16);
  if (chunk === 'VP8X') {
    return {
      width: 1 + (buf[24] | (buf[25] << 8) | (buf[26] << 16)),
      height: 1 + (buf[27] | (buf[28] << 8) | (buf[29] << 16)),
    };
  }
  if (chunk === 'VP8L' && buf[20] === 0x2f) {
    const bits = buf.readUInt32LE(21);
    return {
      width: (bits & 0x3fff) + 1,
      height: ((bits >> 14) & 0x3fff) + 1,
    };
  }
  return null;
}

describe('Alpha8 P0-A 回执映射与纯逻辑（receipts.ts）', () => {
  beforeEach(() => {
    resetReceiptRuntime();
  });

  afterEach(() => {
    resetReceiptRuntime();
    vi.restoreAllMocks();
  });

  it('静态映射表与 docs/art/alpha8-p0-a/mapping/interaction-map.json 逐字段完全一致（零漂移）', () => {
    const rawMap = JSON.parse(readFileSync(INTERACTION_MAP_URL, 'utf8')) as {
      icons: Record<string, { label: string; path: string }>;
      interactions: RawInteractionRow[];
    };

    expect(rawMap.interactions).toHaveLength(12);
    expect(RECEIPTS).toHaveLength(12);
    expect(RECEIPTS.map((r) => r.id)).toEqual(RECEIPT_IDS);

    for (let i = 0; i < rawMap.interactions.length; i++) {
      const jsonRow = rawMap.interactions[i];
      const spec = RECEIPTS[i];
      expect(RECEIPT_MAP[jsonRow.id]).toBe(spec);
      expect(spec.id).toBe(jsonRow.id);
      expect(spec.title).toBe(jsonRow.title);
      expect(spec.trigger).toBe(jsonRow.trigger);
      expect(spec.feedback).toBe(jsonRow.feedback);
      expect(spec.iconId).toBe(jsonRow.iconId);
      expect(spec.sourceIconPath).toBe(jsonRow.iconPath);
      expect(spec.iconPath).toBe(toReceiptWebIconPath(jsonRow.iconPath));
      expect(spec.iconReuse).toBe(jsonRow.iconReuse);
      expect(spec.reuseFrom).toEqual(jsonRow.reuseFrom);
      expect(spec.default).toEqual(jsonRow.default);
      expect(spec.christmas).toEqual(jsonRow.christmas);
      expect(spec.clipCooldownMs).toEqual(jsonRow.clipCooldownMs);
      expect(spec.usage).toBe(jsonRow.usage);
      expect(spec.fallback).toBe(jsonRow.fallback);
      expect(spec.interrupt).toBe(jsonRow.interrupt);
      expect(spec.cooldown).toBe(jsonRow.cooldown);
      expect(spec.placement).toBe(jsonRow.placement);
    }

    // 汇总 clipCooldownMs 覆盖全部 9 条清单片段且数值精确一致
    const expectedCooldowns: Record<string, number> = {};
    for (const row of rawMap.interactions) {
      Object.assign(expectedCooldowns, row.clipCooldownMs);
    }
    expect(RECEIPT_CLIP_COOLDOWN_MS).toEqual(expectedCooldowns);
    expect(RECEIPT_CLIP_COOLDOWN_MS).toEqual({
      pet_react: 20000,
      poke_react: 15000,
      wave_hello: 60000,
      shy_react: 20000,
      yawn_tired: 120000,
      stretch: 60000,
      idle_glance: 90000,
      idle_fidget: 120000,
      focus_write_loop: 0,
    });
  });

  it('五枚落库图标在 web/public/stickers/receipt/ 真实存在，sha256、字节数与 96×96 WebP 头全部匹配 icons.json', () => {
    const iconsManifest = JSON.parse(readFileSync(ICONS_JSON_URL, 'utf8')) as {
      width: number;
      height: number;
      total_bytes: number;
      icons: Array<{ id: string; file: string; bytes: number; sha256: string }>;
    };

    expect(iconsManifest.icons.map((it) => it.id)).toEqual(RECEIPT_ICON_IDS);

    let total = 0;
    for (const item of iconsManifest.icons) {
      const fileUrl = new URL(`${item.id}.webp`, RECEIPT_PUBLIC_DIR);
      expect(existsSync(fileUrl), item.file).toBe(true);
      const buf = readFileSync(fileUrl);
      total += buf.length;
      expect(buf.length, `${item.id} bytes`).toBe(item.bytes);
      const digest = createHash('sha256').update(buf).digest('hex');
      expect(digest, `${item.id} sha256`).toBe(item.sha256);
      expect(readWebpSize(buf), `${item.id} WebP dims`).toEqual({ width: 96, height: 96 });
    }
    expect(total).toBe(iconsManifest.total_bytes);

    // R01–R05 的 iconPath 都能定位到对应公开文件
    for (const id of ['R01', 'R02', 'R03', 'R04', 'R05'] as ReceiptId[]) {
      const p = RECEIPT_MAP[id].iconPath!;
      expect(p).toMatch(/^\/stickers\/receipt\/[a-z]+\.webp$/);
      const basename = p.split('/').pop()!;
      expect(existsSync(new URL(basename, RECEIPT_PUBLIC_DIR)), id).toBe(true);
    }
  });

  it('R01–R12 全表解析与图标约束：R01–R05 有固定图标，R06–R09/R12 永远 null，R10/R11 无条件 null', () => {
    for (const id of RECEIPT_IDS) {
      const def = resolveReceipt(id, { skin: 'default' });
      const xmas = resolveReceipt(id, { skin: 'christmas' });
      expect(def.ok, `${id} default`).toBe(true);
      expect(xmas.ok, `${id} christmas`).toBe(true);
      expect(def.text).toBe(RECEIPT_MAP[id].feedback);
      expect(xmas.text).toBe(RECEIPT_MAP[id].feedback);

      if (['R01', 'R02', 'R03', 'R04', 'R05'].includes(id)) {
        expect(def.iconPath, `${id} default icon`).toBe(RECEIPT_MAP[id].iconPath);
        expect(xmas.iconPath, `${id} christmas icon`).toBe(RECEIPT_MAP[id].iconPath);
      } else {
        expect(def.iconPath, `${id} default no icon`).toBeNull();
        expect(xmas.iconPath, `${id} christmas no icon`).toBeNull();
        expect(def.iconId).toBeNull();
        expect(xmas.iconId).toBeNull();
      }
    }

    // R01–R05 图标文件不可用时回退为 null（调用方只留文字，不占位）
    const noIcon = resolveReceipt('R01', {
      skin: 'default',
      iconAvailable: () => false,
    });
    expect(noIcon.ok).toBe(true);
    expect(noIcon.iconPath).toBeNull();
    expect(noIcon.iconId).toBeNull();
    expect(noIcon.text).toBe('收到轻抚');

    // R10/R11 条件复用图标：未满足条件时永远 null，满足白名单和条件时才返回对应源图标
    expect(resolveConditionalReuseIcon('R10', 'R03', {})).toBeNull();
    expect(resolveConditionalReuseIcon('R10', 'R06', { syncingRealReceipt: true })).toBeNull();
    expect(
      resolveConditionalReuseIcon('R10', 'R03', { syncingRealReceipt: true, largeTextDropIcon: true }),
    ).toBeNull();
    expect(resolveConditionalReuseIcon('R10', 'R03', { syncingRealReceipt: true })).toEqual({
      iconId: 'wave',
      iconPath: '/stickers/receipt/wave.webp',
    });

    expect(resolveConditionalReuseIcon('R11', 'R01', { unlocked: true, refreshAuthorized: true, greetingValid: true })).toBeNull();
    expect(resolveConditionalReuseIcon('R11', 'R03', { unlocked: false, refreshAuthorized: true, greetingValid: true })).toBeNull();
    expect(resolveConditionalReuseIcon('R11', 'R03', { unlocked: true, refreshAuthorized: true, greetingValid: true })).toEqual({
      iconId: 'wave',
      iconPath: '/stickers/receipt/wave.webp',
    });
  });

  it('同装不跨装：圣诞皮肤即便 clipAvailable 对默认片段返回 true，也绝不选默认片段/姿态/表情/午景', () => {
    const clipAvailableSpy = vi.fn((_clipId: string, _skin: ReceiptSkin) => true);

    const r01 = resolveReceipt('R01', { skin: 'christmas', clipAvailable: clipAvailableSpy });
    expect(r01.clip).toBeUndefined();
    expect(r01.expression).toBe('xmas_happy');
    expect(r01.staticOnly).toBe(true);

    const r02 = resolveReceipt('R02', { skin: 'christmas', clipAvailable: clipAvailableSpy });
    expect(r02.clip).toBeUndefined();
    expect(r02.expression).toBe('xmas_annoyed');

    const r03 = resolveReceipt('R03', { skin: 'christmas', clipAvailable: clipAvailableSpy });
    expect(r03.clip).toBeUndefined();
    expect(r03.expression).toBe('xmas_happy');
    expect(r03.pose).toBe('pose-wave');

    const r04 = resolveReceipt('R04', { skin: 'christmas', clipAvailable: clipAvailableSpy });
    expect(r04.clip).toBeUndefined();
    expect(r04.expression).toBe('xmas_blush');
    expect(r04.pose).toBe('pose-shy-clasp');

    const r06 = resolveReceipt('R06', { skin: 'christmas', clipAvailable: clipAvailableSpy });
    expect(r06.clip).toBeUndefined();
    expect(r06.expression).toBe('xmas_eyes_closed');

    const r07 = resolveReceipt('R07', { skin: 'christmas', clipAvailable: clipAvailableSpy });
    expect(r07.clip).toBeUndefined();
    expect(r07.expression).toBe('xmas_normal');
    expect(r07.asset).toBeUndefined();

    const r08 = resolveReceipt('R08', { skin: 'christmas', clipAvailable: clipAvailableSpy });
    expect(r08.clip).toBeUndefined();
    expect(r08.expression).toBe('xmas_normal');
    expect(r08.pose).toBeUndefined();

    const r09 = resolveReceipt('R09', { skin: 'christmas', clipAvailable: clipAvailableSpy });
    expect(r09.clip).toBeUndefined();
    expect(r09.asset).toBe('backgrounds.desk.night');
    expect(RECEIPT_MAP.R09.christmas.some((c) => c.endsWith('.noon'))).toBe(false);

    // 圣诞皮肤全程从未尝试探测任何默认片段
    expect(clipAvailableSpy).not.toHaveBeenCalled();
  });

  it('缺片段与缺表情逐级回退：片段不可用 → 本装静态表情/姿态 → 仅文字（仍 ok:true）', () => {
    // 默认装：有片段 → 选片段
    const fullR03 = resolveReceipt('R03', {
      skin: 'default',
      clipAvailable: () => true,
      expressionAvailable: () => true,
    });
    expect(fullR03.clip).toBe('wave_hello');
    expect(fullR03.expression).toBe('happy');
    expect(fullR03.pose).toBe('pose-wave');
    expect(fullR03.staticOnly).toBe(false);

    // 缺片段 → 落本装姿态 happy/pose-wave
    const noClipR03 = resolveReceipt('R03', {
      skin: 'default',
      clipAvailable: () => false,
      expressionAvailable: (expr) => expr === 'happy/pose-wave',
    });
    expect(noClipR03.ok).toBe(true);
    expect(noClipR03.clip).toBeUndefined();
    expect(noClipR03.expression).toBe('happy');
    expect(noClipR03.pose).toBe('pose-wave');
    expect(noClipR03.staticOnly).toBe(true);
    expect(noClipR03.text).toBe('你好呀');

    // 片段与姿态全缺 → 仅文字，不报错、不借别的手势
    const textOnlyR04 = resolveReceipt('R04', {
      skin: 'default',
      clipAvailable: () => false,
      expressionAvailable: () => false,
    });
    expect(textOnlyR04.ok).toBe(true);
    expect(textOnlyR04.clip).toBeUndefined();
    expect(textOnlyR04.expression).toBeUndefined();
    expect(textOnlyR04.pose).toBeUndefined();
    expect(textOnlyR04.staticOnly).toBe(true);
    expect(textOnlyR04.textOnly).toBe(true);
    expect(textOnlyR04.text).toBe('收到心意');
    expect(textOnlyR04.reason).toBe('fallback-text-only');

    // R01 缺片且缺本装静态 → 只写「收到」
    const textOnlyR01 = resolveReceipt('R01', {
      skin: 'christmas',
      expressionAvailable: () => false,
    });
    expect(textOnlyR01.ok).toBe(true);
    expect(textOnlyR01.text).toBe('收到');
    expect(textOnlyR01.textOnly).toBe(true);

    // R09 无匹配背景 → 显示「场景未变」；R12 无匹配衣装 → 显示「衣装未变」
    expect(resolveReceipt('R09', { skin: 'christmas', assetAvailable: () => false }).text).toBe('场景未变');
    expect(resolveReceipt('R12', { skin: 'christmas', expressionAvailable: () => false }).text).toBe('衣装未变');
  });

  it('reducedMotion / lowPower 走静态优先，speaking / inCall 只给文字回执不切口型', () => {
    const reduced = resolveReceipt('R01', { skin: 'default', reducedMotion: true });
    expect(reduced.ok).toBe(true);
    expect(reduced.staticOnly).toBe(true);
    expect(reduced.textOnly).toBe(false);
    expect(reduced.clip).toBeUndefined();
    expect(reduced.expression).toBe('happy');
    expect(reduced.reason).toBe('reduced-motion');

    const lowPow = resolveReceipt('R04', { skin: 'default', lowPower: true });
    expect(lowPow.staticOnly).toBe(true);
    expect(lowPow.clip).toBeUndefined();
    expect(lowPow.expression).toBe('blush');
    expect(lowPow.pose).toBe('pose-shy-clasp');
    expect(lowPow.reason).toBe('low-power');

    const speaking = resolveReceipt('R03', { skin: 'default', speaking: true });
    expect(speaking.ok).toBe(true);
    expect(speaking.staticOnly).toBe(true);
    expect(speaking.textOnly).toBe(true);
    expect(speaking.clip).toBeUndefined();
    expect(speaking.expression).toBeUndefined();
    expect(speaking.pose).toBeUndefined();
    expect(speaking.text).toBe('你好呀');
    expect(speaking.iconPath).toBe('/stickers/receipt/wave.webp');
    expect(speaking.reason).toBe('speaking');

    const inCall = resolveReceipt('R04', { skin: 'christmas', inCall: true });
    expect(inCall.ok).toBe(true);
    expect(inCall.staticOnly).toBe(true);
    expect(inCall.textOnly).toBe(true);
    expect(inCall.clip).toBeUndefined();
    expect(inCall.expression).toBeUndefined();
    expect(inCall.pose).toBeUndefined();
    expect(inCall.text).toBe('收到心意');
    expect(inCall.iconPath).toBe('/stickers/receipt/heart.webp');
    expect(inCall.reason).toBe('in-call');
  });

  it('坐姿不叠眼口：normal/pose-sit 强制 fullOnly 且 manifest 中仅含 files.full', () => {
    expect(isFullOnlyPose('normal/pose-sit')).toBe(true);
    expect(isFullOnlyPose('pose-sit')).toBe(true);
    expect(isFullOnlyPose('happy/pose-wave')).toBe(false);
    expect(isFullOnlyPose('blush/pose-shy-clasp')).toBe(false);
    expect(isFullOnlyPose(null)).toBe(false);

    expect(poseOverlayPolicy('normal/pose-sit')).toEqual({
      fullOnly: true,
      allowEyesOverlay: false,
      allowMouthOverlay: false,
    });
    expect(poseOverlayPolicy('happy/pose-wave')).toEqual({
      fullOnly: false,
      allowEyesOverlay: false,
      allowMouthOverlay: true,
    });

    // 对照真实 default manifest：normal.poses['pose-sit'].files 仅含 full，绝无 eyesClosed/mouthSmall/mouthOpen
    const defaultManifest = JSON.parse(readFileSync(DEFAULT_MANIFEST_URL, 'utf8')) as {
      expressions: Record<string, { poses?: Record<string, { files?: Record<string, string | null> }> }>;
    };
    const sitFiles = defaultManifest.expressions.normal?.poses?.['pose-sit']?.files ?? {};
    expect(sitFiles.full).toBe('pose-sit-full.webp');
    expect(sitFiles.eyesClosed ?? null).toBeNull();
    expect(sitFiles.mouthSmall ?? null).toBeNull();
    expect(sitFiles.mouthOpen ?? null).toBeNull();

    // R08 默认装解析结果显式标记 fullOnlyPose=true
    const r08Static = resolveReceipt('R08', { skin: 'default', reducedMotion: true });
    expect(r08Static.expression).toBe('normal');
    expect(r08Static.pose).toBe('pose-sit');
    expect(r08Static.fullOnlyPose).toBe(true);
  });

  it('冷却运行时：假钟精确边界、冷却内只留文字不重播、0 冷却同会话不重入、时钟回拨与全局重置', () => {
    let now = 10_000;
    const rt = createReceiptRuntime({ now: () => now });

    // pet_react: 20s 冷却边界
    expect(rt.allowClip('pet_react')).toBe(true);
    rt.markClip('pet_react');
    expect(rt.allowClip('pet_react', now + 19_999)).toBe(false);
    expect(rt.remainingCooldownMs('pet_react', now + 19_999)).toBe(1);
    expect(rt.allowClip('pet_react', now + 20_000)).toBe(true);
    expect(rt.remainingCooldownMs('pet_react', now + 20_000)).toBe(0);

    // wave_hello: 60s 冷却边界；冷却内 resolveReceipt 跳过片段但保留文字与图标
    rt.markClip('wave_hello', now);
    const inCd = resolveReceipt('R03', { skin: 'default', runtime: rt, nowMs: now + 30_000 });
    expect(inCd.ok).toBe(true);
    expect(inCd.clip).toBeUndefined();
    expect(inCd.text).toBe('你好呀');
    expect(inCd.iconPath).toBe('/stickers/receipt/wave.webp');
    expect(inCd.reason).toBe('clip-cooldown');
    expect(rt.allowClip('wave_hello', now + 59_999)).toBe(false);
    expect(rt.allowClip('wave_hello', now + 60_000)).toBe(true);

    // poke_react: 15s；shy_react: 20s；yawn_tired: 120s；stretch: 60s；idle_glance: 90s；idle_fidget: 120s
    for (const [clipId, cd] of Object.entries(RECEIPT_CLIP_COOLDOWN_MS)) {
      if (cd <= 0) continue;
      rt.markClip(clipId, 100_000);
      expect(rt.allowClip(clipId, 100_000 + cd - 1), `${clipId} before end`).toBe(false);
      expect(rt.allowClip(clipId, 100_000 + cd), `${clipId} at end`).toBe(true);
    }

    // 0 冷却（focus_write_loop）：同一会话内绝不重复启动，退出会话或换新会话后允许再次启动
    expect(rt.allowClip('focus_write_loop', 200_000, 'focus-1')).toBe(true);
    rt.markClip('focus_write_loop', 200_000, 'focus-1');
    expect(rt.allowClip('focus_write_loop', 200_000, 'focus-1')).toBe(false);
    expect(rt.allowClip('focus_write_loop', 999_999, 'focus-1')).toBe(false);
    expect(rt.allowClip('focus_write_loop', 200_100, 'focus-2')).toBe(true);
    rt.endClipSession('focus_write_loop');
    expect(rt.allowClip('focus_write_loop', 200_100, 'focus-1')).toBe(true);

    // 默认会话键同样防止 0 冷却重入
    rt.markClip('focus_write_loop', 300_000);
    expect(rt.allowClip('focus_write_loop', 305_000)).toBe(false);
    rt.reset();
    expect(rt.allowClip('focus_write_loop', 305_000)).toBe(true);

    // 时钟回拨自动放行，不死锁
    rt.markClip('pet_react', 500_000);
    expect(rt.allowClip('pet_react', 400_000)).toBe(true);

    // 模块级默认实例支持 resetReceiptRuntime()
    defaultReceiptRuntime.markClip('shy_react', 1_000);
    expect(defaultReceiptRuntime.allowClip('shy_react', 5_000)).toBe(false);
    resetReceiptRuntime();
    expect(defaultReceiptRuntime.allowClip('shy_react', 5_000)).toBe(true);
  });

  it('classifyPointerSequence 全分支覆盖：单一结算、拖动永久取消摸戳、取消不补点、分区判定', () => {
    // 1. 头部有效区轻抚（短点或轻抚 < 600ms，区内松开）→ pet
    expect(
      classifyPointerSequence({
        zone: 'head',
        movedBeyondDrag: false,
        durationMs: 120,
        releasedInZone: true,
        cancelled: false,
      }),
    ).toBe('pet');
    expect(
      classifyPointerSequence({
        zone: 'head',
        movedBeyondDrag: false,
        durationMs: 400,
        releasedInZone: true,
        cancelled: false,
      }),
    ).toBe('pet');

    // 2. 非头部有效区短点（< 250ms）原区松开 → poke；中等时长（>=250ms 且 <600ms）不结算
    expect(
      classifyPointerSequence({
        zone: 'body',
        movedBeyondDrag: false,
        durationMs: 120,
        releasedInZone: true,
        cancelled: false,
      }),
    ).toBe('poke');
    expect(
      classifyPointerSequence({
        zone: 'body',
        movedBeyondDrag: false,
        durationMs: 320,
        releasedInZone: true,
        cancelled: false,
      }),
    ).toBe('none');

    // 3. 越过拖动阈值 → 永久取消摸/戳/长按候选，只结算为 drag
    expect(
      classifyPointerSequence({
        zone: 'head',
        movedBeyondDrag: true,
        durationMs: 80,
        releasedInZone: true,
        cancelled: false,
      }),
    ).toBe('drag');
    expect(
      classifyPointerSequence({
        zone: 'body',
        movedBeyondDrag: true,
        durationMs: 900,
        releasedInZone: true,
        cancelled: false,
      }),
    ).toBe('drag');

    // 4. 取消或失焦 → 绝不补点，返回 none（即使在区内或曾移动）
    expect(
      classifyPointerSequence({
        zone: 'head',
        movedBeyondDrag: false,
        durationMs: 100,
        releasedInZone: true,
        cancelled: true,
      }),
    ).toBe('none');
    expect(
      classifyPointerSequence({
        zone: 'body',
        movedBeyondDrag: true,
        durationMs: 100,
        releasedInZone: true,
        cancelled: true,
      }),
    ).toBe('none');

    // 5. 离区松开或命中 outside → 不摸头也不戳
    expect(
      classifyPointerSequence({
        zone: 'head',
        movedBeyondDrag: false,
        durationMs: 100,
        releasedInZone: false,
        cancelled: false,
      }),
    ).toBe('none');
    expect(
      classifyPointerSequence({
        zone: 'body',
        movedBeyondDrag: false,
        durationMs: 100,
        releasedInZone: false,
        cancelled: false,
      }),
    ).toBe('none');
    expect(
      classifyPointerSequence({
        zone: 'outside',
        movedBeyondDrag: false,
        durationMs: 100,
        releasedInZone: true,
        cancelled: false,
      }),
    ).toBe('none');

    // 6. 长按（>= longPressMs，默认 600ms 或自定义阈值）→ longpress
    expect(
      classifyPointerSequence({
        zone: 'body',
        movedBeyondDrag: false,
        durationMs: 600,
        releasedInZone: true,
        cancelled: false,
      }),
    ).toBe('longpress');
    expect(
      classifyPointerSequence({
        zone: 'head',
        movedBeyondDrag: false,
        durationMs: 450,
        releasedInZone: true,
        cancelled: false,
        longPressMs: 450,
      }),
    ).toBe('longpress');

    // 7. 异常负时长 → none
    expect(
      classifyPointerSequence({
        zone: 'head',
        movedBeyondDrag: false,
        durationMs: -5,
        releasedInZone: true,
        cancelled: false,
      }),
    ).toBe('none');
  });

  it('executeStageReceiptAction（R03 招手 / R04 比心）：去重、冷却不重播、圣诞不跨装、通话发声不抢口型', () => {
    let now = 50_000;
    const rt = createReceiptRuntime({ now: () => now });
    const playClip = vi.fn(async () => true);
    const playMotion = vi.fn(async () => '');
    const setExpression = vi.fn(async () => {});
    const resetIdleTimer = vi.fn();
    const receipts: Array<{ id: ReceiptId; text: string; iconPath: string | null }> = [];
    const engine = { playClip, playMotion, setExpression, hasClip: () => true, resetIdleTimer };

    // 1. 默认装 R03 招手：播 wave_hello，回执「你好呀」+ wave.webp
    const r1 = executeStageReceiptAction('R03', {
      skin: 'default',
      engine,
      runtime: rt,
      nowMs: now,
      onReceipt: (r) => receipts.push({ id: r.id, text: r.text, iconPath: r.iconPath }),
    });
    expect(r1.executed).toBe(true);
    expect(r1.deduped).toBe(false);
    expect(playClip).toHaveBeenCalledWith('wave_hello', { interruptOnSpeech: true });
    expect(receipts[0]).toEqual({ id: 'R03', text: '你好呀', iconPath: '/stickers/receipt/wave.webp' });

    // 2. 两入口同一事件去重（350ms 窗内重复到达）→ 拦截，不多出一条
    const dup = executeStageReceiptAction('R03', {
      skin: 'default',
      engine,
      runtime: rt,
      nowMs: now + 100,
      onReceipt: (r) => receipts.push({ id: r.id, text: r.text, iconPath: r.iconPath }),
    });
    expect(dup.deduped).toBe(true);
    expect(receipts).toHaveLength(1);

    // 3. 60s 冷却内再次点击 R03 → 仍更新文字/图标回执，绝不重播 wave_hello
    playClip.mockClear();
    playMotion.mockClear();
    const cdClick = executeStageReceiptAction('R03', {
      skin: 'default',
      engine,
      runtime: rt,
      nowMs: now + 5_000,
      onReceipt: (r) => receipts.push({ id: r.id, text: r.text, iconPath: r.iconPath }),
    });
    expect(cdClick.executed).toBe(true);
    expect(playClip).not.toHaveBeenCalled();
    expect(playMotion).not.toHaveBeenCalled();
    expect(receipts).toHaveLength(2);
    expect(receipts[1].text).toBe('你好呀');

    // 4. 圣诞装 R04 比心：绝不播 shy_react，只走本装静态 xmas_blush/pose-shy-clasp，回执「收到心意」
    playClip.mockClear();
    playMotion.mockClear();
    const xmasHeart = executeStageReceiptAction('R04', {
      skin: 'christmas',
      engine,
      runtime: rt,
      nowMs: now + 6_000,
      onReceipt: (r) => receipts.push({ id: r.id, text: r.text, iconPath: r.iconPath }),
    });
    expect(xmasHeart.resolved?.clip).toBeUndefined();
    expect(xmasHeart.resolved?.expression).toBe('xmas_blush');
    expect(xmasHeart.resolved?.pose).toBe('pose-shy-clasp');
    expect(playClip).not.toHaveBeenCalled();
    expect(playMotion).toHaveBeenCalledWith('shy');
    expect(receipts.at(-1)).toEqual({
      id: 'R04',
      text: '收到心意',
      iconPath: '/stickers/receipt/heart.webp',
    });

    // 5. 通话或发声中点击 R04 → 只给回执，绝不调 playClip/playMotion/setExpression
    playClip.mockClear();
    playMotion.mockClear();
    setExpression.mockClear();
    const speakingHeart = executeStageReceiptAction('R04', {
      skin: 'default',
      speaking: true,
      engine,
      runtime: rt,
      nowMs: now + 30_000,
      onReceipt: (r) => receipts.push({ id: r.id, text: r.text, iconPath: r.iconPath }),
    });
    expect(speakingHeart.resolved?.textOnly).toBe(true);
    expect(playClip).not.toHaveBeenCalled();
    expect(playMotion).not.toHaveBeenCalled();
    expect(setExpression).not.toHaveBeenCalled();
    expect(receipts.at(-1)?.text).toBe('收到心意');
  });

  it('StageView / StageSettingsView / useStageEngine 接入核对：单槽回执、R03/R04 入口、圣诞无午景、不借默认转场', () => {
    const stageSfc = readFileSync(new URL('./StageView.vue', import.meta.url), 'utf8');
    const badgeSfc = readFileSync(new URL('../../components/stage/StageReceiptBadge.vue', import.meta.url), 'utf8');
    const settingsSfc = readFileSync(new URL('../tools/StageSettingsView.vue', import.meta.url), 'utf8');
    const useEngineSrc = readFileSync(new URL('../../composables/useStageEngine.ts', import.meta.url), 'utf8');

    // 单槽回执徽章：不拦截点击、24px 图标、无图标不占位
    expect(badgeSfc).toContain('pointer-events: none');
    expect(badgeSfc).toContain('width="24"');
    expect(badgeSfc).toContain('height="24"');
    expect(badgeSfc).toContain('data-testid="stage-receipt-badge"');

    // StageView：接入单槽徽章、R03 招招手 / R04 比个心右键菜单、R08 专注结束、R12 衣装未变
    expect(stageSfc).toContain('<StageReceiptBadge :receipt="stageReceipt" />');
    expect(stageSfc).toContain('data-testid="stage-menu-wave"');
    expect(stageSfc).toContain('招招手');
    expect(stageSfc).toContain('data-testid="stage-menu-heart"');
    expect(stageSfc).toContain('比个心');
    expect(stageSfc).toContain("textOverride: '专注结束'");
    expect(stageSfc).toContain("textOverride: '衣装未变'");

    // R09：圣诞装不给午景入口
    expect(settingsSfc).toContain("skin.effectiveSkin !== 'christmas' || t !== 'noon'");

    // R08/R09/R12：useStageEngine 圣诞装不借用 defaultManifest.windowTransitions
    expect(useEngineSrc).toContain("activeSkin === 'christmas'");
  });
});

it('注入时钟同时约束执行入口，冷却与失效异步回调均不切换姿态', async () => {
  let now = 0;
  let current = true;
  const engine = {
    playClip: vi.fn(async () => false),
    showStaticFrame: vi.fn(),
    playMotion: vi.fn(),
    hasClip: () => true,
  };
  const deps = { skin: 'default' as const, engine, runtime: createReceiptRuntime({ now: () => now }),
    isCurrent: () => current, onReceipt: vi.fn() };
  executeStageReceiptAction('R03', deps);
  current = false;
  await Promise.resolve();
  expect(engine.showStaticFrame).not.toHaveBeenCalled();
  now = 59999;
  current = true;
  expect(executeStageReceiptAction('R03', deps).resolved?.textOnly).toBe(true);
  expect(engine.playClip).toHaveBeenCalledTimes(1);
  now = 60000;
  executeStageReceiptAction('R03', { ...deps, eventKey: 'new-wave' });
  await Promise.resolve();
  expect(engine.playClip).toHaveBeenCalledTimes(2);
  expect(engine.showStaticFrame).toHaveBeenCalledWith('happy', 'pose-wave');
  expect(engine.playMotion).not.toHaveBeenCalled();
});

it('R01–R04 低电不走可能启动片段的 motionMap，旧装引擎和缺图只保留文字', () => {
  for (const id of ['R01', 'R02', 'R03', 'R04'] as const) {
    const engine = { isLowPower: true, currentSkin: 'default', playClip: vi.fn(),
      playMotion: vi.fn(), showStaticFrame: vi.fn(), hasStaticFrame: () => true };
    const deps = { engine, onReceipt: vi.fn(), runtime: createReceiptRuntime() };
    executeStageReceiptAction(id, { ...deps, skin: 'default' });
    expect(engine.showStaticFrame).toHaveBeenCalledOnce();
    expect(engine.playMotion).not.toHaveBeenCalled();
    deps.runtime.reset();
    const stale = executeStageReceiptAction(id, { ...deps, skin: 'christmas' });
    expect(stale.resolved).toMatchObject({ textOnly: true, iconPath: null });
    expect(engine.showStaticFrame).toHaveBeenCalledOnce();
    expect(engine.playClip).not.toHaveBeenCalled();
  }
});
