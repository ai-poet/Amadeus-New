import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Assets } from 'pixi8';
import { createPinia, setActivePinia } from 'pinia';
import { syncStageState } from '@/app/platform/nsgo';
import { createStageSyncBridge } from '@/app/platform/nsgoDesktopBridge';
import { stageBus } from './bus';
import { useAmChatStore } from '@/app/stores/chat';
import { classifyGaze, classifyGazeX, createGazeController } from './gaze';
import { normalizeSpriteManifest, verifiedGroups } from './manifest';
import {
  EMOTION_CLIP_MIN_INTERVAL_MS,
  resetEntryMemory,
  StageEngine,
} from './StageEngine';
import type { ClipEntry, SpriteManifest } from './types';
import {
  checkManifestFile,
  MAX_CLIP_BYTES,
  MAX_WINDOW_TRANSITION_BYTES,
  MIN_CLIP_FRAMES,
  readWebpDimensions,
} from '../../../scripts/build-sprites.mjs';

interface MockTexture {
  path?: string;
  empty?: boolean;
}

const pixiMock = vi.hoisted(() => {
  const EMPTY: MockTexture = { empty: true };
  const textureCache = new Map<string, MockTexture>();
  const deferredLoads = new Map<string, { gate: Promise<void>; markRequested: () => void }>();
  const failPaths = new Set<string>();

  function texFor(p: string): MockTexture {
    let tex = textureCache.get(p);
    if (!tex) {
      tex = { path: p };
      textureCache.set(p, tex);
    }
    return tex;
  }

  function deferLoad(p: string) {
    let markRequested!: () => void;
    const requested = new Promise<void>((r) => {
      markRequested = r;
    });
    let release!: () => void;
    const gate = new Promise<void>((r) => {
      release = r;
    });
    deferredLoads.set(p, { gate, markRequested });
    return {
      requested,
      resolve: () => {
        deferredLoads.delete(p);
        release();
      },
    };
  }

  return { EMPTY, textureCache, deferredLoads, failPaths, texFor, deferLoad };
});

vi.mock('pixi8', () => ({
  Application: class {
    stage = { addChild: vi.fn() };
    ticker = { add: vi.fn() };
    renderer = { screen: { width: 390, height: 844 }, width: 390, height: 844, resize: vi.fn() };
    canvas = { parentElement: null };
    init = vi.fn(async () => {});
    destroy = vi.fn();
  },
  Container: class {
    position = { set: vi.fn() };
    pivot = { set: vi.fn() };
    scale = { set: vi.fn() };
    rotation = 0;
    visible = true;
    x = 0;
    y = 0;
    addChild() {}
  },
  Sprite: class {
    position = { set: vi.fn() };
    visible = true;
    alpha = 1;
    texture: MockTexture = pixiMock.EMPTY;
  },
  Texture: { EMPTY: pixiMock.EMPTY },
  Assets: {
    load: vi.fn(async (p: string) => {
      if (pixiMock.failPaths.has(p)) {
        throw new Error(`404 Not Found: ${p}`);
      }
      const pending = pixiMock.deferredLoads.get(p);
      if (pending) {
        pending.markRequested();
        await pending.gate;
      }
      return pixiMock.texFor(p);
    }),
    unload: vi.fn(async () => {}),
  },
}));

const baseManifest: SpriteManifest = JSON.parse(
  readFileSync(new URL('../../../public/sprites/manifest.json', import.meta.url), 'utf8'),
);
const christmasManifest: SpriteManifest = JSON.parse(
  readFileSync(new URL('../../../public/sprites/christmas/manifest.json', import.meta.url), 'utf8'),
);

/**
 * 构造一份最小合法 VP8X WebP 二进制缓冲（含指定宽/高与可选填充字节），
 * 供临时测试夹具验证 build-sprites.mjs --check 的真实磁盘文件检查。
 */
function makeFakeWebp(width: number, height: number, extraBytes = 0): Buffer {
  const payloadSize = Math.max(0, extraBytes);
  const riffSize = 4 + (8 + 10) + (payloadSize > 0 ? 8 + payloadSize + (payloadSize % 2) : 0);
  const buf = Buffer.alloc(8 + riffSize, 0);
  buf.write('RIFF', 0, 'ascii');
  buf.writeUInt32LE(riffSize, 4);
  buf.write('WEBP', 8, 'ascii');
  buf.write('VP8X', 12, 'ascii');
  buf.writeUInt32LE(10, 16);
  // flags: alpha bit (0x10)
  buf[20] = 0x10;
  const wMinus1 = width - 1;
  const hMinus1 = height - 1;
  buf[24] = wMinus1 & 0xff;
  buf[25] = (wMinus1 >> 8) & 0xff;
  buf[26] = (wMinus1 >> 16) & 0xff;
  buf[27] = hMinus1 & 0xff;
  buf[28] = (hMinus1 >> 8) & 0xff;
  buf[29] = (hMinus1 >> 16) & 0xff;
  if (payloadSize > 0) {
    buf.write('VP8L', 30, 'ascii');
    buf.writeUInt32LE(payloadSize, 34);
  }
  return buf;
}

function makeFakeClip(overrides: Partial<ClipEntry> = {}): ClipEntry {
  const frameCount = 8;
  return {
    kind: 'frames',
    frames: Array.from({ length: frameCount }, (_, i) => `clips/wake_up/f${String(i).padStart(2, '0')}.webp`),
    fps: 12,
    loop: false,
    packWidth: 512,
    from: { expression: 'eyes_closed' },
    to: { expression: 'normal' },
    suppress: ['mouth', 'blink', 'breath'],
    enterFadeMs: 100,
    exitFadeMs: 160,
    cooldownMs: 20000,
    qa: { iouStart: 0.95, iouEnd: 0.93, driftPct: 1.8 },
    ...overrides,
  };
}

async function flushMicrotasks(): Promise<void> {
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
}

const tempDirs: string[] = [];

