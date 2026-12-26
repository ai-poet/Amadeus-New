import type { RouteLocationNormalized, RouteLocationRaw } from 'vue-router';

export type GuardRoute = Pick<RouteLocationNormalized, 'path' | 'name' | 'fullPath' | 'meta'>;

/**
 * 应用路由鉴权守卫：
 * - /legacy/* 交由旧版 permission 守卫处理；
 * - 已登录访问 login 直接回舞台 chat；
 * - 未登录允许访问 public 路由与带 meta.guest 的访客舞台（chat），其余跳 login 并保留 redirect。
 */
export function resolveAuthGuard(to: GuardRoute, isLoggedIn: boolean): RouteLocationRaw | boolean | void {
  if (to.path.startsWith('/legacy')) return true;
  if (to.name === 'login' && isLoggedIn) return { name: 'chat' };
  const guestAllowed = Boolean(to.meta.guest) || to.name === 'chat';
  if (!to.meta.public && !guestAllowed && !isLoggedIn) {
    return { name: 'login', query: to.fullPath === '/chat' ? undefined : { redirect: to.fullPath } };
  }
}

/**
 * 校验登录/注册页 query.redirect：只接受站内相对路径且排除登录页本身，防开放重定向与死循环。
 */
export function resolvePostLoginRedirect(raw: unknown): string | null {
  const value = Array.isArray(raw) ? raw[0] : raw;
  if (typeof value !== 'string') return null;
  if (!value.startsWith('/') || value.startsWith('//')) return null;
  if (value === '/login' || value.startsWith('/login?')) return null;
  return value;
}
