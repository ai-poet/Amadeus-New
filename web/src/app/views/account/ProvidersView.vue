<script setup lang="ts">
import {
  Check,
  ChevronDown,
  ChevronUp,
  Cloud,
  Copy,
  Cpu,
  KeyRound,
  Mic,
  MicOff,
  Pencil,
  Plus,
  RefreshCw,
  Server,
  Trash2,
  Volume2,
  VolumeX,
  Wifi,
} from 'lucide-vue-next';
import { computed, onMounted, ref } from 'vue';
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
import { toast } from '@/app/platform/feedback';
import { isNsgoHost } from '@/app/platform/nsgo';
import {
  activateProvider,
  deleteProvider,
  listProviders,
  providerKindLabel,
  reconcileAuthForBackendSwitch,
  saveProvider,
  testProvider,
  ttsModeLabel,
  type ProviderDraft,
  type ProviderKind,
  type ProviderPreset,
  type ProviderProfileView,
  type ProviderTestResult,
  type TTSMode,
} from '@/app/platform/nsgoProviders';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmChatStore } from '@/app/stores/chat';
import { useAmDeviceStore } from '@/app/stores/device';

const router = useRouter();
const auth = useAmAuthStore();
const chat = useAmChatStore();
const device = useAmDeviceStore();

const supported = isNsgoHost();
const loading = ref(false);
const activeId = ref('');
const activeMode = ref('');
const profiles = ref<ProviderProfileView[]>([]);
const presets = ref<ProviderPreset[]>([]);
const activatingId = ref('');

// Editor state
const editing = ref(false);
const editingExisting = ref(false);
const showAdvanced = ref(false);
const saving = ref(false);
const testing = ref(false);
const testResult = ref<ProviderTestResult | null>(null);
const fetchedModels = ref<string[]>([]);
const showApiKey = ref(false);
const showTtsApiKey = ref(false);
const extraHeadersText = ref('');

const draft = ref<ProviderDraft>({
  name: '',
  kind: 'chat_openai',
  endpointURL: 'https://api.deepseek.com/v1',
  model: 'deepseek-chat',
  ttsMode: 'off',
});

const editingMaskHint = ref('');
const editingTtsMaskHint = ref('');
const pendingDelete = ref<ProviderProfileView | null>(null);
const deleting = ref(false);

const activeProfile = computed(
  () => profiles.value.find((p) => p.id === activeId.value) ?? null,
);

const isCloudDraft = computed(
  () => draft.value.kind === 'cloud_official' || draft.value.kind === 'cloud_custom',
);
const isRealtimeDraft = computed(
  () => draft.value.kind === 'realtime_qwen' || draft.value.kind === 'realtime_openai',
);
const isChatDraft = computed(() => draft.value.kind === 'chat_openai');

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
    const data = await listProviders();
    activeId.value = data.activeId;
    activeMode.value = data.activeMode;
    profiles.value = data.profiles;
    presets.value = data.presets;
  } catch (e) {
    toast(e instanceof Error ? e.message : '读取连接方案失败', 'error');
  } finally {
    loading.value = false;
  }
}

onMounted(() => {
  void load();
});

