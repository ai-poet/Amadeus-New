import { playWindowTransition } from '@/app/composables/useWindowTransition';
import { toast } from '@/app/platform/feedback';
import { showDesktopPetBubble } from '@/app/platform/nsgo';
import { getPlatformCapabilities } from '@/app/platform/platformCapabilities';
import { playSfx } from '@/app/services/audio/sfx';
import type { Emotion } from '@/app/services/websocket/types';
import { isSingingEmotion, prefersReducedMotion, type PlayClipOptions } from '@/app/stage';
import { stageBus } from '@/app/stage/bus';
import {
  onFocusTransition,
  useAmFocusStore,
  type FocusTransitionEvent,
} from '@/app/stores/focus';

export const FOCUS_SIT_DOWN_CLIP = 'sit_down';
export const FOCUS_WRITE_LOOP_CLIP = 'focus_write_loop';
export const FOCUS_STRETCH_CLIP = 'stretch';
export const FOCUS_STAND_UP_CLIP = 'stand_up';
export const FOCUS_ENTER_TRANSITION = 'focus_enter';
export const FOCUS_EXIT_TRANSITION = 'focus_exit';
/** 主动结束专注时触发 focus_exit 转场的最短已专注时长（秒） */
export const FOCUS_EXIT_MIN_ELAPSED_SECONDS = 5;

export interface StageFocusVisualEngine {
  playMotion: (action: string) => unknown;
  playClip?: (id: string, opts?: PlayClipOptions) => unknown;
  stopClip?: () => void;
  isPlayingClip?: () => boolean;
  hasClip?: (id: string) => boolean;
  readonly currentClip?: string | null;
  readonly loadingClip?: string | null;
  readonly currentSkin?: string;
  readonly currentPose?: string | null;
  readonly isLowPower?: boolean;
  showStaticFrame?: (name: string, pose?: string) => Promise<void>;
  hasStaticFrame?: (candidate: string) => boolean;
  resetIdleTimer?: () => void;
}

export interface StageFocusVisualOptions {
  getEngine?: () => StageFocusVisualEngine | null | undefined;
  getEmotion: () => Emotion;
  setEmotion: (emotion: Emotion) => void;
  isSpeaking: () => boolean;
  isRecording: () => boolean;
  onSubtitle: (text: string, fading: boolean) => void;
  playAudio?: (file: string, opts?: { volume?: number }) => void;
  isReducedMotion?: () => boolean;
}

export interface StageFocusVisualHandler {
  handle(ev: FocusTransitionEvent): void;
  /** 专注态或忙碌态变化时同步 focus_write_loop 循环（专注空闲播 focus_write_loop，说话/暂停时停播） */
  syncIdleState(state: { focusing: boolean; busy: boolean }): void;
  dispose(): void;
}

const FOCUS_SUBTITLE_FADE_TAIL_MS = 450;

/**
 * 舞台页的专注状态反馈控制器：
 * - 专注开始 / 休息结束：播 sit_down，结束后（或 sit_down 不可用时）进入 focus_write_loop（loop: true）；
 *   显示简短红莉栖字幕提示（~4.5s 自动淡出），无 clip 时休息结束回落 salute 动作
 * - 专注进行中且空闲：维持 focus_write_loop 循环；说话/录音/暂停时停播让位给实时分层
 * - 专注完成进入休息：stopClip 后优先播 stretch 片段（不可用回落 stretch 动作 + happy 表情）
 *   + 红莉栖休息台词（~6s）+ 轻柔提示语音（nice.ogg）
 * - 主动结束：stopClip 后播 stand_up 片段；专注 ≥60s 显示今日累计专注摘要字幕
 */
