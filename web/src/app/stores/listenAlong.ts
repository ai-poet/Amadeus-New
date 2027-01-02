import { defineStore } from 'pinia';
import { computed, ref, shallowRef } from 'vue';
import { getPrefs, onPrefsChange } from '@/app/platform/prefs';
import {
  createListenAlongState,
  markBeat as markListenBeatState,
  pauseSession as pauseListenState,
  resumeSession as resumeListenState,
  startSession as startListenState,
  stopSession as stopListenState,
  type ListenAlongPauseReason,
  type ListenAlongState,
  type ListenAlongStopReason,
  type ListenBeatPlan,
  type PlanListenBeatOptions,
  type StartListenAlongInput,
} from '@/app/services/companion/listenAlong';
import { registerSessionReset } from './sessionReset';

export type ListenAlongContextProvider = () => Partial<PlanListenBeatOptions>;

// 模块级单点绑定，避免测试重复 createPinia 时累积旧回调
let activeStopHandler: ((reason: ListenAlongStopReason) => void) | null = null;
onPrefsChange((p) => {
  if (!p.listenAlong) {
    activeStopHandler?.('prefs-disabled');
  }
});
registerSessionReset(() => {
  activeStopHandler?.('logout');
});

/**
 * B1「一起听一会儿」轻量状态仓库。
 *
 * - 统一管理陪听状态与单个节拍 setTimeout 调度；
 * - 暂停 / 停止 / 离页 / 锁屏 / 来电 / 专注 / 静音 / 关闭偏好开关 / 登出换号时立即停表，零残留 timer；
 * - 不触碰麦克风 / 系统音频 / 网络 / TTS / 聊天历史。
 */
export const useListenAlongStore = defineStore('am-listen-along', () => {
  const state = ref<ListenAlongState>(createListenAlongState());
  const latestPlan = shallowRef<ListenBeatPlan | null>(null);
  const beatSeq = ref(0);

  let beatTimer: ReturnType<typeof setTimeout> | null = null;
  let nowFn: () => number = () => Date.now();
  let randomFn: () => number = Math.random;
  let contextProvider: ListenAlongContextProvider | null = null;

  function clearTimer() {
    if (beatTimer !== null) {
      clearTimeout(beatTimer);
      beatTimer = null;
    }
  }

  function isPrefEnabled(): boolean {
    return getPrefs().listenAlong !== false;
  }

  function buildBeatOptions(override?: PlanListenBeatOptions): PlanListenBeatOptions {
    const provided = contextProvider ? contextProvider() : {};
    return {
      random: randomFn,
      enabled: isPrefEnabled(),
      ...provided,
      ...override,
    };
  }

  function scheduleNext(now = nowFn()) {
    clearTimer();
    if (!state.value.active || state.value.paused || !isPrefEnabled()) return;
    const targetAt = state.value.nextBeatAt;
    if (targetAt === null || !Number.isFinite(targetAt)) return;
    const delay = Math.max(50, targetAt - now);
    beatTimer = setTimeout(() => {
      beatTimer = null;
      markBeat(nowFn());
    }, delay);
  }

  function startSession(input: Omit<StartListenAlongInput, 'enabled'> & { enabled?: boolean }): boolean {
    const ts = Number.isFinite(input.now) ? Number(input.now) : nowFn();
    const enabled = input.enabled !== false && isPrefEnabled();
    clearTimer();
    const next = startListenState(state.value, { ...input, now: ts, enabled });
    state.value = next;
    latestPlan.value = null;
    if (!next.active) {
      return false;
    }
    scheduleNext(ts);
    return true;
  }

  function stopSession(reason: ListenAlongStopReason = 'manual', now = nowFn()): ListenAlongState {
    clearTimer();
    state.value = stopListenState(state.value, reason, now);
    latestPlan.value = null;
    return state.value;
  }

  function pauseSession(reason: ListenAlongPauseReason = 'manual', now = nowFn()): ListenAlongState {
    clearTimer();
    latestPlan.value = null;
    state.value = pauseListenState(state.value, reason, now);
    return state.value;
  }

  function resumeSession(now = nowFn()): ListenAlongState {
    const ts = Number.isFinite(now) ? now : nowFn();
    const next = resumeListenState(state.value, ts, isPrefEnabled());
    state.value = next;
    if (next.active && !next.paused) {
      scheduleNext(ts);
    } else {
      clearTimer();
    }
    return next;
  }

  function markBeat(now = nowFn(), opts?: PlanListenBeatOptions): ListenBeatPlan {
    const ts = Number.isFinite(now) ? now : nowFn();
    clearTimer();
    const res = markListenBeatState(state.value, ts, buildBeatOptions(opts));
    state.value = res.state;
    if (res.plan.due) {
      latestPlan.value = res.plan;
      beatSeq.value += 1;
    }
    if (state.value.active && !state.value.paused && isPrefEnabled()) {
      scheduleNext(ts);
    }
    return res.plan;
  }

  function setContextProvider(provider: ListenAlongContextProvider | null) {
    contextProvider = provider;
  }

  function configureClock(opts: { now?: () => number; random?: () => number }) {
    if (opts.now) nowFn = opts.now;
    if (opts.random) randomFn = opts.random;
  }

  function hasPendingTimer(): boolean {
    return beatTimer !== null;
  }

  function reset() {
    clearTimer();
    state.value = createListenAlongState();
    latestPlan.value = null;
    beatSeq.value = 0;
    contextProvider = null;
    nowFn = () => Date.now();
    randomFn = Math.random;
  }

  activeStopHandler = (reason) => {
    if (state.value.active) {
      stopSession(reason);
    }
  };

  return {
    state,
    latestPlan,
    beatSeq,
    active: computed(() => state.value.active),
    paused: computed(() => state.value.paused),
    trackId: computed(() => state.value.trackId),
    trackName: computed(() => state.value.trackName),
    startedAt: computed(() => state.value.startedAt),
    endedAt: computed(() => state.value.endedAt),
    beatIndex: computed(() => state.value.beatIndex),
    lastLine: computed(() => state.value.lastLine),
    startSession,
    stopSession,
    pauseSession,
    resumeSession,
    markBeat,
    setContextProvider,
    configureClock,
    hasPendingTimer,
    reset,
  };
});
