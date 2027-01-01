// @vitest-environment happy-dom
import { resolve } from 'node:path';
import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createMemoryHistory, createRouter, RouterView } from 'vue-router';
import { nextTick } from 'vue';
import { onboardingRedirect, postAuthTarget } from '@/app/platform/onboarding';
import { removeStorage } from '@/app/platform/storage';
import * as media from '@/app/platform/mediaPermissions';
import { microphoneInUse } from '@/app/platform/microphone';
import PermissionsView from './PermissionsView.vue';
import { resolvePlatformCapabilities } from '@/app/platform/platformCapabilities';

const sfc = readFileSync(resolve(__dirname, './PermissionsView.vue'), 'utf8');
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
    expect(script).toContain('if (disposed || pending.value) return;');
    expect(script).toContain('if (probeQueued)');
    expect(script).toContain("it.state !== 'granted' && it.state !== 'unavailable'");
  });

  it('两项都授权后才可跳过或完成，拒绝和不可用时可以重试和打开设置', () => {
    expect(template).toMatch(/class="page__skip"\s+:disabled="!canContinue"\s+:title="requirementHint"/);
    expect(template.match(/:disabled="!canContinue"[\s\S]{0,110}@click="done"/g)).toHaveLength(2);
    expect(script).toContain('请允许她使用麦克风和摄像头后再继续。缺少的设备会自动跳过');
    expect(script).toContain("requiredMediaGranted(itemStateOf('mic'), itemStateOf('camera'))");
    expect(script).toContain('!pending.value && requiredGranted.value');
    expect(script).toContain('onBeforeRouteLeave');
    expect(script).toContain('probeMediaEvidence');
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
    expect(done).toMatch(/if \(!firstVisit && permissionsNext\(window\.history\.state\?\.back\)\)\s*\{\s*router\.back\(\);\s*return;/);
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
    expect(script).toContain('if (c.realtimeCall && itemStateOf(\'mic\') !== \'unavailable\')');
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
  const stageSfc = readFileSync(resolve(__dirname, '../chat/StageView.vue'), 'utf8');
  const profileSfc = readFileSync(resolve(__dirname, '../account/ProfileView.vue'), 'utf8');
  const settingsSfc = readFileSync(resolve(__dirname, '../account/SettingsView.vue'), 'utf8');
  const systemSfc = readFileSync(resolve(__dirname, '../tools/SystemView.vue'), 'utf8');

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

vi.mock('@/app/stores/permissions', () => ({
  useAmPermissionStore: () => ({ abilities: [], stateLabel: () => '' }),
}));
vi.mock('@/app/components/permissions/DeviceControlCard.vue', () => ({ default: { render: () => null } }));
vi.mock('@/app/platform/feedback', () => ({ toast: vi.fn(), tapFeedback: vi.fn() }));
const back = vi.hoisted(() => ({ handler: undefined as (() => boolean) | undefined }));
vi.mock('@/app/platform/navigation', () => ({
  onBackButton(handler: () => boolean) {
    back.handler = handler;
    return () => { back.handler = undefined; };
  },
}));

const states: media.MediaGrant[] = ['granted', 'denied', 'unknown', 'unavailable'];
const both = '[data-testid="request-required"]';
const mic = '[data-testid="required-mic"]';
const camera = '[data-testid="required-camera"]';
const skip = '.page__skip';
const feature = '[data-testid="mobile-feature-realtime-voice"]';
const allowed = new Set(['granted/granted', 'granted/unavailable', 'unavailable/granted', 'unavailable/unavailable']);

function browser(microphone: media.MediaGrant, camera: media.MediaGrant) {
  const grants = { microphone, camera };
  const query = vi.fn(async ({ name }: { name: keyof typeof grants }) => {
    const state = grants[name];
    return { state: state === 'unavailable' ? 'granted' : state === 'unknown' ? 'prompt' : state };
  });
  const devices = Object.assign(new EventTarget(), {
    getUserMedia: vi.fn(),
    enumerateDevices: vi.fn(async () => [
      { kind: 'audiooutput' },
      ...(grants.microphone === 'unavailable' ? [] : [{ kind: 'audioinput' }]),
      ...(grants.camera === 'unavailable' ? [] : [{ kind: 'videoinput' }]),
    ]),
  });
  vi.stubGlobal('navigator', { mediaDevices: devices, permissions: { query } });
  return { grants, devices, query };
}

function stream() {
  const stop = vi.fn();
  const tracks = () => [{ stop }];
  return { stop, getTracks: tracks, getAudioTracks: tracks, getVideoTracks: tracks };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(done => { resolve = done; });
  return { promise, resolve };
}

let cleanup: (() => void) | undefined;
async function openPage(path = '/permissions') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/permissions', name: 'permissions', component: PermissionsView },
      ...['chat', 'settings', 'abilities', 'voice', 'call', 'history'].map(name =>
        ({ path: '/' + name, name, component: { render: () => null } })),
    ],
  });
  router.beforeEach(to => onboardingRedirect(to));
  await router.push(path);
  const page = mount(RouterView, { global: { plugins: [router] } });
  cleanup = () => { page.unmount(); cleanup = undefined; };
  await flushPromises();
  return { page, router };
}

