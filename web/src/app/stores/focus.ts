import { activityOwner } from '@/app/platform/profile';
import { recordRelationshipActivity } from '@/app/services/relationship/relationship';
import { defineStore } from 'pinia';
import { isNsgoHost, syncStageState } from '@/app/platform/nsgo';

export type FocusPhase = 'idle' | 'focus' | 'break';
export type FocusStatus = 'idle' | 'focus' | 'break' | 'paused';

export const FOCUS_STATE_STORAGE_KEY = 'focus.state.v1';
export const FOCUS_STATS_STORAGE_KEY = 'focus.stats.v1';

export const DEFAULT_FOCUS_MINUTES = 25;
export const DEFAULT_BREAK_MINUTES = 5;
export const DEFAULT_FOCUS_SECONDS = DEFAULT_FOCUS_MINUTES * 60;
export const DEFAULT_BREAK_SECONDS = DEFAULT_BREAK_MINUTES * 60;

export interface FocusPreset {
  id: string;
  label: string;
  focusMinutes: number;
  breakMinutes: number;
}

export const FOCUS_PRESETS: readonly FocusPreset[] = [
  { id: 'short', label: '15 / 3', focusMinutes: 15, breakMinutes: 3 },
  { id: 'pomodoro', label: '25 / 5', focusMinutes: 25, breakMinutes: 5 },
  { id: 'deep', label: '45 / 10', focusMinutes: 45, breakMinutes: 10 },
] as const;

/** 进入专注时的红莉栖口吻（简短克制，随后保持安静陪读） */
export const FOCUS_START_QUOTES: readonly string[] = [
  '好了，计时开始。这段时间我不会打扰你，专心推进实验吧。',
  '进入专注模式了哦。放点 Lo-Fi 更配，我会安静在旁边陪你的。',
  '那么，开始专注吧。可别偷偷切出去摸鱼，我看着呢。',
  '明白，已切到免打扰。等休息铃响了再跟我汇报进度吧，助手。',
] as const;

/** 专注一轮结束进入休息时的红莉栖口吻（6 句，随机不重复） */
export const FOCUS_BREAK_QUOTES: readonly string[] = [
  '辛苦了，先喝口水吧。连续用脑太久，前额叶的效率可是会下降的。',
  '专注时间到啦。要不要站起来走两步，顺便活动一下僵硬的肩膀？',
  '做得不错嘛，助手。趁这几分钟休息，眼睛离开屏幕看看远处吧。',
  '一轮完成！补点水分，顺便来罐 Dr Pepper 提提神也不错？',
  '呼……辛苦啦。休息时间可以随便跟我聊两句，放松一下神经。',
  '计时结束。别逞强硬撑着连轴转，适当的间隙反而能让记忆更牢固哦。',
] as const;

/** 休息结束或跳过休息回到专注时的红莉栖口吻 */
export const FOCUS_RESUME_QUOTES: readonly string[] = [
  '休息结束，切回专注模式。下一轮也稳稳推进吧。',
  '电量回满了吧？那我们继续下一轮专注。',
  '好了，收心进入下一轮专注，我继续保持安静陪着你。',
  '新一轮开始。专注交给你，计时和免打扰交给我。',
] as const;

export interface PersistedFocusState {
  activityOwner?: string;
  phase: FocusPhase;
  paused: boolean;
  startedAt: number | null;
  endsAt: number | null;
  pausedRemainingMs: number | null;
  durationSeconds: number;
  focusElapsedBeforePauseMs: number;
  segmentStartedAt: number | null;
  focusMinutes: number;
  breakMinutes: number;
}

export interface PersistedFocusStats {
  dayKey: string;
  todayFocusSeconds: number;
  sessions: number;
}

export type FocusTransitionKind = 'focus-start' | 'focus-complete' | 'break-end' | 'stop';

export interface FocusTransitionEvent {
  seq: number;
  kind: FocusTransitionKind;
  quote: string;
  summaryText: string;
  todayFocusSeconds: number;
  sessions: number;
  elapsedSeconds: number;
  focusMinutes: number;
  breakMinutes: number;
}

