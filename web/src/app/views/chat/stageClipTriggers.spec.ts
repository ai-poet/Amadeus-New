import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  createStageClipTriggersController,
  ENTER_CLIP_ID,
  isLateNightYawnTime,
  markBootLogoActive,
  markFreshLoginEntry,
  resetStageWaveHelloSessionForTests,
  TURN_SIDE_CLIP_ID,
  TURN_SIDE_COOLDOWN_MS,
  WAVE_HELLO_CLIP_ID,
  YAWN_TIRED_CLIP_ID,
  YAWN_TIRED_COOLDOWN_MS,
  YAWN_TIRED_IDLE_MS,
} from './stageClipTriggers';
import { createStageWakeUpController, WAKE_UP_INACTIVE_THRESHOLD_MS } from './stageWakeUp';

const stageSfc = readFileSync(new URL('./StageView.vue', import.meta.url), 'utf8');

describe('舞台批次 A/B 场景触发器（wave_hello / yawn_tired / turn_side）', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    resetStageWaveHelloSessionForTests();
  });

  afterEach(() => {
    resetStageWaveHelloSessionForTests();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('wave_hello：仅在已登录/已连接时本次会话首次进入舞台播一次，切页重挂不重复', () => {
    const playClip = vi.fn(async () => true);
    let loggedIn = false;
    let connected = false;

    const ctrl1 = createStageClipTriggersController({
      getEngine: () => ({ playClip, isPlayingClip: () => false }),
      isLoggedIn: () => loggedIn,
      isConnected: () => connected,
      isReducedMotion: () => false,
    });

    // 访客未登录且未连接：不触发
    expect(ctrl1.tryWaveHello()).toBe(false);
    expect(playClip).not.toHaveBeenCalled();

    // 登录后首次进入舞台：触发一次 wave_hello
    loggedIn = true;
    expect(ctrl1.tryWaveHello()).toBe(true);
    expect(playClip).toHaveBeenCalledTimes(1);
    expect(playClip).toHaveBeenCalledWith(WAVE_HELLO_CLIP_ID);

    // 同一会话内再次调用或重新挂载 StageView（新建 controller）：不再重复播
    connected = true;
    expect(ctrl1.tryWaveHello()).toBe(false);
    const ctrl2 = createStageClipTriggersController({
      getEngine: () => ({ playClip, isPlayingClip: () => false }),
      isLoggedIn: () => true,
      isConnected: () => true,
      isReducedMotion: () => false,
    });
    expect(ctrl2.tryWaveHello()).toBe(false);
    expect(playClip).toHaveBeenCalledTimes(1);

    ctrl1.dispose();
    ctrl2.dispose();
  });

  it('yawn_tired：仅在本地时间 23:00–02:00 且舞台可见并空闲 ≥3 分钟时触发，30 分钟冷却不重复', () => {
    // 边界时间段判定
    expect(isLateNightYawnTime(new Date(2026, 11, 30, 22, 59, 0))).toBe(false);
    expect(isLateNightYawnTime(new Date(2026, 11, 30, 23, 0, 0))).toBe(true);
    expect(isLateNightYawnTime(new Date(2026, 11, 30, 23, 45, 0))).toBe(true);
    expect(isLateNightYawnTime(new Date(2026, 11, 31, 0, 0, 0))).toBe(true);
    expect(isLateNightYawnTime(new Date(2026, 11, 31, 1, 59, 0))).toBe(true);
    expect(isLateNightYawnTime(new Date(2026, 11, 31, 2, 0, 0))).toBe(false);
    expect(isLateNightYawnTime(new Date(2026, 11, 30, 14, 0, 0))).toBe(false);

    let nowMs = new Date(2026, 11, 30, 22, 50, 0).getTime();
    let visible = true;
    let focusing = false;
    const playClip = vi.fn(async () => true);

    const ctrl = createStageClipTriggersController({
      getEngine: () => ({ playClip, isPlayingClip: () => false }),
      isVisible: () => visible,
      isFocusing: () => focusing,
      isReducedMotion: () => false,
      now: () => nowMs,
    });

    // 22:55 空闲 5 分钟：未进入 23:00 深夜段，不触发
    nowMs += 5 * 60 * 1000;
    expect(ctrl.checkYawnTired()).toBe(false);
    expect(playClip).not.toHaveBeenCalled();

    // 23:01 刚有交互，空闲不足 3 分钟：不触发
    nowMs = new Date(2026, 11, 30, 23, 1, 0).getTime();
    ctrl.recordActivity();
    nowMs += YAWN_TIRED_IDLE_MS - 10_000;
    expect(ctrl.checkYawnTired()).toBe(false);

    // 空闲满 3 分钟（23:04）且舞台不可见或专注中：不触发
    nowMs += 15_000;
    visible = false;
    expect(ctrl.checkYawnTired()).toBe(false);
    visible = true;
    focusing = true;
    expect(ctrl.checkYawnTired()).toBe(false);

    // 空闲满 3 分钟、可见、非专注：触发 yawn_tired
    focusing = false;
    expect(ctrl.checkYawnTired()).toBe(true);
    expect(playClip).toHaveBeenCalledTimes(1);
    expect(playClip).toHaveBeenLastCalledWith(YAWN_TIRED_CLIP_ID);

    // 30 分钟冷却内不重复触发（即使进入次日 00:15 仍在深夜段）
    nowMs += 15 * 60 * 1000;
    expect(ctrl.checkYawnTired()).toBe(false);
    expect(playClip).toHaveBeenCalledTimes(1);

    // 超过 30 分钟冷却且仍在 23:00–02:00（23:35）且空闲：再次触发
    nowMs += YAWN_TIRED_COOLDOWN_MS;
    expect(ctrl.checkYawnTired()).toBe(true);
    expect(playClip).toHaveBeenCalledTimes(2);

    // 到 02:00 后不再触发
    nowMs = new Date(2026, 11, 31, 2, 5, 0).getTime();
    expect(ctrl.checkYawnTired()).toBe(false);
    expect(playClip).toHaveBeenCalledTimes(2);

    ctrl.dispose();
  });

  it('turn_side：dialog.focusInput 与主窗短时唤起触发，带冷却且不与 wake_up 冲突', () => {
    let nowMs = 500_000;
    let engineReady = false;
    const playClip = vi.fn(async () => true);

    const ctrl = createStageClipTriggersController({
      getEngine: () => (engineReady ? { playClip, isPlayingClip: () => false } : null),
      isLoggedIn: () => false,
      isConnected: () => false,
      isReducedMotion: () => false,
      now: () => nowMs,
    });

    // 引擎未就绪时收到 dialog.focusInput，支持排队到 onEngineReady 后播放
    expect(ctrl.triggerTurnSide({ queueIfNotReady: true })).toBe(false);
    engineReady = true;
    ctrl.onEngineReady();
    expect(playClip).toHaveBeenCalledTimes(1);
    expect(playClip).toHaveBeenLastCalledWith(TURN_SIDE_CLIP_ID);

    // 冷却期内连发 dialog.focusInput / 唤起不重复播
    nowMs += 2000;
    expect(ctrl.triggerTurnSide()).toBe(false);
    expect(ctrl.onShortWindowReactivate(10_000)).toBe(false);
    expect(playClip).toHaveBeenCalledTimes(1);

    // 冷却过后，与 stageWakeUp 协作：短时隐藏（<5min）走 onShortReactivate → turn_side；长时隐藏（≥5min）走 wake_up 不触发 turn_side
    nowMs += TURN_SIDE_COOLDOWN_MS + 1000;
    const wakeUp = createStageWakeUpController({
      getEngine: () => ({ playClip, isPlayingClip: () => false }),
      now: () => nowMs,
      isReducedMotion: () => false,
      onShortReactivate: (elapsedMs) => {
        ctrl.onShortWindowReactivate(elapsedMs);
      },
    });

    // 短时失焦 300ms（抖动）不触发
    wakeUp.markInactive();
    nowMs += 300;
    expect(wakeUp.markActive()).toBe(false);
    expect(playClip).toHaveBeenCalledTimes(1);

    // 短时后台 10 秒恢复可见 → 不播 wake_up，播 turn_side
    wakeUp.markInactive();
    nowMs += 10_000;
    expect(wakeUp.markActive()).toBe(false);
    expect(playClip).toHaveBeenCalledTimes(2);
    expect(playClip).toHaveBeenLastCalledWith(TURN_SIDE_CLIP_ID);

    // 冷却后长时后台 ≥5 分钟恢复可见 → 只播 wake_up，不触发 turn_side
    nowMs += TURN_SIDE_COOLDOWN_MS + 1000;
    wakeUp.markInactive();
    nowMs += WAKE_UP_INACTIVE_THRESHOLD_MS + 1000;
    expect(wakeUp.markActive()).toBe(true);
    expect(playClip).toHaveBeenCalledTimes(3);
    expect(playClip).toHaveBeenLastCalledWith('wake_up');

    wakeUp.dispose();
    ctrl.dispose();
  });

  it('enter 片段接线：AmBootLogo 显示期间不早播，退场或新登录后首播 enter（不叠播 wave_hello），缺失回落 wave_hello', async () => {
    const playClip = vi.fn(async () => true);

    // 1. 冷启动 AmBootLogo 仍在显示：延迟播放
    markBootLogoActive(true);
    const ctrl1 = createStageClipTriggersController({
      getEngine: () => ({ playClip, isPlayingClip: () => false, hasClip: (id) => id === ENTER_CLIP_ID || id === WAVE_HELLO_CLIP_ID }),
      isLoggedIn: () => true,
      isConnected: () => true,
      isReducedMotion: () => false,
      enableYawnTimer: false,
    });

    expect(ctrl1.tryEntryIntro()).toBe(false);
    expect(playClip).not.toHaveBeenCalled();

    // AmBootLogo 退场后：首播 enter，后续再调 tryWaveHello 绝不重叠
    markBootLogoActive(false);
    expect(ctrl1.tryEntryIntro()).toBe(true);
    expect(playClip).toHaveBeenCalledTimes(1);
    expect(playClip).toHaveBeenCalledWith(ENTER_CLIP_ID);
    expect(ctrl1.tryWaveHello()).toBe(false);
    expect(playClip).toHaveBeenCalledTimes(1);
    ctrl1.dispose();

    // 2. 新登录后首次进入舞台，但 manifest 缺少 enter（如圣诞皮肤）→ 回落 wave_hello
    resetStageWaveHelloSessionForTests();
    markFreshLoginEntry();
    const playClip2 = vi.fn(async () => true);
    const ctrl2 = createStageClipTriggersController({
      getEngine: () => ({ playClip: playClip2, isPlayingClip: () => false, hasClip: (id) => id === WAVE_HELLO_CLIP_ID }),
      isLoggedIn: () => true,
      isConnected: () => true,
      isReducedMotion: () => false,
      enableYawnTimer: false,
    });
    expect(ctrl2.tryEntryIntro()).toBe(true);
    expect(playClip2).toHaveBeenCalledTimes(1);
    expect(playClip2).toHaveBeenCalledWith(WAVE_HELLO_CLIP_ID);
    ctrl2.dispose();
  });

  it('StageView 接线 stageClipTriggers、enter 入场、5 向 gaze 纵轴与 focus syncIdleState', () => {
    expect(stageSfc).toContain('createStageClipTriggersController');
    expect(stageSfc).toContain('clipTriggers.attach()');
    expect(stageSfc).toContain('clipTriggers.dispose()');
    expect(stageSfc).toContain('clipTriggers.onEngineReady()');
    expect(stageSfc).toContain('clipTriggers.tryEntryIntro()');
    expect(stageSfc).toContain('clipTriggers.tryWaveHello()');
    expect(stageSfc).toContain('clipTriggers.triggerTurnSide');
    expect(stageSfc).toContain('clipTriggers.onShortWindowReactivate');
    expect(stageSfc).toContain('focusVisualHandler.syncIdleState');
    expect(stageSfc).toContain('gazeController.setAllowedVertical');
  });
});