beforeEach(() => {
  pixiMock.textureCache.clear();
  pixiMock.deferredLoads.clear();
  pixiMock.failPaths.clear();
  vi.mocked(Assets.load).mockClear();
  vi.mocked(Assets.unload).mockClear();
  resetEntryMemory();
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  delete (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__;
  while (tempDirs.length) {
    const dir = tempDirs.pop()!;
    rmSync(dir, { recursive: true, force: true });
  }
});

describe('manifest clips / transitions 兼容与 gaze 归一化', () => {
  it('默认 manifest 已接入 wake_up / pet_react + gaze 三图，圣诞 manifest clips 为空、gaze 缺省', () => {
    const def = normalizeSpriteManifest(baseManifest, '/sprites');
    const xmas = normalizeSpriteManifest(christmasManifest, '/sprites/christmas');

    expect(Object.keys(def.clips ?? {}).sort()).toEqual([
      'angry_react',
      'arms_crossed',
      'enter',
      'focus_write_loop',
      'hair_tidy',
      'hair_tuck',
      'happy_react',
      'idle_fidget',
      'idle_glance',
      'idle_hum',
      'idle_sigh',
      'listen_tilt',
      'pet_react',
      'poke_react',
      'sad_react',
      'shy_react',
      'sit_down',
      'stand_up',
      'stretch',
      'surprised_react',
      'thinking_loop',
      'turn_side',
      'wake_up',
      'wave_hello',
      'window_idle',
      'yawn_tired',
    ]);
    expect(def.gaze).toEqual({
      left: 'gaze/left.webp',
      center: 'gaze/center.webp',
      right: 'gaze/right.webp',
      up: 'gaze/up.webp',
      down: 'gaze/down.webp',
      packWidth: 960,
    });
    expect(xmas.clips).toEqual({});
    expect(xmas.gaze).toBeUndefined();

    const spritesRoot = fileURLToPath(new URL('../../../public/sprites', import.meta.url));
    const checkRes = checkManifestFile(path.join(spritesRoot, 'manifest.json'));
    expect(checkRes.ok, checkRes.errors.join('\n')).toBe(true);
    expect(checkRes.stats.clips).toBe(26);

    for (const [clipId, nFrames, durationMs, cooldownMs] of [
      ['window_idle', 24, 3000, 480000],
      ['hair_tidy', 20, 2500, 420000],
      ['hair_tuck', 20, 2500, 600000],
    ] as const) {
      const clip = def.clips?.[clipId];
      expect(clip).toBeDefined();
      expect(clip?.kind).toBe('frames');
      expect(clip?.fps).toBe(8);
      expect(clip?.loop).toBe(true);
      expect(clip?.packWidth).toBe(960);
      expect(clip?.source).toBe('generated');
      expect(clip?.fullFrame).toBe(true);
      expect(clip?.durationMs).toBe(durationMs);
      expect(clip?.cooldownMs).toBe(cooldownMs);
      expect(clip?.interruptOnSpeech).toBe(true);
      expect(clip?.suppress).toEqual(['mouth', 'blink', 'breath']);
      expect(clip?.from).toEqual({ expression: 'normal' });
      expect(clip?.to).toBeUndefined();
      expect(clip?.description?.length).toBeGreaterThan(0);
      if (clipId === 'hair_tuck') {
        expect(clip?.description).toMatch(/候选|candidate/i);
      }
      expect(clip?.frames).toHaveLength(nFrames);
      expect(clip?.qa?.nFrames).toBe(nFrames);

      let totalBytes = 0;
      for (const rel of clip?.frames ?? []) {
        expect(rel.startsWith(`clips/${clipId}/`)).toBe(true);
        const abs = path.join(spritesRoot, rel);
        expect(existsSync(abs), `缺少帧文件: ${rel}`).toBe(true);
        const buf = readFileSync(abs);
        totalBytes += buf.length;
        expect(readWebpDimensions(buf)).toMatchObject({ width: 960, height: 960 });
      }
      expect(totalBytes).toBe(clip?.qa?.bytesTotal);
      expect(totalBytes).toBeLessThanOrEqual(MAX_CLIP_BYTES);
    }

    for (const [clipId, expectedFrom, expectedTo] of [
      ['wake_up', 'eyes_closed', 'normal'],
      ['pet_react', 'normal', 'happy'],
    ] as const) {
      const clip = def.clips?.[clipId];
      expect(clip).toBeDefined();
      expect(clip?.kind).toBe('frames');
      expect(clip?.fps).toBeGreaterThan(0);
      expect(clip?.fps).toBeLessThanOrEqual(12);
      expect(clip?.loop).toBe(false);
      expect(clip?.packWidth).toBe(960);
      expect(clip?.from?.expression).toBe(expectedFrom);
      expect(clip?.to?.expression).toBe(expectedTo);
      expect(clip?.cooldownMs).toBe(20000);
      expect(clip?.frames.length).toBeGreaterThanOrEqual(8);
      expect(clip?.frames.length).toBeLessThanOrEqual(36);

      let totalBytes = 0;
      for (const rel of clip?.frames ?? []) {
        expect(rel.startsWith(`clips/${clipId}/`)).toBe(true);
        const abs = path.join(spritesRoot, rel);
        expect(existsSync(abs), `缺少帧文件: ${rel}`).toBe(true);
        const buf = readFileSync(abs);
        totalBytes += buf.length;
        expect(readWebpDimensions(buf)).toMatchObject({ width: 960, height: 960 });
      }
      expect(totalBytes).toBeLessThanOrEqual(MAX_CLIP_BYTES);
    }
  });

  it('同时兼容读取 transitions 与 clips，同名时 clips 优先，显式 suppress:[] 保留为空数组', () => {
    const raw = {
      ...structuredClone(baseManifest),
      transitions: {
        legacy_smile: makeFakeClip({ kind: 'morph', fps: 24, to: { expression: 'happy' } }),
        wake_up: makeFakeClip({ fps: 10 }),
      },
      clips: {
        wake_up: makeFakeClip({ fps: 12 }),
        rain_bg: makeFakeClip({ loop: true, suppress: [], enterFadeMs: 0, exitFadeMs: 0 }),
      },
      gaze: {
        left: 'clips/gaze/left.webp',
        center: 'clips/gaze/center.webp',
        right: 'clips/gaze/right.webp',
        packWidth: 512,
      },
    };
    const norm = normalizeSpriteManifest(raw, '/sprites');
    expect(Object.keys(norm.clips ?? {}).sort()).toEqual(['legacy_smile', 'rain_bg', 'wake_up']);
    expect(norm.clips?.wake_up.fps).toBe(12);
    expect(norm.clips?.legacy_smile.kind).toBe('morph');
    expect(norm.clips?.rain_bg.suppress).toEqual([]);
    expect(norm.gaze).toEqual({
      left: 'clips/gaze/left.webp',
      center: 'clips/gaze/center.webp',
      right: 'clips/gaze/right.webp',
      packWidth: 512,
    });
  });
});

describe('StageEngine 帧片段播放器（playClip / stopClip / isPlayingClip）', () => {
  it('无 clips/gaze 配置时 playClip / setGaze 静默返回 false，行为与现在完全一致', async () => {
    const emptyManifest: SpriteManifest = { ...structuredClone(baseManifest), clips: {}, gaze: undefined };
    const engine = new StageEngine({ manifest: emptyManifest, baseUrl: '/sprites' });
    await engine.setExpression('normal');
    const loadsBefore = vi.mocked(Assets.load).mock.calls.length;

    expect(engine.isPlayingClip()).toBe(false);
    expect(engine.hasGaze()).toBe(false);
    expect(await engine.playClip('wake_up')).toBe(false);
    expect(await engine.setGaze('left')).toBe(false);
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine.currentExpression).toBe('normal');
    expect(vi.mocked(Assets.load).mock.calls.length).toBe(loadsBefore);

    await engine.destroy();
  });

  it('播放或首帧加载 pet_react（to=happy）期间，同目标 applyEmotion(happy) 不打断片段，异目标情绪正常打断', async () => {
    const engine = new StageEngine({ manifest: baseManifest, baseUrl: '/sprites' });
    await engine.setExpression('normal');

    const deferred = pixiMock.deferLoad('/sprites/clips/pet_react/f00.webp');
    const playPromise = engine.playClip('pet_react', { ignoreCooldown: true });
    await deferred.requested;

    // 首帧加载期间收到同目标 happy 情绪（例如 stageHandTouch 同步调用 chat.setEmotion('happy')）不作废片段
    await engine.applyEmotion('happy');
    deferred.resolve();
    expect(await playPromise).toBe(true);
    expect(engine.isPlayingClip()).toBe(true);
    expect(engine.currentClip).toBe('pet_react');

    // 播放期间再次收到 happy 情绪同样不打断
    await engine.applyEmotion('happy');
    expect(engine.isPlayingClip()).toBe(true);

    // 切换到不同目标情绪 sad 时仍正常打断片段
    await engine.applyEmotion('sad');
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine.currentExpression).toBe('sad');

    await engine.destroy();
  });

  it('假 clip 端到端：懒加载预取 → enterFadeMs → 按 fps 切帧 → suppress 口型/眨眼/呼吸 → to.expression 落定 → exitFadeMs 淡回并恢复', async () => {
    vi.useFakeTimers();
    const manifest = structuredClone(baseManifest);
    manifest.clips = {
      wake_up: makeFakeClip({
        fps: 12,
        enterFadeMs: 100,
        exitFadeMs: 160,
        cooldownMs: 20000,
        to: { expression: 'normal' },
        suppress: ['mouth', 'blink', 'breath'],
      }),
    };

    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    await engine.setExpression('eyes_closed');
    vi.mocked(Assets.load).mockClear();

    const events: Array<[string | null, string]> = [];
    const off = engine.onClipChange((id, reason) => events.push([id, reason]));
    const onComplete = vi.fn();

    const started = await engine.playClip('wake_up', { onComplete });
    expect(started).toBe(true);
    expect(engine.isPlayingClip()).toBe(true);
    expect(engine.currentClip).toBe('wake_up');
    expect(events).toEqual([['wake_up', 'start']]);

    // 校验 packWidth=512 相对 canvas.width=1024 的缩放比为 2
    expect(engine['clipContainer'].scale.set).toHaveBeenLastCalledWith(2);

    // 懒加载：仅加载首帧 + 预取 2 帧（f00/f01/f02）+ 预热目标表情，未一次性加载全部 8 帧
    const loadedClipFrames = vi
      .mocked(Assets.load)
      .mock.calls.map(([u]) => String(u))
      .filter((u) => u.includes('/clips/wake_up/'));
    expect(loadedClipFrames).toContain('/sprites/clips/wake_up/f00.webp');
    expect(loadedClipFrames).toContain('/sprites/clips/wake_up/f01.webp');
    expect(loadedClipFrames).toContain('/sprites/clips/wake_up/f02.webp');
    expect(loadedClipFrames).not.toContain('/sprites/clips/wake_up/f07.webp');

    // enterFadeMs=100：50ms 时半透明，100ms 时不透明并隐藏静态底层
    expect(engine['clipSprite'].alpha).toBe(0);
    engine['onTick'](50);
    expect(engine['clipSprite'].alpha).toBeCloseTo(0.5, 4);
    expect(engine['body'].visible).toBe(true);

    engine['onTick'](50);
    expect(engine['clipSprite'].alpha).toBe(1);
    expect(engine['body'].visible).toBe(false);
    expect(engine['face'].visible).toBe(false);

    // suppress 验证：呼吸不推进、眨眼禁用、driveMouth 不切口型
    const elapsedBefore = engine['elapsed'];
    expect(engine['canBlink']()).toBe(false);
    await engine['setEye']('closed');
    expect(engine['eye']).toBe('open');
    engine.driveMouth(0.8);
    expect(engine['mouthState']).toBe('closed');

    // 按 12fps（每帧 83.33ms）切帧
    engine['onTick'](90); // step=1 -> f01
    await flushMicrotasks();
    expect(engine['clipSprite'].texture).toBe(pixiMock.texFor('/sprites/clips/wake_up/f01.webp'));
    expect(engine['elapsed']).toBe(elapsedBefore);

    // 推进完剩余 7 帧（90 + 7 * 85 = 685ms > 8/12s = 666.7ms，恰好进入 exiting）
    for (let i = 0; i < 7; i++) {
      engine['onTick'](85);
      await flushMicrotasks();
    }

    // 进入 exiting 并落定 to.expression='normal'
    expect(engine.currentExpression).toBe('normal');
    expect(engine['body'].visible).toBe(true);
    expect(engine['face'].visible).toBe(true);
    expect(engine.isPlayingClip()).toBe(true);

    // exitFadeMs=160：80ms 时 clipSprite 淡出到 0.5，再 80ms 结束并恢复全部实时层
    engine['onTick'](80);
    expect(engine['clipSprite'].alpha).toBeCloseTo(0.5, 4);
    engine['onTick'](80);
    await flushMicrotasks();

    expect(engine.isPlayingClip()).toBe(false);
    expect(engine.currentClip).toBeNull();
    expect(engine['clipContainer'].visible).toBe(false);
    expect(onComplete).toHaveBeenCalledWith('finished');
    expect(events[events.length - 1]).toEqual([null, 'finished']);

    // 恢复验证：呼吸重新推进、眨眼重新可用、driveMouth 恢复驱动
    engine['onTick'](20);
    expect(engine['elapsed']).toBeGreaterThan(elapsedBefore);
    expect(engine['canBlink']()).toBe(true);
    vi.advanceTimersByTime(200);
    engine.driveMouth(0.8);
    expect(engine['mouthState']).toBe('open');

    // cooldownMs=20000 冷却生效
    engine.closeMouth();
    expect(await engine.playClip('wake_up')).toBe(false);
    vi.advanceTimersByTime(20_500);
    expect(await engine.playClip('wake_up')).toBe(true);

    off();
    engine.stopClip();
    await engine.destroy();
  });

  it('loop 与 pingpong 循环播放，suppress:[] 背景循环不屏蔽口型/呼吸，stopClip 立即恢复', async () => {
    const manifest = structuredClone(baseManifest);
    manifest.clips = {
      rain_loop: makeFakeClip({
        frames: ['clips/rain/f00.webp', 'clips/rain/f01.webp', 'clips/rain/f02.webp', 'clips/rain/f03.webp'],
        fps: 10,
        loop: true,
        pingpong: true,
        suppress: [],
        enterFadeMs: 0,
        exitFadeMs: 0,
        cooldownMs: 0,
      }),
    };

    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    await engine.setExpression('normal');

    const onComplete = vi.fn();
    expect(await engine.playClip('rain_loop', { onComplete })).toBe(true);
    // suppress: [] 不隐藏静态人物底层，不阻止呼吸和口型
    expect(engine['body'].visible).toBe(true);
    expect(engine['canBlink']()).toBe(true);

    // pingpong 序列 [0, 1, 2, 3, 2, 1]，每步 100ms
    const seen: string[] = [];
    for (let step = 0; step < 7; step++) {
      await flushMicrotasks();
      seen.push(String((engine['clipSprite'].texture as MockTexture).path));
      engine['onTick'](100);
    }
    expect(seen).toEqual([
      '/sprites/clips/rain/f00.webp',
      '/sprites/clips/rain/f01.webp',
      '/sprites/clips/rain/f02.webp',
      '/sprites/clips/rain/f03.webp',
      '/sprites/clips/rain/f02.webp',
      '/sprites/clips/rain/f01.webp',
      '/sprites/clips/rain/f00.webp',
    ]);
    expect(engine.isPlayingClip()).toBe(true);

    engine.stopClip();
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine['clipContainer'].visible).toBe(false);
    expect(onComplete).toHaveBeenCalledWith('stopped');
    await engine.destroy();
  });

  it('播放中被 setExpression 打断时取消片段不残留；首帧 404 时静默回退；支持兼容 transitions 字段', async () => {
    const manifest = structuredClone(baseManifest);
    manifest.transitions = {
      legacy_nod: makeFakeClip({ enterFadeMs: 0, exitFadeMs: 0, cooldownMs: 0 }),
    };
    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    await engine.setExpression('normal');

    const onComplete = vi.fn();
    expect(await engine.playClip('legacy_nod', { onComplete })).toBe(true);
    expect(engine.isPlayingClip()).toBe(true);

    // 外部切表情打断 clip
    await engine.setExpression('happy');
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine['clipContainer'].visible).toBe(false);
    expect(engine['body'].visible).toBe(true);
    expect(engine.currentExpression).toBe('happy');
    expect(onComplete).toHaveBeenCalledWith('cancelled');

    // 首帧 404 静默失败不破坏当前立绘
    pixiMock.failPaths.add('/sprites/clips/wake_up/f00.webp');
    expect(await engine.playClip('legacy_nod')).toBe(false);
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine.currentExpression).toBe('happy');

    await engine.destroy();
  });

  it('prefers-reduced-motion 下跳过非 loop 片段，ignoreReducedMotion 可显式覆盖', async () => {
    vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: true })));
    const manifest = structuredClone(baseManifest);
    manifest.clips = { wake_up: makeFakeClip({ cooldownMs: 0 }) };
    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    await engine.setExpression('normal');

    expect(await engine.playClip('wake_up')).toBe(false);
    expect(await engine.playClip('wake_up', { ignoreReducedMotion: true })).toBe(true);

    engine.stopClip();
    await engine.destroy();
  });

  it('emotion → clip 过渡（happy/surprised/blush），pet_react 落定 happy 后绝不循环触发 happy_react，支持开关控制', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 11, 30, 14, 0, 0, 0));
    setActivePinia(createPinia());

    const manifest = structuredClone(baseManifest);
    manifest.clips = {
      pet_react: makeFakeClip({
        frames: Array.from({ length: 8 }, (_, i) => `clips/pet_react/f${String(i).padStart(2, '0')}.webp`),
        fps: 12,
        enterFadeMs: 0,
        exitFadeMs: 0,
        cooldownMs: 0,
        from: { expression: 'normal' },
        to: { expression: 'happy' },
      }),
      happy_react: makeFakeClip({
        frames: Array.from({ length: 8 }, (_, i) => `clips/happy_react/f${String(i).padStart(2, '0')}.webp`),
        fps: 12,
        enterFadeMs: 0,
        exitFadeMs: 0,
        cooldownMs: 0,
        from: { expression: 'normal' },
        to: { expression: 'happy' },
      }),
      surprised_react: makeFakeClip({
        frames: Array.from({ length: 8 }, (_, i) => `clips/surprised_react/f${String(i).padStart(2, '0')}.webp`),
        fps: 12,
        enterFadeMs: 0,
        exitFadeMs: 0,
        cooldownMs: 0,
        from: { expression: 'normal' },
        to: { expression: 'surprised' },
      }),
      shy_react: makeFakeClip({
        frames: Array.from({ length: 8 }, (_, i) => `clips/shy_react/f${String(i).padStart(2, '0')}.webp`),
        fps: 12,
        enterFadeMs: 0,
        exitFadeMs: 0,
        cooldownMs: 0,
        from: { expression: 'normal' },
        to: { expression: 'blush' },
      }),
      enter: makeFakeClip({
        frames: Array.from({ length: 8 }, (_, i) => `clips/enter/f${String(i).padStart(2, '0')}.webp`),
        fps: 12,
        enterFadeMs: 0,
        exitFadeMs: 0,
        cooldownMs: 0,
        to: { expression: 'normal' },
      }),
    };

    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    await engine.setExpression('normal');
    stageBus.engine = engine;
    const chat = useAmChatStore();

    // 1. 播完 pet_react（落定 happy）→ 紧跟 chat.setEmotion('happy') 绝不触发 happy_react 循环
    expect(await engine.playClip('pet_react')).toBe(true);
    engine['onTick'](700); // 8 帧 @ 12fps = 666.7ms → 落定 happy 并结束
    await flushMicrotasks();
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine.currentExpression).toBe('happy');

    chat.setEmotion('happy');
    await flushMicrotasks();
    expect(engine.isPlayingClip()).toBe(false);
    expect(await engine.tryPlayEmotionClip('happy')).toBe(false);

    // 即使过了最小间隔，仍停留在 pet_react 落定的 happy 表情时也不重播 happy_react
    vi.advanceTimersByTime(EMOTION_CLIP_MIN_INTERVAL_MS + 1000);
    expect(await engine.tryPlayEmotionClip('happy')).toBe(false);

    // 2. 切回 normal 后再收到 chat.setEmotion('happy') → 正常播 happy_react
    await engine.setExpression('normal');
    chat.setEmotion('happy');
    await flushMicrotasks();
    expect(engine.isPlayingClip()).toBe(true);
    expect(engine.currentClip).toBe('happy_react');

    // happy_react 播完落定 happy 后也不会自循环
    engine['onTick'](700);
    await flushMicrotasks();
    expect(engine.isPlayingClip()).toBe(false);
    expect(await engine.tryPlayEmotionClip('happy')).toBe(false);

    // 3. surprised → surprised_react（且随后 applyEmotion('surprised') 不打断它）
    vi.advanceTimersByTime(EMOTION_CLIP_MIN_INTERVAL_MS + 500);
    await engine.setExpression('normal');
    chat.setEmotion('surprised');
    await flushMicrotasks();
    expect(engine.isPlayingClip()).toBe(true);
    expect(engine.currentClip).toBe('surprised_react');
    await engine.applyEmotion('surprised');
    expect(engine.currentClip).toBe('surprised_react');
    engine['onTick'](700);
    await flushMicrotasks();
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine.currentExpression).toBe('sided_surprised');

    // 4. blush / embarrassed → shy_react
    vi.advanceTimersByTime(EMOTION_CLIP_MIN_INTERVAL_MS + 500);
    await engine.setExpression('normal');
    expect(await engine.tryPlayEmotionClip('blush')).toBe(true);
    expect(engine.currentClip).toBe('shy_react');
    engine.stopClip();

    vi.advanceTimersByTime(EMOTION_CLIP_MIN_INTERVAL_MS + 500);
    chat.setEmotion('embarrassed');
    // 同一帧路径立即重播必须等上一轮异步 unload 完成。
    await vi.advanceTimersByTimeAsync(0);
    expect(engine.currentClip).toBe('shy_react');
    engine.stopClip();

    // 5. 关闭开关后不再触发 emotion → clip
    vi.advanceTimersByTime(EMOTION_CLIP_MIN_INTERVAL_MS + 500);
    engine.setEmotionClipsEnabled(false);
    expect(engine.isEmotionClipsEnabled()).toBe(false);
    chat.setEmotion('happy');
    await flushMicrotasks();
    expect(engine.isPlayingClip()).toBe(false);

    // 6. enter 保留手动 playClip('enter') 能力（不硬接自动触发）
    expect(await engine.playClip('enter')).toBe(true);
    expect(engine.currentClip).toBe('enter');
    engine.stopClip();

    stageBus.engine = null;
    await engine.destroy();
  });

  it('长时间循环播放 focus_write_loop（45 分钟模拟）稳定循环且开口说话时 driveMouth 自动打断恢复口型', async () => {
    const manifest = structuredClone(baseManifest);
    manifest.clips = {
      focus_write_loop: makeFakeClip({
        frames: ['clips/focus_write_loop/f00.webp', 'clips/focus_write_loop/f01.webp', 'clips/focus_write_loop/f02.webp', 'clips/focus_write_loop/f03.webp'],
        fps: 12,
        loop: true,
        pingpong: true,
        suppress: ['mouth', 'blink', 'breath'],
        enterFadeMs: 0,
        exitFadeMs: 0,
        cooldownMs: 0,
      }),
    };

    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    await engine.setExpression('normal');

    const onComplete = vi.fn();
    expect(await engine.playClip('focus_write_loop', { loop: true, onComplete })).toBe(true);
    expect(engine.isPlayingClip()).toBe(true);

    // 模拟长时间专注陪读（45 分钟 = 2,700,000ms），分批推进仍然正常循环不越界
    for (let i = 0; i < 45; i++) {
      engine['onTick'](60_000);
    }
    await flushMicrotasks();
    expect(engine.isPlayingClip()).toBe(true);
    expect(engine.currentClip).toBe('focus_write_loop');
    expect(engine['activeClip']!.elapsedMs).toBeLessThan(1000);

    // 说话开始：driveMouth 自动打断 focus_write_loop 并恢复口型同步
    engine.driveMouth(0.6);
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine['mouthState']).toBe('open');
    expect(engine['body'].visible).toBe(true);
    expect(onComplete).toHaveBeenCalledWith('cancelled');

    await engine.destroy();
  });

  it('D2/D3/D5：非 loop interruptOnSpeech 说话即退；clip 后推迟 idlePoseTimer；angry_react/poke_react 落定 annoyed 不被 applyEmotion(angry) 洗回 blush', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 11, 30, 14, 0, 0, 0));

    const manifest = structuredClone(baseManifest);
    manifest.clips = {
      happy_react: makeFakeClip({
        frames: Array.from({ length: 8 }, (_, i) => `clips/happy_react/f${String(i).padStart(2, '0')}.webp`),
        fps: 12,
        enterFadeMs: 0,
        exitFadeMs: 0,
        cooldownMs: 5000,
        interruptOnSpeech: true,
        to: { expression: 'happy' },
      }),
      sad_react: makeFakeClip({
        frames: Array.from({ length: 8 }, (_, i) => `clips/sad_react/f${String(i).padStart(2, '0')}.webp`),
        fps: 12,
        enterFadeMs: 0,
        exitFadeMs: 0,
        cooldownMs: 0,
        interruptOnSpeech: true,
        to: { expression: 'sad' },
      }),
      angry_react: makeFakeClip({
        frames: Array.from({ length: 8 }, (_, i) => `clips/angry_react/f${String(i).padStart(2, '0')}.webp`),
        fps: 12,
        enterFadeMs: 0,
        exitFadeMs: 0,
        cooldownMs: 0,
        interruptOnSpeech: true,
        to: { expression: 'annoyed' },
      }),
    };

    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    await engine.setExpression('normal');

    // hasClip & isClipOnCooldown 辅助查询
    expect(engine.hasClip('happy_react')).toBe(true);
    expect(engine.hasClip('nonexistent')).toBe(false);
    expect(engine.isClipOnCooldown('happy_react')).toBe(false);

    // D2: laughing / funny 映射到 happy_react，且开口 driveMouth 立即打断恢复实时口型
    expect(await engine.tryPlayEmotionClip('laughing')).toBe(true);
    expect(engine.currentClip).toBe('happy_react');
    expect(engine.isClipOnCooldown('happy_react')).toBe(true);
    engine.driveMouth(0.5);
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine['mouthState']).toBe('open');
    engine.closeMouth();

    // sad / crying 映射到 sad_react
    vi.advanceTimersByTime(EMOTION_CLIP_MIN_INTERVAL_MS + 500);
    await engine.setExpression('normal');
    expect(await engine.tryPlayEmotionClip('crying')).toBe(true);
    expect(engine.currentClip).toBe('sad_react');
    engine.driveMouth(0.4);
    expect(engine.isPlayingClip()).toBe(false);
    engine.closeMouth();

    // D5: angry_react 落定 annoyed，随后 applyEmotion('angry') 在保护窗内不洗回 blush
    vi.advanceTimersByTime(EMOTION_CLIP_MIN_INTERVAL_MS + 500);
    await engine.setExpression('normal');
    expect(await engine.tryPlayEmotionClip('angry')).toBe(true);
    expect(engine.currentClip).toBe('angry_react');
    // 播放中 applyEmotion('angry') 不打断
    await engine.applyEmotion('angry');
    expect(engine.currentClip).toBe('angry_react');
    // 播完落定 annoyed
    engine['onTick'](700);
    await flushMicrotasks();
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine.currentExpression).toBe('annoyed');
    // 落定保护窗内再次 applyEmotion('angry') 保持 annoyed，不洗回 blush
    await engine.applyEmotion('angry');
    expect(engine.currentExpression).toBe('annoyed');
    // 切换到其它情绪（如 happy）照常切换
    await engine.applyEmotion('happy');
    expect(engine.currentExpression).toBe('happy');

    // D3: clip 播完后把挂起的 idlePoseTimer 推迟到 50s 冷静期，1.5s 内不闪切 pose；resetIdleTimer 同样推迟
    await engine.setExpression('normal');
    engine['scheduleIdlePose'](1000, 'rotate');
    expect(await engine.playClip('sad_react', { ignoreCooldown: true })).toBe(true);
    engine['onTick'](700);
    await flushMicrotasks();
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine.currentPose).toBeNull();
    vi.advanceTimersByTime(5_000);
    await flushMicrotasks();
    expect(engine.currentPose).toBeNull();

    // resetIdleTimer 继续推迟挂起的 idlePoseTimer
    engine.resetIdleTimer();
    vi.advanceTimersByTime(45_000);
    await flushMicrotasks();
    expect(engine.currentPose).toBeNull();

    await engine.destroy();
  });
});

