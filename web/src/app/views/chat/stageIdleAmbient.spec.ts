import { readFileSync } from 'node:fs';
import { nextTick, ref, watch } from 'vue';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Emotion } from '@/app/services/websocket/types';
import {
  createGazeController,
  type ClipEndReason,
  type GazeDirection,
  type PlayClipOptions,
} from '@/app/stage';
import {
  computeIdleClipWeights,
  createStageIdleAmbientController,
  DIALOGUE_THINKING_GAZE_HOLD_MS,
  DIALOGUE_TYPING_GAZE_HOLD_MS,
  IDLE_AMBIENT_MIN_IDLE_MS,
  IDLE_CLIP_ENTER_FADE_MS,
  IDLE_CLIP_EXIT_FADE_MS,
  IDLE_GAZE_POINTER_IDLE_MS,
  IDLE_YAWN_COOLDOWN_LATE_MS,
  isAutoRelaxableStrongExpression,
  resolveAmbientCompatibility,
  resolveIdleTimeSlot,
  resolveRelaxTargetExpression,
  STRONG_EMOTION_AUTO_RELAX_MS,
  type StageIdleAmbientEngine,
} from './stageIdleAmbient';

function createMockEngine(opts?: {
  clips?: string[];
  clipMeta?: Record<string, Record<string, unknown>>;
  expression?: string;
  pose?: string | null;
  hasGaze?: boolean;
}) {
  const clipSet = new Set(
    opts?.clips ?? ['idle_glance', 'idle_hum', 'idle_fidget', 'idle_sigh', 'yawn_tired', 'stretch'],
  );
  let activeClip: string | null = null;
  let activeOnComplete: ((reason: ClipEndReason) => void) | undefined;
  const cooldownUntil = new Map<string, number>();

  const playedClips: Array<{ id: string; opts?: PlayClipOptions }> = [];
  const gazeCalls: Array<GazeDirection | null> = [];
  const stopClip = vi.fn(() => {
    if (!activeClip) return;
    const cb = activeOnComplete;
    activeClip = null;
    activeOnComplete = undefined;
    cb?.('stopped');
  });

  const playClip = vi.fn(async (id: string, playOpts?: PlayClipOptions) => {
    if (!clipSet.has(id)) return false;
    playedClips.push({ id, opts: playOpts });
    activeClip = id;
    activeOnComplete = playOpts?.onComplete;
    return true;
  });

  const setGaze = vi.fn(async (dir: GazeDirection | null) => {
    gazeCalls.push(dir);
    return true;
  });

  const state = {
    expression: opts?.expression ?? 'normal',
    pose: opts?.pose !== undefined ? opts.pose : ('pose-folded-arms' as string | null),
    hasGaze: opts?.hasGaze ?? true,
  };

  const engine: StageIdleAmbientEngine & {
    finishActiveClip: (reason?: ClipEndReason) => void;
    preemptWithExternalClip: (externalClipId: string, reason?: ClipEndReason) => void;
    setCooldown: (id: string, untilMs: number) => void;
    setExternalClip: (id: string | null) => void;
    playedClips: typeof playedClips;
    gazeCalls: typeof gazeCalls;
    stopClip: typeof stopClip;
    playClip: typeof playClip;
    setGaze: typeof setGaze;
    state: typeof state;
  } = {
    get currentExpression() {
      return state.expression;
    },
    get currentPose() {
      return state.pose;
    },
    get currentClip() {
      return activeClip;
    },
    hasClip: (id: string) => clipSet.has(id),
    getClips: () => Object.fromEntries([...clipSet].map((id) => [id, opts?.clipMeta?.[id] ?? {}])),
    isPlayingClip: () => activeClip !== null,
    isClipOnCooldown: (id: string, nowMs = Date.now()) => (cooldownUntil.get(id) ?? 0) > nowMs,
    hasGaze: () => state.hasGaze,
    getGazeConfig: () =>
      state.hasGaze
        ? { left: 'gaze/left.webp', center: 'gaze/center.webp', right: 'gaze/right.webp', up: 'gaze/up.webp', down: 'gaze/down.webp' }
        : null,
    playClip,
    stopClip,
    setGaze,
    finishActiveClip(reason: ClipEndReason = 'finished') {
      if (!activeClip) return;
      const cb = activeOnComplete;
      activeClip = null;
      activeOnComplete = undefined;
      cb?.(reason);
    },
    preemptWithExternalClip(externalClipId: string, reason: ClipEndReason = 'cancelled') {
      const cb = activeOnComplete;
      activeClip = externalClipId;
      activeOnComplete = undefined;
      cb?.(reason);
    },
    setCooldown(id: string, untilMs: number) {
      cooldownUntil.set(id, untilMs);
    },
    setExternalClip(id: string | null) {
      activeClip = id;
      activeOnComplete = undefined;
    },
    playedClips,
    gazeCalls,
    state,
  };

  return engine;
}

