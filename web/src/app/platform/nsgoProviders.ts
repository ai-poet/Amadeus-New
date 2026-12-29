import { reactive } from 'vue';
import {
  isNsgoHost,
  nsgoNative,
  nsgoSystemFetch,
  onNsgoEvent,
} from './nsgo';
import {
  clearAuthStorage,
  clearDeviceSessionStorage,
  getStorage,
  getStorageJson,
  removeStorage,
  setStorage,
  setStorageJson,
} from './storage';
import type { UserInfo } from '@/app/types/domain';

export type ProviderKind =
  | 'cloud_official'
  | 'realtime_qwen'
  | 'realtime_openai'
  | 'chat_openai';

export type TTSMode = 'native' | 'qwen_tts' | 'openai_tts' | 'off';

export interface ProviderRole {
  name?: string;
  systemPrompt?: string;
  userName?: string;
  userPersona?: string;
}

export interface ProviderProfileView {
  id: string;
  name: string;
  kind: ProviderKind;
  managerURL?: string;
  wsURL?: string;
  endpointURL?: string;
  model?: string;
  dialect?: string;
  hasApiKey: boolean;
  apiKeyMasked?: string;
  ttsMode?: TTSMode;
  ttsEndpointURL?: string;
  ttsModel?: string;
  ttsVoice?: string;
  /** 实时会话自身的音色（session.update 的 voice），与外部 TTS 的 ttsVoice 无关。 */
  sessionVoice?: string;
  /** 「换回默认音色」后实际会用到的 TTS 模型（克隆音色会自动配 qwen-audio-3.1-tts-plus）。 */
  ttsEffectiveModel?: string;
  /** 该方案用自己千问 key 克隆的音色（只存本机 ~/.amadeus/providers.json，按账号/key 隔离）。 */
  voiceClone?: VoiceCloneInfo | null;
  /** 克隆（voice-enrollment）接口使用的区域：beijing（默认）| singapore。 */
  voiceCloneRegion?: string;
  /** 当前保存的 key 与克隆时的 key 不同 → 克隆音色可能不可用。 */
  voiceCloneKeyMismatch?: boolean;
  hasTtsApiKey: boolean;
  ttsApiKeyMasked?: string;
  sttModel?: string;
  sttEndpointURL?: string;
  hasSttApiKey: boolean;
  translateTo?: string;
  languageHints?: string[];
  role?: ProviderRole;
  extraHeaders?: Record<string, string>;
  builtin?: boolean;
  readOnly?: boolean;
  isCloud: boolean;
  supportsVoiceInput: boolean;
  supportsTts: boolean;
}

export interface VoiceCloneInfo {
  voiceId: string;
  name: string;
  targetModel?: string;
  region?: string;
  keyFingerprint?: string;
  createdAt?: string;
  previousVoice?: string;
  previousModel?: string;
  previousTtsMode?: TTSMode | string;
  /** 克隆任务 id（草稿克隆时记住；「删除克隆音色」优先用它定位上游任务）。 */
  jobId?: string;
  /** 克隆源：draft = 未保存方案克隆（还没写进本机方案）。 */
  source?: 'draft' | 'profile' | string;
  /** 参考音频文件名（草稿删除时任务已过期，用它在千问账号里按音色前缀找回上游音色）。 */
  audioFilename?: string;
}

/** DashScope 克隆音色默认的 TTS 模型（克隆音色必须配它）。 */
export const QWEN_CLONE_TTS_MODEL = 'qwen-audio-3.1-tts-plus';

/** 内置 Amadeus 牧濑红莉栖参考音频预设 ID。 */
export const BUILTIN_AMADEUS_KURISU_PRESET_ID = 'amadeus-kurisu';

/** 客户端内置的参考音频预设元数据（用于自定义 Qwen TTS 一键克隆）。 */
export interface BuiltinVoiceClonePreset {
  id: string;
  name: string;
  voicePrefix: string;
  description: string;
  filename: string;
  mime: string;
  durationSeconds: number;
  sizeBytes: number;
  languageHints: string[];
  sampleText?: string;
  audioUrl: string;
}

