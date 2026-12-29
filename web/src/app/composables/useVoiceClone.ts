import { computed, ref } from 'vue';
import {
  DEFAULT_BUILTIN_VOICE_CLONE_PRESET,
  QWEN_CLONE_TTS_MODEL,
  VOICE_CLONE_MAX_BYTES,
  cloneRegionOf,
  deleteVoiceClone,
  fileToAudioDataUri,
  forgetVoiceClone,
  isClonedQwenVoice,
  pollVoiceCloneJob,
  startVoiceClone,
  switchBackVoiceClone,
  type DeleteVoiceCloneTarget,
  type ProviderDraft,
  type ProviderProfileView,
  type VoiceCloneInfo,
  type VoiceCloneJob,
  type VoiceCloneProfileResult,
  type VoiceCloneRegion,
} from '@/app/platform/nsgoProviders';

/**
 * 千问「克隆我的音色」流程（BYOK / 本地直连）。
 *
 * 只负责调用 /api/system/voice-clone 系列接口与轮询状态；真正的写回由 Go 侧完成：
 * 克隆 ready 后，已保存的方案由服务端写入 ttsVoice=voice_id / ttsModel=qwen-audio-3.1-tts-plus /
 * ttsMode=qwen_tts（只落本机 ~/.amadeus/providers.json）；未保存的草稿由编辑器在「保存」时把
 * clone.voiceClone 一并提交（相互独立的 overlay，不碰 sessionVoice）。
 */

export type CloneUiState = 'idle' | 'processing' | 'ready' | 'failed';

export interface CloneJobLike {
  id: string;
  profileId: string;
  voiceId: string;
  status: string;
  applied?: boolean;
  error?: string;
  name?: string;
  /** 克隆源（draft = 未保存方案克隆，还没写进本机方案）。 */
  source?: 'draft' | 'profile' | string;
  /** 参考音频文件名（草稿删除时任务已过期，用它按音色前缀在千问账号里找回上游音色）。 */
  audioFilename?: string;
}

/** 克隆音色参考音频文件名（决定 data URI mime 的扩展名兜底）。 */
export function cloneAudioFilename(file: { name?: string; type?: string } | null | undefined): string {
  const name = (file?.name || '').trim();
  if (name) return name;
  const type = (file?.type || '').toLowerCase();
  if (type.includes('mpeg') || type.includes('mp3')) return 'clone.mp3';
  if (type.includes('mp4') || type.includes('m4a') || type.includes('aac')) return 'clone.m4a';
  return 'clone.wav';
}

/** 校验参考音频：非空且 ≤10MB。返回错误文案或空字符串。 */
export function validateCloneAudio(size: number): string {
  if (!size || size <= 0) return '请先选择或录制一段参考音频';
  if (size > VOICE_CLONE_MAX_BYTES) return '参考音频不能超过 10MB';
  return '';
}

/** 校验音色名称：必填。 */
export function validateCloneName(name: string): string {
  return name.trim() ? '' : '请给克隆音色起个名字';
}

/** 参考音频时长建议范围（秒），与页面文案「10–30 秒」一致。千问上游对过短音频直接 400（AudioShortError）。 */
export const CLONE_AUDIO_MIN_SECONDS = 10;
export const CLONE_AUDIO_MAX_SECONDS = 30;

/** 时长是否落在建议区间内（边界含）。未知时长（0 / NaN / 负数）不算。 */
export function isCloneDurationInRange(seconds: number): boolean {
  return Number.isFinite(seconds) && seconds >= CLONE_AUDIO_MIN_SECONDS && seconds <= CLONE_AUDIO_MAX_SECONDS;
}

/**
 * 参考音频时长提示：<10 秒返回「参考音频太短…」（阻止提交），>30 秒返回建议提示（不阻止），
 * 时长未知返回空字符串。不依赖 duration 的调用方传 0 即可。
 */
export function cloneDurationHint(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return '';
  if (seconds < CLONE_AUDIO_MIN_SECONDS) {
    return '参考音频太短：请用 10–30 秒清晰人声（过短会被千问拒绝，AudioShortError）';
  }
  if (seconds > CLONE_AUDIO_MAX_SECONDS) {
    return '参考音频超过 30 秒：千问只取前约 30 秒，建议裁到 10–30 秒';
  }
  return '';
}