export function createStageFocusVisualHandler(
  opts: StageFocusVisualOptions,
): StageFocusVisualHandler {
  const getEngine = opts.getEngine ?? (() => stageBus.engine);
  const playAudio = opts.playAudio ?? playSfx;
  const isReducedMotion = opts.isReducedMotion ?? prefersReducedMotion;

  let fadeTimer: ReturnType<typeof setTimeout> | null = null;
  let clearTimer: ReturnType<typeof setTimeout> | null = null;
  let restoreEmotion: Emotion | null = null;
  let appliedEmotion: Emotion | null = null;
  let focusing = false;
  let busy = false;
  let sitDownPending = false;
  let disposed = false;
  let focusSeq = 0;
  let loopEngine: StageFocusVisualEngine | null = null;
  let lastStart = -1;

  function showFocusStill(seated: boolean) {
    const engine = getEngine();
    if (!engine?.showStaticFrame || disposed || (seated && (busy || opts.isSpeaking() || opts.isRecording()))) return;
    const christmas = engine.currentSkin === 'christmas';
    const sit = !christmas && seated && engine.hasStaticFrame?.('normal/pose-sit');
    void engine.showStaticFrame(christmas ? 'xmas_normal' : 'normal', sit ? 'pose-sit' : undefined).catch(() => {});
  }

  function clearTimers() {
    if (fadeTimer !== null) {
      clearTimeout(fadeTimer);
      fadeTimer = null;
    }
    if (clearTimer !== null) {
      clearTimeout(clearTimer);
      clearTimer = null;
    }
  }

  function applyFocusEmotion(emotion: Emotion) {
    if (!opts.isSpeaking() && !isSingingEmotion(opts.getEmotion())) {
      if (restoreEmotion === null) {
        restoreEmotion = opts.getEmotion();
      }
      appliedEmotion = emotion;
      opts.setEmotion(emotion);
    }
  }

  function showSubtitle(text: string, durationMs: number, emotion?: Emotion) {
    if (!text.trim()) return;
    clearTimers();

    if (emotion) {
      applyFocusEmotion(emotion);
    }

    opts.onSubtitle(text, false);
    const fadeAt = Math.max(0, durationMs - FOCUS_SUBTITLE_FADE_TAIL_MS);
    fadeTimer = setTimeout(() => {
      fadeTimer = null;
      opts.onSubtitle(text, true);
    }, fadeAt);

    clearTimer = setTimeout(() => {
      clearTimer = null;
      opts.onSubtitle('', false);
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
    }, durationMs);
  }

  function playMotion(action: string) {
    const engine = getEngine();
    if (!engine || typeof engine.playMotion !== 'function') return;
    try {
      void Promise.resolve(engine.playMotion(action)).catch(() => {});
    } catch {
      // ignore
    }
    try {
      engine.resetIdleTimer?.();
    } catch {
      // ignore
    }
  }

  function canPlayFocusClip(): boolean {
    return (
      !disposed &&
      !isReducedMotion() && !getEngine()?.isLowPower &&
      getEngine()?.currentSkin !== 'christmas' &&
      (typeof document === 'undefined' || !document.hidden) &&
      !opts.isSpeaking() &&
      !opts.isRecording() &&
      !isSingingEmotion(opts.getEmotion())
    );
  }

  function isFocusLoopClip(clipId: string | null | undefined): boolean {
    return clipId === FOCUS_WRITE_LOOP_CLIP;
  }

  function stopActiveClip(onlyIdleLoop = false) {
    const engine = getEngine();
    if (!engine || typeof engine.stopClip !== 'function') return;
    const current = engine.loadingClip ?? engine.currentClip;
    if (onlyIdleLoop && !isFocusLoopClip(current) && current !== FOCUS_SIT_DOWN_CLIP &&
        (current || (!sitDownPending && !loopEngine))) return;
    try {
      engine.stopClip();
    } catch {
      // ignore
    }
  }

  function startIdleLoop(expectedSeq: number, onUnavailable?: () => void) {
    if (disposed || !focusing || busy || expectedSeq !== focusSeq) return;
    if (!canPlayFocusClip()) {
      if (getEngine()?.showStaticFrame) showFocusStill(true);
      else onUnavailable?.();
      return;
    }
    const engine = getEngine();
    if (!engine || typeof engine.playClip !== 'function') {
      onUnavailable?.();
      return;
    }
    if (loopEngine === engine || engine.isPlayingClip?.() || engine.loadingClip) return;
    loopEngine = engine;
    const fallback = () => {
      if (expectedSeq !== focusSeq || disposed || busy || !focusing || loopEngine !== engine) return;
      if (engine.showStaticFrame) showFocusStill(true);
      else onUnavailable?.();
    };

    const loopOpts: PlayClipOptions = { loop: true, interruptOnSpeech: true };
    const hasWriteLoop =
      typeof engine.hasClip === 'function' ? engine.hasClip(FOCUS_WRITE_LOOP_CLIP) : true;
    if (!hasWriteLoop || engine.showStaticFrame && engine.currentPose !== 'pose-sit') {
      fallback();
      return;
    }

    try {
      void Promise.resolve(engine.playClip(FOCUS_WRITE_LOOP_CLIP, loopOpts))
        .then(played => { if (played === false) fallback(); })
        .catch(fallback);
    } catch {
      fallback();
    }
  }

  function startFocusClipSequence(fallbackMotion?: string) {
    focusing = true;
    const seq = ++focusSeq;
    loopEngine = null;
    const engine = getEngine();

    if (!canPlayFocusClip() || !engine || typeof engine.playClip !== 'function') {
      sitDownPending = false;
      if (engine?.showStaticFrame) showFocusStill(true);
      else if (fallbackMotion) playMotion(fallbackMotion);
      return;
    }

    sitDownPending = true;
    try {
      void Promise.resolve(
        engine.playClip(FOCUS_SIT_DOWN_CLIP, {
          onComplete: (reason) => {
            if (seq !== focusSeq) return;
            sitDownPending = false;
            if (reason === 'finished' && focusing && !busy) {
              startIdleLoop(seq);
            }
          },
        }),
      )
        .then((played) => {
          if (seq !== focusSeq) return;
          if (played === false) {
            sitDownPending = false;
            startIdleLoop(seq, () => {
              if (fallbackMotion) playMotion(fallbackMotion);
            });
          }
        })
        .catch(() => {
          if (seq !== focusSeq) return;
          sitDownPending = false;
          startIdleLoop(seq, () => {
            if (fallbackMotion) playMotion(fallbackMotion);
          });
        });
    } catch {
      sitDownPending = false;
      if (fallbackMotion) playMotion(fallbackMotion);
    }
  }

  function triggerFocusEnterTransition() {
    if (!canPlayFocusClip()) return;
    void playWindowTransition(FOCUS_ENTER_TRANSITION, { isReducedMotion });
  }

  function triggerFocusExitTransition() {
    if (!canPlayFocusClip()) return;
    void playWindowTransition(FOCUS_EXIT_TRANSITION, { isReducedMotion });
  }

  function handle(ev: FocusTransitionEvent) {
    if (disposed) return;
    if (ev.kind === 'focus-start' || ev.kind === 'break-end') {
      if (focusing && ev.seq === lastStart) return;
      lastStart = ev.seq;
    } else {
      loopEngine = null;
    }
    switch (ev.kind) {
      case 'focus-start': {
        const enteringFocus = !focusing;
        showSubtitle(ev.quote, 4500);
        startFocusClipSequence();
        if (enteringFocus) triggerFocusEnterTransition();
        break;
      }
      case 'focus-complete': {
        const wasFocusing = focusing;
        focusing = false;
        sitDownPending = false;
        const seq = ++focusSeq;
        stopActiveClip(false);
        if (wasFocusing) triggerFocusExitTransition();

        const engine = getEngine();
        const tryStretchClip =
          canPlayFocusClip() && Boolean(engine && typeof engine.playClip === 'function');
        if (tryStretchClip && engine?.playClip) {
          showSubtitle(ev.quote, 6200);
          try {
            void Promise.resolve(engine.playClip(FOCUS_STRETCH_CLIP))
              .then((played) => {
                if (played === false && seq === focusSeq && !disposed) {
                  playMotion('stretch');
                  applyFocusEmotion('happy');
                }
              })
              .catch(() => {
                if (seq === focusSeq && !disposed) {
                  playMotion('stretch');
                  applyFocusEmotion('happy');
                }
              });
          } catch {
            playMotion('stretch');
            applyFocusEmotion('happy');
          }
        } else if (engine?.showStaticFrame) {
          if (!opts.isSpeaking() && !opts.isRecording()) showFocusStill(false);
          showSubtitle(ev.quote, 6200);
        } else {
          playMotion('stretch');
          showSubtitle(ev.quote, 6200, 'happy');
        }

        if (!opts.isSpeaking() && !opts.isRecording()) {
          try {
            playAudio('nice.ogg', { volume: 0.3 });
          } catch {
            // ignore
          }
        }
        break;
      }
      case 'break-end': {
        const enteringFocus = !focusing;
        showSubtitle(ev.quote, 4500);
        startFocusClipSequence('salute');
        if (enteringFocus) triggerFocusEnterTransition();
        break;
      }
      case 'stop': {
        const wasFocusing = focusing;
        focusing = false;
        sitDownPending = false;
        const seq = ++focusSeq;
        stopActiveClip(false);

        // D6: 仅当真正离开专注坐姿（wasFocusing）且专注 ≥5s 时播 focus_exit，
        // 仅当 wasFocusing 时播 stand_up，修复 break → stop 误播起身的穿帮
        if (wasFocusing && ev.elapsedSeconds >= FOCUS_EXIT_MIN_ELAPSED_SECONDS) {
          triggerFocusExitTransition();
        }

        const showSummary = ev.elapsedSeconds >= 60 || ev.sessions > 0;
        const engine = getEngine();
        const tryStandUpClip =
          wasFocusing &&
          canPlayFocusClip() &&
          Boolean(engine && typeof engine.playClip === 'function');

        if (!tryStandUpClip && engine?.currentPose === 'pose-sit') showFocusStill(false);
        if (tryStandUpClip && engine?.playClip) {
          if (showSummary) {
            showSubtitle(ev.summaryText, 4800);
          } else {
            clearTimers();
            opts.onSubtitle('', false);
          }
          try {
            void Promise.resolve(engine.playClip(FOCUS_STAND_UP_CLIP))
              .then((played) => {
                if (played === false && showSummary && seq === focusSeq && !disposed) {
                  applyFocusEmotion('happy');
                }
              })
              .catch(() => {
                if (showSummary && seq === focusSeq && !disposed) {
                  applyFocusEmotion('happy');
                }
              });
          } catch {
            if (showSummary) applyFocusEmotion('happy');
          }
        } else if (showSummary) {
          showSubtitle(ev.summaryText, 4800, 'happy');
        } else {
          clearTimers();
          opts.onSubtitle('', false);
        }
        break;
      }
    }
  }

  function syncIdleState(state: { focusing: boolean; busy: boolean }) {
    if (disposed) return;
    focusing = state.focusing;
    busy = state.busy;

    if (!focusing || busy) {
      const engine = getEngine();
      ++focusSeq;
      stopActiveClip(true);
      sitDownPending = false;
      loopEngine = null;
      if (engine?.currentPose === 'pose-sit' && !engine.isPlayingClip?.() && !engine.loadingClip) showFocusStill(false);
      return;
    }

    if (!sitDownPending) {
      startIdleLoop(focusSeq);
    }
  }

  function dispose() {
    disposed = true;
    focusing = false;
    sitDownPending = false;
    ++focusSeq;
    stopActiveClip(true);
    clearTimers();
    restoreEmotion = null;
    appliedEmotion = null;
    opts.onSubtitle('', false);
  }

  return { handle, syncIdleState, dispose };
}

