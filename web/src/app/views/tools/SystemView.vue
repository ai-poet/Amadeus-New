<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import {
  AmBadge,
  AmButton,
  AmCard,
  AmFooterNote,
  AmListRow,
  AmNavDrawer,
  AmPageHeader,
  AmSkeleton,
  AmStatusBar,
  AmSwitch,
} from '@/app/components/am';
import { toast } from '@/app/platform/feedback';
import {
  captureSystemScreen,
  controlDesktopPet,
  fetchSystemCapabilities,
  isNsgoDesktop,
  isNsgoHost,
  nsgoCall,
  onNsgoEvent,
  type NsgoHotKeyCap,
  type NsgoPetStatus,
  type SystemCapabilitiesSnapshot,
  updateSystemCapabilities,
} from '@/app/platform/nsgo';
import {
  getScreenCaptureGateState,
  lookAtScreenOnce,
  permissionLabel,
  permissionNameLabel,
  PET_TOUCH_PRIVACY_NOTE,
  SCREEN_AWARE_PRIVACY_NOTE,
  SCREEN_CAPTURE_LOOK_PROMPT,
  SCREEN_CAPTURE_PRIVACY_NOTE,
  type SystemCapabilityToggleKey,
  toggleCapabilityPatch,
} from '@/app/platform/nsgoSystem';
import { useHandTracking } from '@/app/composables/useHandTracking';
import { useAmChatStore } from '@/app/stores/chat';

const router = useRouter();
const chat = useAmChatStore();
const supported = isNsgoHost();
const isDesktop = isNsgoDesktop();
const handTracking = useHandTracking();

const loading = ref(false);
const saving = ref(false);
const screenCapturing = ref(false);
const screenCaptureError = ref('');
const snapshot = ref<SystemCapabilitiesSnapshot | null>(null);
const petStatus = ref<NsgoPetStatus | null>(null);
const petSaving = ref(false);
const hotkeySaving = ref('');
const editingHotKeyId = ref('');
const editingHotKeyCombo = ref('');
const hotkeyNotice = ref<Record<string, string>>({});

const bubbleQuietHours = ref('00:00-07:00');
const bubbleMaxPerDay = ref(6);
const bubbleSaving = ref(false);
const callSaving = ref(false);
const callWakingHours = ref('10:00-21:00');
const callMaxPerDay = ref(1);
const callMinGapHours = ref(6);

function syncFunFields(snap: SystemCapabilitiesSnapshot | null) {
  const pb = snap?.capabilities.fun?.petBubbles;
  if (pb) {
    bubbleQuietHours.value = pb.quietHours || '00:00-07:00';
    bubbleMaxPerDay.value = pb.maxPerDay || 6;
  }
  const cm = snap?.capabilities.fun?.callMe;
  if (cm) {
    callWakingHours.value = cm.wakingHours || '10:00-21:00';
    callMaxPerDay.value = cm.maxPerDay || 1;
    callMinGapHours.value = cm.minGapHours || 6;
  }
  const pt = snap?.capabilities.fun?.petTouch;
  if (pt) {
    handTracking.setEnabled(Boolean(pt.enabled));
  }
}

const petTouchBadgeText = computed(() => {
  if (!snapshot.value?.capabilities.fun?.petTouch?.enabled) return '未开启';
  switch (handTracking.status.value) {
    case 'active':
      return '摄像头已开';
    case 'starting':
      return '开启中…';
    case 'denied':
      return '未授权';
    case 'unavailable':
    case 'error':
      return '不可用';
    default:
      return '已开启';
  }
});

const petTouchBadgeTone = computed<'success' | 'gold' | 'amber' | 'danger' | 'neutral'>(() => {
  if (!snapshot.value?.capabilities.fun?.petTouch?.enabled) return 'neutral';
  switch (handTracking.status.value) {
    case 'active':
      return 'success';
    case 'starting':
      return 'gold';
    case 'denied':
      return 'danger';
    case 'unavailable':
    case 'error':
      return 'amber';
    default:
      return 'gold';
  }
});

const petTouchStatusText = computed(() => {
  if (!snapshot.value?.capabilities.fun?.petTouch?.enabled) {
    return '关闭中，不会访问摄像头。';
  }
  switch (handTracking.status.value) {
    case 'active':
      return handTracking.surface.value === 'pet'
        ? '摄像头已开 · 正在识别手势并响应透明桌宠（切回舞台页将自动切到主窗立绘）。'
        : '摄像头已开 · 本地手势识别已就绪（回到舞台立绘或显示透明桌宠即可隔空摸摸/戳一下）。';
    case 'starting':
      return '正在开启摄像头并加载本地手势识别模型…';
    case 'denied':
    case 'unavailable':
    case 'error':
      return handTracking.reason.value || '摄像头当前不可用，请检查设备连接与系统权限。';
    default:
      return '已开启，切到舞台或显示透明桌宠时自动开启摄像头识别。';
  }
});

const petTouchHasProblem = computed(() => {
  if (!snapshot.value?.capabilities.fun?.petTouch?.enabled) return false;
  const st = handTracking.status.value;
  return st === 'denied' || st === 'unavailable' || st === 'error';
});

function hotkeyStateLabel(state: string): string {
  switch (state) {
    case 'registered':
      return '已注册';
    case 'taken':
      return '已被占用';
    case 'pending':
      return '注册中';
    case 'disabled':
      return '已关闭';
    default:
      return '当前平台不支持';
  }
}

const hasUnsupportedHotKey = computed(() =>
  Boolean(snapshot.value?.capabilities.hotkeys?.some((hk) => hk.enabled && hk.state === 'unsupported')),
);
const hasTakenHotKey = computed(() =>
  Boolean(snapshot.value?.capabilities.hotkeys?.some((hk) => hk.enabled && hk.state === 'taken')),
);
const hasSharedHotKey = computed(() =>
  Boolean(
    snapshot.value?.capabilities.hotkeys?.some(
      (hk) => hk.enabled && hk.state === 'registered' && hk.sharedCombination,
    ),
  ),
);

