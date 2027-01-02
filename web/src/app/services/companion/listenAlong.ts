import type { Emotion } from '@/app/services/websocket/types';
import { isSingingEmotion, prefersReducedMotion } from '@/app/stage';

/**
 * B1「一起听一会儿」陪听纯逻辑模块。
 *
 * 设计边界：
 * - 不抓系统音频、不使用 Web Audio 分析 / 麦克风 / 录屏 API；
 * - 不写聊天记录（chat.messages）、不调用 TTS、不新增网络请求、不新增美术素材；
 * - 按曲目已知时长或固定低速间隔（6–10 秒一拍）规划现有动作/表情与偶发短台词；
 * - 台词最多约 45–60 秒一句（默认 50 秒冷却），绝不刷屏、不重复同句、不连续重复同动作；
 * - 正在说话 / 通话 / 录音 / 专注 / 静音 / 开关关闭时让路或静默；缺失片段回退现有表情/视线。
 */

export type ListenBeatClip = 'idle_hum' | 'happy_react' | 'listen_tilt' | 'winking';
export type ListenBeatEmotion = 'happy' | 'normal' | 'blush';
export type ListenFallbackGaze = 'left' | 'center' | 'right';

export type ListenAlongStopReason =
  | 'manual'
  | 'track-ended'
  | 'track-switch'
  | 'leave-page'
  | 'prefs-disabled'
  | 'logout'
  | 'error'
  | (string & {});

export type ListenAlongPauseReason =
  | 'manual'
  | 'audio-paused'
  | 'lock-screen'
  | 'hidden'
  | 'incoming-call'
  | 'focus'
  | 'muted'
  | 'speaking'
  | 'recording'
  | (string & {});

export const LISTEN_BEAT_CLIPS: readonly ListenBeatClip[] = Object.freeze([
  'idle_hum',
  'happy_react',
  'listen_tilt',
  'winking',
]);

export const LISTEN_BEAT_EMOTIONS: readonly ListenBeatEmotion[] = Object.freeze([
  'happy',
  'normal',
  'blush',
]);

export const LISTEN_FALLBACK_GAZES: readonly ListenFallbackGaze[] = Object.freeze([
  'left',
  'center',
  'right',
]);

/** 最小/最大/默认节拍间隔（毫秒，6–10 秒低速节奏，避免耗电与刷屏） */
export const LISTEN_BEAT_MIN_INTERVAL_MS = 6_000;
export const LISTEN_BEAT_MAX_INTERVAL_MS = 10_000;
export const LISTEN_BEAT_DEFAULT_INTERVAL_MS = 8_000;

/** 偶发台词最小冷却时长（默认 50 秒，位于 45–60 秒区间） */
export const LISTEN_LINE_COOLDOWN_MS = 50_000;

/** 音乐页开启「陪我听」后的状态提示文案 */
export const LISTEN_ALONG_ACTIVE_HINT = '她在旁边跟着节拍，不会太吵';

/** 偶发台词库：仅在舞台字幕条/轻提示展示，绝不写聊天记录、绝不朗读 */
export const LISTEN_ALONG_LINES: readonly string[] = Object.freeze([
  '这首的节拍挺舒服的。',
  '嗯，副歌这段不错呢。',
  '你先听着，我在旁边跟着晃会儿。',
  '旋律挺耐听的，别切太快哦。',
  '安静听歌的时候感觉时间都慢了。',
  '这首好像挺合你胃口的嘛。',
  '偶尔这样放空听首歌也不错。',
  '节奏刚刚好，适合稍微歇口气。',
  '咳，我才没有跟着小声哼呢。',
  '听到喜欢的段落就多听一会儿吧。',
]);

export interface ListenAlongState {
  active: boolean;
  trackId: string;
  trackName: string;
  durationMs: number | null;
  startedAt: number | null;
  endedAt: number | null;
  beatIndex: number;
  paused: boolean;
  pauseReason: ListenAlongPauseReason | null;
  stopReason: ListenAlongStopReason | null;
  lastBeatAt: number | null;
  lastClip: ListenBeatClip | null;
  lastEmotion: ListenBeatEmotion | null;
  lastLine: string;
  lastLineAt: number | null;
  nextBeatAt: number | null;
}