interface WavDurationInfo {
  /** 时长（秒）；拿不到返回 0。 */
  seconds: number;
  /** data 头声明的数据大小（字节）；data 头没找到 / size 为 0 时为 0（此时 seconds 只是按字节估算）。 */
  dataSize: number;
  /** data 数据起始偏移（data chunk 头之后）；没找到 data 头为 0。 */
  dataOffset: number;
  /** 头部是否完整（fmt 找到了；data 头找到了且 data 的 size 完整落在 bytes 里）。 */
  complete: boolean;
  /** data 头没找到 / size 为 0 / data 超出 bytes（流式 wav，或文件/头部被截断）。 */
  truncated: boolean;
  /** 没拿到有效声明时，按实际剩余字节估的时长（秒）；否则为 0。 */
  fallbackSeconds: number;
}

/**
 * 解析 WAV 头（RIFF/WAVE）：fmt(16+字节 PCM/float) 的 byteRate + data chunk 的 size，
 * 遇到未知 chunk（LIST 等）按 size 跳过（奇数 size 补 1 字节对齐）。
 * - data 头声明了 size 且数据完整在 bytes 里 → complete（声明的 size 即准确时长）；
 * - data 头声明了 size 但 bytes 里只有部分数据（文件截断 / 只读了前 1MB 的文件头）→
 *   seconds/fallbackSeconds 按实际剩余字节的旧估算，dataSize 保留声明值（调用方整文件
 *   重读后会拿到 complete 的声明时长）；
 * - data 头缺失 / size 为 0（流式 wav）→ 按实际剩余字节估算。
 */
function parseWavDuration(bytes: Uint8Array | ArrayBuffer): WavDurationInfo {
  const none: WavDurationInfo = { seconds: 0, dataSize: 0, dataOffset: 0, complete: false, truncated: false, fallbackSeconds: 0 };
  const u8 = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  if (u8.length < 12) return none;
  const tag = (offset: number): string =>
    String.fromCharCode(u8[offset], u8[offset + 1], u8[offset + 2], u8[offset + 3]);
  if (tag(0) !== 'RIFF' || tag(8) !== 'WAVE') return none;
  const view = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
  let byteRate = 0;
  let dataOffset = 0;
  let dataSize = 0;
  let offset = 12;
  while (offset + 8 <= u8.length) {
    const id = tag(offset);
    const size = view.getUint32(offset + 4, true);
    const body = offset + 8;
    if (id === 'fmt ' && body + 16 <= u8.length) {
      byteRate = view.getUint32(body + 8, true);
    } else if (id === 'data') {
      dataOffset = body;
      dataSize = size;
      break;
    }
    // 下一个 chunk 从偶数字节开始（RIFF 规范：chunk 数据长度 + 补位 1 字节）。
    offset = body + size + (size % 2);
  }
  if (byteRate <= 0) return none;
  // 一直没找到 data 头（data 头在前 1MB 之后，或 chunk 列表坏了）：没有声明的长度，
  // 只能按「剩下的都是数据」估算（complete=false，调用方会整文件重读）。
  if (dataOffset === 0) {
    if (u8.length <= 12) return none;
    const fallback = (u8.length - 12) / byteRate;
    return { seconds: fallback, dataSize: 0, dataOffset: 0, complete: false, truncated: true, fallbackSeconds: fallback };
  }
  if (dataSize === 0) {
    // 流式 wav（data size 写成 0）：按实际剩余字节估算（调用方还会整文件重读 / 试 <audio>）。
    if (u8.length <= dataOffset) return none;
    const fallback = (u8.length - dataOffset) / byteRate;
    return { seconds: fallback, dataSize: 0, dataOffset, complete: false, truncated: true, fallbackSeconds: fallback };
  }
  // data 头声明了长度：以声明的 size 为准。
  if (u8.length >= dataOffset + dataSize) {
    // data 完整在 bytes 里：声明的 size = 准确时长。
    return { seconds: dataSize / byteRate, dataSize, dataOffset, complete: true, truncated: false, fallbackSeconds: 0 };
  }
  // data 头里的 size 超出 bytes（文件被截断，或 bytes 只是前 1MB 的文件头）：
  // 旧行为是按实际剩余字节估；同时把声明值挂在 dataSize 上（dataSize/byteRate 即完整时长），
  // readCloneAudioDuration 整文件重读拿到完整数据后就用它（34.56s 而不是 21.8s）。
  const fallback = u8.length > dataOffset ? (u8.length - dataOffset) / byteRate : 0;
  return { seconds: fallback, dataSize, dataOffset, complete: false, truncated: true, fallbackSeconds: fallback };
}

