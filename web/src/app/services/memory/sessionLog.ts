import { AppFilesystem as Filesystem, Directory, Encoding } from '@/app/platform/fs';

/**
 * 本地会话库 —— hermes-agent 第二层记忆（session search）的移植。
 *
 * hermes 把全部会话存 SQLite FTS5；这里用按月 JSONL + 子串扫描：
 * 个人设备的量级（万条内）全扫也就几十毫秒，而中文场景下 FTS5 的
 * 默认分词本就退化成按字匹配 —— 效果相同，零原生依赖。
 * 会话量真长到扫不动的那天，再换 SQLite 不迟。
 *
 * 与双档常驻记忆的分工：记忆是「她提炼过的结论」，会话库是「原始对话」。
 * 她想不起细节时用 search_sessions 查原文，查到的是当时说的话，不是转述。
 */

export interface SessionLogEntry {
  /** 消息时间戳（ms） */
  at: number;
  role: 'user' | 'assistant';
  text: string;
  sessionId?: string;
  /** 从旧版会话迁入的标题 */
  sessionTitle?: string;
  /** 仅内存展示用，不落盘（dataURL 会把本地库撑爆） */
  image?: string;
}

const DIR = 'sessions';
/** 保留最近几个月的日志，更早的在启动时清掉 */
const KEEP_MONTHS = 6;
/** 单条消息落库前截断，超长粘贴不该把日志撑爆 */
const MAX_TEXT = 2000;

/**
 * 跨窗口（主窗口 ↔ 桌宠透明对话小窗）实时会话同步通道（DEEP-05）。
 * 两个 WebView2 同源但各自维护独立 Pinia store，单边写完日志后通过
 * BroadcastChannel + localStorage ping 通知对端立刻追加到时间线，无需刷新页面。
 */
const SYNC_CHANNEL = 'amadeus-session-sync';
const SYNC_STORAGE_KEY = 'amadeus.sessionSync.v1';
const WINDOW_TAB_ID = `tab-${Math.random().toString(36).slice(2, 10)}-${Date.now().toString(36)}`;

interface CrossWindowPayload {
  tabId: string;
  entry: SessionLogEntry;
}

let syncChannel: BroadcastChannel | null = null;
function getSyncChannel(): BroadcastChannel | null {
  if (typeof BroadcastChannel === 'undefined') return null;
  if (!syncChannel) {
    try {
      syncChannel = new BroadcastChannel(SYNC_CHANNEL);
    } catch {
      return null;
    }
  }
  return syncChannel;
}

function broadcastSessionMessage(entry: SessionLogEntry): void {
  const payload: CrossWindowPayload = { tabId: WINDOW_TAB_ID, entry };
  const ch = getSyncChannel();
  if (ch) {
    try {
      ch.postMessage(payload);
    } catch {
      // ignore closed channel
    }
  }
  if (typeof localStorage !== 'undefined') {
    try {
      localStorage.setItem(SYNC_STORAGE_KEY, JSON.stringify({ ...payload, nonce: Math.random() }));
    } catch {
      // ignore quota/private mode errors
    }
  }
}

/** 订阅来自其它同源窗口（例如桌宠悬浮对话小窗）新写入的会话消息。 */
export function onCrossWindowSessionMessage(cb: (entry: SessionLogEntry) => void): () => void {
  const seenNonces = new Set<string>();
  const dispatch = (raw: unknown) => {
    if (!raw || typeof raw !== 'object') return;
    const p = raw as Partial<CrossWindowPayload> & { nonce?: number };
    if (!p.tabId || p.tabId === WINDOW_TAB_ID || !p.entry) return;
    const e = p.entry;
    if ((e.role !== 'user' && e.role !== 'assistant') || typeof e.text !== 'string' || !Number.isFinite(e.at)) return;
    const dedupKey = `${e.sessionId ?? ''}|${e.role}|${e.at}|${e.text.slice(0, 60)}`;
    if (seenNonces.has(dedupKey)) return;
    seenNonces.add(dedupKey);
    if (seenNonces.size > 120) {
      const first = seenNonces.values().next().value;
      if (first) seenNonces.delete(first);
    }
    cb({ at: e.at, role: e.role, text: e.text, ...(e.sessionId ? { sessionId: e.sessionId } : {}) });
  };

  let ch: BroadcastChannel | null = null;
  const onMsg = (ev: MessageEvent) => dispatch(ev.data);
  if (typeof BroadcastChannel !== 'undefined') {
    try {
      ch = new BroadcastChannel(SYNC_CHANNEL);
      ch.addEventListener('message', onMsg);
    } catch {
      ch = null;
    }
  }

  const onStorage = (ev: StorageEvent) => {
    if (ev.key !== SYNC_STORAGE_KEY || !ev.newValue) return;
    try {
      dispatch(JSON.parse(ev.newValue));
    } catch {
      // ignore malformed storage ping
    }
  };
  if (typeof window !== 'undefined') {
    window.addEventListener('storage', onStorage);
  }

  return () => {
    if (ch) {
      ch.removeEventListener('message', onMsg);
      try { ch.close(); } catch { /* ignore */ }
    }
    if (typeof window !== 'undefined') {
      window.removeEventListener('storage', onStorage);
    }
  };
}

