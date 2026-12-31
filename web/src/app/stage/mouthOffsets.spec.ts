import { readFileSync } from 'node:fs';
import { describe, expect, it, vi } from 'vitest';
import { mouthOffsetFor } from './mouthOffsets';
import { StageEngine } from './StageEngine';
import type { SpriteManifest } from './types';

vi.mock('pixi8', () => {
  const EMPTY = { empty: true };
  return {
    Container: class {
      position = { set: vi.fn() };
      pivot = { set: vi.fn() };
      scale = { set: vi.fn() };
      visible = true;
      addChild() {}
    },
    Sprite: class {
      position = { set: vi.fn() };
      visible = true;
      alpha = 1;
      texture: unknown = EMPTY;
    },
    Texture: { EMPTY },
    Assets: { load: async () => ({}), unload: async () => {} },
  };
});

const manifest: SpriteManifest = JSON.parse(
  readFileSync(new URL('../../../public/sprites/manifest.json', import.meta.url), 'utf8'),
);

describe('mouthOffsetFor', () => {
  const texScale = manifest.packWidth / 768;
  it.each([
    ['open', 0.6144, 10.9056],
    ['small', 0, 6.8352],
  ] as const)('按实际纹理尺寸补偿 sad 的 %s 口型', (state, x, y) => {
    const offset = mouthOffsetFor(manifest, 'sad', state);
    expect(Math.abs(offset.x - x * texScale)).toBeLessThan(0.01);
    expect(Math.abs(offset.y - y * texScale)).toBeLessThan(0.01);
  });

  it('闭嘴、未知表情或未配置偏移时不移动嘴部', () => {
    expect(mouthOffsetFor(manifest, 'sad', 'closed')).toEqual({ x: 0, y: 0 });
    expect(mouthOffsetFor(manifest, 'unknown', 'open')).toEqual({ x: 0, y: 0 });
    expect(mouthOffsetFor(manifest, 'normal', 'small')).toEqual({ x: 0, y: 0 });
  });

  // 768px 原图上闭嘴与说话态唇色包围盒的中心差；共用校准取 rig 和三个姿势的中位数，
  // 这里按 manifest.packWidth / 768 换算到当前贴图尺寸（已升采样到 1024）。
  it.each([
    ['sided_thinking', null, [-0.75, -1.5], [-2, -2]],
    ['sided_blush', null, [0, 0], [0, 0]],
    ['sided_blush', 'pose-fingertips-together', [3.5, 0.5], [3.5, 0.5]],
    ['sided_blush', 'pose-shy-clasp', [4, 0.5], [4, 0.5]],
    ['sided_blush', 'pose-small-wave', [4, 0.5], [3.5, 0.5]],
    ['sided_pleasant', null, [0.5, -2], [0, 1]],
    ['sided_pleasant', 'pose-clasped-hands', [0.5, 0.5], [-0.5, 2.5]],
    ['sided_pleasant', 'pose-wave', [0.5, 1], [-0.5, 3.5]],
    ['sided_pleasant', 'pose-welcome', [0.5, 1], [-0.5, 3.5]],
  ] as const)('%s / %s 分别校准小口和张嘴，不移动闭嘴', (expression, pose, small, open) => {
    for (const state of ['small', 'open'] as const) {
      const [x, y] = state === 'small' ? small : open;
      const offset = mouthOffsetFor(manifest, expression, state, pose);
      // 768 基准换算到当前贴图尺寸，保留四位小数带来的误差同步缩放。
      expect(Math.abs(offset.x - x * texScale)).toBeLessThan(0.04 * texScale);
      expect(Math.abs(offset.y - y * texScale)).toBeLessThan(0.04 * texScale);
    }
    expect(mouthOffsetFor(manifest, expression, 'closed', pose)).toEqual({ x: 0, y: 0 });
  });

  it('姿势没有单独校准的口型回退到表情偏移', () => {
    const copy = structuredClone(manifest);
    copy.expressions.sad.poses['pose-low-clasp'].mouthOffsets = { open: { x: 0, y: 0 } };
    expect(mouthOffsetFor(copy, 'sad', 'open', 'pose-low-clasp')).toEqual({ x: 0, y: 0 });
    expect(mouthOffsetFor(copy, 'sad', 'small', 'pose-low-clasp')).toEqual(mouthOffsetFor(copy, 'sad', 'small'));
    expect(mouthOffsetFor(copy, 'sad', 'open', 'pose-hand-on-heart')).toEqual(mouthOffsetFor(copy, 'sad', 'open'));
  });
});

describe('StageEngine 口型定位', () => {
  const source = readFileSync(new URL('./StageEngine.ts', import.meta.url), 'utf8');

  function method(name: string) {
    return source.match(new RegExp('^  private (?:async )?' + name + '\\(.*?^  }', 'ms'))?.[0];
  }

  it.each(['scaleParts', 'refreshMouth', 'syncPoseMouth'])('%s 重新定位嘴部', (name) => {
    expect(method(name)).toContain('this.positionMouth()');
  });

  it.each([
    ['sided_pleasant', null, 'small', 0.0007, -0.0026],
    ['sided_pleasant', 'pose-wave', 'small', 0.0007, 0.0013],
    ['sided_thinking', 'pose-hand-to-chin', 'open', -0.0026, -0.0026],
  ] as const)('刷新 %s / %s / %s 时将偏移写入嘴部容器', async (expression, pose, state, x, y) => {
    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    engine['expression'] = expression;
    engine['pose'] = pose;
    engine['mouthState'] = state;
    await engine['refreshMouth']();
    expect(engine['mouth'].position.set).toHaveBeenCalledWith(x * manifest.packWidth, y * manifest.packWidth);
    await engine.destroy();
  });

  it('姿势闭嘴时归位，迟到的张嘴贴图不会在原点重新出现', async () => {
    const engine = new StageEngine({ manifest, baseUrl: '/sprites' });
    engine['expression'] = 'sided_blush';
    engine['pose'] = 'pose-shy-clasp';
    engine['mouthState'] = 'open';
    const pending = engine['syncPoseMouth']();
    engine.closeMouth();
    await pending;
    expect(engine['mouth'].visible).toBe(false);
    expect(engine['mouth'].position.set).toHaveBeenLastCalledWith(0, 0);
    await engine.destroy();
  });

  it('使用当前表情和口型的偏移，不再将嘴部位置归零', () => {
    const position = method('positionMouth');
    expect(position).toContain('mouthOffsetFor(this.manifest, this.expression, this.mouthState)');
    expect(position).toContain('this.mouth.position.set(off.x, off.y)');
    expect(source).not.toMatch(/this\.mouth\.position\.set\(\s*0\s*,\s*0\s*\)/);
    expect(method('scaleParts')).not.toMatch(/\[this\.head,\s*this\.mouth\]/);
  });
});
