import { computed, onUnmounted, ref, type ComputedRef } from 'vue';
import { nsgoNative, onNsgoEvent, type NsgoCaps } from './nsgo';

/**
 * 单一权威的跨端能力矩阵（桌面端 / Android / iOS / Web）。
 *
 * 所有视图与桥接编排统一通过本模块判断当前端支持哪些能力，
 * 避免各页面散落 isNsgoDesktop / isAndroid / isIOS / hasNsgoAndroidHost
 * 导致手机端残留桌面灰钮、iOS 露出 Android 专属卡片，或文案错端。
 *
 * 规则：
 * 1. 先按 PlatformKind 查静态能力矩阵（STATIC_PLATFORM_CAPABILITIES）。
 * 2. 若运行在 NSGo 宿主内，再结合运行时 window.__AMADEUS_NATIVE__.capabilities
 *    做细化（例如是否挂载了 android-host 嵌入式宿主，以及 host.ready 晚到刷新）。
 * 3. 未知/旧宿主一律回退安全默认，不开放未确认的原生专属入口。
 */

export type PlatformKind = 'desktop' | 'android' | 'ios' | 'web';

export type HostOS = 'macos' | 'windows' | 'linux' | 'android' | 'ios' | 'web';

export type UpdateMechanism = 'native-self' | 'android-apk' | 'ios-store' | 'web-none';

export type SystemPermissionKey =
  | 'microphone'
  | 'camera'
  | 'notifications'
  | 'screenRecording'
  | 'accessibility'
  | 'inputMonitoring';

export type PermissionGuideKey =
  | 'mic'
  | 'notify'
  | 'camera'
  | 'fullscreen'
  | 'exact-alarm'
  | 'battery'
  | 'autostart'
  | 'overlay'
  | 'usage-stats'
  | 'popup';

export interface StaticPlatformCapabilityEntry {
  // 桌面专属能力
  desktopPetWindow: boolean;
  petRightClickMenu: boolean;
  physicalKeyHotkeys: boolean;
  desktopScreenCapture: boolean;
  cameraHandTracking: boolean;
  desktopInputControl: boolean;
  desktopFileDrop: boolean;
  desktopAutoUpdateInstaller: boolean;
  desktopRailShortcuts: boolean;

  // 移动 / Android / iOS 专属能力
  mobileOverlayPet: boolean;
  mobileHomeWidget: boolean;
  mobileWidgetPin: boolean;
  mobilePip: boolean;
  mobileVideoWatchL0: boolean;
  mobileScreenCaptureL1: boolean;
  mobileLockScreenCall: boolean;
  mobileExactAlarm: boolean;
  mobileBackgroundKeepAlive: boolean;
  mobileHaptics: boolean;
  mobileDialer: boolean;
  mobileApkUpdate: boolean;
  iosStoreUpdate: boolean;
  iosAudioKeepAlive: boolean;

  // 跨端共有能力
  nativeStatusBar: boolean;
  proactiveCall: boolean;
  alarms: boolean;
  realtimeCall: boolean;
  focusMode: boolean;
  easterEggGallery: boolean;

  // 更新机制与权限清单
  updateMechanism: UpdateMechanism;
  systemPermissionKeys: readonly SystemPermissionKey[];
  permissionGuideKeys: readonly PermissionGuideKey[];
}

export interface PlatformCapabilities extends StaticPlatformCapabilityEntry {
  kind: PlatformKind;
  os: HostOS;
  inNsgo: boolean;
  isDesktop: boolean;
  isMobile: boolean;
  isAndroid: boolean;
  isIOS: boolean;
  isWeb: boolean;
  hasAndroidHost: boolean;
  nativeSystemHost: boolean;
  localReminders: boolean;
  localProviders: boolean;
}

export interface PlatformCapabilityInput {
  platform?: string;
  inNsgo?: boolean;
  androidHost?: boolean;
  hostCapabilities?: NsgoCaps | null;
  coarsePointer?: boolean;
}