export interface StartListenAlongInput {
  trackId: string;
  trackName: string;
  /** 曲目已知时长（毫秒）；缺省或无效时采用固定低速间隔 */
  durationMs?: number | null;
  /** 可注入当前时间戳（毫秒） */
  now?: number;
  /** 偏好总开关；false 时不启动且保持完全安静 */
  enabled?: boolean;
}

export type ListenBeatBlockReason =
  | 'inactive'
  | 'paused'
  | 'disabled'
  | 'speaking'
  | 'in_call'
  | 'recording'
  | 'focusing'
  | 'muted'
  | 'cooldown';

export interface PlanListenBeatOptions {
  /** 可注入随机源 [0, 1)，默认 Math.random */
  random?: () => number;
  /** 偏好总开关，默认 true */
  enabled?: boolean;
  /** 阻断态：正在说话 / 通话 / 录音 / 专注 / 静音 */
  speaking?: boolean;
  inCall?: boolean;
  recording?: boolean;
  focusing?: boolean;
  muted?: boolean;
  /** 引擎片段可用性检查；缺失时回退其他可用片段或纯表情/视线 */
  hasClip?: (clip: ListenBeatClip) => boolean;
  /** 减少动态效果时跳过 clip，仅做温和表情/文字反馈 */
  reducedMotion?: boolean;
  /** 自定义节拍区间（默认 6000–10000 ms） */
  minBeatIntervalMs?: number;
  maxBeatIntervalMs?: number;
  /** 偶发台词最小冷却时长（默认 50000 ms） */
  lineCooldownMs?: number;
}

export interface ListenBeatPlan {
  due: boolean;
  blockedBy?: ListenBeatBlockReason;
  clip: ListenBeatClip | null;
  fallbackGaze?: ListenFallbackGaze;
  emotion: ListenBeatEmotion;
  line?: string;
  nextAt: number | null;
  intervalMs: number;
}

const CLIP_TO_EMOTION: Readonly<Record<ListenBeatClip, ListenBeatEmotion>> = Object.freeze({
  idle_hum: 'normal',
  happy_react: 'happy',
  listen_tilt: 'normal',
  winking: 'blush',
});

function clampRandom(random: () => number): number {
  const raw = random();
  if (!Number.isFinite(raw)) return 0;
  return Math.min(0.999999, Math.max(0, raw));
}

function pickFrom<T>(list: readonly T[], random: () => number): T {
  const idx = Math.floor(clampRandom(random) * list.length);
  return list[Math.min(list.length - 1, Math.max(0, idx))];
}

function normalizeDurationMs(durationMs?: number | null): number | null {
  if (typeof durationMs !== 'number' || !Number.isFinite(durationMs) || durationMs <= 0) {
    return null;
  }
  return Math.round(durationMs);
}

/**
 * 计算陪听节拍间隔（毫秒）：
 * - 有已知曲目时长时按时长温和映射到 [6000, 10000] ms（长曲更舒缓，短曲稍轻快）；
 * - 无时长元数据时采用固定低速间隔 8000 ms。
 */
export function computeListenBeatIntervalMs(
  durationMs?: number | null,
  minMs = LISTEN_BEAT_MIN_INTERVAL_MS,
  maxMs = LISTEN_BEAT_MAX_INTERVAL_MS,
): number {
  const lo = Math.max(1_000, Math.min(minMs, maxMs));
  const hi = Math.max(lo, Math.max(minMs, maxMs));
  const dur = normalizeDurationMs(durationMs);
  if (dur === null) {
    return Math.min(hi, Math.max(lo, LISTEN_BEAT_DEFAULT_INTERVAL_MS));
  }
  const derived = Math.round(dur / 28);
  return Math.min(hi, Math.max(lo, derived));
}

/** 创建初始静默状态 */
export function createListenAlongState(): ListenAlongState {
  return {
    active: false,
    trackId: '',
    trackName: '',
    durationMs: null,
    startedAt: null,
    endedAt: null,
    beatIndex: 0,
    paused: false,
    pauseReason: null,
    stopReason: null,
    lastBeatAt: null,
    lastClip: null,
    lastEmotion: null,
    lastLine: '',
    lastLineAt: null,
    nextBeatAt: null,
  };
}

