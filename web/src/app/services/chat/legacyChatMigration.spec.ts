import { AppFilesystem as Filesystem } from '@/app/platform/fs';
import { kvStore as Preferences } from '@/app/platform/kv';
import CryptoJS from 'crypto-js';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { getStorage, getStorageKeys, removeStorage, setStorage, setStorageJson } from '@/app/platform/storage';
import { listLocalSessions, readSessionEntries } from '@/app/services/memory/sessionLog';
import {
  decodeLegacyChatPayload,
  migrateLegacyChat,
  parseLegacyChatState,
} from './legacyChatMigration';
import { buildHistoryContext, historyKey, loadHistory, MAX_TURN_CHARS } from './localHistory';

vi.mock('@/app/platform/kv', () => ({
  kvStore: { keys: vi.fn(async () => ({ keys: [] })), get: vi.fn(async () => ({ value: null })), set: vi.fn(), remove: vi.fn(async () => {}) },
}));

vi.mock('@/app/platform/fs', () => ({
  Directory: { Data: 'DATA' },
  Encoding: { UTF8: 'utf8' },
  AppFilesystem: { mkdir: vi.fn(), appendFile: vi.fn(), readFile: vi.fn() },
}));

const state = {
  history: [{ uuid: 42, title: '  第一封邮件  ' }],
  chat: [{ uuid: 42, data: [
    { text: '  在吗 ', inversion: true, dateTime: '2021/3/2 09:08:07' },
    { text: '在', inversion: false, dateTime: '2021-03-03T01:02:03Z' },
  ] }],
};
const marker = 'am:chat:legacy-migrated:v1:u:a';
const migrate = () => migrateLegacyChat('u', 'a');
const getItem = vi.fn<() => string | null>();
const files = new Map<string, string>();