/** 默认内置的 Amadeus 牧濑红莉栖参考音色元数据（接口未返回前的兜底展示）。 */
export const DEFAULT_BUILTIN_VOICE_CLONE_PRESET: BuiltinVoiceClonePreset = {
  id: BUILTIN_AMADEUS_KURISU_PRESET_ID,
  name: 'Amadeus 牧濑红莉栖',
  voicePrefix: 'kurisu',
  description: '内置 Amadeus 牧濑红莉栖日语原声参考音频，可直接用你的千问 API Key 一键克隆',
  filename: 'amadeus_kurisu.wav',
  mime: 'audio/wav',
  durationSeconds: 9.04,
  sizeBytes: 433964,
  languageHints: ['ja'],
  sampleText: '私はアマデウス、牧瀬紅莉栖の記憶を持つ人工知能よ。もしもし、岡部？今どこにいるの？',
  audioUrl: `/api/system/voice-clone/presets/${BUILTIN_AMADEUS_KURISU_PRESET_ID}/audio`,
};

/** 克隆音色 voice_id 的前缀（voice-enrollment 返回 qwen-audio-... 开头）。 */
export function isClonedQwenVoice(voice: string | undefined | null): boolean {
  return /^qwen-audio-/i.test((voice || '').trim());
}

export interface ProviderPreset {
  id: string;
  name: string;
  description: string;
  kind: ProviderKind;
  managerURL?: string;
  wsURL?: string;
  endpointURL?: string;
  model?: string;
  dialect?: string;
  ttsMode?: TTSMode;
  ttsEndpointURL?: string;
  ttsModel?: string;
  ttsVoice?: string;
  needsApiKey: boolean;
}

export interface ProviderDraft {
  id?: string;
  name: string;
  kind: ProviderKind;
  managerURL?: string;
  wsURL?: string;
  endpointURL?: string;
  model?: string;
  dialect?: string;
  apiKey?: string;
  clearApiKey?: boolean;
  ttsMode?: TTSMode;
  ttsEndpointURL?: string;
  ttsModel?: string;
  ttsVoice?: string;
  sessionVoice?: string;
  voiceClone?: VoiceCloneInfo | null;
  voiceCloneRegion?: string;
  ttsApiKey?: string;
  clearTtsApiKey?: boolean;
  sttModel?: string;
  sttEndpointURL?: string;
  sttApiKey?: string;
  clearSttApiKey?: boolean;
  translateTo?: string;
  languageHints?: string[];
  role?: ProviderRole;
  extraHeaders?: Record<string, string>;
  activate?: boolean;
  /** 编辑器里被测试并遭 401/403 拒绝的那把密钥指纹（R-03 保存前拦截）。 */
  expectedKeyHash?: string;
}

export interface ProviderTestResult {
  ok: boolean;
  latencyMs: number;
  message: string;
  statusCode?: number;
  version?: string;
  models?: string[];
  /** 实际用于探测的 API Key 指纹（非明文）；用于判断草稿是否还是被拒的那把。 */
  keyHash?: string;
}

export interface BackendChangedPayload {
  mode: 'cloud' | 'local' | string;
  profileId: string;
  profileName: string;
  kind: ProviderKind | string;
  supportsVoiceInput: boolean;
  supportsTts: boolean;
  ttsMode?: TTSMode | string;
  autoLogin: boolean;
}

export interface ProvidersListData {
  activeId: string;
  activeMode: 'cloud' | 'local' | string;
  activeProfile?: ProviderProfileView | null;
  profiles: ProviderProfileView[];
  presets: ProviderPreset[];
}

export interface SaveProviderResponse {
  profile: ProviderProfileView;
  activeId: string;
  activeMode: string;
  activeProfile?: ProviderProfileView | null;
  profiles: ProviderProfileView[];
  backend?: BackendChangedPayload | null;
}

export interface ActivateProviderResponse {
  activeId: string;
  activeMode: string;
  activeProfile?: ProviderProfileView | null;
  profiles: ProviderProfileView[];
  backend?: BackendChangedPayload | null;
}

export interface ActiveBackendState {
  mode: 'cloud' | 'local' | string;
  profileId: string;
  profileName: string;
  kind: ProviderKind | string;
  supportsVoiceInput: boolean;
  supportsTts: boolean;
  ttsMode: TTSMode | string;
}

