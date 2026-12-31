import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { resolvePlatformCapabilities } from '@/app/platform/platformCapabilities';

const sfc = readFileSync(new URL('./PermissionsView.vue', import.meta.url), 'utf8');
const script = sfc.split('</script>')[0];
const template = sfc.match(/<template>([\s\S]*?)<\/template>/)?.[1] ?? '';
const style = sfc.split('<style scoped>')[1];

describe('权限引导页', () => {
  it('「稍后设置」只出现在滚动容器顶部的标题旁，点击仍调用 done', () => {
    const header = template.match(
      /<div class="page__body">\s*<header class="page__header">([\s\S]*?)<\/header>/,
    )?.[1] ?? '';

    expect(header).toContain('class="page__eyebrow"');
    expect(header).toContain('class="page__title"');
    expect(header).toMatch(
      /<AmButton\b[^>]*variant="chip"[^>]*class="page__skip"[^>]*@click="done"[^>]*>\s*稍后设置\s*<\/AmButton>/,
    );
    expect(template.match(/稍后设置/g)).toHaveLength(1);
    expect(template.split('</header>')[1]).not.toContain('page__skip');
  });

  it('页头吸顶且背景不透出列表，按钮保留至少 44px 的触达高度', () => {
    const header = style.match(/\.page__header\s*\{([^}]*)\}/)?.[1] ?? '';
    expect(header).toMatch(/position:\s*sticky/);
    expect(header).toMatch(/top:\s*0;/);
    expect(header).toMatch(/background:\s*var\(--bg\)/);
    expect(style).not.toMatch(/\.page__skip\s*\{[^}]*margin-top:\s*auto/);
    const height = style.match(/\.page__skip\s*\{[^}]*min-height:\s*(\d+)px/);
    expect(Number(height?.[1])).toBeGreaterThanOrEqual(44);
  });

  it('保留系统权限探测、逐项申请与分组管理', () => {
    expect(Array.from(script.matchAll(/\bkey: '([^']+)'/g), (match) => match[1])).toEqual([
      'mic', 'camera', 'notify', 'fullscreen', 'exact-alarm', 'battery', 'autostart', 'overlay', 'usage-stats', 'popup',
    ]);
    expect(script).toContain('onMounted(probe)');
    expect(script).toContain('getOverlayPermission');
    expect(script).toContain('openOverlaySettings');
    expect(script).toContain('getVideoWatchStatus');
    expect(script).toContain('openUsageStatsSettings');
    expect(template).toContain('v-for="it in requiredItems"');
    expect(template).toContain('v-for="it in optionalItems"');
    expect(template.indexOf('v-for="it in requiredItems"')).toBeLessThan(template.indexOf('data-testid="mobile-features-section"'));
    expect(template).toContain(':disabled="pending" @click="request(it)"');
    expect(template).toContain("it.viaSettings ? '去开启' : '授权'");
    expect(template).toContain('设备控制');
    expect(template).toContain('隐私与数据');
    expect(template).toContain('Agent 行为');
    expect(template).toContain('DeviceControlCard');
    expect(template).not.toContain('perms.isGranted');
    expect(template).toContain('@click="requestRequired"');
    expect(script).toContain('probeInFlight || busy.value || requestingBoth');
    expect(script).toContain("it.state !== 'granted' && it.state !== 'unavailable'");
  });

  it('两项都授权后才可跳过或完成，拒绝和不可用时可以重试和打开设置', () => {
    expect(template).toMatch(/class="page__skip"\s+:disabled="!canContinue"\s+:title="requirementHint"/);
    expect(template.match(/:disabled="!canContinue"[\s\S]{0,110}@click="done"/g)).toHaveLength(2);
    expect(script).toContain('两项未全部授权前无法继续');
    expect(script).toContain("requiredMediaGranted(itemStateOf('mic'), itemStateOf('camera'))");
    expect(script).toContain('!pending.value && requiredGranted.value');
    expect(script).toContain('onBeforeRouteLeave');
    expect(script).toContain('probeMediaGrant');
    expect(script).toContain('requestMediaGrant');
    expect(template).toContain('重新申请');
    expect(template).toContain('goToSettings(it.key)');
    expect(style).toMatch(/\.page__body > \*\s*\{\s*flex:\s*0 0 auto/);
  });

  it('done 在守卫后记录已查看，首启恢复原目标，再次访问按历史返回或进入聊天页', () => {
    const done = script.split('const done = () => {')[1];
    expect(done).toMatch(/if \(!canContinue\.value\) return;[\s\S]*markPermissionsSeen\(\)/);
    expect(done).toContain('permissionsNext(route.query.next)');
    expect(done).toContain('if (next) return router.replace(next)');
    expect(done).toMatch(/if \(!firstVisit && window\.history\.state\?\.back\)\s*\{\s*router\.back\(\);\s*return;/);
    expect(done).toContain("router.replace({ name: 'chat' })");
  });

  it('顶部提供权限状态总览与一键处理第一个缺失项，沿用现有 probe 且不增加轮询', () => {
    expect(template).toContain('data-testid="permissions-summary"');
    expect(template).toContain('已就绪（');
    expect(template).toContain('还有 ${missingCheckableItems.length} 项需要开启');
    expect(template).toContain('data-testid="permissions-fix-first"');
    expect(template).toContain('@click="request(firstMissingItem)"');
    expect(script).toContain("new Set<PermissionGuideKey>(['autostart', 'popup'])");
    expect(script).not.toContain('setInterval');
  });

  it('聚合「手机功能」区块：仅移动端展示 5 项核心功能、清晰说明与 CTA，失败有 toast', () => {
    expect(template).toContain('v-if="caps.isMobile && mobileFeatures.length > 0"');
    expect(template).toContain('data-testid="mobile-features-section"');
    expect(template).toContain('<AmSectionTitle>手机功能</AmSectionTitle>');
    expect(template).toContain(':data-testid="`mobile-feature-${feat.id}`"');
    expect(template).toContain('<AmListRow');
    expect(template).toContain('<AmBadge :tone="feat.badgeTone">{{ feat.badgeText }}</AmBadge>');

    // 5 项核心功能与能力矩阵门控
    expect(script).toContain("id: 'overlay-pet'");
    expect(script).toContain('if (c.mobileOverlayPet)');
    expect(script).toContain("title: '悬浮窗陪伴'");
    expect(script).toContain("section: 'mobile-overlay'");

    expect(script).toContain("id: 'screen-look'");
    expect(script).toContain('if (c.mobileScreenCaptureL1)');
    expect(script).toContain("title: '截屏说话 / 看看这条'");
    expect(script).toContain('使用情况访问权限 + 本次系统投屏授权');
    expect(script).toContain('getMobileScreenStatus');
    expect(script).toContain("section: 'mobile-screen-look'");

    expect(script).toContain("id: 'realtime-voice'");
    expect(script).toContain('if (c.realtimeCall)');
    expect(script).toContain("title: '实时通话 / 录音'");
    expect(script).toContain("goToFeature({ name: 'voice' })");
    expect(script).toContain("goToFeature({ name: 'chat' })");

    expect(script).toContain("id: 'video-watch'");
    expect(script).toContain('if (c.mobileVideoWatchL0)');
    expect(script).toContain("title: '刷视频提醒'");
    expect(script).toContain("section: 'mobile-video-watch'");

    expect(script).toContain("id: 'battery-keepalive'");
    expect(script).toContain('if (c.mobileBackgroundKeepAlive)');
    expect(script).toContain("title: '后台保活 / 电池限制'");
    expect(script).toContain("goToFeature({ name: 'settings' })");

    // 不可用 / 打开失败时给 toast 反馈
    expect(script).toContain('未能自动打开悬浮窗设置');
    expect(script).toContain('未能自动打开使用情况访问设置');
    expect(script).toContain('无法拉起电池豁免弹窗');
  });
});

