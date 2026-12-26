import { ref } from 'vue';
import type { Emotion } from '@/app/services/websocket/types';
import { stopSfx } from '@/app/services/audio/sfx';
import { pickGreetingLine, playLine, type VoiceLine } from '@/app/services/guestGreeting';

/** 访客交互触发的登录确认弹窗状态（StageView 渲染 AmDialog，AmNavDrawer 也可唤起） */
export const guestLoginOpen = ref(false);

export function openGuestLogin(): void {
  guestLoginOpen.value = true;
}

export function closeGuestLogin(): void {
  guestLoginOpen.value = false;
}

export function buildLoginRedirectTarget(fullPath: string): {
  name: 'login';
  query: { redirect: string };
} {
  return {
    name: 'login',
    query: { redirect: fullPath || '/chat' },
  };
}

/** 访客输入栅栏键盘触发判定：排除导航/修饰键，避免关闭弹窗还焦或 Tab 切焦点时误弹 */
export function shouldOpenGuestLoginOnKey(key: string): boolean {
  if (!key) return false;
  if (key === 'Enter' || key === ' ' || key === 'Backspace') return true;
  return key.length === 1;
}

export interface BootStageOptions {
  isLoggedIn: boolean;
  ensureSession: () => Promise<void>;
  startGuestGreeting: () => void;
}

/**
 * 舞台挂载初始化分流：
 * - 未登录访客：不调 ensureSession、不建 WS、不产生 bootError，直接启动本地打招呼；
 * - 已登录用户：照常 ensureSession，异常写入 bootError。
 */
export async function bootStageSession(
  opts: BootStageOptions,
): Promise<{ booting: boolean; bootError: string }> {
  if (!opts.isLoggedIn) {
    opts.startGuestGreeting();
    return { booting: false, bootError: '' };
  }
  try {
    await opts.ensureSession();
    return { booting: false, bootError: '' };
  } catch (e) {
    return {
      booting: false,
      bootError: e instanceof Error ? e.message : '初始化失败',
    };
  }
}

export interface GuestGreetingRunnerOptions {
  isGuest: () => boolean;
  onText: (text: string) => void;
  onEmotion: (emotion: Emotion) => void;
  pickLine?: () => VoiceLine;
  play?: (line: VoiceLine) => Promise<void>;
  stopAudio?: () => void;
  /** 浏览器拦截自动播放时至少保留一段问候表情，避免立绘尚未挂载就闪回默认 */
  minHoldMs?: number;
  now?: () => number;
}

export interface GuestGreetingRunner {
  start: () => Promise<VoiceLine | null>;
  stop: () => void;
}

const DEFAULT_MIN_HOLD_MS = 2200;

export function createGuestGreetingRunner(opts: GuestGreetingRunnerOptions): GuestGreetingRunner {
  const pick = opts.pickLine ?? pickGreetingLine;
  const play = opts.play ?? playLine;
  const stopAudio = opts.stopAudio ?? stopSfx;
  const minHoldMs = opts.minHoldMs ?? DEFAULT_MIN_HOLD_MS;
  const now = opts.now ?? Date.now;

  let token = 0;
  let active = false;
  let resetTimer: ReturnType<typeof setTimeout> | null = null;

  function clearResetTimer() {
    if (resetTimer !== null) {
      clearTimeout(resetTimer);
      resetTimer = null;
    }
  }

  function stop() {
    token += 1;
    clearResetTimer();
    if (!active) return;
    active = false;
    stopAudio();
    if (opts.isGuest()) opts.onEmotion('neutral');
  }

  async function start(): Promise<VoiceLine | null> {
    if (!opts.isGuest()) return null;
    const myToken = ++token;
    clearResetTimer();

    const line = pick();
    active = true;
    opts.onText(line.text);
    opts.onEmotion(line.emotion);

    const startedAt = now();
    await play(line);
    if (myToken !== token || !opts.isGuest()) return line;

    const resetEmotion = () => {
      if (myToken !== token || !opts.isGuest()) return;
      active = false;
      opts.onEmotion('neutral');
    };

    const remain = minHoldMs - (now() - startedAt);
    if (remain > 0) {
      resetTimer = setTimeout(() => {
        resetTimer = null;
        resetEmotion();
      }, remain);
    } else {
      resetEmotion();
    }
    return line;
  }

  return { start, stop };
}