export const DESKTOP_SYSTEM_PERMISSION_KEYS: readonly SystemPermissionKey[] = Object.freeze([
  'microphone',
  'camera',
  'notifications',
  'screenRecording',
  'accessibility',
  'inputMonitoring',
]);

export const MOBILE_SYSTEM_PERMISSION_KEYS: readonly SystemPermissionKey[] = Object.freeze([
  'microphone',
  'camera',
  'notifications',
]);

export const BASIC_PERMISSION_GUIDE_KEYS: readonly PermissionGuideKey[] = Object.freeze([
  'mic',
  'camera',
  'notify',
]);

export const ANDROID_STANDALONE_PERMISSION_GUIDE_KEYS: readonly PermissionGuideKey[] = Object.freeze([
  'mic',
  'camera',
  'notify',
  'overlay',
]);

export const ANDROID_HOST_PERMISSION_GUIDE_KEYS: readonly PermissionGuideKey[] = Object.freeze([
  'mic',
  'camera',
  'notify',
  'fullscreen',
  'exact-alarm',
  'battery',
  'autostart',
  'overlay',
  'usage-stats',
]);

/**
 * 各平台默认静态能力矩阵（不含运行时裁剪）。
 * Android 行表示完整 android-host 嵌入式安装包的默认能力；
 * 运行时若检测到非嵌入式或旧宿主，会按 hostCapabilities 安全降级。
 */
export const STATIC_PLATFORM_CAPABILITIES: Readonly<
  Record<PlatformKind, Readonly<StaticPlatformCapabilityEntry>>
> = Object.freeze({
  desktop: Object.freeze({
    desktopPetWindow: true,
    petRightClickMenu: true,
    physicalKeyHotkeys: true,
    desktopScreenCapture: true,
    cameraHandTracking: true,
    desktopInputControl: true,
    desktopFileDrop: true,
    desktopAutoUpdateInstaller: true,
    desktopRailShortcuts: true,

    mobileOverlayPet: false,
    mobileHomeWidget: false,
    mobileWidgetPin: false,
    mobilePip: false,
    mobileVideoWatchL0: false,
    mobileScreenCaptureL1: false,
    mobileLockScreenCall: false,
    mobileExactAlarm: false,
    mobileBackgroundKeepAlive: false,
    mobileHaptics: false,
    mobileDialer: false,
    mobileApkUpdate: false,
    iosStoreUpdate: false,
    iosAudioKeepAlive: false,

    nativeStatusBar: true,
    proactiveCall: true,
    alarms: true,
    realtimeCall: true,
    focusMode: true,
    easterEggGallery: true,

    updateMechanism: 'native-self',
    systemPermissionKeys: DESKTOP_SYSTEM_PERMISSION_KEYS,
    permissionGuideKeys: BASIC_PERMISSION_GUIDE_KEYS,
  }),

  android: Object.freeze({
    desktopPetWindow: false,
    petRightClickMenu: false,
    physicalKeyHotkeys: false,
    desktopScreenCapture: false,
    cameraHandTracking: false,
    desktopInputControl: false,
    desktopFileDrop: false,
    desktopAutoUpdateInstaller: false,
    desktopRailShortcuts: false,

    mobileOverlayPet: true,
    mobileHomeWidget: true,
    mobileWidgetPin: true,
    mobilePip: true,
    mobileVideoWatchL0: true,
    mobileScreenCaptureL1: true,
    mobileLockScreenCall: true,
    mobileExactAlarm: true,
    mobileBackgroundKeepAlive: true,
    mobileHaptics: true,
    mobileDialer: true,
    mobileApkUpdate: true,
    iosStoreUpdate: false,
    iosAudioKeepAlive: false,

    nativeStatusBar: true,
    proactiveCall: true,
    alarms: true,
    realtimeCall: true,
    focusMode: true,
    easterEggGallery: true,

    updateMechanism: 'android-apk',
    systemPermissionKeys: MOBILE_SYSTEM_PERMISSION_KEYS,
    permissionGuideKeys: ANDROID_HOST_PERMISSION_GUIDE_KEYS,
  }),

  ios: Object.freeze({
    desktopPetWindow: false,
    petRightClickMenu: false,
    physicalKeyHotkeys: false,
    desktopScreenCapture: false,
    cameraHandTracking: false,
    desktopInputControl: false,
    desktopFileDrop: false,
    desktopAutoUpdateInstaller: false,
    desktopRailShortcuts: false,

    mobileOverlayPet: false,
    mobileHomeWidget: true,
    mobileWidgetPin: false,
    mobilePip: false,
    mobileVideoWatchL0: false,
    mobileScreenCaptureL1: false,
    mobileLockScreenCall: false,
    mobileExactAlarm: false,
    mobileBackgroundKeepAlive: false,
    mobileHaptics: true,
    mobileDialer: true,
    mobileApkUpdate: false,
    iosStoreUpdate: true,
    iosAudioKeepAlive: true,

    nativeStatusBar: true,
    proactiveCall: true,
    alarms: true,
    realtimeCall: true,
    focusMode: true,
    easterEggGallery: true,

    updateMechanism: 'ios-store',
    systemPermissionKeys: MOBILE_SYSTEM_PERMISSION_KEYS,
    permissionGuideKeys: BASIC_PERMISSION_GUIDE_KEYS,
  }),

  web: Object.freeze({
    desktopPetWindow: false,
    petRightClickMenu: false,
    physicalKeyHotkeys: false,
    desktopScreenCapture: false,
    cameraHandTracking: false,
    desktopInputControl: false,
    desktopFileDrop: false,
    desktopAutoUpdateInstaller: false,
    desktopRailShortcuts: true,

    mobileOverlayPet: false,
    mobileHomeWidget: false,
    mobileWidgetPin: false,
    mobilePip: false,
    mobileVideoWatchL0: false,
    mobileScreenCaptureL1: false,
    mobileLockScreenCall: false,
    mobileExactAlarm: false,
    mobileBackgroundKeepAlive: false,
    mobileHaptics: false,
    mobileDialer: false,
    mobileApkUpdate: false,
    iosStoreUpdate: false,
    iosAudioKeepAlive: false,

    nativeStatusBar: false,
    proactiveCall: false,
    alarms: true,
    realtimeCall: true,
    focusMode: true,
    easterEggGallery: true,

    updateMechanism: 'web-none',
    systemPermissionKeys: MOBILE_SYSTEM_PERMISSION_KEYS,
    permissionGuideKeys: BASIC_PERMISSION_GUIDE_KEYS,
  }),
});

