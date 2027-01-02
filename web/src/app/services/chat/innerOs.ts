import { ref } from 'vue';

/**
 * 内心 OS 小气泡（A7-part2）。
 *
 * 规则：
 * - 纯本地内存态，绝不被 TTS 朗读、绝不写入聊天记录/sessionLog/模型历史；
 * - 每条短想法 <= 18 字，不涉及隐私推断、不读心断言、不施压内疚；
 * - 开关关闭 / 静音 / 正在说话、录音、通话、专注 → 不展示；
 * - 同一句不连发；全局最短间隔 45s；10 分钟最多 3 条防刷屏；
 * - reduced-motion 不影响文字展示，但 UI 不堆叠动画。
 */

export type InnerOsScene = 'pet' | 'poke' | 'retone' | 'idle';

export const INNER_OS_MAX_RUNES = 18;

export const INNER_OS_LINES: Readonly<Record<InnerOsScene, readonly string[]>> = Object.freeze({
  pet: Object.freeze([
    '发型要乱掉了啦…',
    '手还挺暖的嘛。',
    '就准这一次哦。',
    '咳，才没有很开心。',
    '别摸太久啊笨蛋。',
  ]),
  poke: Object.freeze([
    '又来戳我干嘛…',
    '又被发现了啊。',
    '脸颊又痒起来了。',
    '好痒啊真是的…',
    '哼，幼稚鬼。',
  ]),
  retone: Object.freeze([
    '这样说是不是太软了？',
    '刚刚那句有点丢人…',
    '重说一遍应该自然多了。',
    '咳，别太在意语气啦。',
    '算了，就这样吧。',
  ]),
  idle: Object.freeze([
    '实验记录待会再整理吧。',
    '安静一会儿也不错。',
    '今天进度好像还可以。',
    'Dr.Pepper 快喝完了…',
    '稍微发会儿呆好了。',
  ]),
});

export interface InnerOsConfig {
  /** 两次内心 OS 之间最短全局间隔（默认 45s） */
  minIntervalMs: number;
  /** 频控滑动窗口时长（默认 10 分钟） */
  windowMs: number;
  /** 滑动窗口内最多展示条数（默认 3 条） */
  maxPerWindow: number;
  /** 单条气泡自动淡出时长（默认 4.2s） */
  displayMs: number;
}

export const INNER_OS_DEFAULT_CONFIG: Readonly<InnerOsConfig> = Object.freeze({
  minIntervalMs: 45_000,
  windowMs: 10 * 60_000,
  maxPerWindow: 3,
  displayMs: 4_200,
});

export interface InnerOsContext {
  enabled: boolean;
  muted: boolean;
  speaking: boolean;
  recording: boolean;
  inCall: boolean;
  focusing: boolean;
  reducedMotion?: boolean;
}

export interface InnerOsState {
  lastShownAt: number;
  recentShownAt: number[];
  lastText: string;
}

export function createInnerOsState(): InnerOsState {
  return {
    lastShownAt: -Infinity,
    recentShownAt: [],
    lastText: '',
  };
}

export interface InnerOsDecision {
  ok: boolean;
  reason?:
    | 'disabled'
    | 'muted'
    | 'speaking'
    | 'recording'
    | 'in_call'
    | 'focusing'
    | 'cooldown'
    | 'rate_limited';
}

/**
 * 纯函数判定此刻是否允许弹出内心 OS 小气泡。
 */