function startNew(preset?: ProviderPreset) {
  editingExisting.value = false;
  editingMaskHint.value = '';
  editingTtsMaskHint.value = '';
  testResult.value = null;
  fetchedModels.value = [];
  showAdvanced.value = false;
  showApiKey.value = false;
  showTtsApiKey.value = false;
  extraHeadersText.value = '';

  const p = preset ?? presets.value.find((x) => x.kind === 'chat_openai') ?? presets.value[0];
  if (p) {
    draft.value = {
      name: p.kind === 'cloud_official' ? '赛灵云端副本' : p.name,
      kind: p.kind === 'cloud_official' ? 'cloud_custom' : p.kind,
      managerURL: p.managerURL || '',
      wsURL: p.wsURL || '',
      endpointURL: p.endpointURL || '',
      model: p.model || '',
      dialect: p.dialect || '',
      apiKey: '',
      ttsMode: p.ttsMode || (p.kind === 'chat_openai' ? 'off' : 'native'),
      ttsEndpointURL: '',
      ttsModel: p.ttsModel || '',
      ttsVoice: p.ttsVoice || '',
      ttsApiKey: '',
      sttEndpointURL: '',
      sttModel: '',
      role: { name: '', userName: '', systemPrompt: '' },
    };
  } else {
    draft.value = {
      name: '自定义文本模型',
      kind: 'chat_openai',
      endpointURL: 'https://api.deepseek.com/v1',
      model: 'deepseek-chat',
      ttsMode: 'off',
      role: { name: '', userName: '', systemPrompt: '' },
    };
  }
  editing.value = true;
}

function applyPresetToDraft(preset: ProviderPreset) {
  if (preset.kind === 'cloud_official') {
    void onActivate(profiles.value.find((p) => p.kind === 'cloud_official')?.id || 'cloud-official');
    editing.value = false;
    return;
  }
  testResult.value = null;
  fetchedModels.value = [];
  draft.value = {
    ...draft.value,
    name: editingExisting.value ? draft.value.name : preset.name,
    kind: preset.kind,
    managerURL: preset.managerURL || '',
    wsURL: preset.wsURL || '',
    endpointURL: preset.endpointURL || '',
    model: preset.model || '',
    dialect: preset.dialect || '',
    ttsMode: preset.ttsMode || (preset.kind === 'chat_openai' ? 'off' : 'native'),
    ttsModel: preset.ttsModel || '',
    ttsVoice: preset.ttsVoice || '',
  };
}

