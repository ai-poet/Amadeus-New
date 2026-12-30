import { existsSync, readFileSync } from 'node:fs';
import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { onToast, type ToastPayload } from '@/app/platform/feedback';
import type { Emotion } from '@/app/services/websocket/types';
import { stageBus } from '@/app/stage/bus';
import {
  DEFAULT_FOCUS_SECONDS,
  FOCUS_BREAK_QUOTES,
  resetFocusRuntimeForTests,
  useAmFocusStore,
} from '@/app/stores/focus';
import {
  registerWindowTransitions,
  resetWindowTransitionForTests,
  windowTransitionState,
} from '@/app/composables/useWindowTransition';
import {
  attachFocusCompanionCoordinator,
  createStageFocusVisualHandler,
  FOCUS_IDLE_LOOP_CLIP,
  FOCUS_WRITE_LOOP_CLIP,
} from './stageFocus';

const stageSfc = readFileSync(new URL('./StageView.vue', import.meta.url), 'utf8');
const appShellSfc = readFileSync(new URL('../../AppShell.vue', import.meta.url), 'utf8');

function createMemoryStorage(): Storage {
  const data = new Map<string, string>();
  return {
    get length() {
      return data.size;
    },
    clear() {
      data.clear();
    },
    getItem(k: string) {
      return data.has(k) ? data.get(k)! : null;
    },
    key(i: number) {
      return Array.from(data.keys())[i] ?? null;
    },
    removeItem(k: string) {
      data.delete(k);
    },
    setItem(k: string, v: string) {
      data.set(k, String(v));
    },
  };
}

