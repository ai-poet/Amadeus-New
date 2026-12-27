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
