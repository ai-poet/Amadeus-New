import { createHash } from 'node:crypto';
import { cpSync, existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';
import { checkAlpha8Bundle } from '../../../../scripts/check-alpha8-art.mjs';
import {
  ALPHA8_CARD_ASSETS,
  ALPHA8_CARD_SAFE_ZONES,
  ALPHA8_DESK_PROPS,
  ALPHA8_FESTIVAL_DECOR,
  ALPHA8_FRAME_TALL,
  ALPHA8_GAME_CONTROLS,
  ALPHA8_MEIJU_ICONS,
  ALPHA8_RECEIPT_ICONS,
  ALPHA8_WIDGET_BACKDROPS,
  GAME_SCORE_SAFE_ZONE,
  MEIJU_ICON_IDS,
  resolveAlpha8Card,
  resolveAlpha8ReceiptSlot,
  resolveDeskProps,
  resolveFestivalDecor,
  resolveGameControlAsset,
  resolveGestureStateAsset,
  resolveMeijuIcon,
  resolvePhoneFrameVariant,
  resolveScreenShareAsset,
  mobileProjectionBadge,
  resolveTransferStateAsset,
  resolveWidgetBackdrop,
} from './assetMap';

interface ManifestAsset {
  id: string;
  group: string;
  sourcePackage: string;
  path: string;
  relativePath: string;
  width: number;
  height: number;
  bytes: number;
  maxBytes: number;
  sha256: string;
  stateName: string;
  phrase: string;
  fallbackText: string;
}

interface Alpha8MeijuManifestIcon {
  id: string;
  label: string;
  path: string;
  relativePath: string;
  width: number;
  height: number;
  bytes: number;
  maxBytes: number;
  sha256: string;
  bbox: [number, number, number, number];
  fallbackText: string;
}

interface Alpha8Manifest {
  schemaVersion: number;
  totalAssets: number;
  totalBytes: number;
  groups: Record<string, { count: number; bytes: number; maxBytes: number }>;
  assets: ManifestAsset[];
  meiju?: {
    package: string;
    count: number;
    width: number;
    height: number;
    totalBytes: number;
    maxBytesPerIcon: number;
    maxTotalBytes: number;
    icons: Alpha8MeijuManifestIcon[];
  };
}

function readWebpDimensions(buf: Buffer): { width: number; height: number } | null {
  if (
    buf.length < 30 ||
    buf.toString('ascii', 0, 4) !== 'RIFF' ||
    buf.toString('ascii', 8, 12) !== 'WEBP'
  ) {
    return null;
  }
  const chunk = buf.toString('ascii', 12, 16);
  if (chunk === 'VP8X' && buf.length >= 30) {
    return {
      width: 1 + buf.readUIntLE(24, 3),
      height: 1 + buf.readUIntLE(27, 3),
    };
  }
  if (chunk === 'VP8L' && buf.length >= 25) {
    const bits = buf.readUInt32LE(21);
    return {
      width: (bits & 0x3fff) + 1,
      height: ((bits >> 14) & 0x3fff) + 1,
    };
  }
  if (chunk === 'VP8 ' && buf.length >= 30) {
    return {
      width: buf.readUInt16LE(26) & 0x3fff,
      height: buf.readUInt16LE(28) & 0x3fff,
    };
  }
  return null;
}

const ALPHA8_PUBLIC_ROOT = resolve(__dirname, '../../../../public/alpha8');

describe('Alpha8 A–J 素材落库校验（manifest / 文件存在 / 尺寸 / 字节预算 / SHA-256）', () => {
  it('web/public/alpha8/manifest.json 与全部 32 枚 WebP 文件、尺寸、字节限额和校验和一致', () => {
    const manifestPath = resolve(ALPHA8_PUBLIC_ROOT, 'manifest.json');
    expect(existsSync(manifestPath)).toBe(true);
    const manifest = JSON.parse(readFileSync(manifestPath, 'utf8')) as Alpha8Manifest;

    expect(manifest.totalAssets).toBe(32);
    expect(manifest.assets).toHaveLength(32);

    const expectedDimsByGroup: Record<string, [number, number][]> = {
      A: [[96, 96]],
      B: [[1080, 2340]],
      C: [
        [512, 512],
        [1024, 512],
      ],
      D: [[128, 128]],
      E: [[128, 128]],
      F: [[192, 192]],
      G: [[720, 960]],
      H: [[128, 128]],
      I: [[384, 384]],
      J: [[256, 256]],
    };

    let sumBytes = 0;
    const seenGroups = new Map<string, number>();

    for (const item of manifest.assets) {
      const fullPath = resolve(ALPHA8_PUBLIC_ROOT, item.relativePath);
      expect(existsSync(fullPath), `缺少文件 ${item.relativePath}`).toBe(true);

      const buf = readFileSync(fullPath);
      expect(buf.length).toBe(item.bytes);
      expect(buf.length).toBeGreaterThan(0);
      expect(buf.length).toBeLessThanOrEqual(item.maxBytes);

      const sha = createHash('sha256').update(buf).digest('hex');
      expect(sha).toBe(item.sha256);

      const dims = readWebpDimensions(buf);
      expect(dims).not.toBeNull();
      expect(dims!.width).toBe(item.width);
      expect(dims!.height).toBe(item.height);

      const allowed = expectedDimsByGroup[item.group];
      expect(allowed.some(([w, h]) => w === dims!.width && h === dims!.height)).toBe(true);
      expect(item.path).toBe(`/alpha8/${item.relativePath}`);
      expect(item.stateName.trim().length).toBeGreaterThan(0);
      expect(item.phrase.trim().length).toBeGreaterThan(0);

      sumBytes += buf.length;
      seenGroups.set(item.group, (seenGroups.get(item.group) ?? 0) + buf.length);
    }

    expect(sumBytes).toBe(manifest.totalBytes);
    for (const [group, info] of Object.entries(manifest.groups)) {
      expect(seenGroups.get(group)).toBe(info.bytes);
      expect(info.bytes).toBeLessThanOrEqual(info.maxBytes);
    }

    // 确认代码映射表引用的每条静态路径全部落库存在
    const mappedPaths = [
      ...Object.values(ALPHA8_RECEIPT_ICONS),
      ...Object.values(ALPHA8_GAME_CONTROLS).map((v) => v.path),
      ...Object.values(ALPHA8_CARD_ASSETS),
      ALPHA8_WIDGET_BACKDROPS.small.path,
      ALPHA8_WIDGET_BACKDROPS.medium.path,
      ALPHA8_FRAME_TALL.path,
      ...Object.values(ALPHA8_DESK_PROPS).map((v) => v.path),
      ALPHA8_FESTIVAL_DECOR.corner.path,
      ALPHA8_FESTIVAL_DECOR.stamp.path,
    ];
    const statePaths = [
      ...(['locked', 'scanning', 'confirmed', 'retry'] as const).map(state =>
        resolveGestureStateAsset({ state, permissionGranted: state !== 'locked', sessionActive: true }).assetPath),
      ...(['sharing', 'restricted', 'stopped'] as const).map(state =>
        resolveScreenShareAsset({ state, streamActive: state !== 'stopped', stopConfirmed: state === 'stopped' }).assetPath),
      ...(['pending', 'received'] as const).map(state =>
        resolveTransferStateAsset({ state, paired: true, connected: true, consentValid: true, targetAckMatched: true }).assetPath),
    ];
    expect([...mappedPaths, ...statePaths].sort()).toEqual(manifest.assets.map(a => a.path).sort());
    for (const webPath of mappedPaths) {
      const rel = webPath.replace(/^\/alpha8\//, '');
      expect(existsSync(resolve(ALPHA8_PUBLIC_ROOT, rel)), `映射路径未落库 ${webPath}`).toBe(true);
    }
  });
});

describe('A 组：R01–R12 五图标回执槽位与安全规则', () => {
  it('R01–R05 精确对应五枚图标与短句，冲突可换边，缺图回退纯文字', () => {
    const pairs: Array<['R01' | 'R02' | 'R03' | 'R04' | 'R05', string, string]> = [
      ['R01', 'pet', '收到轻抚'],
      ['R02', 'tap', '轻一点'],
      ['R03', 'wave', '你好呀'],
      ['R04', 'heart', '收到心意'],
      ['R05', 'move', '移动中'],
    ];
    for (const [id, iconId, phrase] of pairs) {
      const slot = resolveAlpha8ReceiptSlot({ id, skin: 'default', hasValidEvent: true });
      expect(slot.visible).toBe(true);
      expect(slot.iconId).toBe(iconId);
      expect(slot.iconPath).toBe(`/alpha8/icons/${iconId}.webp`);
      expect(slot.text).toBe(phrase);
      expect(slot.placement).toBe('bottom-right');
      expect(slot.pointerEvents).toBe('none');
    }

    // 冲突换边 + 缺图回退只留文字
    const swapped = resolveAlpha8ReceiptSlot({
      id: 'R01',
      skin: 'christmas',
      hasValidEvent: true,
      conflictRightBottom: true,
      iconAvailable: () => false,
    });
    expect(swapped.placement).toBe('bottom-left');
    expect(swapped.iconPath).toBeNull();
    expect(swapped.textOnly).toBe(true);
    expect(swapped.text).toBe('收到轻抚');
    expect(swapped.allowDefaultSkinFallback).toBe(false);
  });

  it('无有效事件不开入口，拖动取消摸/戳候选，坐姿禁叠眼口', () => {
    expect(resolveAlpha8ReceiptSlot({ id: 'R01', skin: 'default', hasValidEvent: false }).visible).toBe(false);
    expect(
      resolveAlpha8ReceiptSlot({ id: 'R01', skin: 'default', hasValidEvent: true, dragClaimed: true }).visible,
    ).toBe(false);
    expect(
      resolveAlpha8ReceiptSlot({ id: 'R02', skin: 'default', hasValidEvent: true, dragClaimed: true }).visible,
    ).toBe(false);
    const sit = resolveAlpha8ReceiptSlot({
      id: 'R08',
      skin: 'default',
      hasValidEvent: true,
      isSittingPose: true,
    });
    expect(sit.visible).toBe(true);
    expect(sit.iconPath).toBeNull();
    expect(sit.allowEyeMouthOverlay).toBe(false);
  });
});

describe('D / E / H 组状态映射与防伪造边界', () => {
  it('D 组：未授权用 d-locked，撤权立即清图停采集，异常不用重试图冒充识别中', () => {
    const locked = resolveGestureStateAsset({ state: 'locked', permissionGranted: false, sessionActive: false });
    expect(locked.assetId).toBe('d-locked');
    expect(locked.text).toBe('相机未授权');

    const revoked = resolveGestureStateAsset({ state: 'revoked', permissionGranted: false, sessionActive: false });
    expect(revoked.assetPath).toBeNull();
    expect(revoked.text).toContain('权限已撤销');

    const failed = resolveGestureStateAsset({ state: 'failed', permissionGranted: true, sessionActive: false });
    expect(failed.assetPath).toBeNull();
    expect(failed.text).toBe('识别中断，请手动操作');

    const confirmed = resolveGestureStateAsset({
      state: 'confirmed',
      scene: 'R14',
      permissionGranted: true,
      sessionActive: true,
    });
    expect(confirmed.assetId).toBe('d-confirmed');
    expect(confirmed.text).toBe('收到心意');

    const fallback = resolveGestureStateAsset({
      state: 'scanning',
      permissionGranted: true,
      sessionActive: true,
      iconAvailable: () => false,
    });
    expect(fallback.assetPath).toBeNull();
    expect(fallback.textOnly).toBe(true);
    expect(fallback.text).toBe('手势识别中');
  });

  it('E 组：停止未确认不显示已停止，受限且仍在传输必须明示仍在分享', () => {
    const stopping = resolveScreenShareAsset({ state: 'stopping', streamActive: true, stopConfirmed: false });
    expect(stopping.assetPath).toBeNull();
    expect(stopping.text).toBe('正在停止分享');
    expect(stopping.mustOfferStop).toBe(true);

    const stopped = resolveScreenShareAsset({ state: 'stopped', streamActive: false, stopConfirmed: true });
    expect(stopped.assetId).toBe('e-stopped');
    expect(stopped.text).toBe('分享已停止');

    const restrictedLive = resolveScreenShareAsset({ state: 'restricted', streamActive: true });
    expect(restrictedLive.assetId).toBe('e-restricted');
    expect(restrictedLive.text).toBe('分享中，内容受限');
    expect(restrictedLive.mustOfferStop).toBe(true);

    const restrictedEnded = resolveScreenShareAsset({ state: 'restricted', streamActive: false });
    expect(restrictedEnded.text).toBe('屏幕内容受限');
    expect(restrictedEnded.mustOfferStop).toBe(false);
  });

  it('系统页只对明确释放的投屏显示已停止，取消、超时和旧会话不作凭据', () => {
    const st = { supported: true, enabled: true, busy: false, sessionActive: false, keepSession: false,
      sessionTtlSec: 180, hasPendingFrame: false, lastResult: { status: 'cancelled' as const } };
    expect(mobileProjectionBadge(st, true)).toBeNull();
    expect(mobileProjectionBadge({ ...st, released: true }, true)?.assetId).toBe('e-stopped');
    expect(mobileProjectionBadge({ ...st, released: true, sessionActive: true }, true)?.assetId).toBe('e-sharing');
    for (const state of [{ stopping: true }, { releaseUnconfirmed: true }]) {
      const result = mobileProjectionBadge({ ...st, ...state }, true);
      expect(result?.mustOfferStop).toBe(true);
      expect(result?.assetId).toBeNull();
      expect(result?.text).not.toContain('已停止');
    }
  });

  it('H 组：仅目标端匹配回执才显示已接收，断连/冲突/失败立即撤图改文字', () => {
    const pending = resolveTransferStateAsset({
      state: 'pending',
      paired: true,
      consentValid: true,
      connected: true,
    });
    expect(pending.assetId).toBe('h-pending');
    expect(pending.text).toBe('等待对方接收');

    const noAck = resolveTransferStateAsset({
      state: 'received',
      paired: true,
      consentValid: true,
      connected: true,
      targetAckMatched: false,
    });
    expect(noAck.assetPath).toBeNull();
    expect(noAck.text).toContain('未确认接收');

    const received = resolveTransferStateAsset({
      state: 'received',
      paired: true,
      consentValid: true,
      connected: true,
      targetAckMatched: true,
    });
    expect(received.assetId).toBe('h-received');
    expect(received.text).toBe('对方已接收');

    const conflict = resolveTransferStateAsset({
      state: 'received',
      paired: true,
      consentValid: true,
      connected: true,
      targetAckMatched: true,
      hasConflict: true,
    });
    expect(conflict.assetPath).toBeNull();
    expect(conflict.text).toBe('版本冲突，未接续');

    const disconnected = resolveTransferStateAsset({
      state: 'pending',
      paired: true,
      consentValid: true,
      connected: false,
    });
    expect(disconnected.assetPath).toBeNull();
    expect(disconnected.text).toBe('连接中断，未确认接收');
  });
});

describe('F / G / B / C / I / J 组边界规则', () => {
  it('F 组：暂停与继续互斥，计分底安全区严格为 (36,82,120,44)，结算章中性，缺图回退纯文字', () => {
    expect(GAME_SCORE_SAFE_ZONE.x).toBe(36);
    expect(GAME_SCORE_SAFE_ZONE.y).toBe(82);
    expect(GAME_SCORE_SAFE_ZONE.width).toBe(120);
    expect(GAME_SCORE_SAFE_ZONE.height).toBe(44);

    expect(resolveGameControlAsset('pause', 'playing').visible).toBe(true);
    expect(resolveGameControlAsset('resume', 'playing').visible).toBe(false);
    expect(resolveGameControlAsset('pause', 'paused').visible).toBe(false);
    expect(resolveGameControlAsset('resume', 'paused').visible).toBe(true);

    const scoreMissing = resolveGameControlAsset('score', 'playing', {
      scoreValid: true,
      iconAvailable: () => false,
    });
    expect(scoreMissing.visible).toBe(true);
    expect(scoreMissing.assetPath).toBeNull();
    expect(scoreMissing.textOnly).toBe(true);

    const result = resolveGameControlAsset('result', 'settled');
    expect(result.visible).toBe(true);
    expect(result.neutralDecoration).toBe(true);
  });

  it('G 组：锁定或未知状态严禁输出任何私人标题、摘要、正文或缩略图', () => {
    expect(ALPHA8_CARD_SAFE_ZONES.canvasPx).toEqual([720, 960]);
    const locked = resolveAlpha8Card({
      scene: 'memory',
      status: 'locked',
      publicUnlockCondition: '完成一次专注即可解锁',
      title: '私人秘密标题',
      summary: '不能泄露的私人摘要',
      body: '不能泄露的聊天正文',
      thumbnail: 'data:image/png;base64,secret',
      privacyTag: '私密',
    });
    expect(locked.effectiveStatus).toBe('locked');
    expect(locked.title).toBe('完成一次专注即可解锁');
    expect(locked.summary).toBe('');
    expect(locked.body).toBe('');
    expect(locked.thumbnail).toBeNull();
    expect(locked.privacyTag).toBe('');

    expect(resolveAlpha8Card({ scene: 'memory', status: 'normal', title: '隐私' }).effectiveStatus).toBe('locked');

    // 记忆场景默认收起私人摘要
    const memoryCollapsed = resolveAlpha8Card({
      scene: 'memory',
      status: 'normal',
      authorized: true,
      title: '今日记忆',
      summary: '私人摘要文本',
      summaryExpanded: false,
    });
    expect(memoryCollapsed.summary).toBe('');
    expect(memoryCollapsed.hasCollapsedSummary).toBe(true);
  });

  it('B/C 组：默认保留普通红框，长屏框按需启用，小组件锁屏隐藏私人信息与进度', () => {
    expect(resolvePhoneFrameVariant({ viewportWidth: 390, viewportHeight: 844 }).variant).toBe('legacy-standard');
    expect(
      resolvePhoneFrameVariant({ viewportWidth: 390, viewportHeight: 844, wideChatLayout: true }).variant,
    ).toBe('legacy-chat');
    expect(
      resolvePhoneFrameVariant({
        viewportWidth: 1080,
        viewportHeight: 2340,
        preferTallEdgeToEdge: true,
      }).variant,
    ).toBe('frame-tall');
    expect(
      resolvePhoneFrameVariant({
        viewportWidth: 1080,
        viewportHeight: 2340,
        preferTallEdgeToEdge: true,
        safeAreaConflict: true,
      }).variant,
    ).toBe('plain-border');

    const lockWidget = resolveWidgetBackdrop({
      size: 'small',
      phrase: '私人日记原话',
      lockScreen: true,
      progressRatio: 0.6,
    });
    expect(lockWidget.phrase).toBe('打开应用');
    expect(lockWidget.showProgress).toBe(false);
  });

  it('I/J 组：非书桌/切景/冲突立即撤道具；节日装饰关闭或过期立即撤饰', () => {
    expect(resolveDeskProps({ place: 'lounge', time: 'night', focusActive: true })).toEqual([]);
    expect(resolveDeskProps({ place: 'desk', time: 'night', focusActive: true, transitioning: true })).toEqual([]);
    expect(resolveDeskProps({ place: 'desk', time: 'night', focusActive: true, hasConflict: true })).toEqual([]);

    const deskFocus = resolveDeskProps({ place: 'desk', time: 'night', focusActive: true });
    expect(deskFocus.map((p) => p.id)).toEqual(['book', 'cup', 'lamp']);
    expect(deskFocus.every((p) => p.pointerEvents === 'none' && !p.changeSkin && !p.characterAnimation)).toBe(true);

    expect(resolveFestivalDecor({ eventActive: false, enabled: true, greetingCardOpen: true }).visible).toBe(false);
    expect(resolveFestivalDecor({ eventActive: true, enabled: false, greetingCardOpen: true }).visible).toBe(false);
    expect(resolveFestivalDecor({ eventActive: true, enabled: true, greetingCardOpen: false }).visible).toBe(false);
    const activeDecor = resolveFestivalDecor({ eventActive: true, enabled: true, greetingCardOpen: true });
    expect(activeDecor.visible).toBe(true);
    expect(activeDecor.cornerPath).toBe('/alpha8/festival/corner.webp');
    expect(activeDecor.stampPath).toBe('/alpha8/festival/stamp.webp');
    expect(activeDecor.pointerEvents).toBe('none');
    expect(activeDecor.changeSkin).toBe(false);
  });
});

describe('Meiju P0 扩展图标（8 枚 96x96 WebP 落库、映射与缺图文字回退）', () => {
  it('校验器拒绝两端同时写错的 bbox、摘要以及单独损坏的构建产物', () => {
    const dir = mkdtempSync(resolve(tmpdir(), 'alpha8-bundle-'));
    try {
      const roots = ['public', 'dist'].map(name => resolve(dir, name, 'alpha8'));
      for (const root of roots) cpSync(ALPHA8_PUBLIC_ROOT, root, { recursive: true });
      cpSync(resolve(ALPHA8_PUBLIC_ROOT, '../stickers/receipt'), resolve(dir, 'public/stickers/receipt'), { recursive: true });
      expect(checkAlpha8Bundle(dir)).toEqual({ count: 32, bytes: 689448, meijuCount: 8, meijuBytes: 40654 });
      const manifest = JSON.parse(readFileSync(resolve(roots[0], 'manifest.json'), 'utf8')) as Alpha8Manifest;
      const icon = manifest.meiju!.icons[0];
      const writeBoth = () => {
        for (const root of roots) writeFileSync(resolve(root, 'manifest.json'), JSON.stringify(manifest));
      };
      icon.bbox[0]++;
      writeBoth();
      expect(() => checkAlpha8Bundle(dir)).toThrow(/meiju.*映射/);
      icon.bbox[0]--;
      const original = readFileSync(resolve(roots[0], icon.relativePath));
      const changed = Buffer.from(original);
      changed[changed.length - 1] ^= 1;
      writeBoth();
      writeFileSync(resolve(roots[1], icon.relativePath), changed);
      expect(() => checkAlpha8Bundle(dir)).toThrow(/public\/dist/);
      writeFileSync(resolve(roots[0], icon.relativePath), changed);
      icon.sha256 = createHash('sha256').update(changed).digest('hex');
      writeBoth();
      expect(() => checkAlpha8Bundle(dir)).toThrow(/meiju.*摘要/);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  it('manifest.meiju 与 8 枚 WebP 文件、尺寸、bbox、字节数和 SHA-256 完全一致', () => {
    const manifestPath = resolve(ALPHA8_PUBLIC_ROOT, 'manifest.json');
    const manifest = JSON.parse(readFileSync(manifestPath, 'utf8')) as Alpha8Manifest;
    expect(manifest.meiju).toBeDefined();
    const meiju = manifest.meiju!;

    expect(meiju.package).toBe('alpha8-meiju-p0');
    expect(meiju.count).toBe(8);
    expect(meiju.width).toBe(96);
    expect(meiju.height).toBe(96);
    expect(meiju.icons).toHaveLength(8);
    expect(meiju.icons.map((i) => i.id)).toEqual([...MEIJU_ICON_IDS]);

    let sumBytes = 0;
    for (const item of meiju.icons) {
      const fullPath = resolve(ALPHA8_PUBLIC_ROOT, item.relativePath);
      expect(existsSync(fullPath), `缺少 meiju 图标 ${item.relativePath}`).toBe(true);
      const buf = readFileSync(fullPath);
      expect(buf.length).toBe(item.bytes);
      expect(buf.length).toBeLessThanOrEqual(item.maxBytes);
      expect(createHash('sha256').update(buf).digest('hex')).toBe(item.sha256);

      const dims = readWebpDimensions(buf);
      expect(dims).toEqual({ width: 96, height: 96 });
      expect(item.path).toBe(`/alpha8/meiju/${item.id}.webp`);
      expect(resolveMeijuIcon(item.id as typeof MEIJU_ICON_IDS[number])).toMatchObject({
        path: item.path, label: item.label, fallbackText: item.fallbackText,
        width: item.width, height: item.height,
      });
      expect(item.bbox).toHaveLength(4);
      expect(item.bbox[0]).toBeGreaterThanOrEqual(0);
      expect(item.bbox[1]).toBeGreaterThanOrEqual(0);
      expect(item.bbox[2]).toBeLessThanOrEqual(96);
      expect(item.bbox[3]).toBeLessThanOrEqual(96);
      expect(item.bbox[0]).toBeLessThan(item.bbox[2]);
      expect(item.bbox[1]).toBeLessThan(item.bbox[3]);
      sumBytes += buf.length;
    }
    expect(sumBytes).toBe(meiju.totalBytes);
    expect(sumBytes).toBeLessThanOrEqual(meiju.maxTotalBytes);
  });

  it('ALPHA8_MEIJU_ICONS 与 resolveMeijuIcon 覆盖全部 8 枚图标并支持缺图回退纯文字', () => {
    expect(Object.keys(ALPHA8_MEIJU_ICONS)).toEqual([...MEIJU_ICON_IDS]);
    for (const id of MEIJU_ICON_IDS) {
      const resolved = resolveMeijuIcon(id);
      expect(resolved.id).toBe(id);
      expect(resolved.path).toBe(`/alpha8/meiju/${id}.webp`);
      expect(resolved.textOnly).toBe(false);
      expect(resolved.fallbackText.length).toBeGreaterThan(0);

      const missing = resolveMeijuIcon(id, { iconAvailable: () => false });
      expect(missing.path).toBeNull();
      expect(missing.textOnly).toBe(true);
      expect(missing.fallbackText).toBe(ALPHA8_MEIJU_ICONS[id].fallbackText);
    }

    const customLabel = resolveMeijuIcon('heart-bond', { labelOverride: '亲密好感' });
    expect(customLabel.label).toBe('亲密好感');
  });
});
