<script setup lang="ts">
import {
  Check,
  ChevronDown,
  ChevronUp,
  Cloud,
  Copy,
  Cpu,
  ExternalLink,
  KeyRound,
  Mic,
  MicOff,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Server,
  Sparkles,
  Square,
  Trash2,
  Volume2,
  VolumeX,
  Wifi,
  X,
} from 'lucide-vue-next';
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import {
  AmBadge,
  AmButton,
  AmCard,
  AmDialog,
  AmInput,
  AmNavDrawer,
  AmPageHeader,
  AmSectionTitle,
  AmSkeleton,
  AmStatusBar,
} from '@/app/components/am';
import { MicrophoneSession } from '@/app/platform/microphone';
import { toast } from '@/app/platform/feedback';
import { nsgoCall } from '@/app/platform/nsgo';
import { getPlatformCapabilities } from '@/app/platform/platformCapabilities';
import { isPickerUnavailableError, pickNsgoFile, useNsgoFilePicker } from '@/app/platform/filePicker';
import {
  BUILTIN_AMADEUS_KURISU_PRESET_ID,
  DEFAULT_BUILTIN_VOICE_CLONE_PRESET,
  QWEN_CLONE_TTS_MODEL,
  activateProvider,
  cloneRegionOf,
  deleteProvider,
  isClonedQwenVoice,
  listProviders,
  listVoiceClonePresets,
  providerKindLabel,
  reconcileAuthForBackendSwitch,
  saveProvider,
  testProvider,
  ttsModeLabel,
  type BuiltinVoiceClonePreset,
  type ProviderDraft,
  type ProviderKind,
  type ProviderPreset,
  type ProviderProfileView,
  type ProviderTestResult,
  type TTSMode,
  type VoiceCloneRegion,
} from '@/app/platform/nsgoProviders';
import {
  CLONE_AUDIO_MIN_SECONDS,
  applyCloneToDraft,
  cloneDisplayName,
  cloneDurationHint,
  cloneKeyChangeWarning,
  profileCloneState,
  readCloneAudioDuration,
  switchBackInDraft,
  useVoiceClone,
  validateCloneAudio,
  validateCloneName,
} from '@/app/composables/useVoiceClone';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmChatStore } from '@/app/stores/chat';
import { useAmDeviceStore } from '@/app/stores/device';

const router = useRouter();
const auth = useAmAuthStore();
const chat = useAmChatStore();
const device = useAmDeviceStore();

const supported = getPlatformCapabilities().localProviders;
const loading = ref(false);
const activeId = ref('');
const activeMode = ref('');
const profiles = ref<ProviderProfileView[]>([]);
const presets = ref<ProviderPreset[]>([]);
const activatingId = ref('');

// Editor state
const QWEN_DEFAULTS = {
  name: '千问（Qwen）',
  description: '填入通义千问 API Key 即可使用实时语音 + CosyVoice 语音合成，其余参数已按默认填好',
  endpointURL: 'wss://maas.qianwenaiapi.com/api-ws/v1/realtime',
  model: 'qwen3.8-omni-flash-realtime',
  dialect: 'qwen',
  ttsMode: 'qwen_tts' as TTSMode,
  ttsEndpointURL: 'wss://cn-beijing.maas.qianwenaiapi.com/api-ws/v1/inference',
  ttsModel: 'cosyvoice-v3-flash',
  ttsVoice: 'longanyang',
};

const editing = ref(false);
const editingExisting = ref(false);
const showAdvanced = ref(false);
const showOtherProtocols = ref(false);
const showKeyGuide = ref(true);
const saving = ref(false);
const testing = ref(false);
const testResult = ref<ProviderTestResult | null>(null);
/** 被测试结果对应的草稿指纹：输入任意相关字段后旧结果立刻作废（P2 旧 banner 不清）。 */
const testedDraftSig = ref('');
/**
 * 「测试当前连接」的结果标记（DEF-07）：runActiveTest 测的是已保存的当前档案，
 * 不是草稿，所以 testedDraftSig 保持空串、由 activeTestedAt 单独标记这次结果有效，
 * 直到用户再次测试、保存、切档案或关闭横幅。
 */
const activeTestedAt = ref(0);
function draftSigOf(d: ProviderDraft): string {
  return JSON.stringify([
    d.kind,
    d.endpointURL || '',
    d.model || '',
    d.apiKey || '',
    d.ttsMode || '',
    d.ttsEndpointURL || '',
    d.sessionVoice || '',
  ]);
}
const currentTestFresh = computed(
  () =>
    testResult.value !== null &&
    (activeTestedAt.value > 0 || testedDraftSig.value === draftSigOf(draft.value)),
);
/** 最近一次“针对当前草稿 / 当前连接”的测试：只有它才算数（旧结果不挡保存，但也不显示）。 */
const freshTestResult = computed<ProviderTestResult | null>(() =>
  currentTestFresh.value ? testResult.value : null,
);
/** 清掉测试结果与两种有效标记（换档案/保存/关闭横幅时调用）。 */
function clearTestResult() {
  testResult.value = null;
  testedDraftSig.value = '';
  activeTestedAt.value = 0;
}
const fetchedModels = ref<string[]>([]);
const showApiKey = ref(false);
const showTtsApiKey = ref(false);
const extraHeadersText = ref('');

const draft = ref<ProviderDraft>({
  name: QWEN_DEFAULTS.name,
  kind: 'realtime_qwen',
  endpointURL: QWEN_DEFAULTS.endpointURL,
  model: QWEN_DEFAULTS.model,
  dialect: QWEN_DEFAULTS.dialect,
  ttsMode: QWEN_DEFAULTS.ttsMode,
  ttsEndpointURL: QWEN_DEFAULTS.ttsEndpointURL,
  ttsModel: QWEN_DEFAULTS.ttsModel,
  ttsVoice: QWEN_DEFAULTS.ttsVoice,
});

const editingMaskHint = ref('');
const editingTtsMaskHint = ref('');
const pendingDelete = ref<ProviderProfileView | null>(null);
const deleting = ref(false);

// ---- 千问「克隆我的音色」（BYOK：用当前方案的千问 key 调 DashScope voice-enrollment） ----
const clone = useVoiceClone();
const builtinClonePresets = ref<BuiltinVoiceClonePreset[]>([DEFAULT_BUILTIN_VOICE_CLONE_PRESET]);
const kurisuPreset = computed<BuiltinVoiceClonePreset>(
  () =>
    builtinClonePresets.value.find((p) => p.id === BUILTIN_AMADEUS_KURISU_PRESET_ID) ??
    builtinClonePresets.value[0] ??
    DEFAULT_BUILTIN_VOICE_CLONE_PRESET,
);
const previewingPresetId = ref('');
let previewAudio: HTMLAudioElement | null = null;
const cloneName = ref('');
const cloneFile = ref<File | null>(null);
/** 参考音频时长（秒）；0 = 还没读到（<audio> 元数据失败时按未知处理，不拦）。 */
const cloneDuration = ref(0);
/** 每选一次文件 +1，晚到的时长结果不覆盖后选的文件。 */
let cloneFileSeq = 0;
const cloneRegion = ref<VoiceCloneRegion>('beijing');
const cloneInput = ref<HTMLInputElement | null>(null);
const cloneRecording = ref(false);
let cloneRecorder: MediaRecorder | null = null;
let cloneMic: MicrophoneSession | null = null;
const cloneStep = ref('');

/** 打开编辑器时的「原始快照」：用来判断是否换了 key / 协议，以及是否已保存。 */
const editBaseline = ref<{ id: string; kind: ProviderKind; keyHash: string; hasSavedKey: boolean }>({
  id: '',
  kind: 'realtime_qwen',
  keyHash: '',
  hasSavedKey: false,
});

/** 非加密的轻量指纹，仅用于「是否改过 key」的本地比较（服务端用 sha256）。 */
function draftKeyHash(kind: ProviderKind, key: string): string {
  const k = (key || '').trim();
  if (!k) return '';
  let h = 2166136261;
  const src = `${kind}:${k}`;
  for (let i = 0; i < src.length; i++) {
    h ^= src.charCodeAt(i);
    h = Math.imul(h, 16777619) >>> 0;
  }
  return h.toString(16);
}

/** 当前编辑的草稿对应的已保存方案（新建时为 null）。 */
const savedProfileForDraft = computed<ProviderProfileView | null>(() => {
  const id = draft.value.id;
  if (!id) return null;
  return profiles.value.find((p) => p.id === id) ?? null;
});

/** ttsVoice 是克隆音色且（已保存方案）换了 key / 协议时的提示；服务端标记 key 不一致也会提示。 */
const cloneKeyWarning = computed(() => {
  const enteredKey = (draft.value.ttsApiKey || draft.value.apiKey || '').trim();
  return cloneKeyChangeWarning({
    ttsVoice: draft.value.ttsVoice,
    voiceClone: draft.value.voiceClone ?? null,
    editingSavedProfile: editBaseline.value.hasSavedKey,
    keyOrProviderChanged:
      !!enteredKey && draftKeyHash(draft.value.kind, enteredKey) !== editBaseline.value.keyHash,
    serverMismatch: savedProfileForDraft.value?.voiceCloneKeyMismatch === true,
  });
});

/** 草稿里记住的克隆音色（已克隆未保存，或已切回默认但保留的克隆音色）。 */
const draftCloneVoice = computed(() => draft.value.voiceClone ?? null);

/** 草稿当前是否在用克隆音色（ttsVoice 指向克隆音色）。 */
const draftCloneInUse = computed(
  () =>
    !!draft.value.ttsVoice &&
    (isClonedQwenVoice(draft.value.ttsVoice) || draft.value.voiceClone?.voiceId === draft.value.ttsVoice),
);

/** 参考音频时长提示：太短（<10 秒）会阻止提交，太长只是建议（千问只取前约 30 秒）。 */
const cloneDurationWarning = computed(() => cloneDurationHint(cloneDuration.value));
const cloneTooShort = computed(() => cloneDuration.value > 0 && cloneDuration.value < CLONE_AUDIO_MIN_SECONDS);
const cloneDurationLabel = computed(() =>
  cloneDuration.value > 0 ? `约 ${cloneDuration.value.toFixed(cloneDuration.value >= 10 ? 0 : 1)} 秒` : '',
);

const cloneStatusLabel = computed(() => {
  if (clone.state.value === 'processing') return '正在克隆音色…（审核/部署中，通常 1–3 分钟）';
  if (clone.state.value === 'ready') {
    return cloneDisplayName({ voiceId: clone.voiceId.value, name: clone.name.value || cloneName.value });
  }
  if (clone.state.value === 'failed') return '克隆失败';
  return '';
});

/** 把克隆音色（voice_id / 模型 / TTS 模式）写进草稿；绝不碰 sessionVoice。 */
function syncDraftWithClone(job: { id: string; profileId: string; voiceId: string; name?: string; status?: string }) {
  const region = cloneRegionOf({ voiceCloneRegion: cloneRegion.value });
  // profileId 非空 = 已保存方案克隆（写回 providers.json）；空 = 草稿克隆（记住 jobId/source/audioFilename，
  // 删除时要靠它找上游音色）。
  draft.value = applyCloneToDraft(
    draft.value,
    { ...job, status: job.status || 'ready', name: job.name || cloneName.value },
    { region, profileId: job.profileId || undefined, audioName: cloneFile.value?.name || undefined },
  );
}

function syncDraftFromSavedProfile(saved: ProviderProfileView) {
  if (saved.ttsVoice) draft.value.ttsVoice = saved.ttsVoice;
  if (saved.ttsModel) draft.value.ttsModel = saved.ttsModel;
  if (saved.ttsMode) draft.value.ttsMode = saved.ttsMode;
  draft.value.voiceClone = saved.voiceClone ?? null;
  draft.value.voiceCloneRegion = saved.voiceCloneRegion;
}

/** 已保存方案在克隆/切换/删除后刷新列表，并回填草稿里对应的 TTS 字段。 */
async function refreshProfilesQuietly() {
  try {
    const data = await listProviders();
    activeId.value = data.activeId;
    activeMode.value = data.activeMode;
    profiles.value = data.profiles;
    presets.value = data.presets;
    if (editing.value) {
      const saved = profiles.value.find((p) => p.id === draft.value.id);
      if (saved) syncDraftFromSavedProfile(saved);
    }
  } catch {
    /* 列表刷新失败不打断克隆流程 */
  }
}

function pickCloneAudioViaInput() {
  cloneInput.value?.click();
}

async function pickCloneAudio() {
  if (clone.state.value === 'processing') return;
  if (useNsgoFilePicker()) {
    try {
      const file = await pickNsgoFile({ types: ['audio/*'], title: '选择参考音频（10–30 秒清晰人声）' });
      if (file) setCloneFile(file);
      return;
    } catch (e) {
      if (!isPickerUnavailableError(e)) {
        toast(e instanceof Error ? e.message : '选择音频失败', 'error');
        return;
      }
      // 系统选择器不可用：降级到页面内的 <input type=file>
    }
  }
  pickCloneAudioViaInput();
}

function setCloneFile(file: File | null) {
  if (!file) return;
  const err = validateCloneAudio(file.size);
  if (err) {
    toast(err, 'error');
    return;
  }
  cloneFile.value = file;
  cloneDuration.value = 0;
  const seq = ++cloneFileSeq;
  if (!cloneName.value.trim()) {
    cloneName.value = (file.name || '').replace(/\.[^.]+$/u, '').slice(0, 20);
  }
  // 时长异步读取（WAV/MP4 读文件头，其余靠 <audio> 元数据）；读到太短的立即提示。
  void readCloneAudioDuration(file).then((sec) => {
    if (seq !== cloneFileSeq) return;
    cloneDuration.value = sec;
    const hint = cloneDurationHint(sec);
    if (hint && sec < CLONE_AUDIO_MIN_SECONDS) toast(hint, 'error');
  });
}

