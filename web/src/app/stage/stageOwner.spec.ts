import { afterEach, expect, it, vi } from 'vitest';
import { syncStageState } from '@/app/platform/nsgo';
import type { StageEngine } from './StageEngine';
import { StageOwner, type PlayCue } from './stageOwner';

vi.mock('@/app/platform/nsgo', () => ({ syncStageState: vi.fn() }));
afterEach(() => vi.unstubAllGlobals());

it('接管拉取当前进度，去重旧消息，镜像不回送 start，完成后通知停止', async () => {
  vi.stubGlobal('document', { visibilityState: 'visible' });
  const owner = new StageOwner(() => 'default', vi.fn());
  const engine = {
    setIdleOwner: vi.fn(), setLowPower: vi.fn(), hasClip: () => true,
    playClip: vi.fn(async () => true), stopClip: vi.fn(),
  };
  owner.bind(engine as unknown as StageEngine);
  const cue: PlayCue = { v: 1, ownerEpoch: 3, seq: 7, id: 'wave_hello', skin: 'default',
    elapsedMs: 750, issuedAtMs: 1, seed: 42, reason: 'gesture', action: 'start' };
  const s = { owner: 'web' as const, ownerEpoch: 3, clipSeq: 7, lowPower: false,
    petBusy: false, history: { seed: 42, recent: [], until: {} }, cue };
  owner.receive(s);
  owner.receive(s);
  expect(engine.playClip).toHaveBeenCalledTimes(1);
  expect(engine.playClip).toHaveBeenCalledWith(cue.id, expect.objectContaining({ elapsedMs: 750 }));
  expect(owner.policy.history.seed).toBe(42);
  owner.publish(cue.id);
  expect(syncStageState).toHaveBeenCalledTimes(1);
  owner.publish(null);
  expect(syncStageState).toHaveBeenLastCalledWith(expect.objectContaining({
    cue: expect.objectContaining({ action: 'stop', ownerEpoch: 3, seq: 8 }),
  }));
  owner.receive({ ...s, owner: 'pet', ownerEpoch: 4 });
  expect(owner.owns()).toBe(false);
  owner.receive({ ...s, ownerEpoch: 5 });
  expect(owner.owns()).toBe(true);
  expect(engine.playClip).toHaveBeenCalledTimes(1);
  owner.receive({ ...s, ownerEpoch: 5, petBusy: true });
  expect(owner.owns()).toBe(false);
});

it('重建画布保留序号，只续播当前快照一次，拖动立即停止', () => {
  vi.stubGlobal('document', { visibilityState: 'visible' });
  const owner = new StageOwner(() => 'default', vi.fn());
  const engine = {
    setIdleOwner: vi.fn(), setLowPower: vi.fn(), hasClip: () => true,
    playClip: vi.fn(async () => true), stopClip: vi.fn(),
  };
  const cue: PlayCue = { v: 1, ownerEpoch: 4, seq: 9, id: 'wave_hello', skin: 'default',
    elapsedMs: 300, issuedAtMs: 1, seed: 8, reason: 'gesture', action: 'start' };
  const snapshot = { owner: 'web' as const, ownerEpoch: 4, clipSeq: 9, lowPower: false,
    petBusy: false, history: { seed: 8, recent: [], until: {} }, cue };
  owner.receive(snapshot);
  owner.bind(engine as unknown as StageEngine);
  owner.receive({ ...snapshot, clipSeq: 8, cue: { ...cue, seq: 8 } });
  expect(engine.playClip).not.toHaveBeenCalled();
  owner.receive(snapshot);
  owner.receive(snapshot);
  expect(engine.playClip).toHaveBeenCalledOnce();
  owner.receive({ ...snapshot, petBusy: true });
  expect(engine.stopClip).toHaveBeenCalledOnce();
  expect(owner.owns()).toBe(false);
});

it('重建画布续播 fullFrame loop idle 片段时保留单次播放语义（loop:false），直接调用仍可循环', () => {
  vi.stubGlobal('document', { visibilityState: 'visible' });
  const owner = new StageOwner(() => 'default', vi.fn());
  const engine = {
    setIdleOwner: vi.fn(), setLowPower: vi.fn(), hasClip: () => true,
    getClipEntry: (id: string) => id === 'window_idle'
      ? { kind: 'frames', frames: ['clips/window_idle/f00.webp'], fps: 8, loop: true, fullFrame: true }
      : null,
    playClip: vi.fn(async () => true), stopClip: vi.fn(),
  };
  const cue: PlayCue = { v: 1, ownerEpoch: 6, seq: 12, id: 'window_idle', skin: 'default',
    elapsedMs: 750, issuedAtMs: 1, seed: 4, reason: 'idle', action: 'start' };
  const snapshot = { owner: 'web' as const, ownerEpoch: 6, clipSeq: 12, lowPower: false,
    petBusy: false, history: { seed: 4, recent: [], until: {} }, cue };
  owner.bind(engine as unknown as StageEngine);
  owner.receive(snapshot);
  expect(engine.playClip).toHaveBeenCalledWith('window_idle', expect.objectContaining({
    elapsedMs: 750, managedCooldown: true, interruptOnSpeech: true, loop: false,
  }));
});