describe('E3 StageView 专注胶囊与桌宠联动', () => {
  let nsgoCallMock: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 11, 29, 14, 0, 0, 0));
    vi.stubGlobal('localStorage', createMemoryStorage());
    nsgoCallMock = vi.fn(async () => ({ supported: true, visible: true }));
    (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__ = {
      version: 1,
      host: 'nsgo',
      platform: 'linux',
      call: nsgoCallMock,
    };
    resetFocusRuntimeForTests();
    setActivePinia(createPinia());
  });

  afterEach(() => {
    stageBus.engine = null;
    resetFocusRuntimeForTests();
    resetWindowTransitionForTests();
    delete (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__;
    vi.unstubAllGlobals();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('进入休息时驱动舞台 stretch 动作、happy 表情、红莉栖字幕与轻提示音，完成后恢复原表情', () => {
    const playMotion = vi.fn(async () => '');
    const resetIdleTimer = vi.fn();
    stageBus.engine = { playMotion, resetIdleTimer } as unknown as NonNullable<typeof stageBus.engine>;

    let emotion: Emotion = 'neutral';
    const setEmotion = vi.fn((e: Emotion) => {
      emotion = e;
    });
    const subtitles: Array<{ text: string; fading: boolean }> = [];
    const playAudio = vi.fn();

    const visual = createStageFocusVisualHandler({
      getEmotion: () => emotion,
      setEmotion,
      isSpeaking: () => false,
      isRecording: () => false,
      onSubtitle: (text, fading) => subtitles.push({ text, fading }),
      playAudio,
    });

    visual.handle({
      seq: 1,
      kind: 'focus-complete',
      quote: FOCUS_BREAK_QUOTES[0],
      summaryText: '今天已经和你一起专注 25 分钟了（完成 1 轮）。',
      todayFocusSeconds: DEFAULT_FOCUS_SECONDS,
      sessions: 1,
      elapsedSeconds: DEFAULT_FOCUS_SECONDS,
      focusMinutes: 25,
      breakMinutes: 5,
    });

    expect(playMotion).toHaveBeenCalledWith('stretch');
    expect(resetIdleTimer).toHaveBeenCalledTimes(1);
    expect(setEmotion).toHaveBeenCalledWith('happy');
    expect(playAudio).toHaveBeenCalledWith('nice.ogg', { volume: 0.3 });
    expect(subtitles[0]).toEqual({ text: FOCUS_BREAK_QUOTES[0], fading: false });

    vi.advanceTimersByTime(6200);
    expect(subtitles.at(-1)).toEqual({ text: '', fading: false });
    expect(emotion).toBe('neutral');

    // 休息结束回到专注：触发 salute 动作与字幕
    playMotion.mockClear();
    visual.handle({
      seq: 2,
      kind: 'break-end',
      quote: '休息结束，切回专注模式。下一轮也稳稳推进吧。',
      summaryText: '今天已经和你一起专注 25 分钟了（完成 1 轮）。',
      todayFocusSeconds: DEFAULT_FOCUS_SECONDS,
      sessions: 1,
      elapsedSeconds: 0,
      focusMinutes: 25,
      breakMinutes: 5,
    });
    expect(playMotion).toHaveBeenCalledWith('salute');
    expect(subtitles.at(-1)?.text).toContain('休息结束');

    visual.dispose();
  });

  it('attachFocusCompanionCoordinator 在专注开始与进入休息时发 toast 并调用 pet.control bubble', () => {
    const toasts: ToastPayload[] = [];
    const offToast = onToast((t) => toasts.push(t));
    const detach = attachFocusCompanionCoordinator();
    const store = useAmFocusStore();

    store.start();
    expect(toasts.some((t) => t.text.includes('进入专注模式') && t.text.includes('Lo-Fi'))).toBe(true);
    expect(nsgoCallMock).toHaveBeenCalledWith(
      'pet.control',
      expect.objectContaining({
        action: 'bubble',
        emotion: 'normal',
      }),
    );

    nsgoCallMock.mockClear();
    vi.advanceTimersByTime(DEFAULT_FOCUS_SECONDS * 1000);
    expect(toasts.some((t) => t.kind === 'success' && t.text.includes('25 分钟'))).toBe(true);
    expect(nsgoCallMock).toHaveBeenCalledWith(
      'stage.syncState',
      expect.objectContaining({ focus: false, focusMinutes: 25, focusSessions: 1, focusPhase: 'break' }),
    );
    expect(nsgoCallMock).toHaveBeenCalledWith(
      'pet.control',
      expect.objectContaining({
        action: 'bubble',
        emotion: 'happy',
        durationMs: 6500,
      }),
    );

    detach();
    offToast();
  });

  it('StageView 渲染顶部右上专注胶囊、休息态区分样式、按钮、窄屏适配与贴纸资源', () => {
    // 顶部右上专注胶囊与核心按钮
    for (const token of [
      'data-testid="stage-focus-dock"',
      'data-testid="stage-focus-pill"',
      'data-testid="focus-start-btn"',
      'data-testid="focus-pause-btn"',
      'data-testid="focus-resume-btn"',
      'data-testid="focus-skip-btn"',
      'data-testid="focus-stop-btn"',
      'data-testid="focus-timer"',
      'data-testid="focus-status-label"',
      'data-testid="stage-focus-panel"',
      'data-testid="focus-stats"',
      'stage__focus-pill--focus',
      'stage__focus-pill--break',
      'stage__focus-pill--paused',
      'focus: isFocusing',
      '/stickers/focus/focus-badge.png',
      '/stickers/focus/focus-coffee.png',
      '/stickers/focus/lofi-window.png',
      '@media (max-width: 420px)',
    ]) {
      expect(stageSfc, `StageView missing ${token}`).toContain(token);
    }

    // 确认三张专注贴纸已拷入 web/public/stickers/focus/
    for (const name of ['focus-badge.png', 'focus-coffee.png', 'lofi-window.png']) {
      const p = new URL(`../../../../public/stickers/focus/${name}`, import.meta.url);
      expect(existsSync(p), `missing sticker ${name}`).toBe(true);
    }

    // AppShell 挂载全局专注协调器
    expect(appShellSfc).toContain('attachFocusCompanionCoordinator');
  });

  it('E3 专注 AI 片段链路：开始→sit_down→idle_loop(loop:true)→忙碌打断/空闲恢复→休息 stretch→结束 stopClip+stand_up', async () => {
    let activeClip: string | null = null;
    let sitDownComplete: ((reason: 'finished' | 'stopped' | 'cancelled' | 'error') => void) | undefined;

    const playClip = vi.fn(async (id: string, opts?: { loop?: boolean; onComplete?: (r: 'finished' | 'stopped' | 'cancelled' | 'error') => void }) => {
      activeClip = id;
      if (id === 'sit_down') {
        sitDownComplete = opts?.onComplete;
      }
      return true;
    });
    const stopClip = vi.fn(() => {
      activeClip = null;
    });
    const playMotion = vi.fn(async () => '');

    const engine = {
      playClip,
      stopClip,
      playMotion,
      isPlayingClip: () => activeClip !== null,
      get currentClip() {
        return activeClip;
      },
    };

    let emotion: Emotion = 'neutral';
    const visual = createStageFocusVisualHandler({
      getEngine: () => engine,
      getEmotion: () => emotion,
      setEmotion: (e) => { emotion = e; },
      isSpeaking: () => false,
      isRecording: () => false,
      onSubtitle: () => {},
      playAudio: vi.fn(),
      isReducedMotion: () => false,
    });

    const baseEv = {
      seq: 1,
      quote: '好了，计时开始。',
      summaryText: '今天已经和你一起专注 25 分钟了（完成 1 轮）。',
      todayFocusSeconds: DEFAULT_FOCUS_SECONDS,
      sessions: 1,
      elapsedSeconds: DEFAULT_FOCUS_SECONDS,
      focusMinutes: 25,
      breakMinutes: 5,
    };

    // 1. 开始专注 → playClip('sit_down')
    visual.handle({ ...baseEv, kind: 'focus-start' });
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledWith('sit_down', expect.objectContaining({ onComplete: expect.any(Function) }));

    // sit_down 尚未播完时 syncIdleState 不会抢播 idle_loop
    visual.syncIdleState({ focusing: true, busy: false });
    expect(playClip).toHaveBeenCalledTimes(1);

    // 2. sit_down 正常结束后 → 优先播 focus_write_loop({ loop: true, interruptOnSpeech: true })
    activeClip = null;
    sitDownComplete?.('finished');
    await Promise.resolve();
    expect(playClip).toHaveBeenLastCalledWith(FOCUS_WRITE_LOOP_CLIP, {
      loop: true,
      interruptOnSpeech: true,
    });
    expect(activeClip).toBe(FOCUS_WRITE_LOOP_CLIP);

    // 3. 说话/忙碌时停播循环，恢复空闲后重新播 focus_write_loop
    visual.syncIdleState({ focusing: true, busy: true });
    expect(stopClip).toHaveBeenCalledTimes(1);
    expect(activeClip).toBeNull();

    visual.syncIdleState({ focusing: true, busy: false });
    await Promise.resolve();
    expect(playClip).toHaveBeenLastCalledWith(FOCUS_WRITE_LOOP_CLIP, {
      loop: true,
      interruptOnSpeech: true,
    });
    expect(activeClip).toBe(FOCUS_WRITE_LOOP_CLIP);

    // 4. 专注完成进入休息 → stopClip() 后 playClip('stretch')
    stopClip.mockClear();
    playClip.mockClear();
    visual.handle({ ...baseEv, kind: 'focus-complete', quote: FOCUS_BREAK_QUOTES[0] });
    await Promise.resolve();
    expect(stopClip).toHaveBeenCalledTimes(1);
    expect(playClip).toHaveBeenCalledWith('stretch');
    expect(playMotion).not.toHaveBeenCalled();

    // 5. 休息结束回到专注，若 sit_down 不存在则直接进入 focus_write_loop
    playClip.mockImplementationOnce(async () => false);
    activeClip = null;
    visual.handle({ ...baseEv, kind: 'break-end', quote: '休息结束' });
    await Promise.resolve();
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledWith('sit_down', expect.any(Object));
    expect(playClip).toHaveBeenLastCalledWith(FOCUS_WRITE_LOOP_CLIP, {
      loop: true,
      interruptOnSpeech: true,
    });

    // 6. 主动结束（wasFocusing=true）→ 先 stopClip() 再 playClip('stand_up')
    const order: string[] = [];
    stopClip.mockImplementation(() => {
      order.push('stopClip');
      activeClip = null;
    });
    playClip.mockImplementation(async (id: string) => {
      order.push(`playClip:${id}`);
      activeClip = id;
      return true;
    });
    visual.handle({ ...baseEv, kind: 'stop' });
    await Promise.resolve();
    expect(order).toEqual(['stopClip', 'playClip:stand_up']);

    visual.dispose();
  });

  it('D6 + Phase 2/3：focus_write_loop 缺失回退 idle_loop；break→stop 不误播 stand_up/focus_exit；离开专注播 focus_exit', async () => {
    registerWindowTransitions({
      focus_exit: {
        kind: 'video',
        src: 'transition/focus_exit.webm',
        durationMs: 833,
        alpha: true,
      },
    });

    let activeClip: string | null = null;
    const playClip = vi.fn(async (id: string) => {
      if (id === FOCUS_WRITE_LOOP_CLIP) return false;
      activeClip = id;
      return true;
    });
    const stopClip = vi.fn(() => {
      activeClip = null;
    });
    let emotion: Emotion = 'neutral';

    const visual = createStageFocusVisualHandler({
      getEngine: () => ({
        playClip,
        stopClip,
        playMotion: vi.fn(async () => ''),
        isPlayingClip: () => activeClip !== null,
        hasClip: (id: string) => id !== FOCUS_WRITE_LOOP_CLIP,
        get currentClip() {
          return activeClip;
        },
      }),
      getEmotion: () => emotion,
      setEmotion: (e) => { emotion = e; },
      isSpeaking: () => false,
      isRecording: () => false,
      onSubtitle: () => {},
      playAudio: vi.fn(),
      isReducedMotion: () => false,
    });

    const baseEv = {
      seq: 1,
      quote: '开始专注',
      summaryText: '今天专注了 25 分钟。',
      todayFocusSeconds: DEFAULT_FOCUS_SECONDS,
      sessions: 1,
      elapsedSeconds: 30,
      focusMinutes: 25,
      breakMinutes: 5,
    };

    // 1. manifest 缺 focus_write_loop（hasClip 返回 false）→ 直接回退 idle_loop
    visual.syncIdleState({ focusing: true, busy: false });
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledWith(FOCUS_IDLE_LOOP_CLIP, {
      loop: true,
      interruptOnSpeech: true,
    });

    // 2. focus → break（focus-complete，wasFocusing=true）→ 播 focus_exit + stretch
    playClip.mockClear();
    visual.handle({ ...baseEv, kind: 'focus-complete' });
    expect(windowTransitionState.activeId).toBe('focus_exit');
    expect(playClip).toHaveBeenCalledWith('stretch');
    vi.advanceTimersByTime(833);
    expect(windowTransitionState.activeId).toBeNull();

    // 3. break → stop（wasFocusing=false）→ 绝不误播 stand_up 或 focus_exit
    playClip.mockClear();
    visual.handle({ ...baseEv, kind: 'stop', elapsedSeconds: 300 });
    await Promise.resolve();
    expect(playClip).not.toHaveBeenCalledWith('stand_up');
    expect(windowTransitionState.activeId).toBeNull();

    // 4. focus → stop 但 elapsedSeconds < 5s → 播 stand_up，不播 focus_exit
    visual.syncIdleState({ focusing: true, busy: false });
    playClip.mockClear();
    visual.handle({ ...baseEv, kind: 'stop', elapsedSeconds: 3 });
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledWith('stand_up');
    expect(windowTransitionState.activeId).toBeNull();

    // 5. focus → stop 且 elapsedSeconds >= 5s → 同时播 focus_exit 与 stand_up
    visual.syncIdleState({ focusing: true, busy: false });
    playClip.mockClear();
    visual.handle({ ...baseEv, kind: 'stop', elapsedSeconds: 120 });
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledWith('stand_up');
    expect(windowTransitionState.activeId).toBe('focus_exit');

    visual.dispose();
  });

  it('E3 专注在 stretch 片段缺失时静默回落 playMotion(stretch) + happy 表情，不崩', async () => {
    const playClip = vi.fn(async () => false);
    const stopClip = vi.fn();
    const playMotion = vi.fn(async () => '');
    let emotion: Emotion = 'neutral';

    const visual = createStageFocusVisualHandler({
      getEngine: () => ({ playClip, stopClip, playMotion, isPlayingClip: () => false }),
      getEmotion: () => emotion,
      setEmotion: (e) => { emotion = e; },
      isSpeaking: () => false,
      isRecording: () => false,
      onSubtitle: () => {},
      playAudio: vi.fn(),
      isReducedMotion: () => false,
    });

    visual.handle({
      seq: 1,
      kind: 'focus-complete',
      quote: FOCUS_BREAK_QUOTES[0],
      summaryText: '摘要',
      todayFocusSeconds: DEFAULT_FOCUS_SECONDS,
      sessions: 1,
      elapsedSeconds: DEFAULT_FOCUS_SECONDS,
      focusMinutes: 25,
      breakMinutes: 5,
    });
    await Promise.resolve();
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledWith('stretch');
    expect(playMotion).toHaveBeenCalledWith('stretch');
    expect(emotion).toBe('happy');

    visual.dispose();
  });
});
