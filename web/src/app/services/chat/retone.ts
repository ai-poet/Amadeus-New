import type { Emotion } from '@/app/services/websocket/types';
import type { MotionAction } from '@/app/stage';

/**
 * 同一句换语气重说（A7-part1，纯本地、不重新请求模型、不改聊天记录）。
 *
 * 4 种语气全部映射到现有 Emotion（见 websocket/types.ts 的 EMOTIONS）
 * 与现有 manifest clips（缺 clip 时由调用方按 fallbackClips / motion 回退），
 * 仅在有本地音频缓存时用小幅 playbackRate 调整重播，绝不触发网络或 LLM 请求。
 */

export type RetoneTone = 'soft' | 'tsundere' | 'cheerful' | 'cold';

export interface RetoneToneSpec {
  tone: RetoneTone;
  /** 语气展示名 */
  label: string;
  /** 合法服务端 Emotion（驱动现有立绘 emotionMap：blush/annoyed/happy/indifferent） */
  emotion: Emotion;
  /** 优先尝试播放的现有 manifest clip */
  clip: string;
  /** 缺失时的候选回退 clips */
  fallbackClips: readonly string[];
  /** 片段不可用或 reduced-motion 时的回退动作 */
  motion: MotionAction;
  /** 本地短暂展示的语气前缀文案（不写回正式消息文本） */
  prefix: string;
  /** 仅用于本地缓存音频重播的语速微调 */
  playbackRate: number;
}

export const RETONE_TONES: Readonly<Record<RetoneTone, RetoneToneSpec>> = Object.freeze({
  soft: Object.freeze({
    tone: 'soft',
    label: '温柔',
    emotion: 'loving', // manifest emotionMap: loving -> blush
    clip: 'shy_react',
    fallbackClips: Object.freeze(['shy_react', 'listen_tilt']),
    motion: 'shy',
    prefix: '（小声）',
    playbackRate: 0.95,
  }),
  tsundere: Object.freeze({
    tone: 'tsundere',
    label: '傲娇',
    emotion: 'silly', // manifest emotionMap: silly -> annoyed
    clip: 'arms_crossed',
    fallbackClips: Object.freeze(['arms_crossed', 'angry_react']),
    motion: 'angry',
    prefix: '（哼）',
    playbackRate: 1.0,
  }),
  cheerful: Object.freeze({
    tone: 'cheerful',
    label: '开心',
    emotion: 'happy', // manifest emotionMap: happy -> happy
    clip: 'happy_react',
    fallbackClips: Object.freeze(['happy_react', 'wave_hello']),
    motion: 'cheer',
    prefix: '（轻快）',
    playbackRate: 1.05,
  }),
  cold: Object.freeze({
    tone: 'cold',
    label: '冷淡',
    emotion: 'cool', // manifest emotionMap: cool -> indifferent
    clip: 'turn_side',
    fallbackClips: Object.freeze(['turn_side', 'arms_crossed']),
    motion: 'shrug',
    prefix: '（淡淡地）',
    playbackRate: 0.92,
  }),
});

export const RETONE_TONE_ORDER: readonly RetoneTone[] = Object.freeze([
  'soft',
  'tsundere',
  'cheerful',
  'cold',
]);

export function isRetoneTone(value: unknown): value is RetoneTone {
  return typeof value === 'string' && Object.prototype.hasOwnProperty.call(RETONE_TONES, value);
}

/** 按固定 4 语气顺序循环切换；缺省或未知值从 soft（温柔）开始。 */
export function nextRetoneTone(current?: RetoneTone | string | null): RetoneTone {
  if (!isRetoneTone(current)) return RETONE_TONE_ORDER[0];
  const idx = RETONE_TONE_ORDER.indexOf(current);
  return RETONE_TONE_ORDER[(idx + 1) % RETONE_TONE_ORDER.length];
}

export interface RetoneInput {
  role?: string | null;
  text?: string | null;
  /** 该条消息上一次使用的语气；未传 targetTone 时自动切到下一个 */
  currentTone?: RetoneTone | null;
  /** 显式指定目标语气 */
  targetTone?: RetoneTone;
  /** 当前正在说话/播音：拒绝重播避免抢话 */
  speaking?: boolean;
  /** 当前正在录音/通话：拒绝重播避免冲突 */
  recording?: boolean;
  /** 本机播放器是否持有上一轮可重播的音频缓存 */
  hasAudioCache?: boolean;
  /** 当前是否静音 */
  muted?: boolean;
  /** 仅最新一条 assistant 回复可复用本机末轮音频缓存；历史气泡走纯视觉重演 */
  isLatestAssistant?: boolean;
}

export interface RetoneFailure {
  ok: false;
  reason: string;
  fallbackText: string;
}

export interface RetoneSuccess {
  ok: true;
  tone: RetoneTone;
  label: string;
  emotion: Emotion;
  clip: string;
  fallbackClips: readonly string[];
  motion: MotionAction;
  prefix: string;
  /** 原句保持不变，供调用方只读展示，禁止回写聊天记录 */
  originalText: string;
  /** 带语气前缀的临时展示文本（仅供瞬时演出/字幕预览，不污染正式历史） */
  spokenLabel: string;
  playbackRate: number;
  /** true 表示无可用本地音频或已静音，仅切换表情/动作并重现原句 */
  fallbackVisual: boolean;
}

export type RetonePlan = RetoneSuccess | RetoneFailure;

/**
 * 规划一次本地换语气重说：
 * - 非 assistant 或空文本或正在说话/录音时返回 ok:false，调用方回退原句并提示；
 * - 绝不修改输入文本，绝不要求重新请求模型或合成 TTS。
 */
export function planRetone(input: RetoneInput): RetonePlan {
  const rawText = typeof input.text === 'string' ? input.text : '';
  const trimmed = rawText.trim();

  if (input.role !== 'assistant') {
    return { ok: false, reason: '只能对她的回复换语气重说', fallbackText: trimmed };
  }
  if (!trimmed) {
    return { ok: false, reason: '这条回复没有可重说的文字', fallbackText: '' };
  }
  if (input.speaking) {
    return { ok: false, reason: '她正在说话，等说完再换语气吧', fallbackText: trimmed };
  }
  if (input.recording) {
    return { ok: false, reason: '正在聆听中，先停麦再重说吧', fallbackText: trimmed };
  }

  const tone = isRetoneTone(input.targetTone)
    ? input.targetTone
    : nextRetoneTone(input.currentTone);
  const spec = RETONE_TONES[tone];
  const canReplayAudio = Boolean(
    input.hasAudioCache && !input.muted && (input.isLatestAssistant ?? true),
  );

  return {
    ok: true,
    tone: spec.tone,
    label: spec.label,
    emotion: spec.emotion,
    clip: spec.clip,
    fallbackClips: spec.fallbackClips,
    motion: spec.motion,
    prefix: spec.prefix,
    originalText: trimmed,
    spokenLabel: `${spec.prefix}${trimmed}`,
    playbackRate: spec.playbackRate,
    fallbackVisual: !canReplayAudio,
  };
}
