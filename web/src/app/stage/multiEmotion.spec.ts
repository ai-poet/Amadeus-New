import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Assets } from 'pixi8';
import type { Emotion } from '@/app/services/websocket/types';
import { stageBus } from './bus';
import { loadSpriteManifest, normalizeSpriteManifest } from './manifest';
import { ENTRY_EXPRESSIONS, resetEntryMemory, StageEngine } from './StageEngine';
import type { SpriteManifest } from './types';

vi.mock('pixi8', () => {
  const EMPTY = { empty: true };
  return {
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
      texture: unknown = EMPTY;
    },
    Texture: { EMPTY },
    Assets: {
      load: vi.fn(async (path: string) => ({ path })),
      unload: vi.fn(async () => {}),
    },
  };
});

const baseManifest: SpriteManifest = JSON.parse(
  readFileSync(new URL('../../../public/sprites/manifest.json', import.meta.url), 'utf8'),
);

function buildVariantManifest(): SpriteManifest {
  const m = structuredClone(baseManifest);
  m.expressions.happy_b = {
    supportsBlink: true,
    underlay: 'underlay.webp',
    rig: {
      body: 'body.webp',
      headOpen: 'headOpen.webp',
      headClosed: 'headClosed.webp',
      mouthClosed: 'mouthClosed.webp',
      mouthSmall: 'mouthSmall.webp',
      mouthOpen: 'mouthOpen.webp',
    },
    poses: {},
  };
  m.expressions.happy_c = structuredClone(m.expressions.happy_b);
  m.emotionMap.happy = ['happy', 'happy_b', 'happy_c'];
  return m;
}

beforeEach(() => {
  vi.mocked(Assets.load).mockImplementation((async (path: unknown) => ({ path })) as typeof Assets.load);
  vi.mocked(Assets.load).mockClear();
  vi.mocked(Assets.unload).mockClear();
  resetEntryMemory();
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  stageBus.detach();
});