function monthFile(at: number): string {
  const d = new Date(at);
  const m = String(d.getMonth() + 1).padStart(2, '0');
  return `${DIR}/${d.getFullYear()}-${m}.jsonl`;
}

// sessions/ 目录整个项目没有别处会创建，而 Android 上 appendFile 不会自动
// 建父目录 —— 目录缺失时直接抛错，日志就一条都写不进。只建一次：
// 成功（或「已存在」）后置 flag，进行中的调用共享同一个 promise
let dirEnsured = false;
let ensuringDir: Promise<void> | null = null;

async function ensureSessionDir(): Promise<void> {
  if (dirEnsured) return;
  if (!ensuringDir) {
    ensuringDir = (async () => {
      try {
        await Filesystem.mkdir({ path: DIR, directory: Directory.Data, recursive: true });
      } catch (e) {
        // 「目录已存在」是正常情况（recursive 在部分平台仍会抛）；其它错误
        // 原样抛出，让本次写入的告警带上真实原因，且下次会重试 mkdir
        const msg = e instanceof Error ? e.message : String(e);
        if (!/exist/i.test(msg)) throw e;
      }
      dirEnsured = true;
    })().finally(() => {
      ensuringDir = null;
    });
  }
  return ensuringDir;
}

/** 追加一条对话记录。失败只告警 —— 记日志绝不能影响对话本身 */
export function logSessionMessage(entry: SessionLogEntry): void {
  const text = entry.text.trim().slice(0, MAX_TEXT);
  if (!text) return;
  const { at, role, sessionId } = entry;
  const record: SessionLogEntry = { at, role, text, ...(sessionId ? { sessionId } : {}) };
  appendRecord(at, { at, role, text, sessionId });
  broadcastSessionMessage(record);
}

/** 时间线重载时仍要隐藏旧回答。只追加标记，避免改写整月日志时覆盖并发写入的消息。 */
export function markAssistantReplaced(at: number): void {
  appendRecord(at, { replacedAssistantAt: at });
}

/** 时间线重载时隐藏已被晚到 STT 回填的 `[语音输入]` 占位。只追加标记，避免并发覆盖。 */
export function markUserPlaceholderReplaced(at: number): void {
  appendRecord(at, { replacedUserAt: at });
}

// Web 版 appendFile 是读改写，迁移与实时消息并发追加会互相覆盖。
let pendingWrite = Promise.resolve();

function enqueueWrite(write: () => Promise<void>): Promise<void> {
  const next = pendingWrite.then(write);
  pendingWrite = next.catch(() => {});
  return next;
}

async function appendLines(at: number, lines: string[]): Promise<void> {
  if (!lines.length) return;
  await ensureSessionDir();
  await Filesystem.appendFile({
    path: monthFile(at),
    directory: Directory.Data,
    encoding: Encoding.UTF8,
    data: `${lines.join('\n')}\n`,
  });
}

type SessionLogRecord =
  | SessionLogEntry
  | { replacedAssistantAt: number }
  | { replacedUserAt: number };

function appendRecord(at: number, record: SessionLogRecord): void {
  void enqueueWrite(() => appendLines(at, [JSON.stringify(record)]))
    .catch((e) => console.warn('[sessionLog] 落库失败', e));
}

/**
 * 批量导入写在本月文件，避免老消息立即被六个月保留策略删除；正文时间仍用原值。
 * 日志为全机共享，另一个角色迁移、或写标记失败重试时，不应重复追加同一批记录。
 */
