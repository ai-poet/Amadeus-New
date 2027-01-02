import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { resolvePlatformCapabilities } from './platformCapabilities';

const read = (rel: string) => readFileSync(new URL(rel, import.meta.url), 'utf8');

const stageSfc = read('../views/chat/StageView.vue');
const systemSfc = read('../views/tools/SystemView.vue');
const settingsSfc = read('../views/account/SettingsView.vue');
const permissionsSfc = read('../views/auth/PermissionsView.vue');
const toolsSfc = read('../views/tools/ToolsView.vue');
const togetherSfc = read('../views/chat/TogetherView.vue');
const remindersSfc = read('../views/tools/RemindersView.vue');

describe('跨端条件渲染统一收敛到 platformCapabilities 能力矩阵', () => {
  it('StageView 通过能力矩阵控制看屏胶囊、移动端 L1 入口、摄像头指示器与右键菜单', () => {
    expect(stageSfc).toContain('usePlatformCapabilities');
    expect(stageSfc).not.toContain('isNsgoDesktop(');
    expect(stageSfc).not.toContain('isNsgoAndroid(');
    expect(stageSfc).toMatch(/v-if="caps\.desktopScreenCapture"[\s\S]{0,120}class="stage__screen-pill"/);
    expect(stageSfc).toMatch(/v-if="\(caps\.desktopScreenCapture \|\| caps\.mobileScreenCaptureL1\) && \(screenLookPhase !== 'idle' \|\| mobileLookBusy \|\| screenLookContextCount\)"/);
    expect(stageSfc).toMatch(/v-if="caps\.cameraHandTracking && handTracking\.enabled\.value && handCamIndicatorText"/);
    expect(stageSfc).toMatch(/v-if="caps\.mobileScreenCaptureL1"[\s\S]{0,360}data-testid="stage-mobile-look-btn"/);
    expect(stageSfc).toContain('return caps.value.petRightClickMenu;');
    expect(stageSfc).toContain('v-if="caps.petRightClickMenu && stageContextMenu"');
  });

  it('SystemView 按桌面 / Android / iOS 能力矩阵精确分流卡片，iOS 不渲染 Android 专属项', () => {
    expect(systemSfc).toContain('usePlatformCapabilities');
    expect(systemSfc).not.toContain('isNsgoDesktop(');
    expect(systemSfc).not.toContain('isNsgoAndroid(');
    expect(systemSfc).toContain(":eyebrow=\"caps.isDesktop ? 'Desktop · System' : 'Mobile · System'\"");

    // 桌面专属卡片
    expect(systemSfc).toMatch(/<AmCard\s+v-if="caps\.desktopPetWindow"[^>]*data-testid="desktop-pet-card"/);
    expect(systemSfc).toMatch(/<AmCard\s+v-if="caps\.physicalKeyHotkeys && snapshot\.capabilities\.hotkeys\?\.length"[^>]*data-testid="desktop-hotkeys-card"/);
    expect(systemSfc).toMatch(/<AmCard\s+v-if="caps\.cameraHandTracking && snapshot\.capabilities\.fun\?\.petTouch"[^>]*data-testid="pet-touch-card"/);
    expect(systemSfc).toMatch(/<AmCard\s+v-if="caps\.desktopScreenCapture"[^>]*data-testid="desktop-screen-card"/);
    expect(systemSfc).toContain('v-if="caps.desktopInputControl"');

    // Android 专属卡片（iOS 隐藏）
    expect(systemSfc).toMatch(/<AmCard\s+v-if="caps\.mobileOverlayPet"[^>]*data-testid="mobile-overlay-card"/);
    expect(systemSfc).toMatch(/<AmCard\s+v-if="caps\.mobileVideoWatchL0"[^>]*data-testid="mobile-video-watch-card"/);
    expect(systemSfc).toMatch(/<AmCard\s+v-if="caps\.mobileScreenCaptureL1"[^>]*data-testid="mobile-screen-look-card"/);
    expect(systemSfc).toMatch(/<AmListRow[\s\S]{0,80}v-if="caps\.mobilePip"[\s\S]{0,120}data-testid="mobile-pip-row"/);

    // 移动共有 / iOS 支持项（小组件支持双端，但一键固定按钮仅 Android）
    expect(systemSfc).toMatch(/<AmCard\s+v-if="caps\.mobileHomeWidget"[^>]*data-testid="mobile-widget-card"/);
    expect(systemSfc).toMatch(/v-if="caps\.mobileWidgetPin"[\s\S]{0,160}data-testid="mobile-widget-pin-btn"/);
    expect(systemSfc).toMatch(/<AmCard\s+v-if="caps\.isMobile"[^>]*data-testid="mobile-companion-card"/);

    // 她主动来电全端支持，精确闹钟告警仅 Android
    expect(systemSfc).toMatch(/<AmCard\s+v-if="caps\.proactiveCall && snapshot\.capabilities\.fun\?\.callMe"[^>]*data-testid="call-me-card"/);
    expect(systemSfc).toContain('v-if="caps.mobileExactAlarm && snapshot.capabilities.fun.callMe.enabled && alarmCaps && !alarmCaps.exactAlarm"');

    // 系统权限行收敛到 caps.value.systemPermissionKeys
    expect(systemSfc).toContain('caps.value.systemPermissionKeys.map');
  });

  it('SettingsView、PermissionsView、ToolsView、TogetherView、RemindersView 统一使用能力矩阵', () => {
    // SettingsView：桌面隐藏震动与保活，Android 显示保活与震动，iOS 显示震动隐藏 Android 保活
    expect(settingsSfc).toContain('usePlatformCapabilities');
    expect(settingsSfc).not.toContain('isNsgoDesktop(');
    expect(settingsSfc).not.toContain('isAndroid(');
    expect(settingsSfc).toContain('v-if="caps.mobileHaptics"');
    expect(settingsSfc).toContain('v-if="caps.mobileBackgroundKeepAlive"');

    // PermissionsView：按能力矩阵过滤系统权限项与能力授权项（桌面隐藏拨号盘）
    expect(permissionsSfc).toContain('usePlatformCapabilities');
    expect(permissionsSfc).toContain('supportsPermissionGuideKey');
    expect(permissionsSfc).toContain('DeviceControlCard');
    expect(permissionsSfc).toContain('data-testid="permissions-hint-android"');
    expect(permissionsSfc).toContain('data-testid="permissions-hint-ios"');
    expect(permissionsSfc).toContain('data-testid="permissions-hint-desktop"');

    // ToolsView：按能力矩阵过滤手机专属工具（桌面隐藏震动与拨号）
    expect(toolsSfc).toContain('usePlatformCapabilities');
    expect(toolsSfc).toContain('supportsToolInView');

    // TogetherView：仅 Android 支持画中画
    expect(togetherSfc).toContain('usePlatformCapabilities');
    expect(togetherSfc).toContain('caps.value.mobilePip');

    // RemindersView：区分桌面与移动页眉和页脚，不再把手机写成桌面端
    expect(remindersSfc).toContain('usePlatformCapabilities');
    expect(remindersSfc).toContain("caps.isDesktop ? 'Desktop · Reminders' : 'Mobile · Reminders'");
    expect(remindersSfc).not.toContain('仅 NSGo 桌面端可用');
  });

  it('三端模拟条件断言：desktop / android(host) / ios 的关键区块可见性矩阵', () => {
    const desktop = resolvePlatformCapabilities({ platform: 'macos', inNsgo: true });
    const android = resolvePlatformCapabilities({ platform: 'android', inNsgo: true, androidHost: true });
    const ios = resolvePlatformCapabilities({ platform: 'ios', inNsgo: true });

    // Desktop: 桌宠/看屏/摄像头摸/热键/输入控制/自更新可见，移动项全关
    expect([
      desktop.desktopPetWindow,
      desktop.desktopScreenCapture,
      desktop.cameraHandTracking,
      desktop.physicalKeyHotkeys,
      desktop.desktopInputControl,
      desktop.desktopAutoUpdateInstaller,
    ]).toEqual([true, true, true, true, true, true]);
    expect([
      desktop.mobileOverlayPet,
      desktop.mobileHomeWidget,
      desktop.mobilePip,
      desktop.mobileVideoWatchL0,
      desktop.mobileScreenCaptureL1,
      desktop.mobileBackgroundKeepAlive,
      desktop.mobileHaptics,
      desktop.mobileDialer,
    ]).toEqual([false, false, false, false, false, false, false, false]);

    // Android (android-host): 悬浮窗/小组件/固定/PiP/L0/L1/锁屏来电/精确闹钟/保活/震动/APK 更新可见，桌面项全关
    expect([
      android.mobileOverlayPet,
      android.mobileHomeWidget,
      android.mobileWidgetPin,
      android.mobilePip,
      android.mobileVideoWatchL0,
      android.mobileScreenCaptureL1,
      android.mobileLockScreenCall,
      android.mobileExactAlarm,
      android.mobileBackgroundKeepAlive,
      android.mobileHaptics,
      android.mobileApkUpdate,
    ]).toEqual([true, true, true, true, true, true, true, true, true, true, true]);
    expect([
      android.desktopPetWindow,
      android.desktopScreenCapture,
      android.cameraHandTracking,
      android.physicalKeyHotkeys,
      android.desktopInputControl,
    ]).toEqual([false, false, false, false, false]);

    // iOS: 仅保留小组件（不含一键固定）、震动、主动来电、App Store 更新与音频保活；隐藏所有桌面项与 Android 专属项
    expect([
      ios.mobileHomeWidget,
      ios.mobileHaptics,
      ios.proactiveCall,
      ios.iosStoreUpdate,
      ios.iosAudioKeepAlive,
    ]).toEqual([true, true, true, true, true]);
    expect([
      ios.desktopPetWindow,
      ios.desktopScreenCapture,
      ios.cameraHandTracking,
      ios.mobileOverlayPet,
      ios.mobileWidgetPin,
      ios.mobilePip,
      ios.mobileVideoWatchL0,
      ios.mobileScreenCaptureL1,
      ios.mobileLockScreenCall,
      ios.mobileExactAlarm,
      ios.mobileBackgroundKeepAlive,
      ios.mobileApkUpdate,
    ]).toEqual([false, false, false, false, false, false, false, false, false, false, false, false]);
  });
});