describe('gaze 视线切换（节流 ~80ms、120ms 迟滞、死区、E2 指尖源与 StageEngine 联动）', () => {
  it('classifyGazeX 正确划分左 / 死区居中 / 右', () => {
    expect(classifyGazeX(0.1)).toBe('left');
    expect(classifyGazeX(0.37)).toBe('left');
    expect(classifyGazeX(0.38)).toBe('center');
    expect(classifyGazeX(0.5)).toBe('center');
    expect(classifyGazeX(0.62)).toBe('center');
    expect(classifyGazeX(0.63)).toBe('right');
    expect(classifyGazeX(0.95)).toBe('right');
    expect(classifyGazeX(Number.NaN)).toBe('center');
  });

  it('120ms 迟滞防闪烁 + 80ms 节流尾触发 + 指针离开与静置回中', () => {
    vi.useFakeTimers();
    const changes: string[] = [];
    const ctrl = createGazeController({
      throttleMs: 80,
      hysteresisMs: 120,
      idleReturnMs: 2000,
      onChange: (d) => changes.push(d),
    });

    // t=0: 指针移到左侧，未满 120ms 不切换
    ctrl.onPointerMove(0.15);
    vi.advanceTimersByTime(110);
    expect(ctrl.direction).toBe('center');
    expect(changes).toEqual([]);

    // t=120ms: 迟滞满，切到 left
    vi.advanceTimersByTime(15);
    expect(ctrl.direction).toBe('left');
    expect(changes).toEqual(['left']);

    // 短暂晃到右侧（<120ms）又回到左侧 → 不产生闪烁切换
    ctrl.onPointerMove(0.88);
    vi.advanceTimersByTime(85);
    expect(ctrl.direction).toBe('left');
    ctrl.onPointerMove(0.2);
    vi.advanceTimersByTime(150);
    expect(ctrl.direction).toBe('left');
    expect(changes).toEqual(['left']);

    // 高频 pointermove 节流：10ms 连续扫到右侧，尾触发在 80ms 后采样，再过 120ms 切到 right
    ctrl.onPointerMove(0.5);
    vi.advanceTimersByTime(10);
    ctrl.onPointerMove(0.9);
    vi.advanceTimersByTime(75);
    expect(ctrl.direction).toBe('left');
    vi.advanceTimersByTime(130);
    expect(ctrl.direction).toBe('right');
    expect(changes).toEqual(['left', 'right']);

    // 移入死区居中 → 120ms 后切 center
    ctrl.onPointerMove(0.52);
    vi.advanceTimersByTime(130);
    expect(ctrl.direction).toBe('center');
    expect(changes).toEqual(['left', 'right', 'center']);

    // 移到左侧后不动，idleReturnMs + 120ms 后自动回 center
    ctrl.onPointerMove(0.1);
    vi.advanceTimersByTime(130);
    expect(ctrl.direction).toBe('left');
    vi.advanceTimersByTime(2200);
    expect(ctrl.direction).toBe('center');

    // 指针离开也经 120ms 迟滞回 center
    ctrl.onPointerMove(0.9);
    vi.advanceTimersByTime(130);
    expect(ctrl.direction).toBe('right');
    ctrl.onPointerLeave();
    vi.advanceTimersByTime(130);
    expect(ctrl.direction).toBe('center');

    ctrl.dispose();
  });

  it('E2 手部追踪指尖作指针源：指针最近移动时指针优先，指针静默后指尖接管', () => {
    vi.useFakeTimers();
    const changes: string[] = [];
    const ctrl = createGazeController({
      throttleMs: 80,
      hysteresisMs: 120,
      pointerPriorityMs: 1000,
      idleReturnMs: 0,
      onChange: (d) => changes.push(d),
    });

    // 无指针活动时，摄像头指尖可直接驱动 gaze
    ctrl.onHandCursor(0.1, true);
    vi.advanceTimersByTime(130);
    expect(ctrl.direction).toBe('left');

    // 鼠标移到右侧后，1s 优先期内忽略指尖输入
    ctrl.onPointerMove(0.9);
    vi.advanceTimersByTime(130);
    expect(ctrl.direction).toBe('right');
    ctrl.onHandCursor(0.1, true);
    vi.advanceTimersByTime(200);
    expect(ctrl.direction).toBe('right');

    // 超过 pointerPriorityMs 后，指尖重新生效
    vi.advanceTimersByTime(900);
    ctrl.onHandCursor(0.1, true);
    vi.advanceTimersByTime(130);
    expect(ctrl.direction).toBe('left');

    // 手离开摄像头后回中
    ctrl.onHandCursor(0.1, false);
    vi.advanceTimersByTime(130);
    expect(ctrl.direction).toBe('center');
    expect(changes).toEqual(['left', 'right', 'left', 'center']);

    ctrl.dispose();
  });

  it('StageEngine.setGaze 切换整图并在说话/播放 clip 期间自动让位与恢复', async () => {
    const manifest = structuredClone(baseManifest);
    manifest.gaze = {
      left: 'clips/gaze/left.webp',
      center: 'clips/gaze/center.webp',
      right: 'clips/gaze/right.webp',
      packWidth: 512,
    };
    manifest.clips = {
      wake_up: makeFakeClip({ enterFadeMs: 0, exitFadeMs: 0, cooldownMs: 0 }),
    };

    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    await engine.setExpression('normal');
    expect(engine.hasGaze()).toBe(true);

    expect(await engine.setGaze('left')).toBe(true);
    expect(engine.currentGaze).toBe('left');
    expect(engine['gazeContainer'].visible).toBe(true);
    expect(engine['gazeSprite'].texture).toBe(pixiMock.texFor('/sprites/clips/gaze/left.webp'));
    expect(engine['body'].visible).toBe(false);

    // 说话时 gaze 隐藏让位给实时口型，收口后恢复
    engine.driveMouth(0.6);
    expect(engine['gazeContainer'].visible).toBe(false);
    expect(engine['body'].visible).toBe(true);
    engine.closeMouth();
    expect(engine['gazeContainer'].visible).toBe(true);
    expect(engine['body'].visible).toBe(false);

    // 播放 clip 时 gaze 让位，stopClip 后恢复
    expect(await engine.playClip('wake_up')).toBe(true);
    expect(engine['gazeContainer'].visible).toBe(false);
    engine.stopClip();
    expect(engine['gazeContainer'].visible).toBe(true);

    // 切 right / null
    expect(await engine.setGaze('right')).toBe(true);
    expect(engine['gazeSprite'].texture).toBe(pixiMock.texFor('/sprites/clips/gaze/right.webp'));
    expect(await engine.setGaze(null)).toBe(true);
    expect(engine['gazeContainer'].visible).toBe(false);
    expect(engine['body'].visible).toBe(true);

    await engine.destroy();
  });

  it('gaze 5 向判定（左右为主、上下为次、死区与迟滞）及未配 up/down 时严格回退 3 向行为', async () => {
    vi.useFakeTimers();

    // 1. 启用 up/down：正上/正下判 up/down，45° 对角线优先 left/right，中心双向死区判 center
    expect(classifyGaze(0.5, 0.15, { allowUp: true, allowDown: true })).toBe('up');
    expect(classifyGaze(0.5, 0.85, { allowUp: true, allowDown: true })).toBe('down');
    expect(classifyGaze(0.5, 0.42, { allowUp: true, allowDown: true })).toBe('center');
    expect(classifyGaze(0.5, 0.58, { allowUp: true, allowDown: true })).toBe('center');
    expect(classifyGaze(0.2, 0.2, { allowUp: true, allowDown: true })).toBe('left');
    expect(classifyGaze(0.8, 0.8, { allowUp: true, allowDown: true })).toBe('right');
    expect(classifyGaze(0.42, 0.08, { allowUp: true, allowDown: true })).toBe('up');
    expect(classifyGaze(0.58, 0.92, { allowUp: true, allowDown: true })).toBe('down');

    // 2. 未配 up/down（默认或 allowUp/Down=false）时严格保持 3 向行为
    expect(classifyGaze(0.5, 0.05)).toBe('center');
    expect(classifyGaze(0.5, 0.95)).toBe('center');
    expect(classifyGaze(0.2, 0.05)).toBe('left');
    expect(classifyGaze(0.8, 0.95)).toBe('right');
    expect(classifyGaze(0.5, 0.1, { allowUp: true, allowDown: false })).toBe('up');
    expect(classifyGaze(0.5, 0.9, { allowUp: true, allowDown: false })).toBe('center');

    // 3. normalizeSpriteManifest 保留 up/down
    const raw5 = {
      ...structuredClone(baseManifest),
      gaze: {
        left: 'gaze/left.webp',
        center: 'gaze/center.webp',
        right: 'gaze/right.webp',
        up: 'gaze/up.webp',
        down: 'gaze/down.webp',
        packWidth: 512,
      },
    };
    const norm5 = normalizeSpriteManifest(raw5, '/sprites');
    expect(norm5.gaze).toEqual({
      left: 'gaze/left.webp',
      center: 'gaze/center.webp',
      right: 'gaze/right.webp',
      up: 'gaze/up.webp',
      down: 'gaze/down.webp',
      packWidth: 512,
    });

    // 4. controller 5 向迟滞切换 + 切回 3 向自动回中
    const changes: string[] = [];
    const ctrl = createGazeController({
      throttleMs: 80,
      hysteresisMs: 120,
      idleReturnMs: 0,
      allowUp: true,
      allowDown: true,
      onChange: (d) => changes.push(d),
    });

    ctrl.onPointerMove(0.5, 0.1);
    vi.advanceTimersByTime(130);
    expect(ctrl.direction).toBe('up');

    ctrl.onPointerMove(0.5, 0.9);
    vi.advanceTimersByTime(130);
    expect(ctrl.direction).toBe('down');

    // 动态切回 3 向（如切换皮肤没有 up/down）→ 立即归回 center 且后续不再判 up/down
    ctrl.setAllowedVertical(false, false);
    expect(ctrl.direction).toBe('center');
    ctrl.onPointerMove(0.5, 0.05);
    vi.advanceTimersByTime(130);
    expect(ctrl.direction).toBe('center');
    expect(changes).toEqual(['up', 'down', 'center']);
    ctrl.dispose();

    // 5. StageEngine.setGaze 支持 up/down，未配 up/down 时静默返回 false
    const engine5 = new StageEngine({ manifest: norm5, baseUrl: '/sprites' });
    await engine5.setExpression('normal');
    expect(await engine5.setGaze('up')).toBe(true);
    expect(engine5.currentGaze).toBe('up');
    expect(engine5['gazeSprite'].texture).toBe(pixiMock.texFor('/sprites/gaze/up.webp'));
    expect(await engine5.setGaze('down')).toBe(true);
    expect(engine5.currentGaze).toBe('down');
    expect(engine5['gazeSprite'].texture).toBe(pixiMock.texFor('/sprites/gaze/down.webp'));
    await engine5.destroy();

    const threeWayRaw = structuredClone(baseManifest);
    delete threeWayRaw.gaze?.up;
    delete threeWayRaw.gaze?.down;
    const engine3 = new StageEngine({ manifest: normalizeSpriteManifest(threeWayRaw, '/sprites'), baseUrl: '/sprites' });
    await engine3.setExpression('normal');
    expect(await engine3.setGaze('up')).toBe(false);
    expect(await engine3.setGaze('down')).toBe(false);
    await engine3.destroy();
  });
});