/**
 * 2-2 看屏轻量版：没有带 -screen-aware / AMADEUS_SCREEN_AWARE=1 启动开关时，
 * 设置页要提示「开关打开也不会读取」。只有明确 launchEnabled === true 才算带了
 * 启动开关；字段缺失（旧主机）或 false 都按未带处理 —— 后端
 * fun.screenAware.launchEnabled 始终输出（不再 omitempty），这里是双保险。
 */
const screenAwareLaunchMissing = computed(() => {
  const sa = snapshot.value?.capabilities.fun?.screenAware;
  return Boolean(sa) && sa?.launchEnabled !== true;
});

const screenCaptureGate = computed(() =>
  getScreenCaptureGateState(snapshot.value?.capabilities.screenCapture),
);

async function lookOnceAtScreen() {
  if (!supported || screenCapturing.value) return;
  if (!screenCaptureGate.value.canLookOnce) {
    const reason = screenCaptureGate.value.disabledReason || '请先开启看屏开关';
    screenCaptureError.value = reason;
    toast(reason, 'info', 4000);
    return;
  }
  screenCapturing.value = true;
  screenCaptureError.value = '';
  try {
    await lookAtScreenOnce({
      cap: snapshot.value?.capabilities.screenCapture,
      capture: () => captureSystemScreen(),
      chat,
      prompt: SCREEN_CAPTURE_LOOK_PROMPT,
      onSent: async () => {
        toast('截图已经发给红莉栖了，看看她怎么说吧', 'success');
        await router.push({ name: 'history' });
      },
    });
  } catch (e) {
    const msg = e instanceof Error ? e.message : '截屏失败，请稍后重试';
    screenCaptureError.value = msg;
    toast(msg, 'error', 4500);
  } finally {
    screenCapturing.value = false;
  }
}

function hotkeyStateTone(state: string): 'success' | 'danger' | 'gold' | 'neutral' {
  switch (state) {
    case 'registered':
      return 'success';
    case 'taken':
      return 'danger';
    case 'pending':
      return 'gold';
    default:
      return 'neutral';
  }
}

async function refreshPetStatus() {
  if (!isDesktop) return;
  try {
    petStatus.value = await controlDesktopPet({ action: 'status' });
  } catch {
    petStatus.value = null;
  }
}

/** 桌宠受限原因（如无合成器 X11）；受限时点开关/点说明都提示它。 */
function petUnsupportedReason(): string {
  if (!petStatus.value || petStatus.value.supported) return '';
  return (
    petStatus.value.reason ||
    '当前桌面会话不支持透明桌宠（如无合成器 X11），已跳过桌宠以免出现白底方框'
  );
}

/** 受限时点桌宠开关/说明：toast 原因，而不是静默无反应。 */
function explainPetRestricted() {
  const reason = petUnsupportedReason();
  if (reason) toast(`透明桌宠不可用：${reason}`, 'info', 5000);
}

const PET_SCALE_PRESETS = [
  { label: '小', value: 0.8 },
  { label: '标准', value: 1.0 },
  { label: '大', value: 1.25 },
  { label: '超大', value: 1.5 },
] as const;

const PET_SKIN_PRESETS = [
  { label: '白大褂', value: 'default' },
  { label: '圣诞装', value: 'christmas' },
] as const;

async function updatePet(patch: {
  action?: 'show' | 'hide' | 'toggle' | 'update';
  alwaysOnTop?: boolean;
  allWorkspaces?: boolean;
  clickThroughLocked?: boolean;
  scale?: number;
  skin?: string;
}) {
  if (!isDesktop || petSaving.value) return;
  petSaving.value = true;
  try {
    petStatus.value = await controlDesktopPet({
      action: patch.action ?? 'update',
      alwaysOnTop: patch.alwaysOnTop,
      allWorkspaces: patch.allWorkspaces,
      clickThroughLocked: patch.clickThroughLocked,
      scale: patch.scale,
      skin: patch.skin,
    });
    if (petStatus.value && !petStatus.value.supported && petStatus.value.reason) {
      toast(petStatus.value.reason, 'info', 4000);
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '更新桌宠设置失败', 'error');
  } finally {
    petSaving.value = false;
  }
}

async function toggleHotKey(hk: NsgoHotKeyCap, enabled: boolean) {
  if (hotkeySaving.value) return;
  hotkeySaving.value = hk.id;
  hotkeyNotice.value = { ...hotkeyNotice.value, [hk.id]: '' };
  try {
    await nsgoCall('hotkeys.update', { id: hk.id, enabled });
    await load();
  } catch (e) {
    const msg = e instanceof Error ? e.message : '更新全局热键失败';
    hotkeyNotice.value = { ...hotkeyNotice.value, [hk.id]: msg };
    toast(msg, 'error');
    await load();
  } finally {
    hotkeySaving.value = '';
  }
}

function startEditHotKey(hk: NsgoHotKeyCap) {
  editingHotKeyId.value = hk.id;
  editingHotKeyCombo.value = hk.combination;
  hotkeyNotice.value = { ...hotkeyNotice.value, [hk.id]: '' };
}

function cancelEditHotKey() {
  editingHotKeyId.value = '';
  editingHotKeyCombo.value = '';
}