/**
 * 从 WAV 文件头读取时长（秒）：RIFF/WAVE，支持 fmt(16+字节 PCM/float) 与 data chunk，
 * 遇到未知 chunk 按 size 跳过。时长以 data 头声明的 size 为准；data size 为 0 / 没找到
 * data 头时按实际剩余字节估算。非法文件返回 0。
 */
export function wavDurationSeconds(bytes: Uint8Array | ArrayBuffer): number {
  return parseWavDuration(bytes).seconds;
}

/** 从 MP4/M4A 容器读详情：moov→mvhd（timescale / duration）。非 MP4 或截断返回 0。 */
export function mp4DurationSeconds(bytes: Uint8Array | ArrayBuffer): number {
  const u8 = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  if (u8.length < 16) return 0;
  const view = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
  const tag = (offset: number): string =>
    String.fromCharCode(u8[offset], u8[offset + 1], u8[offset + 2], u8[offset + 3]);
  if (tag(4) !== 'ftyp') return 0;
  const containers = new Set(['moov', 'trak', 'mdia', 'minf', 'stbl']);
  const walk = (start: number, end: number, depth: number): number => {
    if (depth > 6) return 0;
    let offset = start;
    while (offset + 8 <= end) {
      let size = view.getUint32(offset, false);
      let header = 8;
      if (size === 1) {
        if (offset + 16 > end) return 0;
        // 64-bit size: 高 32 位在前（>4GB 的 m4a 基本不会出现，但照规范读）。
        const hi = view.getUint32(offset + 8, false);
        const lo = view.getUint32(offset + 12, false);
        size = hi * 0x100000000 + lo;
        header = 16;
      } else if (size === 0) {
        size = end - offset;
      }
      if (size < header) return 0;
      const boxEnd = Math.min(offset + size, end);
      const id = tag(offset + 4);
      if (id === 'mvhd') {
        let body = offset + header;
        const version = u8[body];
        body += 4; // version + flags
        let timescale = 0;
        let duration = 0;
        if (version === 1) {
          if (body + 28 > boxEnd) return 0;
          timescale = view.getUint32(body + 16, false);
          duration = view.getUint32(body + 20, false) * 0x100000000 + view.getUint32(body + 24, false);
        } else {
          if (body + 12 > boxEnd) return 0;
          timescale = view.getUint32(body + 8, false);
          duration = view.getUint32(body + 12, false);
        }
        if (timescale <= 0 || duration <= 0) return 0;
        return duration / timescale;
      }
      if (containers.has(id)) {
        const nested = walk(offset + header, boxEnd, depth + 1);
        if (nested > 0) return nested;
      }
      offset = boxEnd;
    }
    return 0;
  };
  return walk(0, u8.length, 0);
}

/** 文件头只读前 1MB（够装下 fmt/data 头与 m4a 的 moov）。 */
const CLONE_HEAD_BYTES = 1024 * 1024;

/**
 * 读参考音频时长（秒）：先读文件头（WAV / MP4-M4A 容器解析，不需要 DOM/解码），
 * 拿不到再交给 <audio> 元数据（mp3/flac/ogg/webm 等）。读不到返回 0（调用方按未知处理）。
 */