beforeEach(() => {
  for (const key of getStorageKeys()) removeStorage(key);
  files.clear();
  vi.clearAllMocks();
  vi.mocked(Filesystem.appendFile).mockImplementation(async ({ path, data }) => {
    files.set(path, (files.get(path) ?? '') + data);
  });
  vi.mocked(Filesystem.readFile).mockImplementation(async ({ path }) => ({ data: files.get(path) ?? '' }));
  vi.stubGlobal('indexedDB', undefined);
  vi.stubGlobal('localStorage', { getItem: getItem.mockReturnValue(null) });
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('旧 ChatState', () => {
  it('按 uuid 保留标题、角色及本地/ISO 时间；空会话和脏项跳过，只留下截断的正文', () => {
    const text = '<b>hi</b>' + '字'.repeat(2100);
    const entries = parseLegacyChatState({
      history: [null, {}, ...state.history],
      chat: [
        null, {}, { uuid: 1, data: {} }, { uuid: 2, data: [null, { text: '  ', loading: true }, { text: 1 }] },
        ...state.chat,
        { uuid: 7, data: [
          { text, dateTime: '12/16/2021, 1:34:56 PM', image: 'data:big' },
          { text: '下一句', inversion: true, dateTime: '2021/12/16 13:35' },
          { text: '坏时间', dateTime: '2021/13/33 88:88' },
          { text: '无时间' },
        ] },
      ],
    });
    expect(entries).toHaveLength(6);
    expect(entries[0]).toEqual({
      sessionId: 'legacy-42', sessionTitle: '第一封邮件', role: 'user', text: '在吗',
      at: new Date(2021, 2, 2, 9, 8, 7).getTime(),
    });
    expect(entries[1]).toMatchObject({
      sessionId: 'legacy-42', role: 'assistant', text: '在', at: Date.UTC(2021, 2, 3, 1, 2, 3),
    });
    expect(entries[2]).toEqual({
      sessionId: 'legacy-7', sessionTitle: text.slice(0, 30), role: 'assistant',
      text: text.slice(0, MAX_TURN_CHARS), at: new Date(2021, 11, 16, 13, 34, 56).getTime(),
    });
    expect(entries[3].at).toBe(new Date(2021, 11, 16, 13, 35).getTime());
    expect(entries[4].at).toBeLessThan(entries[0].at);
    expect(entries[5].at).toBeGreaterThan(entries[4].at);
    expect(parseLegacyChatState({ chat: {} })).toEqual([]);
  });

  it('解码裸对象、sidb JSON、嵌套缓存与 AES，不误拆 ChatState 的 data', () => {
    const wrapped = { data: state, expire: null };
    const cipher = CryptoJS.AES.encrypt(JSON.stringify(wrapped), '__CRYPTO_SECRET__').toString();
    for (const raw of [
      state, JSON.stringify(state), wrapped, cipher, { data: JSON.stringify(cipher) },
      { key: 'chatStorage', data: JSON.stringify(wrapped), expire: Date.now() + 60000 },
    ]) {
      expect(decodeLegacyChatPayload(raw)).toEqual(state);
    }
    const extra = { ...state, data: 'not a wrapper' };
    expect(decodeLegacyChatPayload(extra)).toEqual(extra);
  });

  it('损坏、循环包裹、任一层过期均视为空', () => {
    const cycle: { data?: unknown } = {};
    cycle.data = cycle;
    for (const raw of [null, '{', 'U2FsdGVkX1bad', cycle, { data: { data: state, expire: 1 } }]) {
      expect(decodeLegacyChatPayload(raw)).toBeNull();
    }
  });
});

// 只模拟本次迁移用到的只读 IDB 事件，不需要 DOM 或浏览器插件。
function mockDB(record?: unknown, event = 'success') {
  const get = vi.fn(() => {
    const request = { result: record } as IDBRequest;
    queueMicrotask(() => {
      if (event === 'getError') request.onerror?.(new Event('error'));
      else request.onsuccess?.(new Event('success'));
    });
    return request;
  });
  const close = vi.fn();
  const abort = vi.fn();
  const transaction = vi.fn(() => ({ objectStore: () => ({ get }) }));
  const open = vi.fn(() => {
    const request = {
      result: { transaction, close, objectStoreNames: { contains: (name: string) => name === 'app-storage' } },
      transaction: { abort },
    } as unknown as IDBOpenDBRequest;
    queueMicrotask(() => {
      if (event === 'missing') {
        request.onupgradeneeded?.(new Event('upgradeneeded') as IDBVersionChangeEvent);
        request.onerror?.(new Event('error'));
      } else if (event === 'blocked') request.onblocked?.(new Event('blocked') as IDBVersionChangeEvent);
      else if (event === 'error') request.onerror?.(new Event('error'));
      else if (event !== 'timeout') request.onsuccess?.(new Event('success'));
    });
    return request;
  });
  vi.stubGlobal('indexedDB', { open });
  return { open, get, transaction, abort, close };
}

describe('本机迁移', () => {
  it('启动和首屏共享任务；IDB 命中不再读旧 localStorage；后续不扫描、不重复写', async () => {
    const db = mockDB({ key: 'chatStorage', data: JSON.stringify(state), expire: null });
    const task = migrate();
    expect(migrate()).toBe(task);
    await task;
    await migrate();
    expect(db.open.mock.calls).toEqual([['amadeus-system']]);
    expect(db.transaction).toHaveBeenCalledWith('app-storage', 'readonly');
    expect(db.get).toHaveBeenCalledWith('chatStorage');
    expect(db.close).toHaveBeenCalledOnce();
    expect(getItem).not.toHaveBeenCalled();
    expect(getStorage(marker)).toBe('1');
    expect(Filesystem.appendFile).toHaveBeenCalledOnce();
    expect(await listLocalSessions()).toMatchObject([{ sessionId: 'legacy-42', title: '第一封邮件', count: 2 }]);
    expect(await readSessionEntries('legacy-42')).toEqual(parseLegacyChatState(state));
    const history = loadHistory('u', 'a');
    expect(history.map((t) => t.sessionId)).toEqual(['legacy-42', 'legacy-42']);
    expect(buildHistoryContext(history, { excludeSessionId: 'legacy-42' }).text).toBe('');
    expect(buildHistoryContext(history).text).toContain('在吗');
  });

  it('IDB 过期时从 localStorage 读取加密缓存；按角色打标，共享日志不重复追加', async () => {
    mockDB({ data: { chat: [{ uuid: 3, data: [{ text: '过期' }] }] }, expire: 1 });
    getItem.mockReturnValue(CryptoJS.AES.encrypt(JSON.stringify({ data: state }), '__CRYPTO_SECRET__').toString());
    await migrate();
    await migrateLegacyChat('u', 'b');
    expect(getItem).toHaveBeenCalledWith('chatStorage');
    expect(loadHistory('u', 'b')).toEqual(loadHistory('u', 'a'));
    expect(loadHistory('u', 'a').map((t) => t.text)).toEqual(['在吗', '在']);
    expect(getStorage('am:chat:legacy-migrated:v1:u:b')).toBe('1');
    expect(Filesystem.appendFile).toHaveBeenCalledOnce();
  });

  it('合入已有消息，去重、同时间稳定排序并保留最新 200 条；完整日志不受窗口限制', async () => {
    const data = Array.from({ length: 250 }, (_, i) => ({ text: String(i), dateTime: '2021-02-01T00:00:00Z' }));
    getItem.mockReturnValue(JSON.stringify({ chat: [{ uuid: 8, data }] }));
    const recent = { at: Date.UTC(2025, 0, 1), role: 'user', text: '新消息', sessionId: 'new' };
    const duplicate = { at: Date.UTC(2021, 1, 1), role: 'assistant', text: '249', sessionId: 'new' };
    await setStorageJson(historyKey('u', 'a'), [duplicate, recent]);
    await migrate();
    const history = loadHistory('u', 'a');
    expect(history).toHaveLength(200);
    expect(history[0]).toMatchObject({ text: '51', sessionId: 'legacy-8' });
    expect(history.slice(-3)).toEqual([expect.objectContaining({ text: '248' }), duplicate, recent]);
    expect(await readSessionEntries('legacy-8', 300)).toHaveLength(250);
  });

  it('可枚举时缺库不 open；不可枚举时 abort 建库，随后触发的 error 不算读失败', async () => {
    const db = mockDB(undefined, 'missing');
    vi.stubGlobal('indexedDB', { open: db.open, databases: async () => [{ name: 'other' }] });
    await migrate();
    expect(db.open).not.toHaveBeenCalled();
    expect(getStorage(marker)).toBe('1');
    vi.stubGlobal('indexedDB', { open: db.open });
    await migrateLegacyChat('u', 'b');
    expect(db.abort).toHaveBeenCalledOnce();
    expect(getStorage('am:chat:legacy-migrated:v1:u:b')).toBe('1');
    expect(Filesystem.appendFile).not.toHaveBeenCalled();
  });

  it.each(['error', 'blocked', 'getError', 'timeout'])('暂时读失败 %s 不打标，恢复后可重试', async (event) => {
    vi.useFakeTimers();
    const db = mockDB(undefined, event);
    const task = migrate();
    await vi.advanceTimersByTimeAsync(1600);
    await task;
    if (event === 'getError') expect(db.close).toHaveBeenCalledOnce();
    expect(getStorage(marker)).toBeNull();
    mockDB({ data: state });
    await migrate();
    expect(getStorage(marker)).toBe('1');
  });

  it('损坏/空数据只打标，已有标记时直接返回', async () => {
    const db = mockDB({ data: '坏数据' });
    getItem.mockReturnValue('{"chat":[]}');
    await migrate();
    expect(getStorageKeys()).toEqual([marker]);
    await setStorage('am:chat:legacy-migrated:v1:u:b', '1');
    await migrateLegacyChat('u', 'b');
    expect(db.open).toHaveBeenCalledOnce();
    expect(Filesystem.appendFile).not.toHaveBeenCalled();
  });

  it('浏览器拒绝读取 localStorage 时留待下次重试', async () => {
    getItem.mockImplementationOnce(() => { throw new Error('SecurityError'); });
    await migrate();
    expect(getStorageKeys()).toEqual([]);
    getItem.mockReturnValue(JSON.stringify(state));
    await migrate();
    expect(loadHistory('u', 'a')).toHaveLength(2);
    expect(getStorage(marker)).toBe('1');
  });

  it.each(['history', 'log', 'marker'])('写入 %s 失败不留成功标记，重试不会重复消息', async (step) => {
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    getItem.mockReturnValue(JSON.stringify(state));
    const error = new Error('quota');
    if (step === 'log') vi.mocked(Filesystem.appendFile).mockRejectedValueOnce(error);
    else {
      if (step === 'marker') vi.mocked(Preferences.set).mockResolvedValueOnce();
      vi.mocked(Preferences.set).mockRejectedValueOnce(error);
    }
    await migrate();
    expect(getStorage(marker)).toBeNull();
    await migrate();
    expect(getStorage(marker)).toBe('1');
    expect(loadHistory('u', 'a')).toHaveLength(2);
    expect(await readSessionEntries('legacy-42')).toHaveLength(2);
  });

  it('身份或角色为空连扫描都不做', async () => {
    const db = mockDB({ data: state });
    await migrateLegacyChat('', 'a');
    await migrateLegacyChat('u', '');
    await migrateLegacyChat(' ', 'a');
    expect(db.open).not.toHaveBeenCalled();
    expect(getItem).not.toHaveBeenCalled();
    expect(Preferences.set).not.toHaveBeenCalled();
    expect(Filesystem.appendFile).not.toHaveBeenCalled();
    expect(getStorageKeys()).toEqual([]);
  });
});