function onCloneFileChange(e: Event) {
  const input = e.target as HTMLInputElement;
  const file = input.files?.[0] ?? null;
  input.value = '';
  setCloneFile(file);
}

function cancelCloneRecord() {
  const mic = cloneMic;
  cloneMic = null;
  void mic?.close();
}

function onCloneVisibilityChange() {
  if (document.visibilityState === 'hidden') cancelCloneRecord();
}

async function toggleCloneRecord() {
  if (cloneMic) {
    const mic = cloneMic;
    try {
      if (cloneRecorder) cloneRecorder.stop();
      else cancelCloneRecord();
    } catch {
      cancelCloneRecord();
      toast('录音已中断，请重试', 'error');
    }
    await mic.close();
    return;
  }
  if (typeof MediaRecorder === 'undefined') {
    toast('当前环境不支持录音，请选择音频文件', 'error');
    return;
  }
  const mic = new MicrophoneSession(() => {
    if (cloneRecorder?.state === 'recording') {
      try { cloneRecorder.stop(); } catch { /* tracks already stopped */ }
    }
    cloneRecording.value = false;
    cloneRecorder = null;
    cloneStep.value = '';
  });
  cloneMic = mic;
  try {
    await mic.start(async () => {
      const stream = await mic.openStream();
      mic.check();
      const rec = new MediaRecorder(stream);
      const chunks: Blob[] = [];
      cloneRecorder = rec;
      rec.ondataavailable = (ev) => {
        if (ev.data?.size) chunks.push(ev.data);
      };
      rec.onerror = () => {
        if (cloneMic === mic) cancelCloneRecord();
      };
      rec.onstop = () => {
        if (cloneMic !== mic) return;
        cancelCloneRecord();
        const blob = new Blob(chunks, { type: rec.mimeType || 'audio/webm' });
        const ext = (rec.mimeType || '').includes('mp4') ? 'm4a' : 'webm';
        setCloneFile(new File([blob], `我的录音.${ext}`, { type: blob.type }));
      };
      rec.start();
      cloneRecording.value = true;
      cloneStep.value = '录音中…再点一次结束';
    });
  } catch (e) {
    if (cloneMic !== mic) return;
    cancelCloneRecord();
    toast(e instanceof Error ? `无法录音：${e.message}` : '无法录音，请选择音频文件', 'error');
  }
}

function stopPresetPreview() {
  if (previewAudio) {
    try {
      previewAudio.onended = null;
      previewAudio.onerror = null;
      previewAudio.pause();
      previewAudio.currentTime = 0;
      previewAudio.removeAttribute('src');
    } catch {
      /* ignore */
    }
    previewAudio = null;
  }
  previewingPresetId.value = '';
}

function togglePresetPreview(preset: BuiltinVoiceClonePreset) {
  if (previewingPresetId.value === preset.id) {
    stopPresetPreview();
    return;
  }
  stopPresetPreview();
  if (typeof Audio === 'undefined') {
    toast('当前环境不支持试听音频', 'error');
    return;
  }
  try {
    const audio = new Audio(preset.audioUrl);
    previewAudio = audio;
    previewingPresetId.value = preset.id;
    audio.onended = () => {
      if (previewAudio === audio) stopPresetPreview();
    };
    audio.onerror = () => {
      if (previewAudio === audio) stopPresetPreview();
      toast('试听内置音频失败', 'error');
    };
    void Promise.resolve(audio.play()).catch((e) => {
      if (previewAudio === audio) stopPresetPreview();
      toast(e instanceof Error ? `无法试听：${e.message}` : '试听内置音频失败', 'error');
    });
  } catch (e) {
    stopPresetPreview();
    toast(e instanceof Error ? `无法试听：${e.message}` : '试听内置音频失败', 'error');
  }
}

function buildClonePayloadProfile(): ProviderDraft {
  return {
    kind: draft.value.kind,
    name: draft.value.name,
    endpointURL: draft.value.endpointURL,
    model: draft.value.model,
    dialect: draft.value.dialect,
    apiKey: draft.value.apiKey || undefined,
    ttsApiKey: draft.value.ttsApiKey || undefined,
    ttsMode: draft.value.ttsMode,
    ttsEndpointURL: draft.value.ttsEndpointURL,
    ttsModel: draft.value.ttsModel,
    ttsVoice: draft.value.ttsVoice,
    voiceCloneRegion: cloneRegion.value,
    languageHints: draft.value.languageHints,
  };
}

/** 一键用客户端内置的 Amadeus 牧濑红莉栖参考音频克隆音色（使用当前方案的千问 API Key）。 */
async function runBuiltinClone(preset: BuiltinVoiceClonePreset = kurisuPreset.value) {
  if (clone.state.value === 'processing') return;
  stopPresetPreview();
  const existingId = draft.value.id || '';
  const existingSaved = !!existingId && profiles.value.some((p) => p.id === existingId);
  const hasTypedKey = !!(draft.value.apiKey?.trim() || draft.value.ttsApiKey?.trim());
  if (!existingSaved && !hasTypedKey) {
    toast(
      isQwenDraft.value
        ? '请先填写千问 API Key，再克隆红莉栖音色'
        : '请先在上方「独立 TTS API Key」填写千问 API Key，再克隆红莉栖音色',
      'error',
      4500,
    );
    return;
  }
  const saved = existingSaved && !hasTypedKey;
  const payloadProfile = buildClonePayloadProfile();
  cloneStep.value = '';
  const job = await clone.start({
    profileId: saved ? existingId : undefined,
    profile: saved ? undefined : payloadProfile,
    builtinPreset: preset.id,
    name: preset.name,
    source: saved ? 'profile' : 'draft',
  });
  if (!job || clone.state.value !== 'ready') {
    if (clone.error.value) toast(clone.error.value, 'error', 5000);
    return;
  }
  const resolvedName = job.name || preset.name;
  syncDraftWithClone({ ...job, name: resolvedName });
  if (preset.filename && draft.value.voiceClone && !draft.value.voiceClone.audioFilename) {
    draft.value.voiceClone.audioFilename = preset.filename;
  }
  toast(`克隆成功：${cloneDisplayName({ voiceId: job.voiceId, name: resolvedName })}`, 'success');
  if (saved) await refreshProfilesQuietly();
  else cloneStep.value = '克隆成功：点「保存」后该音色才会写入本机方案';
}

/** 开始克隆 → 轮询 → ready 自动把 ttsVoice 设为 voice_id（ttsModel=qwen-audio-3.1-tts-plus，ttsMode=qwen_tts）。 */
async function runClone() {
  if (clone.state.value === 'processing') return;
  const nameErr = validateCloneName(cloneName.value);
  if (nameErr) {
    toast(nameErr, 'error');
    return;
  }
  if (!cloneFile.value) {
    toast('请先选择或录制一段参考音频', 'error');
    return;
  }
  // 已知时长太短：千问会直接 400（Audio.AudioShortError），本地先拦下，不浪费一次上传。
  if (cloneTooShort.value) {
    toast(cloneDurationWarning.value || `参考音频太短：请用 ${CLONE_AUDIO_MIN_SECONDS}–30 秒清晰人声`, 'error', 5000);
    return;
  }
  const existingId = draft.value.id || '';
  const existingSaved = !!existingId && profiles.value.some((p) => p.id === existingId);
  const saved = existingSaved && !draft.value.apiKey?.trim() && !draft.value.ttsApiKey?.trim();
  // 已保存方案：带 profileId，服务端用存的 key 并在 ready 后写回；草稿（或新输入了未保存 key）：带 inline key，不写回。
  const payloadProfile = buildClonePayloadProfile();
  cloneStep.value = '';
  const job = await clone.start({
    profileId: saved ? existingId : undefined,
    profile: saved ? undefined : payloadProfile,
    name: cloneName.value.trim(),
    file: cloneFile.value,
    source: saved ? 'profile' : 'draft',
  });
  if (!job || clone.state.value !== 'ready') {
    if (clone.error.value) toast(clone.error.value, 'error', 5000);
    return;
  }
  // ready：ttsVoice → voice_id，ttsModel → qwen-audio-3.1-tts-plus，ttsMode → qwen_tts。
  // 绝不写入 sessionVoice（实时会话音色仍由用户自己决定 / 留空默认 Tina）。
  syncDraftWithClone(job);
  toast(`克隆成功：${cloneDisplayName({ voiceId: job.voiceId, name: cloneName.value })}`, 'success');
  if (saved) await refreshProfilesQuietly();
  else cloneStep.value = '克隆成功：点「保存」后该音色才会写入本机方案';
}

/**
 * 删除克隆音色：已保存方案调 DashScope delete_voice 并换回原音色。
 * 草稿（未保存方案）克隆时上游也已经建了音色（POST /api/system/voice-clone 带草稿 key），
 * 所以同样调 POST /api/system/voice-clone/{jobId}/delete：服务端按草稿任务的 key/地区删上游
 * 音色并校验；只有拿不到任何任务/音色记录（草稿还没克隆过）时才仅本地换回。
 * 上游删除失败时本地仍换回原音色并 toast 错误；任务过期/找不到上游音色时明确提示
 * 「仅本地移除，上游音色可能仍在」。
 * 草稿删除/换回后 cloneStep 与克隆表单一并复位（resetCloneUi），不再残留
 * 「克隆成功：点「保存」后该音色才会写入本机方案」这类过期提示（复测 15aa4e3）。
 */
async function removeCloneVoice() {
  const saved = draft.value.id ? savedProfileForDraft.value : null;
  const vc = draft.value.voiceClone;
  const voiceId =
    vc?.voiceId || (isClonedQwenVoice(draft.value.ttsVoice) ? draft.value.ttsVoice : '');
  if (saved) {
    const res = await clone.remove({
      profileId: saved.id,
      jobId: clone.jobId.value || undefined,
      voiceId: voiceId || undefined,
    });
    draft.value = switchBackInDraft(draft.value);
    draft.value.voiceClone = null;
    await refreshProfilesQuietly();
    if (!res) {
      // 上游删除可能失败（本地方案已换回原音色，服务端会带明确错误）。
      toast(clone.error.value || '千问账号侧删除音色失败', 'error', 5000);
      return;
    }
    toast('已删除克隆音色并换回默认音色', 'success');
    return;
  }
  // 草稿（未保存方案）：只能删草稿上记住的克隆音色。
  // 注意：clone.jobId 可能为空，记住的 jobId 在 draft.voiceClone.jobId 里——用 `||` 不要 `??`。
  const draftJobId = clone.jobId.value || (!clone.jobGone.value ? vc?.jobId || '' : '');
  if (!vc && !voiceId && !draftJobId) {
    // 草稿上没有任何克隆记录（还没克隆过）：只本地换回默认。
    draft.value = switchBackInDraft(draft.value);
    resetCloneUi();
    toast('已换回默认音色', 'success');
    return;
  }
  const res = await clone.remove({
    jobId: draftJobId || undefined,
    voiceId: voiceId || undefined,
    // 服务端找不到草稿任务（已过期）时，用界面里填的 key / 地区 / 克隆源兜底。
    apiKey: draft.value.apiKey?.trim() || undefined,
    ttsApiKey: draft.value.ttsApiKey?.trim() || undefined,
    region: cloneRegion.value,
    filename: vc?.audioFilename || cloneFile.value?.name || undefined,
  });
  const errMsg = clone.error.value;
  const jobGone = clone.jobGone.value;
  draft.value = switchBackInDraft(draft.value);
  draft.value.voiceClone = null;
  // 克隆表单（名字 / 参考音频 / 进度提示）整体复位：cloneStep 里的「克隆成功：点「保存」后…」
  // 与克隆卡片同生共死，删除后不能还留在表单上方。只清界面状态，不回写 draft.voiceClone。
  resetCloneUi();
  if (!res) {
    if (jobGone) {
      cloneStep.value = '克隆任务已过期：仅本地移除，上游音色可能仍在';
      toast('克隆任务已过期：仅本地移除，上游音色可能仍在', 'error', 6000);
      return;
    }
    // 上游删除失败：本地已换回原音色，按服务端返回的明确错误 toast，并把错误留在克隆区。
    cloneStep.value = errMsg || '千问账号侧删除音色失败';
    toast(errMsg || '千问账号侧删除音色失败', 'error', 5000);
    return;
  }
  if (!res.deleted) {
    cloneStep.value = '仅本地移除，上游音色可能仍在（千问账号里没找到该音色）';
    toast('仅本地移除，上游音色可能仍在', 'error', 6000);
    return;
  }
  // 上游音色已删干净：cloneStep 已由 resetCloneUi() 清空，这里不再留任何克隆成功提示。
  toast('已删除克隆音色并换回默认音色', 'success');
}

/** 换回默认音色（保留记住的克隆音色，可随时再切回）。 */
async function switchBackToDefaultVoice() {
  const saved = draft.value.id ? savedProfileForDraft.value : null;
  if (saved) {
    const res = await clone.switchBack(saved.id);
    draft.value = switchBackInDraft(draft.value);
    await refreshProfilesQuietly();
    if (!res) {
      toast(clone.error.value || '换回默认音色失败', 'error', 5000);
      return;
    }
    toast('已换回默认音色（克隆音色仍保留，可随时切回）', 'success');
    return;
  }
  draft.value = switchBackInDraft(draft.value);
  // 换回默认音色后「克隆成功：点「保存」后…」的提示已不成立（克隆音色仍记住，可再切回）。
  cloneStep.value = '';
  toast('已换回默认音色', 'success');
}