type FocusTransitionListener = (ev: FocusTransitionEvent) => void;

const transitionListeners = new Set<FocusTransitionListener>();
let transitionSeq = 0;
let tickTimer: ReturnType<typeof setInterval> | null = null;
const lastQuotes: Record<string, string> = {};

/** 订阅专注阶段切换事件（开始 / 完成进入休息 / 休息结束回专注 / 主动结束）。 */
export function onFocusTransition(listener: FocusTransitionListener): () => void {
  transitionListeners.add(listener);
  return () => {
    transitionListeners.delete(listener);
  };
}

function emitFocusTransition(ev: FocusTransitionEvent): void {
  for (const fn of transitionListeners) {
    try {
      fn(ev);
    } catch {
      // 单个监听者出错不影响计时状态机
    }
  }
}

export function formatLocalDayKey(now: Date | number = Date.now()): string {
  const d = now instanceof Date ? now : new Date(now);
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  return `${y}-${m}-${day}`;
}

export function formatFocusCountdown(totalSeconds: number): string {
  const clamped = Math.max(0, Math.floor(Number.isFinite(totalSeconds) ? totalSeconds : 0));
  const mins = Math.floor(clamped / 60);
  const secs = clamped % 60;
  return `${String(mins).padStart(2, '0')}:${String(secs).padStart(2, '0')}`;
}

export function formatFocusDurationText(totalSeconds: number): string {
  const clamped = Math.max(0, Math.floor(Number.isFinite(totalSeconds) ? totalSeconds : 0));
  if (clamped < 60) {
    return `${clamped} 秒`;
  }
  const mins = Math.floor(clamped / 60);
  if (mins < 60) {
    return `${mins} 分钟`;
  }
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  return remMins > 0 ? `${hours} 小时 ${remMins} 分钟` : `${hours} 小时`;
}

export function formatFocusSummaryQuote(todayFocusSeconds: number, sessions: number): string {
  const mins = Math.floor(Math.max(0, todayFocusSeconds) / 60);
  if (mins >= 1) {
    if (sessions > 0) {
      return `今天已经和你一起专注 ${mins} 分钟了（完成 ${sessions} 轮）。`;
    }
    return `今天已经和你一起专注 ${mins} 分钟了。`;
  }
  const secs = Math.max(0, Math.floor(todayFocusSeconds));
  if (secs > 0) {
    return `刚才一起专注了 ${secs} 秒，准备好随时再开一轮吧。`;
  }
  return '本次专注已结束，准备好随时再叫我陪你。';
}

export function pickFocusQuote(
  quotes: readonly string[],
  bucket: string,
  random: () => number = Math.random,
): string {
  if (quotes.length === 0) return '';
  if (quotes.length === 1) {
    lastQuotes[bucket] = quotes[0];
    return quotes[0];
  }
  const prev = lastQuotes[bucket] ?? '';
  const candidates = quotes.filter((q) => q !== prev);
  const pool = candidates.length > 0 ? candidates : quotes;
  const raw = random();
  const idx = Math.min(pool.length - 1, Math.max(0, Math.floor(raw * pool.length)));
  const picked = pool[idx];
  lastQuotes[bucket] = picked;
  return picked;
}

function clampMinutes(val: unknown, fallback: number, min: number, max: number): number {
  const n = Math.trunc(Number(val));
  if (!Number.isFinite(n) || n < min) return fallback;
  return Math.min(max, n);
}

function getStorage(): Storage | null {
  try {
    if (typeof localStorage !== 'undefined') return localStorage;
  } catch {
    // ignore
  }
  return null;
}

function readJson<T>(key: string): T | null {
  const st = getStorage();
  if (!st) return null;
  try {
    const raw = st.getItem(key);
    if (!raw) return null;
    return JSON.parse(raw) as T;
  } catch {
    return null;
  }
}

