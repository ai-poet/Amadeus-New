import { readFileSync } from 'node:fs';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { stageBus } from '@/app/stage/bus';
import {
  createStageWakeUpController,
  WAKE_UP_CLIP_ID,
  WAKE_UP_INACTIVE_THRESHOLD_MS,
} from './stageWakeUp';

const stageSfc = readFileSync(new URL('./StageView.vue', import.meta.url), 'utf8');

function stubBrowserEvents(initialVisibility: 'visible' | 'hidden' = 'visible') {
  const docListeners = new Map<string, Set<() => void>>();
  const winListeners = new Map<string, Set<(e: Event) => void>>();
  let visibilityState: 'visible' | 'hidden' = initialVisibility;

  const doc = {
    get visibilityState() {
      return visibilityState;
    },
    addEventListener(type: string, fn: () => void) {
      if (!docListeners.has(type)) docListeners.set(type, new Set());
      docListeners.get(type)!.add(fn);
    },
    removeEventListener(type: string, fn: () => void) {
      docListeners.get(type)?.delete(fn);
    },
    setVisibility(next: 'visible' | 'hidden') {
      visibilityState = next;
      for (const fn of docListeners.get('visibilitychange') ?? []) fn();
    },
  };

  const win = {
    addEventListener(type: string, fn: (e: Event) => void) {
      if (!winListeners.has(type)) winListeners.set(type, new Set());
      winListeners.get(type)!.add(fn);
    },
    removeEventListener(type: string, fn: (e: Event) => void) {
      winListeners.get(type)?.delete(fn);
    },
    dispatchAppState(active: boolean) {
      const ev = { detail: { active } } as unknown as Event;
      for (const fn of winListeners.get('amadeus:appstate') ?? []) fn(ev);
    },
  };

  vi.stubGlobal('document', doc);
  vi.stubGlobal('window', win);
  return { doc, win };
}

describe('P1 唤醒触发器 stageWakeUp（visibilitychange / 主窗 show ≥5 分钟触发 wake_up）', () => {
  afterEach(() => {
    stageBus.engine = null;
    vi.unstubAllGlobals();
  });

  it('页面隐藏 ≥5 分钟后恢复可见触发 playClip(wake_up)，不足 5 分钟不触发', () => {
    const { doc } = stubBrowserEvents('visible');
    let nowMs = 1_000_000;
    const playClip = vi.fn(async () => true);
    stageBus.engine = { playClip, isPlayingClip: () => false } as unknown as NonNullable<
      typeof stageBus.engine
    >;

    const ctrl = createStageWakeUpController({ now: () => nowMs });
    const detach = ctrl.attach();

    // 不足 5 分钟（4 分 59 秒）返回可见：不触发
    doc.setVisibility('hidden');
    nowMs += WAKE_UP_INACTIVE_THRESHOLD_MS - 1000;
    doc.setVisibility('visible');
    expect(playClip).not.toHaveBeenCalled();

    // 隐藏满 5 分钟返回可见：触发一次 wake_up
    doc.setVisibility('hidden');
    nowMs += WAKE_UP_INACTIVE_THRESHOLD_MS;
    doc.setVisibility('visible');
    expect(playClip).toHaveBeenCalledTimes(1);
    expect(playClip).toHaveBeenCalledWith(WAKE_UP_CLIP_ID);

    // 再次触发 visible（未重新进入 hidden）不会重复播放
    doc.setVisibility('visible');
    expect(playClip).toHaveBeenCalledTimes(1);

    detach();
    ctrl.dispose();
  });

  it('主窗 show 事件（amadeus:appstate）与 visibilitychange 双事件到达时只播一次 wake_up', () => {
    const { doc, win } = stubBrowserEvents('visible');
    let nowMs = 2_000_000;
    const playClip = vi.fn(async () => true);

    const ctrl = createStageWakeUpController({
      getEngine: () => ({ playClip, isPlayingClip: () => false }),
      now: () => nowMs,
    });
    ctrl.attach();

    // 主窗隐藏到托盘 / 切后台
    win.dispatchAppState(false);
    nowMs += 10_000;
    doc.setVisibility('hidden'); // 不覆盖较早的 inactiveSince

    // 5 分钟后主窗 show 与 visibilitychange 紧邻到达
    nowMs += WAKE_UP_INACTIVE_THRESHOLD_MS;
    win.dispatchAppState(true);
    doc.setVisibility('visible');

    expect(playClip).toHaveBeenCalledTimes(1);
    expect(playClip).toHaveBeenCalledWith('wake_up');

    ctrl.dispose();
  });

  it('prefersReducedMotion 为 true 或正在说话/录音/唱歌/播放中时不播 wake_up', () => {
    vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: true })));
    let nowMs = 3_000_000;
    const playClip = vi.fn(async () => true);

    const reducedCtrl = createStageWakeUpController({
      getEngine: () => ({ playClip, isPlayingClip: () => false }),
      now: () => nowMs,
    });
    reducedCtrl.markInactive();
    nowMs += WAKE_UP_INACTIVE_THRESHOLD_MS + 60_000;
    expect(reducedCtrl.markActive()).toBe(false);
    expect(playClip).not.toHaveBeenCalled();

    // 关闭 reduced-motion，验证说话/录音/唱歌/已有 clip 保护
    vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: false })));
    let speaking = true;
    let recording = false;
    let emotion: 'neutral' | 'sing' = 'neutral';
    let playingClip = false;

    const busyCtrl = createStageWakeUpController({
      getEngine: () => ({ playClip, isPlayingClip: () => playingClip }),
      getEmotion: () => emotion,
      isSpeaking: () => speaking,
      isRecording: () => recording,
      now: () => nowMs,
    });

    for (const setup of [
      () => { speaking = true; recording = false; emotion = 'neutral'; playingClip = false; },
      () => { speaking = false; recording = true; emotion = 'neutral'; playingClip = false; },
      () => { speaking = false; recording = false; emotion = 'sing'; playingClip = false; },
      () => { speaking = false; recording = false; emotion = 'neutral'; playingClip = true; },
    ]) {
      setup();
      busyCtrl.markInactive();
      nowMs += WAKE_UP_INACTIVE_THRESHOLD_MS + 1000;
      expect(busyCtrl.markActive()).toBe(false);
    }
    expect(playClip).not.toHaveBeenCalled();

    // 空闲恢复正常触发
    speaking = false;
    recording = false;
    emotion = 'neutral';
    playingClip = false;
    busyCtrl.markInactive();
    nowMs += WAKE_UP_INACTIVE_THRESHOLD_MS;
    expect(busyCtrl.markActive()).toBe(true);
    expect(playClip).toHaveBeenCalledTimes(1);
    expect(playClip).toHaveBeenCalledWith('wake_up');
  });

  it('StageView 接线 createStageWakeUpController 并在挂载/卸载时 attach/dispose', () => {
    expect(stageSfc).toContain('createStageWakeUpController');
    expect(stageSfc).toContain('wakeUpController.attach()');
    expect(stageSfc).toContain('wakeUpController.dispose()');
  });
});