/**
 * 启动或切歌进入陪听会话（纯函数）。
 * 开关关闭（enabled=false）时绝不生效，并保持完全安静。
 */
export function startSession(
  state: ListenAlongState,
  input: StartListenAlongInput,
): ListenAlongState {
  const now = Number.isFinite(input.now) ? Number(input.now) : Date.now();
  if (input.enabled === false) {
    return state.active ? stopSession(state, 'prefs-disabled', now) : createListenAlongState();
  }
  const trackId = (input.trackId || '').trim();
  const trackName = (input.trackName || '').trim() || '未命名曲目';
  if (!trackId) {
    return state.active ? stopSession(state, 'error', now) : state;
  }

  const durationMs = normalizeDurationMs(input.durationMs);
  const intervalMs = computeListenBeatIntervalMs(durationMs);
  // 切歌或短时间重开时保留近期台词冷却与上一句，避免通过切歌刷屏台词
  const keepLineCooldown =
    state.lastLineAt !== null &&
    now >= state.lastLineAt &&
    now - state.lastLineAt < LISTEN_LINE_COOLDOWN_MS;

  return {
    active: true,
    trackId,
    trackName,
    durationMs,
    startedAt: now,
    endedAt: null,
    beatIndex: 0,
    paused: false,
    pauseReason: null,
    stopReason: null,
    lastBeatAt: null,
    lastClip: state.lastClip,
    lastEmotion: null,
    lastLine: state.lastLine,
    lastLineAt: keepLineCooldown ? state.lastLineAt : null,
    nextBeatAt: now + intervalMs,
  };
}

/** 停止陪听会话（纯函数），清空后续节拍计划 */
export function stopSession(
  state: ListenAlongState,
  reason: ListenAlongStopReason = 'manual',
  now = Date.now(),
): ListenAlongState {
  const ts = Number.isFinite(now) ? now : Date.now();
  if (!state.active) {
    return {
      ...state,
      paused: false,
      pauseReason: null,
      nextBeatAt: null,
    };
  }
  return {
    ...state,
    active: false,
    paused: false,
    pauseReason: null,
    endedAt: ts,
    stopReason: reason,
    nextBeatAt: null,
  };
}

/** 暂停陪听会话（锁屏 / 来电 / 专注 / 静音 / 音频暂停等），暂停后不保留 nextBeatAt */
export function pauseSession(
  state: ListenAlongState,
  reason: ListenAlongPauseReason = 'manual',
  _now = Date.now(),
): ListenAlongState {
  if (!state.active) return state;
  if (state.paused && state.pauseReason === reason && state.nextBeatAt === null) return state;
  return {
    ...state,
    paused: true,
    pauseReason: reason,
    nextBeatAt: null,
  };
}

/** 恢复已暂停的陪听会话（偏好关闭时直接停止） */
export function resumeSession(
  state: ListenAlongState,
  now = Date.now(),
  enabled = true,
): ListenAlongState {
  const ts = Number.isFinite(now) ? now : Date.now();
  if (!state.active) return state;
  if (!enabled) return stopSession(state, 'prefs-disabled', ts);
  if (!state.paused) return state;
  const intervalMs = computeListenBeatIntervalMs(state.durationMs);
  return {
    ...state,
    paused: false,
    pauseReason: null,
    nextBeatAt: ts + intervalMs,
  };
}

/**
 * 节拍与动作调度纯函数：
 * 根据会话状态、当前时间与阻断上下文返回本拍动作/表情/偶发台词与下一拍时间。
 */