export function shouldShowInnerOs(
  ctx: InnerOsContext,
  state: InnerOsState,
  now: number,
  config: Partial<InnerOsConfig> = {},
): InnerOsDecision {
  if (!ctx.enabled) return { ok: false, reason: 'disabled' };
  if (ctx.muted) return { ok: false, reason: 'muted' };
  if (ctx.speaking) return { ok: false, reason: 'speaking' };
  if (ctx.recording) return { ok: false, reason: 'recording' };
  if (ctx.inCall) return { ok: false, reason: 'in_call' };
  if (ctx.focusing) return { ok: false, reason: 'focusing' };

  const minIntervalMs = Math.max(0, config.minIntervalMs ?? INNER_OS_DEFAULT_CONFIG.minIntervalMs);
  const windowMs = Math.max(1, config.windowMs ?? INNER_OS_DEFAULT_CONFIG.windowMs);
  const maxPerWindow = Math.max(1, config.maxPerWindow ?? INNER_OS_DEFAULT_CONFIG.maxPerWindow);

  if (!Number.isFinite(now) || (now >= state.lastShownAt && now - state.lastShownAt < minIntervalMs)) {
    return { ok: false, reason: 'cooldown' };
  }

  const recentCount = state.recentShownAt.filter((t) => now >= t && now - t < windowMs).length;
  if (recentCount >= maxPerWindow) {
    return { ok: false, reason: 'rate_limited' };
  }

  return { ok: true };
}

/**
 * 按场景挑一条内心 OS，避免与上一条连发。
 */
export function pickInnerOs(
  scene: InnerOsScene,
  lastText = '',
  random: () => number = Math.random,
): string {
  const pool = INNER_OS_LINES[scene] ?? INNER_OS_LINES.idle;
  if (!pool.length) return '';
  const candidates = pool.length > 1 ? pool.filter((line) => line !== lastText) : pool;
  const list = candidates.length ? candidates : pool;
  const raw = random();
  const clamped = Number.isFinite(raw) ? Math.min(0.999999, Math.max(0, raw)) : 0;
  return list[Math.floor(clamped * list.length)] ?? list[0];
}

export interface InnerOsBubblePayload {
  text: string;
  scene: InnerOsScene;
  shownAt: number;
  seq: number;
}

/**
 * 内存态共享控制器（舞台与聊天面板共用一套限流与展示，绝不落盘、绝不进聊天历史）。
 */
export function createInnerOsController(opts: {
  config?: Partial<InnerOsConfig>;
  now?: () => number;
  random?: () => number;
} = {}) {
  const nowFn = opts.now ?? (() => Date.now());
  const randomFn = opts.random ?? Math.random;
  const cfg: InnerOsConfig = { ...INNER_OS_DEFAULT_CONFIG, ...opts.config };

  const state = createInnerOsState();
  const current = ref<InnerOsBubblePayload | null>(null);
  let hideTimer: ReturnType<typeof setTimeout> | null = null;
  let seq = 0;

  function clearTimer() {
    if (hideTimer !== null) {
      clearTimeout(hideTimer);
      hideTimer = null;
    }
  }

  function dismiss() {
    clearTimer();
    current.value = null;
  }

  function trigger(scene: InnerOsScene, ctx: InnerOsContext, now = nowFn()): InnerOsBubblePayload | null {
    const decision = shouldShowInnerOs(ctx, state, now, cfg);
    if (!decision.ok) {
      if (decision.reason !== 'cooldown' && decision.reason !== 'rate_limited') dismiss();
      return null;
    }

    const text = pickInnerOs(scene, state.lastText, randomFn);
    if (!text) return null;

    state.lastShownAt = now;
    state.lastText = text;
    state.recentShownAt = [
      ...state.recentShownAt.filter((t) => now >= t && now - t < cfg.windowMs),
      now,
    ];

    const payload: InnerOsBubblePayload = {
      text,
      scene,
      shownAt: now,
      seq: ++seq,
    };
    current.value = payload;

    clearTimer();
    hideTimer = setTimeout(() => {
      hideTimer = null;
      if (current.value?.seq === payload.seq) {
        current.value = null;
      }
    }, cfg.displayMs);

    return payload;
  }

  function reset() {
    dismiss();
    state.lastShownAt = -Infinity;
    state.recentShownAt = [];
    state.lastText = '';
    seq = 0;
  }

  return {
    current,
    trigger,
    dismiss,
    reset,
    getState: () => ({ ...state, recentShownAt: [...state.recentShownAt] }),
  };
}

/** 全局内存态单例（舞台和 RINE 聊天面板共享同一条限流与展示） */
export const innerOsBus = createInnerOsController();
