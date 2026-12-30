import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Assets } from 'pixi8';
import type { Emotion } from '@/app/services/websocket/types';
import {
  closedEyesEnabled,
  effectiveSupportsBlink,
  expressionBlinkTitle,
  isClosedEyesExpression,
  resolveExpressionName,
  visibleExpressionEntries,
} from './closedEyes';
import { closedEyesEnabled as indexFlag } from './index';
import {
  closedEyesEnabled as engineFlag,
  ENTRY_EXPRESSIONS,
  resetEntryMemory,
  StageEngine,
} from './StageEngine';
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

function read(path: string): string {
  return readFileSync(new URL(path, import.meta.url), 'utf8');
}

const manifest: SpriteManifest = JSON.parse(read('../../../public/sprites/manifest.json'));
const CLOSED_EYE_ASSET_RE = /headClosed|eyesClosed|\/eyes_closed\/|\/sided_eyes_closed\//;

function loadedPaths(): string[] {
  return vi.mocked(Assets.load).mock.calls.map(([path]) => String(path));
}

function expectNoClosedEyeAssetsLoaded(): void {
  const bad = loadedPaths().filter((p) => CLOSED_EYE_ASSET_RE.test(p));
  expect(bad).toEqual([]);
}

beforeEach(() => {
  vi.mocked(Assets.load).mockClear();
  vi.mocked(Assets.unload).mockClear();
  resetEntryMemory();
});

afterEach(() => {
  vi.useRealTimers();
});

describe('闭眼临时开关与纯策略函数', () => {
  it('单一开关 closedEyesEnabled 从 closedEyes / StageEngine / index 一致导出', () => {
    expect(engineFlag).toBe(closedEyesEnabled);
    expect(indexFlag).toBe(closedEyesEnabled);
    expect(closedEyesEnabled).toBe(true);
  });

  it('manifest 默认与 neutral/sleepy 已改为睁眼映射，同时完整保留闭眼素材条目便于恢复', () => {
    expect(manifest.fallback.expression).toBe('eyes_closed');
    expect(manifest.emotionMap.neutral).toEqual(['eyes_closed']);
    expect(manifest.emotionMap.sleepy).toEqual(['eyes_closed']);
    // 保留原条目，切回开关即可恢复
    expect(manifest.expressions.eyes_closed).toBeDefined();
    expect(manifest.expressions.sided_eyes_closed).toBeDefined();
    expect(manifest.motionMap.stretch).toEqual({
      expression: 'eyes_closed',
      pose: 'pose-relaxed-folded-arms',
      clip: 'stretch',
    });
  });

  it('resolveExpressionName / isClosedEyesExpression / effectiveSupportsBlink 在禁用与恢复态表现正确', () => {
    // 禁用态（false）
    expect(isClosedEyesExpression('eyes_closed', false)).toBe(true);
    expect(isClosedEyesExpression('sided_eyes_closed', false)).toBe(true);
    expect(isClosedEyesExpression('normal', false)).toBe(false);
    expect(isClosedEyesExpression('toString', false)).toBe(false);

    expect(resolveExpressionName('eyes_closed', false)).toBe('normal');
    expect(resolveExpressionName('sided_eyes_closed', false)).toBe('sided_pleasant');
    expect(resolveExpressionName('happy', false)).toBe('happy');
    expect(resolveExpressionName('toString', false)).toBe('toString');

    expect(effectiveSupportsBlink(true, false)).toBe(false);
    expect(effectiveSupportsBlink(false, false)).toBe(false);

    // 恢复态（true）
    expect(isClosedEyesExpression('eyes_closed', true)).toBe(false);
    expect(isClosedEyesExpression('sided_eyes_closed', true)).toBe(false);
    expect(resolveExpressionName('eyes_closed', true)).toBe('eyes_closed');
    expect(resolveExpressionName('sided_eyes_closed', true)).toBe('sided_eyes_closed');
    expect(effectiveSupportsBlink(true, true)).toBe(true);
    expect(effectiveSupportsBlink(false, true)).toBe(false);
  });

  it('visibleExpressionEntries 与 expressionBlinkTitle 在禁用态隐藏闭眼表情并更新提示文案', () => {
    const hiddenNames = visibleExpressionEntries(manifest.expressions, false).map(([name]) => name);
    expect(hiddenNames).not.toContain('eyes_closed');
    expect(hiddenNames).not.toContain('sided_eyes_closed');
    expect(hiddenNames).toContain('normal');
    expect(hiddenNames).toContain('sided_pleasant');
    expect(hiddenNames.length).toBe(Object.keys(manifest.expressions).length - 2);

    const allNames = visibleExpressionEntries(manifest.expressions, true).map(([name]) => name);
    expect(allNames).toContain('eyes_closed');
    expect(allNames).toContain('sided_eyes_closed');
    expect(allNames.length).toBe(Object.keys(manifest.expressions).length);

    expect(expressionBlinkTitle(true, false)).not.toContain('支持眨眼');
    expect(expressionBlinkTitle(true, false)).toContain('停用');
    expect(expressionBlinkTitle(false, false)).toContain('一个眼态');
    expect(expressionBlinkTitle(true, true)).toBe('支持眨眼');
  });
});

