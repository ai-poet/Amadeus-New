import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { stageBus } from '@/app/stage/bus';
import { syncStageState, type NsgoStageSyncPayload } from './nsgo';
import { attachNsgoSceneSyncBridge, createStageSyncBridge } from './nsgoDesktopBridge';

const storage = new Map<string, string>();
vi.mock('@/app/platform/storage', () => ({
  getStorage: (key: string) => storage.get(key) ?? null,
  setStorage: (key: string, value: string) => storage.set(key, value),
}));

const stageViewSfc = readFileSync(new URL('../views/chat/StageView.vue', import.meta.url), 'utf8');
const appShellSfc = readFileSync(new URL('../AppShell.vue', import.meta.url), 'utf8');

function installNsgoCallMock(extraInfo?: Record<string, unknown>) {
  const callMock = vi.fn(async () => ({ ok: true }));
  (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__ = {
    version: 1,
    host: 'nsgo',
    platform: 'linux',
    token: 'tok-scene',
    info: { platform: 'linux', ...(extraInfo ?? {}) },
    call: callMock,
  };
  return callMock;
}

describe('stage.syncState scenePlace/sceneTime 同步', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 0, 1, 12));
    storage.clear();
    stageBus.hydrate();
  });

  afterEach(() => {
    stageBus.stopAutoTick();
    delete (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__;
    vi.useRealTimers();
  });

  it('syncStageState 与 createStageSyncBridge.pushImmediate 携带 scenePlace/sceneTime', () => {
    const callMock = installNsgoCallMock();
    const payload: NsgoStageSyncPayload = {
      skin: 'christmas',
      expression: 'happy',
      scenePlace: 'desk',
      sceneTime: 'night',
    };

    syncStageState(payload);
    expect(callMock).toHaveBeenCalledWith('stage.syncState', payload);

    callMock.mockClear();
    const bridge = createStageSyncBridge(70);
    bridge.pushImmediate({
      skin: 'default',
      expression: 'neutral',
      scenePlace: 'lounge',
      sceneTime: 'noon',
    });
    expect(callMock).toHaveBeenCalledWith('stage.syncState', {
      skin: 'default',
      expression: 'neutral',
      scenePlace: 'lounge',
      sceneTime: 'noon',
    });
  });

  it('attachNsgoSceneSyncBridge 初始化立即推送并在 stageBus.scene 变化时无节流立即推送', () => {
    const callMock = installNsgoCallMock();
    stageBus.setScene('desk', 'noon', 'manual');

    const off = attachNsgoSceneSyncBridge();
    expect(callMock).toHaveBeenCalledTimes(1);
    expect(callMock).toHaveBeenLastCalledWith('stage.syncState', {
      scenePlace: 'desk',
      sceneTime: 'noon',
    });

    // 高频 mouthLevel 节流期间，scene 变更仍必须立即推送。
    const bridge = createStageSyncBridge(70);
    bridge.pushMouthLevel(0.8, true);
    bridge.pushMouthLevel(0.6, true); // throttled

    stageBus.setScene('desk', 'night', 'manual');
    expect(callMock).toHaveBeenLastCalledWith('stage.syncState', {
      scenePlace: 'desk',
      sceneTime: 'night',
    });

    stageBus.setPlace('lounge');
    expect(callMock).toHaveBeenLastCalledWith('stage.syncState', {
      scenePlace: 'lounge',
      sceneTime: 'night',
    });

    const countBeforeOff = callMock.mock.calls.length;
    off();
    stageBus.setPlace('desk');
    expect(callMock).toHaveBeenCalledTimes(countBeforeOff);
  });

  it('非 NSGo 宿主或 pet-chat 子窗口不推送 stage.syncState', () => {
    // 非 NSGo 宿主
    const offNoHost = attachNsgoSceneSyncBridge();
    stageBus.setScene('desk', 'night', 'manual');
    offNoHost();

    // pet-chat 子窗口
    const callMock = installNsgoCallMock({ petWindow: true });
    const offPetWin = attachNsgoSceneSyncBridge();
    stageBus.setScene('lounge', 'noon', 'manual');
    offPetWin();
    expect(callMock).not.toHaveBeenCalled();
  });

  it('StageView 在 stageSync watch 之前声明 scene 并同步推送，AppShell 挂载跨路由 scene 桥', () => {
    const sceneDecl = stageViewSfc.indexOf('const scene = useStageScene()');
    const syncDecl = stageViewSfc.indexOf('const stageSync = createStageSyncBridge(');
    expect(sceneDecl).toBeGreaterThan(-1);
    expect(syncDecl).toBeGreaterThan(-1);
    expect(sceneDecl, 'scene must be declared before stageSync watch to avoid TDZ').toBeLessThan(syncDecl);

    const syncBlock = stageViewSfc.slice(syncDecl, syncDecl + 900);
    expect(syncBlock).toContain('() => scene.value.place');
    expect(syncBlock).toContain('() => scene.value.time');
    expect(syncBlock).toContain('scenePlace');
    expect(syncBlock).toContain('sceneTime');

    expect(appShellSfc).toContain('attachNsgoSceneSyncBridge()');
  });
});
