<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue';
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
  permissionLabel,
  permissionNameLabel,
  type SystemCapabilityToggleKey,
  toggleCapabilityPatch,
} from '@/app/platform/nsgoSystem';

const router = useRouter();
const supported = isNsgoHost();
const isDesktop = isNsgoDesktop();

const loading = ref(false);
const saving = ref(false);
const snapshot = ref<SystemCapabilitiesSnapshot | null>(null);
const petStatus = ref<NsgoPetStatus | null>(null);
const petSaving = ref(false);
const hotkeySaving = ref('');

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
      return '当前会话不支持';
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

async function updatePet(patch: {
  action?: 'show' | 'hide' | 'toggle' | 'update';
  alwaysOnTop?: boolean;
  allWorkspaces?: boolean;
  clickThroughLocked?: boolean;
}) {
  if (!isDesktop || petSaving.value) return;
  petSaving.value = true;
  try {
    petStatus.value = await controlDesktopPet({
      action: patch.action ?? 'update',
      alwaysOnTop: patch.alwaysOnTop,
      allWorkspaces: patch.allWorkspaces,
      clickThroughLocked: patch.clickThroughLocked,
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
  try {
    await nsgoCall('hotkeys.update', { id: hk.id, enabled });
    await load();
  } catch (e) {
    toast(e instanceof Error ? e.message : '更新全局热键失败', 'error');
  } finally {
    hotkeySaving.value = '';
  }
}

const PERMISSION_KEYS = [
  'microphone',
  'camera',
  'notifications',
  'screenRecording',
  'accessibility',
  'inputMonitoring',
] as const;

const permissionRows = computed(() => {
  const perms = snapshot.value?.permissions ?? {};
  return PERMISSION_KEYS.map((name) => ({
    name,
    label: permissionNameLabel(name),
    status: perms[name] ?? 'unknown',
    statusText: permissionLabel(perms[name]),
  }));
});

let loadSeq = 0;
async function load() {
  if (!supported) return;
  const seq = ++loadSeq;
  loading.value = true;
  try {
    const snap = await fetchSystemCapabilities();
    if (seq === loadSeq) snapshot.value = snap;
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
  saving.value = true;
  try {
    snapshot.value = await updateSystemCapabilities(toggleCapabilityPatch(key, value));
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
      <AmPageHeader title="系统能力" eyebrow="Desktop · System">
        <template #action>
          <button class="page__back" @click="router.back()">返回</button>
        </template>
      </AmPageHeader>

      <AmCard v-if="!supported" variant="hint" class="card">
        当前环境不支持系统能力管理（仅 NSGo 桌面端可用）。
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

        <AmCard v-if="isDesktop" class="card">
          <div class="meta-row">
            <h2 class="section__title" style="margin: 0">桌面透明桌宠</h2>
            <AmBadge :tone="petStatus?.supported ? (petStatus.visible ? 'success' : 'neutral') : 'amber'">
              {{ !petStatus?.supported ? '受限' : (petStatus.visible ? '显示中' : '已隐藏') }}
            </AmBadge>
          </div>
          <p v-if="petStatus && !petStatus.supported && petStatus.reason" class="meta-sub">
            {{ petStatus.reason }}
          </p>
          <AmListRow bare title="显示透明桌宠" desc="像素级透明穿透、呼吸眨眼与口型同步">
            <AmSwitch
              :model-value="Boolean(petStatus?.visible)"
              label="显示透明桌宠"
              :disabled="petSaving || !petStatus?.supported"
              @update:model-value="(v) => updatePet({ action: v ? 'show' : 'hide' })"
            />
          </AmListRow>
          <AmListRow bare title="始终置顶">
            <AmSwitch
              :model-value="petStatus?.alwaysOnTop ?? true"
              label="桌宠始终置顶"
              :disabled="petSaving || !petStatus?.supported"
              @update:model-value="(v) => updatePet({ alwaysOnTop: v })"
            />
          </AmListRow>
          <AmListRow bare title="全桌面空间跟随">
            <AmSwitch
              :model-value="petStatus?.allWorkspaces ?? true"
              label="全桌面跟随"
              :disabled="petSaving || !petStatus?.supported"
              @update:model-value="(v) => updatePet({ allWorkspaces: v })"
            />
          </AmListRow>
          <AmListRow bare title="锁定鼠标穿透" desc="防误触，锁定时可在此处或托盘解锁">
            <AmSwitch
              :model-value="Boolean(petStatus?.clickThroughLocked)"
              label="锁定鼠标穿透"
              :disabled="petSaving || !petStatus?.supported"
              @update:model-value="(v) => updatePet({ clickThroughLocked: v })"
            />
          </AmListRow>
        </AmCard>

        <AmCard v-if="isDesktop && snapshot.capabilities.hotkeys?.length" class="card">
          <h2 class="section__title">全局快捷键</h2>
          <div v-for="hk in snapshot.capabilities.hotkeys" :key="hk.id" class="perm-item">
            <div class="perm-item__info">
              <span class="perm-item__name">{{ hk.label }}</span>
              <kbd class="kbd num">{{ hk.combination }}</kbd>
            </div>
            <div class="perm-item__acts">
              <AmBadge :tone="hotkeyStateTone(hk.state)">{{ hotkeyStateLabel(hk.state) }}</AmBadge>
              <AmSwitch
                :model-value="hk.enabled"
                :label="`启用 ${hk.label}`"
                :disabled="hotkeySaving === hk.id"
                @update:model-value="(v) => toggleHotKey(hk, v)"
              />
            </div>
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
            bare
            chevron
            title="管理提醒"
            @click="router.push({ name: 'reminders' })"
          />
        </AmCard>

        <AmCard class="card">
          <h2 class="section__title">看屏与输入控制</h2>
          <AmListRow
            bare
            title="看屏（Screen Capture）"
            :desc="snapshot.capabilities.screenCapture.supported ? '已就绪' : 'P3-P1 未交付'"
          >
            <AmSwitch
              :model-value="snapshot.capabilities.screenCapture.enabled"
              label="看屏开关"
              :disabled="saving"
              @update:model-value="toggle('screenCapture.enabled', $event)"
            />
          </AmListRow>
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
    <AmFooterNote>仅本机生效 · 能力与热键保存在本地，API Key 存于系统钥匙串</AmFooterNote>
    <AmNavDrawer />
  </div>
</template>

<style scoped>
.card { margin-bottom: 0; }
.section__title { margin: 0 0 10px; font-size: 14.5px; font-weight: 600; line-height: 1.3; color: var(--text-hi); }
.meta-row { display: flex; align-items: center; justify-content: space-between; gap: 10px; margin-bottom: 10px; }
.meta__label { font-size: 13.5px; font-weight: 500; color: var(--text); }
.meta-sub { font-size: 11.5px; line-height: 1.5; color: var(--text-2); margin: 0 0 10px; word-break: break-word; }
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
</style>
