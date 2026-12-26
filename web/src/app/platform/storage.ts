import { kvStore } from './kv';

/**
 * 键值存储。
 *
 * 维持一份内存镜像：启动时 hydrate 一次，之后同步读、异步写。
 * 写失败只影响持久化，不影响本次会话。
 */

let cache: Record<string, string> = {};
let ready = false;

const DEVICE_SESSION_KEYS = ['lastUsedDeviceId', 'lastUsedAgentId', 'virtualMacAddress', 'lastSessionId'] as const;

/** 切换账号或退出登录时按前缀清理的账号作用域缓存键（如按角色隔离的聊天缓存） */
const AUTH_SCOPED_PREFIXES = ['chat:', 'chatClearedAt:'] as const;

/** 退出登录时要清掉的键。新增与账号绑定的键记得加进来。 */
const AUTH_SCOPED_KEYS = [
  'token',
  'tokenExpireAt',
  'userId',
  'userInfo',
  ...DEVICE_SESSION_KEYS,
] as const;

export async function initializeStorage(): Promise<void> {
  if (ready) return;
  try {
    const { keys } = await kvStore.keys();
    const entries = await Promise.all(
      keys.map(async (k) => [k, (await kvStore.get({ key: k })).value ?? ''] as const),
    );
    cache = Object.fromEntries(entries);
  } catch {
    cache = {};
  }
  ready = true;
}

export function getStorage(key: string): string | null {
  return cache[key] ?? null;
}

export function getStorageJson<T>(key: string, fallback: T): T {
  const raw = cache[key];
  if (!raw) return fallback;
  try {
    return JSON.parse(raw) as T;
  } catch {
    return fallback;
  }
}

/** 一次性迁移等需要确认落盘的调用方可等待写入，失败时回滚本次镜像并抛错。 */
export async function setStorage(key: string, value: string, requirePersistence = false): Promise<void> {
  const previous = cache[key];
  cache[key] = value;
  try {
    await kvStore.set({ key, value });
  } catch (error) {
    if (!requirePersistence) return;
    if (cache[key] === value) {
      if (previous === undefined) delete cache[key];
      else cache[key] = previous;
    }
    throw error;
  }
}

export function setStorageJson(key: string, value: unknown, requirePersistence = false): Promise<void> {
  return setStorage(key, JSON.stringify(value), requirePersistence);
}

export function removeStorage(key: string): void {
  delete cache[key];
  void kvStore.remove({ key }).catch(() => {});
}

function clearPrefixedKeys(prefixes: readonly string[]): void {
  for (const key of Object.keys(cache)) {
    if (prefixes.some((prefix) => key.startsWith(prefix))) {
      removeStorage(key);
    }
  }
}

/** 切换账号时只清设备和会话，保留刚写入的登录态。 */
export function clearDeviceSessionStorage(): void {
  for (const key of DEVICE_SESSION_KEYS) removeStorage(key);
  clearPrefixedKeys(AUTH_SCOPED_PREFIXES);
}

/** 退出登录：只清与账号绑定的键，保留主题、权限授予记录等设备级偏好 */
export function clearAuthStorage(): void {
  for (const key of AUTH_SCOPED_KEYS) removeStorage(key);
  clearPrefixedKeys(AUTH_SCOPED_PREFIXES);
}

/** @public 预留桥接 API：暂无调用方，调试/导出数据时用 */
export function getStorageKeys(): string[] {
  return Object.keys(cache);
}