describe('StageEngine 闭眼与眨眼拦截', () => {
  it('applyEmotion 对 neutral/sleepy 与正常睁眼情绪分别映射到睁眼表情', async () => {
    const engine = new StageEngine({ manifest, baseUrl: '/assets' });
    if (!closedEyesEnabled) {
      expect(engine.currentExpression).toBe('normal');
    }

    await engine.applyEmotion('happy');
    expect(engine.currentExpression).toBe('happy');

    await engine.applyEmotion('neutral');
    expect(engine.currentExpression).toBe(closedEyesEnabled ? 'eyes_closed' : 'normal');

    await engine.applyEmotion('sleepy');
    expect(engine.currentExpression).toBe(closedEyesEnabled ? 'eyes_closed' : 'sided_pleasant');

    await engine.applyEmotion('sad');
    expect(engine.currentExpression).toBe('sad');

    if (!closedEyesEnabled) expectNoClosedEyeAssetsLoaded();
    await engine.destroy();
  });

  it('直接 setExpression / applyEmotion 请求闭眼表情或异常 manifest 均回退到对应睁眼表情', async () => {
    const engine = new StageEngine({ manifest, baseUrl: '/assets' });

    await engine.setExpression('eyes_closed');
    expect(engine.currentExpression).toBe(closedEyesEnabled ? 'eyes_closed' : 'normal');

    await engine.setExpression('sided_eyes_closed');
    expect(engine.currentExpression).toBe(closedEyesEnabled ? 'sided_eyes_closed' : 'sided_pleasant');

    await engine.applyEmotion('eyes_closed' as Emotion);
    expect(engine.currentExpression).toBe(closedEyesEnabled ? 'eyes_closed' : 'normal');

    await engine.applyEmotion('sided_eyes_closed' as Emotion);
    expect(engine.currentExpression).toBe(closedEyesEnabled ? 'eyes_closed' : 'sided_pleasant');

    // 模拟旧版/异常 manifest：emotionMap 与 fallback 仍指向闭眼表情
    const staleManifest = structuredClone(manifest);
    staleManifest.fallback.expression = 'eyes_closed';
    staleManifest.emotionMap.neutral = ['eyes_closed'];
    staleManifest.emotionMap.sleepy = ['sided_eyes_closed'];

    const staleEngine = new StageEngine({ manifest: staleManifest, baseUrl: '/assets' });
    await staleEngine.applyEmotion('happy');
    await staleEngine.applyEmotion('neutral');
    expect(staleEngine.currentExpression).toBe(closedEyesEnabled ? 'eyes_closed' : 'normal');

    await staleEngine.applyEmotion('sleepy');
    expect(staleEngine.currentExpression).toBe(closedEyesEnabled ? 'sided_eyes_closed' : 'sided_pleasant');

    await staleEngine.applyEmotion('unknown_emotion' as Emotion);
    expect(staleEngine.currentExpression).toBe(closedEyesEnabled ? 'eyes_closed' : 'normal');

    if (!closedEyesEnabled) expectNoClosedEyeAssetsLoaded();
    await engine.destroy();
    await staleEngine.destroy();
  });

  it('playMotion(stretch) 与 setExpressionKeepingPose / applyPose 在禁用态干净回退睁眼且不加载闭眼贴图', async () => {
    const engine = new StageEngine({ manifest, baseUrl: '/assets' });
    await engine.setExpression('happy');
    await engine['applyPose']('happy', 'pose-clasped-hands');
    expect(engine.currentPose).toBe('pose-clasped-hands');

    // setExpressionKeepingPose('sided_eyes_closed') → sided_pleasant 保留 pose-clasped-hands
    await engine['setExpressionKeepingPose']('sided_eyes_closed');
    expect(engine.currentExpression).toBe(closedEyesEnabled ? 'sided_eyes_closed' : 'sided_pleasant');
    expect(engine.currentPose).toBe('pose-clasped-hands');

    // setExpressionKeepingPose('eyes_closed') → normal 无 pose-clasped-hands，干净回退到 normal rig
    await engine['setExpressionKeepingPose']('eyes_closed');
    expect(engine.currentExpression).toBe(closedEyesEnabled ? 'eyes_closed' : 'normal');
    expect(engine.currentPose).toBe(closedEyesEnabled ? 'pose-clasped-hands' : null);

    // playMotion('stretch') 原指向 eyes_closed + pose-relaxed-folded-arms
    const stretchMsg = await engine.playMotion('stretch');
    if (!closedEyesEnabled) {
      expect(stretchMsg).toContain('normal');
      expect(engine.currentExpression).toBe('normal');
      expect(engine.currentPose).toBeNull();
      expect((engine['head'].front.texture as { path?: string }).path).toBe(
        '/assets/sprites/normal/headOpen.webp',
      );
      expect(engine['head'].visible).toBe(true);
    }

    // 直接 applyPose 请求闭眼表情：无同名 pose 时不崩溃且不加载闭眼图；有同名 pose 时切到睁眼姿势
    await engine['applyPose']('eyes_closed', 'pose-relaxed-folded-arms');
    if (!closedEyesEnabled) {
      expect(engine.currentExpression).toBe('normal');
      expect(engine.currentPose).toBeNull();
    }

    await engine['applyPose']('sided_eyes_closed', 'pose-clasped-hands');
    expect(engine.currentExpression).toBe(closedEyesEnabled ? 'sided_eyes_closed' : 'sided_pleasant');
    expect(engine.currentPose).toBe('pose-clasped-hands');
    expect(engine['head'].visible).toBe(false);

    if (!closedEyesEnabled) expectNoClosedEyeAssetsLoaded();
    await engine.destroy();
  });

  it('禁用状态下停止自动眨眼并忽略 blinkOnce / setEye(closed)，任何路径都不加载 headClosed 或 eyesClosed', async () => {
    vi.useFakeTimers();
    const engine = new StageEngine({ manifest, baseUrl: '/assets' });
    await engine.setExpression('normal');

    if (!closedEyesEnabled) {
      expect(engine['canBlink']()).toBe(false);
      expect((engine['head'].front.texture as { path?: string }).path).toBe(
        '/assets/sprites/normal/headOpen.webp',
      );

      // 强制开启自动眨眼并推进远超 BLINK_MAX_MS 的时间：不调度定时器、不闭眼
      engine.setAutoBlink(true);
      expect(engine['blinkTimer']).toBeNull();
      await vi.advanceTimersByTimeAsync(30_000);
      expect(engine['eye']).toBe('open');

      // 直接触发 blinkOnce / setEye('closed')：保持睁眼、不隐藏 head
      await engine['blinkOnce']();
      await engine['setEye']('closed');
      expect(engine['eye']).toBe('open');
      expect(engine['head'].visible).toBe(true);
      expect((engine['head'].front.texture as { path?: string }).path).toBe(
        '/assets/sprites/normal/headOpen.webp',
      );

      // 姿势模式下同样不能眨眼，且 head 不显示 eyesClosed 叠层
      await engine['applyPose']('normal', 'pose-folded-arms');
      expect(engine['canBlink']()).toBe(false);
      expect(engine['head'].visible).toBe(false);
      await engine['blinkOnce']();
      await engine['setEye']('closed');
      expect(engine['eye']).toBe('open');
      expect(engine['head'].visible).toBe(false);

      // 防御：即使内部 eye 被异常改写为 closed，切表情与切姿势也不会加载闭眼贴图
      engine['eye'] = 'closed';
      await engine.setExpression('sided_pleasant');
      expect(engine['eye']).toBe('open');
      expect((engine['head'].front.texture as { path?: string }).path).toBe(
        '/assets/sprites/sided_pleasant/headOpen.webp',
      );
      engine['eye'] = 'closed';
      await engine['applyPose']('sided_pleasant', 'pose-wave');
      expect(engine['eye']).toBe('open');
      expect(engine['head'].visible).toBe(false);

      expectNoClosedEyeAssetsLoaded();
    } else {
      // 恢复态验证：改回 closedEyesEnabled = true 后眨眼与闭眼贴图恢复工作
      expect(engine['canBlink']()).toBe(true);
      await engine['setEye']('closed');
      expect((engine['head'].front.texture as { path?: string }).path).toBe(
        '/assets/sprites/normal/headClosed.webp',
      );
      await engine['applyPose']('normal', 'pose-folded-arms');
      expect(engine['head'].visible).toBe(true);
      expect((engine['head'].front.texture as { path?: string }).path).toBe(
        '/assets/sprites/normal/pose-folded-arms-eyesClosed.webp',
      );
    }

    await engine.destroy();
  });

  it('开场选择（ENTRY_EXPRESSIONS / pickEntryLook / 多次 mount）不会选中闭眼表情且不加载闭眼素材', async () => {
    if (!closedEyesEnabled) {
      expect(ENTRY_EXPRESSIONS).not.toContain('eyes_closed');
      expect(ENTRY_EXPRESSIONS).not.toContain('sided_eyes_closed');
    }

    // 50 次采样 pickEntryLook 覆盖全部随机数区间
    for (let i = 0; i < 50; i++) {
      const r = (i % 20) / 20;
      const engine = new StageEngine({ manifest, baseUrl: '/assets', random: () => r });
      const look = engine['pickEntryLook']();
      if (!closedEyesEnabled) {
        expect(look.expression).not.toBe('eyes_closed');
        expect(look.expression).not.toBe('sided_eyes_closed');
      }
      await engine.destroy();
    }

    // 实际多次 mount 验证首帧表情、无眨眼定时器、无闭眼资源加载
    for (const r of [0, 0.17, 0.43, 0.71, 0.99]) {
      const engine = new StageEngine({ manifest, baseUrl: '/assets', random: () => r });
      await engine.mount({} as HTMLCanvasElement);
      if (!closedEyesEnabled) {
        expect(engine.currentExpression).not.toBe('eyes_closed');
        expect(engine.currentExpression).not.toBe('sided_eyes_closed');
        expect(engine['blinkTimer']).toBeNull();
      }
      await engine.destroy();
    }

    // 极端异常 manifest：无任何可用 ENTRY_EXPRESSIONS 且 fallback 为 eyes_closed
    const emptyEntryManifest = structuredClone(manifest);
    emptyEntryManifest.fallback.expression = 'eyes_closed';
    for (const k of ENTRY_EXPRESSIONS) delete emptyEntryManifest.expressions[k];
    const fallbackEngine = new StageEngine({ manifest: emptyEntryManifest, baseUrl: '/assets' });
    const fallbackLook = fallbackEngine['pickEntryLook']();
    expect(fallbackLook.expression).toBe(closedEyesEnabled ? 'eyes_closed' : 'normal');
    await fallbackEngine.destroy();

    if (!closedEyesEnabled) expectNoClosedEyeAssetsLoaded();
  });
});

