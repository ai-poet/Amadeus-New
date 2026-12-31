import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Texture } from 'pixi8';
import { FadeLayer } from './FadeLayer';
import { mouthOffsetFor } from './mouthOffsets';
import { StageEngine } from './StageEngine';
import type { SpriteManifest } from './types';

interface MockTexture {
  path?: string;
  empty?: boolean;
}

const pixiMock = vi.hoisted(() => {
  const EMPTY: MockTexture = { empty: true };
  const textureCache = new Map<string, MockTexture>();
  const deferredLoads = new Map<string, { gate: Promise<void>; markRequested: () => void }>();

  function texFor(path: string): MockTexture {
    let tex = textureCache.get(path);
    if (!tex) {
      tex = { path };
      textureCache.set(path, tex);
    }
    return tex;
  }

  function deferLoad(path: string) {
    let markRequested!: () => void;
    const requested = new Promise<void>((r) => {
      markRequested = r;
    });
    let release!: () => void;
    const gate = new Promise<void>((r) => {
      release = r;
    });
    deferredLoads.set(path, { gate, markRequested });
    return {
      requested,
      resolve: () => {
        deferredLoads.delete(path);
        release();
      },
    };
  }

  return { EMPTY, textureCache, deferredLoads, texFor, deferLoad };
});

vi.mock('pixi8', () => ({
  Container: class {
    position = { set: vi.fn() };
    pivot = { set: vi.fn() };
    scale = { set: vi.fn() };
    rotation = 0;
    visible = true;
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
    load: vi.fn(async (path: string) => {
      const pending = pixiMock.deferredLoads.get(path);
      if (pending) {
        pending.markRequested();
        await pending.gate;
      }
      return pixiMock.texFor(path);
    }),
    unload: vi.fn(async () => {}),
  },
}));

const manifest: SpriteManifest = JSON.parse(
  readFileSync(new URL('../../../public/sprites/manifest.json', import.meta.url), 'utf8'),
);

const BASE_URL = '/assets';
const spriteUrl = (expression: string, file: string) => `${BASE_URL}/sprites/${expression}/${file}`;

async function flushMicrotasks(): Promise<void> {
  await Promise.resolve();
  await Promise.resolve();
}

beforeEach(() => {
  pixiMock.textureCache.clear();
  pixiMock.deferredLoads.clear();
});

afterEach(() => {
  vi.useRealTimers();
});

describe('FadeLayer 隐藏层与可见层淡入行为', () => {
  it('可见层走交叉淡入，隐藏层直接换图且不把旧贴图放入 back', () => {
    const layer = new FadeLayer();
    const t1 = { path: 't1' } as unknown as Texture;
    const t2 = { path: 't2' } as unknown as Texture;
    const t3 = { path: 't3' } as unknown as Texture;

    // 首次写入不淡
    expect(layer.fadeTo(t1)).toBe(false);
    expect(layer.front.texture).toBe(t1);
    expect(layer.back.visible).toBe(false);

    // 可见层二次写入走交叉淡入
    expect(layer.fadeTo(t2)).toBe(true);
    expect(layer.front.texture).toBe(t2);
    expect(layer.front.alpha).toBe(0);
    expect(layer.back.texture).toBe(t1);
    expect(layer.back.visible).toBe(true);
    expect(layer.back.alpha).toBe(1);

    layer.commit();
    expect(layer.front.alpha).toBe(1);
    expect(layer.back.visible).toBe(false);
    expect(layer.back.texture).toBe(pixiMock.EMPTY);

    // 隐藏层虽然 front 留着旧贴图 t2，但不做交叉淡入，back 不残留旧贴图
    layer.visible = false;
    expect(layer.fadeTo(t3)).toBe(false);
    expect(layer.front.texture).toBe(t3);
    expect(layer.front.alpha).toBe(1);
    expect(layer.back.visible).toBe(false);
    expect(layer.back.texture).toBe(pixiMock.EMPTY);
  });
});

