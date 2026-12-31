import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { createMemoryHistory, createRouter } from 'vue-router';
import { resolveAuthGuard, resolvePostLoginRedirect } from './authGuard';
import { appRoutes, rootRedirect } from './routes';

function createTestRouter(getLoggedIn: () => boolean) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      {
        path: '/',
        name: 'Root',
        component: {},
        redirect: rootRedirect,
        children: appRoutes
          .filter((route) => route.path !== '/')
          .map((route) =>
            'redirect' in route && route.redirect
              ? route
              : { path: route.path, name: route.name, meta: route.meta, component: {} },
          ),
      },
      {
        path: '/legacy/chat',
        name: 'LegacyChat',
        component: {},
      },
    ],
  });
  router.beforeEach((to) => resolveAuthGuard(to, getLoggedIn()));
  return router;
}

describe('路由访客放行与登录后回跳守卫', () => {
  it('chat 路由标记了 meta.guest，未登录直接访问 / 与 /chat 均放行到舞台页', async () => {
    const chatRoute = appRoutes.find((r) => r.name === 'chat');
    expect(chatRoute?.meta?.guest).toBe(true);

    const router = createTestRouter(() => false);
    await router.push('/');
    expect(router.currentRoute.value.name).toBe('chat');
    expect(router.currentRoute.value.fullPath).toBe('/chat');

    await router.push('/chat');
    expect(router.currentRoute.value.name).toBe('chat');
  });

  it('未登录访问 public 路由放行，访问其他受保护路由跳转 login 并保留 redirect', async () => {
    const router = createTestRouter(() => false);

    for (const path of ['/login', '/register', '/retrieve-password', '/permissions', '/call']) {
      await router.push(path);
      expect(router.currentRoute.value.path, path).toBe(path);
    }

    for (const path of ['/history', '/memory', '/tools', '/me', '/voice', '/settings']) {
      await router.push(path);
      expect(router.currentRoute.value.name, path).toBe('login');
      expect(router.currentRoute.value.query.redirect, path).toBe(path);
    }
  });

  it('已登录访问 login 自动跳回 chat，受保护路由全部正常放行', async () => {
    const router = createTestRouter(() => true);

    await router.push('/login');
    expect(router.currentRoute.value.name).toBe('chat');

    await router.push('/history');
    expect(router.currentRoute.value.name).toBe('history');

    await router.push('/me');
    expect(router.currentRoute.value.name).toBe('me');
  });

  it('旧版 /legacy 路由交由旧守卫处理，始终放行', () => {
    expect(
      resolveAuthGuard({ path: '/legacy/chat', name: 'LegacyChat', fullPath: '/legacy/chat', meta: {} }, false),
    ).toBe(true);
  });

  it('resolvePostLoginRedirect 仅放行安全站内路径，拦截外链与登录页死循环', () => {
    expect(resolvePostLoginRedirect('/chat')).toBe('/chat');
    expect(resolvePostLoginRedirect('/chat?from=guest')).toBe('/chat?from=guest');
    expect(resolvePostLoginRedirect('/history')).toBe('/history');
    expect(resolvePostLoginRedirect(['/chat', '/other'])).toBe('/chat');

    expect(resolvePostLoginRedirect(undefined)).toBeNull();
    expect(resolvePostLoginRedirect('')).toBeNull();
    expect(resolvePostLoginRedirect('https://evil.example/chat')).toBeNull();
    expect(resolvePostLoginRedirect('//evil.example/chat')).toBeNull();
    expect(resolvePostLoginRedirect('/login')).toBeNull();
    expect(resolvePostLoginRedirect('/login?redirect=/chat')).toBeNull();
  });

  it('router/index.ts 与 LoginView/RegisterView 接入了统一守卫与登录后 redirect 处理', () => {
    const routerIndex = readFileSync(new URL('../../router/index.ts', import.meta.url), 'utf8');
    expect(routerIndex).toMatch(/const onboarding = onboardingRedirect\(to\);\s*if \(onboarding\) return onboarding;[\s\S]*return resolveAuthGuard\(/);
    expect(routerIndex).toContain('resolveAuthGuard');
    expect(routerIndex).toContain('return resolveAuthGuard(to, auth.isLoggedIn)');

    for (const view of ['../views/auth/LoginView.vue', '../views/auth/RegisterView.vue']) {
      const sfc = readFileSync(new URL(view, import.meta.url), 'utf8');
      expect(sfc, view).toContain('resolvePostLoginRedirect(route.query.redirect)');
      expect(sfc, view).toContain('await router.replace(redirect)');
      expect(sfc, view).toContain('await router.replace({ name: postAuthTarget() })');
    }
  });
});