/** 再次使用已记住的克隆音色（不需要重新克隆）。 */
function reuseClonedVoice() {
  const vc = draft.value.voiceClone;
  if (!vc?.voiceId) return;
  // 沿用记住的 jobId（草稿克隆）：clone.jobId 可能已清空，不能覆盖回空值。
  const jobId = clone.jobId.value || vc.jobId || '';
  const savedId = draft.value.id || '';
  const saved = !!savedId && profiles.value.some((p) => p.id === savedId);
  syncDraftWithClone({ id: jobId, profileId: saved ? savedId : '', voiceId: vc.voiceId, name: vc.name });
  cloneStep.value = '';
  toast(`已切换到${cloneDisplayName(vc)}`, 'success');
}

function resetCloneUi() {
  stopPresetPreview();
  clone.cancel();
  clone.reset();
  cloneName.value = '';
  cloneFile.value = null;
  cloneDuration.value = 0;
  cloneFileSeq++;
  cloneStep.value = '';
  cancelCloneRecord();
  if (cloneInput.value) cloneInput.value.value = '';
}

function initCloneBaseline(d: ProviderDraft, saved: ProviderProfileView | null) {
  editBaseline.value = {
    id: d.id || '',
    kind: d.kind,
    // 已保存方案没有明文 key：用哨兵值「__saved__」代表「不改 key」，
    // 只有用户新输入了 apiKey 才与它比较出差异。
    keyHash: d.apiKey?.trim()
      ? draftKeyHash(d.kind, d.apiKey)
      : saved?.hasApiKey
        ? '__saved__'
        : '',
    hasSavedKey: !!saved,
  };
  cloneRegion.value = cloneRegionOf({ voiceCloneRegion: saved?.voiceCloneRegion || d.voiceCloneRegion });
}

const activeProfile = computed(
  () => profiles.value.find((p) => p.id === activeId.value) ?? null,
);

const localPresets = computed(() =>
  presets.value.filter((p) => p.kind !== 'cloud_official'),
);
const qwenPreset = computed(
  () => localPresets.value.find((p) => p.kind === 'realtime_qwen') ?? null,
);
const otherPresets = computed(() =>
  localPresets.value.filter((p) => p.kind !== 'realtime_qwen'),
);
const isQwenDraft = computed(() => draft.value.kind === 'realtime_qwen');
const isRealtimeDraft = computed(
  () => draft.value.kind === 'realtime_qwen' || draft.value.kind === 'realtime_openai',
);
const isChatDraft = computed(() => draft.value.kind === 'chat_openai');

interface ApiKeyGuideSpec {
  id: 'qwen' | 'openai_realtime' | 'deepseek' | 'openai_chat' | 'ollama' | 'custom';
  title: string;
  consoleLabel: string;
  consoleUrl: string;
  steps: [string, string, string];
  optionalKey?: boolean;
}

const API_KEY_CONSOLE_URLS = {
  qwen: 'https://bailian.console.aliyun.com/?tab=model#/api-key',
  openai: 'https://platform.openai.com/api-keys',
  deepseek: 'https://platform.deepseek.com/api_keys',
} as const;

const apiKeyGuide = computed<ApiKeyGuideSpec>(() => {
  const kind = draft.value.kind;
  if (kind === 'realtime_qwen') {
    return {
      id: 'qwen',
      title: '怎么获取千问 API Key？',
      consoleLabel: '打开百炼控制台',
      consoleUrl: API_KEY_CONSOLE_URLS.qwen,
      steps: [
        '打开阿里云百炼 / 通义千问控制台并登录账号',
        '点击左侧「API-KEY」→「创建我的 API-KEY」（新建），复制 sk- 开头的密钥',
        '回到上方输入框粘贴 Key，点击底部「保存并启用」即可使用',
      ],
    };
  }
  if (kind === 'realtime_openai') {
    return {
      id: 'openai_realtime',
      title: '怎么获取 OpenAI API Key？',
      consoleLabel: '打开 OpenAI 控制台',
      consoleUrl: API_KEY_CONSOLE_URLS.openai,
      steps: [
        '打开 OpenAI Platform API keys 页面并登录账号',
        '点击「Create new secret key」新建密钥，复制生成的 sk- 开头 Key',
        '回到上方输入框粘贴 Key，核对模型名后点击「保存并启用」',
      ],
    };
  }
  const ep = (draft.value.endpointURL || '').trim().toLowerCase();
  const nameHint = (draft.value.name || '').trim().toLowerCase();
  if (ep.includes('deepseek') || (!ep && nameHint.includes('deepseek'))) {
    return {
      id: 'deepseek',
      title: '怎么获取 DeepSeek API Key？',
      consoleLabel: '打开 DeepSeek 控制台',
      consoleUrl: API_KEY_CONSOLE_URLS.deepseek,
      steps: [
        '打开 DeepSeek 开放平台 API keys 页面并登录账号',
        '点击「创建 API key」，输入名称后复制生成的 sk- 开头密钥',
        '回到上方输入框粘贴 Key，点击底部「保存并启用」即可使用',
      ],
    };
  }
  if (ep.includes('openai.com') || ep.includes('api.openai')) {
    return {
      id: 'openai_chat',
      title: '怎么获取 OpenAI API Key？',
      consoleLabel: '打开 OpenAI 控制台',
      consoleUrl: API_KEY_CONSOLE_URLS.openai,
      steps: [
        '打开 OpenAI Platform API keys 页面并登录账号',
        '点击「Create new secret key」新建并复制 sk- 开头密钥',
        '回到上方输入框粘贴 Key，确认模型名后点击「保存并启用」',
      ],
    };
  }
  if (
    /(localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\]|:11434|ollama)/i.test(ep) ||
    (!ep && nameHint.includes('ollama'))
  ) {
    return {
      id: 'ollama',
      title: '本地 Ollama / 本机服务无需 API Key',
      consoleLabel: '',
      consoleUrl: '',
      optionalKey: true,
      steps: [
        '本地 Ollama 默认不需要 API Key，上方 API Key 输入框可直接留空',
        '确认上方 Base URL 指向本机地址（如 http://127.0.0.1:11434/v1）且服务已启动',
        '点击右侧「拉取模型」选择已下载模型，再点击底部「保存并启用」',
      ],
    };
  }
  return {
    id: 'custom',
    title: '怎么获取自定义接口 API Key？',
    consoleLabel: '',
    consoleUrl: '',
    steps: [
      '登录对应模型服务商控制台，进入「API Keys / 密钥管理」页面',
      '新建并复制 API Key（常见为 sk- 开头），同时核对上方 Base URL 与模型名',
      '回到上方输入框粘贴 Key，建议先点「测试连接」再点「保存并启用」',
    ],
  };
});

const apiKeyStatus = computed<{ tone: 'ready' | 'saved' | 'hint' | 'muted'; text: string }>(() => {
  const typed = (draft.value.apiKey || '').trim();
  const savedMask = editingMaskHint.value.trim();
  if (typed) {
    return {
      tone: 'ready',
      text: savedMask
        ? '已填入新 API Key，保存后将加密替换原有密钥。'
        : '已填写 API Key，保存后将加密保存在本机系统钥匙串。',
    };
  }
  if (savedMask) {
    return {
      tone: 'saved',
      text: `已保存（${savedMask}），留空保持不变。`,
    };
  }
  if (apiKeyGuide.value.optionalKey) {
    return {
      tone: 'muted',
      text: '未填写 API Key：本地 Ollama 默认可留空，如服务端开启了鉴权再填入。',
    };
  }
  return {
    tone: 'hint',
    text: '尚未填写 API Key，请按下方「怎么获取 API Key」3 步获取后粘贴到此处。',
  };
});

async function openKeyConsole(url: string, label: string) {
  if (!url) return;
  const inNsgo = getPlatformCapabilities().inNsgo;
  try {
    if (inNsgo) {
      const res = await nsgoCall<{ opened?: boolean } | null>('openUrl', { url });
      if (res && res.opened === false) {
        toast(`未能自动打开${label}，可点「复制链接」在浏览器打开：${url}`, 'error', 5500);
        return;
      }
      toast(`已尝试在浏览器打开${label}`, 'info', 2800);
      return;
    }
    const win = typeof window !== 'undefined' ? window.open(url, '_blank', 'noopener,noreferrer') : null;
    if (!win) {
      toast(`浏览器拦截了新标签页，请点「复制链接」后手动打开：${url}`, 'error', 5500);
    }
  } catch {
    toast(`无法自动打开${label}，请点「复制链接」在浏览器打开：${url}`, 'error', 5500);
  }
}

async function copyKeyConsoleUrl(url: string) {
  if (!url) return;
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(url);
      toast('控制台地址已复制，请粘贴到浏览器打开', 'success');
      return;
    }
  } catch {
    // fall back to toast with visible URL
  }
  toast(`请手动复制地址在浏览器打开：${url}`, 'info', 5500);
}

const ttsOptions = computed<Array<{ value: TTSMode; label: string }>>(() => {
  if (isRealtimeDraft.value) {
    return [
      { value: 'native', label: '模型原生语音（低延迟）' },
      { value: 'qwen_tts', label: 'Qwen CosyVoice 外置语音' },
      { value: 'openai_tts', label: 'OpenAI 兼容 /audio/speech' },
      { value: 'off', label: '纯文字（关闭语音）' },
    ];
  }
  return [
    { value: 'off', label: '关闭（纯文字回复）' },
    { value: 'openai_tts', label: 'OpenAI 兼容 /v1/audio/speech' },
    { value: 'qwen_tts', label: 'Qwen CosyVoice 外置语音' },
  ];
});

async function load() {
  if (!supported) return;
  loading.value = true;
  try {
    const [data, presetList] = await Promise.all([
      listProviders(),
      listVoiceClonePresets().catch(() => null),
    ]);
    activeId.value = data.activeId;
    activeMode.value = data.activeMode;
    profiles.value = data.profiles;
    presets.value = data.presets;
    if (Array.isArray(presetList) && presetList.length > 0) {
      builtinClonePresets.value = presetList;
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '读取连接方案失败', 'error');
  } finally {
    loading.value = false;
  }
}

onMounted(() => {
  window.addEventListener('pagehide', cancelCloneRecord);
  document.addEventListener('visibilitychange', onCloneVisibilityChange);
  void load();
});

onUnmounted(() => {
  window.removeEventListener('pagehide', cancelCloneRecord);
  document.removeEventListener('visibilitychange', onCloneVisibilityChange);
  cancelCloneRecord();
  stopPresetPreview();
});

function buildQwenDraft(preset?: ProviderPreset | null): ProviderDraft {
  return {
    name: preset?.name || QWEN_DEFAULTS.name,
    kind: 'realtime_qwen',
    endpointURL: preset?.endpointURL || QWEN_DEFAULTS.endpointURL,
    model: preset?.model || QWEN_DEFAULTS.model,
    dialect: preset?.dialect || QWEN_DEFAULTS.dialect,
    apiKey: '',
    ttsMode: preset?.ttsMode || QWEN_DEFAULTS.ttsMode,
    ttsEndpointURL: preset?.ttsEndpointURL || QWEN_DEFAULTS.ttsEndpointURL,
    ttsModel: preset?.ttsModel || QWEN_DEFAULTS.ttsModel,
    ttsVoice: preset?.ttsVoice || QWEN_DEFAULTS.ttsVoice,
    ttsApiKey: '',
    sttEndpointURL: '',
    sttModel: '',
    role: { name: '', userName: '', systemPrompt: '' },
  };
}

function startNew(preset?: ProviderPreset) {
  editingExisting.value = false;
  editingMaskHint.value = '';
  editingTtsMaskHint.value = '';
  clearTestResult();
  fetchedModels.value = [];
  showAdvanced.value = false;
  showKeyGuide.value = true;
  showApiKey.value = false;
  showTtsApiKey.value = false;
  extraHeadersText.value = '';

  resetCloneUi();
  editBaseline.value = { id: '', kind: 'realtime_qwen', keyHash: '', hasSavedKey: false };
  cloneRegion.value = 'beijing';

  const p = preset ?? qwenPreset.value;
  if (!p || p.kind === 'realtime_qwen') {
    showOtherProtocols.value = false;
    draft.value = buildQwenDraft(p);
  } else {
    showOtherProtocols.value = true;
    draft.value = {
      name: p.name,
      kind: p.kind,
      endpointURL: p.endpointURL || '',
      model: p.model || '',
      dialect: p.dialect || '',
      apiKey: '',
      ttsMode: p.ttsMode || (p.kind === 'chat_openai' ? 'off' : 'native'),
      ttsEndpointURL: p.ttsEndpointURL || '',
      ttsModel: p.ttsModel || '',
      ttsVoice: p.ttsVoice || '',
      ttsApiKey: '',
      sttEndpointURL: '',
      sttModel: '',
      role: { name: '', userName: '', systemPrompt: '' },
    };
  }
  editing.value = true;
}

function selectQwenPreset() {
  const p = qwenPreset.value;
  testResult.value = null;
  fetchedModels.value = [];
  const base = buildQwenDraft(p);
  draft.value = {
    ...draft.value,
    name: editingExisting.value ? draft.value.name : base.name,
    kind: 'realtime_qwen',
    endpointURL: base.endpointURL,
    model: base.model,
    dialect: base.dialect,
    ttsMode: base.ttsMode,
    ttsEndpointURL: base.ttsEndpointURL,
    ttsModel: base.ttsModel,
    ttsVoice: base.ttsVoice,
  };
}

