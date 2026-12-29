import { toast } from '@/app/platform/feedback';
import { isNsgoHost, showDesktopPetBubble } from '@/app/platform/nsgo';
import { playSfx } from '@/app/services/audio/sfx';
import type { Emotion } from '@/app/services/websocket/types';
import { isSingingEmotion } from '@/app/stage';
import { stageBus } from '@/app/stage/bus';
import {
  onFocusTransition,
  useAmFocusStore,
  type FocusTransitionEvent,
} from '@/app/stores/focus';

export interface StageFocusVisualOptions {
  getEngine?: () => { playMotion: (action: string) => unknown; resetIdleTimer?: () => void } | null | undefined;
  getEmotion: () => Emotion;
  setEmotion: (emotion: Emotion) => void;
  isSpeaking: () => boolean;
  isRecording: () => boolean;
  onSubtitle: (text: string, fading: boolean) => void;
  playAudio?: (file: string, opts?: { volume?: number }) => void;
}

export interface StageFocusVisualHandler {
  handle(ev: FocusTransitionEvent): void;
  dispose(): void;
}

const FOCUS_SUBTITLE_FADE_TAIL_MS = 450;

/**
 * 舞台页的专注状态反馈控制器：
 * - 专注开始 / 休息结束：简短红莉栖字幕提示（~4.5s 自动淡出），休息结束轻做 salute 动作
 * - 专注完成进入休息：stretch 伸展动作 + happy 表情 + 红莉栖休息台词（~6s）+ 轻柔提示语音（nice.ogg）
 * - 主动结束（专注 ≥60s）：显示今日累计专注摘要字幕 + 轻微笑表情
 */
export function createStageFocusVisualHandler(
  opts: StageFocusVisualOptions,
): StageFocusVisualHandler {
  const getEngine = opts.getEngine ?? (() => stageBus.engine);
  const playAudio = opts.playAudio ?? playSfx;

  let fadeTimer: ReturnType<typeof setTimeout> | null = null;
  let clearTimer: ReturnType<typeof setTimeout> | null = null;
  let restoreEmotion: Emotion | null = null;
  let appliedEmotion: Emotion | null = null;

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

  function showSubtitle(text: string, durationMs: number, emotion?: Emotion) {
    if (!text.trim()) return;
    clearTimers();

    if (emotion && !opts.isSpeaking() && !isSingingEmotion(opts.getEmotion())) {
      if (restoreEmotion === null) {
        restoreEmotion = opts.getEmotion();
      }
      appliedEmotion = emotion;
      opts.setEmotion(emotion);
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

  function handle(ev: FocusTransitionEvent) {
    switch (ev.kind) {
      case 'focus-start':
        showSubtitle(ev.quote, 4500);
        break;
      case 'focus-complete':
        playMotion('stretch');
        showSubtitle(ev.quote, 6200, 'happy');
        if (!opts.isSpeaking() && !opts.isRecording()) {
          try {
            playAudio('nice.ogg', { volume: 0.3 });
          } catch {
            // ignore
          }
        }
        break;
      case 'break-end':
        playMotion('salute');
        showSubtitle(ev.quote, 4500);
        break;
      case 'stop':
        if (ev.elapsedSeconds >= 60 || ev.sessions > 0) {
          showSubtitle(ev.summaryText, 4800, 'happy');
        } else {
          clearTimers();
          opts.onSubtitle('', false);
        }
        break;
    }
  }

  function dispose() {
    clearTimers();
    restoreEmotion = null;
    appliedEmotion = null;
    opts.onSubtitle('', false);
  }

  return { handle, dispose };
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

  const offTransition = onFocusTransition((ev) => {
    switch (ev.kind) {
      case 'focus-start':
        toast(
          `进入专注模式（${ev.focusMinutes} 分钟）· 已开启不打扰，放点 Lo-Fi 更配哦`,
          'info',
          3600,
        );
        if (isNsgoHost()) {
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
        if (isNsgoHost()) {
          void showDesktopPetBubble(ev.quote, {
            emotion: 'happy',
            durationMs: 6500,
          }).catch(() => {});
        }
        break;
      case 'break-end':
        toast(`休息结束，开始新一轮 ${ev.focusMinutes} 分钟专注`, 'info', 3400);
        if (isNsgoHost()) {
          void showDesktopPetBubble(ev.quote, {
            emotion: 'normal',
            durationMs: 4200,
          }).catch(() => {});
        }
        break;
      case 'stop':
        if (ev.elapsedSeconds >= 60 || ev.sessions > 0) {
          toast(ev.summaryText, 'success', 4200);
          if (isNsgoHost() && ev.elapsedSeconds >= 60) {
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