export function planListenBeat(
  state: ListenAlongState,
  now: number,
  opts: PlanListenBeatOptions = {},
): ListenBeatPlan {
  const ts = Number.isFinite(now) ? now : Date.now();
  const intervalMs = computeListenBeatIntervalMs(
    state.durationMs,
    opts.minBeatIntervalMs ?? LISTEN_BEAT_MIN_INTERVAL_MS,
    opts.maxBeatIntervalMs ?? LISTEN_BEAT_MAX_INTERVAL_MS,
  );
  const random = opts.random ?? Math.random;

  if (opts.enabled === false) {
    return { due: false, blockedBy: 'disabled', clip: null, emotion: 'normal', nextAt: null, intervalMs };
  }
  if (!state.active) {
    return { due: false, blockedBy: 'inactive', clip: null, emotion: 'normal', nextAt: null, intervalMs };
  }
  if (state.paused) {
    return { due: false, blockedBy: 'paused', clip: null, emotion: 'normal', nextAt: null, intervalMs };
  }
  if (opts.speaking) {
    return { due: false, blockedBy: 'speaking', clip: null, emotion: 'normal', nextAt: ts + intervalMs, intervalMs };
  }
  if (opts.inCall) {
    return { due: false, blockedBy: 'in_call', clip: null, emotion: 'normal', nextAt: ts + intervalMs, intervalMs };
  }
  if (opts.recording) {
    return { due: false, blockedBy: 'recording', clip: null, emotion: 'normal', nextAt: ts + intervalMs, intervalMs };
  }
  if (opts.focusing) {
    return { due: false, blockedBy: 'focusing', clip: null, emotion: 'normal', nextAt: ts + intervalMs, intervalMs };
  }
  if (opts.muted) {
    return { due: false, blockedBy: 'muted', clip: null, emotion: 'normal', nextAt: ts + intervalMs, intervalMs };
  }

  // 防连播冷却：距离上一拍不足 intervalMs 时等待到既定下一拍
  if (state.lastBeatAt !== null) {
    const elapsed = ts - state.lastBeatAt;
    if (elapsed >= 0 && elapsed < intervalMs) {
      return {
        due: false,
        blockedBy: 'cooldown',
        clip: null,
        emotion: 'normal',
        nextAt: state.lastBeatAt + intervalMs,
        intervalMs,
      };
    }
    // 系统时钟回拨：安全重排到 ts + intervalMs，避免立刻连发
    if (elapsed < 0) {
      return {
        due: false,
        blockedBy: 'cooldown',
        clip: null,
        emotion: 'normal',
        nextAt: ts + intervalMs,
        intervalMs,
      };
    }
  }

  // 选择本拍动作：连续两次不重复同动作；缺失片段或 reducedMotion 回退为 null + 表情/视线
  let clip: ListenBeatClip | null = null;
  if (!opts.reducedMotion) {
    const nonRepeating = LISTEN_BEAT_CLIPS.filter((c) => c !== state.lastClip);
    const available = opts.hasClip
      ? nonRepeating.filter((c) => opts.hasClip!(c))
      : nonRepeating;
    if (available.length > 0) {
      clip = pickFrom(available, random);
    }
  }

  let emotion: ListenBeatEmotion;
  if (clip) {
    emotion = CLIP_TO_EMOTION[clip];
  } else {
    const nonRepeatingEmotions = LISTEN_BEAT_EMOTIONS.filter((e) => e !== state.lastEmotion);
    emotion = pickFrom(nonRepeatingEmotions.length ? nonRepeatingEmotions : LISTEN_BEAT_EMOTIONS, random);
  }

  const fallbackGaze = LISTEN_FALLBACK_GAZES[state.beatIndex % LISTEN_FALLBACK_GAZES.length];

  // 偶发台词：45–60s（默认 50s）最多一句，且绝不重复上一句
  const lineCooldownMs = Math.max(0, opts.lineCooldownMs ?? LISTEN_LINE_COOLDOWN_MS);
  const canSpeakLine =
    state.lastLineAt === null ||
    (ts >= state.lastLineAt && ts - state.lastLineAt >= lineCooldownMs);

  let line: string | undefined;
  if (canSpeakLine && LISTEN_ALONG_LINES.length > 0) {
    const candidates = LISTEN_ALONG_LINES.filter((item) => item !== state.lastLine);
    line = pickFrom(candidates.length ? candidates : LISTEN_ALONG_LINES, random);
  }

  return {
    due: true,
    clip,
    fallbackGaze,
    emotion,
    ...(line ? { line } : {}),
    nextAt: ts + intervalMs,
    intervalMs,
  };
}