function initialBackendState(): ActiveBackendState {
  const info = nsgoNative()?.info;
  return {
    mode: info?.backendMode || 'cloud',
    profileId: info?.profileId || '',
    profileName: info?.profileName || (info?.backendMode === 'local' ? '本地模型' : '赛灵云端'),
    kind: info?.providerKind || (info?.backendMode === 'local' ? 'realtime_qwen' : 'cloud_official'),
    supportsVoiceInput: info?.supportsVoiceInput !== false,
    supportsTts: info?.supportsTts !== false,
    ttsMode: info?.ttsMode || '',
  };
}

/** Reactive active-provider state shared across StageView, SettingsView, AmDesktopRail, and ProvidersView. */
export const activeBackendState = reactive<ActiveBackendState>(initialBackendState());

export function syncActiveBackendState(patch: Partial<ActiveBackendState>): void {
  if (patch.mode !== undefined) activeBackendState.mode = patch.mode;
  if (patch.profileId !== undefined) activeBackendState.profileId = patch.profileId;
  if (patch.profileName !== undefined) activeBackendState.profileName = patch.profileName;
  if (patch.kind !== undefined) activeBackendState.kind = patch.kind;
  if (patch.supportsVoiceInput !== undefined) activeBackendState.supportsVoiceInput = patch.supportsVoiceInput;
  if (patch.supportsTts !== undefined) activeBackendState.supportsTts = patch.supportsTts;
  if (patch.ttsMode !== undefined) activeBackendState.ttsMode = patch.ttsMode;
}

export function providerKindLabel(kind: ProviderKind | string): string {
  switch (kind) {
    case 'cloud_official':
      return '官方云端';
    case 'realtime_qwen':
      return '千问（Qwen）';
    case 'realtime_openai':
      return 'OpenAI 实时语音';
    case 'chat_openai':
      return '通用文本模型';
    default:
      return kind || '未知协议';
  }
}

export function ttsModeLabel(mode: TTSMode | string | undefined, kind?: ProviderKind | string): string {
  if (kind === 'cloud_official') {
    return '云端语音合成';
  }
  switch (mode) {
    case 'native':
      return '模型原生语音';
    case 'qwen_tts':
      return 'Qwen CosyVoice';
    case 'openai_tts':
      return 'OpenAI 兼容 TTS';
    case 'off':
      return '纯文字（关闭语音）';
    default:
      return '默认';
  }
}

export async function listProviders(): Promise<ProvidersListData> {
  const data = await nsgoSystemFetch<ProvidersListData>('GET', '/api/system/providers');
  if (data.activeProfile) {
    syncActiveBackendState({
      mode: data.activeMode,
      profileId: data.activeProfile.id,
      profileName: data.activeProfile.name,
      kind: data.activeProfile.kind,
      supportsVoiceInput: data.activeProfile.supportsVoiceInput,
      supportsTts: data.activeProfile.supportsTts,
      ttsMode: data.activeProfile.ttsMode || '',
    });
  }
  return data;
}

export async function saveProvider(draft: ProviderDraft): Promise<SaveProviderResponse> {
  const res = await nsgoSystemFetch<SaveProviderResponse>('PUT', '/api/system/providers', draft);
  if (res.backend) {
    syncActiveBackendState({
      mode: res.backend.mode,
      profileId: res.backend.profileId,
      profileName: res.backend.profileName,
      kind: res.backend.kind,
      supportsVoiceInput: res.backend.supportsVoiceInput,
      supportsTts: res.backend.supportsTts,
      ttsMode: res.backend.ttsMode || '',
    });
  }
  return res;
}

export async function deleteProvider(id: string): Promise<ProvidersListData> {
  return nsgoSystemFetch<ProvidersListData>(
    'DELETE',
    `/api/system/providers/${encodeURIComponent(id)}`,
  );
}