export function appendSessionLogEntries(entries: SessionLogEntry[]): Promise<void> {
  return enqueueWrite(async () => {
    const key = (e: SessionLogEntry) => JSON.stringify([e.sessionId, e.at, e.role, e.text]);
    const existing = new Set((await readRetained('archive')).map(key));
    const lines: string[] = [];
    for (const { at, role, text, sessionId, sessionTitle } of entries) {
      const entry = { at, role, text: text.trim().slice(0, MAX_TEXT), sessionId, sessionTitle };
      if (entry.text && !existing.has(key(entry))) lines.push(JSON.stringify(entry));
    }
    await appendLines(Date.now(), lines);
  });
}

export interface SessionSearchHit {
  at: number;
  role: 'user' | 'assistant';
  text: string;
}

async function readMonth(path: string, view: 'archive' | 'timeline' = 'archive'): Promise<SessionLogEntry[]> {
  try {
    const r = await Filesystem.readFile({ path, directory: Directory.Data, encoding: Encoding.UTF8 });
    const raw = typeof r.data === 'string' ? r.data : '';
    const replaced = new Set<number>();
    const replacedUser = new Set<number>();
    const entries = raw
      .split('\n')
      .filter(Boolean)
      .map((l) => {
        try {
          const record = JSON.parse(l) as SessionLogRecord;
          if ('replacedAssistantAt' in record) {
            replaced.add(record.replacedAssistantAt);
            return null;
          }
          if ('replacedUserAt' in record) {
            replacedUser.add(record.replacedUserAt);
            return null;
          }
          return record;
        } catch {
          return null;
        }
      })
      .filter((e): e is SessionLogEntry => typeof e?.text === 'string' && !!e.text && Number.isFinite(e.at))
      .sort((a, b) => a.at - b.at);
    // 检索保留原话，时间线在分页前排除已替换的回答与语音占位，避免误判没有更早的消息。
    if (view === 'archive' || (!replaced.size && !replacedUser.size)) return entries;
    return entries.filter((e) => {
      if (e.role === 'assistant' && replaced.has(e.at)) return false;
      if (e.role === 'user' && e.text === '[语音输入]' && replacedUser.has(e.at)) return false;
      return true;
    });
  } catch {
    return [];
  }
}

function recentMonthFiles(count: number): string[] {
  const out: string[] = [];
  const now = new Date();
  for (let i = 0; i < count; i++) {
    const d = new Date(now.getFullYear(), now.getMonth() - i, 1);
    out.push(monthFile(d.getTime()));
  }
  return out;
}

/** 迁入的消息可能比上个月还早，不能再按文件顺序提前截断。 */
async function readRetained(view: 'archive' | 'timeline'): Promise<SessionLogEntry[]> {
  const all: SessionLogEntry[] = [];
  for (const path of recentMonthFiles(KEEP_MONTHS)) {
    for (const entry of await readMonth(path, view)) all.push(entry);
  }
  return all.sort((a, b) => a.at - b.at);
}

/**
 * 在最近几个月的会话原文里搜子串（大小写不敏感），最新优先。
 * 返回的是当时的原话 —— 与 hermes 一致：search 查到 actual messages，不是摘要。
 */
export async function searchSessions(query: string, limit = 8): Promise<SessionSearchHit[]> {
  const needle = query.trim().toLowerCase();
  if (!needle) return [];
  await pendingWrite;

  const hits: SessionSearchHit[] = [];
  const entries = await readRetained('archive');
  for (let i = entries.length - 1; i >= 0 && hits.length < limit; i--) {
    const e = entries[i];
    if (e.text.toLowerCase().includes(needle)) {
      hits.push({ at: e.at, role: e.role, text: e.text });
    }
  }
  return hits;
}

/**
 * 取最近的 N 条记录（跨月自动向前翻），返回按时间**正序**的条目 ——
 * RINE 聊天页直接渲染。`beforeAt` 用于「加载更早」：只取该时刻之前的。
 * 这是本地库继 search 之后的第二个消费口：时间线本身。
 */