describe('首访真实页面与路由', () => {
  beforeEach(() => {
    removeStorage('permissionsSeen');
    vi.stubGlobal('isSecureContext', true);
  });
  afterEach(() => {
    cleanup?.();
    expect(back.handler).toBeUndefined();
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    removeStorage('permissionsSeen');
    expect(microphoneInUse()).toBe(false);
  });

  it.each(states.flatMap(m => states.map(c => [m, c] as const)))('麦克风 %s，摄像头 %s', async (m, c) => {
    const { devices } = browser(m, c);
    const { page, router } = await openPage('/history?from=widget');
    const pass = allowed.has(m + '/' + c);
    expect(page.get<HTMLButtonElement>(skip).element.disabled).toBe(!pass);
    expect(page.find('.summary__acts .btn--primary').text()).toBe(pass ? '继续' : '一键授权第一项');
    expect(page.text().includes('她能做什么')).toBe(pass);
    expect(page.get(mic).text()).toContain('语音消息');
    expect(page.get(camera).text()).toContain('拍的画面');
    expect(page.text()).toContain('可选权限');
    expect(page.text()).not.toMatch(/RECORD_AUDIO|POST_NOTIFICATIONS|android\.permission/);
    expect(devices.getUserMedia).not.toHaveBeenCalled();
    expect(postAuthTarget()).toBe('permissions');
    await page.get(skip).trigger('click');
    await flushPromises();
    if (!pass) {
      expect(back.handler?.()).toBe(true);
      await router.push('/chat');
      expect(router.currentRoute.value.name).toBe('permissions');
      expect(postAuthTarget()).toBe('permissions');
    } else {
      expect(router.currentRoute.value.fullPath).toBe('/history?from=widget');
      expect(postAuthTarget()).toBe('chat');
    }
  });

  it('无设备 API 仍留在本页，浏览器设置入口给出手动路径', async () => {
    vi.stubGlobal('navigator', {});
    const { page, router } = await openPage();
    expect(page.get(mic).text()).toContain('无法访问设备');
    await page.get(both).trigger('click');
    await flushPromises();
    expect(page.get<HTMLButtonElement>(skip).element.disabled).toBe(true);
    await page.get(camera + ' .row__settings').trigger('click');
    expect(page.get('[data-testid="settings-path"]').text()).toMatch(/地址栏.*网站设置.*摄像头/);
    await router.replace('/voice');
    expect(router.currentRoute.value.name).toBe('permissions');
    expect(postAuthTarget()).toBe('permissions');
  });

  it('拒绝后可再次申请，合并同项快捷键，继续时拒绝外站回跳', async () => {
    const { devices } = browser('granted', 'unknown');
    const video = stream();
    devices.getUserMedia.mockRejectedValueOnce({ name: 'NotAllowedError' }).mockResolvedValueOnce(video);
    const { page, router } = await openPage('/permissions?next=javascript:alert(1)');
    await Promise.all([
      page.get(camera + ' .row__go').trigger('click'),
      page.get('[data-testid="permissions-fix-first"]').trigger('click'),
    ]);
    await flushPromises();
    expect(devices.getUserMedia).toHaveBeenCalledTimes(1);
    expect(page.get(camera).text()).toMatch(/拍的画面.*拒绝.*重新申请/);
    expect(back.handler?.()).toBe(true);
    await router.push('/history');
    expect(router.currentRoute.value.name).toBe('permissions');
    expect(postAuthTarget()).toBe('permissions');
    await page.get(both).trigger('click');
    await flushPromises();
    expect(devices.getUserMedia.mock.calls).toEqual([[{ video: true, audio: false }], [{ video: true, audio: false }]]);
    expect(video.stop).toHaveBeenCalledOnce();
    await page.get('.summary__acts .btn--primary').trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.name).toBe('chat');
    expect(postAuthTarget()).toBe('chat');
  });

  it('双击只触发一轮串行申请，第一项释放后才开第二项，返回键不能提前完成', async () => {
    const { devices } = browser('unknown', 'unknown');
    const audio = deferred<ReturnType<typeof stream>>();
    const video = deferred<ReturnType<typeof stream>>();
    const first = stream();
    const second = stream();
    devices.getUserMedia.mockReturnValueOnce(audio.promise).mockReturnValueOnce(video.promise);
    const { page, router } = await openPage();
    await Promise.all([page.get(both).trigger('click'), page.get(both).trigger('click')]);
    expect(devices.getUserMedia.mock.calls).toEqual([[{ audio: true }]]);
    expect(page.get<HTMLButtonElement>(both).element.disabled).toBe(true);
    expect(page.get<HTMLButtonElement>(camera + ' .row__go').element.disabled).toBe(true);
    expect(back.handler?.()).toBe(true);
    await router.push('/voice');
    expect(router.currentRoute.value.name).toBe('permissions');
    expect(postAuthTarget()).toBe('permissions');
    window.dispatchEvent(new Event('focus'));
    audio.resolve(first);
    await flushPromises();
    expect(first.stop).toHaveBeenCalledOnce();
    expect(microphoneInUse()).toBe(false);
    expect(page.get(mic).text()).toContain('已授权');
    expect(page.get<HTMLButtonElement>(skip).element.disabled).toBe(true);
    expect(devices.getUserMedia.mock.calls).toEqual([[{ audio: true }], [{ video: true, audio: false }]]);
    expect(first.stop.mock.invocationCallOrder[0]).toBeLessThan(devices.getUserMedia.mock.invocationCallOrder[1]);
    window.dispatchEvent(new Event('focus'));
    video.resolve(second);
    await flushPromises();
    expect(second.stop).toHaveBeenCalledOnce();
    expect(page.get<HTMLButtonElement>(skip).element.disabled).toBe(false);
    expect(back.handler?.()).toBe(true);
    await flushPromises();
    expect(router.currentRoute.value.name).toBe('chat');
    expect(postAuthTarget()).toBe('chat');
  });

  it.each(['unmount', 'call', 'timeout'])('申请中 %s 释放麦克风，迟到的流不写已读也不启动相机', async mode => {
    vi.useFakeTimers();
    const { devices } = browser('unknown', 'unknown');
    const late = deferred<ReturnType<typeof stream>>();
    devices.getUserMedia.mockReturnValueOnce(late.promise);
    const { page, router } = await openPage();
    await page.get(both).trigger('click');
    expect(microphoneInUse()).toBe(true);
    if (mode === 'unmount') cleanup?.();
    if (mode === 'call') await router.replace('/call');
    if (mode === 'timeout') {
      await vi.advanceTimersByTimeAsync(30_000);
      expect(page.get(mic).text()).toContain('超时');
      expect(page.get<HTMLButtonElement>(both).element.disabled).toBe(false);
    }
    await flushPromises();
    expect(microphoneInUse()).toBe(false);
    cleanup?.();
    const fresh = await openPage('/chat');
    const result = stream();
    late.resolve(result);
    await flushPromises();
    expect(result.stop).toHaveBeenCalledOnce();
    expect(devices.getUserMedia).toHaveBeenCalledOnce();
    expect(fresh.page.get<HTMLButtonElement>(skip).element.disabled).toBe(true);
    expect(postAuthTarget()).toBe('permissions');
  });

  it('旧探测在新探测之后返回也不能覆盖拒绝，去抖期间不能点击旧授权', async () => {
    vi.useFakeTimers();
    const { grants } = browser('granted', 'granted');
    const probe = vi.spyOn(media, 'probeMediaEvidence');
    const { page } = await openPage();
    expect(page.get<HTMLButtonElement>(skip).element.disabled).toBe(false);
    const old = deferred<media.MediaEvidence>();
    probe.mockImplementationOnce(() => old.promise);
    window.dispatchEvent(new Event('focus'));
    await nextTick();
    expect(page.get<HTMLButtonElement>(skip).element.disabled).toBe(true);
    await vi.advanceTimersByTimeAsync(100);
    const [, , previous] = probe.mock.calls[2];
    grants.microphone = 'denied';
    window.dispatchEvent(new Event('focus'));
    await vi.advanceTimersByTimeAsync(100);
    expect(probe.mock.calls[4][2]!.probeId).not.toBe(previous!.probeId);
    old.resolve({ ...previous!, key: 'mic', state: 'granted', reason: 'granted' });
    await flushPromises();
    expect(page.get(mic).text()).toContain('已拒绝');
    expect(page.get<HTMLButtonElement>(skip).element.disabled).toBe(true);
  });

  it('聚合 focus、visibilitychange、devicechange，清理已排队任务和原设备监听', async () => {
    vi.useFakeTimers();
    const { devices, query, grants } = browser('granted', 'granted');
    const remove = vi.spyOn(devices, 'removeEventListener');
    const { page } = await openPage();
    const focus = () => window.dispatchEvent(new Event('focus'));
    const visible = () => document.dispatchEvent(new Event('visibilitychange'));
    const change = () => devices.dispatchEvent(new Event('devicechange'));
    grants.camera = 'denied';
    focus(); visible(); change();
    await vi.advanceTimersByTimeAsync(150);
    expect(query).toHaveBeenCalledTimes(4);
    expect(page.get(camera).text()).toContain('已拒绝');
    for (const fire of [visible, change, focus]) {
      query.mockClear();
      fire();
      await vi.advanceTimersByTimeAsync(150);
      expect(query).toHaveBeenCalledTimes(2);
    }
    change();
    vi.stubGlobal('navigator', {});
    cleanup?.();
    expect(remove).toHaveBeenCalledWith('devicechange', expect.any(Function));
    focus(); visible(); change();
    await vi.advanceTimersByTimeAsync(150);
    expect(query).toHaveBeenCalledTimes(2);
    expect(devices.getUserMedia).not.toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);
  });

  it.each(['false', 'throw', 'timeout', 'opened'])('原生设置 %s 可恢复，宿主 resume 只探测，功能入口共用门禁', async mode => {
    vi.useFakeTimers();
    let status = 'denied';
    const call = vi.fn(async (op: string, args: { name?: string }) => {
      if (op === 'permission.status') return { status: args.name === 'camera' ? status : 'granted' };
      if (op === 'permission.openSettings') {
        if (mode === 'throw') throw Error('unsupported');
        if (mode === 'timeout') return new Promise<never>(() => {});
        return { opened: mode === 'opened' };
      }
      return {};
    });
    vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', platform: 'ios', call });
    const resume = () => window.dispatchEvent(new MessageEvent('message', {
      data: { event: 'app.stateChange', data: { active: true } },
    }));
    const { page, router } = await openPage();
    const settings = camera + ' .row__settings';
    expect(page.get<HTMLButtonElement>(feature + ' button').element.disabled).toBe(true);
    await page.get(feature + ' button').trigger('click');
    expect(postAuthTarget()).toBe('permissions');
    await Promise.all([page.get(settings).trigger('click'), page.get(settings).trigger('click')]);
    await vi.advanceTimersByTimeAsync(5000);
    expect(call.mock.calls.filter(([op]) => op === 'permission.openSettings')).toHaveLength(1);
    if (mode !== 'opened') expect(page.get('[data-testid="settings-path"]').text()).toMatch(/系统设置.*Amadeus.*权限.*摄像头/);
    expect(page.get<HTMLButtonElement>(settings).element.disabled).toBe(false);
    status = 'granted';
    resume(); resume();
    await vi.advanceTimersByTimeAsync(150);
    expect(call.mock.calls.filter(([op]) => op === 'permission.status')).toHaveLength(4);
    expect(call.mock.calls.some(([op]) => op === 'permission.request')).toBe(false);
    await page.get(feature + ' button').trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.name).toBe('voice');
    expect(postAuthTarget()).toBe('chat');
    resume();
    await vi.advanceTimersByTimeAsync(150);
    expect(call.mock.calls.filter(([op]) => op === 'permission.status')).toHaveLength(4);
  });

  it('宿主晚到切换页面代次，旧浏览器授权失效，原生拒绝仍可重试', async () => {
    vi.useFakeTimers();
    const { devices } = browser('unknown', 'unknown');
    const late = deferred<ReturnType<typeof stream>>();
    devices.getUserMedia.mockReturnValueOnce(late.promise);
    const probe = vi.spyOn(media, 'probeMediaEvidence');
    const { page } = await openPage();
    await page.get(both).trigger('click');
    const call = vi.fn(async (op: string) => ({ status: op === 'permission.request' ? 'granted' : 'denied' }));
    vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', platform: 'ios', call });
    window.dispatchEvent(new MessageEvent('message', { data: { event: 'host.ready' } }));
    await vi.advanceTimersByTimeAsync(150);
    expect(probe.mock.calls[2][2]!.revision).toBeGreaterThan(probe.mock.calls[0][2]!.revision);
    const audio = stream();
    late.resolve(audio);
    await flushPromises();
    expect(audio.stop).toHaveBeenCalledOnce();
    expect(page.get(mic).text()).toContain('已拒绝');
    expect(page.get(camera).text()).toContain('已拒绝');
    expect(devices.getUserMedia).toHaveBeenCalledOnce();
    expect(call.mock.calls.some(([op]) => op === 'permission.request')).toBe(false);
    await page.get(both).trigger('click');
    await flushPromises();
    expect(call.mock.calls.filter(([op]) => op === 'permission.request')).toHaveLength(2);
    expect(page.get<HTMLButtonElement>(skip).element.disabled).toBe(false);
  });

  it('探测超时后可手动申请，刷新重挂只重探，完成前不持久化', async () => {
    vi.useFakeTimers();
    const { devices, query } = browser('granted', 'granted');
    query.mockImplementationOnce(() => new Promise<never>(() => {}));
    const { page } = await openPage();
    await vi.advanceTimersByTimeAsync(5000);
    expect(page.get(mic).text()).toContain('超时');
    expect(page.get<HTMLButtonElement>(skip).element.disabled).toBe(true);
    devices.getUserMedia.mockResolvedValueOnce(stream());
    await page.get(mic + ' .row__go').trigger('click');
    await flushPromises();
    expect(page.get<HTMLButtonElement>(skip).element.disabled).toBe(false);
    cleanup?.();
    expect(localStorage.getItem('CapacitorStorage.permissionsSeen')).toBeNull();
    const fresh = await openPage('/chat');
    expect(fresh.router.currentRoute.value.name).toBe('permissions');
    expect(devices.getUserMedia).toHaveBeenCalledOnce();
    await fresh.page.get(skip).trigger('click');
    await flushPromises();
    expect(localStorage.getItem('CapacitorStorage.permissionsSeen')).toBe('1');
    cleanup?.();
    const next = await openPage('/chat');
    expect(next.router.currentRoute.value.name).toBe('chat');
    expect(query).toHaveBeenCalledTimes(4);
  });

  it('系统设置回执慢于前台事件时合并为一次重探，不重复申请或误写已读', async () => {
    vi.useFakeTimers();
    const opening = deferred<{ opened: boolean }>();
    const call = vi.fn(async (op: string) => {
      if (op === 'permission.openSettings') return opening.promise;
      return { status: 'denied' };
    });
    vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', platform: 'ios', call });
    const { page } = await openPage();
    await page.get(mic + ' .row__settings').trigger('click');
    window.dispatchEvent(new Event('focus'));
    document.dispatchEvent(new Event('visibilitychange'));
    window.dispatchEvent(new MessageEvent('message', { data: { event: 'app.stateChange', data: { active: true } } }));
    await vi.advanceTimersByTimeAsync(200);
    expect(call.mock.calls.filter(([op]) => op === 'permission.status')).toHaveLength(2);
    opening.resolve({ opened: true });
    await vi.advanceTimersByTimeAsync(150);
    expect(call.mock.calls.filter(([op]) => op === 'permission.status')).toHaveLength(4);
    expect(call.mock.calls.some(([op]) => op === 'permission.request')).toBe(false);
    expect(postAuthTarget()).toBe('permissions');
  });

  it('可选通知超时不锁住必选项，迟到的通知授权不改写页面', async () => {
    vi.useFakeTimers();
    browser('granted', 'granted');
    const reply = deferred<string>();
    vi.stubGlobal('Notification', { permission: 'default', requestPermission: () => reply.promise });
    const { page } = await openPage();
    const optional = '[data-testid="permissions-fix-first"]';
    await page.get(optional).trigger('click');
    expect(page.get<HTMLButtonElement>(skip).element.disabled).toBe(true);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(page.get<HTMLButtonElement>(skip).element.disabled).toBe(false);
    reply.resolve('granted');
    await flushPromises();
    expect(page.find(optional).exists()).toBe(true);
    expect(postAuthTarget()).toBe('permissions');
  });

  it('Android 确认缺麦克风只跳过这一项，不开放通话，仍须同意摄像头', async () => {
    const call = vi.fn(async (op: string, args: { name?: string }) => {
      if (op === 'permission.status') return { status: args.name === 'camera' ? 'not-asked' : 'unavailable' };
      if (op === 'permission.request') return { status: 'granted' };
      if (op === 'notification.permission') return new Promise<never>(() => {});
      return {};
    });
    vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', platform: 'android', capabilities: { androidHost: true }, call });
    const { page, router } = await openPage();
    expect(page.get(mic).text()).toContain('已自动跳过');
    expect(page.find(feature).exists()).toBe(false);
    expect(page.get<HTMLButtonElement>(skip).element.disabled).toBe(true);
    await page.get(both).trigger('click');
    await flushPromises();
    expect(call.mock.calls.filter(([op]) => op === 'permission.request'))
      .toEqual([['permission.request', { name: 'camera' }]]);
    expect(page.get<HTMLButtonElement>(skip).element.disabled).toBe(false);
    await page.get(skip).trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.name).toBe('chat');
  });
});
