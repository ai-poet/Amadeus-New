<script setup lang="ts">
import { BatteryCharging, Bell, Camera, Clock, Eye, Layers, MessageSquare, Mic, RotateCw } from 'lucide-vue-next';
import { computed, onMounted, onUnmounted, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import { AmBadge, AmButton, AmCard, AmSectionTitle, AmStatusBar, AmSwitch } from '@/app/components/am';
import { getOemProfile } from '@/app/platform/audioBackground';
import { toast } from '@/app/platform/feedback';
import { getMediaDevices, MEDIA_UNAVAILABLE, microphonePermission, openMicrophone } from '@/app/platform/media';
import { onAppStateChange } from '@/app/platform/native';
import {
  getOverlayPermission,
  getVideoWatchStatus,
  nsgoCall,
  openOverlaySettings,
  openUsageStatsSettings,
} from '@/app/platform/nsgo';
import {
  supportsPermissionGuideKey,
  supportsToolPermissionKey,
  usePlatformCapabilities,
  type PermissionGuideKey,
} from '@/app/platform/platformCapabilities';
import { markPermissionsSeen } from '@/app/platform/onboarding';
import { PERMISSION_CATALOG, useAmPermissionStore } from '@/app/stores/permissions';

/**
 * 权限引导。
 *
 * 文案一律用「她拿去做什么」的口吻，而不是罗列 Android 权限名 ——
 * 用户不关心 POST_NOTIFICATIONS，只关心关掉之后会失去什么。
 *
 * 锁屏全屏显示与精确闹钟是 Android 12+ 的两道单独闸门，必须跳系统设置页，
 * 无法用运行时弹窗拿到，所以单独标出来。
 *
 * 平台差异：fullscreen / exact-alarm / battery / autostart 四项是 Android
 * 语义（iOS 没有这些闸门），iOS 上不渲染。autostart 的文案按厂商定制
 * （dontkillmyapp 的做法）——「小米、华为、OPPO」这种大杂烩文案等于没说。
 */
const router = useRouter();

// 能力授权（她的 MCP 工具开关）原来混在能力页里 —— 「系统给应用的权限」
// 与「你给她的授权」本质是同一件事，收拢到这一页统一管理。
// 注意：系统权限四项在 iOS 会被过滤，能力授权与平台无关，两个平台都显示。
const perms = useAmPermissionStore();

type State = 'granted' | 'denied' | 'unknown';

interface Item {
  key: PermissionGuideKey;
  icon: typeof Bell;
  label: string;
  desc: string;
  /** 需要跳系统设置页而不是弹运行时对话框 */
  viaSettings?: boolean;
  state: State;
}

function buildInitialItems(): Item[] {
  return [
  {
    key: 'mic',
    icon: Mic,
    label: '麦克风',
    desc: '听你说话。关掉就只能打字。',
    state: 'unknown',
  },
  {
    key: 'notify',
    icon: Bell,
    label: '通知',
    desc: '她主动找你时的唯一通道。',
    state: 'unknown',
  },
  {
    key: 'camera',
    icon: Camera,
    label: '摄像头',
    desc: '你说「看看这个」时用。不用时不会打开。',
    state: 'unknown',
  },
  {
    key: 'fullscreen',
    icon: Clock,
    label: '锁屏上全屏显示',
    desc: '来电界面需要。没有它，闹钟只是一条普通通知。',
    viaSettings: true,
    state: 'unknown',
  },
  {
    key: 'exact-alarm',
    icon: Clock,
    label: '精确闹钟',
    desc: '让 07:00 闹钟与「她主动来电」离线兜底准时响起；未开启时在省电（Doze）模式下会降级为非精确唤醒，可能延迟数分钟。',
    viaSettings: true,
    state: 'unknown',
  },
  {
    key: 'battery',
    icon: BatteryCharging,
    label: '不受电池优化限制',
    desc: '不豁免的话，锁屏几分钟后系统会把她的后台连接掐掉。',
    viaSettings: true,
    state: 'unknown',
  },
  {
    key: 'autostart',
    icon: RotateCw,
    label: '自启动',
    // 这一项拿不到状态：厂商没有公开查询接口，只能提供跳转。
    // 具体文案在 onMounted 按厂商替换（见 OEM_AUTOSTART_DESC）
    desc: '部分手机需要单独允许自启动。系统查不到它的状态，请自行确认。',
    viaSettings: true,
    state: 'unknown',
  },
  {
    key: 'overlay',
    icon: Layers,
    label: '悬浮窗（显示在其他应用上层）',
    desc: '开启后她可以以迷你立绘浮在桌面或其他应用上方陪你。',
    viaSettings: true,
    state: 'unknown',
  },
  {
    key: 'usage-stats',
    icon: Eye,
    label: '使用情况访问权限（刷视频提醒）',
    desc: '仅识别当前前台短视频应用包名与停留时长，不读取任何画面或内容。',
    viaSettings: true,
    state: 'unknown',
  },
  ];
}

const items = ref<Item[]>(buildInitialItems());

/** dontkillmyapp 式厂商定制引导：泛泛的「部分手机」等于没说 */
const OEM_AUTOSTART_DESC: Record<string, string> = {
  xiaomi: '小米/红米：安全中心里打开「自启动」。系统查不到状态，开没开只有你知道。',
  huawei: '华为/荣耀：「应用启动管理」改为手动，自启动/关联启动/后台活动三个全开。',
  oppo: 'OPPO/真我：打开「允许自启动」，省电策略选「允许后台运行」。',
  oneplus: '一加：打开「允许自启动」，电池优化改为「不优化」。',
  vivo: 'vivo/iQOO：允许「后台高耗电」，并加入自启动白名单。',
  samsung: '三星：把 Amadeus 加入「不受监控的应用」，别让它进入深度休眠。',
  meizu: '魅族：手机管家的权限管理里允许「后台运行」。',
};

const busy = ref('');
const caps = usePlatformCapabilities();
const showAndroidGates = computed(
  () => caps.value.mobileLockScreenCall || caps.value.mobileExactAlarm || caps.value.mobileBackgroundKeepAlive,
);
const visiblePermissionCatalog = computed(() =>
  PERMISSION_CATALOG.filter((p) => supportsToolPermissionKey(caps.value, p.key)),
);

function mapNsgoPermState(status?: string): State {
  if (status === 'granted' || status === 'not-gated' || status === 'limited') return 'granted';
  if (status === 'denied') return 'denied';
  return 'unknown';
}

let initializedForAndroidHost: boolean | null = null;
let probeInFlight = false;

async function probe() {
  if (probeInFlight) return;
  probeInFlight = true;
  try {
    const c = caps.value;
    if (initializedForAndroidHost !== c.hasAndroidHost) {
      initializedForAndroidHost = c.hasAndroidHost;
      // 仅保留当前平台能力矩阵支持的权限项，不在桌面 / iOS / Web 渲染无效的 Android 闸门
      items.value = buildInitialItems().filter((it) => supportsPermissionGuideKey(c, it.key));
      if (c.mobileBackgroundKeepAlive) {
        const oem = await getOemProfile();
        const autostart = items.value.find((it) => it.key === 'autostart');
        if (autostart) {
          if (!oem.hasAutostartPage && !OEM_AUTOSTART_DESC[oem.vendor]) {
            // 原生 ROM（Pixel 等）没有这道闸门，别让用户找一个不存在的开关
            items.value = items.value.filter((it) => it.key !== 'autostart');
          } else if (OEM_AUTOSTART_DESC[oem.vendor]) {
            autostart.desc = OEM_AUTOSTART_DESC[oem.vendor];
          }
        }
        // MIUI 独有的「后台弹出界面」：不开它 full-screen 来电永远弹不出来
        if (oem.vendor === 'xiaomi' && !items.value.some((it) => it.key === 'popup')) {
          items.value.push({
            key: 'popup',
            icon: MessageSquare,
            label: '后台弹出界面',
            desc: '小米独有的一道闸门。不开的话她的来电界面会被 MIUI 拦下来。',
            viaSettings: true,
            state: 'unknown',
          });
        }
      }
    }
    for (const it of items.value) {
      if (it.key === 'mic') {
        if (c.inNsgo) {
          const r = await nsgoCall<{ status?: string }>('permission.status', { name: 'microphone' }).catch(() => null);
          it.state = r ? mapNsgoPermState(r.status) : await microphonePermission();
        } else {
          it.state = await microphonePermission();
        }
      } else if (it.key === 'notify') {
        if (c.inNsgo) {
          const r = await nsgoCall<{ status?: string }>('notification.permission').catch(() => null);
          it.state = mapNsgoPermState(r?.status);
        } else if (typeof Notification !== 'undefined') {
          it.state =
            Notification.permission === 'granted'
              ? 'granted'
              : Notification.permission === 'denied'
                ? 'denied'
                : 'unknown';
        }
      } else if (it.key === 'camera') {
        if (c.inNsgo) {
          const r = await nsgoCall<{ status?: string }>('permission.status', { name: 'camera' }).catch(() => null);
          it.state = mapNsgoPermState(r?.status);
        } else if (typeof navigator !== 'undefined' && navigator.permissions?.query) {
          const p = await navigator.permissions.query({ name: 'camera' as PermissionName }).catch(() => null);
          it.state = p?.state === 'granted' ? 'granted' : p?.state === 'denied' ? 'denied' : 'unknown';
        }
      } else if (it.key === 'exact-alarm' || it.key === 'fullscreen') {
        // 这两项是可查的（AlarmPlugin.getCapabilities），进页面就该显示真实状态，
        // 而不是让用户对着「未知」去点一遍才知道
        const { NativeAlarm } = await import('@/app/platform/nativeAlarm');
        const capsRes = await NativeAlarm.getCapabilities().catch(() => null);
        if (capsRes) {
          it.state =
            (it.key === 'exact-alarm' ? capsRes.exactAlarm : capsRes.fullScreenIntent) ? 'granted' : 'denied';
        }
      } else if (it.key === 'battery') {
        const { AudioBackground } = await import('@/app/platform/audioBackground');
        const r = await AudioBackground.isBatteryOptimizationExempt().catch(() => null);
        if (r) it.state = r.exempt ? 'granted' : 'denied';
      } else if (it.key === 'overlay') {
        const r = await getOverlayPermission().catch(() => null);
        if (r) it.state = mapNsgoPermState(r.status);
      } else if (it.key === 'usage-stats') {
        const r = await getVideoWatchStatus().catch(() => null);
        if (r) it.state = mapNsgoPermState(r.permission);
      }
      // autostart 没有查询接口，保持 unknown —— 装作知道比诚实地不知道更糟
    }
  } finally {
    probeInFlight = false;
  }
}

watch(
  () => caps.value.hasAndroidHost,
  (ready, prev) => {
    if (ready !== prev) void probe();
  },
);

let offAppState: (() => void) | null = null;
function onVisibilityProbe() {
  if (typeof document !== 'undefined' && document.visibilityState === 'visible') {
    void probe();
  }
}
function onFocusProbe() {
  void probe();
}

onMounted(probe);

onMounted(() => {
  offAppState = onAppStateChange((active) => {
    if (active) void probe();
  });
  if (typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', onVisibilityProbe);
  }
  if (typeof window !== 'undefined') {
    window.addEventListener('focus', onFocusProbe);
  }
});

onUnmounted(() => {
  offAppState?.();
  if (typeof document !== 'undefined') {
    document.removeEventListener('visibilitychange', onVisibilityProbe);
  }
  if (typeof window !== 'undefined') {
    window.removeEventListener('focus', onFocusProbe);
  }
});

async function request(it: Item) {
  busy.value = it.key;
  const inNsgo = caps.value.inNsgo;
  try {
    if (it.key === 'mic') {
      if (inNsgo) {
        const r = await nsgoCall<{ status?: string }>('permission.request', { name: 'microphone' }).catch(() => null);
        if (r) {
          it.state = mapNsgoPermState(r.status);
          if (it.state === 'denied') toast('麦克风权限被拒绝，请在系统设置中开启', 'error');
          return;
        }
      }
      try {
        const stream = await openMicrophone();
        stream.getTracks().forEach((track) => track.stop());
        it.state = 'granted';
      } catch (e) {
        toast(e instanceof Error ? e.message : '麦克风启动失败，请重试', 'error');
        it.state = await microphonePermission();
      }
    } else if (it.key === 'notify') {
      if (inNsgo) {
        const r = await nsgoCall<{ status?: string }>('notification.request').catch(() => null);
        it.state = mapNsgoPermState(r?.status);
      } else if (typeof Notification !== 'undefined') {
        const p = await Notification.requestPermission().catch(() => 'denied');
        it.state = p === 'granted' ? 'granted' : 'denied';
      }
    } else if (it.key === 'camera') {
      if (inNsgo) {
        const r = await nsgoCall<{ status?: string }>('permission.request', { name: 'camera' }).catch(() => null);
        it.state = mapNsgoPermState(r?.status);
      } else {
        const md = getMediaDevices();
        if (!md) return toast(MEDIA_UNAVAILABLE, 'error');
        try {
          const stream = await md.getUserMedia({ video: true });
          stream.getTracks().forEach((track) => track.stop());
          it.state = 'granted';
        } catch {
          it.state = 'denied';
        }
      }
    } else if (it.key === 'exact-alarm' || it.key === 'fullscreen') {
      // 这两项没有运行时弹窗，只能跳到系统设置页让用户自己开。
      // 跳转由 AmadeusAlarm 插件提供（AlarmPlugin.openExactAlarmSettings /
      // openFullScreenIntentSettings），Web 上是空实现。
      const { NativeAlarm } = await import('@/app/platform/nativeAlarm');
      if (it.key === 'exact-alarm') await NativeAlarm.openExactAlarmSettings().catch(() => {});
      else await NativeAlarm.openFullScreenIntentSettings().catch(() => {});

      // 用户可能在设置页里开了也可能没开，回来重新读一次真实状态，
      // 而不是乐观地标成已授权
      const caps = await NativeAlarm.getCapabilities().catch(() => null);
      if (caps) {
        it.state =
          (it.key === 'exact-alarm' ? caps.exactAlarm : caps.fullScreenIntent)
            ? 'granted'
            : 'denied';
      }
    } else if (it.key === 'battery') {
      // 系统弹的是标准对话框，返回后能立刻读到真实结果
      const { AudioBackground } = await import('@/app/platform/audioBackground');
      await AudioBackground.requestBatteryOptimizationExemption().catch(() => {});
      const r = await AudioBackground.isBatteryOptimizationExempt().catch(() => null);
      if (r) it.state = r.exempt ? 'granted' : 'denied';
    } else if (it.key === 'autostart') {
      // 厂商自启动没有公开的查询接口，只能把用户送到那一页，
      // 开没开只有他自己知道 —— 所以状态保持 unknown，不假装知道
      const { AudioBackground } = await import('@/app/platform/audioBackground');
      await AudioBackground.openManufacturerBatterySettings().catch(() => {});
    } else if (it.key === 'popup') {
      const { AudioBackground } = await import('@/app/platform/audioBackground');
      await AudioBackground.openBackgroundPopupSettings().catch(() => {});
    } else if (it.key === 'overlay') {
      await openOverlaySettings(true).catch(() => {});
      const r = await getOverlayPermission().catch(() => null);
      if (r) it.state = mapNsgoPermState(r.status);
    } else if (it.key === 'usage-stats') {
      await openUsageStatsSettings().catch(() => {});
      const r = await getVideoWatchStatus().catch(() => null);
      if (r) it.state = mapNsgoPermState(r.permission);
    }
  } finally {
    busy.value = '';
  }
}

const done = () => {
  // 看过一次就不再拦路；设置页保留「权限与保活」入口可随时回来。
  // 从设置页进来的有历史可退，首启流程没有 —— 落点不同
  markPermissionsSeen();
  if (window.history.state?.back) {
    router.back();
    return;
  }
  return router.replace({ name: 'chat' });
};
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <header class="page__header">
        <div>
          <p class="page__eyebrow">Access · Permissions</p>
          <h1 class="page__title">她需要这些</h1>
        </div>
        <AmButton variant="chip" class="page__skip" @click="done">稍后设置</AmButton>
      </header>
      <!-- 授权开关已从能力页迁到本页下方，文案不能再指向「能力」 -->
      <p class="page__sub">每一项都可以之后回到这里单独调整。</p>

      <div class="page__list">
        <AmCard
          v-for="it in items"
          :key="it.key"
          :variant="it.viaSettings && it.state !== 'granted' ? 'emphasis' : 'base'"
        >
          <div class="row">
            <component :is="it.icon" :size="17" class="row__icon" />
            <div class="row__main">
              <div class="row__label">{{ it.label }}</div>
              <div class="row__desc">{{ it.desc }}</div>
            </div>
            <AmBadge v-if="it.state === 'granted'" tone="success">已授权</AmBadge>
            <div v-else-if="it.state === 'denied' && it.viaSettings" class="row__acts">
              <AmBadge tone="danger">未开启</AmBadge>
              <button class="row__go" :disabled="busy === it.key" @click="request(it)">
                去开启
              </button>
            </div>
            <AmBadge v-else-if="it.state === 'denied'" tone="danger">已拒绝</AmBadge>
            <button v-else class="row__go" :disabled="busy === it.key" @click="request(it)">
              {{ it.viaSettings ? '去开启' : '授权' }}
            </button>
          </div>
        </AmCard>
      </div>

      <AmCard v-if="showAndroidGates" variant="hint" data-testid="permissions-hint-android">
        「锁屏上全屏显示」与「精确闹钟」是系统单独管的两道闸门（闹钟与「她主动来电」都会用到），
        需要在设置页里手动打开，应用无法代劳。
      </AmCard>
      <AmCard v-else-if="caps.isIOS" variant="hint" data-testid="permissions-hint-ios">
        iOS 上她的来电以通知形式送达：点开通知就能接通。请保持通知权限开启。
      </AmCard>
      <AmCard v-else-if="caps.isDesktop" variant="hint" data-testid="permissions-hint-desktop">
        桌面端支持麦克风、摄像头与系统通知权限；如需管理桌宠、全局快捷键或看屏能力，可前往「系统能力」页。
      </AmCard>
      <AmCard v-else variant="hint" data-testid="permissions-hint-web">
        网页端使用浏览器的麦克风、摄像头与通知权限；跨应用悬浮窗与锁屏来电仅在客户端支持。
      </AmCard>

      <AmSectionTitle class="page__grants">能力授权</AmSectionTitle>
      <div class="page__list">
        <AmCard v-for="p in visiblePermissionCatalog" :key="p.key">
          <div class="row">
            <div class="row__main">
              <div class="row__label">{{ p.label }}</div>
              <div class="row__desc" :class="{ 'row__desc--warn': p.danger }">{{ p.desc }}</div>
            </div>
            <AmSwitch
              :model-value="perms.isGranted(p.key)"
              :label="p.label"
              @update:model-value="perms.toggle(p.key)"
            />
          </div>
        </AmCard>
      </div>
    </div>
  </div>
</template>

<style scoped>
.page__body {
  padding: 0 20px 20px;
  scroll-padding-top: 88px;
  display: flex;
  flex-direction: column;
}

.page__header {
  position: sticky;
  top: 0;
  z-index: 1;
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-inline: -20px;
  padding: 28px 20px 6px;
  background: var(--bg);
}

.page__header .page__skip {
  flex-shrink: 0;
  min-height: 44px;
  border-radius: var(--r-pill);
  font-size: 12px;
}

.page__eyebrow {
  margin: 0 0 6px;
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: var(--ls-section);
  text-transform: uppercase;
  color: var(--gold-dim);
}
.page__title { margin: 0; font-size: 22px; font-weight: 500; }
.page__sub { margin: 0 0 22px; font-size: 12px; line-height: 1.8; color: var(--text-2); }

.page__list { display: flex; flex-direction: column; gap: 8px; margin-bottom: 14px; }

.row { display: flex; align-items: center; gap: 11px; }
.row__icon { color: var(--gold-dim); flex: 0 0 auto; }
.row__main { flex: 1; min-width: 0; }
.row__label { font-size: 13px; color: var(--text); }
.row__desc { margin-top: 4px; font-size: 11px; line-height: 1.6; color: var(--text-2); text-wrap: pretty; }
/* 危险项（如拨号）的说明用绯红警示，与能力页迁移前的样式语义一致 */
.row__desc--warn { color: var(--crimson); }

/* 系统权限的 hint 卡与能力授权段之间要留出呼吸 */
.page__grants { margin-top: 22px; }

.row__go {
  flex: 0 0 auto;
  padding: 3px 8px;
  border-radius: var(--r-badge);
  background: var(--gold);
  color: var(--bg-bar);
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.12em;
}
.row__go:disabled { opacity: 0.5; }
.row__acts { display: flex; align-items: center; gap: 6px; flex: 0 0 auto; }
</style>
