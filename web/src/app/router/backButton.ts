import type { Router } from 'vue-router';

const topLevel = new Set(['chat', 'memory', 'tools', 'me']);

/** 冷启动恢复历史对话、深链直达或来电替换路由时，不一定有应用内上一页。 */
export function backOrChat(router: Router): void {
  try {
    const { length, state } = window.history;
    const back = state?.back;
    if (length > 1 && typeof back === 'string' && back.startsWith('/') && !back.startsWith('//')) {
      router.back();
      return;
    }
  } catch {
    // WebView 拒绝访问或回退历史时也要接住返回，避免平台层跳过本处理器并退出。
  }
  void router.replace({ name: 'chat' });
}

export function handlePageBack(router: Router): boolean {
  const route = router.currentRoute.value;
  if (route.matched[0]?.name !== 'Root' || route.path === '/') return false;
  if (route.meta.public || topLevel.has(String(route.name))) return false;

  backOrChat(router);
  return true;
}
