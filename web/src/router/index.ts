import type { App } from 'vue';
import type { RouteRecordRaw } from 'vue-router';
import { createRouter, createWebHashHistory } from 'vue-router';
import AppShell from '@/app/AppShell.vue';
import { onboardingRedirect } from '@/app/platform/onboarding';
import { onBackButton } from '@/app/platform/navigation';
import { handlePageBack } from '@/app/router/backButton';
import { resolveAuthGuard } from '@/app/router/authGuard';
import { appRoutes, recordLastPage, rootRedirect } from '@/app/router/routes';
import { useAmAuthStore } from '@/app/stores/auth';

const routes: RouteRecordRaw[] = [
  {
    path: '/',
    name: 'Root',
    component: AppShell,
    redirect: rootRedirect,
    children: appRoutes.filter((route) => route.path !== '/'),
  },
];

export const router = createRouter({
  history: createWebHashHistory(),
  routes,
  scrollBehavior: () => ({ left: 0, top: 0 }),
});

// Register default back-button handler before mount; drawers, dialogs, and calls take priority.
const offPageBack = onBackButton(() => handlePageBack(router));
if (import.meta.hot) {
  import.meta.hot.dispose(offPageBack);
}

router.beforeEach((to) => {
  const onboarding = onboardingRedirect(to);
  if (onboarding) return onboarding;
  const auth = useAmAuthStore();
  return resolveAuthGuard(to, auth.isLoggedIn);
});

router.afterEach((to, _from, failure) => {
  if (failure) return;
  recordLastPage(to);
  document.documentElement.toggleAttribute('data-am-app', to.matched[0]?.name === 'Root');
});

export async function setupRouter(app: App): Promise<void> {
  app.use(router);
  await router.isReady();
}