function writeJson(key: string, value: unknown): void {
  const st = getStorage();
  if (!st) return;
  try {
    st.setItem(key, JSON.stringify(value));
  } catch {
    // quota / private mode
  }
}

function clearTickTimer(): void {
  if (tickTimer !== null) {
    clearInterval(tickTimer);
    tickTimer = null;
  }
}

let lastSyncedFocusKey = '';

function pushFocusDnd(
  focusActive: boolean,
  stats?: { todayFocusSeconds?: number; sessions?: number; phase?: FocusStatus },
): void {
  const focusMinutes = Math.floor(Math.max(0, stats?.todayFocusSeconds ?? 0) / 60);
  const focusSessions = Math.max(0, Math.floor(stats?.sessions ?? 0));
  const focusPhase = stats?.phase ?? (focusActive ? 'focus' : 'idle');
  const key = `${focusActive ? 1 : 0}:${focusMinutes}:${focusSessions}:${focusPhase}`;
  if (lastSyncedFocusKey === key) return;
  lastSyncedFocusKey = key;
  if (isNsgoHost()) {
    syncStageState({
      focus: focusActive,
      focusMinutes,
      focusSessions,
      focusPhase,
    });
  }
}

/** 测试辅助：重置模块级去重状态与定时器。 */
export function resetFocusRuntimeForTests(): void {
  clearTickTimer();
  lastSyncedFocusKey = '';
  for (const k of Object.keys(lastQuotes)) {
    delete lastQuotes[k];
  }
}

/**
 * E3 专注陪伴模式 Store（番茄钟 + 免打扰同步 + 每日统计持久化）。
 *
 * - 状态：`idle | focus | break` + `paused`（合并展示态 `status: idle | focus | break | paused`）
 * - 默认 25 分钟专注 / 5 分钟休息（支持 presets 或自定义分钟数）
 * - 全程基于时间戳 `endsAt` 计算剩余时间，切后台或刷新页面后可精确恢复
 * - `focus.state.v1` 保存进行中/暂停状态，`focus.stats.v1` 按本地日期存每日统计并自动跨日重置
 */