function applyPresetToDraft(preset: ProviderPreset) {
  if (preset.kind === 'realtime_qwen') {
    selectQwenPreset();
    return;
  }
  testResult.value = null;
  fetchedModels.value = [];
  draft.value = {
    ...draft.value,
    name: editingExisting.value ? draft.value.name : preset.name,
    kind: preset.kind,
    endpointURL: preset.endpointURL || '',
    model: preset.model || '',
    dialect: preset.dialect || '',
    ttsMode: preset.ttsMode || (preset.kind === 'chat_openai' ? 'off' : 'native'),
    ttsEndpointURL: preset.ttsEndpointURL || '',
    ttsModel: preset.ttsModel || '',
    ttsVoice: preset.ttsVoice || '',
  };
}

function editProfile(p: ProviderProfileView, duplicate = false) {
  if (p.isCloud) return;
  editingExisting.value = !duplicate;
  editingMaskHint.value = !duplicate && p.hasApiKey ? (p.apiKeyMasked || '已保存在系统钥匙串') : '';
  editingTtsMaskHint.value = !duplicate && p.hasTtsApiKey ? (p.ttsApiKeyMasked || '已保存在系统钥匙串') : '';
  clearTestResult();
  fetchedModels.value = [];
  showAdvanced.value = false;
  showOtherProtocols.value = false;
  showKeyGuide.value = duplicate || !p.hasApiKey;
  showApiKey.value = false;
  showTtsApiKey.value = false;
  extraHeadersText.value = p.extraHeaders
    ? Object.entries(p.extraHeaders).map(([k, v]) => `${k}: ${v}`).join('\n')
    : '';

  const isQwen = p.kind === 'realtime_qwen';
  const effectiveTtsMode: TTSMode =
    p.ttsMode || (isQwen ? QWEN_DEFAULTS.ttsMode : p.kind === 'chat_openai' ? 'off' : 'native');

  draft.value = {
    id: duplicate ? undefined : p.id,
    name: duplicate ? `${p.name} 副本` : p.name,
    kind: p.kind,
    endpointURL: p.endpointURL || (isQwen ? QWEN_DEFAULTS.endpointURL : ''),
    model: p.model || (isQwen ? QWEN_DEFAULTS.model : ''),
    dialect: p.dialect || (isQwen ? QWEN_DEFAULTS.dialect : ''),
    apiKey: '',
    ttsMode: effectiveTtsMode,
    ttsEndpointURL:
      p.ttsEndpointURL ||
      (isQwen && effectiveTtsMode === 'qwen_tts' ? QWEN_DEFAULTS.ttsEndpointURL : ''),
    ttsModel:
      p.ttsModel || (isQwen && effectiveTtsMode === 'qwen_tts' ? QWEN_DEFAULTS.ttsModel : ''),
    ttsVoice:
      p.ttsVoice || (isQwen && effectiveTtsMode === 'qwen_tts' ? QWEN_DEFAULTS.ttsVoice : ''),
    sessionVoice: p.sessionVoice || '',
    ttsApiKey: '',
    sttEndpointURL: p.sttEndpointURL || '',
    sttModel: p.sttModel || '',
    translateTo: p.translateTo || '',
    languageHints: p.languageHints ? [...p.languageHints] : undefined,
    role: {
      name: p.role?.name || '',
      userName: p.role?.userName || '',
      systemPrompt: p.role?.systemPrompt || '',
    },
  };
  resetCloneUi();
  draft.value.voiceClone = p.voiceClone ?? null;
  draft.value.voiceCloneRegion = p.voiceCloneRegion;
  initCloneBaseline(draft.value, duplicate ? null : p);
  editing.value = true;
}

function parseExtraHeaders(raw: string): Record<string, string> | undefined {
  const lines = raw.split(/\r?\n/u).map((l) => l.trim()).filter(Boolean);
  if (!lines.length) return undefined;
  const out: Record<string, string> = {};
  for (const line of lines) {
    const idx = line.indexOf(':');
    if (idx <= 0) continue;
    const k = line.slice(0, idx).trim();
    const v = line.slice(idx + 1).trim();
    if (k) out[k] = v;
  }
  return Object.keys(out).length ? out : undefined;
}

function buildPayload(activate = false): ProviderDraft {
  const payload: ProviderDraft = {
    ...draft.value,
    extraHeaders: parseExtraHeaders(extraHeadersText.value),
    activate,
  };
  if (payload.role && !payload.role.name && !payload.role.userName && !payload.role.systemPrompt) {
    delete payload.role;
  }
  // 克隆音色（草稿上尚未保存的 voiceClone）：保存时一并写入该方案的 providers.json。
  if (payload.voiceClone && !payload.voiceClone.voiceId) {
    delete (payload as { voiceClone?: unknown }).voiceClone;
  }
  // R-03：若本次编辑器里这把密钥刚被测出 401/403，把指纹带给服务端做保存拦截。
  const fresh = freshTestResult.value;
  if (fresh && !fresh.ok && (fresh.statusCode === 401 || fresh.statusCode === 403) && fresh.keyHash) {
    payload.expectedKeyHash = fresh.keyHash;
  }
  return payload;
}

/** 测试当前连接：测的是已保存档案，结果用 activeTestedAt 标记有效（DEF-07）。 */
async function runActiveTest() {
  if (testing.value || !activeProfile.value) return;
  editing.value = false;
  clearTestResult();
  await runTest({ id: activeProfile.value.id, name: activeProfile.value.name, kind: activeProfile.value.kind });
}

async function runTest(target?: ProviderDraft) {
  if (testing.value) return;
  testing.value = true;
  clearTestResult();
  const sig = target ? '' : draftSigOf(draft.value);
  try {
    const res = await testProvider(target ?? buildPayload(false));
    testResult.value = res;
    testedDraftSig.value = sig;
    activeTestedAt.value = target ? Date.now() : 0;
    if (res.models && res.models.length > 0) {
      fetchedModels.value = res.models;
    }
    if (res.ok) {
      toast(`${res.message} · ${res.latencyMs}ms`, 'success');
    } else {
      toast(res.message || '连接测试失败', 'error', 4000);
    }
  } catch (e) {
    const msg = e instanceof Error ? e.message : '连接测试失败';
    testResult.value = { ok: false, latencyMs: 0, message: msg };
    testedDraftSig.value = sig;
    activeTestedAt.value = target ? Date.now() : 0;
    toast(msg, 'error', 4000);
  } finally {
    testing.value = false;
  }
}

/** 输入变化让旧测试结果过期（只作废草稿测试结果；当前连接结果由 runActiveTest 单独标记）。 */
watch(
  () => draftSigOf(draft.value),
  () => {
    if (activeTestedAt.value > 0) return;
    if (testResult.value && testedDraftSig.value && testedDraftSig.value !== draftSigOf(draft.value)) {
      clearTestResult();
    }
  },
);

async function applyHotSwitch(mode: string, profileName: string) {
  // Tear down current WS session cleanly before switching backend mode/auth.
  chat.clearTransientError();
  chat.releaseAuthBlock();
  await chat.disconnect().catch(() => {});
  const { needsCloudLogin } = reconcileAuthForBackendSwitch(mode, auth);
  device.$reset();
  toast(`已切换到「${profileName}」（无需重启）`, 'success');
  if (needsCloudLogin) {
    await router.replace({ name: 'login' });
  } else {
    await router.replace({ name: 'chat' });
    void chat.ensureSession().catch(() => {});
  }
}

async function onSave(andActivate: boolean) {
  if (saving.value) return;
  saving.value = true;
  try {
    const res = await saveProvider(buildPayload(andActivate));
    activeId.value = res.activeId;
    activeMode.value = res.activeMode;
    profiles.value = res.profiles;
    // 保存成功后旧测试失效，同时记住新档案 id：再次保存/启用走同一条档案。
    clearTestResult();
    draft.value.id = res.profile.id;
    if (res.profile.voiceClone) {
      draft.value.voiceClone = res.profile.voiceClone;
      draft.value.voiceCloneRegion = res.profile.voiceCloneRegion;
      cloneRegion.value = cloneRegionOf({ voiceCloneRegion: res.profile.voiceCloneRegion });
    }
    initCloneBaseline(draft.value, res.profile);
    editing.value = false;
    if (res.backend) {
      await applyHotSwitch(res.backend.mode, res.backend.profileName);
    } else {
      toast('方案已安全保存', 'success');
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '保存失败', 'error', 4000);
  } finally {
    saving.value = false;
  }
}

/**
 * 收起编辑器（顶部「收起」与底栏「收起」共用）。先让被移除的按钮失焦，
 * 避免焦点留在看不见的元素上导致后续 Tab 从文档头重来；视图瞬间变化时
 * 按钮可能被重复点击，这里不重复触发。
 */
function closeEditor() {
  if (saving.value) return;
  stopPresetPreview();
  const active = document.activeElement as HTMLElement | null;
  if (active && editing.value) active.blur?.();
  editing.value = false;
}

async function onActivate(id: string) {
  if (activatingId.value || id === activeId.value) return;
  activatingId.value = id;
  try {
    const res = await activateProvider(id);
    activeId.value = res.activeId;
    activeMode.value = res.activeMode;
    profiles.value = res.profiles;
    const name = res.backend?.profileName || res.activeProfile?.name || id;
    await applyHotSwitch(res.activeMode, name);
  } catch (e) {
    toast(e instanceof Error ? e.message : '切换方案失败', 'error', 4000);
  } finally {
    activatingId.value = '';
  }
}

/**
 * 打开删除确认。记录触发按钮（焦点归还目标）：AmDialog 关窗时会把焦点还给
 * 打开前的 activeElement，但如果那时它已被重渲染移出文档（方案列表刷新 /
 * 列表 key 变化），焦点会掉进 body，后续 Tab 从文档头重来。这里显式记下
 * 按钮，弹窗关闭后（cancel 或 confirm）把焦点还给它（还在文档里时）。
 */
let deleteTriggerEl: HTMLElement | null = null;

function openDeleteConfirm(p: ProviderProfileView, _e?: MouseEvent) {
  const active = document.activeElement as HTMLElement | null;
  deleteTriggerEl =
    active && active.getAttribute('aria-label') === '删除' ? active : null;
  pendingDelete.value = p;
}

function closeDeleteConfirm() {
  pendingDelete.value = null;
  const el = deleteTriggerEl;
  deleteTriggerEl = null;
  void nextTick(() => {
    if (el && el.isConnected) el.focus({ preventScroll: true });
  });
}

async function confirmDelete() {
  const target = pendingDelete.value;
  if (!target || deleting.value) return;
  deleting.value = true;
  try {
    const wasActive = target.id === activeId.value;
    const data = await deleteProvider(target.id);
    activeId.value = data.activeId;
    activeMode.value = data.activeMode;
    profiles.value = data.profiles;
    pendingDelete.value = null;
    toast(`已删除「${target.name}」`, 'success');
    if (wasActive && data.activeProfile) {
      await applyHotSwitch(data.activeMode, data.activeProfile.name);
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '删除失败', 'error');
  } finally {
    deleting.value = false;
  }
}

function kindIcon(kind: ProviderKind) {
  switch (kind) {
    case 'cloud_official':
      return Cloud;
    case 'realtime_qwen':
    case 'realtime_openai':
      return Mic;
    default:
      return Cpu;
  }
}
</script>

