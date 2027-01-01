/**
 * Lightweight browser/WebView virtual filesystem backed by IndexedDB
 * (with an in-memory Map fallback for Node/Vitest environments).
 *
 * Used by localMemory, sessionLog, and userPersona to persist private
 * on-device documents without sending them to any remote server.
 */

export const Directory = {
  Data: 'DATA',
} as const;

export const Encoding = {
  UTF8: 'utf8',
} as const;

export type DirectoryType = (typeof Directory)[keyof typeof Directory];
export type EncodingType = (typeof Encoding)[keyof typeof Encoding];

const DB_NAME = 'amadeus-fs';
const STORE_NAME = 'files';

const memoryFiles = new Map<string, string>();
let dbPromise: Promise<IDBDatabase | null> | null = null;

function normalizePath(path: string): string {
  return path.replace(/^\/+/, '').replace(/\/+$/, '');
}

export type StorageState = 'opening' | 'missing' | 'persistent' | 'volatile' | 'read-error' | 'write-error' | 'quota';
export const storageMessage: Record<StorageState, string> = {
  opening: '正在读取本机记忆…',
  missing: '此来源没有旧库。如曾保存过记忆，请回原窗口或原网址导出。',
  persistent: '',
  volatile: '存储不可用。当前仅在内存中暂存，关闭窗口后会丢失。请检查隐私模式或导出备份。',
  'read-error': '本机记忆读取失败，请重试。原有数据可能仍在。',
  'write-error': '写入失败，修改未保存。请保留草稿并重试。',
  quota: '本机空间不足，修改未保存。请释放空间后重试。',
};
let state: StorageState = 'opening';
const subscribers = new Set<(s: StorageState) => void>();
export function storageState() { return state; }
export function onStorageState(fn: (s: StorageState) => void) {
  subscribers.add(fn);
  return () => subscribers.delete(fn);
}
function report(s: StorageState) {
  state = s;
  for (const fn of subscribers) fn(s);
}

function openDB(): Promise<IDBDatabase | null> {
  if (dbPromise) return dbPromise;
  dbPromise = new Promise((resolve) => {
    const fallback = () => { report('volatile'); resolve(null); };
    try {
      if (!globalThis.indexedDB) return fallback();
      const req = globalThis.indexedDB.open(DB_NAME);
      let created = false;
      req.onupgradeneeded = () => {
        created = true;
        req.result.createObjectStore(STORE_NAME);
      };
      req.onsuccess = () => {
        req.result.onversionchange = () => { req.result.close(); dbPromise = null; };
        report(created ? 'missing' : 'persistent');
        resolve(req.result);
      };
      req.onerror = fallback;
      req.onblocked = () => report('read-error');
    } catch { fallback(); }
  });
  return dbPromise;
}

export function requestValue<T>(req: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
}

// 请求成功后仍可能因配额、磁盘或主动 abort 整体回滚。
export async function transaction<T>(db: IDBDatabase, stores: string[], mode: IDBTransactionMode,
  run: (tx: IDBTransaction) => Promise<T>): Promise<T> {
  const tx = db.transaction(stores, mode);
  const done = new Promise<void>((resolve, reject) => {
    tx.oncomplete = () => resolve();
    tx.onabort = () => reject(tx.error ?? new Error('IO_ERROR'));
  });
  try {
    const result = await run(tx);
    await done;
    return result;
  } catch (error) {
    try { tx.abort(); } catch { /* 已结束 */ }
    await done.catch(() => {});
    throw error;
  }
}

async function files<T>(mode: IDBTransactionMode, run: (s: IDBObjectStore) => Promise<T>, fallback: () => T) {
  const db = await openDB();
  if (!db) return fallback();
  try {
    const result = await transaction(db, [STORE_NAME], mode, tx => run(tx.objectStore(STORE_NAME)));
    if (mode === 'readwrite' || state === 'read-error') report('persistent');
    return result;
  } catch (e) {
    if (e instanceof Error && ['CONFLICT', 'FROZEN'].includes(e.message)) throw e;
    report((e as DOMException)?.name === 'QuotaExceededError' ? 'quota' :
      mode === 'readonly' ? 'read-error' : 'write-error');
    throw e;
  }
}

function checkedText(value: unknown): string | undefined {
  if (value !== undefined && typeof value !== 'string') throw new Error('CORRUPT');
  return value;
}

function idbGet(key: string) {
  return files('readonly', async s => checkedText(await requestValue(s.get(key))), () => memoryFiles.get(key));
}

const ownerKey = 'migration.v2.owner';
const claimedKey = 'migration.v2.claimedAt';
const legacyRetention = 30 * 24 * 60 * 60 * 1000;

function protectLegacy(store: IDBObjectStore, key: string) {
  if (key === ownerKey || key === claimedKey ||
      (store.transaction.db.version >= 2 && /^memories\/(notes|user)\.md$/.test(key))) throw Error('FROZEN');
}

type Update = { path: string; data: string; expected?: string };
async function writeBatch(updates: Update[], append = false) {
  function next(u: Update, old = '') {
    if (u.expected !== undefined && old !== u.expected) throw new Error('CONFLICT');
    return append ? old + u.data : u.data;
  }
  await files('readwrite', async s => {
    for (const u of updates) {
      const key = normalizePath(u.path);
      protectLegacy(s, key);
      const old = append || u.expected !== undefined ? checkedText(await requestValue(s.get(key))) : undefined;
      await requestValue(s.put(next(u, old), key));
    }
  }, () => {
    const changes = updates.map(u => {
      const key = normalizePath(u.path);
      return { key, data: next(u, memoryFiles.get(key)) };
    });
    for (const {key, data} of changes) memoryFiles.set(key, data);
  });
}
function idbDelete(key: string) {
  return files('readwrite', s => {
    protectLegacy(s, key);
    return requestValue(s.delete(key));
  }, () => { memoryFiles.delete(key); });
}
function idbKeys() {
  return files('readonly', async s => (await requestValue(s.getAllKeys())).map(String), () => [...memoryFiles.keys()]);
}