async function saveHotKeyCombination(hk: NsgoHotKeyCap) {
  const combo = editingHotKeyCombo.value.trim();
  if (!combo) {
    toast('请输入快捷键组合，例如 ctrl+shift+a', 'info');
    return;
  }
  if (hotkeySaving.value) return;
  hotkeySaving.value = hk.id;
  hotkeyNotice.value = { ...hotkeyNotice.value, [hk.id]: '' };
  try {
    await nsgoCall('hotkeys.update', { id: hk.id, combination: combo });
    editingHotKeyId.value = '';
    editingHotKeyCombo.value = '';
    toast('全局快捷键已更新', 'success');
    await load();
  } catch (e) {
    const msg = e instanceof Error ? e.message : '更新全局热键失败';
    hotkeyNotice.value = { ...hotkeyNotice.value, [hk.id]: msg };
    toast(msg, 'error', 4000);
    await load();
  } finally {
    hotkeySaving.value = '';
  }
}

async function savePetBubblesSettings() {
  if (!supported || bubbleSaving.value) return;
  const quietHours = bubbleQuietHours.value.trim();
  const maxPerDay = Math.trunc(Number(bubbleMaxPerDay.value));
  if (!/^\d{2}:\d{2}-\d{2}:\d{2}$/.test(quietHours)) {
    toast('免打扰时段格式须为 HH:MM-HH:MM（如 00:00-07:00）', 'error');
    return;
  }
  if (!Number.isFinite(maxPerDay) || maxPerDay < 1 || maxPerDay > 50) {
    toast('每日冒泡上限须在 1 到 50 之间', 'error');
    return;
  }
  bubbleSaving.value = true;
  try {
    snapshot.value = await updateSystemCapabilities({
      fun: {
        petBubbles: {
          quietHours,
          maxPerDay,
        },
      },
    });
    syncFunFields(snapshot.value);
    toast('桌宠冒泡设置已保存', 'success');
  } catch (e) {
    toast(e instanceof Error ? e.message : '保存桌宠冒泡设置失败', 'error');
    await load();
  } finally {
    bubbleSaving.value = false;
  }
}

async function saveCallMeSettings() {
  if (!supported || callSaving.value) return;
  const wakingHours = callWakingHours.value.trim();
  const maxPerDay = Math.trunc(Number(callMaxPerDay.value));
  const minGapHours = Math.trunc(Number(callMinGapHours.value));
  if (!/^\d{2}:\d{2}-\d{2}:\d{2}$/.test(wakingHours)) {
    toast('可打扰时段格式须为 HH:MM-HH:MM（如 10:00-21:00）', 'error');
    return;
  }
  if (!Number.isFinite(maxPerDay) || maxPerDay < 1 || maxPerDay > 10) {
    toast('每日来电上限须在 1 到 10 之间', 'error');
    return;
  }
  if (!Number.isFinite(minGapHours) || minGapHours < 1 || minGapHours > 24) {
    toast('两次来电的最小间隔须在 1 到 24 小时之间', 'error');
    return;
  }
  callSaving.value = true;
  try {
    snapshot.value = await updateSystemCapabilities({
      fun: {
        callMe: {
          wakingHours,
          maxPerDay,
          minGapHours,
        },
      },
    });
    syncFunFields(snapshot.value);
    toast('她的来电设置已保存', 'success');
  } catch (e) {
    toast(e instanceof Error ? e.message : '保存来电设置失败', 'error');
    await load();
  } finally {
    callSaving.value = false;
  }
}

const DESKTOP_PERMISSION_KEYS = [
  'microphone',
  'camera',
  'notifications',
  'screenRecording',
  'accessibility',
  'inputMonitoring',
] as const;

const MOBILE_PERMISSION_KEYS = [
  'microphone',
  'camera',
  'notifications',
] as const;

const permissionRows = computed(() => {
  const perms = snapshot.value?.permissions ?? {};
  const keys = isDesktop ? DESKTOP_PERMISSION_KEYS : MOBILE_PERMISSION_KEYS;
  return keys.map((name) => ({
    name,
    label: permissionNameLabel(name),
    status: perms[name] ?? 'unknown',
    statusText: permissionLabel(perms[name]),
  }));
});

/** 上一轮加载时桌宠开关是否可用，用于捕获「首次报告受限」（受限期点开关无反应，直接弹原因）。 */
let petUsableLastLoad = true;
const petCardEl = ref<HTMLElement | null>(null);

/** 受限原因在卡片里：第一次发现受限时（如无合成器 X11）主动说明并让卡片可见。 */
function announcePetRestricted() {
  explainPetRestricted();
  void nextTick(() => {
    try {
      petCardEl.value?.scrollIntoView?.({ block: 'center' });
    } catch {
      // scrollIntoView 在某些 webview 缺失，忽略
    }
  });
}

watch(
  () => petStatus.value?.supported,
  (supported) => {
    if (supported === undefined) return;
    const usable = Boolean(supported);
    if (petUsableLastLoad && !usable) announcePetRestricted();
    petUsableLastLoad = usable;
  },
);

let loadSeq = 0;
async function load() {
  if (!supported) return;
  const seq = ++loadSeq;
  loading.value = true;
  try {
    const snap = await fetchSystemCapabilities();
    if (seq === loadSeq) {
      snapshot.value = snap;
      syncFunFields(snap);
    }
    await refreshPetStatus();
  } catch (e) {
    if (seq === loadSeq) toast(e instanceof Error ? e.message : '读取系统能力失败', 'error');
  } finally {
    if (seq === loadSeq) loading.value = false;
  }
}

async function toggle(key: SystemCapabilityToggleKey, value: boolean) {
  if (!supported || saving.value) return;
  if (key === 'inputControl.enabled' && value) {
    // 控屏（P3-P2）未交付，不允许打开。
    toast('输入控制将在 P3-P2 交付后可用', 'info');
    return;
  }
  if (key === 'screenCapture.enabled' && value && !snapshot.value?.capabilities.screenCapture.supported) {
    const reason = screenCaptureGate.value.disabledReason || '当前平台/会话不支持屏幕捕获';
    screenCaptureError.value = reason;
    toast(reason, 'info', 4000);
    return;
  }
  saving.value = true;
  try {
    snapshot.value = await updateSystemCapabilities(toggleCapabilityPatch(key, value));
    syncFunFields(snapshot.value);
    if (key === 'fun.petTouch.enabled') {
      handTracking.setEnabled(value);
    }
    if (key === 'screenCapture.enabled') {
      screenCaptureError.value = '';
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '保存开关失败', 'error');
    await load();
  } finally {
    saving.value = false;
  }
}