<template>
  <div class="page" :class="{ 'page--editing': editing }">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="连接与模型" eyebrow="Cloud · Local Models">
        <template #action>
          <button class="page__back" @click="router.back()">返回</button>
        </template>
      </AmPageHeader>

      <AmCard v-if="!supported" variant="hint" class="card">
        当前运行在普通浏览器模式。在 Amadeus 桌面端与移动端应用中可一键切换赛灵云端，或配置本地直连模型。
      </AmCard>

      <AmSkeleton v-else-if="loading && !profiles.length" :rows="4" />

      <template v-else>
        <!-- 测试结果横幅固定在页面顶部：底部按钮区不再被它顶出可视区或遮住（P1-2） -->
        <div
          v-if="freshTestResult && !editing"
          class="probe-banner probe-banner--top"
          :class="freshTestResult.ok ? 'probe-banner--ok' : 'probe-banner--err'"
          :role="freshTestResult.ok ? 'status' : 'alert'"
        >
          <span>{{ freshTestResult.ok ? '✓' : '✕' }} {{ freshTestResult.message }}</span>
          <span v-if="freshTestResult.latencyMs > 0" class="num">{{ freshTestResult.latencyMs }}ms</span>
          <button type="button" class="probe-banner__close" aria-label="关闭测试结果" @click="clearTestResult()">
            <X :size="13" aria-hidden="true" />
          </button>
        </div>
        <!-- 当前连接状态卡片 -->
        <AmCard v-if="activeProfile" variant="emphasis" class="active-card">
          <div class="active-card__top">
            <div class="active-card__id">
              <span class="active-card__icon">
                <component :is="kindIcon(activeProfile.kind)" :size="18" />
              </span>
              <div>
                <div class="active-card__name">{{ activeProfile.name }}</div>
                <div class="active-card__sub num">
                  {{ activeProfile.isCloud ? (activeProfile.managerURL || '赛灵云端') : (activeProfile.model || activeProfile.endpointURL) }}
                </div>
              </div>
            </div>
            <AmBadge tone="gold">{{ providerKindLabel(activeProfile.kind) }}</AmBadge>
          </div>

          <div class="active-card__caps">
            <span class="cap-chip" :class="{ 'cap-chip--off': !activeProfile.supportsVoiceInput }">
              <component :is="activeProfile.supportsVoiceInput ? Mic : MicOff" :size="12" />
              {{ activeProfile.supportsVoiceInput ? '支持语音输入' : '仅文本输入' }}
            </span>
            <span class="cap-chip" :class="{ 'cap-chip--off': !activeProfile.supportsTts }">
              <component :is="activeProfile.supportsTts ? Volume2 : VolumeX" :size="12" />
              {{ activeProfile.supportsTts ? ttsModeLabel(activeProfile.ttsMode, activeProfile.kind) : '纯文字回复' }}
            </span>
            <span v-if="!activeProfile.isCloud && activeProfile.hasApiKey" class="cap-chip">
              <KeyRound :size="12" />
              {{ activeProfile.apiKeyMasked }}
            </span>
          </div>

          <div class="active-card__actions">
            <AmButton
              size="sm"
              variant="outline"
              :disabled="testing && editing"
              @click="runActiveTest()"
            >
              <span v-if="testing && !editing" class="btn__spinner" aria-hidden="true" />
              <Wifi v-else :size="12" />
              {{ testing && !editing ? '测试中…' : '测试当前连接' }}
            </AmButton>
            <AmButton size="sm" variant="primary" @click="startNew()">
              <Plus :size="12" />
              添加模型
            </AmButton>
          </div>

        </AmCard>

        <!-- 编辑 / 新建模型抽屉区 -->
        <AmCard v-if="editing" class="editor-card">
          <div class="editor__head">
            <div>
              <h2 class="editor__title">{{ editingExisting ? '编辑模型方案' : '添加模型方案' }}</h2>
              <p v-if="!editingExisting" class="editor__sub">
                直接选择千问并填入 API Key 即可使用；如需切换赛灵云端请在下方列表启用。
              </p>
            </div>
            <button type="button" class="editor__close" @click="closeEditor()">收起</button>
          </div>

          <!-- 新建协议选择：千问主选卡 + 收起的「更多协议」 -->
          <div v-if="!editingExisting" class="protocol-picker" role="group" aria-label="选择模型协议">
            <button
              type="button"
              class="preset-primary"
              :class="{ 'preset-primary--on': isQwenDraft }"
              :aria-pressed="isQwenDraft"
              @click="selectQwenPreset()"
            >
              <span class="preset-primary__top">
                <span class="preset-primary__title">
                  <Mic :size="15" class="preset-tile__icon" aria-hidden="true" />
                  <span class="preset-primary__name">{{ qwenPreset?.name || QWEN_DEFAULTS.name }}</span>
                </span>
                <AmBadge tone="gold">推荐</AmBadge>
              </span>
              <span class="preset-primary__desc">
                {{ qwenPreset?.description || QWEN_DEFAULTS.description }}
              </span>
            </button>

            <div v-if="otherPresets.length" class="other-protocols">
              <button
                type="button"
                class="other-protocols__toggle"
                :aria-expanded="showOtherProtocols"
                aria-controls="provider-more-protocols"
                @click="showOtherProtocols = !showOtherProtocols"
              >
                <span>
                  使用其它协议（{{ otherPresets.map((p) => p.name).join(' / ') }}）
                </span>
                <component :is="showOtherProtocols ? ChevronUp : ChevronDown" :size="14" aria-hidden="true" />
              </button>

              <div v-if="showOtherProtocols" id="provider-more-protocols" class="other-presets">
                <button
                  v-for="pr in otherPresets"
                  :key="pr.id"
                  type="button"
                  class="preset-tile"
                  :class="{ 'preset-tile--on': draft.kind === pr.kind }"
                  :aria-pressed="draft.kind === pr.kind"
                  @click="applyPresetToDraft(pr)"
                >
                  <span class="preset-tile__head">
                    <component :is="kindIcon(pr.kind)" :size="14" class="preset-tile__icon" aria-hidden="true" />
                    <span class="preset-tile__name">{{ pr.name }}</span>
                  </span>
                  <span class="preset-tile__desc">{{ pr.description }}</span>
                </button>
              </div>
            </div>
          </div>

          <div class="editor__fields">
            <!-- 千问简单模式：仅显示 API Key + 方案名称，其余参数已默认填好并收在高级选项 -->
            <template v-if="isQwenDraft">
              <div class="qwen-main-row">
                <div class="key-field">
                  <AmInput
                    v-model="draft.apiKey"
                    label="千问 API Key（保存在系统钥匙串）"
                    :type="showApiKey ? 'text' : 'password'"
                    :placeholder="editingMaskHint ? `已保存（${editingMaskHint}），留空保持不变` : 'sk-...'"
                  >
                    <template #suffix>
                      <button
                        type="button"
                        class="inline-btn"
                        :aria-label="showApiKey ? '隐藏 API Key' : '显示 API Key'"
                        @click="showApiKey = !showApiKey"
                      >
                        {{ showApiKey ? 'HIDE' : 'SHOW' }}
                      </button>
                    </template>
                  </AmInput>
                  <p
                    class="key-status"
                    :class="`key-status--${apiKeyStatus.tone}`"
                    data-testid="api-key-status"
                  >
                    {{ apiKeyStatus.text }}
                  </p>
                </div>

                <AmInput v-model="draft.name" label="方案名称" placeholder="千问（Qwen）" />
              </div>

              <!-- 怎么获取 API Key 引导块（新配置默认展开，编辑已保存 Key 时默认收起） -->
              <section class="key-guide" aria-label="怎么获取 API Key" data-testid="api-key-guide">
                <button
                  type="button"
                  class="key-guide__toggle"
                  :aria-expanded="showKeyGuide"
                  aria-controls="provider-key-guide-body"
                  @click="showKeyGuide = !showKeyGuide"
                >
                  <span class="key-guide__title-wrap">
                    <KeyRound :size="13" class="key-guide__icon" aria-hidden="true" />
                    <span class="key-guide__title">{{ apiKeyGuide.title }}</span>
                  </span>
                  <span class="key-guide__toggle-right">
                    <span class="key-guide__toggle-hint">{{ showKeyGuide ? '收起指引' : '查看步骤' }}</span>
                    <component :is="showKeyGuide ? ChevronUp : ChevronDown" :size="14" aria-hidden="true" />
                  </span>
                </button>
                <div v-if="showKeyGuide" id="provider-key-guide-body" class="key-guide__body">
                  <ol class="key-guide__steps">
                    <li v-for="(step, idx) in apiKeyGuide.steps" :key="idx">{{ step }}</li>
                  </ol>
                  <div v-if="apiKeyGuide.consoleUrl" class="key-guide__actions">
                    <AmButton
                      size="sm"
                      variant="outline"
                      data-testid="api-key-console-btn"
                      @click="openKeyConsole(apiKeyGuide.consoleUrl, apiKeyGuide.consoleLabel)"
                    >
                      <ExternalLink :size="12" aria-hidden="true" />
                      {{ apiKeyGuide.consoleLabel }}
                    </AmButton>
                    <AmButton
                      size="sm"
                      variant="ghost"
                      data-testid="api-key-copy-url-btn"
                      @click="copyKeyConsoleUrl(apiKeyGuide.consoleUrl)"
                    >
                      <Copy :size="12" aria-hidden="true" />
                      复制链接
                    </AmButton>
                    <code class="key-guide__url num">{{ apiKeyGuide.consoleUrl }}</code>
                  </div>
                </div>
              </section>

              <p class="adv-note">
                只需填写千问 API Key；接口地址、模型、CosyVoice 语音合成等已按千问默认填好，可在「高级选项」中调整。
              </p>

              <!-- 千问极简面板直接露出内置 Amadeus 牧濑红莉栖音色：填好 Key 即可试听并一键克隆，无需展开高级选项 -->
              <section
                v-if="draft.ttsMode === 'qwen_tts'"
                class="kurisu-quick"
                aria-label="内置 Amadeus 牧濑红莉栖克隆音色"
              >
                <div class="kurisu-quick__head">
                  <div class="kurisu-quick__title-wrap">
                    <Sparkles :size="14" class="kurisu-quick__icon" aria-hidden="true" />
                    <span class="kurisu-quick__title">内置音色：{{ kurisuPreset.name }}</span>
                  </div>
                  <span class="voice-clone__badge">
                    {{ draftCloneInUse ? cloneDisplayName(draftCloneVoice) : `日语原声 · 约 ${kurisuPreset.durationSeconds.toFixed(1)} 秒` }}
                  </span>
                </div>
                <p class="kurisu-quick__desc">
                  填入千问 API Key 后可一键用内置牧濑红莉栖原声克隆专属音色（仅保存在本机，不自动消耗百炼名额）；如需上传其它参考音频，可展开下方高级选项。
                </p>
                <div class="kurisu-quick__actions">
                  <AmButton
                    size="sm"
                    variant="dim"
                    @click="togglePresetPreview(kurisuPreset)"
                  >
                    <component :is="previewingPresetId === kurisuPreset.id ? Square : Play" :size="12" aria-hidden="true" />
                    {{ previewingPresetId === kurisuPreset.id ? '停止试听' : '试听原声' }}
                  </AmButton>
                  <AmButton
                    size="sm"
                    variant="primary"
                    :disabled="clone.busy.value"
                    @click="runBuiltinClone(kurisuPreset)"
                  >
                    <span v-if="clone.busy.value" class="btn__spinner" aria-hidden="true" />
                    <Sparkles v-else :size="12" aria-hidden="true" />
                    {{ clone.busy.value ? '克隆中…' : '一键克隆红莉栖音色' }}
                  </AmButton>
                  <AmButton v-if="clone.busy.value" size="sm" variant="ghost" @click="clone.cancel()">
                    取消
                  </AmButton>
                  <AmButton
                    v-if="!showAdvanced && draftCloneInUse"
                    size="sm"
                    variant="ghost"
                    :disabled="clone.busy.value"
                    @click="switchBackToDefaultVoice()"
                  >
                    换回默认音色
                  </AmButton>
                </div>
                <template v-if="!showAdvanced">
                  <div
                    v-if="clone.state.value !== 'idle'"
                    class="voice-clone__status"
                    :class="`voice-clone__status--${clone.state.value}`"
                    :role="clone.state.value === 'failed' ? 'alert' : 'status'"
                  >
                    <span v-if="clone.state.value === 'processing'" class="btn__spinner" aria-hidden="true" />
                    <span v-else-if="clone.state.value === 'ready'">✓</span>
                    <span v-else>✕</span>
                    <span class="voice-clone__status-text">
                      {{ clone.state.value === 'failed' ? `克隆失败：${clone.error.value}` : cloneStatusLabel }}
                    </span>
                    <span v-if="clone.state.value === 'processing'" class="voice-clone__progress num">
                      {{ clone.progress.value }}%
                    </span>
                  </div>
                  <p v-if="cloneStep" class="voice-clone__hint">{{ cloneStep }}</p>
                  <p v-if="cloneKeyWarning" class="voice-clone__warn" role="alert">⚠ {{ cloneKeyWarning }}</p>
                </template>
              </section>
            </template>

            <!-- 其它协议（OpenAI 实时语音 / 通用文本模型）：保持完整平铺布局 -->
            <template v-else>
              <div class="two-col">
                <AmInput v-model="draft.name" label="方案名称" placeholder="如：DeepSeek / Ollama" />
                <AmInput
                  v-model="draft.endpointURL"
                  :label="isRealtimeDraft ? 'Realtime WebSocket 地址' : 'OpenAI 兼容接口 Base URL'"
                  :placeholder="isRealtimeDraft ? 'wss://api.openai.com/v1/realtime' : 'https://api.deepseek.com/v1'"
                />
              </div>

              <div class="two-col">
                <div class="key-field">
                  <AmInput
                    v-model="draft.apiKey"
                    label="API Key（系统钥匙串保存）"
                    :type="showApiKey ? 'text' : 'password'"
                    :placeholder="editingMaskHint ? `已保存（${editingMaskHint}），留空保持不变` : 'sk-...（本地 Ollama 可留空）'"
                  >
                    <template #suffix>
                      <button
                        type="button"
                        class="inline-btn"
                        :aria-label="showApiKey ? '隐藏 API Key' : '显示 API Key'"
                        @click="showApiKey = !showApiKey"
                      >
                        {{ showApiKey ? 'HIDE' : 'SHOW' }}
                      </button>
                    </template>
                  </AmInput>
                  <p
                    class="key-status"
                    :class="`key-status--${apiKeyStatus.tone}`"
                    data-testid="api-key-status"
                  >
                    {{ apiKeyStatus.text }}
                  </p>
                </div>

                <div class="model-row">
                  <AmInput
                    v-model="draft.model"
                    class="model-row__input"
                    label="模型名称（Model）"
                    :placeholder="isChatDraft ? 'deepseek-chat / qwen2.5:7b' : 'gpt-realtime'"
                  />
                  <AmButton
                    v-if="isChatDraft"
                    size="md"
                    variant="dim"
                    class="model-row__btn"
                    :loading="testing"
                    @click="runTest()"
                  >
                    <RefreshCw :size="12" aria-hidden="true" />
                    拉取模型
                  </AmButton>
                </div>
              </div>

              <!-- 怎么获取 API Key 引导块（覆盖 OpenAI Realtime / DeepSeek / OpenAI / Ollama / 自定义） -->
              <section class="key-guide" aria-label="怎么获取 API Key" data-testid="api-key-guide">
                <button
                  type="button"
                  class="key-guide__toggle"
                  :aria-expanded="showKeyGuide"
                  aria-controls="provider-key-guide-body-other"
                  @click="showKeyGuide = !showKeyGuide"
                >
                  <span class="key-guide__title-wrap">
                    <KeyRound :size="13" class="key-guide__icon" aria-hidden="true" />
                    <span class="key-guide__title">{{ apiKeyGuide.title }}</span>
                  </span>
                  <span class="key-guide__toggle-right">
                    <span class="key-guide__toggle-hint">{{ showKeyGuide ? '收起指引' : '查看步骤' }}</span>
                    <component :is="showKeyGuide ? ChevronUp : ChevronDown" :size="14" aria-hidden="true" />
                  </span>
                </button>
                <div v-if="showKeyGuide" id="provider-key-guide-body-other" class="key-guide__body">
                  <ol class="key-guide__steps">
                    <li v-for="(step, idx) in apiKeyGuide.steps" :key="idx">{{ step }}</li>
                  </ol>
                  <div v-if="apiKeyGuide.consoleUrl" class="key-guide__actions">
                    <AmButton
                      size="sm"
                      variant="outline"
                      data-testid="api-key-console-btn"
                      @click="openKeyConsole(apiKeyGuide.consoleUrl, apiKeyGuide.consoleLabel)"
                    >
                      <ExternalLink :size="12" aria-hidden="true" />
                      {{ apiKeyGuide.consoleLabel }}
                    </AmButton>
                    <AmButton
                      size="sm"
                      variant="ghost"
                      data-testid="api-key-copy-url-btn"
                      @click="copyKeyConsoleUrl(apiKeyGuide.consoleUrl)"
                    >
                      <Copy :size="12" aria-hidden="true" />
                      复制链接
                    </AmButton>
                    <code class="key-guide__url num">{{ apiKeyGuide.consoleUrl }}</code>
                  </div>
                </div>
              </section>

              <div v-if="fetchedModels.length" class="model-picks">
                <span class="model-picks__label">已发现模型（点击填入）：</span>
                <div class="model-picks__list">
                  <button
                    v-for="m in fetchedModels.slice(0, 24)"
                    :key="m"
                    type="button"
                    class="model-chip num"
                    :class="{ 'model-chip--on': draft.model === m }"
                    :aria-pressed="draft.model === m"
                    @click="draft.model = m"
                  >
                    {{ m }}
                  </button>
                </div>
              </div>
            </template>

            <!-- 折叠高级选项 -->
            <button
              type="button"
              class="adv-toggle"
              :aria-expanded="showAdvanced"
              aria-controls="provider-adv-box"
              @click="showAdvanced = !showAdvanced"
            >
              <span>
                {{
                  isQwenDraft
                    ? '高级选项（接口地址 / 模型 / 语音 TTS / 人设）'
                    : '高级选项（语音 TTS / 语音转写 / 人设 / 自定义 Header）'
                }}
              </span>
              <component :is="showAdvanced ? ChevronUp : ChevronDown" :size="15" aria-hidden="true" />
            </button>

            <div v-if="showAdvanced" id="provider-adv-box" class="adv-box">
              <div v-if="isQwenDraft" class="two-col">
                <AmInput
                  v-model="draft.endpointURL"
                  label="Realtime WebSocket 地址"
                  :placeholder="QWEN_DEFAULTS.endpointURL"
                />
                <AmInput
                  v-model="draft.model"
                  label="模型名称（Model）"
                  :placeholder="QWEN_DEFAULTS.model"
                />
              </div>

              <label class="select-field">
                <span class="select-field__label">语音输出模式（TTS）</span>
                <select v-model="draft.ttsMode" class="select-field__control">
                  <option v-for="opt in ttsOptions" :key="opt.value" :value="opt.value">
                    {{ opt.label }}
                  </option>
                </select>
              </label>

              <template v-if="draft.ttsMode === 'openai_tts' || draft.ttsMode === 'qwen_tts'">
                <AmInput
                  v-model="draft.ttsEndpointURL"
                  label="TTS 接口地址（留空默认复用主接口或官方默认）"
                  :placeholder="draft.ttsMode === 'qwen_tts' ? 'wss://cn-beijing.maas.qianwenaiapi.com/api-ws/v1/inference' : 'https://api.openai.com/v1'"
                />
                <div class="two-col">
                  <AmInput v-model="draft.ttsModel" label="TTS 模型" :placeholder="draft.ttsMode === 'qwen_tts' ? 'cosyvoice-v3-flash' : 'gpt-4o-mini-tts'" />
                  <AmInput v-model="draft.ttsVoice" label="音色（Voice）" :placeholder="draft.ttsMode === 'qwen_tts' ? 'longanyang' : 'alloy'" />
                </div>
                <AmInput
                  v-model="draft.ttsApiKey"
                  label="独立 TTS API Key（可选，留空复用主 Key）"
                  :type="showTtsApiKey ? 'text' : 'password'"
                  :placeholder="editingTtsMaskHint ? `已保存（${editingTtsMaskHint}）` : '留空复用上方 API Key'"
                >
                  <template #suffix>
                    <button
                      type="button"
                      class="inline-btn"
                      :aria-label="showTtsApiKey ? '隐藏 TTS API Key' : '显示 TTS API Key'"
                      @click="showTtsApiKey = !showTtsApiKey"
                    >
                      {{ showTtsApiKey ? 'HIDE' : 'SHOW' }}
                    </button>
                  </template>
                </AmInput>

                <!-- 千问「克隆我的音色」：适用于所有开启 Qwen 外置 TTS 的本地模型方案（千问 / 通用文本模型 / OpenAI 实时语音），
                     用当前方案的千问 key（或独立 TTS API Key）直调 DashScope voice-enrollment，
                     音色只存本机 providers.json（按用户/账号隔离），绝不写进实时会话音色 sessionVoice。 -->
                <section v-if="draft.ttsMode === 'qwen_tts'" class="voice-clone" aria-label="克隆我的音色">
                  <div class="voice-clone__head">
                    <div>
                      <div class="voice-clone__title">我的克隆音色（千问 · 仅本机）</div>
                      <div class="voice-clone__sub">
                        <template v-if="isQwenDraft">
                          可直接一键克隆内置 Amadeus 牧濑红莉栖原声，或录/选 10–30 秒清晰人声，用你自己的千问 API Key 克隆专属音色；克隆音色只保存在本机。
                        </template>
                        <template v-else>
                          请在上方「独立 TTS API Key」填写你的千问（DashScope）API Key（如主 Key 已是千问 Key 可留空复用），即可一键克隆内置 Amadeus 牧濑红莉栖原声或上传自定义参考音频；克隆音色只保存在本机。
                        </template>
                      </div>
                    </div>
                    <span v-if="draftCloneInUse" class="voice-clone__badge">
                      {{ cloneDisplayName(draftCloneVoice) }}
                    </span>
                  </div>

                  <!-- 内置 Amadeus 牧濑红莉栖参考音色：试听 + 一键克隆 -->
                  <div class="voice-clone__builtin" aria-label="内置参考音色">
                    <div class="voice-clone__builtin-head">
                      <span class="voice-clone__builtin-title">
                        <Sparkles :size="13" class="kurisu-quick__icon" aria-hidden="true" />
                        内置参考音色：{{ kurisuPreset.name }}
                      </span>
                      <span class="voice-clone__builtin-meta num">
                        日语原声 · 约 {{ kurisuPreset.durationSeconds.toFixed(1) }} 秒
                      </span>
                    </div>
                    <p v-if="kurisuPreset.sampleText" class="voice-clone__builtin-quote">
                      「{{ kurisuPreset.sampleText }}」
                    </p>
                    <div class="voice-clone__builtin-actions">
                      <AmButton
                        size="sm"
                        variant="dim"
                        @click="togglePresetPreview(kurisuPreset)"
                      >
                        <component :is="previewingPresetId === kurisuPreset.id ? Square : Play" :size="12" aria-hidden="true" />
                        {{ previewingPresetId === kurisuPreset.id ? '停止试听' : '试听原声' }}
                      </AmButton>
                      <AmButton
                        size="sm"
                        variant="primary"
                        :disabled="clone.busy.value"
                        @click="runBuiltinClone(kurisuPreset)"
                      >
                        <span v-if="clone.busy.value" class="btn__spinner" aria-hidden="true" />
                        <Sparkles v-else :size="12" aria-hidden="true" />
                        {{ clone.busy.value ? '克隆中…' : '一键克隆红莉栖音色' }}
                      </AmButton>
                      <AmButton v-if="clone.busy.value" size="sm" variant="ghost" @click="clone.cancel()">
                        取消
                      </AmButton>
                    </div>
                  </div>

                  <!-- 当前状态行：processing / ready / failed -->
                  <div
                    v-if="clone.state.value !== 'idle'"
                    class="voice-clone__status"
                    :class="`voice-clone__status--${clone.state.value}`"
                    :role="clone.state.value === 'failed' ? 'alert' : 'status'"
                  >
                    <span v-if="clone.state.value === 'processing'" class="btn__spinner" aria-hidden="true" />
                    <span v-else-if="clone.state.value === 'ready'">✓</span>
                    <span v-else>✕</span>
                    <span class="voice-clone__status-text">
                      {{ clone.state.value === 'failed' ? `克隆失败：${clone.error.value}` : cloneStatusLabel }}
                    </span>
                    <span v-if="clone.state.value === 'processing'" class="voice-clone__progress num">
                      {{ clone.progress.value }}%
                    </span>
                  </div>
                  <div v-else-if="clone.error.value" class="voice-clone__status voice-clone__status--failed" role="alert">
                    <span>✕</span>
                    <span class="voice-clone__status-text">{{ clone.error.value }}</span>
                  </div>

                  <!-- ready 或草稿已记住克隆音色时的操作 -->
                  <div v-if="clone.state.value === 'ready' || draftCloneVoice" class="voice-clone__actions">
                    <span v-if="draftCloneInUse" class="voice-clone__using">
                      {{ cloneDisplayName(draftCloneVoice) }}
                      <span class="voice-clone__voiceid num">{{ draft.ttsVoice }}</span>
                    </span>
                    <span v-else-if="draftCloneVoice" class="voice-clone__using voice-clone__using--idle">
                      已记住 {{ cloneDisplayName(draftCloneVoice) }}（当前使用默认音色）
                    </span>
                    <AmButton
                      v-if="!draftCloneInUse"
                      size="sm"
                      variant="outline"
                      :disabled="clone.busy.value"
                      @click="reuseClonedVoice()"
                    >
                      <Check :size="12" aria-hidden="true" />
                      使用克隆音色
                    </AmButton>
                    <AmButton size="sm" variant="ghost" :disabled="clone.busy.value" @click="switchBackToDefaultVoice()">
                      换回默认音色
                    </AmButton>
                    <AmButton size="sm" variant="ghost" :disabled="clone.busy.value" @click="removeCloneVoice()">
                      <Trash2 :size="12" aria-hidden="true" />
                      删除克隆音色
                    </AmButton>
                  </div>

                  <!-- 克隆入口：名字 + 音频 + 克隆按钮 -->
                  <div class="voice-clone__form">
                    <div class="voice-clone__divider">或上传 / 录制自定义参考音频</div>
                    <div class="voice-clone__row">
                      <AmInput
                        v-model="cloneName"
                        label="音色名称"
                        placeholder="如：小绫 / alice（≤10 位字母数字直接作为音色前缀）"
                      />
                      <label class="select-field voice-clone__region">
                        <span class="select-field__label">千问区域</span>
                        <select v-model="cloneRegion" class="select-field__control" :disabled="clone.busy.value" aria-label="克隆音色区域">
                          <option value="beijing">北京（默认）</option>
                          <option value="singapore">新加坡</option>
                        </select>
                      </label>
                    </div>
                    <div class="voice-clone__audio">
                      <input
                        ref="cloneInput"
                        type="file"
                        accept="audio/*"
                        class="voice-clone__file"
                        aria-label="选择参考音频文件"
                        @change="onCloneFileChange"
                      />
                      <AmButton size="sm" variant="dim" :disabled="clone.busy.value" @click="pickCloneAudio()">
                        <Volume2 :size="12" aria-hidden="true" />
                        选择参考音频
                      </AmButton>
                      <AmButton size="sm" variant="dim" :disabled="clone.busy.value" @click="toggleCloneRecord()">
                        <component :is="cloneRecording ? Square : Mic" :size="12" aria-hidden="true" />
                        {{ cloneRecording ? '结束录音' : '录音' }}
                      </AmButton>
                      <span v-if="cloneFile" class="voice-clone__fileinfo num">
                        {{ cloneFile.name }} · {{ (cloneFile.size / 1024 / 1024).toFixed(2) }} MB<template v-if="cloneDurationLabel"> · {{ cloneDurationLabel }}</template>
                      </span>
                      <span v-else class="voice-clone__fileinfo">未选择（wav / mp3 / m4a，≤10MB）</span>
                    </div>
                    <p v-if="cloneDurationWarning" class="voice-clone__warn" :role="cloneTooShort ? 'alert' : 'status'">
                      {{ cloneTooShort ? '✕' : '⚠' }} {{ cloneDurationWarning }}
                    </p>
                    <div class="voice-clone__row voice-clone__row--go">
                      <AmButton
                        size="sm"
                        variant="primary"
                        :disabled="clone.busy.value || cloneTooShort"
                        :title="cloneTooShort ? cloneDurationWarning : undefined"
                        @click="runClone()"
                      >
                        <span v-if="clone.busy.value" class="btn__spinner" aria-hidden="true" />
                        <Plus v-else :size="12" aria-hidden="true" />
                        {{ clone.busy.value ? '克隆中…' : '克隆我的音色' }}
                      </AmButton>
                      <AmButton v-if="clone.busy.value" size="sm" variant="ghost" @click="clone.cancel()">
                        取消
                      </AmButton>
                      <span class="voice-clone__hint">
                        克隆音色会自动配 TTS 模型 {{ QWEN_CLONE_TTS_MODEL }}；实时会话音色（下方）不受影响。
                      </span>
                    </div>
                    <p v-if="cloneStep" class="voice-clone__hint">{{ cloneStep }}</p>
                    <p v-if="cloneKeyWarning" class="voice-clone__warn" role="alert">⚠ {{ cloneKeyWarning }}</p>
                  </div>
                </section>
              </template>

              <AmInput
                v-if="isRealtimeDraft"
                v-model="draft.sessionVoice"
                label="实时会话音色（可选，模型原生语音时生效）"
                :placeholder="isQwenDraft ? '留空默认 Tina（不要填 CosyVoice 音色，如 longanyang 会被拒）' : '留空默认 alloy'"
              />

              <template v-if="isChatDraft">
                <div class="adv-note">
                  通用文本模型默认仅支持文字/图片对话；如需语音输入，可填写 Whisper 兼容转写地址（`/v1/audio/transcriptions`）：
                </div>
                <div class="two-col">
                  <AmInput v-model="draft.sttEndpointURL" label="语音转写地址（可选）" placeholder="https://api.openai.com/v1" />
                  <AmInput v-model="draft.sttModel" label="转写模型（可选）" placeholder="whisper-1" />
                </div>
              </template>

              <div v-if="draft.role" class="two-col">
                <AmInput v-model="draft.role.name" label="角色名（留空默认红莉栖）" placeholder="牧濑红莉栖" />
                <AmInput v-model="draft.role.userName" label="你的称呼（可选）" placeholder="冈部" />
              </div>

              <label v-if="draft.role" class="textarea-field">
                <span class="select-field__label">人设系统提示词覆盖（留空使用默认红莉栖人设）</span>
                <textarea
                  v-model="draft.role.systemPrompt"
                  class="textarea-field__control"
                  rows="3"
                  placeholder="留空即使用默认牧濑红莉栖人设…"
                />
              </label>

              <label v-if="isChatDraft" class="textarea-field">
                <span class="select-field__label">自定义 HTTP Headers（每行 Key: Value，如 OpenRouter）</span>
                <textarea
                  v-model="extraHeadersText"
                  class="textarea-field__control num"
                  rows="2"
                  placeholder="HTTP-Referer: https://amadeus.local"
                />
              </label>
            </div>

            <div
              v-if="freshTestResult"
              class="probe-banner probe-banner--editor"
              :class="freshTestResult.ok ? 'probe-banner--ok' : 'probe-banner--err'"
              :role="freshTestResult.ok ? 'status' : 'alert'"
            >
              <span>{{ freshTestResult.ok ? '✓' : '✕' }} {{ freshTestResult.message }}</span>
              <span v-if="freshTestResult.latencyMs > 0" class="num">{{ freshTestResult.latencyMs }}ms</span>
            </div>

            <!-- 底部操作条：sticky 贴住滚动容器底边，默认位置就能看到/点到
                 「保存并启用」；「收起」也放一个在这里，顶部标题旁那个在
                 滚下去以后不方便（复测「收起」多次点不中）。 -->
            <div class="editor__footer">
              <button
                type="button"
                class="editor__footer-close"
                :disabled="saving"
                @click="closeEditor()"
              >
                收起
              </button>
              <AmButton
                size="md"
                variant="outline"
                :disabled="testing || saving"
                @click="runTest()"
              >
                <span v-if="testing" class="btn__spinner" aria-hidden="true" />
                <Wifi v-else :size="13" aria-hidden="true" />
                {{ testing ? '测试中…' : '测试连接' }}
              </AmButton>
              <AmButton size="md" variant="ghost" :loading="saving" @click="onSave(false)">
                仅保存
              </AmButton>
              <AmButton size="md" variant="primary" :loading="saving" @click="onSave(true)">
                保存并启用
              </AmButton>
            </div>
          </div>
        </AmCard>

        <!-- 已保存方案列表 -->
        <AmSectionTitle>已保存的连接方案</AmSectionTitle>
        <div class="profile-grid">
          <AmCard
            v-for="p in profiles"
            :key="p.id"
            :variant="p.id === activeId ? 'emphasis' : 'base'"
            class="profile-card"
          >
            <div class="profile-card__head">
              <div class="profile-card__title">
                <component :is="kindIcon(p.kind)" :size="15" class="profile-card__icon" />
                <span>{{ p.name }}</span>
              </div>
              <AmBadge :tone="p.id === activeId ? 'solid' : 'neutral'">
                {{ p.id === activeId ? '当前使用' : providerKindLabel(p.kind) }}
              </AmBadge>
            </div>

            <div class="profile-card__meta num">
              <template v-if="p.isCloud">
                <Server :size="11" /> {{ p.managerURL || '默认云端' }}
              </template>
              <template v-else>
                <span>{{ p.model || '未设模型' }}</span>
                <span v-if="p.apiKeyMasked"> · {{ p.apiKeyMasked }}</span>
              </template>
            </div>

            <div class="profile-card__tags">
              <span class="tag">{{ p.supportsVoiceInput ? '语音输入' : '纯文字输入' }}</span>
              <span class="tag">{{ p.supportsTts ? ttsModeLabel(p.ttsMode, p.kind) : '关闭语音' }}</span>
              <span v-if="profileCloneState(p).inUse" class="tag tag--clone">
                {{ cloneDisplayName(p.voiceClone) }}
              </span>
              <span v-if="p.voiceCloneKeyMismatch" class="tag tag--warn">克隆音色可能不可用（已换 Key）</span>
              <span v-if="p.readOnly" class="tag">只读 config.json</span>
            </div>

            <div class="profile-card__actions">
              <AmButton
                v-if="p.id !== activeId"
                size="sm"
                variant="primary"
                :loading="activatingId === p.id"
                @click="onActivate(p.id)"
              >
                <Check :size="12" />
                启用
              </AmButton>
              <span v-else class="active-indicator">● 已激活</span>

              <div class="profile-card__tools">
                <button
                  v-if="!p.builtin && !p.readOnly"
                  type="button"
                  class="icon-act"
                  title="编辑"
                  aria-label="编辑"
                  @click="editProfile(p, false)"
                >
                  <Pencil :size="13" />
                </button>
                <button
                  v-if="!p.isCloud"
                  type="button"
                  class="icon-act"
                  title="复制为新方案"
                  aria-label="复制为新方案"
                  @click="editProfile(p, true)"
                >
                  <Copy :size="13" />
                </button>
                <button
                  v-if="!p.builtin && !p.readOnly"
                  type="button"
                  class="icon-act icon-act--danger"
                  title="删除"
                  aria-label="删除"
                  :data-profile-id="p.id"
                  @click="openDeleteConfirm(p, $event)"
                >
                  <Trash2 :size="13" />
                </button>
              </div>
            </div>
          </AmCard>
        </div>
      </template>
    </div>

    <AmNavDrawer />

    <AmDialog
      :open="pendingDelete !== null"
      danger
      :title="pendingDelete ? `删除「${pendingDelete.name}」？` : '删除连接方案'"
      :message="`将删除「${pendingDelete?.name ?? ''}」及其保存在钥匙串中的 API Key，无法恢复。`"
      confirm-text="删除方案"
      :loading="deleting"
      @confirm="confirmDelete"
      @cancel="closeDeleteConfirm"
    />
  </div>
