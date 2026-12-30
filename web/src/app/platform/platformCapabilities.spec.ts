import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ANDROID_HOST_PERMISSION_GUIDE_KEYS,
  ANDROID_STANDALONE_PERMISSION_GUIDE_KEYS,
  BASIC_PERMISSION_GUIDE_KEYS,
  DESKTOP_SYSTEM_PERMISSION_KEYS,
  MOBILE_SYSTEM_PERMISSION_KEYS,
  STATIC_PLATFORM_CAPABILITIES,
  getPlatformCapabilities,
  resolveHostOS,
  resolvePlatformCapabilities,
  resolvePlatformKind,
  supportsPermissionGuideKey,
  supportsToolInView,
  supportsToolPermissionKey,
} from './platformCapabilities';

function stubNsgoWindow(opts: {
  platform: string;
  capabilities?: Record<string, unknown>;
}) {
  vi.stubGlobal('window', {
    __AMADEUS_NATIVE__: {
      version: 1,
      host: 'nsgo',
      platform: opts.platform,
      token: 'tok-cap-test',
      capabilities: opts.capabilities ?? {},
    },
    addEventListener: () => {},
    removeEventListener: () => {},
  });
}

describe('platformCapabilities 跨端能力矩阵', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('resolveHostOS / resolvePlatformKind 正确映射五端与未知宿主安全默认', () => {
    expect(resolveHostOS('macos')).toBe('macos');
    expect(resolveHostOS('darwin')).toBe('macos');
    expect(resolveHostOS('windows')).toBe('windows');
    expect(resolveHostOS('linux')).toBe('linux');
    expect(resolveHostOS('android')).toBe('android');
    expect(resolveHostOS('ios')).toBe('ios');
    expect(resolveHostOS('')).toBe('web');
    expect(resolveHostOS('unknown-future-os')).toBe('web');

    expect(resolvePlatformKind('macos')).toBe('desktop');
    expect(resolvePlatformKind('windows')).toBe('desktop');
    expect(resolvePlatformKind('linux')).toBe('desktop');
    expect(resolvePlatformKind('android')).toBe('android');
    expect(resolvePlatformKind('ios')).toBe('ios');
    expect(resolvePlatformKind('miniprogram')).toBe('web');
    expect(resolvePlatformKind(undefined)).toBe('web');
  });

  it('静态能力矩阵快照：desktop / android / ios / web 核心边界清晰互斥', () => {
    expect(STATIC_PLATFORM_CAPABILITIES).toEqual({
      desktop: {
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
      },
      android: {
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
      },
      ios: {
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
      },
      web: {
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
      },
    });
  });

  it('桌面端（macOS / Windows / Linux）开启全部桌面能力并关闭移动端专属能力', () => {
    for (const os of ['macos', 'windows', 'linux'] as const) {
      stubNsgoWindow({ platform: os, capabilities: { fileDrop: true, reminders: true } });
      const caps = getPlatformCapabilities();
      expect(caps.kind).toBe('desktop');
      expect(caps.os).toBe(os);
      expect(caps.isDesktop).toBe(true);
      expect(caps.isMobile).toBe(false);
      expect(caps.desktopPetWindow).toBe(true);
      expect(caps.petRightClickMenu).toBe(true);
      expect(caps.physicalKeyHotkeys).toBe(true);
      expect(caps.desktopScreenCapture).toBe(true);
      expect(caps.cameraHandTracking).toBe(true);
      expect(caps.desktopInputControl).toBe(true);
      expect(caps.desktopAutoUpdateInstaller).toBe(true);
      expect(caps.updateMechanism).toBe('native-self');

      expect(caps.mobileOverlayPet).toBe(false);
      expect(caps.mobileHomeWidget).toBe(false);
      expect(caps.mobilePip).toBe(false);
      expect(caps.mobileVideoWatchL0).toBe(false);
      expect(caps.mobileScreenCaptureL1).toBe(false);
      expect(caps.mobileLockScreenCall).toBe(false);
      expect(caps.mobileExactAlarm).toBe(false);
      expect(caps.mobileBackgroundKeepAlive).toBe(false);
      expect(caps.mobileHaptics).toBe(false);
      expect(caps.mobileDialer).toBe(false);
      expect(caps.iosStoreUpdate).toBe(false);
      expect(caps.systemPermissionKeys).toEqual(DESKTOP_SYSTEM_PERMISSION_KEYS);
      expect(caps.permissionGuideKeys).toEqual(BASIC_PERMISSION_GUIDE_KEYS);

      expect(supportsToolInView(caps, 'self.phone.vibrate')).toBe(false);
      expect(supportsToolInView(caps, 'self.phone.dial')).toBe(false);
      expect(supportsToolPermissionKey(caps, 'dial')).toBe(false);
      expect(supportsToolPermissionKey(caps, 'clipboard')).toBe(true);
    }
  });

  it('Android 嵌入式宿主开启全部 Android 能力，独立/旧宿主安全降级关闭 android-host 专属项', () => {
    stubNsgoWindow({
      platform: 'android',
      capabilities: {
        androidHost: true,
        callPip: true,
        videoWatch: true,
        screenCapture: true,
        appWidgets: true,
        haptics: true,
      },
    });
    const full = getPlatformCapabilities();
    expect(full.kind).toBe('android');
    expect(full.hasAndroidHost).toBe(true);
    expect(full.desktopPetWindow).toBe(false);
    expect(full.desktopScreenCapture).toBe(false);
    expect(full.cameraHandTracking).toBe(false);
    expect(full.petRightClickMenu).toBe(false);
    expect(full.mobileOverlayPet).toBe(true);
    expect(full.mobileHomeWidget).toBe(true);
    expect(full.mobileWidgetPin).toBe(true);
    expect(full.mobilePip).toBe(true);
    expect(full.mobileVideoWatchL0).toBe(true);
    expect(full.mobileScreenCaptureL1).toBe(true);
    expect(full.mobileLockScreenCall).toBe(true);
    expect(full.mobileExactAlarm).toBe(true);
    expect(full.mobileBackgroundKeepAlive).toBe(true);
    expect(full.mobileHaptics).toBe(true);
    expect(full.mobileDialer).toBe(true);
    expect(full.mobileApkUpdate).toBe(true);
    expect(full.updateMechanism).toBe('android-apk');
    expect(full.permissionGuideKeys).toEqual(ANDROID_HOST_PERMISSION_GUIDE_KEYS);
    expect(supportsPermissionGuideKey(full, 'popup')).toBe(true);
    expect(supportsToolInView(full, 'self.phone.vibrate')).toBe(true);
    expect(supportsToolInView(full, 'self.phone.dial')).toBe(true);

    // 独立/旧宿主（未声明 androidHost）：仅保留通用 NSGo Android 能力，不露死按钮
    stubNsgoWindow({ platform: 'android', capabilities: {} });
    const legacy = getPlatformCapabilities();
    expect(legacy.hasAndroidHost).toBe(false);
    expect(legacy.mobileOverlayPet).toBe(true);
    expect(legacy.mobileHomeWidget).toBe(true);
    expect(legacy.mobileWidgetPin).toBe(false);
    expect(legacy.mobilePip).toBe(false);
    expect(legacy.mobileVideoWatchL0).toBe(false);
    expect(legacy.mobileScreenCaptureL1).toBe(false);
    expect(legacy.mobileLockScreenCall).toBe(false);
    expect(legacy.mobileExactAlarm).toBe(false);
    expect(legacy.mobileBackgroundKeepAlive).toBe(false);
    expect(legacy.permissionGuideKeys).toEqual(ANDROID_STANDALONE_PERMISSION_GUIDE_KEYS);
    expect(supportsPermissionGuideKey(legacy, 'popup')).toBe(false);
  });

  it('iOS 关闭悬浮窗/看屏/L0/PiP/锁屏来电/APK 更新，保留小组件/闹钟/音频保活/App Store 更新', () => {
    stubNsgoWindow({ platform: 'ios', capabilities: { appWidgets: true, haptics: true } });
    const caps = getPlatformCapabilities();
    expect(caps.kind).toBe('ios');
    expect(caps.isMobile).toBe(true);
    expect(caps.desktopPetWindow).toBe(false);
    expect(caps.desktopScreenCapture).toBe(false);
    expect(caps.cameraHandTracking).toBe(false);
    expect(caps.petRightClickMenu).toBe(false);
    expect(caps.mobileOverlayPet).toBe(false);
    expect(caps.mobilePip).toBe(false);
    expect(caps.mobileVideoWatchL0).toBe(false);
    expect(caps.mobileScreenCaptureL1).toBe(false);
    expect(caps.mobileLockScreenCall).toBe(false);
    expect(caps.mobileExactAlarm).toBe(false);
    expect(caps.mobileBackgroundKeepAlive).toBe(false);
    expect(caps.mobileWidgetPin).toBe(false);
    expect(caps.mobileApkUpdate).toBe(false);

    expect(caps.mobileHomeWidget).toBe(true);
    expect(caps.mobileHaptics).toBe(true);
    expect(caps.mobileDialer).toBe(true);
    expect(caps.iosStoreUpdate).toBe(true);
    expect(caps.iosAudioKeepAlive).toBe(true);
    expect(caps.alarms).toBe(true);
    expect(caps.realtimeCall).toBe(true);
    expect(caps.proactiveCall).toBe(true);
    expect(caps.updateMechanism).toBe('ios-store');
    expect(caps.systemPermissionKeys).toEqual(MOBILE_SYSTEM_PERMISSION_KEYS);
    expect(caps.permissionGuideKeys).toEqual(BASIC_PERMISSION_GUIDE_KEYS);
  });

  it('Web / 未知宿主回退安全默认，不泄露桌面或移动原生能力', () => {
    const webDesktopBrowser = resolvePlatformCapabilities({
      platform: 'web',
      inNsgo: false,
      coarsePointer: false,
    });
    expect(webDesktopBrowser.kind).toBe('web');
    expect(webDesktopBrowser.inNsgo).toBe(false);
    expect(webDesktopBrowser.nativeSystemHost).toBe(false);
    expect(webDesktopBrowser.desktopPetWindow).toBe(false);
    expect(webDesktopBrowser.desktopScreenCapture).toBe(false);
    expect(webDesktopBrowser.mobileOverlayPet).toBe(false);
    expect(webDesktopBrowser.mobileBackgroundKeepAlive).toBe(false);
    expect(webDesktopBrowser.mobileHaptics).toBe(false);
    expect(webDesktopBrowser.petRightClickMenu).toBe(true);
    expect(webDesktopBrowser.updateMechanism).toBe('web-none');

    const webTouch = resolvePlatformCapabilities({
      platform: 'unknown',
      inNsgo: false,
      coarsePointer: true,
    });
    expect(webTouch.kind).toBe('web');
    expect(webTouch.petRightClickMenu).toBe(false);
  });
});