export async function activateProvider(id: string): Promise<ActivateProviderResponse> {
  const res = await nsgoSystemFetch<ActivateProviderResponse>(
    'POST',
    '/api/system/providers/activate',
    { id },
  );
  if (res.backend) {
    syncActiveBackendState({
      mode: res.backend.mode,
      profileId: res.backend.profileId,
      profileName: res.backend.profileName,
      kind: res.backend.kind,
      supportsVoiceInput: res.backend.supportsVoiceInput,
      supportsTts: res.backend.supportsTts,
      ttsMode: res.backend.ttsMode || '',
    });
  }
  return res;
}

export async function testProvider(draft: ProviderDraft): Promise<ProviderTestResult> {
  return nsgoSystemFetch<ProviderTestResult>('POST', '/api/system/providers/test', draft);
}

// ---------------------------------------------------------------- Qwen TTS voice clone (BYOK)

export type VoiceCloneStatus = 'processing' | 'ready' | 'failed';

export interface VoiceCloneJob {
  id: string;
  profileId: string;
  name: string;
  voiceId: string;
  status: VoiceCloneStatus | string;
  error?: string;
  reason?: string;
  region?: string;
  targetModel?: string;
  /** 是否已写入方案（providers.json）。未保存的草稿为 false，保存后由编辑器写入 voiceClone。 */
  applied: boolean;
  createdAt: string;
}

export interface StartVoiceCloneInput {
  profileId?: string;
  /** 草稿方案（还没保存时）：带 apiKey/ttsApiKey/voiceCloneRegion 等。 */
  profile?: ProviderDraft;
  name?: string;
  /** 客户端内置参考音频预设 ID（如 amadeus-kurisu）；传它时无需再传 audioBase64。 */
  builtinPreset?: string;
  audioBase64?: string;
  filename?: string;
  mime?: string;
  languageHints?: string[];
  /** 克隆源（draft | profile）；服务端据此决定写不写回方案、以及删除时用哪把 key。 */
  source?: 'draft' | 'profile' | string;
}

/** GET /api/system/voice-clone/presets — 读取内置参考音色预设（如 Amadeus 牧濑红莉栖）。 */
export async function listVoiceClonePresets(): Promise<BuiltinVoiceClonePreset[]> {
  return nsgoSystemFetch<BuiltinVoiceClonePreset[]>('GET', '/api/system/voice-clone/presets');
}

/** POST /api/system/voice-clone — 用方案自己的千问 key 调 DashScope create_voice，后台轮询到 OK 后写回方案。 */
export async function startVoiceClone(input: StartVoiceCloneInput): Promise<VoiceCloneJob> {
  return nsgoSystemFetch<VoiceCloneJob>('POST', '/api/system/voice-clone', input);
}

/** GET /api/system/voice-clone/{id} — 查克隆任务状态（processing / ready / failed）。 */
export async function getVoiceClone(id: string): Promise<VoiceCloneJob> {
  return nsgoSystemFetch<VoiceCloneJob>('GET', `/api/system/voice-clone/${encodeURIComponent(id)}`);
}

export interface DeleteVoiceCloneTarget {
  /** 已保存方案 id；草稿（未保存方案）克隆时为空，此时服务端按草稿任务里的 key 删上游音色。 */
  profileId?: string;
  voiceId?: string;
  /** 草稿克隆用：界面里填的千问 key（服务端只在找不到草稿任务时用它兜底）。 */
  apiKey?: string;
  ttsApiKey?: string;
  region?: string;
  /** 参考音频文件名（任务已过期时，服务端按音色前缀在千问账号里找回上游音色）。 */
  filename?: string;
}

export interface DeleteVoiceCloneResult {
  deleted: string;
  /** draft = 草稿克隆（未写进本机方案），upstream = 已调千问 delete_voice。 */
  source?: 'draft' | 'profile' | string;
  profile?: ProviderProfileView | null;
  profiles?: ProviderProfileView[];
}

/** POST /api/system/voice-clone/{id}/delete — 调 DashScope delete_voice 并换回原音色。 */
export async function deleteVoiceClone(
  jobId: string,
  target: DeleteVoiceCloneTarget,
): Promise<DeleteVoiceCloneResult> {
  return nsgoSystemFetch('POST', `/api/system/voice-clone/${encodeURIComponent(jobId)}/delete`, target);
}

