import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  DEFAULT_BREAK_MINUTES,
  DEFAULT_BREAK_SECONDS,
  DEFAULT_FOCUS_MINUTES,
  DEFAULT_FOCUS_SECONDS,
  FOCUS_BREAK_QUOTES,
  FOCUS_STATE_STORAGE_KEY,
  FOCUS_STATS_STORAGE_KEY,
  formatFocusCountdown,
  formatLocalDayKey,
  onFocusTransition,
  pickFocusQuote,
  resetFocusRuntimeForTests,
  useAmFocusStore,
  type FocusTransitionEvent,
} from './focus';

function createMemoryStorage(): Storage {
  const data = new Map<string, string>();
  return {
    get length() {
      return data.size;
    },
    clear() {
      data.clear();
    },
    getItem(key: string) {
      return data.has(key) ? data.get(key)! : null;
    },
    key(index: number) {
      return Array.from(data.keys())[index] ?? null;
    },
    removeItem(key: string) {
      data.delete(key);
    },
    setItem(key: string, value: string) {
      data.set(key, String(value));
    },
  };
}

let nsgoCallMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date(2026, 11, 29, 10, 0, 0, 0)); // 2026-12-29 10:00:00 local
  vi.stubGlobal('localStorage', createMemoryStorage());
  nsgoCallMock = vi.fn(async () => ({ ok: true }));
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
  resetFocusRuntimeForTests();
  delete (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__;
  vi.unstubAllGlobals();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('E3 useAmFocusStore（番茄钟状态机、持久化与跨日重置）', () => {
  it('默认 25/5 配置；完整流转：idle → focus(25m) → break(5m) → focus(25m)，同步 stage.syncState focus', () => {
    const store = useAmFocusStore();
    expect(store.phase).toBe('idle');
    expect(store.status).toBe('idle');
    expect(store.focusMinutes).toBe(DEFAULT_FOCUS_MINUTES);
    expect(store.breakMinutes).toBe(DEFAULT_BREAK_MINUTES);
    expect(store.remainingSeconds).toBe(DEFAULT_FOCUS_SECONDS);
    expect(store.formattedRemaining).toBe('25:00');
    expect(store.isFocusing).toBe(false);

    const events: FocusTransitionEvent[] = [];
    const off = onFocusTransition((ev) => events.push(ev));

    store.start();
    expect(store.phase).toBe('focus');
    expect(store.status).toBe('focus');
    expect(store.isFocusing).toBe(true);
    expect(nsgoCallMock).toHaveBeenLastCalledWith(
      'stage.syncState',
      expect.objectContaining({ focus: true, focusPhase: 'focus' }),
    );
    expect(events.at(-1)?.kind).toBe('focus-start');

    // 前进 10 秒，1s tick 更新倒计时
    vi.advanceTimersByTime(10_000);
    expect(store.remainingSeconds).toBe(DEFAULT_FOCUS_SECONDS - 10);
    expect(store.formattedRemaining).toBe('24:50');

    // 跑完剩余 24m50s → 自动完成一轮、累计统计并切入 5 分钟休息
    vi.advanceTimersByTime((DEFAULT_FOCUS_SECONDS - 10) * 1000);
    expect(store.phase).toBe('break');
    expect(store.status).toBe('break');
    expect(store.isFocusing).toBe(false);
    expect(store.remainingSeconds).toBe(DEFAULT_BREAK_SECONDS);
    expect(store.formattedRemaining).toBe('05:00');
    expect(store.todayFocusSeconds).toBe(DEFAULT_FOCUS_SECONDS);
    expect(store.sessions).toBe(1);
    expect(nsgoCallMock).toHaveBeenLastCalledWith(
      'stage.syncState',
      expect.objectContaining({ focus: false, focusMinutes: 25, focusSessions: 1, focusPhase: 'break' }),
    );

    const breakEv = events.at(-1);
    expect(breakEv?.kind).toBe('focus-complete');
    expect(FOCUS_BREAK_QUOTES).toContain(breakEv?.quote);
    expect(breakEv?.summaryText).toContain('25 分钟');

    // 跑完 5 分钟休息 → 自动回到下一轮 25 分钟专注并重新开启不打扰
    vi.advanceTimersByTime(DEFAULT_BREAK_SECONDS * 1000);
    expect(store.phase).toBe('focus');
    expect(store.status).toBe('focus');
    expect(store.isFocusing).toBe(true);
    expect(store.remainingSeconds).toBe(DEFAULT_FOCUS_SECONDS);
    expect(nsgoCallMock).toHaveBeenLastCalledWith(
      'stage.syncState',
      expect.objectContaining({ focus: true, focusPhase: 'focus' }),
    );
    expect(events.at(-1)?.kind).toBe('break-end');

    off();
  });

  it('暂停保存剩余时间且停止倒数，恢复后继续计时并准确累计时长', () => {
    const store = useAmFocusStore();
    store.start();

    // 专注 10 分钟后暂停
    vi.advanceTimersByTime(10 * 60 * 1000);
    store.pause();
    expect(store.phase).toBe('focus');
    expect(store.status).toBe('paused');
    expect(store.paused).toBe(true);
    expect(store.isFocusing).toBe(false);
    expect(store.remainingSeconds).toBe(15 * 60);
    expect(store.endsAt).toBeNull();
    expect(store.pausedRemainingMs).toBe(15 * 60 * 1000);
    expect(nsgoCallMock).toHaveBeenLastCalledWith(
      'stage.syncState',
      expect.objectContaining({ focus: false, focusMinutes: 0, focusSessions: 0, focusPhase: 'paused' }),
    );

    // 暂停期间时间流逝 5 分钟，剩余时间不变
    vi.advanceTimersByTime(5 * 60 * 1000);
    expect(store.remainingSeconds).toBe(15 * 60);

    // 恢复后重新开启不打扰，跑完剩余 15 分钟进入休息
    store.resume();
    expect(store.status).toBe('focus');
    expect(store.isFocusing).toBe(true);
    expect(nsgoCallMock).toHaveBeenLastCalledWith(
      'stage.syncState',
      expect.objectContaining({ focus: true, focusPhase: 'focus' }),
    );

    vi.advanceTimersByTime(15 * 60 * 1000);
    expect(store.phase).toBe('break');
    expect(store.todayFocusSeconds).toBe(DEFAULT_FOCUS_SECONDS);
    expect(store.sessions).toBe(1);
  });

  it('休息态支持 skipBreak 立即回到专注，中途 stop 只计入实际专注秒数（不含暂停）', () => {
    const store = useAmFocusStore();
    store.start();
    vi.advanceTimersByTime(DEFAULT_FOCUS_SECONDS * 1000);
    expect(store.phase).toBe('break');

    // 休息了 30 秒后跳过休息 → 立即进入新一轮专注
    vi.advanceTimersByTime(30_000);
    const skipEv = store.skipBreak();
    expect(skipEv?.kind).toBe('break-end');
    expect(store.phase).toBe('focus');
    expect(store.isFocusing).toBe(true);
    expect(store.remainingSeconds).toBe(DEFAULT_FOCUS_SECONDS);

    // 第二轮专注 5 分钟 → 暂停 3 分钟 → 再专注 2 分钟 → stop
    vi.advanceTimersByTime(5 * 60 * 1000);
    store.pause();
    vi.advanceTimersByTime(3 * 60 * 1000);
    store.resume();
    vi.advanceTimersByTime(2 * 60 * 1000);

    const stopEv = store.stop();
    expect(store.phase).toBe('idle');
    expect(store.isFocusing).toBe(false);
    expect(stopEv?.kind).toBe('stop');
    expect(stopEv?.elapsedSeconds).toBe(7 * 60); // 5m + 2m，不含暂停的 3m
    expect(store.todayFocusSeconds).toBe(DEFAULT_FOCUS_SECONDS + 7 * 60);
    expect(store.sessions).toBe(1);
    expect(nsgoCallMock).toHaveBeenLastCalledWith(
      'stage.syncState',
      expect.objectContaining({ focus: false, focusMinutes: 32, focusSessions: 1, focusPhase: 'idle' }),
    );
  });

  it('localStorage focus.state.v1 持久化与刷新恢复（进行中、暂停、离屏跨越专注结束）', () => {
    const s1 = useAmFocusStore();
    s1.start();
    vi.advanceTimersByTime(3 * 60 * 1000); // 剩余 22:00
    expect(localStorage.getItem(FOCUS_STATE_STORAGE_KEY)).toBeTruthy();

    // 模拟页面关闭/刷新 2 分钟后再打开
    s1.stopTicker();
    vi.setSystemTime(Date.now() + 2 * 60 * 1000);
    resetFocusRuntimeForTests();
    setActivePinia(createPinia());

    const s2 = useAmFocusStore();
    s2.hydrate();
    expect(s2.phase).toBe('focus');
    expect(s2.paused).toBe(false);
    expect(s2.remainingSeconds).toBe(20 * 60);
    expect(nsgoCallMock).toHaveBeenCalledWith(
      'stage.syncState',
      expect.objectContaining({ focus: true, focusPhase: 'focus' }),
    );

    // 暂停后刷新恢复：保持 paused 与精确剩余时间
    s2.pause();
    s2.stopTicker();
    vi.setSystemTime(Date.now() + 10 * 60 * 1000);
    resetFocusRuntimeForTests();
    setActivePinia(createPinia());

    const s3 = useAmFocusStore();
    s3.hydrate();
    expect(s3.phase).toBe('focus');
    expect(s3.paused).toBe(true);
    expect(s3.remainingSeconds).toBe(20 * 60);

    // 恢复后模拟离屏 22 分钟（已过 20m 专注 + 进入休息 2m）
    s3.resume();
    s3.stopTicker();
    vi.setSystemTime(Date.now() + 22 * 60 * 1000);
    resetFocusRuntimeForTests();
    setActivePinia(createPinia());

    const s4 = useAmFocusStore();
    s4.hydrate();
    expect(s4.phase).toBe('break');
    expect(s4.paused).toBe(false);
    expect(s4.remainingSeconds).toBe(3 * 60);
    expect(s4.todayFocusSeconds).toBe(DEFAULT_FOCUS_SECONDS);
    expect(s4.sessions).toBe(1);
  });

  it('focus.stats.v1 按本地日期跨日自动清零今日专注统计', () => {
    const store = useAmFocusStore();
    store.start();
    vi.advanceTimersByTime(DEFAULT_FOCUS_SECONDS * 1000);
    expect(store.dayKey).toBe('2026-12-29');
    expect(store.todayFocusSeconds).toBe(DEFAULT_FOCUS_SECONDS);
    expect(store.sessions).toBe(1);

    const saved = JSON.parse(localStorage.getItem(FOCUS_STATS_STORAGE_KEY) || '{}');
    expect(saved).toEqual({
      dayKey: '2026-12-29',
      todayFocusSeconds: DEFAULT_FOCUS_SECONDS,
      sessions: 1,
    });

    // 跨到次日 00:05 刷新恢复 → 今日统计归零
    store.stop();
    vi.setSystemTime(new Date(2026, 11, 30, 0, 5, 0, 0));
    resetFocusRuntimeForTests();
    setActivePinia(createPinia());

    const nextDay = useAmFocusStore();
    nextDay.hydrate();
    expect(nextDay.dayKey).toBe(formatLocalDayKey(new Date(2026, 11, 30, 0, 5, 0, 0)));
    expect(nextDay.todayFocusSeconds).toBe(0);
    expect(nextDay.sessions).toBe(0);
  });

  it('内置 4–6 句红莉栖休息台词连续抽取不重复，支持自定义时长与格式化', () => {
    expect(FOCUS_BREAK_QUOTES.length).toBeGreaterThanOrEqual(4);
    expect(FOCUS_BREAK_QUOTES.length).toBeLessThanOrEqual(6);

    let prev = '';
    for (let i = 0; i < 10; i++) {
      const q = pickFocusQuote(FOCUS_BREAK_QUOTES, 'break-test', () => 0);
      expect(q).not.toBe(prev);
      prev = q;
    }

    expect(formatFocusCountdown(1500)).toBe('25:00');
    expect(formatFocusCountdown(65)).toBe('01:05');
    expect(formatFocusCountdown(0)).toBe('00:00');

    const store = useAmFocusStore();
    store.setDurations(15, 3);
    expect(store.focusMinutes).toBe(15);
    expect(store.breakMinutes).toBe(3);
    expect(store.formattedRemaining).toBe('15:00');
  });

  it('C13：hydrate 过期休息回到空闲态时保留今日专注统计同步给宿主/小组件（不抹零）', () => {
    const syncedPayloads: Array<Record<string, unknown>> = [];
    const origWin = (globalThis as Record<string, unknown>).window;
    (globalThis as Record<string, unknown>).window = {
      __AMADEUS_NATIVE__: {
        version: 1,
        host: 'nsgo',
        platform: 'android',
        call: vi.fn(async (op: string, args?: Record<string, unknown>) => {
          if (op === 'stage.syncState' && args) syncedPayloads.push(args);
          return { ok: true };
        }),
      },
    };
    try {
      const store = useAmFocusStore();
      store.start();
      // Finish focus (25m) -> enters break (5m), recording 1 session / 25m today.
      vi.advanceTimersByTime(DEFAULT_FOCUS_SECONDS * 1000);
      expect(store.phase).toBe('break');
      expect(store.sessions).toBe(1);

      // Jump 10m later (break expired completely) and hydrate a fresh store instance.
      store.stopTicker();
      vi.setSystemTime(Date.now() + 10 * 60 * 1000);
      resetFocusRuntimeForTests();
      syncedPayloads.length = 0;
      setActivePinia(createPinia());

      const fresh = useAmFocusStore();
      fresh.hydrate();
      expect(fresh.phase).toBe('idle');
      expect(fresh.todayFocusSeconds).toBe(DEFAULT_FOCUS_SECONDS);
      expect(fresh.sessions).toBe(1);
      expect(syncedPayloads.length).toBeGreaterThan(0);
      expect(syncedPayloads[syncedPayloads.length - 1]).toMatchObject({
        focus: false,
        focusMinutes: 25,
        focusSessions: 1,
        focusPhase: 'idle',
      });
    } finally {
      if (origWin === undefined) delete (globalThis as Record<string, unknown>).window;
      else (globalThis as Record<string, unknown>).window = origWin;
    }
  });
});