export const useAmFocusStore = defineStore('am-focus', {
  state: () => ({
    activityOwner: '',
    phase: 'idle' as FocusPhase,
    paused: false,
    startedAt: null as number | null,
    endsAt: null as number | null,
    pausedRemainingMs: null as number | null,
    durationSeconds: DEFAULT_FOCUS_SECONDS,
    focusElapsedBeforePauseMs: 0,
    segmentStartedAt: null as number | null,
    focusMinutes: DEFAULT_FOCUS_MINUTES,
    breakMinutes: DEFAULT_BREAK_MINUTES,
    remainingSeconds: DEFAULT_FOCUS_SECONDS,
    dayKey: formatLocalDayKey(),
    todayFocusSeconds: 0,
    sessions: 0,
    lastNotice: null as FocusTransitionEvent | null,
    hydrated: false,
  }),

  getters: {
    status(state): FocusStatus {
      if (state.phase === 'idle') return 'idle';
      return state.paused ? 'paused' : state.phase;
    },
    isActive(state): boolean {
      return state.phase !== 'idle';
    },
    /** 专注进行中（未暂停）→ 通知宿主开启不打扰（暂不冒泡、不主动来电）。 */
    isFocusing(state): boolean {
      return state.phase === 'focus' && !state.paused;
    },
    isBreak(state): boolean {
      return state.phase === 'break';
    },
    formattedRemaining(state): string {
      return formatFocusCountdown(state.remainingSeconds);
    },
    todayFocusMinutes(state): number {
      return Math.floor(Math.max(0, state.todayFocusSeconds) / 60);
    },
    progress(state): number {
      if (state.phase === 'idle' || state.durationSeconds <= 0) return 0;
      const done = state.durationSeconds - state.remainingSeconds;
      return Math.min(1, Math.max(0, done / state.durationSeconds));
    },
    statusLabel(state): string {
      if (state.phase === 'idle') return '专注';
      if (state.paused) return state.phase === 'break' ? '休息暂停' : '已暂停';
      return state.phase === 'break' ? '休息中' : '专注中';
    },
  },

  actions: {
    syncStageFocus(): void {
      pushFocusDnd(this.isFocusing, {
        todayFocusSeconds: this.todayFocusSeconds,
        sessions: this.sessions,
        phase: this.status,
      });
    },

    persistState(): void {
      const payload: PersistedFocusState = {
        activityOwner: this.activityOwner,
        phase: this.phase,
        paused: this.paused,
        startedAt: this.startedAt,
        endsAt: this.endsAt,
        pausedRemainingMs: this.pausedRemainingMs,
        durationSeconds: this.durationSeconds,
        focusElapsedBeforePauseMs: this.focusElapsedBeforePauseMs,
        segmentStartedAt: this.segmentStartedAt,
        focusMinutes: this.focusMinutes,
        breakMinutes: this.breakMinutes,
      };
      writeJson(FOCUS_STATE_STORAGE_KEY, payload);
    },

    persistStats(): void {
      const payload: PersistedFocusStats = {
        dayKey: this.dayKey,
        todayFocusSeconds: Math.max(0, Math.floor(this.todayFocusSeconds)),
        sessions: Math.max(0, Math.floor(this.sessions)),
      };
      writeJson(FOCUS_STATS_STORAGE_KEY, payload);
    },

    ensureDayRollover(now = Date.now()): boolean {
      const today = formatLocalDayKey(now);
      if (this.dayKey !== today) {
        this.dayKey = today;
        this.todayFocusSeconds = 0;
        this.sessions = 0;
        this.persistStats();
        return true;
      }
      return false;
    },

    ensureTicker(): void {
      if (this.phase === 'idle' || this.paused) {
        clearTickTimer();
        return;
      }
      if (tickTimer !== null) return;
      tickTimer = setInterval(() => {
        this.tick(Date.now());
      }, 1000);
    },

    stopTicker(): void {
      clearTickTimer();
    },

    hydrate(now = Date.now()): void {
      const today = formatLocalDayKey(now);
      const savedStats = readJson<Partial<PersistedFocusStats>>(FOCUS_STATS_STORAGE_KEY);
      if (savedStats && savedStats.dayKey === today) {
        this.dayKey = today;
        this.todayFocusSeconds = Math.max(0, Math.floor(Number(savedStats.todayFocusSeconds) || 0));
        this.sessions = Math.max(0, Math.floor(Number(savedStats.sessions) || 0));
      } else {
        this.dayKey = today;
        this.todayFocusSeconds = 0;
        this.sessions = 0;
        this.persistStats();
      }

      const saved = readJson<Partial<PersistedFocusState>>(FOCUS_STATE_STORAGE_KEY);
      this.activityOwner = saved?.activityOwner ?? '';
      this.focusMinutes = clampMinutes(saved?.focusMinutes, DEFAULT_FOCUS_MINUTES, 1, 180);
      this.breakMinutes = clampMinutes(saved?.breakMinutes, DEFAULT_BREAK_MINUTES, 1, 60);

      const phase: FocusPhase =
        saved?.phase === 'focus' || saved?.phase === 'break' ? saved.phase : 'idle';

      if (phase === 'idle') {
        this.resetToIdleFields();
        this.hydrated = true;
        this.persistState();
        this.syncStageFocus();
        return;
      }

      const fallbackDur =
        phase === 'focus' ? this.focusMinutes * 60 : this.breakMinutes * 60;
      const durationSec = Math.max(60, Math.floor(Number(saved?.durationSeconds) || fallbackDur));
      const paused = Boolean(saved?.paused);

      if (paused) {
        const remMs = Math.max(
          1000,
          Math.min(durationSec * 1000, Math.floor(Number(saved?.pausedRemainingMs) || durationSec * 1000)),
        );
        this.phase = phase;
        this.paused = true;
        this.startedAt = typeof saved?.startedAt === 'number' ? saved.startedAt : now;
        this.endsAt = null;
        this.pausedRemainingMs = remMs;
        this.durationSeconds = durationSec;
        this.focusElapsedBeforePauseMs = Math.max(
          0,
          Math.min(durationSec * 1000, Number(saved?.focusElapsedBeforePauseMs) || 0),
        );
        this.segmentStartedAt = null;
        this.remainingSeconds = Math.ceil(remMs / 1000);
        this.hydrated = true;
        clearTickTimer();
        this.persistState();
        this.syncStageFocus();
        return;
      }

      const endsAt = typeof saved?.endsAt === 'number' ? saved.endsAt : null;
      if (endsAt === null) {
        this.resetToIdleFields();
        this.hydrated = true;
        this.persistState();
        this.syncStageFocus();
        return;
      }

      if (now < endsAt) {
        this.phase = phase;
        this.paused = false;
        this.startedAt = typeof saved?.startedAt === 'number' ? saved.startedAt : now;
        this.endsAt = endsAt;
        this.pausedRemainingMs = null;
        this.durationSeconds = durationSec;
        this.focusElapsedBeforePauseMs = Math.max(
          0,
          Math.min(durationSec * 1000, Number(saved?.focusElapsedBeforePauseMs) || 0),
        );
        this.segmentStartedAt =
          typeof saved?.segmentStartedAt === 'number' ? saved.segmentStartedAt : this.startedAt;
        this.remainingSeconds = Math.max(0, Math.ceil((endsAt - now) / 1000));
        this.hydrated = true;
        this.ensureTicker();
        this.persistState();
        this.syncStageFocus();
        return;
      }

      // 离开/刷新期间已到点
      if (phase === 'focus') {
        if (this.activityOwner && this.activityOwner === activityOwner.value) {
          void recordRelationshipActivity('focus', 'focus', 'focus-' + endsAt, durationSec, endsAt);
        }
        if (formatLocalDayKey(endsAt) === today) {
          this.todayFocusSeconds += durationSec;
          this.sessions += 1;
          this.persistStats();
        }
        const breakDurSec = this.breakMinutes * 60;
        const breakEndsAt = endsAt + breakDurSec * 1000;
        if (now < breakEndsAt) {
          this.phase = 'break';
          this.paused = false;
          this.startedAt = endsAt;
          this.endsAt = breakEndsAt;
          this.pausedRemainingMs = null;
          this.durationSeconds = breakDurSec;
          this.focusElapsedBeforePauseMs = 0;
          this.segmentStartedAt = endsAt;
          this.remainingSeconds = Math.max(0, Math.ceil((breakEndsAt - now) / 1000));
          this.hydrated = true;
          this.ensureTicker();
          this.persistState();
          this.syncStageFocus();
          return;
        }
      }

      // 休息或整轮均已过去：回到空闲态，不突兀重开；保留今日专注统计同步给宿主/小组件（C13）
      this.resetToIdleFields();
      this.hydrated = true;
      this.persistState();
      this.syncStageFocus();
    },

    resetToIdleFields(): void {
      this.phase = 'idle';
      this.paused = false;
      this.startedAt = null;
      this.endsAt = null;
      this.pausedRemainingMs = null;
      this.durationSeconds = this.focusMinutes * 60;
      this.focusElapsedBeforePauseMs = 0;
      this.segmentStartedAt = null;
      this.remainingSeconds = this.focusMinutes * 60;
      clearTickTimer();
    },

    setDurations(focusMinutes: number, breakMinutes: number): void {
      this.focusMinutes = clampMinutes(focusMinutes, DEFAULT_FOCUS_MINUTES, 1, 180);
      this.breakMinutes = clampMinutes(breakMinutes, DEFAULT_BREAK_MINUTES, 1, 60);
      if (this.phase === 'idle') {
        this.durationSeconds = this.focusMinutes * 60;
        this.remainingSeconds = this.focusMinutes * 60;
      }
      this.persistState();
    },

    start(opts?: { focusMinutes?: number; breakMinutes?: number; now?: number }): FocusTransitionEvent {
      const now = opts?.now ?? Date.now();
      this.ensureDayRollover(now);
      if (opts?.focusMinutes !== undefined) {
        this.focusMinutes = clampMinutes(opts.focusMinutes, this.focusMinutes, 1, 180);
      }
      if (opts?.breakMinutes !== undefined) {
        this.breakMinutes = clampMinutes(opts.breakMinutes, this.breakMinutes, 1, 60);
      }

      const durSec = this.focusMinutes * 60;
      this.phase = 'focus';
      this.activityOwner = activityOwner.value;
      this.paused = false;
      this.startedAt = now;
      this.endsAt = now + durSec * 1000;
      this.pausedRemainingMs = null;
      this.durationSeconds = durSec;
      this.focusElapsedBeforePauseMs = 0;
      this.segmentStartedAt = now;
      this.remainingSeconds = durSec;
      this.hydrated = true;

      this.persistState();
      this.ensureTicker();
      this.syncStageFocus();

      const ev: FocusTransitionEvent = {
        seq: ++transitionSeq,
        kind: 'focus-start',
        quote: pickFocusQuote(FOCUS_START_QUOTES, 'start'),
        summaryText: formatFocusSummaryQuote(this.todayFocusSeconds, this.sessions),
        todayFocusSeconds: this.todayFocusSeconds,
        sessions: this.sessions,
        elapsedSeconds: 0,
        focusMinutes: this.focusMinutes,
        breakMinutes: this.breakMinutes,
      };
      this.lastNotice = ev;
      emitFocusTransition(ev);
      return ev;
    },

    pause(now = Date.now()): void {
      if (this.phase === 'idle' || this.paused) return;
      const remMs =
        this.endsAt !== null
          ? Math.max(0, this.endsAt - now)
          : Math.max(0, this.remainingSeconds * 1000);
      if (this.phase === 'focus') {
        const stretchMs =
          this.segmentStartedAt !== null ? Math.max(0, now - this.segmentStartedAt) : 0;
        this.focusElapsedBeforePauseMs = Math.min(
          this.durationSeconds * 1000,
          this.focusElapsedBeforePauseMs + stretchMs,
        );
      }
      this.paused = true;
      this.pausedRemainingMs = remMs;
      this.endsAt = null;
      this.segmentStartedAt = null;
      this.remainingSeconds = Math.max(0, Math.ceil(remMs / 1000));

      clearTickTimer();
      this.persistState();
      this.syncStageFocus();
    },

    resume(now = Date.now()): void {
      if (this.phase === 'idle' || !this.paused) return;
      this.ensureDayRollover(now);
      const remMs = Math.max(
        1000,
        this.pausedRemainingMs ?? Math.max(1000, this.remainingSeconds * 1000),
      );
      this.paused = false;
      this.segmentStartedAt = now;
      this.endsAt = now + remMs;
      this.pausedRemainingMs = null;
      this.remainingSeconds = Math.ceil(remMs / 1000);

      this.persistState();
      this.ensureTicker();
      this.syncStageFocus();
    },

    skipBreak(now = Date.now()): FocusTransitionEvent | null {
      if (this.phase !== 'break') return null;
      this.ensureDayRollover(now);
      return this.enterFocusFromBreak(now);
    },

    enterFocusFromBreak(now: number): FocusTransitionEvent {
      const durSec = this.focusMinutes * 60;
      this.phase = 'focus';
      this.activityOwner = activityOwner.value;
      this.paused = false;
      this.startedAt = now;
      this.endsAt = now + durSec * 1000;
      this.pausedRemainingMs = null;
      this.durationSeconds = durSec;
      this.focusElapsedBeforePauseMs = 0;
      this.segmentStartedAt = now;
      this.remainingSeconds = durSec;

      this.persistState();
      this.ensureTicker();
      this.syncStageFocus();

      const ev: FocusTransitionEvent = {
        seq: ++transitionSeq,
        kind: 'break-end',
        quote: pickFocusQuote(FOCUS_RESUME_QUOTES, 'resume'),
        summaryText: formatFocusSummaryQuote(this.todayFocusSeconds, this.sessions),
        todayFocusSeconds: this.todayFocusSeconds,
        sessions: this.sessions,
        elapsedSeconds: 0,
        focusMinutes: this.focusMinutes,
        breakMinutes: this.breakMinutes,
      };
      this.lastNotice = ev;
      emitFocusTransition(ev);
      return ev;
    },

    enterBreakFromFocus(now: number): FocusTransitionEvent {
      this.ensureDayRollover(now);
      const completedSec = this.durationSeconds;
      const end = this.endsAt ?? now;
      if (this.phase === 'focus' && !this.paused && this.endsAt != null && now >= end &&
          this.activityOwner && this.activityOwner === activityOwner.value) {
        void recordRelationshipActivity('focus', 'focus', 'focus-' + end, completedSec, end);
      }
      this.todayFocusSeconds += completedSec;
      this.sessions += 1;
      this.persistStats();

      const breakSec = this.breakMinutes * 60;
      this.phase = 'break';
      this.paused = false;
      this.startedAt = now;
      this.endsAt = now + breakSec * 1000;
      this.pausedRemainingMs = null;
      this.durationSeconds = breakSec;
      this.focusElapsedBeforePauseMs = 0;
      this.segmentStartedAt = now;
      this.remainingSeconds = breakSec;

      this.persistState();
      this.ensureTicker();
      this.syncStageFocus();

      const quote = pickFocusQuote(FOCUS_BREAK_QUOTES, 'break');
      const ev: FocusTransitionEvent = {
        seq: ++transitionSeq,
        kind: 'focus-complete',
        quote,
        summaryText: formatFocusSummaryQuote(this.todayFocusSeconds, this.sessions),
        todayFocusSeconds: this.todayFocusSeconds,
        sessions: this.sessions,
        elapsedSeconds: completedSec,
        focusMinutes: this.focusMinutes,
        breakMinutes: this.breakMinutes,
      };
      this.lastNotice = ev;
      emitFocusTransition(ev);
      return ev;
    },

    stop(now = Date.now()): FocusTransitionEvent | null {
      this.ensureDayRollover(now);
      if (this.phase === 'idle') {
        this.syncStageFocus();
        return null;
      }

      let elapsedSeconds = 0;
      if (this.phase === 'focus') {
        const stretchMs =
          !this.paused && this.segmentStartedAt !== null
            ? Math.max(0, now - this.segmentStartedAt)
            : 0;
        const totalMs = Math.min(
          this.durationSeconds * 1000,
          this.focusElapsedBeforePauseMs + stretchMs,
        );
        elapsedSeconds = Math.floor(totalMs / 1000);
        if (elapsedSeconds > 0) {
          this.todayFocusSeconds += elapsedSeconds;
          this.persistStats();
        }
      }

      this.resetToIdleFields();
      this.persistState();
      this.syncStageFocus();

      const summaryText = formatFocusSummaryQuote(this.todayFocusSeconds, this.sessions);
      const ev: FocusTransitionEvent = {
        seq: ++transitionSeq,
        kind: 'stop',
        quote: summaryText,
        summaryText,
        todayFocusSeconds: this.todayFocusSeconds,
        sessions: this.sessions,
        elapsedSeconds,
        focusMinutes: this.focusMinutes,
        breakMinutes: this.breakMinutes,
      };
      this.lastNotice = ev;
      emitFocusTransition(ev);
      return ev;
    },

    tick(now = Date.now()): void {
      this.ensureDayRollover(now);
      if (this.phase === 'idle' || this.paused || this.endsAt === null) {
        return;
      }
      const remMs = this.endsAt - now;
      if (remMs > 0) {
        this.remainingSeconds = Math.ceil(remMs / 1000);
        return;
      }
      if (this.phase === 'focus') {
        this.enterBreakFromFocus(now);
      } else {
        this.enterFocusFromBreak(now);
      }
    },
  },
});