describe('多表情随机（模块一验收 A1–A10）', () => {
  it('A1/A2：固定种子序列可复现；候选 ≥2 时多次触发覆盖全部候选且相邻两次不重复', async () => {
    const manifest = buildVariantManifest();

    const runSequence = async (seed: number, rounds: number) => {
      const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
      engine.setRandomSeed(seed);
      const picks: string[] = [];
      for (let i = 0; i < rounds; i++) {
        await engine.applyEmotion('sad');
        await engine.applyEmotion('happy');
        picks.push(engine.currentExpression);
      }
      await engine.destroy();
      return picks;
    };

    const seq1 = await runSequence(20261223, 36);
    const seq2 = await runSequence(20261223, 36);
    // A1: 同种子完全可复现
    expect(seq1).toEqual(seq2);
    // A2: 3 个候选全部出现过，且相邻两次不同（不放回）
    expect(new Set(seq1)).toEqual(new Set(['happy', 'happy_b', 'happy_c']));
    for (let i = 1; i < seq1.length; i++) {
      expect(seq1[i]).not.toBe(seq1[i - 1]);
    }
  });

  it('A3/A4：当前表情已在目标情绪候选组里时保持当前不重掷；情绪变化后切到新情绪候选', async () => {
    const manifest = buildVariantManifest();
    const engine = new StageEngine({ manifest, baseUrl: '/sprites', random: () => 0.4 });

    await engine.applyEmotion('happy');
    const first = engine.currentExpression;
    expect(['happy', 'happy_b', 'happy_c']).toContain(first);

    const loadsBefore = vi.mocked(Assets.load).mock.calls.length;
    // 同情绪再次触发：当前表情已在候选内 → 短路保持当前，不重掷、不重载贴图
    await engine.applyEmotion('happy');
    expect(engine.currentExpression).toBe(first);
    expect(vi.mocked(Assets.load).mock.calls.length).toBe(loadsBefore);

    // 情绪切换：立即切到新情绪的候选表情
    await engine.applyEmotion('sad');
    expect(engine.currentExpression).toBe('sad');

    await engine.destroy();
  });

  it('A5/A7：候选为 1 与现状一致；无 poses 的新变体不摆 pose、不报错', async () => {
    vi.useFakeTimers();
    const manifest = buildVariantManifest();
    manifest.emotionMap.happy = ['happy_b'];
    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });

    await engine.applyEmotion('happy');
    expect(engine.currentExpression).toBe('happy_b');
    expect(engine.currentPose).toBeNull();

    // 推进定时触发 scheduleIdlePose / tryIdlePose，无 pose 池自然保持 null 且不抛错
    await vi.advanceTimersByTimeAsync(2000);
    expect(engine.currentExpression).toBe('happy_b');
    expect(engine.currentPose).toBeNull();

    await engine.destroy();
  });

  it('A6：候选为空、expression 缺失或贴图加载失败时回退 fallback，不抛错白屏', async () => {
    const manifest = structuredClone(baseManifest);
    manifest.emotionMap.happy = [];
    manifest.emotionMap.sad = ['missing_expr_only'];
    manifest.expressions.broken_expr = structuredClone(manifest.expressions.normal);
    manifest.expressions.broken_expr.poses = {};
    manifest.emotionMap.thinking = ['broken_expr'];

    vi.mocked(Assets.load).mockImplementation((async (path: unknown) => {
      if (String(path).includes('/broken_expr/')) {
        throw new Error('404 Not Found');
      }
      return { path };
    }) as typeof Assets.load);

    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    await engine.setExpression('normal');

    // 1. 候选数组为空 → fallback
    await engine.applyEmotion('happy');
    expect(engine.currentExpression).toBe(manifest.fallback.expression);

    // 2. 候选指向不存在的 expression → fallback
    await engine.setExpression('normal');
    await engine.applyEmotion('sad');
    expect(engine.currentExpression).toBe(manifest.fallback.expression);

    // 3. setExpression 直接传不存在的名字 → fallback
    await engine.setExpression('nonexistent_expr');
    expect(engine.currentExpression).toBe(manifest.fallback.expression);

    // 4. 贴图 fetch 失败（缺文件 404）→ 回退 fallback 且不抛未捕获异常
    await engine.setExpression('normal');
    await engine.applyEmotion('thinking');
    expect(engine.currentExpression).toBe(manifest.fallback.expression);

    await engine.destroy();
  });

  it('A8：开场随机 pickEntryLook 行为不变（从 ENTRY_EXPRESSIONS 抽且不连续重复）', async () => {
    const manifest = buildVariantManifest();
    const e1 = new StageEngine({ manifest, baseUrl: '/sprites', random: () => 0 });
    const look1 = e1['pickEntryLook']();
    expect(ENTRY_EXPRESSIONS).toContain(look1.expression);

    const e2 = new StageEngine({ manifest, baseUrl: '/sprites', random: () => 0 });
    const look2 = e2['pickEntryLook']();
    expect(ENTRY_EXPRESSIONS).toContain(look2.expression);
    expect(`${look2.expression}#${look2.pose}`).not.toBe(`${look1.expression}#${look1.pose}`);

    await e1.destroy();
    await e2.destroy();
  });

  it('A9：旧 manifest（emotionMap 为 string 或混写 string/string[]）经 loadSpriteManifest 归一后可正常驱动引擎', async () => {
    const legacyRaw = {
      ...structuredClone(baseManifest),
      emotionMap: {
        neutral: 'eyes_closed',
        happy: ['happy', 'winking'],
        sad: 'sad',
      },
    };
    const fetchMock = vi.fn(async () => ({
      ok: true,
      status: 200,
      json: async () => legacyRaw,
    }));
    vi.stubGlobal('fetch', fetchMock);

    const normalized = await loadSpriteManifest('default');
    expect(normalized.emotionMap.neutral).toEqual(['eyes_closed']);
    expect(normalized.emotionMap.happy).toEqual(['happy', 'winking']);
    expect(normalized.emotionMap.sad).toEqual(['sad']);
    expect(normalized.baseUrl).toBe('/sprites');

    // 纯 normalizeSpriteManifest 也能清理空项
    const cleaned = normalizeSpriteManifest({
      ...legacyRaw,
      emotionMap: { happy: ['happy', '', '  '], sad: 'sad' },
    });
    expect(cleaned.emotionMap.happy).toEqual(['happy']);
    expect(cleaned.emotionMap.sad).toEqual(['sad']);

    // 旧 string manifest 直接传给 StageEngine 也能兼容工作
    const engine = new StageEngine({
      manifest: legacyRaw as unknown as SpriteManifest,
      baseUrl: '/sprites',
    });
    await engine.applyEmotion('sad');
    expect(engine.currentExpression).toBe('sad');
    await engine.applyEmotion('unknown_one' as Emotion);
    expect(engine.currentExpression).toBe('eyes_closed');
    await engine.destroy();
  });

  it('A10：dev debug hook（__amadeusDebug）支持 dump emotionMap、setSeed 与 setForcedExpression', async () => {
    const manifest = buildVariantManifest();
    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    stageBus.attach(engine);

    const dbg = (globalThis as {
      __amadeusDebug?: {
        emotionMap: () => Record<string, string[]>;
        setSeed: (s: number | null) => void;
        setForcedExpression: (e: string | null) => void;
        currentExpression: () => string;
      };
    }).__amadeusDebug;

    expect(dbg).toBeDefined();
    expect(dbg!.emotionMap().happy).toEqual(['happy', 'happy_b', 'happy_c']);

    dbg!.setForcedExpression('winking');
    await engine.applyEmotion('sad');
    expect(dbg!.currentExpression()).toBe('winking');

    dbg!.setForcedExpression(null);
    await engine.applyEmotion('sad');
    expect(dbg!.currentExpression()).toBe('sad');

    stageBus.detach(engine);
    expect((globalThis as { __amadeusDebug?: unknown }).__amadeusDebug).toBeUndefined();
    await engine.destroy();
  });
});