/** 推进一次节拍并返回更新后的状态与本拍规划（纯函数） */
export function markBeat(
  state: ListenAlongState,
  now: number,
  opts: PlanListenBeatOptions = {},
): { state: ListenAlongState; plan: ListenBeatPlan } {
  const ts = Number.isFinite(now) ? now : Date.now();
  const plan = planListenBeat(state, ts, opts);

  if (!plan.due) {
    if (plan.blockedBy === 'disabled' && state.active) {
      return { state: stopSession(state, 'prefs-disabled', ts), plan };
    }
    return {
      state: state.active ? { ...state, nextBeatAt: plan.nextAt } : state,
      plan,
    };
  }

  const nextState: ListenAlongState = {
    ...state,
    beatIndex: state.beatIndex + 1,
    lastBeatAt: ts,
    lastClip: plan.clip,
    lastEmotion: plan.emotion,
    lastLine: plan.line ?? state.lastLine,
    lastLineAt: plan.line ? ts : state.lastLineAt,
    nextBeatAt: plan.nextAt,
  };
  return { state: nextState, plan };
}

/** 把陪听表情映射为舞台现有 Emotion（零新增素材） */
export function mapListenEmotionToStageEmotion(
  emotion: ListenBeatEmotion,
  clip?: ListenBeatClip | null,
): Emotion {
  if (clip === 'winking') return 'winking';
  if (emotion === 'happy') return 'happy';
  if (emotion === 'blush') return 'embarrassed';
  return 'listen_song';
}

export interface StageListenAlongEngineLike {
  playMotion?: (action: string) => unknown;
  playClip?: (id: string, opts?: { ignoreCooldown?: boolean; ignoreReducedMotion?: boolean }) => unknown;
  isPlayingClip?: () => boolean;
  hasClip?: (id: string) => boolean;
  resetIdleTimer?: () => void;
}

export interface StageListenAlongGazeLike {
  setAmbientGaze?: (dir: ListenFallbackGaze) => boolean;
}

export interface StageListenAlongVisualOptions {
  getEngine?: () => StageListenAlongEngineLike | null | undefined;
  getGazeController?: () => StageListenAlongGazeLike | null | undefined;
  getEmotion: () => Emotion;
  setEmotion: (emotion: Emotion) => void;
  isSpeaking: () => boolean;
  isRecording: () => boolean;
  isInCall?: () => boolean;
  isFocusing?: () => boolean;
  isMuted?: () => boolean;
  isHidden?: () => boolean;
  onSubtitle: (text: string, fading: boolean) => void;
  reducedMotion?: () => boolean;
  subtitleDurationMs?: number;
}

export interface StageListenAlongVisualHandler {
  applyBeat(plan: ListenBeatPlan): boolean;
  clear(): void;
  dispose(): void;
}

const DEFAULT_SUBTITLE_MS = 4_200;
const SUBTITLE_FADE_TAIL_MS = 450;

/**
 * 舞台端陪听反馈控制器：
 * - 复用现有 playClip / playMotion / setEmotion / setAmbientGaze；
 * - 缺失片段或 reducedMotion 自动回退表情/视线；
 * - 偶发台词仅走舞台字幕条，绝不写聊天历史、绝不朗读、绝不发网络请求；
 * - 停止/清理时立即撤销所有 timer。
 */
