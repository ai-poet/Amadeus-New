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
import { attachFocusCompanionCoordinator, createStageFocusVisualHandler } from './stageFocus';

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
    expect(nsgoCallMock).toHaveBeenCalledWith('stage.syncState', { focus: false });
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
});
