import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Assets } from 'pixi8';
import { syncStageState } from '@/app/platform/nsgo';
import { createStageSyncBridge } from '@/app/platform/nsgoDesktopBridge';
import { classifyGazeX, createGazeController } from './gaze';
import { normalizeSpriteManifest } from './manifest';
import { resetEntryMemory, StageEngine } from './StageEngine';
import type { ClipEntry, SpriteManifest } from './types';
import {
  checkManifestFile,
  MAX_CLIP_BYTES,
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

    expect(Object.keys(def.clips ?? {}).sort()).toEqual(['pet_react', 'wake_up']);
    expect(def.gaze).toEqual({ left: 'gaze/left.webp', center: 'gaze/center.webp', right: 'gaze/right.webp', packWidth: 768 });
    expect(xmas.clips).toEqual({});
    expect(xmas.gaze).toBeUndefined();

    const spritesRoot = fileURLToPath(new URL('../../../public/sprites', import.meta.url));
    const checkRes = checkManifestFile(path.join(spritesRoot, 'manifest.json'));
    expect(checkRes.ok, checkRes.errors.join('\n')).toBe(true);
    expect(checkRes.stats.clips).toBe(2);

    for (const [clipId, expectedFrom, expectedTo] of [
      ['wake_up', 'eyes_closed', 'normal'],
      ['pet_react', 'normal', 'happy'],
    ] as const) {
      const clip = def.clips?.[clipId];
      expect(clip).toBeDefined();
      expect(clip?.kind).toBe('frames');
      expect(clip?.fps).toBe(12);
      expect(clip?.loop).toBe(false);
      expect(clip?.packWidth).toBe(512);
      expect(clip?.from?.expression).toBe(expectedFrom);
      expect(clip?.to?.expression).toBe(expectedTo);
      expect(clip?.cooldownMs).toBe(20000);
      expect(clip?.frames).toHaveLength(24);

      let totalBytes = 0;
      for (const rel of clip?.frames ?? []) {
        expect(rel.startsWith(`clips/${clipId}/`)).toBe(true);
        const abs = path.join(spritesRoot, rel);
        expect(existsSync(abs), `缺少帧文件: ${rel}`).toBe(true);
        const buf = readFileSync(abs);
        totalBytes += buf.length;
        expect(readWebpDimensions(buf)).toMatchObject({ width: 512, height: 512 });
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
    expect(readWebpDimensions(realBody)?.width).toBe(768);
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

  it('拦截缺帧、帧数 <8、总体积 >0.8MB、packWidth 不一致与 gaze 缺失', () => {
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

    // 2. 总体积 > 0.8MB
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
    expect(r2.errors.some((e) => e.includes('超过上限 0.8MB'))).toBe(true);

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

    // 4. gaze 文件缺失
    const missingGaze = createTempSkin((_dir, m) => {
      m.gaze = { left: 'clips/gaze/missing.webp' };
    });
    const r4 = checkManifestFile(missingGaze.manifestPath);
    expect(r4.ok).toBe(false);
    expect(r4.errors.some((e) => e.includes('gaze.left: 文件不存在'))).toBe(true);
  });
});