describe('stageIdleAmbient 闲时行为调度器', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 11, 30, 14, 0, 0, 0));
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('未满 45s 冷静期绝不触发微视线或闲时片段；满 45s 后进入 READY 并分别触发微视线与片段', async () => {
    const engine = createMockEngine();
    const gazeChanges: GazeDirection[] = [];
    const gazeCtrl = createGazeController({
      allowUp: true,
      allowDown: true,
      idleReturnMs: 0,
      onChange: (dir) => {
        gazeChanges.push(dir);
        void engine.setGaze(dir);
      },
      onAmbientClear: () => {
        void engine.setGaze(null);
      },
    });

    const ctrl = createStageIdleAmbientController({
      getEngine: () => engine,
      getGazeController: () => gazeCtrl,
      isEnabled: () => true,
      isReducedMotion: () => false,
      isVisible: () => true,
      getPlace: () => 'lounge',
      random: () => 0.1, // 低于 0.42 必命中
      gazeMinIntervalMs: 10_000,
      gazeMaxIntervalMs: 10_000,
      gazeHoldMinMs: 1_500,
      gazeHoldMaxMs: 1_500,
      clipMinIntervalMs: 60_000,
      clipMaxIntervalMs: 60_000,
    });

    ctrl.sync();
    expect(ctrl.state).toBe('COOLING');

    // 44.9s 内不触发任何微视线或片段
    vi.advanceTimersByTime(IDLE_AMBIENT_MIN_IDLE_MS - 100);
    expect(ctrl.state).toBe('COOLING');
    expect(gazeChanges).toEqual([]);
    expect(engine.playClip).not.toHaveBeenCalled();

    // 满 45s 进入 READY
    vi.advanceTimersByTime(100);
    expect(ctrl.state).toBe('READY');

    // 再过 10s 命中 Layer 1 微视线，停留 1.5s 后归回静态立绘（setGaze(null)）
    vi.advanceTimersByTime(10_000);
    expect(ctrl.state).toBe('PLAYING_GAZE');
    expect(gazeChanges).toHaveLength(1);

    vi.advanceTimersByTime(1_500);
    expect(ctrl.state).toBe('READY');
    expect(engine.gazeCalls.at(-1)).toBeNull();

    // 从进入 READY 满 60s（已过 11.5s，再推 48.5s）命中 Layer 3 AI 片段
    vi.advanceTimersByTime(48_500);
    await Promise.resolve();
    expect(ctrl.state).toBe('PLAYING_CLIP');
    expect(engine.playClip).toHaveBeenCalledTimes(1);
    expect(engine.playedClips[0].opts).toMatchObject({
      interruptOnSpeech: true,
      enterFadeMs: IDLE_CLIP_ENTER_FADE_MS,
      exitFadeMs: IDLE_CLIP_EXIT_FADE_MS,
    });

    // 播完后记录 lastClipId 并退回 COOLING
    engine.finishActiveClip('finished');
    expect(ctrl.lastClipId).toBe(engine.playedClips[0].id);
    expect(ctrl.state).toBe('COOLING');

    ctrl.dispose();
    gazeCtrl.dispose();
  });

  it('全量抑制矩阵逐一阻断触发（含开关/减动效/不可见/专注/通话/来电/看屏/说录想/唱歌/独处/瞬时字幕/浮层/已有播片）', async () => {
    const flags = {
      enabled: true,
      reducedMotion: false,
      visible: true,
      focusing: false,
      realtimeCall: false,
      callNotice: false,
      screenWatching: false,
      speaking: false,
      recording: false,
      awaitingReply: false,
      emotion: 'neutral' as Emotion,
      loner: false,
      transientSubtitle: false,
      overlayOpen: false,
      externalClip: false,
    };

    const cases: Array<[string, () => void, () => void]> = [
      ['idleAmbient=false', () => { flags.enabled = false; }, () => { flags.enabled = true; }],
      ['reducedMotion=true', () => { flags.reducedMotion = true; }, () => { flags.reducedMotion = false; }],
      ['visible=false', () => { flags.visible = false; }, () => { flags.visible = true; }],
      ['focusing', () => { flags.focusing = true; }, () => { flags.focusing = false; }],
      ['realtimeCall', () => { flags.realtimeCall = true; }, () => { flags.realtimeCall = false; }],
      ['callNotice', () => { flags.callNotice = true; }, () => { flags.callNotice = false; }],
      ['screenWatching', () => { flags.screenWatching = true; }, () => { flags.screenWatching = false; }],
      ['speaking', () => { flags.speaking = true; }, () => { flags.speaking = false; }],
      ['recording', () => { flags.recording = true; }, () => { flags.recording = false; }],
      ['awaitingReply', () => { flags.awaitingReply = true; }, () => { flags.awaitingReply = false; }],
      ['singing', () => { flags.emotion = 'sing'; }, () => { flags.emotion = 'neutral'; }],
      ['loner', () => { flags.loner = true; }, () => { flags.loner = false; }],
      ['transientSubtitle', () => { flags.transientSubtitle = true; }, () => { flags.transientSubtitle = false; }],
      ['overlayOpen', () => { flags.overlayOpen = true; }, () => { flags.overlayOpen = false; }],
      ['isPlayingClip=true', () => { flags.externalClip = true; }, () => { flags.externalClip = false; }],
    ];

    for (const [label, enableBlock, disableBlock] of cases) {
      const engine = createMockEngine();
      const ctrl = createStageIdleAmbientController({
        getEngine: () => {
          if (flags.externalClip) engine.setExternalClip('pet_react');
          else engine.setExternalClip(null);
          return engine;
        },
        isEnabled: () => flags.enabled,
        isReducedMotion: () => flags.reducedMotion,
        isVisible: () => flags.visible,
        isFocusing: () => flags.focusing,
        isRealtimeCall: () => flags.realtimeCall,
        hasCallNotice: () => flags.callNotice,
        isScreenWatching: () => flags.screenWatching,
        isSpeaking: () => flags.speaking,
        isRecording: () => flags.recording,
        isAwaitingReply: () => flags.awaitingReply,
        getEmotion: () => flags.emotion,
        isLoner: () => flags.loner,
        hasTransientSubtitle: () => flags.transientSubtitle,
        isOverlayOpen: () => flags.overlayOpen,
        random: () => 0.1,
        clipMinIntervalMs: 5_000,
        clipMaxIntervalMs: 5_000,
      });

      enableBlock();
      ctrl.sync();
      vi.advanceTimersByTime(120_000);
      await Promise.resolve();
      expect(engine.playClip, `抑制条件 ${label} 应阻断播片`).not.toHaveBeenCalled();

      disableBlock();
      ctrl.dispose();
    }
  });

  it('姿态/表情兼容矩阵：normal+pose-folded-arms 允许触发（回归修复原草稿陷阱）；pose-sit 跳过；happy/blush/annoyed 跳过；sad 仅播 idle_sigh', async () => {
    expect(resolveAmbientCompatibility('normal', 'pose-folded-arms')).toBe('full');
    expect(resolveAmbientCompatibility('normal', null)).toBe('full');
    expect(resolveAmbientCompatibility('normal', 'pose-sit')).toBe('none');
    expect(resolveAmbientCompatibility('normal', 'pose-sit-desk')).toBe('none');
    expect(resolveAmbientCompatibility('happy', 'pose-clasped-hands')).toBe('none');
    expect(resolveAmbientCompatibility('blush', 'pose-shy-clasp')).toBe('none');
    expect(resolveAmbientCompatibility('annoyed', 'pose-folded-arms')).toBe('none');
    expect(resolveAmbientCompatibility('sad', 'pose-low-clasp')).toBe('sigh-only');
    expect(resolveAmbientCompatibility('disappointed', null)).toBe('sigh-only');

    // 1. normal + pose-folded-arms 必须允许触发
    const engPose = createMockEngine({ expression: 'normal', pose: 'pose-folded-arms' });
    const c1 = createStageIdleAmbientController({
      getEngine: () => engPose,
      isEnabled: () => true,
      isReducedMotion: () => false,
      isVisible: () => true,
      random: () => 0.05,
      minIdleMs: 1_000,
      clipMinIntervalMs: 2_000,
      clipMaxIntervalMs: 2_000,
    });
    c1.sync();
    vi.advanceTimersByTime(3_500);
    await Promise.resolve();
    expect(engPose.playClip).toHaveBeenCalledTimes(1);
    c1.dispose();

    // 2. pose-sit 必须跳过
    const engSit = createMockEngine({ expression: 'normal', pose: 'pose-sit' });
    const c2 = createStageIdleAmbientController({
      getEngine: () => engSit,
      isEnabled: () => true,
      isReducedMotion: () => false,
      isVisible: () => true,
      random: () => 0.05,
      minIdleMs: 1_000,
      clipMinIntervalMs: 2_000,
      clipMaxIntervalMs: 2_000,
    });
    c2.sync();
    vi.advanceTimersByTime(10_000);
    await Promise.resolve();
    expect(engSit.playClip).not.toHaveBeenCalled();
    c2.dispose();

    // 3. happy / blush / annoyed 必须跳过
    for (const expr of ['happy', 'blush', 'annoyed']) {
      const engStrong = createMockEngine({ expression: expr, pose: null });
      const c = createStageIdleAmbientController({
        getEngine: () => engStrong,
        isEnabled: () => true,
        isReducedMotion: () => false,
        isVisible: () => true,
        random: () => 0.05,
        minIdleMs: 1_000,
        clipMinIntervalMs: 2_000,
        clipMaxIntervalMs: 2_000,
      });
      c.sync();
      vi.advanceTimersByTime(6_000);
      await Promise.resolve();
      expect(engStrong.playClip, `expression=${expr} 应跳过`).not.toHaveBeenCalled();
      c.dispose();
    }

    // 4. sad 仅允许播 idle_sigh
    const engSad = createMockEngine({ expression: 'sad', pose: 'pose-low-clasp' });
    const cSad = createStageIdleAmbientController({
      getEngine: () => engSad,
      isEnabled: () => true,
      isReducedMotion: () => false,
      isVisible: () => true,
      random: () => 0.05,
      minIdleMs: 1_000,
      clipMinIntervalMs: 2_000,
      clipMaxIntervalMs: 2_000,
    });
    cSad.sync();
    vi.advanceTimersByTime(3_500);
    await Promise.resolve();
    expect(engSad.playedClips.map((p) => p.id)).toEqual(['idle_sigh']);
    cSad.dispose();
  });

  it('防连播校验：连续 20 次触发绝不出现相邻同 id', async () => {
    const engine = createMockEngine({
      clips: ['idle_glance', 'idle_hum', 'idle_fidget', 'idle_sigh'],
    });
    let step = 0;
    const seq = [0.05, 0.12, 0.08, 0.25, 0.02, 0.35, 0.19, 0.01];
    const ctrl = createStageIdleAmbientController({
      getEngine: () => engine,
      isEnabled: () => true,
      isReducedMotion: () => false,
      isVisible: () => true,
      getPlace: () => 'lounge',
      random: () => seq[step++ % seq.length],
      minIdleMs: 1_000,
      clipMinIntervalMs: 2_000,
      clipMaxIntervalMs: 2_000,
    });

    ctrl.sync();
    for (let i = 0; i < 20; i++) {
      vi.advanceTimersByTime(3_500);
      await Promise.resolve();
      engine.finishActiveClip('finished');
    }

    const ids = engine.playedClips.map((p) => p.id);
    expect(ids.length).toBe(20);
    for (let i = 1; i < ids.length; i++) {
      expect(ids[i], `第 ${i} 次与前一次连播了 ${ids[i]}`).not.toBe(ids[i - 1]);
    }
    ctrl.dispose();
  });

  it('场景与时段权重：lounge 偏 glance/hum，desk 偏 fidget，深夜禁 idle_hum 且 yawn_tired 遵守 30min 冷却', async () => {
    expect(resolveIdleTimeSlot(new Date(2026, 11, 30, 8, 0).getTime())).toBe('morning');
    expect(resolveIdleTimeSlot(new Date(2026, 11, 30, 14, 0).getTime())).toBe('day');
    expect(resolveIdleTimeSlot(new Date(2026, 11, 30, 20, 0).getTime())).toBe('evening');
    expect(resolveIdleTimeSlot(new Date(2026, 11, 30, 23, 30).getTime())).toBe('late');
    expect(resolveIdleTimeSlot(new Date(2026, 11, 31, 1, 15).getTime())).toBe('late');
    expect(resolveIdleTimeSlot(new Date(2026, 11, 31, 3, 0).getTime())).toBe('dawn');

    const loungeDay = computeIdleClipWeights({
      slot: 'day',
      place: 'lounge',
      silenceMs: 5 * 60 * 1000,
      compat: 'full',
    });
    expect(loungeDay.idle_glance).toBeGreaterThan(loungeDay.idle_fidget);
    expect(loungeDay.idle_hum).toBeGreaterThan(loungeDay.idle_fidget);

    const deskDay = computeIdleClipWeights({
      slot: 'day',
      place: 'desk',
      silenceMs: 5 * 60 * 1000,
      compat: 'full',
    });
    expect(deskDay.idle_fidget).toBeGreaterThan(deskDay.idle_glance);

    const lateWeights = computeIdleClipWeights({
      slot: 'late',
      place: 'lounge',
      silenceMs: 5 * 60 * 1000,
      compat: 'full',
    });
    expect(lateWeights.idle_hum).toBe(0);
    expect(lateWeights.yawn_tired).toBe(35);

    // 深夜 23:30 仅放 yawn_tired 与 idle_hum（idle_hum 权重 0）验证 yawn_tired 30min 冷却
    vi.setSystemTime(new Date(2026, 11, 30, 23, 30, 0, 0));
    const engLate = createMockEngine({ clips: ['idle_hum', 'yawn_tired'] });
    const ctrlLate = createStageIdleAmbientController({
      getEngine: () => engLate,
      isEnabled: () => true,
      isReducedMotion: () => false,
      isVisible: () => true,
      random: () => 0.1, // < 0.25 命中
      minIdleMs: 4 * 60 * 1000, // 超过 3min 沉默阈值
      clipMinIntervalMs: 5_000,
      clipMaxIntervalMs: 5_000,
    });
    ctrlLate.sync();
    vi.advanceTimersByTime(4 * 60 * 1000 + 5_000);
    await Promise.resolve();
    expect(engLate.playedClips.map((p) => p.id)).toEqual(['yawn_tired']);
    engLate.finishActiveClip('finished');

    // 10 分钟内仍在 30min 冷却且不能连播 → 不再触发
    vi.advanceTimersByTime(10 * 60 * 1000);
    await Promise.resolve();
    expect(engLate.playedClips).toHaveLength(1);

    // 加入第三条候选，排除最近两条，且每次抽取保留 20% 落空区间
    const engLate2 = createMockEngine({ clips: ['idle_sigh', 'yawn_tired', 'idle_glance'] });
    let rIdx = 0;
    const rolls = [0.05, 0.74, 0.05, 0.5, 0.05, 0.01]; // 第一次选 yawn_tired，第二次选 idle_sigh，第三次选 idle_glance
    const ctrlLate2 = createStageIdleAmbientController({
      getEngine: () => engLate2,
      isEnabled: () => true,
      isReducedMotion: () => false,
      isVisible: () => true,
      random: () => rolls[rIdx++ % rolls.length],
      minIdleMs: 4 * 60 * 1000,
      gazeMinIntervalMs: 10_000,
      gazeMaxIntervalMs: 10_000,
      gazeHoldMinMs: 1_500,
      gazeHoldMaxMs: 1_500,
      clipMinIntervalMs: 10_000,
      clipMaxIntervalMs: 10_000,
    });
    ctrlLate2.sync();
    vi.advanceTimersByTime(4 * 60 * 1000 + 10_000);
    await Promise.resolve();
    expect(engLate2.playedClips.at(-1)?.id).toBe('yawn_tired');
    engLate2.finishActiveClip('finished');

    // 过了 4min + 10s 播了 idle_sigh
    vi.advanceTimersByTime(4 * 60 * 1000 + 10_000);
    await Promise.resolve();
    expect(engLate2.playedClips.at(-1)?.id).toBe('idle_sigh');
    engLate2.finishActiveClip('finished');

    vi.advanceTimersByTime(4 * 60 * 1000 + 10_000);
    await Promise.resolve();
    expect(engLate2.playedClips.at(-1)?.id).toBe('idle_glance');
    engLate2.finishActiveClip('finished');

    // 推过 30min 冷却窗，再次允许播 yawn_tired
    vi.advanceTimersByTime(IDLE_YAWN_COOLDOWN_LATE_MS);
    await Promise.resolve();
    expect(engLate2.playedClips.at(-1)?.id).toBe('yawn_tired');

    ctrlLate.dispose();
    ctrlLate2.dispose();
  });

  it('交互打断与重置：PLAYING_CLIP 中收到 recordInteraction(interrupt:true) 立即 stopClip 并重计 45s', async () => {
    const engine = createMockEngine();
    const ctrl = createStageIdleAmbientController({
      getEngine: () => engine,
      isEnabled: () => true,
      isReducedMotion: () => false,
      isVisible: () => true,
      random: () => 0.05,
      clipMinIntervalMs: 5_000,
      clipMaxIntervalMs: 5_000,
    });

    ctrl.sync();
    vi.advanceTimersByTime(IDLE_AMBIENT_MIN_IDLE_MS + 5_000);
    await Promise.resolve();
    expect(ctrl.state).toBe('PLAYING_CLIP');

    ctrl.recordInteraction({ interrupt: true });
    expect(engine.stopClip).toHaveBeenCalledTimes(1);
    expect(ctrl.state).toBe('COOLING');

    // 44s 内不重新进入 READY
    vi.advanceTimersByTime(IDLE_AMBIENT_MIN_IDLE_MS - 1_000);
    expect(ctrl.state).toBe('COOLING');
    vi.advanceTimersByTime(1_000);
    expect(ctrl.state).toBe('READY');

    ctrl.dispose();
  });

  it('窗口切后台（visibilitychange / appstate）立即打断并暂停；回前台先走 45s 冷静期不立刻喷片', async () => {
    let visibilityState: 'visible' | 'hidden' = 'visible';
    const docListeners = new Map<string, Set<() => void>>();
    vi.stubGlobal('document', {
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
    });
    const winListeners = new Map<string, Set<(e: Event) => void>>();
    vi.stubGlobal('window', {
      addEventListener(type: string, fn: (e: Event) => void) {
        if (!winListeners.has(type)) winListeners.set(type, new Set());
        winListeners.get(type)!.add(fn);
      },
      removeEventListener(type: string, fn: (e: Event) => void) {
        winListeners.get(type)?.delete(fn);
      },
    });

    const engine = createMockEngine();
    const ctrl = createStageIdleAmbientController({
      getEngine: () => engine,
      isEnabled: () => true,
      isReducedMotion: () => false,
      random: () => 0.05,
      clipMinIntervalMs: 5_000,
      clipMaxIntervalMs: 5_000,
    });

    ctrl.attach();
    vi.advanceTimersByTime(IDLE_AMBIENT_MIN_IDLE_MS + 5_000);
    await Promise.resolve();
    expect(ctrl.state).toBe('PLAYING_CLIP');

    // 切后台隐藏 → 立刻停片并 SUSPENDED
    visibilityState = 'hidden';
    docListeners.get('visibilitychange')?.forEach((fn) => fn());
    expect(engine.stopClip).toHaveBeenCalledTimes(1);
    expect(ctrl.state).toBe('SUSPENDED');

    // 隐藏期间推进很久也不会触发播片
    engine.playClip.mockClear();
    vi.advanceTimersByTime(300_000);
    expect(engine.playClip).not.toHaveBeenCalled();

    // 切回前台 → 先走 45s 冷静期，不立刻播片
    visibilityState = 'visible';
    docListeners.get('visibilitychange')?.forEach((fn) => fn());
    expect(ctrl.state).toBe('COOLING');
    vi.advanceTimersByTime(10_000);
    expect(engine.playClip).not.toHaveBeenCalled();

    // 满 45s + 5s 后恢复正常抽检
    vi.advanceTimersByTime(IDLE_AMBIENT_MIN_IDLE_MS);
    await Promise.resolve();
    expect(engine.playClip).toHaveBeenCalledTimes(1);

    ctrl.dispose();
  });

  it('微视线与指针优先权：自主 gaze 中 pointermove 立即交权，6s 内不再抢夺；对话微视线联动正常', () => {
    const engine = createMockEngine();
    const gazeEvents: GazeDirection[] = [];
    const gazeCtrl = createGazeController({
      throttleMs: 0,
      hysteresisMs: 0,
      idleReturnMs: 0,
      allowUp: true,
      allowDown: true,
      onChange: (dir) => {
        gazeEvents.push(dir);
        void engine.setGaze(dir);
      },
      onAmbientClear: () => {
        void engine.setGaze(null);
      },
    });

    const ctrl = createStageIdleAmbientController({
      getEngine: () => engine,
      getGazeController: () => gazeCtrl,
      isEnabled: () => true,
      isReducedMotion: () => false,
      isVisible: () => true,
      getPlace: () => 'desk',
      random: () => 0.1,
      minIdleMs: 1_000,
      gazeMinIntervalMs: 2_000,
      gazeMaxIntervalMs: 2_000,
      gazeHoldMinMs: 2_000,
      gazeHoldMaxMs: 2_000,
      gazePointerIdleMs: IDLE_GAZE_POINTER_IDLE_MS,
      clipMinIntervalMs: 600_000,
      clipMaxIntervalMs: 600_000,
    });

    ctrl.sync();
    vi.advanceTimersByTime(3_000);
    expect(ctrl.state).toBe('PLAYING_GAZE');
    expect(gazeCtrl.ambientActive).toBe(true);

    // 指针移动：立刻交还控制权给鼠标，退出 PLAYING_GAZE
    gazeCtrl.onPointerMove(0.1, 0.5);
    ctrl.onPointerMove();
    expect(gazeCtrl.ambientActive).toBe(false);
    expect(gazeCtrl.direction).toBe('left');
    expect(ctrl.state).toBe('READY');

    // 6s 内即使微视线定时器再触发，也不会覆盖鼠标方向
    vi.advanceTimersByTime(4_000);
    expect(gazeCtrl.ambientActive).toBe(false);
    expect(gazeCtrl.direction).toBe('left');

    // 超过 6s 指针静默后（t=9000 触发，停留至 t=11000），微视线可再次接管
    vi.advanceTimersByTime(3_000);
    expect(ctrl.state).toBe('PLAYING_GAZE');
    expect(gazeCtrl.ambientActive).toBe(true);
    // 停留结束自动回中
    vi.advanceTimersByTime(1_500);
    expect(ctrl.state).toBe('READY');
    expect(gazeCtrl.ambientActive).toBe(false);

    // 对话联动：打字看下 → 1.5s 回中；思考看上 → 说话立即回中
    ctrl.recordInteraction({ interrupt: false });
    expect(ctrl.nudgeDialogueGaze('typing')).toBe(true);
    expect(gazeCtrl.direction).toBe('down');
    vi.advanceTimersByTime(1_600);
    expect(gazeCtrl.ambientActive).toBe(false);

    expect(ctrl.nudgeDialogueGaze('thinking')).toBe(true);
    expect(gazeCtrl.direction).toBe('up');
    expect(ctrl.nudgeDialogueGaze('speaking')).toBe(true);
    expect(gazeCtrl.ambientActive).toBe(false);
    expect(engine.gazeCalls.at(-1)).toBeNull();

    ctrl.dispose();
    gazeCtrl.dispose();
  });

  it('dispose 清理全部定时器且后续推进时钟零回调、零抛错；manifest 缺全部 idle_*（圣诞皮肤）时自动静默跳过', async () => {
    const emptyEngine = createMockEngine({ clips: [], hasGaze: false });
    const ctrl = createStageIdleAmbientController({
      getEngine: () => emptyEngine,
      isEnabled: () => true,
      isReducedMotion: () => false,
      isVisible: () => true,
      random: () => 0.01,
      minIdleMs: 1_000,
      gazeMinIntervalMs: 1_000,
      gazeMaxIntervalMs: 1_000,
      clipMinIntervalMs: 2_000,
      clipMaxIntervalMs: 2_000,
    });

    ctrl.sync();
    vi.advanceTimersByTime(20_000);
    await Promise.resolve();
    expect(emptyEngine.playClip).not.toHaveBeenCalled();
    expect(emptyEngine.setGaze).not.toHaveBeenCalled();

    // dispose 后再推进 10 分钟零调用零异常
    ctrl.dispose();
    expect(ctrl.state).toBe('SUSPENDED');
    expect(() => vi.advanceTimersByTime(600_000)).not.toThrow();
    expect(emptyEngine.playClip).not.toHaveBeenCalled();
  });

  it('回归 F1：闲时 clip 被外部 clip 抢占后不卡死 PLAYING_CLIP，可重新出微视线/闲时 clip，且 recordInteraction 正常进 COOLING', async () => {
    const engine = createMockEngine();
    const gazeChanges: GazeDirection[] = [];
    const gazeCtrl = createGazeController({
      allowUp: true,
      allowDown: true,
      idleReturnMs: 0,
      onChange: (dir) => {
        gazeChanges.push(dir);
        void engine.setGaze(dir);
      },
      onAmbientClear: () => {
        void engine.setGaze(null);
      },
    });

    const ctrl = createStageIdleAmbientController({
      getEngine: () => engine,
      getGazeController: () => gazeCtrl,
      isEnabled: () => true,
      isReducedMotion: () => false,
      isVisible: () => true,
      getPlace: () => 'lounge',
      random: () => 0.05,
      gazeMinIntervalMs: 10_000,
      gazeMaxIntervalMs: 10_000,
      gazeHoldMinMs: 1_500,
      gazeHoldMaxMs: 1_500,
      clipMinIntervalMs: 25_000,
      clipMaxIntervalMs: 25_000,
    });

    ctrl.sync();
    // 45s 冷静 + 25s 命中首条闲时 clip（中途会出 2 次微视线）
    vi.advanceTimersByTime(IDLE_AMBIENT_MIN_IDLE_MS + 25_000);
    await Promise.resolve();
    expect(ctrl.state).toBe('PLAYING_CLIP');
    const playedBefore = engine.playedClips.length;
    expect(playedBefore).toBe(1);

    // 外部 clip（turn_side）抢占：onComplete('cancelled')
    engine.preemptWithExternalClip('turn_side', 'cancelled');
    expect(engine.currentClip).toBe('turn_side');
    expect(ctrl.state).toBe('COOLING');

    // 抢占后调用 recordInteraction（无论 interrupt true/false）都正常保持/进入 COOLING，且不误停外部 clip
    ctrl.recordInteraction({ interrupt: false });
    expect(ctrl.state).toBe('COOLING');
    ctrl.recordInteraction({ interrupt: true });
    expect(ctrl.state).toBe('COOLING');
    expect(engine.stopClip).not.toHaveBeenCalled();

    // 外部 clip 结束
    engine.setExternalClip(null);
    ctrl.sync();
    expect(ctrl.state).toBe('COOLING');

    const gazeCountBefore = gazeChanges.length;
    // 推过 45s 冷静期 → 恢复 READY，随后能再次触发微视线和闲时 clip
    vi.advanceTimersByTime(IDLE_AMBIENT_MIN_IDLE_MS);
    expect(ctrl.state).toBe('READY');

    vi.advanceTimersByTime(10_000);
    expect(ctrl.state).toBe('PLAYING_GAZE');
    expect(gazeChanges.length).toBeGreaterThan(gazeCountBefore);

    vi.advanceTimersByTime(1_500);
    expect(ctrl.state).toBe('READY');

    // 再推到 25s 节点命中下一条闲时 clip
    vi.advanceTimersByTime(15_000);
    await Promise.resolve();
    expect(ctrl.state).toBe('PLAYING_CLIP');
    expect(engine.playedClips.length).toBe(playedBefore + 1);

    ctrl.dispose();
    gazeCtrl.dispose();
  });

  it('回归 F1 边界：多次连续抢占、软忙碌期抢占、异步加载期失败返回 false 均不卡死', async () => {
    const engine = createMockEngine();
    let speaking = false;
    let transientSubtitle = false;

    const ctrl = createStageIdleAmbientController({
      getEngine: () => engine,
      isEnabled: () => true,
      isReducedMotion: () => false,
      isVisible: () => true,
      isSpeaking: () => speaking,
      hasTransientSubtitle: () => transientSubtitle,
      random: () => 0.05,
      minIdleMs: 5_000,
      clipMinIntervalMs: 3_000,
      clipMaxIntervalMs: 3_000,
    });

    ctrl.sync();

    // 第 1 次抢占：被情绪 clip 取消
    vi.advanceTimersByTime(8_000);
    await Promise.resolve();
    expect(ctrl.state).toBe('PLAYING_CLIP');
    engine.preemptWithExternalClip('happy_react', 'cancelled');
    expect(ctrl.state).toBe('COOLING');
    engine.setExternalClip(null);

    // 第 2 次抢占：被外部 stopClip / 说话打断（reason='stopped'），同步进入 speaking=true
    vi.advanceTimersByTime(8_000);
    await Promise.resolve();
    expect(ctrl.state).toBe('PLAYING_CLIP');
    speaking = true;
    engine.finishActiveClip('stopped');
    expect(ctrl.state).toBe('BUSY');
    speaking = false;
    ctrl.sync();
    expect(ctrl.state).toBe('COOLING');

    // 第 3 次抢占：软忙碌（瞬时字幕）期间被外部抢占 → 应立刻切 BUSY，字幕消失后恢复 COOLING→READY
    vi.advanceTimersByTime(8_000);
    await Promise.resolve();
    expect(ctrl.state).toBe('PLAYING_CLIP');
    transientSubtitle = true;
    ctrl.sync();
    expect(ctrl.state).toBe('PLAYING_CLIP'); // 软忙碌不主动打断已播闲时片段
    engine.preemptWithExternalClip('pet_react', 'cancelled');
    expect(ctrl.state).toBe('BUSY');
    engine.setExternalClip(null);
    transientSubtitle = false;
    ctrl.sync();
    expect(ctrl.state).toBe('COOLING');

    // 第 4 次：异步 playClip 加载期间被抢占，playClip 最终 resolve(false) 且未触发 onComplete
    const deferred: { resolve?: (ok: boolean) => void } = {};
    engine.playClip.mockImplementationOnce(
      () =>
        new Promise<boolean>((resolve) => {
          deferred.resolve = resolve;
        }),
    );
    vi.advanceTimersByTime(8_000);
    expect(ctrl.state).toBe('PLAYING_CLIP');
    deferred.resolve?.(false);
    await Promise.resolve();
    await Promise.resolve();
    expect(ctrl.state).toBe('READY');

    // 之后仍能再次触发新闲时 clip
    const playedBeforeFinal = engine.playedClips.length;
    vi.advanceTimersByTime(3_000);
    await Promise.resolve();
    expect(ctrl.state).toBe('PLAYING_CLIP');
    expect(engine.playedClips.length).toBe(playedBeforeFinal + 1);

    // 第 5 次：极端兜底——外部静默改写 currentClip 未回调 onComplete 时，sync / recordInteraction 也能自愈
    engine.setExternalClip('turn_side');
    ctrl.recordInteraction({ interrupt: false });
    expect(ctrl.state).toBe('COOLING');

    ctrl.dispose();
  });

  it('回归 F2（Phase 0 #9）：awaitingReply→up 不被同 tick sync 清掉，稳定保持 1.2s；收到回复/说话/交互/指针均正常打断', async () => {
    const engine = createMockEngine();
    const gazeCtrl = createGazeController({
      throttleMs: 0,
      hysteresisMs: 0,
      idleReturnMs: 0,
      allowUp: true,
      allowDown: true,
      onChange: (dir) => {
        void engine.setGaze(dir);
      },
      onAmbientClear: () => {
        void engine.setGaze(null);
      },
    });

    const speaking = ref(false);
    const awaitingReply = ref(false);
    const focusing = ref(false);
    const enabled = ref(true);

    const ctrl = createStageIdleAmbientController({
      getEngine: () => engine,
      getGazeController: () => gazeCtrl,
      isEnabled: () => enabled.value,
      isReducedMotion: () => false,
      isVisible: () => true,
      isFocusing: () => focusing.value,
      isSpeaking: () => speaking.value,
      isAwaitingReply: () => awaitingReply.value,
      random: () => 0.05,
      minIdleMs: 1_000,
      gazeMinIntervalMs: 2_000,
      gazeMaxIntervalMs: 2_000,
      gazeHoldMinMs: 2_000,
      gazeHoldMaxMs: 2_000,
      clipMinIntervalMs: 60_000,
      clipMaxIntervalMs: 60_000,
    });

    // 精确复刻 StageView.vue 两条同 tick 触发的 watch 顺序
    const stopDialogueWatch = watch(
      [speaking, awaitingReply],
      ([s, a], [prevS, prevA]) => {
        if (s && !prevS) {
          ctrl.nudgeDialogueGaze('speaking');
        } else if (a && !prevA && !s) {
          ctrl.nudgeDialogueGaze('thinking');
        } else if (!a && prevA && !s) {
          ctrl.nudgeDialogueGaze('reply');
        }
      },
    );
    const stopSyncWatch = watch([enabled, focusing, speaking, awaitingReply], () => {
      ctrl.sync();
    });

    ctrl.sync();

    // 1. awaitingReply=true：setGaze 序列必须只有 ['up']，绝不出现同 tick null
    awaitingReply.value = true;
    await nextTick();
    expect(ctrl.state).toBe('BUSY');
    expect(gazeCtrl.direction).toBe('up');
    expect(gazeCtrl.ambientActive).toBe(true);
    expect(engine.gazeCalls).toEqual(['up']);

    // 等待期间额外触发 sync()（如无关状态更新）也不误清思索视线
    vi.advanceTimersByTime(500);
    ctrl.sync();
    expect(gazeCtrl.direction).toBe('up');
    expect(engine.gazeCalls).toEqual(['up']);

    // 1.1s 时仍保持 up；满 1.2s 后自动归位 null
    vi.advanceTimersByTime(DIALOGUE_THINKING_GAZE_HOLD_MS - 600);
    expect(gazeCtrl.direction).toBe('up');
    expect(engine.gazeCalls).toEqual(['up']);
    vi.advanceTimersByTime(100);
    expect(gazeCtrl.ambientActive).toBe(false);
    expect(gazeCtrl.direction).toBe('center');
    expect(engine.gazeCalls.at(-1)).toBeNull();

    // 2. 纯文本收到回复（awaitingReply true→false 且不说话）：立即回中，无需等满 1.2s
    awaitingReply.value = false;
    await nextTick();
    engine.gazeCalls.length = 0;

    awaitingReply.value = true;
    await nextTick();
    expect(engine.gazeCalls).toEqual(['up']);
    vi.advanceTimersByTime(300);
    awaitingReply.value = false;
    await nextTick();
    expect(gazeCtrl.ambientActive).toBe(false);
    expect(gazeCtrl.direction).toBe('center');
    expect(engine.gazeCalls.at(-1)).toBeNull();

    // 3. 开口说话（speaking false→true）：立即回中
    engine.gazeCalls.length = 0;
    awaitingReply.value = true;
    await nextTick();
    expect(engine.gazeCalls).toEqual(['up']);
    vi.advanceTimersByTime(300);
    awaitingReply.value = false;
    speaking.value = true;
    await nextTick();
    expect(gazeCtrl.ambientActive).toBe(false);
    expect(engine.gazeCalls.at(-1)).toBeNull();
    speaking.value = false;
    await nextTick();

    // 4. 交互打断（recordInteraction）立即清掉思索视线
    engine.gazeCalls.length = 0;
    awaitingReply.value = true;
    await nextTick();
    expect(engine.gazeCalls).toEqual(['up']);
    ctrl.recordInteraction({ interrupt: true });
    expect(gazeCtrl.ambientActive).toBe(false);
    expect(engine.gazeCalls.at(-1)).toBeNull();
    awaitingReply.value = false;
    await nextTick();

    // 5. 指针移动优先权：思索期间移动鼠标立即交权给鼠标，1.2s 后绝不覆盖鼠标方向
    engine.gazeCalls.length = 0;
    awaitingReply.value = true;
    await nextTick();
    expect(engine.gazeCalls).toEqual(['up']);
    gazeCtrl.onPointerMove(0.1, 0.5);
    ctrl.onPointerMove();
    expect(gazeCtrl.direction).toBe('left');
    expect(gazeCtrl.ambientActive).toBe(false);
    vi.advanceTimersByTime(DIALOGUE_THINKING_GAZE_HOLD_MS + 200);
    expect(gazeCtrl.direction).toBe('left');
    awaitingReply.value = false;
    await nextTick();

    // 6. 其它硬忙（focusing=true）与硬暂停（enabled=false）仍立即清掉思索视线与自主微视线
    vi.advanceTimersByTime(IDLE_GAZE_POINTER_IDLE_MS + 2_000);
    engine.gazeCalls.length = 0;
    awaitingReply.value = true;
    await nextTick();
    expect(engine.gazeCalls).toEqual(['up']);
    focusing.value = true;
    await nextTick();
    expect(gazeCtrl.ambientActive).toBe(false);
    expect(engine.gazeCalls.at(-1)).toBeNull();
    focusing.value = false;
    awaitingReply.value = false;
    await nextTick();

    engine.gazeCalls.length = 0;
    awaitingReply.value = true;
    await nextTick();
    expect(engine.gazeCalls).toEqual(['up']);
    enabled.value = false;
    await nextTick();
    expect(ctrl.state).toBe('SUSPENDED');
    expect(gazeCtrl.ambientActive).toBe(false);
    expect(engine.gazeCalls.at(-1)).toBeNull();
    enabled.value = true;
    awaitingReply.value = false;
    await nextTick();

    // 7. 自主微视线漫游与打字 down 1.5s 不回退
    vi.advanceTimersByTime(1_000 + 2_000);
    expect(ctrl.state).toBe('PLAYING_GAZE');
    expect(gazeCtrl.ambientActive).toBe(true);
    // 硬忙（非 thinking）立即清掉自主微视线
    focusing.value = true;
    await nextTick();
    expect(ctrl.state).toBe('BUSY');
    expect(gazeCtrl.ambientActive).toBe(false);
    focusing.value = false;
    await nextTick();

    ctrl.recordInteraction({ interrupt: false });
    expect(ctrl.nudgeDialogueGaze('typing')).toBe(true);
    expect(gazeCtrl.direction).toBe('down');
    vi.advanceTimersByTime(DIALOGUE_TYPING_GAZE_HOLD_MS - 100);
    expect(gazeCtrl.direction).toBe('down');
    vi.advanceTimersByTime(100);
    expect(gazeCtrl.ambientActive).toBe(false);

    // 8. 闲时 clip 播放中突然 awaitingReply=true：打断自身闲时 clip 且正常抬头看 up（无同 tick null）
    vi.advanceTimersByTime(65_000);
    await Promise.resolve();
    expect(ctrl.state).toBe('PLAYING_CLIP');
    engine.gazeCalls.length = 0;
    awaitingReply.value = true;
    await nextTick();
    expect(ctrl.state).toBe('BUSY');
    expect(gazeCtrl.direction).toBe('up');
    expect(engine.gazeCalls).toEqual(['up']);

    stopDialogueWatch();
    stopSyncWatch();
    ctrl.dispose();
    gazeCtrl.dispose();
  });

  it('StageView 接线：收到纯文本回复回中 gaze、独处长按打断闲时调度、且 getSceneFeatures 暴露 window:true', () => {
    const stageSfc = readFileSync(new URL('./StageView.vue', import.meta.url), 'utf8');
    expect(stageSfc).toContain("idleAmbient.nudgeDialogueGaze('reply')");
    const startLonerFn = stageSfc.match(/function startLonerPress[\s\S]*?\n\}/)?.[0] ?? '';
    expect(startLonerFn).toContain('idleAmbient.recordInteraction({ interrupt: true })');
    expect(stageSfc).toMatch(/getSceneFeatures:\s*\(\)\s*=>\s*\(\{[^}]*window:\s*true/);
  });

  it('新生成 fullFrame 闲时片段（window_idle / hair_tidy / hair_tuck）：带 window 特征可达，window_idle 触发右看预视线，播单周期 loop:false', async () => {
    const clipMeta = {
      window_idle: {
        kind: 'frames',
        frames: Array.from({ length: 24 }, (_, i) => `clips/window_idle/f${String(i).padStart(2, '0')}.webp`),
        fps: 8,
        loop: true,
        packWidth: 960,
        source: 'generated',
        fullFrame: true,
        cooldownMs: 480000,
      },
      hair_tidy: {
        kind: 'frames',
        frames: Array.from({ length: 20 }, (_, i) => `clips/hair_tidy/f${String(i).padStart(2, '0')}.webp`),
        fps: 8,
        loop: true,
        packWidth: 960,
        source: 'generated',
        fullFrame: true,
        cooldownMs: 420000,
      },
      hair_tuck: {
        kind: 'frames',
        frames: Array.from({ length: 20 }, (_, i) => `clips/hair_tuck/f${String(i).padStart(2, '0')}.webp`),
        fps: 8,
        loop: true,
        packWidth: 960,
        source: 'generated',
        fullFrame: true,
        cooldownMs: 600000,
      },
    };

    // 1. 仅放 window_idle，scene.window=true 时先预看右侧再以 loop:false 播单周期
    const engWin = createMockEngine({ clips: ['window_idle'], clipMeta, hasGaze: true });
    const gazeCtrl = createGazeController({
      allowUp: true,
      allowDown: true,
      idleReturnMs: 0,
      onChange: (dir) => { void engWin.setGaze(dir); },
      onAmbientClear: () => { void engWin.setGaze(null); },
    });
    const cWin = createStageIdleAmbientController({
      getEngine: () => engWin,
      getGazeController: () => gazeCtrl,
      getSceneFeatures: () => ({ window: true, keyboard: true }),
      isEnabled: () => true,
      isReducedMotion: () => false,
      isVisible: () => true,
      random: () => 0.05,
      minIdleMs: 95_000,
      gazeMinIntervalMs: 600_000,
      gazeMaxIntervalMs: 600_000,
      clipMinIntervalMs: 5_000,
      clipMaxIntervalMs: 5_000,
    });
    cWin.sync();
    vi.advanceTimersByTime(100_000);
    // 命中 window_idle 后先向右看，再经 frameDelay 后播片
    expect(engWin.gazeCalls).toContain('right');
    vi.advanceTimersByTime(300);
    await Promise.resolve();
    expect(engWin.playedClips).toHaveLength(1);
    expect(engWin.playedClips[0].id).toBe('window_idle');
    expect(engWin.playedClips[0].opts).toMatchObject({
      loop: false,
      managedCooldown: true,
      interruptOnSpeech: true,
      enterFadeMs: IDLE_CLIP_ENTER_FADE_MS,
      exitFadeMs: IDLE_CLIP_EXIT_FADE_MS,
    });
    cWin.dispose();
    gazeCtrl.dispose();

    // 2. scene.window=false 时 window_idle 被跳过，改命中 hair_tidy / hair_tuck 且同样传 loop:false
    const engNoWin = createMockEngine({
      clips: ['window_idle', 'hair_tidy', 'hair_tuck'],
      clipMeta,
      hasGaze: false,
    });
    const cNoWin = createStageIdleAmbientController({
      getEngine: () => engNoWin,
      getSceneFeatures: () => ({ window: false, keyboard: true }),
      isEnabled: () => true,
      isReducedMotion: () => false,
      isVisible: () => true,
      random: () => 0.05,
      minIdleMs: 95_000,
      clipMinIntervalMs: 5_000,
      clipMaxIntervalMs: 5_000,
    });
    cNoWin.sync();
    vi.advanceTimersByTime(100_000);
    await Promise.resolve();
    expect(engNoWin.playedClips).toHaveLength(1);
    expect(['hair_tidy', 'hair_tuck']).toContain(engNoWin.playedClips[0].id);
    expect(engNoWin.playedClips[0].opts?.loop).toBe(false);
    cNoWin.dispose();
  });

  it('强情绪自动回归：落定 happy/annoyed/blush 静置 3 分钟温和淡回 normal，并重新解锁闲时片段池', async () => {
    expect(STRONG_EMOTION_AUTO_RELAX_MS).toBe(3 * 60 * 1000);
    expect(isAutoRelaxableStrongExpression('happy', null)).toBe(true);
    expect(isAutoRelaxableStrongExpression('annoyed', null)).toBe(true);
    expect(isAutoRelaxableStrongExpression('blush', null)).toBe(true);
    expect(isAutoRelaxableStrongExpression('xmas_happy', null)).toBe(true);
    expect(isAutoRelaxableStrongExpression('normal', null)).toBe(false);
    expect(isAutoRelaxableStrongExpression('eyes_closed', null)).toBe(false);
    expect(isAutoRelaxableStrongExpression('sad', null)).toBe(false);
    expect(isAutoRelaxableStrongExpression('singing', null)).toBe(false);
    expect(isAutoRelaxableStrongExpression('happy', 'pose-sit')).toBe(false);
    expect(resolveRelaxTargetExpression('happy')).toBe('normal');
    expect(resolveRelaxTargetExpression('xmas_annoyed')).toBe('xmas_normal');

    for (const strongExpr of ['happy', 'annoyed', 'blush'] as const) {
      const engine = createMockEngine({ expression: strongExpr, pose: null });
      const setExpressionCalls: string[] = [];
      engine.setExpression = vi.fn(async (name: string) => {
        setExpressionCalls.push(name);
        engine.state.expression = name;
      });
      const relaxedEvents: Array<[string, string]> = [];

      const ctrl = createStageIdleAmbientController({
        getEngine: () => engine,
        now: () => Date.now(),
        random: () => 0.1,
        minIdleMs: 1_000,
        clipMinIntervalMs: 5_000,
        clipMaxIntervalMs: 5_000,
        gazeMinIntervalMs: 60_000,
        gazeMaxIntervalMs: 60_000,
        onEmotionRelax: (from, to) => relaxedEvents.push([from, to]),
      });

      ctrl.sync();
      // 静置 1 分钟期间仍为强情绪：闲时片段池跳过（不会触发）
      vi.advanceTimersByTime(60_000);
      await Promise.resolve();
      expect(engine.state.expression).toBe(strongExpr);
      expect(engine.playClip).not.toHaveBeenCalled();

      // 满 3 分钟无交互 → 温和淡回 normal
      vi.advanceTimersByTime(STRONG_EMOTION_AUTO_RELAX_MS - 60_000);
      await Promise.resolve();
      expect(setExpressionCalls).toEqual(['normal']);
      expect(engine.state.expression).toBe('normal');
      expect(relaxedEvents).toEqual([[strongExpr, 'normal']]);

      // 此时 FULL_AMBIENT_EXPRESSIONS 重新可用，下一拍闲时片段正常触发
      vi.advanceTimersByTime(5_000);
      await Promise.resolve();
      expect(engine.playClip).toHaveBeenCalledTimes(1);

      ctrl.dispose();
    }
  });

  it('强情绪自动回归：期间有交互重置计时；说话/录音/等回复/专注/通话/播片期间不误回归', async () => {
    const engine = createMockEngine({ expression: 'happy', pose: null });
    const setExpression = vi.fn(async (name: string) => {
      engine.state.expression = name;
    });
    engine.setExpression = setExpression;

    let speaking = false;
    let recording = false;
    let awaitingReply = false;
    let focusing = false;
    let realtimeCall = false;

    const ctrl = createStageIdleAmbientController({
      getEngine: () => engine,
      isSpeaking: () => speaking,
      isRecording: () => recording,
      isAwaitingReply: () => awaitingReply,
      isFocusing: () => focusing,
      isRealtimeCall: () => realtimeCall,
      now: () => Date.now(),
      random: () => 0.1,
      minIdleMs: 1_000,
      emotionRelaxMs: 180_000,
      clipMinIntervalMs: 30_000,
      clipMaxIntervalMs: 30_000,
    });

    ctrl.sync();
    // 经过 2 分钟后用户交互：计时重置
    vi.advanceTimersByTime(120_000);
    ctrl.recordInteraction({ interrupt: false });
    // 再过 2 分钟（距最初 4 分钟，但距交互仅 2 分钟）：绝不提前回归
    vi.advanceTimersByTime(120_000);
    await Promise.resolve();
    expect(setExpression).not.toHaveBeenCalled();
    expect(engine.state.expression).toBe('happy');

    // 再过 1 分钟（距上次交互满 3 分钟）：回归 normal
    vi.advanceTimersByTime(60_000);
    await Promise.resolve();
    expect(setExpression).toHaveBeenCalledWith('normal');

    // 忙碌态与播片保护：处于说话/录音/等回复/专注/通话/播片时绝不触发回归
    setExpression.mockClear();
    const busyChecks: Array<{ enter: () => void; leave: () => void }> = [
      { enter: () => { speaking = true; }, leave: () => { speaking = false; } },
      { enter: () => { recording = true; }, leave: () => { recording = false; } },
      { enter: () => { awaitingReply = true; }, leave: () => { awaitingReply = false; } },
      { enter: () => { focusing = true; }, leave: () => { focusing = false; } },
      { enter: () => { realtimeCall = true; }, leave: () => { realtimeCall = false; } },
      { enter: () => { engine.setExternalClip('pet_react'); }, leave: () => { engine.setExternalClip(null); } },
    ];

    for (const bc of busyChecks) {
      engine.state.expression = 'blush';
      bc.enter();
      ctrl.sync();
      vi.advanceTimersByTime(240_000);
      await Promise.resolve();
      expect(setExpression).not.toHaveBeenCalled();
      expect(engine.state.expression).toBe('blush');
      bc.leave();
      ctrl.sync();
    }

    // 圣诞皮肤强情绪回归保留 xmas_ 前缀（淡回 xmas_normal，不会剥掉圣诞服）
    engine.state.expression = 'xmas_happy';
    ctrl.recordInteraction({ interrupt: false });
    vi.advanceTimersByTime(180_000);
    await Promise.resolve();
    expect(setExpression).toHaveBeenCalledWith('xmas_normal');

    ctrl.dispose();
  });
});