function editProfile(p: ProviderProfileView, duplicate = false) {
  editingExisting.value = !duplicate;
  editingMaskHint.value = !duplicate && p.hasApiKey ? (p.apiKeyMasked || '已保存在系统钥匙串') : '';
  editingTtsMaskHint.value = !duplicate && p.hasTtsApiKey ? (p.ttsApiKeyMasked || '已保存在系统钥匙串') : '';
  testResult.value = null;
  fetchedModels.value = [];
  showAdvanced.value = false;
  showApiKey.value = false;
  showTtsApiKey.value = false;
  extraHeadersText.value = p.extraHeaders
    ? Object.entries(p.extraHeaders).map(([k, v]) => `${k}: ${v}`).join('\n')
    : '';

  draft.value = {
    id: duplicate ? undefined : p.id,
    name: duplicate ? `${p.name} 副本` : p.name,
    kind: p.kind === 'cloud_official' ? 'cloud_custom' : p.kind,
    managerURL: p.managerURL || '',
    wsURL: p.wsURL || '',
    endpointURL: p.endpointURL || '',
    model: p.model || '',
    dialect: p.dialect || '',
    apiKey: '',
    ttsMode: p.ttsMode || (p.kind === 'chat_openai' ? 'off' : 'native'),
    ttsEndpointURL: p.ttsEndpointURL || '',
    ttsModel: p.ttsModel || '',
    ttsVoice: p.ttsVoice || '',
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
  return payload;
}

async function runTest(target?: ProviderDraft) {
  if (testing.value) return;
  testing.value = true;
  testResult.value = null;
  try {
    const res = await testProvider(target ?? buildPayload(false));
    testResult.value = res;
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
    toast(msg, 'error', 4000);
  } finally {
    testing.value = false;
  }
}

async function applyHotSwitch(mode: string, profileName: string) {
  // Tear down current WS session cleanly before switching backend mode/auth.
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
    editing.value = false;
    if (andActivate && res.backend) {
      await applyHotSwitch(res.backend.mode, res.backend.profileName);
    } else if (res.backend) {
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
    case 'cloud_custom':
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
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="连接与模型" eyebrow="Provider · Multi-Protocol">
        <template #action>
          <button class="page__back" @click="router.back()">返回</button>
        </template>
      </AmPageHeader>

      <AmCard v-if="!supported" variant="hint" class="card">
        当前运行在普通浏览器模式。在 Amadeus 桌面端与移动端应用中可可视化管理多套云端、实时语音与文本模型方案。
      </AmCard>

      <AmSkeleton v-else-if="loading && !profiles.length" :rows="4" />

      <template v-else>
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
              :loading="testing && !editing"
              @click="runTest({ id: activeProfile.id, name: activeProfile.name, kind: activeProfile.kind })"
            >
              <Wifi :size="12" />
              测试当前连接
            </AmButton>
            <AmButton size="sm" variant="primary" @click="startNew()">
              <Plus :size="12" />
              新建连接方案
            </AmButton>
          </div>

          <div v-if="testResult && !editing" class="probe-banner" :class="testResult.ok ? 'probe-banner--ok' : 'probe-banner--err'">
            <span>{{ testResult.ok ? '✓' : '✕' }} {{ testResult.message }}</span>
            <span v-if="testResult.latencyMs > 0" class="num">{{ testResult.latencyMs }}ms</span>
          </div>
        </AmCard>

        <!-- 编辑 / 新建抽屉区 -->
        <AmCard v-if="editing" class="editor-card">
          <div class="editor__head">
            <h2 class="editor__title">{{ editingExisting ? '编辑连接方案' : '新建连接方案' }}</h2>
            <button type="button" class="editor__close" @click="editing = false">收起</button>
          </div>

          <!-- 5 预设速选 -->
          <div v-if="!editingExisting" class="preset-grid">
            <button
              v-for="pr in presets"
              :key="pr.id"
              type="button"
              class="preset-tile"
              :class="{ 'preset-tile--on': draft.kind === pr.kind }"
              @click="applyPresetToDraft(pr)"
            >
              <span class="preset-tile__name">{{ pr.name }}</span>
              <span class="preset-tile__desc">{{ pr.description }}</span>
            </button>
          </div>

          <div class="editor__fields">
            <AmInput v-model="draft.name" label="方案名称" placeholder="如 DeepSeek / 本地 Ollama / 公司中转" />

            <!-- 自建云端 -->
            <template v-if="isCloudDraft">
              <AmInput v-model="draft.managerURL" label="云端 HTTP 接口地址（Manager URL）" placeholder="https://example.com/xiaozhi" />
              <AmInput v-model="draft.wsURL" label="云端 WebSocket 地址（WS URL）" placeholder="wss://example.com/xiaozhi/v1" />
            </template>

            <!-- Realtime / OpenAI Chat -->
            <template v-else>
              <AmInput
                v-model="draft.endpointURL"
                :label="isRealtimeDraft ? 'Realtime WebSocket 地址' : 'OpenAI 兼容接口 Base URL'"
                :placeholder="isRealtimeDraft ? 'wss://api.openai.com/v1/realtime' : 'https://api.deepseek.com/v1 或 http://127.0.0.1:11434/v1'"
              />

              <AmInput
                v-model="draft.apiKey"
                label="API Key（存于系统钥匙串，不落明文文件）"
                :type="showApiKey ? 'text' : 'password'"
                :placeholder="editingMaskHint ? `已保存（${editingMaskHint}），留空保持不变` : 'sk-...（本地 Ollama 可留空）'"
              >
                <template #suffix>
                  <button type="button" class="inline-btn" @click="showApiKey = !showApiKey">
                    {{ showApiKey ? 'HIDE' : 'SHOW' }}
                  </button>
                </template>
              </AmInput>

              <div class="model-row">
                <AmInput
                  v-model="draft.model"
                  class="model-row__input"
                  label="模型名称（Model）"
                  :placeholder="isChatDraft ? 'deepseek-chat / gpt-4o / qwen2.5:7b' : 'qwen3.8-omni-flash-realtime / gpt-realtime'"
                />
                <AmButton
                  v-if="isChatDraft"
                  size="md"
                  variant="dim"
                  class="model-row__btn"
                  :loading="testing"
                  @click="runTest()"
                >
                  <RefreshCw :size="12" />
                  拉取模型
                </AmButton>
              </div>

              <div v-if="fetchedModels.length" class="model-picks">
                <span class="model-picks__label">选择已发现的模型：</span>
                <div class="model-picks__list">
                  <button
                    v-for="m in fetchedModels.slice(0, 24)"
                    :key="m"
                    type="button"
                    class="model-chip num"
                    :class="{ 'model-chip--on': draft.model === m }"
                    @click="draft.model = m"
                  >
                    {{ m }}
                  </button>
                </div>
              </div>

              <!-- 折叠高级选项 -->
              <button type="button" class="adv-toggle" @click="showAdvanced = !showAdvanced">
                <span>高级选项（语音 TTS / 语音转写 / 人设 / 自定义 Header）</span>
                <component :is="showAdvanced ? ChevronUp : ChevronDown" :size="15" />
              </button>

              <div v-if="showAdvanced" class="adv-box">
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
                      <button type="button" class="inline-btn" @click="showTtsApiKey = !showTtsApiKey">
                        {{ showTtsApiKey ? 'HIDE' : 'SHOW' }}
                      </button>
                    </template>
                  </AmInput>
                </template>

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
            </template>

            <div v-if="testResult" class="probe-banner" :class="testResult.ok ? 'probe-banner--ok' : 'probe-banner--err'">
              <span>{{ testResult.ok ? '✓' : '✕' }} {{ testResult.message }}</span>
              <span v-if="testResult.latencyMs > 0" class="num">{{ testResult.latencyMs }}ms</span>
            </div>

            <div class="editor__footer">
              <AmButton size="md" variant="outline" :loading="testing" @click="runTest()">
                <Wifi :size="13" />
                测试连接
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
                  @click="pendingDelete = p"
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
      title="删除连接方案？"
      :message="`将删除「${pendingDelete?.name ?? ''}」及其保存在钥匙串中的 API Key，无法恢复。`"
      confirm-text="删除"
      :loading="deleting"
      @confirm="confirmDelete"
      @cancel="pendingDelete = null"
    />
  </div>
</template>

<style scoped>
.card, .active-card, .editor-card { margin-bottom: 16px; }

.active-card__top {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 12px;
}
.active-card__id { display: flex; align-items: center; gap: 10px; min-width: 0; }
.active-card__icon {
  display: grid;
  place-items: center;
  width: 36px;
  height: 36px;
  flex: 0 0 auto;
  border-radius: 50%;
  border: 1px solid var(--line-gold);
  background: rgba(255, 215, 0, 0.08);
  color: var(--gold);
}
.active-card__name { font-size: 16px; font-weight: 600; color: var(--text); }
.active-card__sub { font-size: 10px; color: var(--text-3); word-break: break-all; margin-top: 2px; }

.active-card__caps {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 14px;
}
.cap-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 8px;
  border-radius: var(--r-badge);
  border: 1px solid rgba(3, 213, 183, 0.35);
  background: rgba(3, 213, 183, 0.07);
  font-size: 10px;
  color: var(--teal);
}
.cap-chip--off {
  border-color: var(--line);
  background: rgba(255, 255, 255, 0.02);
  color: var(--text-3);
}
.active-card__actions { display: flex; flex-wrap: wrap; gap: 8px; }

.editor__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 12px;
}
.editor__title { margin: 0; font-size: 15px; font-weight: 500; color: var(--gold); }
.editor__close { font-size: 11px; color: var(--text-3); padding: 4px 8px; }

.preset-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(150px, 1fr));
  gap: 8px;
  margin-bottom: 16px;
}
.preset-tile {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 10px;
  text-align: left;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: rgba(255, 255, 255, 0.02);
  transition: border-color var(--t-fast) ease, background var(--t-fast) ease;
}
.preset-tile--on {
  border-color: var(--gold);
  background: rgba(255, 215, 0, 0.08);
}
.preset-tile__name { font-size: 12px; font-weight: 600; color: var(--text); }
.preset-tile__desc { font-size: 10px; line-height: 1.5; color: var(--text-3); }

