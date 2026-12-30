import { readFileSync } from 'node:fs';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { StageEngine } from './StageEngine';
import type { SpriteManifest } from './types';

vi.mock('pixi8', () => {
  const EMPTY = { empty: true };
  return {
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
