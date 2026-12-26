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

function openDB(): Promise<IDBDatabase | null> {
  if (typeof globalThis.indexedDB === 'undefined') return Promise.resolve(null);
  if (dbPromise) return dbPromise;
  dbPromise = new Promise((resolve) => {
    try {
      const req = globalThis.indexedDB.open(DB_NAME, 1);
      req.onupgradeneeded = () => {
        const db = req.result;
        if (!db.objectStoreNames.contains(STORE_NAME)) {
          db.createObjectStore(STORE_NAME);
        }
      };
      req.onsuccess = () => resolve(req.result);
      req.onerror = () => resolve(null);
    } catch {
      resolve(null);
    }
  });
  return dbPromise;
}

async function idbGet(key: string): Promise<string | undefined> {
  const db = await openDB();
  if (!db) return memoryFiles.get(key);
  return new Promise((resolve, reject) => {
    const tx = db.transaction(STORE_NAME, 'readonly');
    const req = tx.objectStore(STORE_NAME).get(key);
    req.onsuccess = () => resolve(typeof req.result === 'string' ? req.result : undefined);
    req.onerror = () => reject(req.error ?? new Error('IndexedDB read failed'));
  });
}

async function idbSet(key: string, value: string): Promise<void> {
  const db = await openDB();
  if (!db) {
    memoryFiles.set(key, value);
    return;
  }
  return new Promise((resolve, reject) => {
    const tx = db.transaction(STORE_NAME, 'readwrite');
    const req = tx.objectStore(STORE_NAME).put(value, key);
    req.onsuccess = () => resolve();
    req.onerror = () => reject(req.error ?? new Error('IndexedDB write failed'));
  });
}

async function idbDelete(key: string): Promise<void> {
  const db = await openDB();
  if (!db) {
    memoryFiles.delete(key);
    return;
  }
  return new Promise((resolve, reject) => {
    const tx = db.transaction(STORE_NAME, 'readwrite');
    const req = tx.objectStore(STORE_NAME).delete(key);
    req.onsuccess = () => resolve();
    req.onerror = () => reject(req.error ?? new Error('IndexedDB delete failed'));
  });
}

async function idbKeys(): Promise<string[]> {
  const db = await openDB();
  if (!db) return Array.from(memoryFiles.keys());
  return new Promise((resolve, reject) => {
    const tx = db.transaction(STORE_NAME, 'readonly');
    const req = tx.objectStore(STORE_NAME).getAllKeys();
    req.onsuccess = () => resolve((req.result ?? []).map(String));
    req.onerror = () => reject(req.error ?? new Error('IndexedDB list failed'));
  });
}

export const AppFilesystem = {
  async readFile(opts: {
    path: string;
    directory?: DirectoryType;
    encoding?: EncodingType;
  }): Promise<{ data: string }> {
    const key = normalizePath(opts.path);
    const val = await idbGet(key);
    if (val === undefined) {
      throw new Error(`File does not exist: ${key}`);
    }
    return { data: val };
  },

  async writeFile(opts: {
    path: string;
    data: string;
    directory?: DirectoryType;
    encoding?: EncodingType;
    recursive?: boolean;
  }): Promise<void> {
    await idbSet(normalizePath(opts.path), opts.data);
  },

  async appendFile(opts: {
    path: string;
    data: string;
    directory?: DirectoryType;
    encoding?: EncodingType;
  }): Promise<void> {
    const key = normalizePath(opts.path);
    const prev = (await idbGet(key)) ?? '';
    await idbSet(key, prev + opts.data);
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
