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

  it('保留系统权限探测、逐项申请与能力授权开关', () => {
    expect(Array.from(script.matchAll(/\bkey: '([^']+)'/g), (match) => match[1])).toEqual([
      'mic', 'notify', 'camera', 'fullscreen', 'exact-alarm', 'battery', 'autostart', 'overlay', 'usage-stats', 'popup',
    ]);
    expect(script).toContain('onMounted(probe)');
    expect(script).toContain('getOverlayPermission');
    expect(script).toContain('openOverlaySettings');
    expect(script).toContain('getVideoWatchStatus');
    expect(script).toContain('openUsageStatsSettings');
    expect(template).toContain('v-for="it in items"');
    expect(template).toContain(':disabled="busy === it.key" @click="request(it)"');
    expect(template).toContain("it.viaSettings ? '去开启' : '授权'");
    expect(template).toContain('v-for="p in visiblePermissionCatalog"');
    expect(script).toContain('PERMISSION_CATALOG.filter');
    expect(template).toContain(':model-value="perms.isGranted(p.key)"');
    expect(template).toContain('@update:model-value="perms.toggle(p.key)"');
  });

  it('done 仍记录已查看，按历史返回或进入聊天页', () => {
    const done = script.split('const done = () => {')[1];
    expect(done).toContain('markPermissionsSeen()');
    expect(done).toMatch(/if \(window\.history\.state\?\.back\)\s*\{\s*router\.back\(\);\s*return;/);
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
    expect(script).toContain('使用情况访问权限 + 本次系统投屏授权 + 在系统能力开启开关');
    expect(script).toContain('getMobileScreenStatus');
    expect(script).toContain("section: 'mobile-screen-look'");

    expect(script).toContain("id: 'realtime-voice'");
    expect(script).toContain('if (c.realtimeCall)');
    expect(script).toContain("title: '实时通话 / 录音'");
    expect(script).toContain("router.push({ name: 'voice' })");
    expect(script).toContain("router.push({ name: 'chat' })");

    expect(script).toContain("id: 'video-watch'");
    expect(script).toContain('if (c.mobileVideoWatchL0)');
    expect(script).toContain("title: '刷视频提醒'");
    expect(script).toContain("section: 'mobile-video-watch'");

    expect(script).toContain("id: 'battery-keepalive'");
    expect(script).toContain('if (c.mobileBackgroundKeepAlive)');
    expect(script).toContain("title: '后台保活 / 电池限制'");
    expect(script).toContain("router.push({ name: 'settings' })");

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

  it('StageView 仅在移动端于 focus-dock 展示紧凑「手机功能」按钮，桌面端不渲染', () => {
    const dockBlock =
      stageSfc.match(/data-testid="stage-focus-dock"[\s\S]*?<div class="stage__dock-right">/)?.[0] ?? '';
    expect(dockBlock).toContain('v-if="caps.isMobile"');
    expect(dockBlock).toContain('data-testid="stage-mobile-features-btn"');
    expect(dockBlock).toContain("router.push({ name: 'permissions' })");
    expect(dockBlock).toContain('<span>手机功能</span>');
    expect(dockBlock).toContain(':title="MOBILE_FEATURES_ENTRY_TITLE"');
    expect(dockBlock).toContain(':aria-label="MOBILE_FEATURES_ENTRY_TITLE"');
    expect(stageSfc).toContain(
      "const MOBILE_FEATURES_ENTRY_TITLE = '手机功能与权限：悬浮窗、截屏说话、实时通话与权限状态';",
    );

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