</template>

<style scoped>
.card, .active-card, .editor-card { margin-bottom: 22px; }
/* 编辑器卡片不能被 AmCard 的 overflow:hidden 裁掉，底栏在 .page__body 滚动容器里
   sticky 贴底，默认滚动位置就能看到/点到「保存并启用」「收起」。
   这里给整个编辑器卡片放开裁剪（圆角由卡片自身背景保留）。 */
.editor-card { overflow: visible; }
.editor-card :deep(.card__body) { overflow: visible; }

/* 底栏 sticky 贴底（z-index: 4）悬浮在滚动内容之上：滚到/聚焦到视口底部的字段会被它盖住
   （复测「克隆我的音色」等按钮鼠标点不中、Tab 后焦点落在底栏下面）。给滚动容器一个等于
   底栏高度（65px + 阴影 + 余量）的滚动内边距，scrollIntoView / Tab 聚焦滚动都会把目标
   停在底栏上方，而不是滚进底栏下面。 */
.page__body { scroll-padding-bottom: 96px; }
/* DEF-08：编辑态下 sticky 底栏（bottom:0）贴的是 .page__body 的 padding 盒底边，
   而 page__body 底部还有 20px(移动)/28px(桌面) 内边距，于是底栏下方漏出约 32px 的
   滚动内容/页面底色。编辑态把底部内边距归零，让底栏与滚动区底边贴齐；
   滚动目标的避让由 scroll-padding-bottom 继续保证。 */
