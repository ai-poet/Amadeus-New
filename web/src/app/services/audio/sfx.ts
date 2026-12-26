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
let channelCleanup: (() => void) | null = null;

export interface PlaySfxOptions {
  loop?: boolean;
  volume?: number;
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
    opts.onEnded?.();
    return null;
  }
  stopSfx();
  if (typeof Audio === 'undefined') {
    opts.onEnded?.();
    return null;
  }
  const el = new Audio(url);
  el.loop = opts.loop ?? false;
  el.volume = opts.volume ?? 1;
  channel = el;

  let settled = false;
  const finish = () => {
    if (settled) return;
    settled = true;
    el.removeEventListener('ended', finish);
    el.removeEventListener('error', finish);
    if (channel === el) {
      channel = null;
      channelCleanup = null;
    }
    opts.onEnded?.();
  };
  channelCleanup = finish;
  el.addEventListener('ended', finish, { once: true });
  el.addEventListener('error', finish, { once: true });

  const playResult = el.play();
  if (playResult && typeof playResult.catch === 'function') {
    void playResult.catch(() => {
      // 自动播放被浏览器策略拦下不是错误；原生 WebView 不受限
      finish();
    });
  }
  return el;
}

/** 播放一个音效文件（覆盖当前正在播的）。文件名见 src/assets/audio/ */
export function playSfx(file: string, opts: { loop?: boolean; volume?: number } = {}): void {
  playSfxAudio(file, opts);
}

export function stopSfx(): void {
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