export async function readCloneAudioDuration(
  file: Blob & { name?: string; type?: string },
  opts: {
    readBytes?: (blob: Blob, max?: number) => Promise<Uint8Array>;
    audioDuration?: (blob: Blob) => Promise<number>;
  } = {},
): Promise<number> {
  const readBytes = opts.readBytes ?? (async (b: Blob, max?: number) => {
    const part = max !== undefined ? b.slice(0, max) : b;
    return new Uint8Array(await part.arrayBuffer());
  });
  try {
    const head = await readBytes(file, CLONE_HEAD_BYTES);
    // WAV：以 data 头声明的 size 算完整时长，但要求 data 完整落在 bytes 里（complete）。
    // readBytes 默认只给前 1MB：34.56s 的 1.6MB wav 光看 head，声明的 size 超出 head
    // （按剩余字节只能估出 ~21.8s）。声明了大小却超出 head 的，就整文件读一次（≤10MB）
    // 拿完整数据按声明值算；整文件也还是截断的（真坏文件）才退回按剩余字节估。
    const wav = parseWavDuration(head);
    if (wav.complete) return wav.seconds;
    const mp4 = mp4DurationSeconds(head);
    if (mp4 > 0) return mp4;
    const isWavHead =
      head.length >= 12 &&
      String.fromCharCode(head[0], head[1], head[2], head[3]) === 'RIFF' &&
      String.fromCharCode(head[8], head[9], head[10], head[11]) === 'WAVE';
    const isMp4Head = head.length >= 12 && String.fromCharCode(head[4], head[5], head[6], head[7]) === 'ftyp';
    if (isWavHead || isMp4Head) {
      const full = await readBytes(file);
      const fullWav = parseWavDuration(full);
      const sec = (fullWav.complete ? fullWav.seconds : 0) || mp4DurationSeconds(full);
      if (sec > 0) return sec;
    }
    // 流式 / 截断的 wav（没有可信的声明）：沿用按实际剩余字节的估算。
    if (wav.fallbackSeconds > 0) return wav.fallbackSeconds;
  } catch {
    /* 读文件头失败：走 <audio> 兜底 */
  }
  const audioDuration = opts.audioDuration ?? audioElementDuration;
  try {
    const sec = await audioDuration(file);
    if (Number.isFinite(sec) && sec > 0) return sec;
  } catch {
    /* 元数据读不到：按未知处理 */
  }
  return 0;
}

/** 用 <audio> 元数据读时长（mp3/flac/ogg/webm 等），拿不到返回 0。超时/出错不会抛。 */
export function audioElementDuration(blob: Blob, timeoutMs = 4000): Promise<number> {
  return new Promise((resolve) => {
    if (typeof document === 'undefined' || typeof URL === 'undefined' || typeof URL.createObjectURL !== 'function') {
      resolve(0);
      return;
    }
    let url = '';
    let done = false;
    const audio = document.createElement('audio');
    const finish = (sec: number) => {
      if (done) return;
      done = true;
      window.clearTimeout(timer);
      audio.onloadedmetadata = null;
      audio.onerror = null;
      try {
        audio.removeAttribute('src');
        url && URL.revokeObjectURL(url);
      } catch {
        /* ignore */
      }
      resolve(Number.isFinite(sec) && sec > 0 ? sec : 0);
    };
    const timer = window.setTimeout(() => finish(0), timeoutMs);
    try {
      url = URL.createObjectURL(blob);
      audio.preload = 'metadata';
      audio.onloadedmetadata = () => finish(audio.duration);
      audio.onerror = () => finish(0);
      audio.src = url;
    } catch {
      finish(0);
    }
  });
}

/** 克隆后方案应采用的三元组（与服务端 ApplyVoiceClone 一致）。 */
export const CLONE_TTS_APPLY = {
  ttsMode: 'qwen_tts' as const,
  ttsModel: QWEN_CLONE_TTS_MODEL,
};

/** 克隆 ready 且服务端未写回（草稿未保存）时，把克隆音色叠进草稿。 */
export function applyCloneToDraft<T extends ProviderDraft>(
  draft: T,
  job: CloneJobLike,
  opts: { profileId?: string; audioName?: string; region?: VoiceCloneRegion } = {},
): T {
  const voiceId = (job.voiceId || '').trim();
  if (!voiceId) return draft;
  const prev = draft.voiceClone && draft.voiceClone.voiceId ? draft.voiceClone : null;
  // 同一个克隆（voiceId 相同）的 jobId/源/文件名沿用上次记住的：再次「使用克隆音色」时
  // 传进来的 job id 可能已是空的（clone.jobId 被 reset 过），不能把记住的值覆盖掉。
  const sameClone = prev?.voiceId === voiceId;
  const clone: VoiceCloneInfo = {
    voiceId,
    name: (job.name || prev?.name || draft.name || '我的音色').trim(),
    targetModel: QWEN_CLONE_TTS_MODEL,
    region: opts.region || prev?.region || cloneRegionOf(draft),
    // 保存前不知道 key 指纹（由 Go 侧保存时填写）；先把原音色记住以便「换回默认」。
    previousVoice: prev?.previousVoice || draft.ttsVoice || '',
    previousModel: prev?.previousModel || draft.ttsModel || '',
    previousTtsMode: prev?.previousTtsMode || draft.ttsMode || 'qwen_tts',
    // 记住这次克隆的任务 id：草稿还没写进 providers.json，删音色/找回上游音色都要靠它。
    jobId: job.id || (sameClone ? prev?.jobId : '') || '',
    source: opts.profileId ? 'profile' : sameClone && prev?.source ? prev.source : 'draft',
    audioFilename: opts.audioName || (sameClone ? prev?.audioFilename : '') || '',
  };
  return {
    ...draft,
    ttsMode: 'qwen_tts',
    ttsModel: QWEN_CLONE_TTS_MODEL,
    ttsVoice: voiceId,
    voiceClone: clone,
  };
}

