import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createMemoryHistory, createRouter } from 'vue-router';
import { resolveAuthGuard } from '@/app/router/authGuard';
import { appRoutes, rootRedirect } from '@/app/router/routes';
import { clearAuthStorage, removeStorage, setStorage } from './storage';
import { navigateToPath } from './nsgoNavigate';
import { markPermissionsSeen, onboardingRedirect, permissionsNext, postAuthTarget } from './onboarding';

function createTestRouter(loggedIn: boolean) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/', redirect: rootRedirect }, ...appRoutes.filter(r => r.name)
      .map(({ path, name, meta }) => ({ path, name, meta, component: {} }))],
  });
  router.beforeEach(to => onboardingRedirect(to) ?? resolveAuthGuard(to, loggedIn));
  return router;
}

beforeEach(() => {
  removeStorage('permissionsSeen');
  removeStorage('amadeus.lastPage');
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe.each(['web', 'linux', 'macos', 'windows', 'android', 'ios'])('首启权限引导 %s', (platform) => {
  it.each([false, true])('登录状态 %s：首启先授权，完成后恢复原目标，再次启动不拦截', async loggedIn => {
    if (platform !== 'web') vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', platform });
    for (const path of ['/', '/chat', '/login', '/register', '/settings?tab=voice']) {
      const router = createTestRouter(loggedIn);
      await router.push(path);
      expect(router.currentRoute.value.name).toBe('permissions');
      const next = permissionsNext(router.currentRoute.value.query.next);
      expect(next).toBe(path === '/' ? '/chat' : path);
      expect(postAuthTarget()).toBe('permissions');
      markPermissionsSeen();
      await router.replace(next!);
      const expected = path === '/settings?tab=voice' && !loggedIn ? '/login'
        : path === '/' || (path === '/login' && loggedIn) ? '/chat' : path.split('?')[0];
      expect(router.currentRoute.value.path).toBe(expected);
      clearAuthStorage();
      const second = createTestRouter(loggedIn);
      await second.push('/');
      expect(second.currentRoute.value.name).toBe('chat');
      expect(postAuthTarget()).toBe('chat');
      removeStorage('permissionsSeen');
    }
  });
});

it('直达权限页、来电、桌宠不中转、不写 seen；返回普通页面仍须完成引导', async () => {
  const host = { host: 'nsgo', platform: 'android', info: { petWindow: false } };
  vi.stubGlobal('window', { __AMADEUS_NATIVE__: host, __AMADEUS_PENDING_NAV__: '/voice?from=call' });
  const router = createTestRouter(true);
  for (const path of ['/permissions', '/call', '/voice?from=call', '/pet-chat']) {
    host.info.petWindow = path === '/pet-chat';
    await router.push(path);
    expect(router.currentRoute.value.fullPath).toBe(path);
    expect(postAuthTarget()).toBe('permissions');
  }
  await router.push('/chat');
  expect(router.currentRoute.value.name).toBe('permissions');
  const guest = createTestRouter(false);
  await guest.push('/voice?from=call');
  expect(guest.currentRoute.value.name).toBe('login');
  expect(guest.currentRoute.value.query.redirect).toBe('/voice?from=call');
});

it('不回跳外站、协议相对路径或权限页自身', () => {
  for (const path of ['https://example.org', '//example.org', '/\\example.org', '/permissions', '/permissions/?next=/chat', ['/chat']]) {
    expect(permissionsNext(path)).toBeNull();
  }
});

it.each([true, false])('登录 %s 时深链、普通语音、伪专窗和离线恢复都先过首访门', async loggedIn => {
  vi.stubGlobal('navigator', { onLine: false });
  vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', platform: 'android' });
  await setStorage('amadeus.lastPage', 'history');
  await setStorage('permissionsSeen', '0');
  for (const path of ['/', '/voice', '/voice?from=call', '/voice?from=widget', '/pet-chat', '/history/old',
    '/chat?offline=1', '/system', '/reminders', '/providers', '/dev/stage', '/settings/abilities']) {
    const router = createTestRouter(loggedIn);
    await router.push(path);
    expect(router.currentRoute.value.name, path).toBe('permissions');
    expect(router.currentRoute.value.query.next).toBe(path === '/' ? '/history' : path);
    expect(postAuthTarget()).toBe('permissions');
  }
});

it('组件唤起、历史回退和重启不写已读，完成首访后仍执行登录守卫', async () => {
  const router = createTestRouter(false);
  markPermissionsSeen();
  await router.push('/chat');
  await router.push('/call');
  removeStorage('permissionsSeen');
  const returned = new Promise<void>(resolve => {
    const off = router.afterEach(() => { off(); resolve(); });
  });
  router.back();
  await returned;
  expect(router.currentRoute.value.name).toBe('permissions');
  expect(await navigateToPath(router, '/voice')).toBe(false);
  expect(router.currentRoute.value.name).toBe('permissions');
  expect(router.currentRoute.value.query.next).toBe('/voice');
  expect(postAuthTarget()).toBe('permissions');
  const restart = createTestRouter(false);
  await restart.push('/voice');
  expect(restart.currentRoute.value.name).toBe('permissions');
  markPermissionsSeen();
  await restart.replace('/voice');
  expect(restart.currentRoute.value.name).toBe('login');
  expect(restart.currentRoute.value.query.redirect).toBe('/voice');
});

it('只接受无歧义的站内回跳，保留站内查询和锚点', () => {
  for (const path of ['javascript:alert(1)', 'data:text/html,x', ' //evil', '/%2Fevil', '/%5cevil',
    '/%252fevil', '/%09/evil', '/\n/evil', '/a/..//evil', '/%2e%2e/permissions', '/%70ermissions',
    '/PERMISSIONS#x', '/permissions//', '/%zz', null, {}, ['//evil']]) {
    expect(permissionsNext(path), String(path)).toBeNull();
  }
  for (const path of ['/', '/settings?tab=voice#top', '/chat?text=%2F', '/history/%E6%98%A8%E5%A4%A9']) {
    expect(permissionsNext(path)).toBe(path);
  }
});
