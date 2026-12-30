import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { effectScope } from 'vue';
import { toggleAutoTime, useStageScene } from '@/app/composables/useStageScene';
import { stageBus, type SceneState } from './bus';
import { StageEngine } from './StageEngine';
import { SPRITES_BASE } from './manifest';

const storage = new Map<string, string>();
vi.mock('@/app/platform/storage', () => ({
  getStorage: (key: string) => storage.get(key) ?? null,
  setStorage: (key: string, value: string) => storage.set(key, value),
}));

// 背景不需要 WebGL；只替代构造立绘图层时用到的 Pixi 对象。
vi.mock('pixi8', () => ({
  Container: class { addChild() {} },
  Sprite: class {},
}));

function expectSaved(scene: SceneState) {
  expect(stageBus.scene).toEqual(scene);
  expect(Object.fromEntries(storage)).toMatchObject({
    'stage.scenePlace': scene.place,
    'stage.sceneTime': scene.time,
    'stage.sceneMode': scene.mode,
  });
}

describe('舞台场景', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 0, 1, 12));
    storage.clear();
    stageBus.hydrate();
  });

  afterEach(() => {
    stageBus.stopAutoTick();
    vi.useRealTimers();
  });

  it('手动切时段和切地点分别保存并广播完整快照，退订后不再通知', () => {
    const listener = vi.fn();
    const off = stageBus.onSceneChange(listener);
    stageBus.setScene('desk', 'night', 'manual');
    expectSaved({ place: 'desk', time: 'night', mode: 'manual' });
    stageBus.setPlace('lounge');
    expectSaved({ place: 'lounge', time: 'night', mode: 'manual' });
    off();
    stageBus.setPlace('desk');
    expect(listener.mock.calls).toEqual([
      [{ place: 'desk', time: 'night', mode: 'manual' }],
      [{ place: 'lounge', time: 'night', mode: 'manual' }],
    ]);
  });

  it('切回自动立即对齐系统时间，切地点仍保持自动，关闭时固定当前时段', () => {
    stageBus.setScene('lounge', 'night', 'manual');
    const listener = vi.fn();
    const off = stageBus.onSceneChange(listener);
    toggleAutoTime(true);
    off();
    expectSaved({ place: 'lounge', time: 'noon', mode: 'auto' });
    expect(listener).toHaveBeenCalledWith(stageBus.scene);
    stageBus.setPlace('desk');
    expectSaved({ place: 'desk', time: 'noon', mode: 'auto' });
    toggleAutoTime(false);
    expectSaved({ place: 'desk', time: 'noon', mode: 'manual' });
  });

  it.each([
    ['manual', 'night', 'night'],
    ['manual', 'morning', 'noon'],
    ['manual', 'dusk', 'night'],
    ['auto', 'night', 'noon'],
  ])('hydrate 恢复地点并按 %s 模式把 %s 解析为 %s，通知已挂载的屏幕', (mode, saved, time) => {
    storage.set('stage.scenePlace', 'desk');
    storage.set('stage.sceneTime', saved);
    storage.set('stage.sceneMode', mode);
    const listener = vi.fn();
    const off = stageBus.onSceneChange(listener);
    stageBus.hydrate();
    off();
    expect(stageBus.scene).toEqual({ place: 'desk', time, mode });
    expect(listener).toHaveBeenCalledWith(stageBus.scene);
  });

  it.each([
    [6, 'noon'],
    [18, 'night'],
  ] as const)('自动模式跨过 %i 点时刷新一次，手动模式不受定时器影响', (hour, time) => {
    vi.setSystemTime(new Date(2026, 0, 1, hour - 1, 59));
    stageBus.useAutoTime();
    stageBus.startAutoTick();
    const listener = vi.fn();
    const off = stageBus.onSceneChange(listener);
    vi.advanceTimersByTime(120_000);
    off();
    expectSaved({ place: 'lounge', time, mode: 'auto' });
    expect(listener).toHaveBeenCalledTimes(1);
    expect(listener).toHaveBeenCalledWith(stageBus.scene);
    stageBus.setScene('desk', time, 'manual');
    vi.setSystemTime(new Date(2026, 0, 1, hour + 12));
    vi.advanceTimersByTime(60_000);
    expectSaved({ place: 'desk', time, mode: 'manual' });
  });

  it('各屏从最新场景起步；路由重叠时同步更新，卸载一屏不影响另一屏', () => {
    stageBus.setScene('desk', 'night', 'manual');
    const stage = effectScope();
    const call = effectScope();
    const first = stage.run(useStageScene)!;
    expect(first.value).toEqual(stageBus.scene);
    const second = call.run(useStageScene)!;
    stageBus.setPlace('lounge');
    expect(first.value).toEqual(stageBus.scene);
    expect(second.value).toEqual(stageBus.scene);
    stage.stop();
    stageBus.useAutoTime();
    expect(first.value).toEqual({ place: 'lounge', time: 'night', mode: 'manual' });
    expect(second.value).toEqual({ place: 'lounge', time: 'noon', mode: 'auto' });
    call.stop();
  });

  it('stageBus.display.idleAmbient 默认 true，支持持久化并在老存储缺字段时自动回落 true', () => {
    expect(stageBus.display.idleAmbient).toBe(true);

    const changes: boolean[] = [];
    const off = stageBus.onDisplayChange((p) => changes.push(p.idleAmbient));
    stageBus.setDisplay({ idleAmbient: false });
    expect(stageBus.display.idleAmbient).toBe(false);
    expect(changes).toEqual([false]);
    off();

    // 重新 hydrate 恢复 false
    stageBus.hydrate();
    expect(stageBus.display.idleAmbient).toBe(false);

    // 老版本存储无 idleAmbient / tapTouch 字段时回落 true
    storage.set('stage.display', JSON.stringify({ autoBlink: true, breathing: false, lipSync: true }));
    stageBus.hydrate();
    expect(stageBus.display).toEqual({
      autoBlink: true,
      breathing: false,
      lipSync: true,
      idleAmbient: true,
      tapTouch: true,
    });

    stageBus.setDisplay({ tapTouch: false });
    stageBus.hydrate();
    expect(stageBus.display.tapTouch).toBe(false);
  });
});

it('StageEngine 在立绘挂载前就能按清单将同一背景 img 切换到四种场景', () => {
  const manifest = JSON.parse(readFileSync(new URL('../../../public/sprites/manifest.json', import.meta.url), 'utf8'));
  const engine = new StageEngine({ baseUrl: SPRITES_BASE, manifest });
  const image = { src: '' } as HTMLImageElement;
  for (const place of ['desk', 'lounge'] as const) {
    for (const time of ['noon', 'night'] as const) {
      engine.setScene(place, time, image);
      expect(image.src).toBe(`/sprites/backgrounds/${place}-${time}.webp`);
    }
  }
});