/** 「换回默认音色」：恢复克隆前记住的原音色（只改 TTS 相关字段，不动 sessionVoice）。 */
export function switchBackInDraft<T extends ProviderDraft>(draft: T): T {
  const clone = draft.voiceClone;
  return {
    ...draft,
    ttsVoice: clone?.previousVoice || 'longanyang',
    ttsModel: clone?.previousModel || 'cosyvoice-v3-flash',
    ttsMode: (clone?.previousTtsMode as ProviderDraft['ttsMode']) || 'qwen_tts',
  };
}

/** 当前草稿的 ttsVoice 是不是克隆音色（或已记住的克隆音色）。 */
export function draftUsesClonedVoice(draft: ProviderDraft): boolean {
  const v = (draft.ttsVoice || '').trim();
  if (!v) return false;
  if (isClonedQwenVoice(v)) return true;
  return !!draft.voiceClone && draft.voiceClone.voiceId === v;
}

/**
 * 换 key 提示：ttsVoice 是克隆音色，且用户正在改当前（已保存）方案的 key / provider。
 * 克隆音色属于某个千问账号，换 key 或换 provider 后可能不可用。返回提示文案或空字符串。
 */
export function cloneKeyChangeWarning(args: {
  ttsVoice?: string;
  voiceClone?: VoiceCloneInfo | null;
  /** 正在编辑一个已保存（已有 key）的方案。 */
  editingSavedProfile: boolean;
  /** 是否切换了协议（provider kind）或换了 key（输入了新 key）。 */
  keyOrProviderChanged: boolean;
  /** 服务端已标记 key 不一致。 */
  serverMismatch?: boolean;
}): string {
  const voice = (args.ttsVoice || '').trim();
  const cloned = isClonedQwenVoice(voice) || (!!args.voiceClone && args.voiceClone.voiceId === voice && !!voice);
  if (!cloned) return '';
  if (args.serverMismatch) return '该音色为克隆音色，当前 API Key 与克隆时不同，可能不可用';
  if (args.editingSavedProfile && args.keyOrProviderChanged) {
    return '该音色为克隆音色，换 key 后可能不可用';
  }
  return '';
}

/** 克隆音色的显示名：我的克隆音色：<name>。 */
export function cloneDisplayName(voiceClone: VoiceCloneInfo | null | undefined): string {
  const name = (voiceClone?.name || '').trim() || '我的音色';
  return `我的克隆音色：${name}`;
}

/** 已保存方案的克隆音色状态（页面收起后从 profile 视角看）。 */
export function profileCloneState(profile: Pick<ProviderProfileView, 'ttsVoice' | 'voiceClone' | 'voiceCloneKeyMismatch'> | null | undefined): {
  state: CloneUiState;
  name: string;
  voiceId: string;
  inUse: boolean;
} {
  const clone = profile?.voiceClone;
  const voiceId = (clone?.voiceId || '').trim();
  const voice = (profile?.ttsVoice || '').trim();
  const inUse = !!voiceId && voice === voiceId;
  if (!voiceId) return { state: 'idle', name: '', voiceId: '', inUse: false };
  return {
    state: inUse ? 'ready' : 'idle',
    name: clone?.name || '我的音色',
    voiceId,
    inUse,
  };
}

export interface VoiceCloneDeps {
  start?: typeof startVoiceClone;
  poll?: typeof pollVoiceCloneJob;
  del?: typeof deleteVoiceClone;
  switchBack?: typeof switchBackVoiceClone;
  forget?: typeof forgetVoiceClone;
  toDataUri?: typeof fileToAudioDataUri;
  /** 读参考音频时长（秒）；测试注入。默认 wav/mp4 读文件头 + <audio> 元数据。 */
  audioDuration?: typeof readCloneAudioDuration;
}