export function resolveHostOS(rawPlatform?: string): HostOS {
  const norm = (rawPlatform ?? '').trim().toLowerCase();
  switch (norm) {
    case 'macos':
    case 'darwin':
      return 'macos';
    case 'windows':
    case 'win32':
      return 'windows';
    case 'linux':
      return 'linux';
    case 'android':
      return 'android';
    case 'ios':
      return 'ios';
    default:
      return 'web';
  }
}

export function resolvePlatformKind(rawPlatform?: string): PlatformKind {
  const os = resolveHostOS(rawPlatform);
  switch (os) {
    case 'macos':
    case 'windows':
    case 'linux':
      return 'desktop';
    case 'android':
      return 'android';
    case 'ios':
      return 'ios';
    default:
      return 'web';
  }
}

export function detectWebCoarsePointer(): boolean {
  if (typeof navigator !== 'undefined' && /android|iphone|ipad|ipod/i.test(navigator.userAgent)) {
    return true;
  }
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    try {
      return window.matchMedia('(pointer: coarse)').matches;
    } catch {
      return false;
    }
  }
  return false;
}

/**
 * 计算完整的平台能力对象（纯函数，便于单测和各平台 mock）。
 * 传入参数省略时自动读取当前运行时的 window.__AMADEUS_NATIVE__。
 */
