import { describe, expect, it } from 'vitest';
import { createMemoryHistory, createRouter } from 'vue-router';
import { resolveAuthGuard } from './authGuard';
import { appRoutes, recordLastPage, rootRedirect } from './routes';
import { getLastPage, setLastPage } from '@/app/platform/lastPage';

describe('批 2 新路由注册与守卫/返回/lastPage 兼容', () => {
  it('/notebook 与 /memory-book 已注册为受保护路由，不污染 lastPage', async () => {
    expect(appRoutes.some((r) => r.path === '/notebook' && r.name === 'notebook')).toBe(true);
    expect(appRoutes.some((r) => r.path === '/memory-book' && r.name === 'memory-book')).toBe(true);

    let loggedIn = false;
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        {
          path: '/',
          redirect: rootRedirect,
          children: appRoutes
            .filter((r) => r.path !== '/')
            .map((r) =>
              'redirect' in r && r.redirect
                ? r
                : { path: r.path, name: r.name, meta: r.meta, component: {} },
            ),
        },
      ],
    });
    router.beforeEach((to) => resolveAuthGuard(to, loggedIn));

    // 未登录跳转 login 并保留 redirect
    for (const path of ['/notebook', '/memory-book']) {
      await router.push(path);
      expect(router.currentRoute.value.name).toBe('login');
      expect(router.currentRoute.value.query.redirect).toBe(path);
    }

    // 登录后可正常访问且不覆盖 lastPage
    loggedIn = true;
    setLastPage('history');
    for (const [path, name] of [
      ['/notebook', 'notebook'],
      ['/memory-book', 'memory-book'],
    ] as const) {
      await router.push(path);
      expect(router.currentRoute.value.name).toBe(name);
      recordLastPage(router.currentRoute.value);
    }
    expect(getLastPage()).toBe('history');
  });
});
