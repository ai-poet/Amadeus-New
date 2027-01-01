import { getPrefs } from '@/app/platform/prefs';

/**
 * 界面音效：来电拨号音、闹钟铃声、nullpo 彩蛋语音。
 *
 * 与语音链路（AudioPlayer 的 Opus 流）完全独立 —— 这些是本地 .ogg 短音频，
 * 一个 HTMLAudioElement 就够，不值得占用 WebAudio 图。
 * 单通道：新音效顶掉旧音效，来电音和铃声不该叠在一起响。
 */

// Vite 在构建期把 .ogg 变成带 hash 的 URL；eager 使映射在模块加载时就绪
const AUDIO_URLS = import.meta.glob('@/app/assets/audio/*.ogg', {
  eager: true,
  query: '?url',
  import: 'default',
}) as Record<string, string>;

function urlOf(file: string): string {
  const hit = Object.entries(AUDIO_URLS).find(([path]) => path.endsWith(`/${file}`));
  return hit?.[1] ?? '';
}

export function hasSfx(file: string): boolean {
  return !!urlOf(file);
}

/** 闹钟铃声全集 —— 老版 preferences.xml 里那 7 首 S;G 原声 */
export const RINGTONES = [
  { id: 'gate-of-steiner', label: 'Gate of Steiner', file: 'ringtone-gate-of-steiner.ogg' },
  { id: 'village', label: 'Village', file: 'ringtone-village.ogg' },
  { id: 'beginning-of-fight', label: 'Beginning of Fight', file: 'ringtone-beginning-of-fight.ogg' },
  { id: 'easygoingness', label: 'Easygoingness', file: 'ringtone-easygoingness.ogg' },
  { id: 'reunion', label: 'Reunion', file: 'ringtone-reunion.ogg' },
  { id: 'precaution', label: 'Precaution', file: 'ringtone-precaution.ogg' },
  { id: 'over-the-sky', label: 'Over the Sky', file: 'ringtone-over-the-sky.ogg' },
] as const;

let channel: HTMLAudioElement | null = null;
let eggChannel = false;
let dialing = false;
let channelCleanup: (() => void) | null = null;

export interface PlaySfxOptions {
  loop?: boolean;
  volume?: number;
  egg?: boolean;
  dialing?: boolean;
  onError?: () => void;
  onEnded?: () => void;
}

/**
 * 播放一个音效文件并返回底层 HTMLAudioElement（覆盖当前正在播的）。
 * 正常播完、被 stopSfx/新音效顶掉、自动播放被拦截或加载失败时都会触发一次 onEnded。
 */
export function playSfxAudio(file: string, opts: PlaySfxOptions = {}): HTMLAudioElement | null {
  const url = urlOf(file);
  if (!url) {
    console.warn(`[sfx] 找不到音效 ${file}，先跑 pnpm audio`);
    opts.onError?.();
    opts.onEnded?.();
    return null;
  }
  stopSfx();
  if (typeof Audio === 'undefined') {
    opts.onError?.();
    opts.onEnded?.();
    return null;
  }
  let el: HTMLAudioElement;
  try {
    el = new Audio(url);
  } catch {
    opts.onError?.();
    opts.onEnded?.();
    return null;
  }
  el.loop = opts.loop ?? false;
  el.volume = opts.volume ?? 1;
  channel = el;
  eggChannel = !!opts.egg;
  dialing = !!opts.dialing;

  let settled = false;
  const finish = () => {
    if (settled) return;
    settled = true;
    el.removeEventListener('ended', finish);
    el.removeEventListener('error', fail);
    if (channel === el) {
      channel = null;
      eggChannel = false;
      channelCleanup = null;
    }
    opts.onEnded?.();
  };
  const fail = () => {
    if (settled) return;
    finish();
    opts.onError?.();
  };
  channelCleanup = finish;
  el.addEventListener('ended', finish, { once: true });
  el.addEventListener('error', fail, { once: true });

  try {
    void el.play()?.catch(fail);
  } catch {
    fail();
    return null;
  }
  return el;
}

/** 播放一个音效文件（覆盖当前正在播的）。文件名见 src/assets/audio/ */
export function playSfx(file: string, opts: PlaySfxOptions = {}): void {
  playSfxAudio(file, opts);
}

export function stopSfx(only?: 'egg' | 'dialing'): void {
  // 退出图鉴、暂停游戏或 TTS 抢占时，不得误停后来接管通道的来电铃声。
  if ((only === 'egg' && !eggChannel) || (only === 'dialing' && !dialing)) return;
  dialing = false;
  eggChannel = false;
  const cleanup = channelCleanup;
  channelCleanup = null;
  if (channel) {
    channel.pause();
    channel.src = '';
    channel = null;
  }
  cleanup?.();
}

/** 来电拨号音（tone.ogg，循环） */
export function playCallTone(): void {
  playSfx('call-tone.ogg', { loop: true });
}

/** 当前偏好选定的闹钟铃声（循环）。找不到偏好值时回落第一首 */
export function playAlarmRingtone(): void {
  const id = getPrefs().alarmRingtone;
  const tone = RINGTONES.find((r) => r.id === id) ?? RINGTONES[0];
  playSfx(tone.file, { loop: true });
}