export function useVoiceClone(deps: VoiceCloneDeps = {}) {
  const api = {
    start: deps.start ?? startVoiceClone,
    poll: deps.poll ?? pollVoiceCloneJob,
    del: deps.del ?? deleteVoiceClone,
    switchBack: deps.switchBack ?? switchBackVoiceClone,
    forget: deps.forget ?? forgetVoiceClone,
    toDataUri: deps.toDataUri ?? fileToAudioDataUri,
    audioDuration: deps.audioDuration ?? readCloneAudioDuration,
  };

  const state = ref<CloneUiState>('idle');
  const jobId = ref('');
  const voiceId = ref('');
  const name = ref('');
  const error = ref('');
  const applied = ref(false);
  const progress = ref(0); // 0..100 轮询进度（仅展示）
  /** 最近一次 remove 是否因克隆任务已过期（HTTP 404）失败。 */
  const jobGone = ref(false);
  let pollAbort: AbortController | null = null;

  const busy = computed(() => state.value === 'processing');
  const ready = computed(() => state.value === 'ready');

  function reset() {
    pollAbort?.abort();
    pollAbort = null;
    state.value = 'idle';
    jobId.value = '';
    voiceId.value = '';
    name.value = '';
    error.value = '';
    applied.value = false;
    progress.value = 0;
    jobGone.value = false;
  }

  /**
   * 启动克隆并轮询到 ready / failed。返回终态任务；失败时也会把 error/state 设好（不抛异常，
   * 调用方按 state 判断；参数校验错误通过抛 Error 表达）。
   *
   * 支持两种参考音频来源：
   * - `builtinPreset`：使用客户端内置参考音频（如 'amadeus-kurisu'），音频与默认语言提示由 Go 侧提供；
   * - `file`：用户选择的本地文件或录音（校验非空、≤10MB、时长 ≥10 秒后转 data URI 提交）。
   */
  async function start(input: {
    profileId?: string;
    profile?: ProviderDraft;
    name?: string;
    /** 内置参考音频预设 ID（如 'amadeus-kurisu'）；设置后无需传 file。 */
    builtinPreset?: string;
    file?: Blob & { name?: string; type?: string };
    /** 可选语言提示；内置预设留空由 Go 侧按预设语言填充，自定义音频默认 ['zh']。 */
    languageHints?: string[];
    /** 已知的参考音频时长（秒）；不传则 start 自己读（读不到按未知处理，不拦）。 */
    durationSeconds?: number;
    /** 克隆源（draft | profile）；不传时按是否带 profileId 推断。 */
    source?: 'draft' | 'profile';
  }): Promise<CloneJobLike | null> {
    const presetId = (input.builtinPreset || '').trim();
    const trimmedName = (input.name || '').trim();
    if (!presetId) {
      const nameErr = validateCloneName(trimmedName);
      if (nameErr) throw new Error(nameErr);
      const sizeErr = validateCloneAudio(input.file?.size ?? 0);
      if (sizeErr) throw new Error(sizeErr);
      // 过短的参考音频千问会直接 400（Audio.AudioShortError）：已知时长 <10 秒时本地先拦下。
      let seconds = input.durationSeconds ?? 0;
      if (!(seconds > 0) && input.file) {
        try {
          seconds = await api.audioDuration(input.file);
        } catch {
          seconds = 0;
        }
      }
      if (seconds > 0 && seconds < CLONE_AUDIO_MIN_SECONDS) {
        throw new Error(cloneDurationHint(seconds) || '参考音频太短：请用 10–30 秒清晰人声');
      }
    }
    pollAbort?.abort();
    pollAbort = null;
    state.value = 'processing';
    error.value = '';
    applied.value = false;
    voiceId.value = '';
    progress.value = 5;
    name.value = trimmedName || (presetId ? DEFAULT_BUILTIN_VOICE_CLONE_PRESET.name : '');
    try {
      const source = input.source || (input.profileId ? 'profile' : 'draft');
      const job = presetId
        ? await api.start({
            profileId: input.profileId,
            profile: input.profile,
            name: trimmedName || undefined,
            builtinPreset: presetId,
            languageHints: input.languageHints,
            source,
          })
        : await api.start({
            profileId: input.profileId,
            profile: input.profile,
            name: trimmedName,
            audioBase64: await api.toDataUri(input.file!, input.file!.type),
            filename: cloneAudioFilename(input.file),
            mime: input.file!.type || undefined,
            languageHints: input.languageHints ?? ['zh'],
            source,
          });
      jobId.value = job.id;
      voiceId.value = job.voiceId || '';
      if (job.name) name.value = job.name;
      applied.value = !!job.applied;
      if (job.status === 'failed') {
        state.value = 'failed';
        error.value = job.error || '克隆音色失败';
        return job;
      }
      if (job.status === 'ready') {
        state.value = 'ready';
        progress.value = 100;
        return job;
      }
      progress.value = 30;
      const controller = new AbortController();
      pollAbort = controller;
      const final = await api.poll(job.id, { signal: controller.signal });
      if (pollAbort === controller) pollAbort = null;
      voiceId.value = final.voiceId || voiceId.value;
      applied.value = !!final.applied;
      if (final.status === 'ready') {
        state.value = 'ready';
        progress.value = 100;
      } else {
        state.value = 'failed';
        error.value = final.error || '克隆音色失败';
      }
      return final;
    } catch (e) {
      if (pollAbort) pollAbort = null;
      state.value = 'failed';
      error.value = e instanceof Error ? e.message : '克隆音色失败';
      return null;
    }
  }

  /** 取消正在进行的轮询（把界面恢复到 idle；服务端任务可能仍在跑）。 */
  function cancel() {
    pollAbort?.abort();
    pollAbort = null;
    if (state.value === 'processing') {
      state.value = 'idle';
      error.value = '';
    }
  }

  /**
   * 删除克隆音色：POST /api/system/voice-clone/{id}/delete → 服务端调 DashScope delete_voice
   * 并换回原音色。已保存方案带 profileId；草稿（未保存方案）不带 profileId（可带界面里的
   * key/region/filename 兜底），服务端按草稿任务里记住的 key 删上游音色。只有拿不到
   * 任何 jobId / voiceId 时才不调接口（返回 null 且 error 为空，调用方仅本地换回）。
   */
  async function remove(target: DeleteVoiceCloneTarget & { jobId?: string }): Promise<VoiceCloneProfileResult | null> {
    error.value = '';
    jobGone.value = false;
    const jobKey = target.jobId || jobId.value || '';
    const id = jobKey || target.profileId || target.voiceId || '';
    if (!id) return null;
    try {
      const payload: DeleteVoiceCloneTarget = {
        voiceId: target.voiceId || voiceId.value || undefined,
        apiKey: target.apiKey || undefined,
        ttsApiKey: target.ttsApiKey || undefined,
        region: target.region || undefined,
        filename: target.filename || undefined,
      };
      if (target.profileId) payload.profileId = target.profileId;
      const res = await api.del(id, payload);
      reset();
      return res;
    } catch (e) {
      error.value = e instanceof Error ? e.message : '删除克隆音色失败';
      state.value = 'failed';
      // 原任务可能已过期（被服务端清理）：清掉过期的 jobId/voiceId，界面改记住 voiceClone
      // 里的克隆音色（jobGone=true），下次删除直接用记住的 voiceId。
      const err = e as { status?: number; code?: number };
      jobGone.value = err?.status === 404 || err?.code === 404;
      if (jobGone.value) {
        jobId.value = '';
        voiceId.value = '';
      }
      return null;
    }
  }

  /** 「换回默认音色」：已保存方案走 switch-back；草稿直接在编辑器里改字段。 */
  async function switchBack(profileId?: string): Promise<VoiceCloneProfileResult | null> {
    error.value = '';
    if (!profileId) return null;
    try {
      return await api.switchBack(profileId);
    } catch (e) {
      error.value = e instanceof Error ? e.message : '换回默认音色失败';
      return null;
    }
  }

  /** 仅忘记记住的克隆音色（不调千问删除）。 */
  async function forget(profileId: string): Promise<VoiceCloneProfileResult | null> {
    error.value = '';
    try {
      return await api.forget(profileId);
    } catch (e) {
      error.value = e instanceof Error ? e.message : '清除克隆音色记录失败';
      return null;
    }
  }

  return {
    state,
    busy,
    ready,
    jobId,
    voiceId,
    name,
    error,
    applied,
    progress,
    jobGone,
    start,
    cancel,
    remove,
    switchBack,
    forget,
    reset,
  };
}

export type VoiceCloneController = ReturnType<typeof useVoiceClone>;
export type { VoiceCloneJob };