// 盘点只读取指定域，所有值取自同一个事务快照。
export async function legacyClaim() {
  return idbGet(ownerKey);
}
export async function legacySnapshot() {
  const allowed = (k: string) => /^(memories\/(user|notes)\.md|sessions\/\d{4}-\d{2}\.jsonl)$/.test(k);
  return files('readonly', async s => {
    const snapshot = new Map<string, string>();
    for (const key of await requestValue(s.getAllKeys())) {
      if (typeof key === 'string' && allowed(key)) {
        const data = checkedText(await requestValue(s.get(key)));
        if (data === undefined) throw new Error('CORRUPT');
        snapshot.set(key, data);
      }
    }
    return snapshot;
  }, () => new Map([...memoryFiles].filter(([key]) => allowed(key))));
}

export const AppFilesystem = {
  writeBatch,
  async readFile(opts: {
    path: string;
    directory?: DirectoryType;
    encoding?: EncodingType;
  }): Promise<{ data: string }> {
    const key = normalizePath(opts.path);
    const val = await idbGet(key);
    if (val === undefined) {
      throw Object.assign(new Error('File does not exist'), { code: 'ENOENT' });
    }
    return { data: val };
  },

  async writeFile(opts: {
    path: string;
    data: string;
    directory?: DirectoryType;
    encoding?: EncodingType;
    expected?: string;
    recursive?: boolean;
  }): Promise<void> {
    await writeBatch([opts]);
  },

  async appendFile(opts: {
    path: string;
    data: string;
    directory?: DirectoryType;
    encoding?: EncodingType;
  }): Promise<void> {
    await writeBatch([opts], true);
  },

  async mkdir(_opts: {
    path: string;
    directory?: DirectoryType;
    recursive?: boolean;
  }): Promise<void> {
    // Virtual path keys do not require physical directory creation.
  },

  async readdir(opts: {
    path: string;
    directory?: DirectoryType;
  }): Promise<{ files: Array<{ name: string; type: 'file' | 'directory' }> }> {
    const dir = normalizePath(opts.path);
    const prefix = dir ? `${dir}/` : '';
    const all = await idbKeys();
    const names = new Set<string>();
    for (const k of all) {
      if (!k.startsWith(prefix)) continue;
      const rest = k.slice(prefix.length);
      if (!rest) continue;
      const first = rest.split('/')[0];
      if (first) names.add(first);
    }
    return {
      files: Array.from(names)
        .sort()
        .map((name) => ({ name, type: 'file' as const })),
    };
  },

  async deleteFile(opts: { path: string; directory?: DirectoryType }): Promise<void> {
    await idbDelete(normalizePath(opts.path));
  },
};

// A version change closes cooperating windows. Old binaries explicitly
// opening v1 cannot write after the upgrade. A blocked request must abort
// even if a late window eventually releases its connection.
async function upgradeLegacy() {
  const db = await openDB();
  if (!db || !['persistent', 'missing'].includes(state)) throw Error('NOT_READY');
  if (db.version === 2) return;
  if (db.version !== 1) throw Error('UNSUPPORTED_VERSION');
  db.close();
  dbPromise = null;
  await new Promise<void>((resolve, reject) => {
    const request = indexedDB.open(DB_NAME, 2);
    let blocked = false;
    request.onblocked = () => {
      blocked = true;
      reject(Error('BUSY'));
    };
    request.onupgradeneeded = () => {
      if (blocked) request.transaction?.abort();
    };
    request.onerror = () => reject(Error('BUSY'));
    request.onsuccess = () => {
      request.result.close();
      resolve();
    };
  });
}

// The alias is derived in the host, independent of usernames and device keys.
// Claim in a read/write transaction so two accounts cannot win the same origin.
export async function freezeLegacy(alias?: string) {
  await upgradeLegacy();
  if (!alias) return;
  const db = await openDB();
  if (!db || db.version !== 2) throw Error('LOCKED');
  await transaction(db, [STORE_NAME], 'readwrite', async (tx) => {
    const store = tx.objectStore(STORE_NAME);
    const existing = await requestValue(store.get(ownerKey));
    if (existing !== undefined && existing !== alias) throw Error('FORBIDDEN');
    if (existing === undefined) await requestValue(store.add(alias, ownerKey));
    if (existing === undefined || (await requestValue(store.get(claimedKey))) === undefined)
      await requestValue(store.put(String(Date.now()), claimedKey));
  });
}


// One transaction covers owner, deadline and both deletes. Keep the v2
// fence permanently. Earlier v2 claims have no trustworthy freeze time.
export async function purgeLegacyReplicas(now = Date.now(), alias?: string) {
  if (!alias || !Number.isSafeInteger(now) || now < 0) return false;
  const db = await openDB();
  if (db?.version !== 2) return false;
  return transaction(db, [STORE_NAME], 'readwrite', async (tx) => {
    const store = tx.objectStore(STORE_NAME);
    if ((await requestValue(store.get(ownerKey))) !== alias) return false;
    const stamp = await requestValue(store.get(claimedKey));
    if (stamp === undefined) {
      await requestValue(store.add(String(now), claimedKey));
      return false;
    }
    const at = Number(stamp);
    if (!Number.isSafeInteger(at) || at < 0 || String(at) !== stamp || now - at < legacyRetention) return false;
    await requestValue(store.delete('memories/notes.md'));
    await requestValue(store.delete('memories/user.md'));
    return true;
  });
}