.editor__fields { display: flex; flex-direction: column; gap: 12px; }
.inline-btn {
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.14em;
  color: var(--text-2);
}

.model-row { display: flex; align-items: flex-end; gap: 8px; }
.model-row__input { flex: 1; min-width: 0; }
.model-row__btn { flex: 0 0 auto; }

.model-picks { display: flex; flex-direction: column; gap: 6px; }
.model-picks__label { font-size: 10px; color: var(--text-3); }
.model-picks__list { display: flex; flex-wrap: wrap; gap: 6px; max-height: 120px; overflow-y: auto; }
.model-chip {
  padding: 3px 8px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  font-size: 10px;
  color: var(--text-2);
}
.model-chip--on { border-color: var(--gold); color: var(--gold); background: rgba(255, 215, 0, 0.08); }

.adv-toggle {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 8px 10px;
  border: 1px dashed var(--line);
  border-radius: var(--r-card);
  font-size: 11px;
  color: var(--text-2);
}
.adv-box {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 12px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: rgba(255, 255, 255, 0.015);
}
.adv-note { font-size: 11px; line-height: 1.6; color: var(--text-3); }

.two-col {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(160px, 1fr));
  gap: 10px;
}

.select-field, .textarea-field { display: flex; flex-direction: column; gap: 6px; }
.select-field__label {
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.14em;
  text-transform: uppercase;
  color: var(--text-3);
}
.select-field__control {
  height: var(--h-input);
  padding: 0 12px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: var(--surface);
  color: var(--text);
  font-size: 12px;
  color-scheme: dark;
}
.textarea-field__control {
  padding: 10px 12px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: var(--surface);
  color: var(--text);
  font-family: inherit;
  font-size: 12px;
  resize: vertical;
}
.textarea-field__control:focus, .select-field__control:focus {
  outline: none;
  border-color: var(--gold);
}