/** 换回默认音色（保留记住的克隆音色，可再次切回，不需要重新克隆）。 */
export async function switchBackVoiceClone(profileId: string): Promise<VoiceCloneProfileResult> {
  return nsgoSystemFetch<VoiceCloneProfileResult>('POST', '/api/system/voice-clone/switch-back', { profileId });
}

/** 仅忘记本机记住的克隆音色（不调千问删除）。 */
export async function forgetVoiceClone(profileId: string): Promise<VoiceCloneProfileResult> {
  return nsgoSystemFetch<VoiceCloneProfileResult>('POST', '/api/system/voice-clone/forget', { profileId });
}

export interface VoiceCloneProfileResult {
  /** switch-back / forget 返回方案视图；草稿删除（未保存方案）没有 profile，为 null。 */
  profile?: ProviderProfileView | null;
  profiles?: ProviderProfileView[];
  /** delete 返回：被删掉的上游音色 id（草稿删除时任务过期/找不到上游音色为空）。 */
  deleted?: string;
  /** delete 返回：draft = 草稿克隆（未写进本机方案）。 */
  source?: 'draft' | 'profile' | string;
}

export interface VoiceClonePollOptions {
  /** 轮询间隔（毫秒），默认 1500。 */
  intervalMs?: number;
  /** 最长轮询时间（毫秒），默认 200000（服务端 3 分钟超时 + 余量）。 */
  timeoutMs?: number;
  signal?: AbortSignal;
}

/**
 * 轮询 GET /api/system/voice-clone/{id} 直到 ready / failed（或超时）。
 * 返回最后一次任务快照；超时抛 Error。
 */
export async function pollVoiceCloneJob(
  id: string,
  opts: VoiceClonePollOptions = {},
): Promise<VoiceCloneJob> {
  const intervalMs = opts.intervalMs ?? 1500;
  const deadline = Date.now() + (opts.timeoutMs ?? 200_000);
  let last: VoiceCloneJob | null = null;
  let consecutiveErrors = 0;
  for (;;) {
    if (opts.signal?.aborted) {
      throw new Error('已取消克隆');
    }
    try {
      last = await getVoiceClone(id);
      consecutiveErrors = 0;
      if (last.status === 'ready' || last.status === 'failed') {
        return last;
      }
    } catch (e) {
      consecutiveErrors++;
      // 任务不存在/过期（404）或连续网络错误：直接放弃，让界面显示失败。
      if (consecutiveErrors >= 3 || (e as { status?: number })?.status === 404) {
        throw e instanceof Error ? e : new Error('查询克隆任务失败');
      }
    }
    if (Date.now() + intervalMs > deadline) {
      throw new Error('克隆超时：等待超过 3 分钟仍未就绪');
    }
    await new Promise<void>((resolve) => setTimeout(resolve, intervalMs));
  }
}

/** 读文件为 data:<mime>;base64,<b64>（不经服务端，直接作为 audioBase64 传给克隆接口）。 */
export function fileToAudioDataUri(file: Blob, mime?: string): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onerror = () => reject(new Error('读取音频文件失败'));
    reader.onload = () => {
      const res = String(reader.result || '');
      if (!res) {
        reject(new Error('读取音频文件失败'));
        return;
      }
      const type = (mime || file.type || 'audio/wav').split(';')[0] || 'audio/wav';
      resolve(res.startsWith('data:') ? res : `data:${type};base64,${res}`);
    };
    reader.readAsDataURL(file);
  });
}

/** 克隆参考音频大小上限（10MB，与服务端/DashScope 限制一致）。 */
export const VOICE_CLONE_MAX_BYTES = 10 * 1024 * 1024;

/** 千问克隆音色接口使用的区域（beijing 默认 / singapore）。 */
export type VoiceCloneRegion = 'beijing' | 'singapore';

export function cloneRegionOf(profile: { voiceCloneRegion?: string } | null | undefined): VoiceCloneRegion {
  return (profile?.voiceCloneRegion || '').toLowerCase() === 'singapore' ? 'singapore' : 'beijing';
}