export async function readRecentEntries(limit = 120, beforeAt?: number, sessionId?: string): Promise<SessionLogEntry[]> {
  if (limit <= 0) return [];
  await pendingWrite;
  const entries = await readRetained('timeline');
  return entries.filter((e) =>
    (sessionId === undefined || (e.sessionId ?? '') === sessionId)
    && (beforeAt === undefined || e.at < beforeAt),
  ).slice(-limit);
}

/** 会话切换面板用的一行：标题、摘要、最后时间、条数 */
export interface LocalSessionSummary {
  sessionId: string;
  /** 旧版标题或第一句用户消息；没有用户消息时退到第一条正文 */
  title: string;
  /** 最后一条正文，用来区分「同一天开了好几个会话」 */
  preview: string;
  /** 最后一条消息时间（ms） */
  at: number;
  count: number;
}

/**
 * 把时间线条目按 sessionId 分组。
 *
 * 本机 sessionLog 是全局连续时间线，但用户的心智是「一次对话」——
 * 他在找的是「上周让她查菜谱那次」，而不是「所有消息」。分组只做纯计算，
 * 由调用方决定展示多少条、点开哪一条。
 *
 * 无 sessionId 的旧记录归到空串桶里（离线写的日志、或连接前的消息），
 * 面板上会显示成「未命名会话」而不是消失。
 */
export function groupSessions(entries: SessionLogEntry[]): LocalSessionSummary[] {
  const buckets = new Map<string, SessionLogEntry[]>();
  for (const e of entries) {
    if (!e || !Number.isFinite(e.at) || !e.text) continue;
    const id = e.sessionId ?? '';
    const list = buckets.get(id);
    if (list) list.push(e);
    else buckets.set(id, [e]);
  }

  const out: LocalSessionSummary[] = [];
  for (const [sessionId, list] of buckets) {
    // 日志在文件内是正序追加的，但跨月合并后不保证 —— 显式排序
    list.sort((a, b) => a.at - b.at);
    const title = list.find((e) => typeof e.sessionTitle === 'string' && e.sessionTitle.trim())?.sessionTitle?.trim();
    const firstUser = list.find((e) => e.role === 'user');
    const last = list[list.length - 1];
    out.push({
      sessionId,
      title: title || (firstUser ?? list[0]).text.slice(0, 30),
      preview: last.text.slice(0, 40),
      at: last.at,
      count: list.length,
    });
  }
  return out.sort((a, b) => b.at - a.at);
}

/** 会话切换面板的完整列表：读最近几个月、按会话归并、最新在前 */
export async function listLocalSessions(limit = 40): Promise<LocalSessionSummary[]> {
  await pendingWrite;
  return groupSessions(await readRetained('archive')).slice(0, limit);
}

/** 服务端历史不可用时，只能续接目标会话自己的日志。 */
export function readSessionEntries(sessionId: string, limit = 200, beforeAt?: number): Promise<SessionLogEntry[]> {
  return readRecentEntries(limit, beforeAt, sessionId);
}

/**
 * 清空全部会话记录：删掉 sessions/ 下所有月份文件。
 * RINE 页「清空」用。只动本机 —— 服务端的会话切片与她的长期记忆不在这里。
 */
export async function clearSessionLog(): Promise<void> {
  await pendingWrite;
  try {
    const { files } = await Filesystem.readdir({ path: DIR, directory: Directory.Data });
    for (const f of files) {
      const name = typeof f === 'string' ? f : f.name;
      if (/^\d{4}-\d{2}\.jsonl$/.test(name)) {
        await Filesystem.deleteFile({ path: `${DIR}/${name}`, directory: Directory.Data }).catch(() => {});
      }
    }
  } catch {
    // 目录不存在 = 本来就是空的
  }
}

/** 启动时清理过期月份文件。列目录失败按无事发生处理 */
export async function pruneSessionLog(): Promise<void> {
  try {
    const { files } = await Filesystem.readdir({ path: DIR, directory: Directory.Data });
    const keep = new Set(recentMonthFiles(KEEP_MONTHS).map((p) => p.split('/').pop()));
    for (const f of files) {
      const name = typeof f === 'string' ? f : f.name;
      if (/^\d{4}-\d{2}\.jsonl$/.test(name) && !keep.has(name)) {
        await Filesystem.deleteFile({ path: `${DIR}/${name}`, directory: Directory.Data }).catch(() => {});
      }
    }
  } catch {
    // 目录还不存在（一条日志都没写过）
  }
}