.probe-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-top: 10px;
  padding: 8px 12px;
  border-radius: var(--r-card);
  font-size: 11px;
}
.probe-banner--ok {
  border: 1px solid rgba(3, 213, 183, 0.45);
  background: rgba(3, 213, 183, 0.08);
  color: var(--teal);
}
.probe-banner--err {
  border: 1px solid rgba(220, 20, 60, 0.45);
  background: rgba(220, 20, 60, 0.08);
  color: var(--crimson);
}

.editor__footer {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 8px;
  padding-top: 6px;
}

.profile-grid {
  display: grid;
  grid-template-columns: 1fr;
  gap: 10px;
}
@media (min-width: 860px) {
  .profile-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.profile-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 6px;
}
.profile-card__title {
  display: flex;
  align-items: center;
  gap: 7px;
  font-size: 14px;
  font-weight: 500;
  color: var(--text);
}
.profile-card__icon { color: var(--gold); }
.profile-card__meta {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: 10px;
  color: var(--text-3);
  margin-bottom: 8px;
  word-break: break-all;
}
.profile-card__tags { display: flex; flex-wrap: wrap; gap: 5px; margin-bottom: 12px; }
.tag {
  padding: 2px 6px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  font-size: 10px;
  color: var(--text-2);
}
.profile-card__actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.active-indicator {
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.12em;
  color: var(--teal);
}
.profile-card__tools { display: flex; align-items: center; gap: 6px; }
.icon-act {
  display: grid;
  place-items: center;
  width: 30px;
  height: 30px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  color: var(--text-2);
}
.icon-act:hover { border-color: var(--gold-dim); color: var(--gold); }
.icon-act--danger:hover { border-color: var(--crimson); color: var(--crimson); }
</style>