describe('StageSettingsView 与 StageLabView 闭眼禁用接入', () => {
  it('StageSettingsView 通过集中开关过滤闭眼表情、回退选中态并适配眨眼文案/开关', () => {
    const src = read('../views/tools/StageSettingsView.vue');
    expect(src).toContain('closedEyesEnabled');
    expect(src).toContain('visibleExpressionEntries(manifest.value.expressions)');
    expect(src).toContain('resolveExpressionName(name)');
    expect(src).toContain('effectiveSupportsBlink(e.supportsBlink)');
    expect(src).toContain('expressionBlinkTitle(e.supportsBlink)');
    expect(src).toContain(':disabled="!closedEyesEnabled"');
    expect(src).toContain(':auto-blink="closedEyesEnabled && autoBlink"');
    expect(src).not.toContain('v-for="(e, name) in manifest.expressions"');
  });

  it('StageLabView 接入闭眼开关停用自动眨眼按钮，保留 21 种情绪与 22 个动作测试入口', () => {
    const src = read('../views/dev/StageLabView.vue');
    expect(src).toContain('closedEyesEnabled');
    expect(src).toContain(':auto-blink="closedEyesEnabled && autoBlink"');
    expect(src).toContain(':disabled="!closedEyesEnabled"');
    expect(src).toContain('v-for="e in EMOTIONS"');
    expect(src).toContain('v-for="a in MOTION_ACTIONS"');
  });
});
