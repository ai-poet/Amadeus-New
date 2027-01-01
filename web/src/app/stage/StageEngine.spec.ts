import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  computeStageTopInset,
  DEFAULT_STAGE_TOP_INSET_PX,
  resetEntryMemory,
  StageEngine,
  TOP_SAFE_CLEARANCE_PX,
} from './StageEngine';
import type { SpriteManifest } from './types';

const pixiState = vi.hoisted(() => ({
  screen: { width: 1032, height: 713 },
  initOptions: [] as Array<Record<string, unknown>>,
}));

vi.mock('pixi8', () => {
  const EMPTY = { empty: true };
  return {
    Application: class {
      stage = { addChild: vi.fn() };
      ticker = { add: vi.fn() };
      renderer = {
        get screen() {
          return pixiState.screen;
        },
        get width() {
          return pixiState.screen.width;
        },
        get height() {
          return pixiState.screen.height;
        },
        resize: vi.fn((w: number, h: number) => {
          pixiState.screen = { width: w, height: h };
        }),
      };
      canvas = { parentElement: null as { clientWidth: number; clientHeight: number } | null };
      init = vi.fn(async (opts: Record<string, unknown>) => {
        pixiState.initOptions.push(opts);
      });
      destroy = vi.fn();
    },
    Container: class {
      position = { set: vi.fn() };
      pivot = { set: vi.fn() };
      scale = {
        x: 1,
        y: 1,
        set: vi.fn((x: number, y?: number) => {
          this.scale.x = x;
          this.scale.y = y ?? x;
        }),
      };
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

const manifest: SpriteManifest = JSON.parse(
  readFileSync(new URL('../../../public/sprites/manifest.json', import.meta.url), 'utf8'),
);

beforeEach(() => {
  pixiState.screen = { width: 1032, height: 713 };
  pixiState.initOptions.length = 0;
  resetEntryMemory();
});

afterEach(() => {
  vi.useRealTimers();
});

describe('StageEngine 唱歌立绘保护与恢复', () => {
  it('唱歌态调用 playMotion(sayhi) 保持 singing 立绘与无姿势，非 singing 时闭嘴优先播 wave_hello 片段、开口回落 pose', async () => {
    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    await engine.setExpression('singing');
    expect(engine.currentExpression).toBe('singing');
    expect(engine.currentPose).toBeNull();

    const blocked = await engine.playMotion('sayhi');
    expect(blocked).toContain('singing');
    expect(engine.currentExpression).toBe('singing');
    expect(engine.currentPose).toBeNull();

    // 非唱歌且闭嘴时，motionMap.sayhi 挂载了 wave_hello 片段，优先播片段
    await engine.setExpression('normal');
    const appliedClip = await engine.playMotion('sayhi');
    expect(appliedClip).toContain('wave_hello');
    expect(engine.isPlayingClip()).toBe(true);
    expect(engine.currentClip).toBe('wave_hello');

    // 开口说话时 driveMouth 立即打断片段，再调 playMotion(sayhi) 自动回落到 layered pose 保持口型同步
    engine.driveMouth(0.6);
    expect(engine.isPlayingClip()).toBe(false);
    const appliedPose = await engine.playMotion('sayhi');
    expect(appliedPose).toContain('sayhi');
    expect(engine.currentExpression).toBe('sided_pleasant');
    expect(engine.currentPose).toBe('pose-wave');

    await engine.destroy();
  });

  it('立绘被其它表情与姿势覆盖后，再次 applyEmotion(sing) 能恢复 singing 并清掉姿势', async () => {
    vi.useFakeTimers();
    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });

    await engine.setExpression('singing');
    await engine.setExpression('sided_pleasant');
    await engine.playMotion('cheer');
    expect(engine.currentExpression).toBe('happy');
    expect(engine.currentPose).toBe('pose-welcome');

    await engine.applyEmotion('sing');
    expect(engine.currentExpression).toBe('singing');
    expect(engine.currentPose).toBeNull();

    await engine.destroy();
  });
});

function readLayoutMetrics(engine: StageEngine) {
  const root = engine['root'];
  const scale = root.scale.x;
  const { width: cw, height: ch } = manifest.canvas;
  const c = manifest.content;
  return {
    scale,
    rootX: root.x,
    rootY: root.y,
    topY: root.y + ch * scale * c.topYRatio,
    bottomY: root.y + ch * scale * c.bottomYRatio,
    mouthY: root.y + ch * scale * c.mouthYRatio,
    centerX: root.x + cw * scale * c.centerXRatio,
  };
}

describe('StageEngine 顶部安全区与自适应布局约束', () => {
  const fakeCanvas = { parentElement: null } as unknown as HTMLCanvasElement;

  it('1100×713 桌面横屏（舞台 1032×713）：topInset=64 保证人物顶边 >= topInset、底边贴底且脸不被压进字幕区', async () => {
    pixiState.screen = { width: 1032, height: 713 };
    const engine = new StageEngine({
      manifest,
      baseUrl: '/sprites',
      topInset: DEFAULT_STAGE_TOP_INSET_PX,
      bottomInset: 114,
      random: () => 0,
    });
    await engine.mount(fakeCanvas);

    const m = readLayoutMetrics(engine);
    // 人物包围盒顶边严格 >= topInset (64px)，且留有呼吸/clip 帧上沿余量（rootY > 48px HUD 底边）
    expect(m.topY).toBeGreaterThanOrEqual(DEFAULT_STAGE_TOP_INSET_PX - 1e-6);
    expect(m.topY).toBeCloseTo(DEFAULT_STAGE_TOP_INSET_PX, 2);
    expect(m.rootY).toBeGreaterThan(48);
    // 底边仍精确贴视口底
    expect(m.bottomY).toBeCloseTo(713, 2);
    // 脸部护栏：嘴部下沿 <= vh - bottomInset - FACE_CLEARANCE_PX(24)
    expect(m.mouthY).toBeLessThanOrEqual(713 - 114 - 24);
    // 水平按包围盒中心居中
    expect(m.centerX).toBeCloseTo(1032 / 2, 2);

    // 动态调整 topInset（如 Web 状态栏 + HUD = 90px、或隐藏 HUD 退到 16px）实时生效
    engine.setTopInset(90);
    const tallHud = readLayoutMetrics(engine);
    expect(tallHud.topY).toBeGreaterThanOrEqual(90 - 1e-6);
    expect(tallHud.bottomY).toBeCloseTo(713, 2);
    expect(tallHud.mouthY).toBeLessThanOrEqual(713 - 114 - 24);

    engine.setTopInset(TOP_SAFE_CLEARANCE_PX);
    const noHud = readLayoutMetrics(engine);
    expect(noHud.topY).toBeGreaterThanOrEqual(TOP_SAFE_CLEARANCE_PX - 1e-6);
    expect(noHud.scale).toBeGreaterThan(m.scale);
    expect(noHud.bottomY).toBeCloseTo(713, 2);

    await engine.destroy();
  });

  it('手机竖屏（412×915 与 360×640）：保持宽限流与底边贴底，短竖屏头顶不再贴 0 被裁', async () => {
    // 412×915：宽度护栏主导，头顶远低于 topInset，底部贴底
    pixiState.screen = { width: 412, height: 915 };
    const tallPortrait = new StageEngine({
      manifest,
      baseUrl: '/sprites',
      topInset: 64,
      bottomInset: 114,
      random: () => 0,
    });
    await tallPortrait.mount(fakeCanvas);
    const mp = readLayoutMetrics(tallPortrait);
    expect(mp.topY).toBeGreaterThanOrEqual(64);
    expect(mp.bottomY).toBeCloseTo(915, 2);
    expect(mp.mouthY).toBeLessThanOrEqual(915 - 114 - 24);
    await tallPortrait.destroy();

    // 360×640：此前 HEIGHT_FILL_PORTRAIT=1.00 导致 topY=0、吸气被裁；有 topInset 后顶边 >= 64
    pixiState.screen = { width: 360, height: 640 };
    const shortPortrait = new StageEngine({
      manifest,
      baseUrl: '/sprites',
      topInset: 64,
      bottomInset: 114,
      random: () => 0,
    });
    await shortPortrait.mount(fakeCanvas);
    const sp = readLayoutMetrics(shortPortrait);
    expect(sp.topY).toBeGreaterThanOrEqual(64 - 1e-6);
    expect(sp.bottomY).toBeCloseTo(640, 2);
    expect(sp.mouthY).toBeLessThanOrEqual(640 - 114 - 24);
    await shortPortrait.destroy();
  });

  it('窄矮窗口（500×360、800×450）与极矮窗口（600×260 触发脸部护栏）：顶边与脸部约束均不失守', async () => {
    for (const [w, h] of [
      [500, 360],
      [800, 450],
    ] as const) {
      pixiState.screen = { width: w, height: h };
      const engine = new StageEngine({
        manifest,
        baseUrl: '/sprites',
        topInset: 64,
        bottomInset: 114,
        random: () => 0,
      });
      await engine.mount(fakeCanvas);
      const m = readLayoutMetrics(engine);
      expect(m.topY).toBeGreaterThanOrEqual(64 - 1e-6);
      expect(m.bottomY).toBeCloseTo(h, 2);
      expect(m.mouthY).toBeLessThanOrEqual(h - 114 - 24 + 1e-6);
      await engine.destroy();
    }

    // 极矮窗口（260px 高，64px 顶部 + 114px 底部 + 24px 脸部余量无法同时钉底满足）：
    // 脸部护栏必须接管，保证嘴不被字幕埋住且 scale 合法、头顶不溢出视口上沿
    pixiState.screen = { width: 600, height: 260 };
    const tiny = new StageEngine({
      manifest,
      baseUrl: '/sprites',
      topInset: 64,
      bottomInset: 114,
      random: () => 0,
    });
    await tiny.mount(fakeCanvas);
    const mt = readLayoutMetrics(tiny);
    expect(Number.isFinite(mt.scale) && mt.scale > 0).toBe(true);
    expect(mt.mouthY).toBeLessThanOrEqual(260 - 114 - 24 + 1e-6);
    expect(mt.topY).toBeGreaterThan(0);
    await tiny.destroy();
  });

  it('未传 topInset（StageSettingsView 238px 预览 / TogetherView 默认态）兼容既有行为，负数与 NaN 安全归一为 0', async () => {
    pixiState.screen = { width: 360, height: 238 };
    const preview = new StageEngine({ manifest, baseUrl: '/sprites', random: () => 0 });
    await preview.mount(fakeCanvas);
    const m0 = readLayoutMetrics(preview);
    expect(m0.topY).toBeCloseTo(238 * (1 - 0.97), 2);
    expect(m0.bottomY).toBeCloseTo(238, 2);

    preview.setTopInset(-30);
    expect(readLayoutMetrics(preview).topY).toBeCloseTo(m0.topY, 4);
    preview.setTopInset(Number.NaN);
    expect(readLayoutMetrics(preview).topY).toBeCloseTo(m0.topY, 4);
    await preview.destroy();
  });

  it('computeStageTopInset 正确计算默认兜底、常规 HUD、带状态栏 Web HUD、换行增高与隐藏 HUD', () => {
    // 容器未布局完成时走首帧兜底 64px
    expect(computeStageTopInset({ rootHeight: 0, rootTop: 0, hudBottom: 0, hudHeight: 0 })).toBe(64);
    // 桌面原生端：HUD 0..48px → 48 + 16 = 64px
    expect(computeStageTopInset({ rootHeight: 713, rootTop: 0, hudBottom: 48, hudHeight: 48 })).toBe(64);
    // 普通浏览器带 AmStatusBar(26px) + HUD(48px) → 74 + 16 = 90px
    expect(computeStageTopInset({ rootHeight: 713, rootTop: 0, hudBottom: 74, hudHeight: 48 })).toBe(90);
    // 窄屏/大字号 HUD 换行增高至 68px → 68 + 16 = 84px
    expect(computeStageTopInset({ rootHeight: 640, rootTop: 0, hudBottom: 68, hudHeight: 68 })).toBe(84);
    // 隐藏 HUD / 全屏无 HUD → 保留最小呼吸/clip 余量 16px
    expect(
      computeStageTopInset({ rootHeight: 713, rootTop: 0, hudBottom: 0, hudHeight: 0, hudHidden: true }),
    ).toBe(TOP_SAFE_CLEARANCE_PX);
  });

  it('StageView 接线顶部安全区并监听 resize/fullscreenchange，预览与通话页沿用默认值', () => {
    const stageView = readFileSync(new URL('../views/chat/StageView.vue', import.meta.url), 'utf8');
    const settingsView = readFileSync(new URL('../views/tools/StageSettingsView.vue', import.meta.url), 'utf8');
    const togetherView = readFileSync(new URL('../views/chat/TogetherView.vue', import.meta.url), 'utf8');

    expect(stageView).toContain(':top-inset="stageTopInset"');
    expect(stageView).toContain('ref="hudEl" class="stage__hud"');
    expect(stageView).toContain('setTopInset');
    expect(stageView).toContain("addEventListener('resize', syncStageTopInset)");
    expect(stageView).toContain("addEventListener('fullscreenchange', syncStageTopInset)");
    expect(settingsView).toContain('<StageCanvas');
    expect(togetherView).toContain('<StageCanvas');
  });
});

describe('StageEngine 渲染清晰度与自然呼吸', () => {
  const fakeCanvas = {
    parentElement: null,
    width: 0,
    height: 0,
    getContext: () => ({}),
  } as unknown as HTMLCanvasElement;

  it('DPR 上限提高到 3 并开启抗锯齿，低 DPR 时保底 1', async () => {
    for (const [dpr, expected] of [[3, 3], [3.5, 3], [2, 2], [1.25, 1.25], [0.5, 1]] as const) {
      vi.stubGlobal('devicePixelRatio', dpr);
      pixiState.initOptions.length = 0;
      const engine = new StageEngine({ manifest, baseUrl: '/sprites', random: () => 0 });
      await engine.mount(fakeCanvas);
      expect(pixiState.initOptions[0]).toMatchObject({ antialias: true, resolution: expected });
      await engine.destroy();
    }
    vi.unstubAllGlobals();
  });

  it('rig 呼吸不再叠加周期性 nod 点头，脸部只跟随呼吸与低频 sway', () => {
    const source = readFileSync(new URL('./StageEngine.ts', import.meta.url), 'utf8');
    const tick = source.match(/private onTick\(deltaMs: number[^)]*\): void \{[\s\S]*?\n  \}/)?.[0] ?? '';
    expect(tick).not.toMatch(/const nod\b/);
    expect(tick).not.toMatch(/nod \*/);
    expect(tick).toContain('this.face.position.set(cw / 2 + sway * 4.5 * motionUnit, ch * FACE_PIVOT_Y_RATIO - inhale * 4 * motionUnit)');
    expect(tick).toContain('this.face.rotation = sway * 0.0055;');
    // 呼吸缩放保留（自然轻微起伏）
    expect(tick).toContain('const inhale =');
    expect(tick).toContain('this.face.scale.set(u * (1 + inhale * 0.0015));');
  });
});

it('内置圣诞皮肤缺动作、错皮肤高清包均保留本皮肤静帧', async () => {
  const xmas: SpriteManifest = JSON.parse(readFileSync(new URL('../../../public/sprites/christmas/manifest.json', import.meta.url), 'utf8'));
  delete xmas.motionMap.wave;
  const eng = new StageEngine({ skin: 'christmas', manifest: xmas, defaultManifest: manifest, baseUrl: '/sprites/christmas' });
  await eng.setExpression('xmas_normal');
  await eng.playMotion('wave');
  expect(await eng.playClip('wave_hello')).toBe(false);
  expect(eng.currentExpression).toBe('xmas_normal');
  expect(eng.currentPose).toBeNull();
  eng.mountVerified({ skin: 'default', budget: 192 << 20, index: { version: 1, logicalWidth: 1024, tiers: [] }, groups: new Map() });
  expect(eng['variants']).toBeUndefined();
  await eng.destroy();
});

it('其他组占用从总预算扣除，低电立即中断闲动', async () => {
  const tier = { skin: 'default', group: 'rig' as const, packWidth: 2048, bytes: 10, sha256: 'a'.repeat(64),
    source: 'restored' as const, manifest: 'rig.json', assetRevision: manifest.assetRevision! };
  const eng = new StageEngine({ skin: 'default', manifest, baseUrl: '/sprites' });
  await eng.setExpression('normal');
  eng.mountVerified({skin:'default', index:{version:1, logicalWidth:1024,tiers:[tier]},
    budget: 75 << 20, groups: new Map([[tier.manifest,{...manifest, packWidth:2048,baseUrl:'/hd'}]])});
  eng['cssWidth'] = 1500;
  eng['checkTiers'](0);
  eng['checkTiers'](2200);
  expect(eng['rigGroup']).toBeUndefined();
  expect(await eng.playClip('idle_glance')).toBe(true);
  eng.setLowPower(true);
  expect(eng.isPlayingClip()).toBe(false);
  expect(await eng.playClip('idle_hum')).toBe(false);
  await eng.destroy();
});
