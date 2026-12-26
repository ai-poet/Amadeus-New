/**
 * Lightweight asynchronous key-value persistence backed by localStorage
 * (with an in-memory fallback when localStorage is unavailable, e.g. in unit tests).
 *
 * Keeps the legacy `CapacitorStorage.` key prefix so existing browser storage
 * and Go's `AutoLoginScript` remain 100% compatible without migration.
 */

const PREFIX = 'CapacitorStorage.';
const memoryStore = new Map<string, string>();

function browserStorage(): Storage | null {
  try {
    return typeof globalThis.localStorage !== 'undefined' ? globalThis.localStorage : null;
  } catch {
    return null;
  }
}

export const kvStore = {
  async keys(): Promise<{ keys: string[] }> {
    const ls = browserStorage();
    if (!ls) return { keys: Array.from(memoryStore.keys()) };
    const out: string[] = [];
    for (let i = 0; i < ls.length; i++) {
      const raw = ls.key(i);
      if (raw && raw.startsWith(PREFIX)) {
        out.push(raw.slice(PREFIX.length));
      }
    }
    return { keys: out };
  },

  async get(opts: { key: string }): Promise<{ value: string | null }> {
    const ls = browserStorage();
    if (!ls) return { value: memoryStore.get(opts.key) ?? null };
    return { value: ls.getItem(`${PREFIX}${opts.key}`) };
  },

  async set(opts: { key: string; value: string }): Promise<void> {
    const ls = browserStorage();
    if (!ls) {
      memoryStore.set(opts.key, opts.value);
      return;
    }
    ls.setItem(`${PREFIX}${opts.key}`, opts.value);
  },

  async remove(opts: { key: string }): Promise<void> {
    const ls = browserStorage();
    if (!ls) {
      memoryStore.delete(opts.key);
      return;
    }
    ls.removeItem(`${PREFIX}${opts.key}`);
  },
};
