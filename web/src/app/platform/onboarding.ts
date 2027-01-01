import type { RouteLocationNormalized, RouteLocationRaw } from 'vue-router';
import { isNsgoMobile, isNsgoPetWindow } from './nsgo';
import { isPendingNativeNavigation } from './nsgoNavigate';
import { getStorage, setStorage } from './storage';

const SEEN_KEY = 'permissionsSeen';

export function postAuthTarget(): 'chat' | 'permissions' {
  return getStorage(SEEN_KEY) === '1' ? 'chat' : 'permissions';
}

export function markPermissionsSeen(): void {
  void setStorage(SEEN_KEY, '1');
}

// Ordinary voice/widget links go through onboarding. Only the native
// dispatch for an already answered call may resume directly (including login).
type Entry = Pick<RouteLocationNormalized, 'name' | 'path' | 'redirectedFrom'> &
  Partial<Pick<RouteLocationNormalized, 'fullPath'>>;

export function isDirectEntry(to: Entry): boolean {
  if (to.name === 'pet-chat') return isNsgoPetWindow();
  if (to.name === 'call' || to.name === 'lock') return true;
  const target = to.name === 'login' ? to.redirectedFrom : to;
  return target?.name === 'voice' && target.fullPath === '/voice?from=call'
    && isNsgoMobile() && isPendingNativeNavigation(target.fullPath);
}

export function onboardingRedirect(to: RouteLocationNormalized): RouteLocationRaw | undefined {
  if (to.name === 'permissions' || isDirectEntry(to) || postAuthTarget() === 'chat') return;
  return { name: 'permissions', query: { next: permissionsNext(to.fullPath) ?? '/chat' }, replace: true };
}

export function permissionsNext(value: unknown): string | null {
  if (typeof value !== 'string' || !value.startsWith('/') || /[\\\u0000-\u001f\u007f]/.test(value)) return null;
  const path = value.split(/[?#]/, 1)[0];
  // Reject ambiguous encodings and dot segments before any URL normalization.
  if (/^\/\/|%(?:2f|5c|25|0[0-9a-f]|1[0-9a-f]|7f)/i.test(path)) return null;
  try {
    const decoded = decodeURIComponent(path);
    if (/^\/permissions\/*$/i.test(decoded) || /(?:^|\/)\.{1,2}(?:\/|$)/.test(decoded)) return null;
  } catch {
    return null;
  }
  return value;
}