export function onBackendChanged(handler: (ev: BackendChangedPayload) => void): () => void {
  if (!isNsgoHost()) return () => {};
  return onNsgoEvent<BackendChangedPayload>('backend.changed', (ev) => {
    if (!ev || typeof ev !== 'object') return;
    syncActiveBackendState({
      mode: ev.mode,
      profileId: ev.profileId,
      profileName: ev.profileName,
      kind: ev.kind,
      supportsVoiceInput: ev.supportsVoiceInput,
      supportsTts: ev.supportsTts,
      ttsMode: ev.ttsMode || '',
    });
    handler(ev);
  });
}

// ---------------------------------------------------------------- Cloud / Local credential isolation

const CLOUD_AUTH_SNAPSHOT_KEY = 'amadeus.cloudAuthSnapshot.v1';

interface CloudAuthSnapshot {
  token: string;
  expireAt: number;
  userId: string;
  user: UserInfo | null;
}

export interface AuthStoreLike {
  token: string;
  expireAt: number;
  userId: string;
  user: UserInfo | null;
  $patch?: (partial: Partial<CloudAuthSnapshot>) => void;
  logout: () => void;
}

/**
 * Isolates cloud login tokens from the local stub session during zero-restart
 * Provider hot-switching:
 * - Switching Cloud -> Local preserves any valid cloud session in storage and
 *   activates the local stub user immediately.
 * - Switching Local -> Cloud clears the local stub and restores the previously
 *   saved cloud session (if still unexpired), otherwise returns `needsCloudLogin: true`.
 */
export function reconcileAuthForBackendSwitch(
  targetMode: 'cloud' | 'local' | string,
  auth: AuthStoreLike,
): { needsCloudLogin: boolean } {
  if (targetMode === 'local') {
    // Snapshot existing non-local cloud credentials before overwriting.
    const curToken = auth.token || getStorage('token') || '';
    if (curToken && curToken !== 'local' && (auth.expireAt === 0 || auth.expireAt > Date.now())) {
      const snap: CloudAuthSnapshot = {
        token: curToken,
        expireAt: auth.expireAt,
        userId: auth.userId || getStorage('userId') || '',
        user: auth.user ?? getStorageJson<UserInfo | null>('userInfo', null),
      };
      void setStorageJson(CLOUD_AUTH_SNAPSHOT_KEY, snap);
    }

    const localUser: UserInfo = {
      id: 'local',
      username: 'local',
      nickname: '本地用户',
      email: 'local@amadeus.local',
      avatar: null,
      birthday: null,
      bio: null,
      status: 1,
    };
    clearDeviceSessionStorage();
    auth.token = 'local';
    auth.expireAt = 0;
    auth.userId = 'local';
    auth.user = localUser;
    void setStorage('token', 'local');
    void setStorage('tokenExpireAt', '0');
    void setStorage('userId', 'local');
    void setStorageJson('userInfo', localUser);
    void setStorage('lastUsedAgentId', 'local');
    void setStorage('lastUsedDeviceId', 'local-device');
    return { needsCloudLogin: false };
  }

  // Switching to cloud mode: never send the local stub token to a cloud API.
  const curToken = auth.token || getStorage('token') || '';
  if (curToken && curToken !== 'local' && (auth.expireAt === 0 || auth.expireAt > Date.now())) {
    clearDeviceSessionStorage();
    return { needsCloudLogin: false };
  }

  const snap = getStorageJson<CloudAuthSnapshot | null>(CLOUD_AUTH_SNAPSHOT_KEY, null);
  clearAuthStorage();
  if (snap && snap.token && snap.token !== 'local' && (snap.expireAt === 0 || snap.expireAt > Date.now())) {
    auth.token = snap.token;
    auth.expireAt = snap.expireAt;
    auth.userId = snap.userId;
    auth.user = snap.user;
    void setStorage('token', snap.token);
    void setStorage('tokenExpireAt', String(snap.expireAt));
    void setStorage('userId', snap.userId);
    if (snap.user) void setStorageJson('userInfo', snap.user);
    return { needsCloudLogin: false };
  }

  removeStorage(CLOUD_AUTH_SNAPSHOT_KEY);
  auth.logout();
  return { needsCloudLogin: true };
}