/**
 * 全局专注陪伴协调器（由 AppShell 挂载）：
 * 1. 启动时恢复 localStorage 中的倒计时与每日统计
 * 2. 页面切回前台时立即对齐时间戳
 * 3. 在专注开始、完成进入休息、休息结束、结束统计时发 toast 与桌宠气泡（pet.control bubble）
 */
export function attachFocusCompanionCoordinator(): () => void {
  const focus = useAmFocusStore();
  focus.hydrate();

  const canShowPetBubble = () => {
    const caps = getPlatformCapabilities();
    return caps.desktopPetWindow || caps.mobileOverlayPet;
  };

  const offTransition = onFocusTransition((ev) => {
    switch (ev.kind) {
      case 'focus-start':
        toast(
          `进入专注模式（${ev.focusMinutes} 分钟）· 已开启不打扰，放点 Lo-Fi 更配哦`,
          'info',
          3600,
        );
        if (canShowPetBubble()) {
          void showDesktopPetBubble(ev.quote, {
            emotion: 'normal',
            durationMs: 4200,
          }).catch(() => {});
        }
        break;
      case 'focus-complete':
        toast(
          `本轮专注完成！${ev.summaryText} 休息 ${ev.breakMinutes} 分钟吧`,
          'success',
          5000,
        );
        if (canShowPetBubble()) {
          void showDesktopPetBubble(ev.quote, {
            emotion: 'happy',
            durationMs: 6500,
          }).catch(() => {});
        }
        break;
      case 'break-end':
        toast(`休息结束，开始新一轮 ${ev.focusMinutes} 分钟专注`, 'info', 3400);
        if (canShowPetBubble()) {
          void showDesktopPetBubble(ev.quote, {
            emotion: 'normal',
            durationMs: 4200,
          }).catch(() => {});
        }
        break;
      case 'stop':
        if (ev.elapsedSeconds >= 60 || ev.sessions > 0) {
          toast(ev.summaryText, 'success', 4200);
          if (canShowPetBubble() && ev.elapsedSeconds >= 60) {
            void showDesktopPetBubble(ev.summaryText, {
              emotion: 'happy',
              durationMs: 5000,
            }).catch(() => {});
          }
        } else {
          toast('已结束本次专注', 'info', 2400);
        }
        break;
    }
  });

  const onVisibility = () => {
    if (typeof document !== 'undefined' && document.visibilityState === 'visible') {
      focus.tick(Date.now());
    }
  };
  if (typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', onVisibility);
  }

  return () => {
    offTransition();
    if (typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', onVisibility);
    }
  };
}
