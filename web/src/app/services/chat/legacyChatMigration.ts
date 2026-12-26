import CryptoJS from 'crypto-js';
import { getStorage, setStorage, setStorageJson } from '@/app/platform/storage';
import { appendSessionLogEntries, type SessionLogEntry } from '@/app/services/memory/sessionLog';
import { historyKey, loadHistory, MAX_TURN_CHARS, sanitizeTurns, type LocalTurn } from './localHistory';

const DATABASE = 'amadeus-system';
const STORE = 'app-storage';
const KEY = 'chatStorage';
const SESSION_PREFIX = 'legacy-';
const FALLBACK_AT = Date.UTC(2020, 0, 1);
const inFlight = new Map<string, Promise<void>>();

export function isLegacySession(sessionId?: string): boolean {
  return typeof sessionId === 'string' && sessionId.startsWith(SESSION_PREFIX);
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

/** sidb 的记录、从 ss 搬来的缓存和 ls 的密文可能逐层嵌套。仅解包，不改旧存储。 */
export function decodeLegacyChatPayload(raw: unknown): Record<string, unknown> | null {
  let value = raw;
  for (let depth = 0; depth < 10; depth++) {
    if (typeof value === 'string') {
      const str = value.trim();
      try {
        // CryptoJS 口令加密默认使用 OpenSSL 的 Salted__ 前缀。
        value = str.startsWith('U2FsdGVkX1')
          ? CryptoJS.AES.decrypt(str, '__CRYPTO_SECRET__').toString(CryptoJS.enc.Utf8)
          : JSON.parse(str);
      } catch {
        return null;
      }
    } else if (isRecord(value)) {
      if ((typeof value.expire === 'number' || typeof value.expire === 'string')
        && Number(value.expire) < Date.now()) return null;
      if ('chat' in value) return Array.isArray(value.chat) ? value : null;
      value = value.data;
    } else {
      return null;
    }
  }
  return null;
}

function legacyTime(value: unknown, index: number): number {
  if (typeof value === 'string') {
    const match = /^(\d{4})\/(\d{1,2})\/(\d{1,2})\s+(\d{1,2}):(\d{2})(?::(\d{2}))?$/.exec(value.trim());
    if (match) {
      const [year, month, day, hour, minute, second] = match.slice(1).map((v) => Number(v ?? 0));
      const date = new Date(year, month - 1, day, hour, minute, second);
      if (date.getFullYear() === year && date.getMonth() === month - 1 && date.getDate() === day
        && hour < 24 && minute < 60 && second < 60) return date.getTime();
    } else {
      const at = Date.parse(value);
      if (Number.isFinite(at)) return at;
    }
  }
  // 不用 Date.now()：坏时间不能挤掉最近的真实消息，重试也要得到相同的去重键。
  return FALLBACK_AT + index * 1000;
}

/** 旧 uuid 一一映射为本机会话 legacy-${uuid}，不复用服务端的 conversationId。 */
export function parseLegacyChatState(state: unknown): SessionLogEntry[] {
  if (!isRecord(state) || !Array.isArray(state.chat)) return [];
  const titles = new Map<number, string>();
  if (Array.isArray(state.history)) {
    for (const h of state.history) {
      if (Number.isFinite(h?.uuid) && typeof h.title === 'string' && h.title.trim()) {
        titles.set(h.uuid, h.title.trim());
      }
    }
  }

  const entries: SessionLogEntry[] = [];
  for (const session of state.chat) {
    if (!Number.isFinite(session?.uuid) || !Array.isArray(session.data)) continue;
    const sessionId = `${SESSION_PREFIX}${session.uuid}`;
    let sessionTitle = titles.get(session.uuid);
    for (const msg of session.data) {
      if (typeof msg?.text !== 'string') continue;
      const text = msg.text.trim().slice(0, MAX_TURN_CHARS);
      if (!text) continue;
      sessionTitle ||= text.slice(0, 30);
      entries.push({
        sessionId,
        sessionTitle,
        role: msg.inversion ? 'user' : 'assistant',
        text,
        at: legacyTime(msg.dateTime, entries.length),
      });
    }
  }
  return entries;
}

export function readLegacyChatFromLocalStorage(onError?: () => void) {
  try {
    return decodeLegacyChatPayload(globalThis.localStorage?.getItem(KEY));
  } catch {
    onError?.();
    return null;
  }
}

/** 空库和临时读错都返回 null；只有后者通知调用方暂缓打标。超时也覆盖 databases()。 */
export function readLegacyChatFromIndexedDB(onError?: () => void): Promise<Record<string, unknown> | null> {
  return new Promise((resolve) => {
    let done = false;
    let db: IDBDatabase | undefined;
    const timer = setTimeout(fail, 1500);

    function finish(record?: unknown) {
      if (done) return;
      done = true;
      clearTimeout(timer);
      db?.close();
      resolve(decodeLegacyChatPayload(record));
    }

    function fail() {
      if (done) return;
      onError?.();
      finish();
    }

    async function open() {
      const factory = globalThis.indexedDB;
      if (!factory) return finish();
      if (typeof factory.databases === 'function') {
        const databases = await factory.databases();
        if (done || !databases.some((d) => d.name === DATABASE)) return finish();
      }

      const request = factory.open(DATABASE);
      request.onupgradeneeded = () => {
        // 无版本打开时触发升级说明库不存在。即使已超时也必须中止建库。
        try {
          request.transaction?.abort();
          finish();
        } catch {
          fail();
        }
      };
      request.onerror = request.onblocked = fail;
      request.onsuccess = () => {
        db = request.result;
        if (done) return db.close();
        try {
          if (!db.objectStoreNames.contains(STORE)) return finish();
          const tx = db.transaction(STORE, 'readonly');
          tx.onabort = fail;
          const get = tx.objectStore(STORE).get(KEY);
          get.onerror = fail;
          get.onsuccess = () => finish(get.result);
        } catch {
          fail();
        }
      };
    }

    void open().catch(fail);
  });
}

async function migrate(userId: string, agentId: string, marker: string) {
  if (getStorage(marker) != null) return;
  let retry = false;
  const onReadError = () => { retry = true; };
  const state = await readLegacyChatFromIndexedDB(onReadError);
  let entries = parseLegacyChatState(state);
  if (!entries.length) entries = parseLegacyChatState(readLegacyChatFromLocalStorage(onReadError));

  if (entries.length) {
    // 异步扫描之后才读镜像，不覆盖扫描过程中刚发出的消息。同一条优先保留新版的会话归属。
    const unique = new Map<string, LocalTurn>();
    for (const turn of [...entries, ...loadHistory(userId, agentId)]) {
      unique.set(JSON.stringify([turn.at, turn.role, turn.text]), turn);
    }
    const merged = sanitizeTurns([...unique.values()]);
    await setStorageJson(historyKey(userId, agentId), merged, true);
    await appendSessionLogEntries(entries);
  }
  if (!retry) await setStorage(marker, '1', true);
}

/** 仅写本机。启动和历史页共用同一次扫描；临时失败由下一次进页重试。 */
export function migrateLegacyChat(userId: string, agentId: string): Promise<void> {
  if (!userId?.trim() || !agentId?.trim()) return Promise.resolve();
  const marker = `am:chat:legacy-migrated:v1:${userId}:${agentId}`;
  const running = inFlight.get(marker);
  if (running) return running;
  const task = migrate(userId, agentId, marker)
    .catch(() => console.warn('[legacyChat] 本机迁移失败，稍后重试'))
    .finally(() => inFlight.delete(marker));
  inFlight.set(marker, task);
  return task;
}