export function resolvePlatformCapabilities(
  input?: PlatformCapabilityInput,
): PlatformCapabilities {
  const native = input ? null : nsgoNative();
  const inNsgo = input?.inNsgo ?? native !== null;
  const rawPlatform = input?.platform ?? native?.platform ?? '';
  const os = resolveHostOS(rawPlatform);
  const kind = resolvePlatformKind(rawPlatform);
  const hostCaps: NsgoCaps | null =
    input?.hostCapabilities !== undefined ? input.hostCapabilities : (native?.capabilities ?? null);

  const base = STATIC_PLATFORM_CAPABILITIES[kind];

  const isDesktop = kind === 'desktop';
  const isAndroid = kind === 'android';
  const isIOS = kind === 'ios';
  const isMobile = isAndroid || isIOS;
  const isWeb = kind === 'web';

  const hasAndroidHost =
    isAndroid &&
    inNsgo &&
    Boolean(input?.androidHost !== undefined ? input.androidHost : hostCaps?.androidHost);

  const desktopPetWindow = base.desktopPetWindow && inNsgo;

  const desktopFileDrop =
    base.desktopFileDrop &&
    inNsgo &&
    (hostCaps?.fileDrop !== undefined ? Boolean(hostCaps.fileDrop) : true);

  const desktopAutoUpdateInstaller = base.desktopAutoUpdateInstaller && inNsgo;
  const mobileApkUpdate = base.mobileApkUpdate && inNsgo;
  const iosStoreUpdate = base.iosStoreUpdate && inNsgo;

  const mobileOverlayPet = base.mobileOverlayPet && inNsgo;

  const mobileHomeWidget =
    base.mobileHomeWidget &&
    inNsgo &&
    (hostCaps?.appWidgets !== undefined ? Boolean(hostCaps.appWidgets) : true);

  const mobileWidgetPin = base.mobileWidgetPin && mobileHomeWidget && hasAndroidHost;

  const mobilePip =
    base.mobilePip &&
    hasAndroidHost &&
    (hostCaps?.callPip !== undefined ? Boolean(hostCaps.callPip) : true);

  const mobileVideoWatchL0 =
    base.mobileVideoWatchL0 &&
    hasAndroidHost &&
    (hostCaps?.videoWatch !== undefined ? Boolean(hostCaps.videoWatch) : true);

  const mobileScreenCaptureL1 =
    base.mobileScreenCaptureL1 &&
    hasAndroidHost &&
    (hostCaps?.screenCapture !== undefined ? Boolean(hostCaps.screenCapture) : true);

  const mobileLockScreenCall = base.mobileLockScreenCall && hasAndroidHost;
  const mobileExactAlarm = base.mobileExactAlarm && hasAndroidHost;
  const mobileBackgroundKeepAlive = base.mobileBackgroundKeepAlive && hasAndroidHost;

  const mobileHaptics =
    base.mobileHaptics &&
    (hostCaps?.haptics !== undefined ? Boolean(hostCaps.haptics) : true);

  // 普通桌面浏览器（非触屏）允许在舞台右键打开摸摸头菜单；移动端与触屏一律关闭
  const petRightClickMenu = isDesktop
    ? true
    : isWeb
      ? !(input?.coarsePointer ?? detectWebCoarsePointer())
      : false;

  const permissionGuideKeys: readonly PermissionGuideKey[] = isAndroid
    ? hasAndroidHost
      ? ANDROID_HOST_PERMISSION_GUIDE_KEYS
      : mobileOverlayPet
        ? ANDROID_STANDALONE_PERMISSION_GUIDE_KEYS
        : BASIC_PERMISSION_GUIDE_KEYS
    : base.permissionGuideKeys;

  const updateMechanism: UpdateMechanism = !inNsgo
    ? 'web-none'
    : isDesktop
      ? 'native-self'
      : isAndroid
        ? 'android-apk'
        : isIOS
          ? 'ios-store'
          : 'web-none';

  return {
    ...base,
    kind,
    os,
    inNsgo,
    isDesktop,
    isMobile,
    isAndroid,
    isIOS,
    isWeb,
    hasAndroidHost,
    nativeSystemHost: inNsgo,
    localReminders: inNsgo && (hostCaps?.reminders !== undefined ? Boolean(hostCaps.reminders) : true),
    localProviders: inNsgo,

    desktopPetWindow,
    petRightClickMenu,
    desktopFileDrop,
    desktopAutoUpdateInstaller,
    desktopScreenCapture: base.desktopScreenCapture && inNsgo,
    cameraHandTracking: base.cameraHandTracking && inNsgo,
    desktopInputControl: base.desktopInputControl && inNsgo,
    physicalKeyHotkeys: base.physicalKeyHotkeys && inNsgo,

    mobileOverlayPet,
    mobileHomeWidget,
    mobileWidgetPin,
    mobilePip,
    mobileVideoWatchL0,
    mobileScreenCaptureL1,
    mobileLockScreenCall,
    mobileExactAlarm,
    mobileBackgroundKeepAlive,
    mobileHaptics,
    mobileApkUpdate,
    iosStoreUpdate,
    iosAudioKeepAlive: base.iosAudioKeepAlive && inNsgo,

    nativeStatusBar: inNsgo ? base.nativeStatusBar : false,
    proactiveCall: base.proactiveCall && inNsgo,
    updateMechanism,
    permissionGuideKeys,
  };
}