.page--editing .page__body { padding-bottom: 0; }

.active-card__top {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 12px;
}
.active-card__id { display: flex; align-items: center; gap: 12px; min-width: 0; }
.active-card__icon {
  display: grid;
  place-items: center;
  width: 38px;
  height: 38px;
  flex: 0 0 auto;
  border-radius: 50%;
  border: 1px solid var(--line-gold);
  background: rgba(255, 215, 0, 0.09);
  color: var(--gold);
}
.active-card__name { font-size: 16px; font-weight: 600; line-height: 1.3; color: var(--text-hi); }
.active-card__sub { font-size: 11.5px; line-height: 1.4; color: var(--text-2); word-break: break-all; margin-top: 3px; }

.active-card__caps {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 16px;
}
.cap-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 10px;
  border-radius: var(--r-badge);
  border: 1px solid rgba(3, 213, 183, 0.38);
  background: rgba(3, 213, 183, 0.08);
  font-size: 11px;
  line-height: 1.2;
  color: var(--teal);
}
.cap-chip--off {
  border-color: var(--line);
  background: rgba(255, 255, 255, 0.03);
  color: var(--text-2);
}
.active-card__actions { display: flex; flex-wrap: wrap; gap: 10px; }

.editor__head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
}
.editor__title { margin: 0; font-size: 15px; font-weight: 600; line-height: 1.3; color: var(--gold); }
.editor__sub { margin: 4px 0 0; font-size: 12px; line-height: 1.45; color: var(--text-2); }
.editor__close {
  flex: 0 0 auto;
  font-size: 12px;
  color: var(--text-2);
  padding: 6px 10px;
  border-radius: var(--r-badge);
  cursor: pointer;
  transition: color var(--t-fast) ease-out, background-color var(--t-fast) ease-out;
}
@media (hover: hover) {
  .editor__close:hover { color: var(--text-hi); background: rgba(255, 255, 255, 0.06); }
}

.protocol-picker {
  display: flex;
  flex-direction: column;
  gap: 10px;
  margin-bottom: 16px;
}

.preset-primary {
  display: flex;
  flex-direction: column;
  gap: 6px;
  width: 100%;
  padding: 13px 14px;
  text-align: left;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-card);
  background: rgba(255, 215, 0, 0.04);
  cursor: pointer;
  transition:
    border-color var(--t-fast) ease-out,
    background-color var(--t-fast) ease-out,
    transform var(--t-fast) ease-out;
}
@media (hover: hover) {
  .preset-primary:hover {
    border-color: var(--gold);
    background: rgba(255, 215, 0, 0.08);
  }
}
.preset-primary:active { transform: scale(0.99); }
.preset-primary--on {
  border-color: var(--gold);
  background: rgba(255, 215, 0, 0.11);
  box-shadow: inset 0 0 0 1px rgba(255, 215, 0, 0.22);
}
.preset-primary__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}
.preset-primary__title {
  display: flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
}
.preset-primary__name {
  font-size: 14px;
  font-weight: 600;
  line-height: 1.3;
  color: var(--text-hi);
}
.preset-primary__desc {
  font-size: 12px;
  line-height: 1.5;
  color: var(--text-2);
  text-wrap: pretty;
}