async function requestNotificationPerm() {
  try {
    await nsgoCall('notification.request');
    await load();
  } catch (e) {
    toast(e instanceof Error ? e.message : '申请通知权限失败', 'error');
  }
}

async function requestPerm(name: string) {
  try {
    await nsgoCall('permission.request', { name });
    await load();
  } catch (e) {
    toast(e instanceof Error ? e.message : '申请权限失败', 'error');
  }
}

async function openPermSettings(name: string) {
  try {
    const res = await nsgoCall<{ opened: boolean }>('permission.openSettings', { name });
    if (!res?.opened) {
      toast('当前平台无法直接打开该系统设置页', 'info');
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '打开系统设置失败', 'error');
  }
}

let unmounted = false;
let offCaps: (() => void) | null = null;
// The shell pushes system.capabilities as a content-free invalidation signal
// (the snapshot itself is re-fetched over HTTP); coalesce bursts.
let reloadTimer: ReturnType<typeof setTimeout> | null = null;
onMounted(() => {
  offCaps = onNsgoEvent('system.capabilities', () => {
    if (unmounted || reloadTimer !== null) return;
    reloadTimer = setTimeout(() => {
      reloadTimer = null;
      if (!unmounted) void load();
    }, 150);
  });
  void load();
});

onUnmounted(() => {
  unmounted = true;
  if (reloadTimer !== null) {
    clearTimeout(reloadTimer);
    reloadTimer = null;
  }
  offCaps?.();
});
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="系统能力" :eyebrow="isDesktop ? 'Desktop · System' : 'Mobile · System'">
        <template #action>
          <button class="page__back" @click="router.back()">返回</button>
        </template>
      </AmPageHeader>

      <AmCard v-if="!supported" variant="hint" class="card">
        当前环境不支持系统能力管理（仅 NSGo 客户端可用）。
      </AmCard>

      <AmSkeleton v-else-if="loading && !snapshot" :rows="4" />

      <template v-else-if="snapshot">
        <div class="am-grid-2 sys-grid">
        <AmCard class="card">
          <div class="meta-row">
            <span class="meta__label">平台</span>
            <AmBadge tone="gold">{{ snapshot.platform }}</AmBadge>
          </div>
          <div class="meta-row">
            <span class="meta__label">内置 MCP</span>
            <AmBadge :tone="snapshot.capabilities.mcp.initialized ? 'success' : 'neutral'">
              {{ snapshot.capabilities.mcp.initialized ? '已就绪' : '未就绪' }} ·
              {{ snapshot.capabilities.mcp.tools }} 工具
            </AmBadge>
          </div>
          <div class="meta-sub num">
            {{ snapshot.capabilities.mcp.serverName }}@{{ snapshot.capabilities.mcp.serverVersion }}
            · protocol {{ snapshot.capabilities.mcp.protocolVersion }}
          </div>
          <AmListRow bare title="启用内置 MCP">
            <AmSwitch
              :model-value="snapshot.capabilities.mcp.enabled"
              label="启用内置 MCP"
              :disabled="saving"
              @update:model-value="toggle('mcp.enabled', $event)"
            />
          </AmListRow>
        </AmCard>

        <AmCard v-if="isDesktop" ref="petCardEl" class="card pet-card">
          <div class="meta-row">
            <h2 class="section__title" style="margin: 0">桌面透明桌宠</h2>
            <AmBadge :tone="petStatus?.supported ? (petStatus.visible ? 'success' : 'neutral') : 'amber'">
              {{ !petStatus?.supported ? '受限' : (petStatus.visible ? '显示中' : '已隐藏') }}
            </AmBadge>
          </div>
          <p
            v-if="petStatus && !petStatus.supported"
            class="pet-restricted"
            role="status"
            title="点击查看原因"
            @click="explainPetRestricted"
          >
            <span class="pet-restricted__lead">受限原因：</span>{{ petUnsupportedReason() }}
          </p>
          <AmListRow bare title="显示透明桌宠" desc="像素级透明穿透、呼吸眨眼与口型同步">
            <AmSwitch
              :model-value="Boolean(petStatus?.visible)"
              label="显示透明桌宠"
              :disabled="petSaving || !petStatus?.supported"
              @update:model-value="(v) => updatePet({ action: v ? 'show' : 'hide' })"
              @disabled-click="explainPetRestricted"
            />
          </AmListRow>
          <AmListRow bare title="始终置顶">
            <AmSwitch
              :model-value="petStatus?.alwaysOnTop ?? true"
              label="桌宠始终置顶"
              :disabled="petSaving || !petStatus?.supported"
              @update:model-value="(v) => updatePet({ alwaysOnTop: v })"
              @disabled-click="explainPetRestricted"
            />
          </AmListRow>
          <AmListRow bare title="全桌面空间跟随">
            <AmSwitch
              :model-value="petStatus?.allWorkspaces ?? true"
              label="全桌面跟随"
              :disabled="petSaving || !petStatus?.supported"
              @update:model-value="(v) => updatePet({ allWorkspaces: v })"
              @disabled-click="explainPetRestricted"
            />
          </AmListRow>
          <AmListRow bare title="锁定鼠标穿透" desc="防误触，锁定时可在此处或托盘解锁">
            <AmSwitch
              :model-value="Boolean(petStatus?.clickThroughLocked)"
              label="锁定鼠标穿透"
              :disabled="petSaving || !petStatus?.supported"
              @update:model-value="(v) => updatePet({ clickThroughLocked: v })"
              @disabled-click="explainPetRestricted"
            />
          </AmListRow>
          <AmListRow bare title="桌宠大小" desc="实时缩放透明桌宠立绘与窗口尺寸">
            <div class="pet-seg" role="group" aria-label="桌宠缩放大小">
              <button
                v-for="preset in PET_SCALE_PRESETS"
                :key="preset.value"
                type="button"
                class="pet-seg__btn num"
                :class="{ 'pet-seg__btn--active': Math.abs((petStatus?.scale ?? 1) - preset.value) < 0.05 }"
                :disabled="petSaving || !petStatus?.supported"
                @click="updatePet({ scale: preset.value })"
              >
                {{ preset.label }}
              </button>
            </div>
          </AmListRow>
          <AmListRow bare title="桌宠服装" desc="右键桌宠也可随时一键换装">
            <div class="pet-seg" role="group" aria-label="桌宠服装">
              <button
                v-for="skin in PET_SKIN_PRESETS"
                :key="skin.value"
                type="button"
                class="pet-seg__btn"
                :class="{ 'pet-seg__btn--active': (petStatus?.skin || 'default') === skin.value }"
                :disabled="petSaving || !petStatus?.supported"
                @click="updatePet({ skin: skin.value })"
              >
                {{ skin.label }}
              </button>
            </div>
          </AmListRow>
          <template v-if="snapshot.capabilities.fun">
            <div class="sub-divider" />
            <AmListRow
              bare
              title="定时冒泡（时间感知）"
              :desc="`清晨/午间/深夜问候 + 白天每 ${snapshot.capabilities.fun.petBubbles.intervalMinMinutes}–${snapshot.capabilities.fun.petBubbles.intervalMaxMinutes} 分钟随机一句`"
            >
              <AmSwitch
                :model-value="snapshot.capabilities.fun.petBubbles.enabled"
                label="桌宠定时冒泡开关"
                :disabled="saving"
                @update:model-value="toggle('fun.petBubbles.enabled', $event)"
              />
            </AmListRow>
            <div class="bubble-cfg">
              <label class="bubble-cfg__field">
                <span>免打扰时段（本机时区）</span>
                <input
                  v-model="bubbleQuietHours"
                  type="text"
                  class="bubble-cfg__input num"
                  placeholder="00:00-07:00"
                  aria-label="桌宠冒泡免打扰时段"
                  :disabled="bubbleSaving"
                  @keydown.enter="savePetBubblesSettings"
                />
              </label>
              <label class="bubble-cfg__field bubble-cfg__field--num">
                <span>每日上限</span>
                <input
                  v-model.number="bubbleMaxPerDay"
                  type="number"
                  min="1"
                  max="50"
                  class="bubble-cfg__input num"
                  aria-label="桌宠每日冒泡上限"
                  :disabled="bubbleSaving"
                  @keydown.enter="savePetBubblesSettings"
                />
              </label>
              <AmButton
                size="sm"
                variant="outline"
                :disabled="bubbleSaving"
                @click="savePetBubblesSettings"
              >
                保存
              </AmButton>
            </div>
            <p class="meta-sub num" style="margin-top: 8px; margin-bottom: 0">
              今日已冒泡 {{ snapshot.capabilities.fun.petBubbles.firedToday ?? 0 }} / {{ snapshot.capabilities.fun.petBubbles.maxPerDay }} 次（02:00 起算一天，00:00–02:00 不冒泡）· 通话/播报中自动延后 30 分钟
            </p>
            <template v-if="snapshot.capabilities.fun.petGestures">
              <div class="sub-divider" />
              <AmListRow
                bare
                title="桌宠互动手势"
                desc="右键桌宠出现「摸摸她」「戳一下」：换表情、出气泡，舞台开着时还会做动作"
              >
                <AmSwitch
                  :model-value="snapshot.capabilities.fun.petGestures.enabled"
                  label="桌宠互动手势开关"
                  :disabled="saving"
                  @update:model-value="toggle('fun.petGestures.enabled', $event)"
                />
              </AmListRow>
            </template>
          </template>
        </AmCard>

        <AmCard v-if="snapshot.capabilities.fun?.callMe" class="card" data-testid="call-me-card">
          <h2 class="section__title">她主动来电</h2>
          <AmListRow
            bare
            title="她可以打给我"
            :desc="isDesktop
              ? '每天在可打扰时段里随机挑一个时刻，她会主动打来（系统通知，点开进舞台接听）；通话中、播报中或免打扰时段会跳过并重排'
              : '每天在可打扰时段里随机挑一个时刻，她会主动打来（Android 支持锁屏全屏来电，iOS 以通知送达）；通话中、专注或免打扰时段会跳过并重排'"
          >
            <AmSwitch
              :model-value="snapshot.capabilities.fun.callMe.enabled"
              label="她可以打给我开关"
              :disabled="saving"
              @update:model-value="toggle('fun.callMe.enabled', $event)"
            />
          </AmListRow>
          <div class="bubble-cfg">
            <label class="bubble-cfg__field">
              <span>可打扰时段（本机时区）</span>
              <input
                v-model="callWakingHours"
                type="text"
                class="bubble-cfg__input num"
                placeholder="10:00-21:00"
                aria-label="她主动来电的可打扰时段"
                :disabled="callSaving"
                @keydown.enter="saveCallMeSettings"
              />
            </label>
            <label class="bubble-cfg__field bubble-cfg__field--num">
              <span>每日上限</span>
              <input
                v-model.number="callMaxPerDay"
                type="number"
                min="1"
                max="10"
                class="bubble-cfg__input num"
                aria-label="她主动来电每日上限"
                :disabled="callSaving"
                @keydown.enter="saveCallMeSettings"
              />
            </label>
            <label class="bubble-cfg__field bubble-cfg__field--num">
              <span>最小间隔（小时）</span>
              <input
                v-model.number="callMinGapHours"
                type="number"
                min="1"
                max="24"
                class="bubble-cfg__input num"
                aria-label="她主动来电最小间隔小时"
                :disabled="callSaving"
                @keydown.enter="saveCallMeSettings"
              />
            </label>
            <AmButton
              size="sm"
              variant="outline"
              :disabled="callSaving"
              @click="saveCallMeSettings"
            >
              保存
            </AmButton>
          </div>
          <p class="meta-sub num" style="margin-top: 8px; margin-bottom: 0">
            今日已打来 {{ snapshot.capabilities.fun.callMe.firedToday ?? 0 }} / {{ snapshot.capabilities.fun.callMe.maxPerDay }} 次 · 连续两次来电至少间隔 {{ snapshot.capabilities.fun.callMe.minGapHours }} 小时 ·
            {{ isDesktop ? '免打扰时段沿用桌宠冒泡的「免打扰时段」' : `免打扰时段 ${bubbleQuietHours}（00:00–02:00 不打扰）` }}
          </p>
        </AmCard>

        <AmCard v-if="isDesktop && snapshot.capabilities.hotkeys?.length" class="card">
          <h2 class="section__title">全局快捷键</h2>
          <p v-if="hasUnsupportedHotKey" class="meta-sub">
            当前平台或桌面会话不支持全局快捷键，快捷键不会在后台生效。
          </p>
          <p v-else-if="hasTakenHotKey" class="meta-sub">
            部分热键组合被系统或其他应用占用，可点击「修改」更换组合。
          </p>
          <p v-else-if="hasSharedHotKey" class="meta-sub">
            部分组合（如 ctrl+alt+方向键/字母）同时被桌面环境占用，按键时两边都会响应；可在「修改」里换成普通组合。
          </p>
          <div v-for="hk in snapshot.capabilities.hotkeys" :key="hk.id" class="perm-item perm-item--stack">
            <div class="perm-item__row">
              <div class="perm-item__info">
                <span class="perm-item__name">{{ hk.label }}</span>
                <kbd class="kbd num">{{ hk.combination }}</kbd>
              </div>
              <div class="perm-item__acts">
                <AmBadge :tone="hotkeyStateTone(hk.state)">{{ hotkeyStateLabel(hk.state) }}</AmBadge>
                <AmButton
                  v-if="editingHotKeyId !== hk.id"
                  size="sm"
                  variant="ghost"
                  :disabled="hotkeySaving === hk.id"
                  @click="startEditHotKey(hk)"
                >
                  修改
                </AmButton>
                <AmSwitch
                  :model-value="hk.enabled"
                  :label="`启用 ${hk.label}`"
                  :disabled="hotkeySaving === hk.id"
                  @update:model-value="(v) => toggleHotKey(hk, v)"
                />
              </div>
            </div>
            <div v-if="editingHotKeyId === hk.id" class="hk-edit">
              <input
                v-model="editingHotKeyCombo"
                type="text"
                class="bubble-cfg__input num"
                placeholder="例如 ctrl+shift+a"
                :aria-label="`${hk.label} 快捷键组合`"
                :disabled="hotkeySaving === hk.id"
                @keydown.enter="saveHotKeyCombination(hk)"
                @keydown.escape="cancelEditHotKey"
              />
              <AmButton
                size="sm"
                variant="outline"
                :disabled="hotkeySaving === hk.id"
                @click="saveHotKeyCombination(hk)"
              >
                保存
              </AmButton>
              <AmButton
                size="sm"
                variant="ghost"
                :disabled="hotkeySaving === hk.id"
                @click="cancelEditHotKey"
              >
                取消
              </AmButton>
            </div>
            <p v-if="hotkeyNotice[hk.id]" class="hk-notice" role="alert">
              {{ hotkeyNotice[hk.id] }}
            </p>
          </div>
        </AmCard>

        <AmCard class="card">
          <h2 class="section__title">通知与定时提醒</h2>
          <AmListRow
            bare
            title="通知权限"
            :value="permissionLabel(snapshot.capabilities.notification.permission)"
          >
            <AmButton size="sm" variant="outline" @click="requestNotificationPerm">
              授权通知
            </AmButton>
          </AmListRow>
          <AmListRow
            bare
            title="定时提醒"
            :desc="`当前 ${snapshot.capabilities.reminders.count} 条`"
          >
            <AmSwitch
              :model-value="snapshot.capabilities.reminders.enabled"
              label="定时提醒开关"
              :disabled="saving"
              @update:model-value="toggle('reminders.enabled', $event)"
            />
          </AmListRow>
          <AmListRow bare title="提醒提示音">
            <AmSwitch
              :model-value="snapshot.capabilities.reminders.sound"
              label="提醒提示音开关"
              :disabled="saving"
              @update:model-value="toggle('reminders.sound', $event)"
            />
          </AmListRow>
          <AmListRow
            v-if="snapshot.capabilities.fun"
            bare
            title="红莉栖口吻通知"
            desc="到点提醒以她的口吻通知你，关闭后恢复通用文案"
          >
            <AmSwitch
              :model-value="snapshot.capabilities.fun.notifyVoice.enabled"
              label="红莉栖口吻通知开关"
              :disabled="saving"
              @update:model-value="toggle('fun.notifyVoice.enabled', $event)"
            />
          </AmListRow>
          <AmListRow
            bare
            chevron
            title="管理提醒"
            @click="router.push({ name: 'reminders' })"
          />
        </AmCard>

        <AmCard v-if="isDesktop && snapshot.capabilities.fun?.petTouch" class="card" data-testid="pet-touch-card">
          <div class="meta-row">
            <h2 class="section__title" style="margin: 0">摄像头摸立绘</h2>
            <AmBadge :tone="petTouchBadgeTone">{{ petTouchBadgeText }}</AmBadge>
          </div>
          <AmListRow
            bare
            title="开启摄像头摸立绘（Hand-to-Pet）"
            desc="隔空伸手停留摸头、快进或捏合戳一下、滑动连摸；主窗舞台立绘与透明桌宠均支持"
          >
            <AmSwitch
              :model-value="snapshot.capabilities.fun.petTouch.enabled"
              label="摄像头摸立绘开关"
              :disabled="saving"
              @update:model-value="toggle('fun.petTouch.enabled', $event)"
            />
          </AmListRow>
          <p class="meta-sub" style="margin-top: 4px">
            隐私说明：{{ PET_TOUCH_PRIVACY_NOTE }}。
          </p>
          <p
            v-if="petTouchHasProblem"
            class="pet-restricted"
            role="status"
            data-testid="pet-touch-error"
          >
            <span class="pet-restricted__lead">摄像头状态：</span>{{ petTouchStatusText }}
          </p>
          <p v-else class="meta-sub" style="margin-bottom: 0" data-testid="pet-touch-status">
            摄像头状态：{{ petTouchStatusText }}
          </p>
          <div v-if="petTouchHasProblem" class="pet-touch-acts">
            <AmButton size="sm" variant="outline" @click="handTracking.retry()">重新检测摄像头</AmButton>
            <AmButton
              v-if="handTracking.status.value === 'denied'"
              size="sm"
              variant="ghost"
              @click="requestPerm('camera')"
            >
              申请摄像头权限
            </AmButton>
          </div>
        </AmCard>

        <AmCard v-if="isDesktop" class="card" data-testid="desktop-screen-card">
          <h2 class="section__title">看屏与输入控制</h2>
          <AmListRow
            v-if="snapshot.capabilities.fun?.screenAware"
            bare
            title="看屏轻量版「你在干嘛」"
            :desc="`${SCREEN_AWARE_PRIVACY_NOTE}。默认关；还需要用 -screen-aware 或 AMADEUS_SCREEN_AWARE=1 启动，开启后在模型调用 device.status 时读一次，不轮询、不上传`"
          >
            <AmSwitch
              :model-value="snapshot.capabilities.fun.screenAware.enabled"
              label="看屏轻量版开关"
              :disabled="saving"
              @update:model-value="toggle('fun.screenAware.enabled', $event)"
            />
          </AmListRow>
          <p v-if="snapshot.capabilities.fun?.screenAware" class="meta-sub" style="margin-top: 0">
            隐私说明：{{ SCREEN_AWARE_PRIVACY_NOTE }}。
            <template v-if="screenAwareLaunchMissing">
              当前未带 -screen-aware 启动开关，开关打开也不会读取。
            </template>
          </p>
          <div class="sub-divider" />
          <div class="meta-row" style="margin-top: 8px; margin-bottom: 4px" data-testid="screen-capture-section">
            <span class="meta__label">看屏（Screen Capture）</span>
            <AmBadge :tone="screenCaptureGate.badgeTone">{{ screenCaptureGate.badgeText }}</AmBadge>
          </div>
          <AmListRow
            bare
            title="允许主动看屏"
            :desc="screenCaptureGate.desc"
          >
            <AmSwitch
              :model-value="snapshot.capabilities.screenCapture.enabled"
              label="看屏开关"
              :disabled="saving || (!snapshot.capabilities.screenCapture.supported && !snapshot.capabilities.screenCapture.enabled)"
              @update:model-value="toggle('screenCapture.enabled', $event)"
            />
          </AmListRow>
          <p class="meta-sub" style="margin-top: 2px">
            隐私说明：{{ SCREEN_CAPTURE_PRIVACY_NOTE }}。
          </p>
          <p
            v-if="!snapshot.capabilities.screenCapture.supported"
            class="pet-restricted"
            role="status"
            data-testid="screen-capture-unsupported"
          >
            <span class="pet-restricted__lead">暂不可用：</span>{{ screenCaptureGate.disabledReason }}
          </p>
          <p
            v-else-if="screenCaptureGate.permissionDenied"
            class="pet-restricted"
            role="status"
            data-testid="screen-capture-denied"
          >
            <span class="pet-restricted__lead">缺少权限：</span>{{ screenCaptureGate.desc }}
          </p>
          <div class="screen-capture-acts">
            <AmButton
              size="sm"
              variant="outline"
              data-testid="screen-capture-look-btn"
              :disabled="!screenCaptureGate.canLookOnce || screenCapturing"
              @click="lookOnceAtScreen"
            >
              {{ screenCapturing ? '截屏中…' : '让她看一次' }}
            </AmButton>
            <AmButton
              v-if="screenCaptureGate.permissionDenied"
              size="sm"
              variant="ghost"
              @click="openPermSettings('screenRecording')"
            >
              打开屏幕录制设置
            </AmButton>
            <span
              v-if="!screenCaptureGate.canLookOnce"
              class="meta-sub"
              style="margin: 0"
              data-testid="screen-capture-disabled-hint"
            >
              {{ screenCaptureGate.disabledReason }}
            </span>
          </div>
          <p
            v-if="screenCaptureError"
            class="hk-notice"
            role="alert"
            style="margin-top: 6px; margin-bottom: 6px"
            data-testid="screen-capture-error"
          >
            {{ screenCaptureError }}
          </p>
          <div class="sub-divider" />
          <AmListRow
            bare
            title="输入控制（Input Control）"
            :desc="snapshot.capabilities.inputControl.supported ? '已就绪' : 'P3-P2 未交付 · 暂不可开启'"
          >
            <AmSwitch
              :model-value="snapshot.capabilities.inputControl.enabled"
              label="输入控制开关"
              :disabled="saving || !snapshot.capabilities.inputControl.supported"
              @update:model-value="toggle('inputControl.enabled', $event)"
            />
          </AmListRow>
        </AmCard>

        <AmCard v-if="!isDesktop" class="card" data-testid="mobile-companion-card">
          <h2 class="section__title">移动端互动与陪伴</h2>
          <p class="meta-sub" style="margin-bottom: 8px">
            当前已就绪：主舞台轻点立绘（点头部摸摸头、点脸颊/肩部三连戳与触觉反馈）、书桌↔休息角快切、她主动来电、定时提醒与 S;G 彩蛋原声图鉴。
          </p>
          <p class="meta-sub" style="margin-bottom: 8px">
            桌面透明桌宠、摄像头隔空摸立绘与看屏陪玩仅在桌面端提供；手机悬浮窗与桌面小组件将在后续版本接入。
          </p>
          <AmListRow
            bare
            chevron
            title="舞台交互设置"
            desc="管理轻点立绘互动、闲时小动作与场景"
            @click="router.push({ name: 'stage-settings' })"
          />
          <AmListRow
            bare
            chevron
            title="权限与保活引导"
            desc="检查锁屏来电、精确闹钟与后台保活开关"
            @click="router.push({ name: 'permissions' })"
          />
        </AmCard>

        <AmCard class="card">
          <h2 class="section__title">系统权限</h2>
          <div v-for="p in permissionRows" :key="p.name" class="perm-item">
            <div class="perm-item__info">
              <span class="perm-item__name">{{ p.label }}</span>
              <span class="perm-item__status num">{{ p.statusText }}</span>
            </div>
            <div class="perm-item__acts">
              <AmButton size="sm" variant="outline" @click="requestPerm(p.name)">申请</AmButton>
              <AmButton size="sm" variant="ghost" @click="openPermSettings(p.name)">设置</AmButton>
            </div>
          </div>
        </AmCard>
        </div>
      </template>
    </div>
    <AmFooterNote>
      {{ isDesktop
        ? '仅本机生效 · 能力与热键保存在本地，API Key 存于系统钥匙串'
        : '仅本机生效 · 能力配置保存在本机，API Key 存于系统安全存储' }}
    </AmFooterNote>
    <AmNavDrawer />
  </div>
