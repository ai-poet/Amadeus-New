<script setup lang="ts">
import {
  BatteryCharging,
  Bell,
  Camera,
  Clock,
  Eye,
  Layers,
  MessageSquare,
  Mic,
  RotateCw,
  ShieldCheck,
} from 'lucide-vue-next';
import { computed, onMounted, onUnmounted, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import { AmBadge, AmButton, AmCard, AmListRow, AmSectionTitle, AmStatusBar, AmSwitch } from '@/app/components/am';
import { getOemProfile } from '@/app/platform/audioBackground';
import { toast } from '@/app/platform/feedback';
import { getMediaDevices, MEDIA_UNAVAILABLE, microphonePermission, openMicrophone } from '@/app/platform/media';
import { onAppStateChange } from '@/app/platform/native';
import {
  getMobileScreenStatus,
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
const mobileScreenEnabled = ref<boolean | null>(null);
const videoWatchEnabled = ref<boolean | null>(null);
const showAndroidGates = computed(
  () => caps.value.mobileLockScreenCall || caps.value.mobileExactAlarm || caps.value.mobileBackgroundKeepAlive,
);
const visiblePermissionCatalog = computed(() =>
  PERMISSION_CATALOG.filter((p) => supportsToolPermissionKey(caps.value, p.key)),
);

/** 厂商自启动与 MIUI 后台弹出没有系统查询接口，不计入「缺失项」自动计数 */
const MANUAL_ONLY_PERM_KEYS = new Set<PermissionGuideKey>(['autostart', 'popup']);

const checkableItems = computed(() =>
  items.value.filter((it) => !MANUAL_ONLY_PERM_KEYS.has(it.key)),
);
const grantedCheckableCount = computed(
  () => checkableItems.value.filter((it) => it.state === 'granted').length,
);
const missingCheckableItems = computed(() =>
  checkableItems.value.filter((it) => it.state !== 'granted'),
);
const firstMissingItem = computed<Item | null>(() => missingCheckableItems.value[0] ?? null);
const manualCheckCount = computed(() => items.value.length - checkableItems.value.length);

function itemStateOf(permKey: PermissionGuideKey): State {
  return items.value.find((it) => it.key === permKey)?.state ?? 'unknown';
}

async function requestByPermKey(permKey: PermissionGuideKey) {
  const target = items.value.find((it) => it.key === permKey);
  if (!target) {
    toast('当前设备暂不支持直接拉起此权限设置', 'info', 4000);
    return;
  }
  await request(target);
}

interface MobileFeatureEntry {
  id: 'overlay-pet' | 'screen-look' | 'realtime-voice' | 'video-watch' | 'battery-keepalive';
  permKey?: PermissionGuideKey;
  title: string;
  desc: string;
  badgeText: string;
  badgeTone: 'success' | 'gold' | 'amber' | 'danger' | 'neutral';
  needsAction: boolean;
  primaryLabel: string;
  primaryAction: () => unknown;
  secondaryLabel?: string;
  secondaryAction?: () => unknown;
}

const mobileFeatures = computed<MobileFeatureEntry[]>(() => {
  const c = caps.value;
  if (!c.isMobile) return [];
  const list: MobileFeatureEntry[] = [];

  if (c.mobileOverlayPet) {
    const ov = itemStateOf('overlay');
    const granted = ov === 'granted';
    list.push({
      id: 'overlay-pet',
      permKey: 'overlay',
      title: '悬浮窗陪伴',
      desc: '让她以迷你立绘浮在桌面或其他应用上方，随时聊天、看屏与专注陪伴。',
      badgeText: granted ? '已授权' : ov === 'denied' ? '未开启' : '待开启',
      badgeTone: granted ? 'success' : ov === 'denied' ? 'danger' : 'amber',
      needsAction: !granted,
      primaryLabel: granted ? '管理悬浮窗开关' : '开启悬浮窗权限',
      primaryAction: granted
        ? () => router.push({ name: 'system', query: { section: 'mobile-overlay' } })
        : () => requestByPermKey('overlay'),
      secondaryLabel: granted ? undefined : '前往管理',
      secondaryAction: granted
        ? undefined
        : () => router.push({ name: 'system', query: { section: 'mobile-overlay' } }),
    });
  }

  if (c.mobileScreenCaptureL1) {
    const usage = itemStateOf('usage-stats');
    const usageGranted = usage === 'granted';
    const switchOn = mobileScreenEnabled.value === true;
    const switchOff = mobileScreenEnabled.value === false;
    list.push({
      id: 'screen-look',
      permKey: 'usage-stats',
      title: '截屏说话 / 看看这条',
      desc: '让她看一眼当前屏幕并语音吐槽（不落盘、屏蔽敏感应用）。需要：使用情况访问权限 + 本次系统投屏授权 + 在系统能力开启开关。',
      badgeText: !usageGranted
        ? (usage === 'denied' ? '缺使用情况权限' : '待授使用情况')
        : switchOn
          ? '开关已开启'
          : switchOff
            ? '开关未开启'
            : '权限已就绪',
      badgeTone: !usageGranted
        ? (usage === 'denied' ? 'danger' : 'amber')
        : switchOn
          ? 'success'
          : switchOff
            ? 'amber'
            : 'gold',
      needsAction: !usageGranted || switchOff,
      primaryLabel: !usageGranted
        ? '开启使用情况权限'
        : switchOn
          ? '管理看看这条'
          : '去开启看屏开关',
      primaryAction: !usageGranted
        ? () => requestByPermKey('usage-stats')
        : () => router.push({ name: 'system', query: { section: 'mobile-screen-look' } }),
      secondaryLabel: !usageGranted ? '查看开关位置' : undefined,
      secondaryAction: !usageGranted
        ? () => router.push({ name: 'system', query: { section: 'mobile-screen-look' } })
        : undefined,
    });
  }

  if (c.realtimeCall) {
    const mic = itemStateOf('mic');
    const granted = mic === 'granted';
    list.push({
      id: 'realtime-voice',
      permKey: 'mic',
      title: '实时通话 / 录音',
      desc: '听你说话并与她实时语音交流，切后台时配合通知与电池豁免更不易断线。',
      badgeText: granted ? '麦克风已授权' : mic === 'denied' ? '未授权' : '待授权',
      badgeTone: granted ? 'success' : mic === 'denied' ? 'danger' : 'amber',
      needsAction: !granted,
      primaryLabel: granted ? '进入实时通话' : '授权麦克风',
      primaryAction: granted
        ? () => router.push({ name: 'voice' })
        : () => requestByPermKey('mic'),
      secondaryLabel: '去舞台对话',
      secondaryAction: () => router.push({ name: 'chat' }),
    });
  }

  if (c.mobileVideoWatchL0) {
    const usage = itemStateOf('usage-stats');
    const usageGranted = usage === 'granted';
    const enabled = videoWatchEnabled.value;
    list.push({
      id: 'video-watch',
      permKey: 'usage-stats',
      title: '刷视频提醒',
      desc: '连续刷短视频超时时弹出提醒（仅识别前台包名与时长，不读取任何画面）。',
      badgeText: !usageGranted
        ? (usage === 'denied' ? '缺使用情况权限' : '待授使用情况')
        : enabled === true
          ? '已开启'
          : enabled === false
            ? '开关已关'
            : '权限已就绪',
      badgeTone: !usageGranted
        ? (usage === 'denied' ? 'danger' : 'amber')
        : enabled === true
          ? 'success'
          : enabled === false
            ? 'neutral'
            : 'gold',
      needsAction: !usageGranted,
      primaryLabel: !usageGranted ? '开启使用情况权限' : '管理提醒与阈值',
      primaryAction: !usageGranted
        ? () => requestByPermKey('usage-stats')
        : () => router.push({ name: 'system', query: { section: 'mobile-video-watch' } }),
      secondaryLabel: !usageGranted ? '前往管理' : undefined,
      secondaryAction: !usageGranted
        ? () => router.push({ name: 'system', query: { section: 'mobile-video-watch' } })
        : undefined,
    });
  }

  if (c.mobileBackgroundKeepAlive) {
    const bat = itemStateOf('battery');
    const granted = bat === 'granted';
    list.push({
      id: 'battery-keepalive',
      permKey: 'battery',
      title: '后台保活 / 电池限制',
      desc: '豁免省电限制，防止锁屏或切后台几分钟后她的连接、来电和录音被系统掐掉。',
      badgeText: granted ? '已豁免' : bat === 'denied' ? '受电池限制' : '待检查',
      badgeTone: granted ? 'success' : bat === 'denied' ? 'danger' : 'amber',
      needsAction: !granted,
      primaryLabel: granted ? '管理保活设置' : '申请电池豁免',
      primaryAction: granted
        ? () => router.push({ name: 'settings' })
        : () => requestByPermKey('battery'),
      secondaryLabel: granted ? undefined : '保活设置',
      secondaryAction: granted ? undefined : () => router.push({ name: 'settings' }),
    });
  }

  return list;
});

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
        if (r) {
          it.state = mapNsgoPermState(r.permission);
          videoWatchEnabled.value = typeof r.enabled === 'boolean' ? r.enabled : null;
        }
      }
      // autostart 没有查询接口，保持 unknown —— 装作知道比诚实地不知道更糟
    }
    if (c.mobileScreenCaptureL1) {
      const ms = await getMobileScreenStatus().catch(() => null);
      mobileScreenEnabled.value = ms && typeof ms.enabled === 'boolean' ? ms.enabled : null;
    } else {
      mobileScreenEnabled.value = null;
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
        if (!r) {
          toast('无法拉起通知权限申请，请在系统设置中开启通知', 'error', 4000);
          return;
        }
        it.state = mapNsgoPermState(r.status);
        if (it.state === 'denied') toast('通知权限未开启，请在系统设置中允许 Amadeus 通知', 'info', 4000);
      } else if (typeof Notification !== 'undefined') {
        const p = await Notification.requestPermission().catch(() => 'denied');
        it.state = p === 'granted' ? 'granted' : 'denied';
        if (it.state === 'denied') toast('浏览器已拒绝通知权限，可在站点设置中重新允许', 'info', 4000);
      } else {
        toast('当前环境不支持系统通知权限', 'info');
      }
    } else if (it.key === 'camera') {
      if (inNsgo) {
        const r = await nsgoCall<{ status?: string }>('permission.request', { name: 'camera' }).catch(() => null);
        if (!r) {
          toast('无法拉起摄像头权限申请，请在系统设置中开启', 'error', 4000);
          return;
        }
        it.state = mapNsgoPermState(r.status);
        if (it.state === 'denied') toast('摄像头权限被拒绝，请在系统设置中开启', 'error', 4000);
      } else {
        const md = getMediaDevices();
        if (!md) return toast(MEDIA_UNAVAILABLE, 'error');
        try {
          const stream = await md.getUserMedia({ video: true });
          stream.getTracks().forEach((track) => track.stop());
          it.state = 'granted';
        } catch {
          it.state = 'denied';
          toast('摄像头权限未开启或设备不可用', 'error', 4000);
        }
      }
    } else if (it.key === 'exact-alarm' || it.key === 'fullscreen') {
      // 这两项没有运行时弹窗，只能跳到系统设置页让用户自己开。
      // 跳转由 AmadeusAlarm 插件提供（AlarmPlugin.openExactAlarmSettings /
      // openFullScreenIntentSettings），Web 上是空实现。
      const { NativeAlarm } = await import('@/app/platform/nativeAlarm');
      try {
        if (it.key === 'exact-alarm') await NativeAlarm.openExactAlarmSettings();
        else await NativeAlarm.openFullScreenIntentSettings();
      } catch {
        toast('无法打开系统设置页，请手动在手机应用设置中开启', 'error', 4200);
      }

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
      try {
        await AudioBackground.requestBatteryOptimizationExemption();
      } catch {
        toast('无法拉起电池豁免弹窗，请在系统电池设置中设为无限制', 'error', 4500);
      }
      const r = await AudioBackground.isBatteryOptimizationExempt().catch(() => null);
      if (r) it.state = r.exempt ? 'granted' : 'denied';
    } else if (it.key === 'autostart') {
      // 厂商自启动没有公开的查询接口，只能把用户送到那一页，
      // 开没开只有他自己知道 —— 所以状态保持 unknown，不假装知道
      const { AudioBackground } = await import('@/app/platform/audioBackground');
      try {
        await AudioBackground.openManufacturerBatterySettings();
      } catch {
        toast('无法直接打开厂商自启动设置，请在手机管家中手动允许自启动', 'info', 4500);
      }
    } else if (it.key === 'popup') {
      const { AudioBackground } = await import('@/app/platform/audioBackground');
      try {
        await AudioBackground.openBackgroundPopupSettings();
      } catch {
        toast('无法直接打开后台弹出设置，请在应用权限管理中手动开启', 'info', 4500);
      }
    } else if (it.key === 'overlay') {
      const openRes = await openOverlaySettings(true).catch(() => null);
      if (!openRes?.opened) {
        toast('未能自动打开悬浮窗设置，请在系统设置中允许「显示在其他应用上层」', 'info', 4500);
      }
      const r = await getOverlayPermission().catch(() => null);
      if (r) it.state = mapNsgoPermState(r.status);
    } else if (it.key === 'usage-stats') {
      const openRes = await openUsageStatsSettings().catch(() => null);
      if (!openRes?.opened) {
        toast('未能自动打开使用情况访问设置，请在系统设置中手动允许 Amadeus', 'info', 4500);
      }
      const r = await getVideoWatchStatus().catch(() => null);
      if (r) {
        it.state = mapNsgoPermState(r.permission);
        videoWatchEnabled.value = typeof r.enabled === 'boolean' ? r.enabled : null;
      }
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
          <p class="page__eyebrow">{{ caps.isMobile ? 'Mobile · Features & Permissions' : 'Access · Permissions' }}</p>
          <h1 class="page__title">{{ caps.isMobile ? '手机功能与权限' : '她需要这些' }}</h1>
        </div>
        <AmButton variant="chip" class="page__skip" @click="done">稍后设置</AmButton>
      </header>
      <!-- 授权开关已从能力页迁到本页下方，文案不能再指向「能力」 -->
      <p class="page__sub">
        {{
          caps.isMobile
            ? '这里集中管理手机陪伴功能与系统权限，每一项都可以随时回来单独调整。'
            : '每一项都可以之后回到这里单独调整。'
        }}
      </p>

      <!-- 简洁权限状态总览：复用现有 probe 结果，无额外轮询 -->
      <AmCard
        class="summary-card"
        :variant="missingCheckableItems.length > 0 ? 'emphasis' : 'base'"
        data-testid="permissions-summary"
      >
        <div class="summary__top">
          <div class="summary__head">
            <ShieldCheck :size="16" class="summary__icon" aria-hidden="true" />
            <span class="summary__title">
              {{
                missingCheckableItems.length === 0
                  ? `已就绪（${grantedCheckableCount}/${checkableItems.length}）`
                  : `还有 ${missingCheckableItems.length} 项需要开启（已就绪 ${grantedCheckableCount}/${checkableItems.length}）`
              }}
            </span>
          </div>
          <AmBadge :tone="missingCheckableItems.length === 0 ? 'success' : 'amber'">
            {{ missingCheckableItems.length === 0 ? '已就绪' : `待开启 ${missingCheckableItems.length}` }}
          </AmBadge>
        </div>
        <p v-if="firstMissingItem" class="summary__desc">
          下一项「{{ firstMissingItem.label }}」：{{ firstMissingItem.desc }}
        </p>
        <p v-else-if="manualCheckCount > 0" class="summary__desc">
          可检测的系统权限已全部开启；下方自启动或后台弹出项需在手机系统设置中自行确认。
        </p>
        <p v-else class="summary__desc">
          所需系统权限已全部就绪，可以正常使用语音、通知与陪伴功能。
        </p>
        <div v-if="firstMissingItem" class="summary__acts">
          <AmButton
            size="sm"
            variant="primary"
            data-testid="permissions-fix-first"
            :disabled="busy === firstMissingItem.key"
            @click="request(firstMissingItem)"
          >
            {{ firstMissingItem.viaSettings ? '去开启第一项' : '一键授权第一项' }}
          </AmButton>
        </div>
      </AmCard>

      <!-- 手机功能聚合区：仅在移动端且对应能力可用时展示，避免桌面端出现无效项 -->
      <section v-if="caps.isMobile && mobileFeatures.length > 0" class="page__features" data-testid="mobile-features-section">
        <AmSectionTitle>手机功能</AmSectionTitle>
        <AmCard class="page__feature-card">
          <AmListRow
            v-for="feat in mobileFeatures"
            :key="feat.id"
            stack
            :title="feat.title"
            :desc="feat.desc"
            :data-testid="`mobile-feature-${feat.id}`"
          >
            <div class="feature__tail">
              <AmBadge :tone="feat.badgeTone">{{ feat.badgeText }}</AmBadge>
              <div class="feature__acts">
                <AmButton
                  size="sm"
                  :variant="feat.needsAction ? 'outline' : 'dim'"
                  :disabled="Boolean(feat.permKey && busy === feat.permKey)"
                  @click="feat.primaryAction()"
                >
                  {{ feat.primaryLabel }}
                </AmButton>
                <AmButton
                  v-if="feat.secondaryLabel && feat.secondaryAction"
                  size="sm"
                  variant="ghost"
                  @click="feat.secondaryAction()"
                >
                  {{ feat.secondaryLabel }}
                </AmButton>
              </div>
            </div>
          </AmListRow>
        </AmCard>
      </section>

      <AmSectionTitle v-if="caps.isMobile && mobileFeatures.length > 0" class="page__section-gap">
        系统权限明细
      </AmSectionTitle>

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
            <div v-else-if="it.state === 'denied'" class="row__acts">
              <AmBadge tone="danger">已拒绝</AmBadge>
              <button class="row__go" :disabled="busy === it.key" @click="request(it)">
                重新授权
              </button>
            </div>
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
/* Children are content blocks, not flex columns: without this the default
   flex-shrink:1 collapses AmCard summary sections to 0-2px inside the
   scroll container (same guard as SettingsView). */
.page__body > * { flex: 0 0 auto; }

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
.page__sub { margin: 0 0 16px; font-size: 12px; line-height: 1.8; color: var(--text-2); }

.summary-card { margin-bottom: 16px; }
.summary__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}
.summary__head {
  display: flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
}
.summary__icon { color: var(--gold); flex: 0 0 auto; }
.summary__title { font-size: 13.5px; font-weight: 600; color: var(--text-hi); }
.summary__desc {
  margin: 8px 0 0;
  font-size: 12px;
  line-height: 1.6;
  color: var(--text-2);
  text-wrap: pretty;
}
.summary__acts { margin-top: 10px; display: flex; flex-wrap: wrap; gap: 8px; }

.page__features { margin-bottom: 16px; }
.page__feature-card :deep(.card__body) { padding: 0; }
.feature__tail {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
}
.feature__acts {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
@media (max-width: 560px) {
  .feature__tail {
    width: 100%;
    justify-content: space-between;
  }
}

.page__section-gap { margin-top: 6px; }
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
