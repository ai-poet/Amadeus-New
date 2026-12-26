import { afterEach, describe, expect, it, vi } from 'vitest';
import { createMemoryHistory, createRouter } from 'vue-router';
import { handlePageBack } from './backButton';
import { appRoutes } from './routes';

// 沿用实际路由的名称和 public 标记，不加载页面组件。
async function openPage(path: string) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{
      path: '/',
      name: 'Root',
      component: {},
      children: appRoutes.filter(route => route.name)
        .map(({ path, name, meta }) => ({ path, name, meta, component: {} })),
    }],
  });
  await router.push(path);
  vi.spyOn(router, 'back').mockImplementation(() => {});
  vi.spyOn(router, 'replace').mockResolvedValue();
  return router;
}

describe('Android 页面级返回', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it.each([
    '/', '/chat', '/memory', '/tools', '/me',
    '/login', '/register', '/retrieve-password', '/permissions', '/call',
  ])('%s 保留系统默认行为', async (path) => {
    const router = await openPage(path);
    expect(handlePageBack(router)).toBe(false);
    expect(router.back).not.toHaveBeenCalled();
    expect(router.replace).not.toHaveBeenCalled();
  });

  it.each([
    '/history', '/history/sessions', '/history/123', '/voice', '/vision',
    '/settings', '/credits', '/orders/42', '/devices', '/alarms/new', '/alarms/42',
  ])('%s 有应用内上一页时只退一层', async (path) => {
    const router = await openPage(path);
    vi.stubGlobal('window', { history: { length: 2, state: { back: '/chat' } } });
    expect(handlePageBack(router)).toBe(true);
    expect(router.back).toHaveBeenCalledTimes(1);
    expect(router.replace).not.toHaveBeenCalled();
  });

  it.each([
    { length: 1, state: { back: '/chat' } },
    { length: 1, state: null },
    { length: 3, state: { back: null } },
    { length: 3, state: { back: 'https://example.com' } },
    { length: 3, state: { back: '//example.com' } },
  ])('没有可靠的应用内历史时拦截返回并替换为舞台：%o', async (history) => {
    const router = await openPage('/history');
    vi.stubGlobal('window', { history });
    expect(handlePageBack(router)).toBe(true);
    expect(router.back).not.toHaveBeenCalled();
    expect(router.replace).toHaveBeenCalledWith({ name: 'chat' });
  });

  it('WebView 拒绝回退时也不把返回键交给系统退出', async () => {
    const router = await openPage('/settings');
    vi.stubGlobal('window', { history: { length: 2, state: { back: '/me' } } });
    vi.mocked(router.back).mockImplementation(() => { throw new Error('History unavailable'); });
    expect(handlePageBack(router)).toBe(true);
    expect(router.replace).toHaveBeenCalledWith({ name: 'chat' });
  });
});