</template>

<style scoped>
.card { margin-bottom: 0; }
.section__title { margin: 0 0 10px; font-size: 14.5px; font-weight: 600; line-height: 1.3; color: var(--text-hi); }
.meta-row { display: flex; align-items: center; justify-content: space-between; gap: 10px; margin-bottom: 10px; }
.meta__label { font-size: 13.5px; font-weight: 500; color: var(--text); }
.meta-sub { font-size: 11.5px; line-height: 1.5; color: var(--text-2); margin: 0 0 10px; word-break: break-word; }
/* 桌宠受限原因：显眼一行（琥珀色告警），不再挤在徽章下被裁掉 */
.pet-restricted {
  margin: 0 0 10px;
  padding: 7px 10px;
  border: 1px solid rgba(255, 196, 18, 0.38);
  border-radius: var(--r-badge);
  background: rgba(255, 196, 18, 0.08);
  font-size: 12px;
  line-height: 1.55;
  color: var(--amber);
  word-break: break-word;
  cursor: help;
}
.pet-restricted__lead { font-weight: 600; }
.pet-seg {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 2px;
  border: 1px solid var(--line);
  border-radius: var(--r-pill);
  background: var(--surface);
}
.pet-seg__btn {
  min-height: 26px;
  padding: 0 10px;
  border-radius: var(--r-pill);
  font-size: 11.5px;
  color: var(--text-2);
  cursor: pointer;
  transition: background-color var(--t-fast) ease-out, color var(--t-fast) ease-out;
}
@media (hover: hover) {
  .pet-seg__btn:not(:disabled):hover {
    color: var(--gold);
  }
}
.pet-seg__btn--active {
  background: var(--gold);
  color: var(--bg-bar);
  font-weight: 600;
}
.pet-seg__btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
.perm-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 11px 0;
  border-bottom: 1px solid var(--line);
}
.perm-item:last-child { border-bottom: none; padding-bottom: 2px; }
.perm-item__info { display: flex; flex-direction: column; align-items: flex-start; gap: 4px; min-width: 0; }
.perm-item__name { font-size: 13.5px; font-weight: 500; color: var(--text); }
.perm-item__status { font-size: 11.5px; color: var(--text-2); }
.perm-item__acts { display: flex; align-items: center; gap: 8px; flex: 0 0 auto; }
.kbd {
  display: inline-block;
  padding: 2px 7px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-badge);
  background: var(--surface);
  font-size: 11px;
  line-height: 1.4;
  color: var(--gold);
}
.sub-divider {
  height: 1px;
  margin: 8px 0 4px;
  background: var(--line);
}
.bubble-cfg {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: 8px;
  margin-top: 8px;
}
.bubble-cfg__field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  flex: 1 1 130px;
  min-width: 0;
  font-size: 11px;
  color: var(--text-2);
}
.bubble-cfg__field--num {
  flex: 0 0 78px;
}
.bubble-cfg__input {
  height: 32px;
  padding: 0 9px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  background: var(--surface);
  color: var(--text);
  font-size: 12px;
  min-width: 0;
  width: 100%;
  box-sizing: border-box;
}
.bubble-cfg__input:focus {
  border-color: var(--gold);
  outline: none;
}
.perm-item--stack {
  flex-direction: column;
  align-items: stretch;
  gap: 8px;
}
.perm-item__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.hk-edit {
  display: flex;
  align-items: center;
  gap: 6px;
}
.hk-notice {
  margin: 0;
  font-size: 11.5px;
  line-height: 1.4;
  color: var(--crimson);
}
.pet-touch-acts,
.screen-capture-acts {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 6px;
}
</style>