.other-protocols {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.other-protocols__toggle {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 7px 10px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: transparent;
  font-size: 11.5px;
  color: var(--text-2);
  cursor: pointer;
  transition:
    border-color var(--t-fast) ease-out,
    color var(--t-fast) ease-out,
    background-color var(--t-fast) ease-out;
}
@media (hover: hover) {
  .other-protocols__toggle:hover {
    border-color: var(--gold-dim);
    color: var(--text-hi);
    background: rgba(255, 255, 255, 0.03);
  }
}
.other-presets {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 10px;
}
@media (min-width: 640px) {
  .other-presets {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
.qwen-main-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 12px;
}
@media (min-width: 640px) {
  .qwen-main-row {
    grid-template-columns: minmax(0, 1.5fr) minmax(0, 1fr);
  }
}
.preset-tile {
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding: 10px 11px;
  text-align: left;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: rgba(255, 255, 255, 0.025);
  cursor: pointer;
  transition:
    border-color var(--t-fast) ease-out,
    background-color var(--t-fast) ease-out,
    transform var(--t-fast) ease-out;
}
@media (hover: hover) {
  .preset-tile:hover {
    border-color: var(--gold-dim);
    background: rgba(255, 215, 0, 0.05);
  }
}
.preset-tile:active { transform: scale(0.97); }
.preset-tile--on {
  border-color: var(--gold);
  background: rgba(255, 215, 0, 0.1);
  box-shadow: inset 0 0 0 1px rgba(255, 215, 0, 0.2);
}
.preset-tile__head {
  display: flex;
  align-items: center;
  gap: 6px;
}
.preset-tile__icon { color: var(--gold); flex: 0 0 auto; }
.preset-tile__name { font-size: 12.5px; font-weight: 600; line-height: 1.3; color: var(--text-hi); }
.preset-tile__desc { font-size: 11px; line-height: 1.45; color: var(--text-2); text-wrap: pretty; }

.editor__fields { display: flex; flex-direction: column; gap: 14px; }
.key-field { display: flex; flex-direction: column; gap: 5px; min-width: 0; }
.key-status {
  margin: 0;
  font-size: 11.5px;
  line-height: 1.45;
  color: var(--text-2);
  text-wrap: pretty;
}
.key-status--ready { color: var(--teal); }
.key-status--saved { color: var(--text-2); }
.key-status--hint { color: var(--gold-dim); }
.key-status--muted { color: var(--text-2); }

.key-guide {
  border: 1px solid var(--line-gold);
  border-radius: var(--r-card);
  background: rgba(255, 215, 0, 0.035);
  overflow: hidden;
}
.key-guide__toggle {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 12px;
  background: transparent;
  text-align: left;
  cursor: pointer;
  transition: background-color var(--t-fast) ease-out;
}
@media (hover: hover) {
  .key-guide__toggle:hover { background: rgba(255, 215, 0, 0.06); }
}
.key-guide__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.key-guide__icon { color: var(--gold); flex: 0 0 auto; }
.key-guide__title { font-size: 12.5px; font-weight: 600; color: var(--text-hi); }
.key-guide__toggle-right {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: 0 0 auto;
  color: var(--gold-dim);
  font-size: 11px;
}
.key-guide__body {
  padding: 0 12px 12px;
  display: flex;
  flex-direction: column;
  gap: 10px;
  border-top: 1px dashed var(--line);
}
.key-guide__steps {
  margin: 10px 0 0;
  padding-left: 18px;
  display: flex;
  flex-direction: column;
  gap: 5px;
  font-size: 12px;
  line-height: 1.55;
  color: var(--text);
}
.key-guide__actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.key-guide__url {
  font-size: 11px;
  color: var(--text-2);
  word-break: break-all;
  user-select: all;
}
.inline-btn {
  font-family: var(--font-mono);
  font-size: 10px;
  font-weight: 600;
  letter-spacing: 0.1em;
  color: var(--gold-dim);
  padding: 6px;
  margin: -6px -4px -6px 0;
  cursor: pointer;
  transition: color var(--t-fast) ease-out;
}
@media (hover: hover) {
  .inline-btn:hover { color: var(--gold); }
}

.model-row { display: flex; align-items: flex-end; gap: 8px; min-width: 0; }
.model-row__input { flex: 1; min-width: 0; }
.model-row__btn { flex: 0 0 auto; }

.model-picks { display: flex; flex-direction: column; gap: 8px; }
.model-picks__label { font-size: 11.5px; color: var(--text-2); }
.model-picks__list {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  max-height: 112px;
  overflow-y: auto;
  overscroll-behavior: contain;
}
.model-chip {
  padding: 5px 10px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  font-size: 11px;
  color: var(--text-2);
  cursor: pointer;
  transition: border-color var(--t-fast) ease-out, color var(--t-fast) ease-out, background-color var(--t-fast) ease-out;
}
@media (hover: hover) {
  .model-chip:hover { border-color: var(--gold-dim); color: var(--text); }
}
.model-chip--on { border-color: var(--gold); color: var(--gold); background: rgba(255, 215, 0, 0.1); }

.adv-toggle {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 12px;
  border: 1px dashed var(--line-gold);
  border-radius: var(--r-card);
  font-size: 12px;
  color: var(--text-2);
  cursor: pointer;
  transition: border-color var(--t-fast) ease-out, color var(--t-fast) ease-out, background-color var(--t-fast) ease-out;
}
@media (hover: hover) {
  .adv-toggle:hover {
    border-color: var(--gold);
    color: var(--text-hi);
    background: rgba(255, 215, 0, 0.04);
  }
}
.adv-box {
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding: 14px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: rgba(255, 255, 255, 0.02);
}
.adv-note { font-size: 12px; line-height: 1.6; color: var(--text-2); text-wrap: pretty; }

.two-col {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 12px;
}
@media (min-width: 640px) {
  .two-col {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
.two-col--align-end { align-items: end; }

.select-field, .textarea-field { display: flex; flex-direction: column; gap: 6px; min-width: 0; }
.select-field__label {
  font-family: var(--font-mono);
  font-size: 10.5px;
  font-weight: 500;
  letter-spacing: 0.08em;
  text-transform: uppercase;
  color: var(--text-2);
}
.select-field__control {
  height: var(--h-input);
  padding: 0 12px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: var(--surface);
  color: var(--text);
  font-size: 13px;
  color-scheme: dark;
  transition: border-color var(--t-fast) ease-out, box-shadow var(--t-fast) ease-out;
}
.textarea-field__control {
  padding: 10px 12px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: var(--surface);
  color: var(--text);
  font-family: inherit;
  font-size: 13px;
  line-height: 1.5;
  resize: vertical;
  transition: border-color var(--t-fast) ease-out, box-shadow var(--t-fast) ease-out;
}
.textarea-field__control:focus, .select-field__control:focus {
  outline: none;
  border-color: var(--gold);
  box-shadow: 0 0 0 3px rgba(255, 215, 0, 0.14);
}

.probe-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin-top: 10px;
  padding: 10px 12px;
  border-radius: var(--r-card);
  font-size: 12px;
  line-height: 1.45;
}
.probe-banner--top {
  position: sticky;
  top: 0;
  z-index: 3;
  margin: 0 0 14px;
  background-color: var(--bg-bar);
  box-shadow: 0 6px 18px rgba(0, 0, 0, 0.45);
}
.probe-banner--top.probe-banner--ok { background-color: #0b1f1c; }
.probe-banner--top.probe-banner--err { background-color: #241016; }
/* 编辑器内结果条：贴在按钮区上方，悬浮不挤走底部按钮（P1-2） */
.probe-banner--editor { margin-bottom: 4px; }
.probe-banner--ok {
  border: 1px solid rgba(3, 213, 183, 0.48);
  background: rgba(3, 213, 183, 0.09);
  color: var(--teal);
}
.probe-banner--err {
  border: 1px solid rgba(220, 20, 60, 0.5);
  background: rgba(220, 20, 60, 0.09);
  color: var(--crimson);
}
.probe-banner__close {
  flex: none;
  display: grid;
  place-items: center;
  width: 22px;
  height: 22px;
  margin: -2px -4px -2px 0;
  border-radius: 50%;
  color: inherit;
  opacity: 0.7;
  cursor: pointer;
}
.probe-banner__close:hover { opacity: 1; }
.btn__spinner {
  width: 12px;
  height: 12px;
  flex: none;
  border: 1.5px solid currentColor;
  border-top-color: transparent;
  border-radius: 50%;
  animation: btn-spin 0.7s linear infinite;
}
@keyframes btn-spin {
  to { transform: rotate(360deg); }
}

.editor__footer {
  position: sticky;
  bottom: 0;
  z-index: 4;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: 10px;
  /* 贴底悬浮在滚动区：底色与卡片同色，外扩边距让按钮区满宽贴住卡片底部 */
  margin: 4px -14px -14px;
  padding: 10px 14px calc(10px + env(safe-area-inset-bottom, 0px));
  border-top: 1px solid var(--line);
  border-radius: 0 0 var(--r-card) var(--r-card);
  background: var(--surface-card);
  box-shadow: 0 -10px 18px rgba(0, 0, 0, 0.45);
}
.editor__footer-close {
  margin-right: auto;
  padding: 8px 12px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  font-size: 12px;
  color: var(--text-2);
  cursor: pointer;
  transition: color var(--t-fast) ease-out, border-color var(--t-fast) ease-out;
}
@media (hover: hover) {
  .editor__footer-close:hover { color: var(--text-hi); border-color: var(--gold-dim); }
}

.profile-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 12px;
}
@media (min-width: 780px) {
  .profile-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 16px;
  }
}

.profile-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 6px;
}
.profile-card__title {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  font-size: 14.5px;
  font-weight: 600;
  color: var(--text-hi);
}
.profile-card__icon { color: var(--gold); flex: 0 0 auto; }
.profile-card__meta {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: 11.5px;
  color: var(--text-2);
  margin-bottom: 10px;
  word-break: break-all;
}
.profile-card__tags { display: flex; flex-wrap: wrap; gap: 6px; margin-bottom: 14px; }
.tag {
  padding: 3px 8px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  font-size: 11px;
  color: var(--text-2);
}
.profile-card__actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}
.active-indicator {
  font-family: var(--font-mono);
  font-size: 11px;
  font-weight: 500;
  letter-spacing: 0.08em;
  color: var(--teal);
}
.profile-card__tools { display: flex; align-items: center; gap: 8px; }
.icon-act {
  display: grid;
  place-items: center;
  width: 34px;
  height: 34px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  color: var(--text-2);
  cursor: pointer;
  transition:
    border-color var(--t-fast) ease-out,
    color var(--t-fast) ease-out,
    background-color var(--t-fast) ease-out,
    transform var(--t-fast) ease-out;
}
@media (hover: hover) {
  .icon-act:hover {
    border-color: var(--gold-dim);
    color: var(--gold);
    background: rgba(255, 215, 0, 0.06);
  }
  .icon-act--danger:hover {
    border-color: var(--crimson);
    color: var(--crimson);
    background: rgba(220, 20, 60, 0.08);
  }
}
.icon-act:active { transform: scale(0.94); }

/* ---- 千问「克隆我的音色」 ---- */
.voice-clone {
  margin: 14px 0 4px;
  padding: 14px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-card);
  background: rgba(255, 215, 0, 0.035);
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.voice-clone__head { display: flex; align-items: flex-start; justify-content: space-between; gap: 10px; }
.voice-clone__title { font-size: 13px; font-weight: 600; color: var(--text-hi); }
.voice-clone__sub { font-size: 11.5px; line-height: 1.5; color: var(--text-2); margin-top: 3px; }
.voice-clone__badge {
  flex: 0 0 auto;
  padding: 3px 9px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-badge);
  font-size: 11.5px;
  color: var(--gold);
  white-space: nowrap;
}
.voice-clone__status {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border-radius: var(--r-card);
  border: 1px solid var(--line);
  font-size: 12px;
  line-height: 1.45;
  color: var(--text-1);
  word-break: break-all;
}
.voice-clone__status--processing { border-color: var(--line-gold); color: var(--gold); }
.voice-clone__status--ready { border-color: var(--line-gold); color: var(--gold); }
.voice-clone__status--failed { border-color: var(--crimson); color: var(--crimson); }
.voice-clone__status-text { flex: 1 1 auto; min-width: 0; }
.voice-clone__progress { flex: 0 0 auto; font-size: 11.5px; color: var(--text-2); }
.voice-clone__actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.voice-clone__using { display: inline-flex; align-items: baseline; gap: 8px; font-size: 12.5px; color: var(--gold); }
.voice-clone__using--idle { color: var(--text-2); }
.voice-clone__voiceid { font-size: 11px; color: var(--text-2); word-break: break-all; }
.voice-clone__form { display: flex; flex-direction: column; gap: 10px; }
.voice-clone__row { display: flex; align-items: flex-end; gap: 10px; flex-wrap: wrap; }
.voice-clone__row > :first-child { flex: 1 1 220px; min-width: 0; }
.voice-clone__region { flex: 0 0 150px; }
.voice-clone__row--go { align-items: center; }
.voice-clone__row--go > :first-child { flex: 0 0 auto; }
.voice-clone__audio { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.voice-clone__file { position: absolute; width: 1px; height: 1px; opacity: 0; pointer-events: none; }
.voice-clone__fileinfo { font-size: 11.5px; color: var(--text-2); word-break: break-all; }
.voice-clone__hint { font-size: 11.5px; line-height: 1.5; color: var(--text-2); margin: 0; }
.voice-clone__warn {
  margin: 0;
  padding: 7px 10px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-card);
  font-size: 12px;
  line-height: 1.45;
  color: var(--gold);
}
.tag--clone { border-color: var(--line-gold); color: var(--gold); }
.tag--warn { border-color: var(--crimson); color: var(--crimson); }

/* ---- 内置 Amadeus 牧濑红莉栖克隆音色 ---- */
.kurisu-quick {
  padding: 12px 14px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-card);
  background: rgba(255, 215, 0, 0.045);
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.kurisu-quick__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}
.kurisu-quick__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.kurisu-quick__icon { color: var(--gold); flex: 0 0 auto; }
.kurisu-quick__title { font-size: 13px; font-weight: 600; color: var(--text-hi); }
.kurisu-quick__desc { margin: 0; font-size: 11.5px; line-height: 1.5; color: var(--text-2); text-wrap: pretty; }
.kurisu-quick__actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }

.voice-clone__builtin {
  padding: 11px 12px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-card);
  background: rgba(255, 215, 0, 0.06);
  display: flex;
  flex-direction: column;
  gap: 7px;
}
.voice-clone__builtin-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.voice-clone__builtin-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12.5px;
  font-weight: 600;
  color: var(--text-hi);
}
.voice-clone__builtin-meta { font-size: 11px; color: var(--gold); }
.voice-clone__builtin-quote {
  margin: 0;
  font-size: 11.5px;
  line-height: 1.45;
  color: var(--text-2);
}
.voice-clone__builtin-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.voice-clone__divider {
  font-size: 11px;
  color: var(--text-2);
  padding-top: 2px;
  border-top: 1px dashed var(--line);
}
</style>
