import { existsSync, readFileSync } from 'node:fs';
import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Assets } from 'pixi8';
import type { Emotion } from '@/app/services/websocket/types';
import { skinApi } from '@/app/api/skin';
import { useAmSkinStore } from '@/app/stores/skin';
import { CHRISTMAS_SPRITES_BASE, loadSpriteManifest, SPRITES_BASE, spritesBase } from './manifest';
import { EMOTION_POSE_POOL, ENTRY_EXPRESSIONS, posePoolFor, resetEntryMemory, StageEngine } from './StageEngine';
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

const defaultManifest: SpriteManifest = JSON.parse(
  readFileSync(new URL('../../../public/sprites/manifest.json', import.meta.url), 'utf8'),
);
const christmasManifest: SpriteManifest = JSON.parse(
  readFileSync(new URL('../../../public/sprites/christmas/manifest.json', import.meta.url), 'utf8'),
);

function loadedPaths(): string[] {
  return vi.mocked(Assets.load).mock.calls.map(([p]) => String(p));
}

beforeEach(() => {
  setActivePinia(createPinia());
  vi.mocked(Assets.load).mockImplementation((async (path: unknown) => ({ path })) as typeof Assets.load);
  vi.mocked(Assets.load).mockClear();
  vi.mocked(Assets.unload).mockClear();
  resetEntryMemory();
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('圣诞皮肤包与双 manifest 回退（模块二验收 B1–B8）', () => {
  it('B1：圣诞皮肤包结构完整（manifest + xmas_normal 7 层 + desk-night 背景）且引擎按圣诞 baseUrl 加载', async () => {
    expect(spritesBase('default')).toBe(SPRITES_BASE);
    expect(spritesBase('christmas')).toBe(CHRISTMAS_SPRITES_BASE);

    const xmasDir = new URL('../../../public/sprites/christmas/', import.meta.url);
    expect(existsSync(new URL('manifest.json', xmasDir))).toBe(true);
    expect(existsSync(new URL('backgrounds/desk-night.webp', xmasDir))).toBe(true);
    for (const file of [
      'body.webp',
      'headOpen.webp',
      'headClosed.webp',
      'mouthClosed.webp',
      'mouthSmall.webp',
      'mouthOpen.webp',
      'underlay.webp',
    ]) {
      expect(existsSync(new URL(`sprites/xmas_normal/${file}`, xmasDir)), file).toBe(true);
    }

    const engine = new StageEngine({
      baseUrl: CHRISTMAS_SPRITES_BASE,
      manifest: christmasManifest,
      defaultManifest,
      defaultBaseUrl: SPRITES_BASE,
    });

    await engine.applyEmotion('neutral');
    expect(engine.currentExpression).toBe('xmas_normal');
    const paths = loadedPaths();
    expect(paths).toContain('/sprites/christmas/sprites/xmas_normal/body.webp');
    expect(paths).toContain('/sprites/christmas/sprites/xmas_normal/headOpen.webp');
    expect(paths).toContain('/sprites/christmas/sprites/xmas_normal/mouthClosed.webp');
    expect(paths).toContain('/sprites/christmas/sprites/xmas_normal/underlay.webp');

    const img = { src: '' } as HTMLImageElement;
    engine.setScene('desk', 'night', img);
    expect(img.src).toBe('/sprites/christmas/backgrounds/desk-night.webp');

    await engine.destroy();
  });

  it('B3：圣诞包缺失的 emotion、动作与背景必须回退到 defaultManifest 并使用 defaultBaseUrl 加载', async () => {
    // 17 表情的圣诞包已覆盖全部 emotion，这里模拟「圣诞包缺失某个 emotion」：去掉 winking 映射
    const xmasPartial = structuredClone(christmasManifest);
    delete (xmasPartial.emotionMap as Record<string, string[]>).winking;
    // 圣诞包的 motionMap 已全部指向 xmas_* 自有 pose；这里去掉 wave，模拟「圣诞包未配置该动作」→ 整条走 default
    delete xmasPartial.motionMap.wave;
    const engine = new StageEngine({
      baseUrl: CHRISTMAS_SPRITES_BASE,
      manifest: xmasPartial,
      defaultManifest,
      defaultBaseUrl: SPRITES_BASE,
    });

    // 1. 情绪回退：winking 不在 christmas manifest（默认包映射到 winking）→ 使用 default 包的 winking，贴图走 /sprites/sprites/winking/*
    await engine.applyEmotion('winking');
    expect(engine.currentExpression).toBe('winking');
    const happyPaths = loadedPaths();
    expect(happyPaths).toContain('/sprites/sprites/winking/body.webp');
    expect(happyPaths).toContain('/sprites/sprites/winking/headOpen.webp');
    expect(happyPaths.some((p) => p.startsWith('/sprites/christmas/sprites/winking/'))).toBe(false);

    // 2. 动作与口型偏移回退：圣诞包没有 wave 动作条目 → 用 default 包的 wave（happy + pose-wave），贴图走 /sprites/sprites/happy/*
    vi.mocked(Assets.load).mockClear();
    await engine.playMotion('wave');
    expect(engine.currentExpression).toBe('happy');
    expect(engine.currentPose).toBe('pose-wave');
    expect(loadedPaths()).toContain('/sprites/sprites/happy/pose-wave-full.webp');
    expect(loadedPaths().some((p) => p.includes('/sprites/christmas/sprites/'))).toBe(false);

    // 3. 切回圣诞已有的 neutral → 重新从 /sprites/christmas 加载 xmas_normal
    vi.mocked(Assets.load).mockClear();
    await engine.applyEmotion('neutral');
    expect(engine.currentExpression).toBe('xmas_normal');
    expect(loadedPaths()).toContain('/sprites/christmas/sprites/xmas_normal/body.webp');

    // 4. 背景回退：圣诞包已有 lounge/night（圣诞版休息角）与 desk/night → 走 /sprites/christmas/backgrounds/*；
    //    desk/noon 在圣诞包缺失 → 回退 /sprites/backgrounds/desk-noon.webp
    const img = { src: '' } as HTMLImageElement;
    engine.setScene('lounge', 'night', img);
    expect(img.src).toBe('/sprites/christmas/backgrounds/lounge-night.webp');
    engine.setScene('desk', 'noon', img);
    expect(img.src).toBe('/sprites/backgrounds/desk-noon.webp');
    engine.setScene('lounge', 'noon', img);
    expect(img.src).toBe('/sprites/backgrounds/lounge-noon.webp');

    await engine.destroy();
  });

  it('圣诞皮肤缺失新 idle 片段时只在本皮肤内放弃，不回退默认皮肤素材', async () => {
    const engine = new StageEngine({
      baseUrl: CHRISTMAS_SPRITES_BASE,
      manifest: christmasManifest,
      defaultManifest,
      defaultBaseUrl: SPRITES_BASE,
    });
    await engine.setExpression('xmas_normal');
    vi.mocked(Assets.load).mockClear();
    expect(await engine.playClip('idle_window')).toBe(false);
    expect(await engine.playClip('idle_hair')).toBe(false);
    expect(await engine.playClip('window_idle')).toBe(false);
    expect(await engine.playClip('hair_tidy')).toBe(false);
    expect(await engine.playClip('hair_tuck')).toBe(false);
    expect(loadedPaths().some((p) => p.startsWith('/sprites/sprites/') || p.startsWith('/sprites/clips/'))).toBe(false);
    expect(loadedPaths()).toEqual([]);
    await engine.destroy();
  });

  it('B8：圣诞包内同样支持多表情候选随机且贴图走圣诞 baseUrl', async () => {
    const xmasMulti = structuredClone(christmasManifest);
    xmasMulti.expressions.xmas_happy_a = structuredClone(xmasMulti.expressions.xmas_normal);
    xmasMulti.expressions.xmas_happy_b = structuredClone(xmasMulti.expressions.xmas_normal);
    xmasMulti.emotionMap.happy = ['xmas_happy_a', 'xmas_happy_b'];

    const engine = new StageEngine({
      baseUrl: CHRISTMAS_SPRITES_BASE,
      manifest: xmasMulti,
      defaultManifest,
      defaultBaseUrl: SPRITES_BASE,
    });
    engine.setRandomSeed(7);

    const picked: string[] = [];
    for (let i = 0; i < 6; i++) {
      await engine.applyEmotion('neutral');
      await engine.applyEmotion('happy');
      picked.push(engine.currentExpression);
    }
    expect(new Set(picked)).toEqual(new Set(['xmas_happy_a', 'xmas_happy_b']));
    expect(loadedPaths().some((p) => p.startsWith('/sprites/christmas/sprites/xmas_happy_'))).toBe(true);

    await engine.destroy();
  });

  it('姿态池按皮肤前缀解析：xmas_<expr> 沿用 default 同名表情的池（逐个剥前缀），未知名字返回空', () => {
    expect(posePoolFor('normal')).toEqual(EMOTION_POSE_POOL.normal);
    expect(posePoolFor('xmas_normal')).toEqual(EMOTION_POSE_POOL.normal);
    expect(posePoolFor('xmas_sided_eyes_closed')).toEqual(EMOTION_POSE_POOL.sided_eyes_closed);
    expect(posePoolFor('xmas_side')).toEqual(EMOTION_POSE_POOL.side);
    expect(posePoolFor('xmas_singing')).toEqual([]);
    expect(posePoolFor('normal_b')).toEqual([]);
    expect(posePoolFor('xmas_unknown')).toEqual([]);
  });

  it('圣诞包自带 pose 与 motionMap：动作与开场姿态都走圣诞 baseUrl，不再回退 default 包', async () => {
    // 开场角色（ENTRY_EXPRESSIONS）是 default 包的小写名字，对应圣诞包的 xmas_* 表情；
    // 只保留圣诞包里确实有 pose 池的那些 → mount 后到达闲置姿态点必摆出圣诞自己的姿势整帧
    const entryNames = ENTRY_EXPRESSIONS
      .map((expr) => `xmas_${expr}`)
      .filter((expr) => Boolean(christmasManifest.expressions[expr]?.poses
        && Object.keys(christmasManifest.expressions[expr].poses).length));
    expect(entryNames.length).toBeGreaterThan(0);
    const entryManifest = structuredClone(christmasManifest);
    entryManifest.emotionMap = Object.fromEntries(entryNames.map((expr) => [expr, [expr]])) as typeof entryManifest.emotionMap;

    vi.useFakeTimers();
    const engine = new StageEngine({
      baseUrl: CHRISTMAS_SPRITES_BASE,
      manifest: entryManifest,
      defaultManifest,
      defaultBaseUrl: SPRITES_BASE,
    });
    await engine.mount({ parentElement: null } as unknown as HTMLCanvasElement);
    expect(engine.currentExpression).toMatch(/^xmas_/);
    expect(engine.currentPose).toBeNull();
    // 推进到闲置姿态定时器（800ms）触发之后
    await vi.advanceTimersByTimeAsync(900);
    expect(engine.currentExpression).toMatch(/^xmas_/);
    expect(engine.currentPose ?? '').toMatch(/^pose-/);
    expect(loadedPaths()).toContain(`/sprites/christmas/sprites/${engine.currentExpression}/${engine.currentPose}-full.webp`);
    expect(loadedPaths().some((p) => p.startsWith('/sprites/sprites/'))).toBe(false);
    await engine.destroy();
    vi.useRealTimers();
    resetEntryMemory();

    // motionMap：圣诞包每条动作都落到自己的 xmas_* 表情 + 姿势（先离开 idle 保护期），贴图全部走 /sprites/christmas
    vi.useFakeTimers();
    const dense = new StageEngine({
      baseUrl: CHRISTMAS_SPRITES_BASE,
      manifest: christmasManifest,
      defaultManifest,
      defaultBaseUrl: SPRITES_BASE,
    });
    await dense.setExpression('xmas_normal');
    vi.mocked(Assets.load).mockClear();
    const msg = await dense.playMotion('wave');
    expect(dense.currentExpression).toBe('xmas_happy');
    expect(dense.currentPose).toBe('pose-wave');
    expect(msg).toContain('pose-wave');
    expect(loadedPaths()).toContain('/sprites/christmas/sprites/xmas_happy/pose-wave-full.webp');
    expect(loadedPaths().some((p) => p.startsWith('/sprites/sprites/'))).toBe(false);
    await dense.destroy();
    vi.useRealTimers();
  });

  it('圣诞 manifest 覆盖全部 21 个 emotion 且每个情绪都落到 xmas_* 表情（neutral → xmas_normal 不再闭眼）', async () => {
    for (const emo of Object.keys(defaultManifest.emotionMap)) {
      expect(christmasManifest.emotionMap[emo as Emotion], emo).toBeDefined();
      // 候选必须全部在圣诞 manifest 的 expressions 里（否则会回退 default 包）
      for (const expr of christmasManifest.emotionMap[emo as Emotion]) {
        expect(christmasManifest.expressions[expr], `${emo} → ${expr}`).toBeDefined();
        expect(expr, emo).toMatch(/^xmas_/);
      }
    }
    expect(christmasManifest.emotionMap.neutral).toEqual(['xmas_normal']);
    expect(christmasManifest.emotionMap['normal' as Emotion]).toEqual(['xmas_normal']);
    expect(christmasManifest.fallback.expression).toBe('xmas_normal');

    // 每个情绪都命中圣诞包里的 xmas_* 表情，贴图全部走 /sprites/christmas。
    // 每轮新建引擎：当前表情已在候选组内时引擎会短路、不重载贴图；贴图缓存跨引擎存活，
    // 所以静态清空 Assets.load 的记录，验证的仍是「每次加载都走圣诞 baseUrl」。
    const shared = { baseUrl: CHRISTMAS_SPRITES_BASE, manifest: christmasManifest, defaultManifest, defaultBaseUrl: SPRITES_BASE };
    const probe = new StageEngine(shared);
    const engines: StageEngine[] = [probe];
    for (const emo of Object.keys(defaultManifest.emotionMap) as Emotion[]) {
      const engine = new StageEngine(shared);
      engines.push(engine);
      await engine.applyEmotion(emo);
      expect(engine.currentExpression, emo).toMatch(/^xmas_/);
      await probe.applyEmotion(emo);
      expect(probe.currentExpression, emo).toBe(engine.currentExpression);
    }
    const paths = loadedPaths();
    for (const expr of new Set(Object.values(christmasManifest.emotionMap).flat())) {
      expect(paths, expr).toContain(`/sprites/christmas/sprites/${expr}/body.webp`);
    }
    expect(paths.some((p) => p.startsWith('/sprites/sprites/'))).toBe(false);
    for (const engine of engines) await engine.destroy();
  });

  it('loadSpriteManifest 在圣诞 manifest 404 时静默回落 default manifest 且带 default baseUrl；传入 version 时附带 ?v=', async () => {
    const fetchMock = vi.fn(async (url: string) => {
      if (url.startsWith('/sprites/christmas/manifest.json')) {
        return { ok: false, status: 404, json: async () => ({}) };
      }
      return { ok: true, status: 200, json: async () => defaultManifest };
    });
    vi.stubGlobal('fetch', fetchMock);

    const loaded = await loadSpriteManifest('christmas', 3);
    expect(fetchMock).toHaveBeenCalledWith('/sprites/christmas/manifest.json?v=3', { cache: 'no-cache' });
    expect(fetchMock).toHaveBeenCalledWith('/sprites/manifest.json?v=3', { cache: 'no-cache' });
    expect(loaded.baseUrl).toBe('/sprites');
    expect(loaded.expressions.happy).toBeDefined();
  });

  it('useAmSkinStore 拉取后端皮肤配置：支持 christmas / default / 异常回落 default / skinVersion 更新', async () => {
    const store = useAmSkinStore();
    expect(store.effectiveSkin).toBe('default');

    vi.spyOn(skinApi, 'config').mockResolvedValueOnce({
      current: 'christmas',
      effective: 'christmas',
      selection: null,
      startAt: '2026-12-24T00:00:00Z',
      endAt: '2026-12-26T00:00:00Z',
      skinVersion: 5,
    });
    expect(await store.load()).toBe('christmas');
    expect(store.effectiveSkin).toBe('christmas');
    expect(store.selection).toBeNull();
    expect(store.skinVersion).toBe(5);

    // 窗口外或非法值 → default
    vi.spyOn(skinApi, 'config').mockResolvedValueOnce({
      current: 'christmas',
      effective: 'invalid_skin',
      selection: null,
      startAt: null,
      endAt: null,
      skinVersion: 6,
    });
    expect(await store.load()).toBe('default');
    expect(store.effectiveSkin).toBe('default');
    expect(store.skinVersion).toBe(6);

    // 接口失败 / 404 → default
    vi.spyOn(skinApi, 'config').mockRejectedValueOnce(new Error('404'));
    expect(await store.load()).toBe('default');
    expect(store.effectiveSkin).toBe('default');
  });

  it('设置页主表情过滤与前后台刷新接入正确（不裸露 happy_b、无 variantOf、无轮询）', () => {
    const stageSettings = readFileSync(new URL('../views/tools/StageSettingsView.vue', import.meta.url), 'utf8');
    const settings = readFileSync(new URL('../views/account/SettingsView.vue', import.meta.url), 'utf8');
    const stageCanvas = readFileSync(new URL('../components/stage/StageCanvas.vue', import.meta.url), 'utf8');
    // 引擎生命周期（manifest 回退 / 建引擎）住在 useStageEngine，StageCanvas 只做 props 接线
    const stageEngine = readFileSync(new URL('../composables/useStageEngine.ts', import.meta.url), 'utf8');
    const appShell = readFileSync(new URL('../AppShell.vue', import.meta.url), 'utf8');

    expect(stageSettings).toContain('useAmSkinStore');
    expect(stageSettings).toContain('loadSpriteManifest(skin.effectiveSkin, skin.skinVersion)');
    expect(stageSettings).toContain('mainExprs');
    expect(stageSettings).not.toContain('variantOf');

    expect(settings).toContain('useAmSkinStore');
    expect(settings).toContain('loadSpriteManifest(skin.effectiveSkin, skin.skinVersion)');

    expect(stageEngine).toContain('defaultManifest');
    expect(stageEngine).toContain('defaultBaseUrl: SPRITES_BASE');
    expect(stageEngine).toContain('useAmSkinStore');
    // StageCanvas 只接线，不再自己建引擎
    expect(stageCanvas).toContain('useStageEngine(');
    expect(stageCanvas).not.toContain('useAmSkinStore');

    expect(appShell).toContain('useAmSkinStore');
    expect(appShell).toContain('visibilitychange');
    expect(appShell).not.toContain('setInterval');

    // 验证 mainExprs 逻辑不会暴露 happy_b 变体
    const withVariant = structuredClone(defaultManifest);
    withVariant.expressions.happy_b = structuredClone(withVariant.expressions.happy);
    withVariant.emotionMap.happy = ['happy', 'happy_b'];
    const mainNames = new Set(
      Object.values(withVariant.emotionMap)
        .map((list) => list[0])
        .filter(Boolean),
    );
    expect(mainNames.has('happy')).toBe(true);
    expect(mainNames.has('happy_b')).toBe(false);
    // 也确保 christmas manifest 的 normal key 可直接命中 xmas_normal
    expect(christmasManifest.emotionMap['normal' as Emotion]).toEqual(['xmas_normal']);
  });
});

describe('换肤重建引擎不得摘掉 <canvas>（点换装立绘消失回归）', () => {
  it('StageEngine.destroy 调 app.destroy(false, …) 而不是 removeView=true（否则 pixi 把 canvas 从 DOM 摘掉，下一次 mount 渲染在游离 canvas 上 → 白屏）', async () => {
    const src = readFileSync(new URL('./StageEngine.ts', import.meta.url), 'utf8');
    // 回归断言：两处 destroy 都不能传 removeView=true
    expect(src).not.toMatch(/app\??\.destroy\(\s*true/);
    expect(src).toMatch(/app\??\.destroy\(false/);
  });
});

describe('换肤重建引擎必须换一块新的 <canvas>（同一 canvas 二次 init 会卡死主线程回归）', () => {
  it('useStageEngine 每次 mountEngine 新建 canvas 元素，StageCanvas 模板里不再有静态 <canvas>（同一 canvas 二次 app.init → pixi checkMaxIfStatementsInShader 死循环）', () => {
    // 引擎生命周期（含 makeCanvas）在 useStageEngine；StageCanvas 只剩模板和 props 接线
    const src = readFileSync(new URL('../composables/useStageEngine.ts', import.meta.url), 'utf8');
    const template = readFileSync(new URL('../components/stage/StageCanvas.vue', import.meta.url), 'utf8');
    // 每次 mount 都换新 canvas
    expect(src).toContain('document.createElement(');
    expect(src).toContain('canvasEl = c');
    expect(src).toMatch(/const canvas = makeCanvas\(\)/);
    expect(src).toMatch(/await eng\.mount\(canvas\)/);
    // canvas 必须插在背景 <img> 之后（DOM 顺序=绘制顺序），否则背景盖住立绘
    expect(src).toContain('insertBefore(c, bgEl.value?.nextSibling');
    // 动态建的 canvas 拿不到 <style scoped> 的 data-v 属性 → 定位样式必须内联，否则落回文档流被 bg img 盖住（立绘发虚）
    expect(src).toContain("c.style.position = 'absolute'");
    expect(src).toContain("c.style.inset = '0'");
    expect(src).toContain("c.style.zIndex = '1'");
    // 模板里没有静态 <canvas ref="canvasEl">（那会复用同一块）
    expect(template).not.toMatch(/<canvas[^>]*ref="canvasEl"/);
    expect(template).not.toContain('canvasEl');
    expect(src).not.toContain('canvasEl.value');
  });
});

it('生产加载路径缺圣诞清单时不向默认装发请求，午景只解析本装夜景', async () => {
  const fetchMock = vi.fn(async () => ({ ok: false, status: 404 }));
  vi.stubGlobal('fetch', fetchMock);
  await expect(loadSpriteManifest('christmas', 1, true)).rejects.toThrow();
  expect(fetchMock).toHaveBeenCalledTimes(1);
  const engine = new StageEngine({ skin: 'christmas', baseUrl: CHRISTMAS_SPRITES_BASE,
    manifest: christmasManifest, defaultManifest });
  const image = { src: '' } as HTMLImageElement;
  engine.setScene('desk', 'noon', image);
  expect(image.src).toBe('/sprites/christmas/backgrounds/desk-night.webp');
  await engine.showStaticFrame('xmas_blush', 'pose-shy-clasp');
  expect(engine.currentPose).toBe('pose-shy-clasp');
  expect(loadedPaths().every(path => path.startsWith('/sprites/christmas/'))).toBe(true);
  await engine.destroy();
});

it('坐姿只用 full，静态挥手不重入 motionMap 的 wave_hello', async () => {
  const engine = new StageEngine({ skin: 'default', baseUrl: SPRITES_BASE, manifest: defaultManifest });
  const play = vi.spyOn(engine, 'playClip');
  await engine.showStaticFrame('normal', 'pose-sit');
  expect(engine.currentPose).toBe('pose-sit');
  expect(loadedPaths()).toEqual(['/sprites/sprites/normal/pose-sit-full.webp']);
  await engine.showStaticFrame('happy', 'pose-wave');
  expect(engine.currentPose).toBe('pose-wave');
  expect(play).not.toHaveBeenCalled();
  await engine.destroy();
});