export function createStageListenAlongVisualHandler(
  opts: StageListenAlongVisualOptions,
): StageListenAlongVisualHandler {
  const durationMs = Math.max(1_000, opts.subtitleDurationMs ?? DEFAULT_SUBTITLE_MS);
  const checkReduced = opts.reducedMotion ?? prefersReducedMotion;

  let fadeTimer: ReturnType<typeof setTimeout> | null = null;
  let clearTimer: ReturnType<typeof setTimeout> | null = null;
  let restoreTimer: ReturnType<typeof setTimeout> | null = null;
  let restoreEmotion: Emotion | null = null;
  let appliedEmotion: Emotion | null = null;
  let seq = 0;

  function clearTimers() {
    if (fadeTimer !== null) {
      clearTimeout(fadeTimer);
      fadeTimer = null;
    }
    if (clearTimer !== null) {
      clearTimeout(clearTimer);
      clearTimer = null;
    }
    if (restoreTimer !== null) {
      clearTimeout(restoreTimer);
      restoreTimer = null;
    }
  }

  function restoreStageEmotionIfOwned() {
    if (
      restoreEmotion !== null &&
      appliedEmotion !== null &&
      opts.getEmotion() === appliedEmotion &&
      !opts.isSpeaking() &&
      !isSingingEmotion(opts.getEmotion())
    ) {
      opts.setEmotion(restoreEmotion);
    }
    restoreEmotion = null;
    appliedEmotion = null;
  }

  function applyFallbackVisual(plan: ListenBeatPlan) {
    const cur = opts.getEmotion();
    if (!opts.isSpeaking() && !isSingingEmotion(cur)) {
      const target = mapListenEmotionToStageEmotion(plan.emotion, plan.clip);
      if (restoreEmotion === null) restoreEmotion = cur;
      appliedEmotion = target;
      opts.setEmotion(target);
      if (restoreTimer !== null) clearTimeout(restoreTimer);
      restoreTimer = setTimeout(() => {
        restoreTimer = null;
        restoreStageEmotionIfOwned();
      }, durationMs);
    }
    if (plan.fallbackGaze) {
      try {
        opts.getGazeController?.()?.setAmbientGaze?.(plan.fallbackGaze);
      } catch {
        // ignore gaze errors
      }
    }
  }

  function applyBeat(plan: ListenBeatPlan): boolean {
    if (!plan.due) return false;
    if (
      opts.isHidden?.() ||
      opts.isSpeaking() ||
      opts.isRecording() ||
      opts.isInCall?.() ||
      opts.isFocusing?.() ||
      opts.isMuted?.() ||
      isSingingEmotion(opts.getEmotion())
    ) {
      return false;
    }

    const run = ++seq;
    const engine = opts.getEngine?.() ?? null;
    const reduced = checkReduced();
    let clipStarted = false;

    if (engine && !reduced && plan.clip && !engine.isPlayingClip?.()) {
      const canClip =
        typeof engine.playClip === 'function' &&
        (typeof engine.hasClip !== 'function' || engine.hasClip(plan.clip));
      if (canClip) {
        clipStarted = true;
        try {
          void Promise.resolve(engine.playClip!(plan.clip))
            .then((played) => {
              if (run !== seq) return;
              if (played === false) {
                if (plan.clip === 'winking' && typeof engine.playMotion === 'function') {
                  void Promise.resolve(engine.playMotion('wink')).catch(() => {});
                }
                applyFallbackVisual(plan);
              }
            })
            .catch(() => {
              if (run !== seq) return;
              applyFallbackVisual(plan);
            });
        } catch {
          clipStarted = false;
        }
      } else if (plan.clip === 'winking' && typeof engine.playMotion === 'function') {
        try {
          void Promise.resolve(engine.playMotion('wink')).catch(() => {});
        } catch {
          // ignore
        }
      }
    }

    if (!clipStarted) {
      applyFallbackVisual(plan);
    }

    if (plan.line) {
      if (fadeTimer !== null) {
        clearTimeout(fadeTimer);
        fadeTimer = null;
      }
      if (clearTimer !== null) {
        clearTimeout(clearTimer);
        clearTimer = null;
      }
      const lineText = plan.line;
      opts.onSubtitle(lineText, false);
      const fadeAt = Math.max(0, durationMs - SUBTITLE_FADE_TAIL_MS);
      fadeTimer = setTimeout(() => {
        fadeTimer = null;
        if (run === seq) opts.onSubtitle(lineText, true);
      }, fadeAt);
      clearTimer = setTimeout(() => {
        clearTimer = null;
        if (run === seq) opts.onSubtitle('', false);
      }, durationMs);
    }

    return true;
  }

  function clear() {
    seq += 1;
    clearTimers();
    opts.onSubtitle('', false);
    restoreStageEmotionIfOwned();
  }

  function dispose() {
    clear();
  }

  return { applyBeat, clear, dispose };
}
