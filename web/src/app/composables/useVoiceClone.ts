import { computed, ref } from 'vue';
import {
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

/**
 * 从 WAV 文件头读取时长（秒）：RIFF/WAVE，支持 fmt(16+字节 PCM/float) 与 data chunk，
 * 遇到未知 chunk 按 size 跳过。非法/截断的文件返回 0。
 */
export function wavDurationSeconds(bytes: Uint8Array | ArrayBuffer): number {
  const u8 = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  if (u8.length < 12) return 0;
  const tag = (offset: number): string =>
    String.fromCharCode(u8[offset], u8[offset + 1], u8[offset + 2], u8[offset + 3]);
  if (tag(0) !== 'RIFF' || tag(8) !== 'WAVE') return 0;
  const view = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
  let byteRate = 0;
  let dataSize = 0;
  let offset = 12;
  while (offset + 8 <= u8.length) {
    const id = tag(offset);
    const size = view.getUint32(offset + 4, true);
    const body = offset + 8;
    if (id === 'fmt ' && body + 16 <= u8.length) {
      byteRate = view.getUint32(body + 8, true);
    } else if (id === 'data') {
      // 流式/截断的 wav 可能把 data size 写成 0 或超出文件长度：用文件实际剩余长度兜底。
      dataSize = size === 0 || body + size > u8.length ? u8.length - body : size;
      break;
    }
    offset = body + size + (size % 2);
  }
  if (byteRate <= 0 || dataSize <= 0) return 0;
  return dataSize / byteRate;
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
    // data chunk 可能不在前 1MB（大文件）：确认是 RIFF/MP4 容器就整文件读一次（≤10MB）。
    if (wavDurationSeconds(head) > 0 || mp4DurationSeconds(head) > 0) return wavDurationSeconds(head) || mp4DurationSeconds(head);
    if (head.length >= 12) {
      const isWav = String.fromCharCode(head[0], head[1], head[2], head[3]) === 'RIFF' && String.fromCharCode(head[8], head[9], head[10], head[11]) === 'WAVE';
      const isMp4 = String.fromCharCode(head[4], head[5], head[6], head[7]) === 'ftyp';
      if (isWav || isMp4) {
        const full = await readBytes(file);
        const sec = wavDurationSeconds(full) || mp4DurationSeconds(full);
        if (sec > 0) return sec;
      }
    }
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
  const clone: VoiceCloneInfo = {
    voiceId,
    name: (job.name || prev?.name || draft.name || '我的音色').trim(),
    targetModel: QWEN_CLONE_TTS_MODEL,
    region: opts.region || prev?.region || cloneRegionOf(draft),
    // 保存前不知道 key 指纹（由 Go 侧保存时填写）；先把原音色记住以便「换回默认」。
    previousVoice: prev?.previousVoice || draft.ttsVoice || '',
    previousModel: prev?.previousModel || draft.ttsModel || '',
    previousTtsMode: prev?.previousTtsMode || draft.ttsMode || 'qwen_tts',
  };
  void opts.profileId;
  void opts.audioName;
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
  }

  /**
   * 启动克隆并轮询到 ready / failed。返回终态任务；失败时也会把 error/state 设好（不抛异常，
   * 调用方按 state 判断；参数校验错误通过抛 Error 表达）。
   */
  async function start(input: {
    profileId?: string;
    profile?: ProviderDraft;
    name: string;
    file: Blob & { name?: string; type?: string };
    /** 已知的参考音频时长（秒）；不传则 start 自己读（读不到按未知处理，不拦）。 */
    durationSeconds?: number;
  }): Promise<CloneJobLike | null> {
    const nameErr = validateCloneName(input.name);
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
    pollAbort?.abort();
    pollAbort = null;
    state.value = 'processing';
    error.value = '';
    applied.value = false;
    voiceId.value = '';
    progress.value = 5;
    name.value = input.name.trim();
    try {
      const dataUri = await api.toDataUri(input.file, input.file.type);
      const job = await api.start({
        profileId: input.profileId,
        profile: input.profile,
        name: input.name.trim(),
        audioBase64: dataUri,
        filename: cloneAudioFilename(input.file),
        mime: input.file.type || undefined,
        languageHints: ['zh'],
      });
      jobId.value = job.id;
      voiceId.value = job.voiceId || '';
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

  /** 删除克隆音色：调 DashScope delete_voice + 换回原音色（已保存方案）；草稿只恢复草稿字段。 */
  async function remove(target: { profileId?: string; jobId?: string; voiceId?: string }): Promise<VoiceCloneProfileResult | null> {
    error.value = '';
    try {
      let res: VoiceCloneProfileResult | null = null;
      if (target.profileId) {
        res = await api.del(target.jobId || jobId.value || target.profileId, {
          profileId: target.profileId,
          voiceId: target.voiceId || voiceId.value || undefined,
        });
      }
      reset();
      return res;
    } catch (e) {
      error.value = e instanceof Error ? e.message : '删除克隆音色失败';
      state.value = 'failed';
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
