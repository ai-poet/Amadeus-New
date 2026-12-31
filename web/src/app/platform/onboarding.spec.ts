import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createMemoryHistory, createRouter } from 'vue-router';
import { resolveAuthGuard } from '@/app/router/authGuard';
import { appRoutes, rootRedirect } from '@/app/router/routes';
import { clearAuthStorage, removeStorage } from './storage';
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
  const router = createTestRouter(true);
  for (const path of ['/permissions', '/call', '/voice?from=call', '/pet-chat']) {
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
