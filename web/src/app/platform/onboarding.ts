import { getStorage, setStorage } from './storage';

/**
 * 首启引导的路由决策。
 *
 * 权限引导页曾经全项目零入口 —— 写得再好用户也看不到，
 * 来电/闹钟/后台保活的系统闸门无人告知。现在登录/注册成功后
 * 第一次统一先过 /permissions，看过一次就不再打扰（设置页保留入口）。
 */

const SEEN_KEY = 'permissionsSeen';

export function postAuthTarget(): 'chat' | 'permissions' {
  return getStorage(SEEN_KEY) ? 'chat' : 'permissions';
}

export function markPermissionsSeen(): void {
  setStorage(SEEN_KEY, '1');
}