describe('StageEngine 嘴部与叠层过渡时序', () => {
  it('pose 闭嘴后切回 rig 闭嘴，淡入期间与结束时都不会闪现残留的 pose 张嘴贴图', async () => {
    const engine = new StageEngine({ manifest, baseUrl: BASE_URL });
    await engine.setExpression('sided_blush');
    await engine['applyPose']('sided_blush', 'pose-shy-clasp');

    // 先在 pose 中张嘴，让 mouth.front 留存 pose mouthOpen 贴图
    engine['mouthState'] = 'open';
    await engine['refreshMouth']();
    const poseMouthOpen = pixiMock.texFor(
      spriteUrl('sided_blush', manifest.expressions.sided_blush.poses['pose-shy-clasp'].files.mouthOpen!),
    );
    expect(engine['mouth'].visible).toBe(true);
    expect(engine['mouth'].front.texture).toBe(poseMouthOpen);

    // pose 闭嘴：隐藏 mouth，front 仍残留 pose mouthOpen
    engine.closeMouth();
    await flushMicrotasks();
    expect(engine['mouth'].visible).toBe(false);
    expect(engine['mouth'].front.texture).toBe(poseMouthOpen);

    // 同时模拟 pose 下 head 隐藏但残留旧 headClosed
    const staleHeadClosed = pixiMock.texFor(
      spriteUrl('sided_blush', manifest.expressions.sided_blush.rig.headClosed),
    );
    engine['head'].setTextureNow(staleHeadClosed as unknown as Texture);
    engine['head'].visible = false;

    // 切回 rig 闭嘴
    await engine.setExpression('normal');
    const normalMouthClosed = pixiMock.texFor(
      spriteUrl('normal', manifest.expressions.normal.rig.mouthClosed),
    );
    const normalHeadOpen = pixiMock.texFor(
      spriteUrl('normal', manifest.expressions.normal.rig.headOpen),
    );

    // 淡入刚启动时：mouth/head 不应以旧隐藏贴图淡出
    expect(engine['mouth'].visible).toBe(true);
    expect(engine['mouth'].back.visible).toBe(false);
    expect(engine['mouth'].front.alpha).toBe(1);
    expect(engine['mouth'].front.texture).toBe(normalMouthClosed);
    expect(engine['head'].visible).toBe(true);
    expect(engine['head'].back.visible).toBe(false);
    expect(engine['head'].front.texture).toBe(normalHeadOpen);

    // 淡入结束后同样保持干净
    engine['commitFade']();
    expect(engine['mouth'].back.visible).toBe(false);
    expect(engine['mouth'].front.texture).toBe(normalMouthClosed);

    await engine.destroy();
  });

  it('表情交叉淡入期间旧嘴保留在旧偏移，淡入结束后 back.position 归零', async () => {
    const engine = new StageEngine({ manifest, baseUrl: BASE_URL });
    await engine.setExpression('sad');
    engine['mouthState'] = 'open';
    await engine['refreshMouth']();

    const scale = manifest.packWidth / 768;
    const sadOpen = mouthOffsetFor(manifest, 'sad', 'open');
    expect(sadOpen.x).toBeCloseTo(0.6144 * scale, 4);
    expect(sadOpen.y).toBeCloseTo(10.9056 * scale, 4);
    expect(engine['mouth'].position.set).toHaveBeenLastCalledWith(sadOpen.x, sadOpen.y);

    // 切到 normal：mouth 参与交叉淡入，容器切到 (0, 0)，back 相对偏移补偿回 sad open 位置
    await engine.setExpression('normal');
    expect(engine['fade']?.layers).toContain(engine['mouth']);
    expect(engine['mouth'].position.set).toHaveBeenLastCalledWith(0, 0);
    const backCalls = vi.mocked(engine['mouth'].back.position.set).mock.calls;
    const [bx, by] = backCalls[backCalls.length - 1];
    expect(bx).toBeCloseTo(0.6144 * scale, 4);
    expect(by).toBeCloseTo(10.9056 * scale, 4);

    // 淡入结束后 back.position 归零，再次 positionMouth 也保持归零
    engine['commitFade']();
    expect(engine['mouth'].back.position.set).toHaveBeenLastCalledWith(0, 0);
    engine['positionMouth']();
    expect(engine['mouth'].back.position.set).toHaveBeenLastCalledWith(0, 0);

    await engine.destroy();
  });

  it('applyPose 与 setExpressionKeepingPose 加载未完成前保持旧形态，加载期间 refreshMouth 仍沿用旧偏移', async () => {
    const engine = new StageEngine({ manifest, baseUrl: BASE_URL });
    await engine.setExpression('normal');

    const blushFull = spriteUrl(
      'sided_blush',
      manifest.expressions.sided_blush.poses['pose-shy-clasp'].files.full,
    );
    const fullGate = pixiMock.deferLoad(blushFull);

    const applyPromise = engine['applyPose']('sided_blush', 'pose-shy-clasp');
    await fullGate.requested;

    // 整帧尚未加载完成：expression/pose 均维持旧值
    expect(engine.currentExpression).toBe('normal');
    expect(engine.currentPose).toBeNull();

    // 加载期间刷口型应操作当前仍在显示的 normal rig（偏移 0,0），而非新 pose 偏移
    engine['mouthState'] = 'open';
    await engine['refreshMouth']();
    expect(engine['mouth'].position.set).toHaveBeenLastCalledWith(0, 0);
    expect(engine['mouth'].front.texture).toBe(
      pixiMock.texFor(spriteUrl('normal', manifest.expressions.normal.rig.mouthOpen)),
    );

    // 整帧加载完成：切换到新表情 + 新姿势并应用新 pose 嘴部偏移
    fullGate.resolve();
    await applyPromise;
    expect(engine.currentExpression).toBe('sided_blush');
    expect(engine.currentPose).toBe('pose-shy-clasp');
    const blushOpen = mouthOffsetFor(manifest, 'sided_blush', 'open', 'pose-shy-clasp');
    expect(engine['mouth'].position.set).toHaveBeenLastCalledWith(blushOpen.x, blushOpen.y);

    // setExpressionKeepingPose 同样不提前改 expression
    await engine['applyPose']('normal', 'pose-folded-arms');
    const annoyedFull = spriteUrl(
      'annoyed',
      manifest.expressions.annoyed.poses['pose-folded-arms'].files.full,
    );
    const keepingGate = pixiMock.deferLoad(annoyedFull);
    const keepingPromise = engine['setExpressionKeepingPose']('annoyed');
    await keepingGate.requested;

    expect(engine.currentExpression).toBe('normal');
    expect(engine.currentPose).toBe('pose-folded-arms');

    keepingGate.resolve();
    await keepingPromise;
    expect(engine.currentExpression).toBe('annoyed');
    expect(engine.currentPose).toBe('pose-folded-arms');

    await engine.destroy();
  });

  it('setExpression 加载未完成前保持旧形态，加载期间口型漂移时切完先隐藏旧嘴再按新表情补刷新', async () => {
    const engine = new StageEngine({ manifest, baseUrl: BASE_URL });
    await engine.setExpression('sad');
    await engine['applyPose']('sad', 'pose-low-clasp');

    const normalBody = spriteUrl('normal', manifest.expressions.normal.rig.body);
    const normalMouthOpen = spriteUrl('normal', manifest.expressions.normal.rig.mouthOpen);
    const bodyGate = pixiMock.deferLoad(normalBody);
    const mouthOpenGate = pixiMock.deferLoad(normalMouthOpen);

    // 以 closed 口型发起 setExpression('normal')
    const exprPromise = engine.setExpression('normal');
    await bodyGate.requested;

    expect(engine.currentExpression).toBe('sad');
    expect(engine.currentPose).toBe('pose-low-clasp');

    // 加载期间口型变为 open：refreshMouth 自洽地加载 sad pose 的张嘴贴图
    engine['mouthState'] = 'open';
    await engine['refreshMouth']();
    expect(engine['mouth'].visible).toBe(true);
    expect(engine['mouth'].front.texture).toBe(
      pixiMock.texFor(
        spriteUrl('sad', manifest.expressions.sad.poses['pose-low-clasp'].files.mouthOpen!),
      ),
    );

    // normal 整组加载完成：切换状态；因口型已漂移，先隐藏旧表情嘴贴图再异步加载 normal mouthOpen
    bodyGate.resolve();
    await exprPromise;
    await mouthOpenGate.requested;
    expect(engine.currentExpression).toBe('normal');
    expect(engine.currentPose).toBeNull();
    expect(engine['mouth'].visible).toBe(false);

    // normal mouthOpen 就绪后重新显示新表情嘴贴图
    mouthOpenGate.resolve();
    await flushMicrotasks();
    expect(engine['mouth'].visible).toBe(true);
    expect(engine['mouth'].front.texture).toBe(pixiMock.texFor(normalMouthOpen));

    await engine.destroy();
  });

  it('applyPose 切姿势后在 pose 嘴部贴图就绪前隐藏旧嘴，就绪后以新偏移显示；同 pose 内切换口型不隐藏', async () => {
    const engine = new StageEngine({ manifest, baseUrl: BASE_URL });
    await engine.setExpression('sad');
    engine['mouthState'] = 'open';
    await engine['refreshMouth']();
    expect(engine['mouth'].visible).toBe(true);

    const poseMouthOpenUrl = spriteUrl(
      'sided_blush',
      manifest.expressions.sided_blush.poses['pose-shy-clasp'].files.mouthOpen!,
    );
    const poseMouthGate = pixiMock.deferLoad(poseMouthOpenUrl);

    const posePromise = engine['applyPose']('sided_blush', 'pose-shy-clasp');
    await poseMouthGate.requested;

    // swapGroup 后新姿势已切入，在 pose mouthOpen 就绪前旧嘴必须隐藏
    expect(engine.currentExpression).toBe('sided_blush');
    expect(engine.currentPose).toBe('pose-shy-clasp');
    expect(engine['mouth'].visible).toBe(false);

    // pose mouthOpen 就绪后显示且定位到新 pose 偏移
    poseMouthGate.resolve();
    await posePromise;
    const expectedOffset = mouthOffsetFor(manifest, 'sided_blush', 'open', 'pose-shy-clasp');
    expect(engine['mouth'].visible).toBe(true);
    expect(engine['mouth'].front.texture).toBe(pixiMock.texFor(poseMouthOpenUrl));
    expect(engine['mouth'].position.set).toHaveBeenLastCalledWith(
      expectedOffset.x,
      expectedOffset.y,
    );

    // 同一 pose 内 open → small 切换不应把旧嘴隐藏掉（避免说话时闪烁）
    const poseMouthSmallUrl = spriteUrl(
      'sided_blush',
      manifest.expressions.sided_blush.poses['pose-shy-clasp'].files.mouthSmall!,
    );
    const smallGate = pixiMock.deferLoad(poseMouthSmallUrl);
    engine['mouthState'] = 'small';
    const smallPromise = engine['refreshMouth']();
    await smallGate.requested;
    expect(engine['mouth'].visible).toBe(true);

    smallGate.resolve();
    await smallPromise;
    expect(engine['mouth'].visible).toBe(true);
    expect(engine['mouth'].front.texture).toBe(pixiMock.texFor(poseMouthSmallUrl));

    await engine.destroy();
  });
});