describe('手机端功能与权限入口前置（StageView / ProfileView / SettingsView / SystemView）', () => {
  const stageSfc = readFileSync(new URL('../chat/StageView.vue', import.meta.url), 'utf8');
  const profileSfc = readFileSync(new URL('../account/ProfileView.vue', import.meta.url), 'utf8');
  const settingsSfc = readFileSync(new URL('../account/SettingsView.vue', import.meta.url), 'utf8');
  const systemSfc = readFileSync(new URL('../tools/SystemView.vue', import.meta.url), 'utf8');

  it('StageView 首页不再常驻权限按钮（入口收进设置），且不因 watch 注册时读取未初始化状态而丢失首屏', () => {
    const dockBlock =
      stageSfc.match(/data-testid="stage-focus-dock"[\s\S]*?<div class="stage__dock-right">/)?.[0] ?? '';
    expect(dockBlock).not.toContain('v-if="caps.isMobile"');
    const watchStart = stageSfc.indexOf('() => screenLookPhase.value,');
    expect(watchStart).toBeGreaterThan(stageSfc.indexOf('const screenLookPhase = ref'));
    expect(watchStart).toBeGreaterThan(stageSfc.indexOf('const screenWatchState = ref'));
    // 用户要求：手机权限控制按钮不要放在首页，统一放到设置/我的里。
    expect(stageSfc).not.toContain('data-testid="stage-mobile-features-btn"');
    expect(stageSfc).not.toContain('手机功能与权限');
    expect(dockBlock).not.toContain("router.push({ name: 'permissions' })");

    const desktopCaps = resolvePlatformCapabilities({ platform: 'macos', inNsgo: true });
    const webCaps = resolvePlatformCapabilities({ platform: '', inNsgo: false });
    const androidCaps = resolvePlatformCapabilities({ platform: 'android', inNsgo: true, androidHost: true });
    const iosCaps = resolvePlatformCapabilities({ platform: 'ios', inNsgo: true });
    expect(desktopCaps.isMobile).toBe(false);
    expect(webCaps.isMobile).toBe(false);
    expect(androidCaps.isMobile).toBe(true);
    expect(iosCaps.isMobile).toBe(true);
  });

  it('ProfileView 仅移动端展示「手机功能与权限」入口并跳 /permissions', () => {
    expect(profileSfc).toContain('usePlatformCapabilities');
    expect(profileSfc).toMatch(
      /<AmListRow[\s\S]*?v-if="caps\.isMobile"[\s\S]*?title="手机功能与权限"[\s\S]*?desc="悬浮窗、截屏说话、实时通话、通知、使用情况与电池保活"[\s\S]*?data-testid="profile-mobile-permissions-row"[\s\S]*?@click="router\.push\(\{ name: 'permissions' \}\)"/,
    );
  });

  it('SettingsView 提升 Android 入口可发现性并保持桌面端文案不变', () => {
    // 桌面端文案保持原样
    expect(settingsSfc).toContain("'系统能力与桌宠'");
    expect(settingsSfc).toContain("'桌宠定时冒泡、全局快捷键、看屏与内置 MCP'");
    expect(settingsSfc).toContain("'权限与能力授权'");
    expect(settingsSfc).toContain("'麦克风、摄像头、通知权限及能力授权'");

    // Android 入口文案明确列出核心能力与权限
    expect(settingsSfc).toContain("'系统能力与伴随'");
    expect(settingsSfc).toContain("'悬浮窗、截屏说话、刷视频提醒、小组件与主动来电'");
    expect(settingsSfc).toContain("'手机功能与权限'");
    expect(settingsSfc).toContain("'悬浮窗、截屏说话、实时通话、通知、使用情况与电池保活'");
  });

  it('SystemView 支持从权限聚合页跳到悬浮窗/刷视频提醒/看看这条对应区块', () => {
    expect(systemSfc).toContain('id="mobile-overlay"');
    expect(systemSfc).toContain('id="mobile-video-watch"');
    expect(systemSfc).toContain('id="mobile-screen-look"');
    expect(systemSfc).toContain('route.query.section');
    expect(systemSfc).toContain('scrollToRequestedSection');
  });
});