describe('stage.syncState 携带 clip 同步给桌宠 & StageView 接线校验', () => {
  it('syncStageState 与 createStageSyncBridge 支持推送 clip 字段', () => {
    const callMock = vi.fn(async () => ({ ok: true }));
    (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__ = {
      version: 1,
      host: 'nsgo',
      platform: 'linux',
      call: callMock,
    };

    syncStageState({ clip: 'wake_up' });
    expect(callMock).toHaveBeenCalledWith('stage.syncState', { clip: 'wake_up' });

    const bridge = createStageSyncBridge(70);
    bridge.pushImmediate({ clip: 'none' });
    expect(callMock).toHaveBeenLastCalledWith('stage.syncState', { clip: 'none' });
  });

  it('StageView 接线 pointermove/pointerleave、E2 指尖 gaze 与 engine.onClipChange 桌宠同步', () => {
    const sfc = readFileSync(new URL('../views/chat/StageView.vue', import.meta.url), 'utf8');
    expect(sfc).toContain('createGazeController');
    expect(sfc).toContain('@pointermove="onStagePointerMove"');
    expect(sfc).toContain('@pointerleave="onStagePointerLeave"');
    expect(sfc).toContain('gazeController.onHandCursor');
    expect(sfc).toContain('eng.onClipChange');
    expect(sfc).toContain('stageSync.pushImmediate({ clip: clipId })');
  });
});

describe('build-sprites.mjs --check 校验脚本（真实临时假 WebP 夹具）', () => {
  function createTempSkin(mutator?: (dir: string, manifest: Record<string, unknown>) => void) {
    const dir = mkdtempSync(path.join(tmpdir(), 'amadeus-sprites-check-'));
    tempDirs.push(dir);
    const manifest: Record<string, unknown> = {
      version: 2,
      canvas: { width: 1024, height: 1024 },
      packWidth: 768,
      layerOrder: ['underlay', 'body', 'head', 'mouth'],
      fallback: { expression: 'normal', eye: 'open', mouth: 'closed' },
      emotionMap: { neutral: ['normal'] },
      motionMap: {},
      expressions: {
        normal: {
          supportsBlink: true,
          underlay: null,
          rig: {
            body: 'body.webp',
            headOpen: 'headOpen.webp',
            headClosed: 'headClosed.webp',
            mouthClosed: 'mouthClosed.webp',
            mouthSmall: 'mouthSmall.webp',
            mouthOpen: 'mouthOpen.webp',
          },
          poses: {},
        },
      },
      backgrounds: { desk: { noon: 'backgrounds/desk-noon.webp' } },
      clips: {},
    };

    const exprDir = path.join(dir, 'sprites', 'normal');
    mkdirSync(exprDir, { recursive: true });
    for (const f of ['body.webp', 'headOpen.webp', 'headClosed.webp', 'mouthClosed.webp', 'mouthSmall.webp', 'mouthOpen.webp']) {
      writeFileSync(path.join(exprDir, f), makeFakeWebp(768, 768));
    }
    mkdirSync(path.join(dir, 'backgrounds'), { recursive: true });
    writeFileSync(path.join(dir, 'backgrounds', 'desk-noon.webp'), makeFakeWebp(1080, 1935));

    mutator?.(dir, manifest);
    const manifestPath = path.join(dir, 'manifest.json');
    writeFileSync(manifestPath, JSON.stringify(manifest, null, 2));
    return { dir, manifestPath };
  }

  it('readWebpDimensions 正确解析造出的 VP8X 与现网真实 WebP 尺寸', () => {
    expect(readWebpDimensions(makeFakeWebp(512, 512))).toEqual({ width: 512, height: 512, format: 'VP8X' });
    const realBody = readFileSync(new URL('../../../public/sprites/sprites/normal/body.webp', import.meta.url));
    expect(readWebpDimensions(realBody)?.width).toBe(960);
  });

  it('无 clips/gaze 与合法 8 帧 512px WebP 假 clip + gaze 均通过校验（含 CLI 退出码 0）', () => {
    const empty = createTempSkin();
    const emptyRes = checkManifestFile(empty.manifestPath);
    expect(emptyRes.ok).toBe(true);
    expect(emptyRes.stats.clips).toBe(0);

    const valid = createTempSkin((dir, m) => {
      const clipDir = path.join(dir, 'clips', 'wake_up');
      mkdirSync(clipDir, { recursive: true });
      const frames: string[] = [];
      for (let i = 0; i < MIN_CLIP_FRAMES; i++) {
        const name = `f${String(i).padStart(2, '0')}.webp`;
        writeFileSync(path.join(clipDir, name), makeFakeWebp(512, 512, 1024));
        frames.push(`clips/wake_up/${name}`);
      }
      m.clips = {
        wake_up: {
          kind: 'frames',
          frames,
          fps: 12,
          loop: false,
          packWidth: 512,
          to: { expression: 'normal' },
          suppress: ['mouth', 'blink', 'breath'],
        },
      };
      const gazeDir = path.join(dir, 'clips', 'gaze');
      mkdirSync(gazeDir, { recursive: true });
      for (const side of ['left', 'center', 'right']) {
        writeFileSync(path.join(gazeDir, `${side}.webp`), makeFakeWebp(512, 512, 512));
      }
      m.gaze = {
        left: 'clips/gaze/left.webp',
        center: 'clips/gaze/center.webp',
        right: 'clips/gaze/right.webp',
        packWidth: 512,
      };
    });

    const validRes = checkManifestFile(valid.manifestPath);
    expect(validRes.ok, validRes.errors.join('\n')).toBe(true);
    expect(validRes.stats.clips).toBe(1);
    expect(validRes.stats.gaze).toBe(3);

    const scriptPath = fileURLToPath(new URL('../../../scripts/build-sprites.mjs', import.meta.url));
    const stdout = execFileSync(process.execPath, [scriptPath, '--check', '--manifest', valid.manifestPath], {
      encoding: 'utf8',
    });
    expect(stdout).toContain('[OK]');
    expect(stdout).toContain('clips=1, gaze=3');
  });

  it('拦截缺帧、帧数 <8、总体积 >1.5MB、packWidth 不一致与 gaze 缺失', () => {
    // 1. 缺帧 + 帧数 < 8
    const shortMissing = createTempSkin((dir, m) => {
      const clipDir = path.join(dir, 'clips', 'bad');
      mkdirSync(clipDir, { recursive: true });
      writeFileSync(path.join(clipDir, 'f00.webp'), makeFakeWebp(512, 512));
      m.clips = {
        bad: {
          kind: 'frames',
          frames: ['clips/bad/f00.webp', 'clips/bad/f01.webp'],
          fps: 12,
          packWidth: 512,
        },
      };
    });
    const r1 = checkManifestFile(shortMissing.manifestPath);
    expect(r1.ok).toBe(false);
    expect(r1.errors.some((e) => e.includes('帧数不足'))).toBe(true);
    expect(r1.errors.some((e) => e.includes('帧文件不存在'))).toBe(true);

    // 2. 总体积 > 1.5MB
    const oversized = createTempSkin((dir, m) => {
      const clipDir = path.join(dir, 'clips', 'big');
      mkdirSync(clipDir, { recursive: true });
      const perFrameExtra = Math.ceil(MAX_CLIP_BYTES / MIN_CLIP_FRAMES) + 1024;
      const frames: string[] = [];
      for (let i = 0; i < MIN_CLIP_FRAMES; i++) {
        const name = `f${String(i).padStart(2, '0')}.webp`;
        writeFileSync(path.join(clipDir, name), makeFakeWebp(512, 512, perFrameExtra));
        frames.push(`clips/big/${name}`);
      }
      m.clips = {
        big: { kind: 'frames', frames, fps: 12, packWidth: 512 },
      };
    });
    const r2 = checkManifestFile(oversized.manifestPath);
    expect(r2.ok).toBe(false);
    expect(r2.errors.some((e) => e.includes('超过上限 1.5MB'))).toBe(true);

    // 3. packWidth 不一致
    const badWidth = createTempSkin((dir, m) => {
      const clipDir = path.join(dir, 'clips', 'mismatch');
      mkdirSync(clipDir, { recursive: true });
      const frames: string[] = [];
      for (let i = 0; i < MIN_CLIP_FRAMES; i++) {
        const name = `f${String(i).padStart(2, '0')}.webp`;
        writeFileSync(path.join(clipDir, name), makeFakeWebp(i === 3 ? 768 : 512, 512));
        frames.push(`clips/mismatch/${name}`);
      }
      m.clips = {
        mismatch: { kind: 'frames', frames, fps: 12, packWidth: 512 },
      };
    });
    const r3 = checkManifestFile(badWidth.manifestPath);
    expect(r3.ok).toBe(false);
    expect(r3.errors.some((e) => e.includes('packWidth=512 不一致'))).toBe(true);

    // 4. gaze 文件缺失（含 5 向 up / down）
    const missingGaze = createTempSkin((_dir, m) => {
      m.gaze = {
        left: 'clips/gaze/missing.webp',
        up: 'clips/gaze/missing-up.webp',
        down: 'clips/gaze/missing-down.webp',
      };
    });
    const r4 = checkManifestFile(missingGaze.manifestPath);
    expect(r4.ok).toBe(false);
    expect(r4.errors.some((e) => e.includes('gaze.left: 文件不存在'))).toBe(true);
    expect(r4.errors.some((e) => e.includes('gaze.up: 文件不存在'))).toBe(true);
    expect(r4.errors.some((e) => e.includes('gaze.down: 文件不存在'))).toBe(true);

    // 5. 合法 5 向 gaze（left/center/right/up/down）全部通过校验
    const valid5Gaze = createTempSkin((dir, m) => {
      const gazeDir = path.join(dir, 'clips', 'gaze');
      mkdirSync(gazeDir, { recursive: true });
      for (const side of ['left', 'center', 'right', 'up', 'down']) {
        writeFileSync(path.join(gazeDir, `${side}.webp`), makeFakeWebp(512, 512, 256));
      }
      m.gaze = {
        left: 'clips/gaze/left.webp',
        center: 'clips/gaze/center.webp',
        right: 'clips/gaze/right.webp',
        up: 'clips/gaze/up.webp',
        down: 'clips/gaze/down.webp',
        packWidth: 512,
      };
    });
    const r5 = checkManifestFile(valid5Gaze.manifestPath);
    expect(r5.ok, r5.errors.join('\n')).toBe(true);
    expect(r5.stats.gaze).toBe(5);

    // 6. 校验 clips.*.interruptOnSpeech、motionMap.*.clip 引用及 windowTransitions 1.0MB 上限
    const badMeta = createTempSkin((dir, m) => {
      const clipDir = path.join(dir, 'clips', 'ok_clip');
      mkdirSync(clipDir, { recursive: true });
      const frames: string[] = [];
      for (let i = 0; i < MIN_CLIP_FRAMES; i++) {
        const name = `f${String(i).padStart(2, '0')}.webp`;
        writeFileSync(path.join(clipDir, name), makeFakeWebp(512, 512, 512));
        frames.push(`clips/ok_clip/${name}`);
      }
      m.clips = {
        ok_clip: {
          kind: 'frames',
          frames,
          fps: 12,
          packWidth: 512,
          interruptOnSpeech: 'yes',
        },
      };
      m.motionMap = {
        wave: { expression: 'normal', pose: null, clip: 'missing_clip_id' },
      };
      mkdirSync(path.join(dir, 'transition'), { recursive: true });
      writeFileSync(
        path.join(dir, 'transition', 'huge.webm'),
        Buffer.alloc(MAX_WINDOW_TRANSITION_BYTES + 16, 1),
      );
      m.windowTransitions = {
        huge: { kind: 'video', src: 'transition/huge.webm', durationMs: 1000, alpha: true },
      };
    });
    const r6 = checkManifestFile(badMeta.manifestPath);
    expect(r6.ok).toBe(false);
    expect(r6.errors.some((e) => e.includes('interruptOnSpeech 必须是 boolean'))).toBe(true);
    expect(r6.errors.some((e) => e.includes('motionMap.wave.clip: 引用了不存在的片段'))).toBe(true);
    expect(r6.errors.some((e) => e.includes('超过上限 1.0MB'))).toBe(true);

    // 7. 校验可选字段 fullFrame / durationMs / description 的非法值
    const badFullFrameMeta = createTempSkin((dir, m) => {
      const clipDir = path.join(dir, 'clips', 'bad_opt');
      mkdirSync(clipDir, { recursive: true });
      const frames: string[] = [];
      for (let i = 0; i < MIN_CLIP_FRAMES; i++) {
        const name = `f${String(i).padStart(2, '0')}.webp`;
        writeFileSync(path.join(clipDir, name), makeFakeWebp(512, 512, 256));
        frames.push(`clips/bad_opt/${name}`);
      }
      m.clips = {
        bad_opt: {
          kind: 'frames',
          frames,
          fps: 8,
          packWidth: 512,
          fullFrame: 'yes',
          durationMs: 0,
          description: 123,
        },
      };
    });
    const r7 = checkManifestFile(badFullFrameMeta.manifestPath);
    expect(r7.ok).toBe(false);
    expect(r7.errors.some((e) => e.includes('fullFrame 必须是 boolean'))).toBe(true);
    expect(r7.errors.some((e) => e.includes('durationMs 必须是正数'))).toBe(true);
    expect(r7.errors.some((e) => e.includes('description 必须是字符串'))).toBe(true);
  });
});

describe('循环缓存上界', () => {
  const frames = Array.from({length: 120},(_,i) => 'long/f'+i+'.webp');
  function create() {
    const manifest = structuredClone(baseManifest);
    manifest.clips = { long:makeFakeClip({frames,loop:true,pingpong:true,fps:8,
      enterFadeMs:0,exitFadeMs:0,cooldownMs:0}) };
    return new StageEngine({manifest,baseUrl:'/sprites'});
  }

  it('跨越反向和周期边界，回绕时按位置去重，重连按进度恢复', async () => {
    const e = create();
    await e.playClip('long',{elapsedMs:237*125});
    expect(e['activeClip']?.currentFrameIdx).toBe(1);
    for (let i=0;i<500;i++) {
      await flushMicrotasks();
      await flushMicrotasks();
      const c = e['activeClip']!;
      const keep = new Set([-1,0,1,2].map(d=>c.sequence[(c.currentSeqPos+d+238)%238]));
      expect(c.loadedFrames.size).toBeLessThanOrEqual(4);
      for (const idx of c.loadedFrames.keys()) expect(keep.has(idx)).toBe(true);
      e['onTick'](125);
    }
    e.setLowPower(true);
    expect(e.currentClip).toBeNull();
    expect(e['body'].visible).toBe(true);
    await e.destroy();
  });

  it('并发仅两个，预览重启淘汰排队请求并释放过期帧', async () => {
    const e = create();
    const paths = [1,2].map(i => '/sprites/'+frames[i]);
    const gates = paths.map(p => pixiMock.deferLoad(p));
    await e.playClip('long');
    await Promise.all(gates.map(g => g.requested));
    const pending = Array.from({length:20},(_,i)=>e.playClip('long',{elapsedMs:(10+i)*125}));
    await flushMicrotasks();
    expect(vi.mocked(Assets.load).mock.calls.filter(([p])=>String(p).includes('/long/'))).toHaveLength(3);
    gates.forEach(g=>g.resolve());
    expect((await Promise.all(pending)).filter(Boolean)).toHaveLength(1);
    for (const p of paths) expect(Assets.unload).toHaveBeenCalledWith(p);
    expect(e['activeClip']?.currentFrameIdx).toBe(29);
    await e.destroy();
  });

  it('重播同一素材时等待旧纹理完成卸载', async () => {
    const e = create();
    await e.playClip('long');
    await flushMicrotasks();
    const first = '/sprites/' + frames[0];
    let finish!: () => void;
    const gate = new Promise<void>(resolve => { finish = resolve; });
    vi.mocked(Assets.unload).mockImplementationOnce(() => gate);
    e.stopClip();
    expect(Assets.unload).toHaveBeenCalledWith(first);
    vi.mocked(Assets.load).mockClear();
    const playing = e.playClip('long');
    await flushMicrotasks();
    expect(Assets.load).not.toHaveBeenCalledWith(first);
    finish();
    expect(await playing).toBe(true);
    expect(Assets.load).toHaveBeenCalledWith(first);
    await e.destroy();
  });

  it('连续缺帧缩窗并退回静态', async () => {
    const e = create();
    frames.slice(1).forEach(f=>pixiMock.failPaths.add('/sprites/'+f));
    await e.playClip('long');
    for (let i=1;i<=6;i++) {
      e['onTick'](125);
      await flushMicrotasks();
      if (i===3) expect(e['activeClip']?.pressure).toBe(true);
    }
    expect(e.currentClip).toBeNull();
    expect(e['body'].visible).toBe(true);
    await e.destroy();
  });
});

it('高清整组就绪后才切换眼口和缩放，低功耗退档释放高清贴图', async () => {
  vi.useFakeTimers();
  const manifest = structuredClone(baseManifest);
  const hd = {...manifest, packWidth: 2048, expressions: {normal: manifest.expressions.normal}};
  const variants = verifiedGroups({version: 1, logicalWidth: 1024, tiers: [{
    skin: 'default', group: 'rig', packWidth: 2048, bytes: 1, manifest: 'rig.json',
    sha256: '0'.repeat(64), source: 'restored', assetRevision: 'r1',
  }]}, '/hd', new Map([['rig.json', hd]]), 'default', 192 << 20);
  const engine = new StageEngine({manifest, variants, baseUrl: '/sprites'});
  await engine.setExpression('normal');
  engine['cssWidth'] = 1500;
  engine['checkTiers'](0);
  const path = '/hd/default/rig/2048/r1/sprites/normal/body.webp';
  const gate = pixiMock.deferLoad(path);
  engine['checkTiers'](2000);
  await gate.requested;
  await engine['refreshMouth']();
  expect(engine['unit']).toBeCloseTo(1024 / 960);
  expect(engine['mouth'].texture).toEqual({path: '/sprites/sprites/normal/mouthClosed.webp'});
  gate.resolve();
  await vi.advanceTimersByTimeAsync(0);
  expect(engine['unit']).toBe(.5);
  expect(engine['body'].texture).toEqual({path});
  engine.setLowPower(true);
  engine['checkTiers'](2300);
  await vi.advanceTimersByTimeAsync(0);
  expect(engine['unit']).toBeCloseTo(1024 / 960);
  expect(Assets.unload).toHaveBeenCalledWith(path);
  await engine.destroy();
});

it('眼口图层缺失时保留当前静态贴图', async () => {
  const engine = new StageEngine({manifest: baseManifest, baseUrl: '/sprites'});
  await engine.setExpression('normal');
  const head = engine['head'].texture;
  const mouth = engine['mouth'].texture;
  const prefix = '/sprites/sprites/normal/';
  pixiMock.failPaths.add(prefix + 'headClosed.webp');
  pixiMock.failPaths.add(prefix + 'mouthOpen.webp');
  await engine['setEye']('closed');
  engine['mouthState'] = 'open';
  await engine['refreshMouth']();
  expect(engine['head'].texture).toBe(head);
  expect(engine['mouth'].texture).toBe(mouth);
  expect(engine['body'].visible).toBe(true);
  await engine.destroy();
});

describe('fullFrame 整帧独立覆盖与首帧静图回退', () => {
  it('enterFade 阶段即隐藏静态底层与 gaze，stopClip 保持首帧覆盖，setExpression / driveMouth / 新 playClip / destroy 正确清理', async () => {
    const manifest = structuredClone(baseManifest);
    manifest.clips = {
      window_idle: makeFakeClip({
        frames: Array.from({ length: 12 }, (_, i) => `clips/window_idle/f${String(i).padStart(2, '0')}.webp`),
        fps: 8,
        loop: true,
        packWidth: 960,
        from: { expression: 'normal' },
        to: undefined,
        suppress: ['mouth', 'blink', 'breath'],
        interruptOnSpeech: true,
        enterFadeMs: 100,
        exitFadeMs: 160,
        cooldownMs: 0,
        source: 'generated',
        fullFrame: true,
        durationMs: 1500,
      }),
      hair_tidy: makeFakeClip({
        frames: Array.from({ length: 10 }, (_, i) => `clips/hair_tidy/f${String(i).padStart(2, '0')}.webp`),
        fps: 8,
        loop: true,
        packWidth: 960,
        from: { expression: 'normal' },
        to: undefined,
        suppress: ['mouth', 'blink', 'breath'],
        interruptOnSpeech: true,
        enterFadeMs: 100,
        exitFadeMs: 160,
        cooldownMs: 0,
        source: 'generated',
        fullFrame: true,
        durationMs: 1250,
      }),
    };

    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    await engine.setExpression('normal');
    await engine.setGaze('left');
    expect(engine['gazeContainer'].visible).toBe(true);

    const events: Array<[string | null, string]> = [];
    engine.onClipChange((id, reason) => events.push([id, reason]));
    const onComplete = vi.fn();

    // 1. enterFade 阶段（alpha=0 → 0.5）底层 underlay/body/face 与 gaze 立即隐藏
    expect(await engine.playClip('window_idle', { onComplete })).toBe(true);
    expect(engine['activeClip']?.phase).toBe('entering');
    expect(engine['clipSprite'].alpha).toBe(0);
    expect(engine['underlay'].visible).toBe(false);
    expect(engine['body'].visible).toBe(false);
    expect(engine['face'].visible).toBe(false);
    expect(engine['gazeContainer'].visible).toBe(false);

    engine['onTick'](50);
    expect(engine['clipSprite'].alpha).toBeCloseTo(0.5, 4);
    expect(engine['body'].visible).toBe(false);
    expect(engine['face'].visible).toBe(false);

    // 进入 playing 并推进多帧：frame 0 始终留在 loadedFrames
    engine['onTick'](50);
    for (let i = 0; i < 6; i++) {
      engine['onTick'](125);
      await flushMicrotasks();
    }
    expect(engine['activeClip']?.loadedFrames.has(0)).toBe(true);
    expect(engine['activeClip']?.currentFrameIdx).toBeGreaterThan(0);

    // 2. stopClip 保持首帧静图覆盖，不暴露旧静态 rig，不卸载 f00 但释放其他帧
    vi.mocked(Assets.unload).mockClear();
    engine.stopClip();
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine.currentClip).toBeNull();
    expect(onComplete).toHaveBeenCalledWith('stopped');
    expect(events.at(-1)).toEqual([null, 'stopped']);
    expect(engine['clipContainer'].visible).toBe(true);
    expect(engine['clipSprite'].texture).toBe(pixiMock.texFor('/sprites/clips/window_idle/f00.webp'));
    expect(engine['clipSprite'].alpha).toBe(1);
    expect(engine['underlay'].visible).toBe(false);
    expect(engine['body'].visible).toBe(false);
    expect(engine['face'].visible).toBe(false);
    expect(engine['gazeContainer'].visible).toBe(false);
    const unloadedAfterStop = vi.mocked(Assets.unload).mock.calls.map(([p]) => String(p));
    expect(unloadedAfterStop).not.toContain('/sprites/clips/window_idle/f00.webp');

    // 保持首帧期间：tryIdlePose 不切旧 pose，setGaze 不露出底层或 gaze
    await engine['tryIdlePose']('rotate');
    expect(engine.currentPose).toBeNull();
    await engine.setGaze('right');
    expect(engine['gazeContainer'].visible).toBe(false);
    expect(engine['body'].visible).toBe(false);
    await engine.setGaze(null);
    expect(engine['body'].visible).toBe(false);

    // 3. 新 playClip 加载期间旧首帧保持可见，提交时释放旧首帧并切到新片段
    const deferredHair = pixiMock.deferLoad('/sprites/clips/hair_tidy/f00.webp');
    const playHair = engine.playClip('hair_tidy', { loop: false });
    await deferredHair.requested;
    expect(engine['clipContainer'].visible).toBe(true);
    expect(engine['clipSprite'].texture).toBe(pixiMock.texFor('/sprites/clips/window_idle/f00.webp'));
    expect(engine['body'].visible).toBe(false);

    vi.mocked(Assets.unload).mockClear();
    deferredHair.resolve();
    expect(await playHair).toBe(true);
    expect(vi.mocked(Assets.unload)).toHaveBeenCalledWith('/sprites/clips/window_idle/f00.webp');
    expect(engine['clipSprite'].texture).toBe(pixiMock.texFor('/sprites/clips/hair_tidy/f00.webp'));

    // 自然播完单周期（loop: false）：直接保持 hair_tidy 首帧静图，不暴露旧 rig
    engine['onTick'](100); // finish entering
    for (let i = 0; i < 11; i++) {
      engine['onTick'](125);
      await flushMicrotasks();
    }
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine['clipContainer'].visible).toBe(true);
    expect(engine['clipSprite'].texture).toBe(pixiMock.texFor('/sprites/clips/hair_tidy/f00.webp'));
    expect(engine['body'].visible).toBe(false);

    // 4. setExpression 清理 held frame 并恢复静态底层立绘
    vi.mocked(Assets.unload).mockClear();
    await engine.setExpression('happy');
    expect(engine['clipContainer'].visible).toBe(false);
    expect(engine['body'].visible).toBe(true);
    expect(engine['face'].visible).toBe(true);
    expect(engine['underlay'].visible).toBe(true);
    expect(engine.currentExpression).toBe('happy');
    expect(vi.mocked(Assets.unload)).toHaveBeenCalledWith('/sprites/clips/hair_tidy/f00.webp');

    // 5. 开口说话（driveMouth）直接打断 fullFrame 并恢复底层用于实时口型（不保持首帧）
    expect(await engine.playClip('window_idle')).toBe(true);
    engine.driveMouth(0.6);
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine['clipContainer'].visible).toBe(false);
    expect(engine['body'].visible).toBe(true);
    expect(engine['mouthState']).toBe('open');
    engine.closeMouth();

    // 6. 缺帧加载错误同样回退首帧覆盖，且 destroy 释放 held 纹理
    for (let i = 1; i < 10; i++) {
      pixiMock.failPaths.add(`/sprites/clips/hair_tidy/f${String(i).padStart(2, '0')}.webp`);
    }
    expect(await engine.playClip('hair_tidy', { enterFadeMs: 0 })).toBe(true);
    for (let i = 0; i < 6; i++) {
      engine['onTick'](125);
      await flushMicrotasks();
    }
    expect(engine.isPlayingClip()).toBe(false);
    expect(engine['clipContainer'].visible).toBe(true);
    expect(engine['clipSprite'].texture).toBe(pixiMock.texFor('/sprites/clips/hair_tidy/f00.webp'));
    expect(engine['body'].visible).toBe(false);

    vi.mocked(Assets.unload).mockClear();
    await engine.destroy();
    expect(vi.mocked(Assets.unload)).toHaveBeenCalledWith('/sprites/clips/hair_tidy/f00.webp');
  });

  it('resumed fullFrame 续播先加载并保留 f00，stopClip 永远回退首帧；表达式中断/低功耗切档在加载期间保持整帧覆盖', async () => {
    vi.useFakeTimers();
    const manifest = structuredClone(baseManifest);
    manifest.clips = {
      window_idle: makeFakeClip({
        frames: Array.from({ length: 12 }, (_, i) => `clips/window_idle/f${String(i).padStart(2, '0')}.webp`),
        fps: 8,
        loop: true,
        packWidth: 960,
        from: { expression: 'normal' },
        to: undefined,
        suppress: ['mouth', 'blink', 'breath'],
        interruptOnSpeech: true,
        enterFadeMs: 100,
        exitFadeMs: 160,
        cooldownMs: 0,
        source: 'generated',
        fullFrame: true,
        durationMs: 1500,
      }),
    };
    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    await engine.setExpression('normal');

    // 750ms -> step=6，续播帧为 f06；必须同时把 f00 也加载好再提交
    const d6 = pixiMock.deferLoad('/sprites/clips/window_idle/f06.webp');
    const d0 = pixiMock.deferLoad('/sprites/clips/window_idle/f00.webp');
    const playing = engine.playClip('window_idle', { elapsedMs: 750 });
    await d6.requested;
    await d0.requested;
    expect(engine.isPlayingClip()).toBe(false);
    d6.resolve();
    await flushMicrotasks();
    expect(engine.isPlayingClip()).toBe(false);
    d0.resolve();
    expect(await playing).toBe(true);
    expect(engine['activeClip']?.loadedFrames.has(0)).toBe(true);
    expect(engine['activeClip']?.loadedFrames.has(6)).toBe(true);
    engine.stopClip();
    expect(engine['clipSprite'].texture).toBe(pixiMock.texFor('/sprites/clips/window_idle/f00.webp'));
    expect(engine['body'].visible).toBe(false);

    // 低功耗/内部 resolution refresh：preserveFullFrame 时保持首帧覆盖，不露出旧 rig
    await engine['setExpression']('normal', undefined, true, true);
    expect(engine['clipContainer'].visible).toBe(true);
    expect(engine['clipSprite'].texture).toBe(pixiMock.texFor('/sprites/clips/window_idle/f00.webp'));
    expect(engine['body'].visible).toBe(false);

    // 新表达式加载期间继续覆盖旧 rig；替换纹理提交后才清掉 held 并恢复底层
    const happyBody = pixiMock.deferLoad('/sprites/sprites/happy/body.webp');
    const setHappy = engine.setExpression('happy');
    await happyBody.requested;
    expect(engine['clipContainer'].visible).toBe(true);
    expect(engine['clipSprite'].texture).toBe(pixiMock.texFor('/sprites/clips/window_idle/f00.webp'));
    expect(engine['body'].visible).toBe(false);
    happyBody.resolve();
    await setHappy;
    expect(engine.currentExpression).toBe('happy');
    expect(engine['clipContainer'].visible).toBe(false);
    expect(engine['body'].visible).toBe(true);

    // 保持首帧后再释放，自动姿态轮换能恢复（不会永久停在 held）
    expect(await engine.playClip('window_idle')).toBe(true);
    engine.stopClip();
    expect(engine['heldClipFrame']).not.toBeNull();
    engine.driveMouth(0.6);
    engine.closeMouth();
    expect(engine['heldClipFrame']).toBeNull();
    engine.resetIdleTimer();
    vi.advanceTimersByTime(51_000);
    await flushMicrotasks();
    expect(engine.currentPose).not.toBeNull();

    await engine.destroy();
  });
});
