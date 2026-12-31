import type { RouteLocationNormalized, RouteLocationRaw } from 'vue-router';
import { getStorage, setStorage } from './storage';

const SEEN_KEY = 'permissionsSeen';

export function postAuthTarget(): 'chat' | 'permissions' {
  return getStorage(SEEN_KEY) ? 'chat' : 'permissions';
}

export function markPermissionsSeen(): void {
  void setStorage(SEEN_KEY, '1');
}

// Incoming calls and the separate pet window must not be turned into a
// permissions window. /voice still goes through normal authentication.
export function isDirectEntry(to: Pick<RouteLocationNormalized, 'name' | 'path' | 'redirectedFrom'>): boolean {
  return ['call', 'voice', 'pet-chat', 'lock'].includes(String(to.name))
    || (to.name === 'login' && to.redirectedFrom?.name === 'voice')
    || to.path.startsWith('/legacy/') || to.path.startsWith('/dev/');
}

export function onboardingRedirect(to: RouteLocationNormalized): RouteLocationRaw | undefined {
  if (to.name === 'permissions' || isDirectEntry(to) || postAuthTarget() === 'chat') return;
  return { name: 'permissions', query: { next: to.fullPath }, replace: true };
}

export function permissionsNext(value: unknown): string | null {
  if (typeof value !== 'string' || !value.startsWith('/') || /^\/[\/\\]/.test(value)) return null;
  if (/^\/permissions\/?(?:[?#]|$)/i.test(value)) return null;
  return value;
}
