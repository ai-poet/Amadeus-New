import type { RouteLocationNormalized, RouteRecordRaw } from 'vue-router';
import { getLastPage, setLastPage } from '@/app/platform/lastPage';

// 舞台加载后即使断网，首次进入三题局也无需再获取页面分块。
import OfflineQuiz from '@/app/views/chat/OfflineQuiz.vue';

export function rootRedirect(): string {
  return `/${getLastPage()}`;
}

export function recordLastPage(to: Pick<RouteLocationNormalized, 'name' | 'path'>): void {
  if (to.path === '/history' || to.path.startsWith('/history/')) {
    setLastPage('history');
  } else if (to.name === 'chat') {
    setLastPage('chat');
  }
}

/**
 * 左侧抽屉菜单连接四个平级入口（对话 / 记忆 / 能力 / 我的），仅在一级页高亮。
 * 账户相关的积分 / 订阅 / 订单 / 设置作为「我的」的二级页。
 */
export const appRoutes: RouteRecordRaw[] = [
  { path: '/', redirect: rootRedirect },

  // 接入
  { path: '/login', name: 'login', component: () => import('@/app/views/auth/LoginView.vue'), meta: { public: true } },
  { path: '/register', name: 'register', component: () => import('@/app/views/auth/RegisterView.vue'), meta: { public: true } },
  { path: '/retrieve-password', name: 'retrieve-password', component: () => import('@/app/views/auth/RetrievePasswordView.vue'), meta: { public: true } },
  { path: '/providers', name: 'providers', component: () => import('@/app/views/account/ProvidersView.vue'), meta: { public: true } },

  { path: '/permissions', name: 'permissions', component: () => import('@/app/views/auth/PermissionsView.vue'), meta: { public: true } },
  { path: '/call', name: 'call', component: () => import('@/app/views/chat/IncomingCallView.vue'), meta: { public: true } },
  // 全屏实时通话。曾经这一屏还兼做陪伴/沉浸模式（/immersive → mode=stay），
  // 那套形态已整个移除，只剩通话一种
  { path: '/voice', name: 'voice', component: () => import('@/app/views/chat/TogetherView.vue') },
  { path: '/quiz', name: 'quiz', component: OfflineQuiz },
  { path: '/vision', name: 'vision', component: () => import('@/app/views/chat/VisionView.vue') },
  { path: '/alarms', name: 'alarms', component: () => import('@/app/views/tools/AlarmsView.vue') },
  { path: '/reminders', name: 'reminders', component: () => import('@/app/views/tools/RemindersView.vue') },
  { path: '/notebook', name: 'notebook', component: () => import('@/app/views/tools/NotebookView.vue') },
  { path: '/memory-book', name: 'memory-book', component: () => import('@/app/views/memory/MemoryBookView.vue') },
  { path: '/system', name: 'system', component: () => import('@/app/views/tools/SystemView.vue') },

  { path: '/credits', name: 'credits', component: () => import('@/app/views/account/CreditsView.vue') },
  { path: '/subscription', name: 'subscription', component: () => import('@/app/views/account/SubscriptionView.vue') },
  { path: '/orders', name: 'orders', component: () => import('@/app/views/account/OrdersView.vue') },
  { path: '/orders/:id', name: 'order-detail', component: () => import('@/app/views/account/OrderDetailView.vue'), props: true },
  { path: '/usage', name: 'usage', component: () => import('@/app/views/account/UsageView.vue') },
  { path: '/model-pricing', name: 'model-pricing', component: () => import('@/app/views/account/ModelPricingView.vue') },
  { path: '/profile/edit', name: 'profile-edit', component: () => import('@/app/views/account/ProfileEditView.vue') },
  { path: '/settings/abilities', name: 'abilities', component: () => import('@/app/views/tools/AbilitiesView.vue') },
  { path: '/settings', name: 'settings', component: () => import('@/app/views/account/SettingsView.vue') },

  { path: '/history', name: 'history', component: () => import('@/app/views/chat/HistoryView.vue') },
  // 会话档案先于 :sessionId 注册，否则 sessions 会被当成一个 sessionId
  { path: '/history/sessions', name: 'session-archive', component: () => import('@/app/views/chat/SessionArchiveView.vue') },
  { path: '/history/:sessionId', name: 'transcript', component: () => import('@/app/views/chat/TranscriptView.vue') },
  { path: '/devices', name: 'devices', component: () => import('@/app/views/tools/DevicesView.vue') },
  { path: '/stage-settings', name: 'stage-settings', component: () => import('@/app/views/tools/StageSettingsView.vue') },
  { path: '/music', name: 'music', component: () => import('@/app/views/tools/MusicView.vue') },

  { path: '/alarms/new', name: 'alarm-new', component: () => import('@/app/views/tools/AlarmEditView.vue') },
  { path: '/alarms/:id', name: 'alarm-edit', component: () => import('@/app/views/tools/AlarmEditView.vue') },

  // 一级页（chat 支持未登录访客模式直接展示舞台并打招呼，交互时弹登录）
  { path: '/chat', name: 'chat', component: () => import('@/app/views/chat/StageView.vue'), meta: { guest: true } },
  // 桌宠透明小组件的「对话态」专页：Go 侧小窗 WebView 加载它（手机竖屏宽度），
  // 铺满 RINE 聊天面板；与主窗口同源同 localStorage，沿用同一条会话。
  { path: '/pet-chat', name: 'pet-chat', component: () => import('@/app/views/chat/PetChatView.vue'), meta: { guest: true } },
  { path: '/memory', name: 'memory', component: () => import('@/app/views/memory/MemoryView.vue') },
  { path: '/tools', name: 'tools', component: () => import('@/app/views/tools/ToolsView.vue') },
  { path: '/me', name: 'me', component: () => import('@/app/views/account/ProfileView.vue') },

  { path: '/:pathMatch(.*)*', redirect: '/chat' },
];

// 屏幕走查页只在 dev 构建注册，生产包里这条路由与它引用的组件都会被摇掉，
// 因此不构成鉴权绕过
if (import.meta.env.DEV) {
  // 锁屏形态是纯静态预览（真机上这一屏由系统绘制），只在 dev 走查里可达
  appRoutes.splice(appRoutes.length - 1, 0, {
    path: '/lock',
    name: 'lock',
    component: () => import('@/app/views/chat/LockScreenView.vue'),
    meta: { public: true },
  });
  appRoutes.splice(appRoutes.length - 1, 0, {
    path: '/dev/screens',
    name: 'dev-screens',
    component: () => import('@/app/views/dev/GalleryView.vue'),
    meta: { public: true },
  });
  appRoutes.splice(appRoutes.length - 1, 0, {
    path: '/dev/stage',
    name: 'dev-stage',
    component: () => import('@/app/views/dev/StageLabView.vue'),
    meta: { public: true },
  });
}
