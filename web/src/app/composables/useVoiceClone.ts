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
}

export function useVoiceClone(deps: VoiceCloneDeps = {}) {
  const api = {
    start: deps.start ?? startVoiceClone,
    poll: deps.poll ?? pollVoiceCloneJob,
    del: deps.del ?? deleteVoiceClone,
    switchBack: deps.switchBack ?? switchBackVoiceClone,
    forget: deps.forget ?? forgetVoiceClone,
    toDataUri: deps.toDataUri ?? fileToAudioDataUri,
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
  }): Promise<CloneJobLike | null> {
    const nameErr = validateCloneName(input.name);
    if (nameErr) throw new Error(nameErr);
    const sizeErr = validateCloneAudio(input.file?.size ?? 0);
    if (sizeErr) throw new Error(sizeErr);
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