/** 读取当前运行时平台能力快照（每次调用均按最新宿主元数据求值）。 */
export function getPlatformCapabilities(): PlatformCapabilities {
  return resolvePlatformCapabilities();
}

/**
 * 响应式平台能力：自动监听 NSGo 宿主晚到的 `host.ready` 事件
 * （例如 Android 嵌入式宿主握手完成后动态开启 androidHost / callPip / videoWatch / screenCapture）。
 */
export function usePlatformCapabilities(): ComputedRef<PlatformCapabilities> {
  const revision = ref(0);
  const off = onNsgoEvent('host.ready', () => {
    revision.value += 1;
  });
  onUnmounted(() => {
    off();
  });
  return computed(() => {
    void revision.value;
    return resolvePlatformCapabilities();
  });
}

/** 判断权限引导页中的某一项是否在当前平台展示。 */
export function supportsPermissionGuideKey(
  caps: PlatformCapabilities,
  key: PermissionGuideKey,
): boolean {
  if (key === 'popup') {
    return caps.mobileLockScreenCall;
  }
  return caps.permissionGuideKeys.includes(key);
}

/** 判断能力授权目录（PERMISSION_CATALOG）中的某项授权是否适用于当前平台。 */
export function supportsToolPermissionKey(
  caps: PlatformCapabilities,
  key: string,
): boolean {
  if (key === 'dial') {
    return caps.mobileDialer;
  }
  return true;
}

/** 判断某个 MCP 工具芯片是否应在「她能做的事」页面向当前端展示。 */
export function supportsToolInView(
  caps: PlatformCapabilities,
  toolName: string,
): boolean {
  if (toolName === 'self.phone.vibrate') return caps.mobileHaptics;
  if (toolName === 'self.phone.dial') return caps.mobileDialer;
  return true;
}

/** A provider veto narrows ability.list. Older shells omit these optional flags. */
export function allowsAbilityProvider(id: string, platform: string, caps?: NsgoCaps): boolean {
  if (!caps) return true;
  switch (id) {
    case 'vision.camera': return caps.camera !== false;
    case 'clipboard': return caps.clipboard !== false;
    case 'notify.send':
    case 'notify.voice': return caps.notify !== false;
    case 'reminder.local': return caps.reminders !== false;
    case 'location': return caps.location !== false;
    case 'vibrate': return caps.haptics !== false;
    case 'widget.home': return caps.appWidgets !== false;
    case 'pet.overlay':
    case 'pet.touch': return (platform === 'android' ? caps.mobileOverlay : caps.desktopPet) !== false;
    case 'pip.video': return caps.androidHost !== false && caps.callPip !== false;
    case 'video.watch': return caps.androidHost !== false && caps.videoWatch !== false;
    case 'screen.session':
    case 'screen.look': return caps.screenCapture !== false && (platform !== 'android' || caps.androidHost !== false);
    default: return true;
  }
}
