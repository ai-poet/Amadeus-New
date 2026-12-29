import { parseServerTime } from '@/app/platform/format';
import type { SessionLogEntry } from '@/app/services/memory/sessionLog';
import type { ChatHistoryItem } from '@/app/types/domain';
import { parseHistoryImage } from './historyMapping';

export interface ChronologicalMessage {
  id: string;
  serverId?: number;
  role: 'user' | 'assistant';
  text: string;
  at: number;
  sessionId?: string;
  image?: string;
  pending?: boolean;
  /** 来自本地缓存或历史补拉（非当前实时流式吐出） */
  hydrated?: boolean;
}

const MYSQL_DATETIME_RE = /^(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,3}))?$/;
const DIGITS_ONLY_RE = /^\d+$/;

/**
 * 跨浏览器解析后端历史时间字符串（兼容 MySQL `YYYY-MM-DD HH:mm:ss`、ISO 8601 与时间戳），
 * 避免 Safari / WKWebView 下 `new Date('YYYY-MM-DD HH:mm:ss')` 返回 NaN。
 */
export function parseHistoryTimestamp(
  value: string | number | Date | null | undefined,
  fallback = 0,
): number {
  if (typeof value === 'number') {
    return Number.isFinite(value) ? value : fallback;
  }
  if (value instanceof Date) {
    const ms = value.getTime();
    return Number.isFinite(ms) ? ms : fallback;
  }
  if (typeof value !== 'string') return fallback;

  const trimmed = value.trim();
  if (!trimmed) return fallback;

  if (DIGITS_ONLY_RE.test(trimmed)) {
    const parsed = Number(trimmed);
    if (!Number.isFinite(parsed)) return fallback;
    return parsed <= 9_999_999_999 ? parsed * 1000 : parsed;
  }

  // 云端 MySQL DATETIME / 无时区 ISO 约定为 UTC（DEEP-01），统一按 UTC 换算成本地时间戳，
  // 保证服务端补拉的历史与客户端 Date.now() 落在同一时间轴上，不会因差 8 小时导致去重失效。
  const serverParsed = parseServerTime(trimmed);
  if (serverParsed) {
    const ms = serverParsed.getTime();
    return Number.isFinite(ms) ? ms : fallback;
  }

  const localMatch = MYSQL_DATETIME_RE.exec(trimmed);
  if (localMatch) {
    const year = Number(localMatch[1]);
    const month = Number(localMatch[2]);
    const day = Number(localMatch[3]);
    const hour = Number(localMatch[4]);
    const minute = Number(localMatch[5]);
    const second = Number(localMatch[6]);
    const millis = localMatch[7] ? Number(localMatch[7].padEnd(3, '0')) : 0;
    const ms = Date.UTC(year, month - 1, day, hour, minute, second, millis);
    return Number.isFinite(ms) ? ms : fallback;
  }

  const direct = Date.parse(trimmed);
  if (Number.isFinite(direct)) return direct;

  const slashFallback = Date.parse(trimmed.replace(/-/g, '/'));
  return Number.isFinite(slashFallback) ? slashFallback : fallback;
}

export function parseServerId(value: number | string | null | undefined): number | undefined {
  if (typeof value === 'number') {
    return Number.isFinite(value) && value > 0 ? value : undefined;
  }
  if (typeof value === 'string') {
    const trimmed = value.trim();
    if (!trimmed) return undefined;
    const parsed = Number(trimmed);
    return Number.isFinite(parsed) && parsed > 0 ? parsed : undefined;
  }
  return undefined;
}

/**
 * 归一化后端历史消息正文：兼容纯文本与 JSON 封装的图片/音频/文本负载。
 */
export function normalizeHistoryContent(
  raw: Pick<ChatHistoryItem, 'content' | 'contentType'>,
): string {
  let content = typeof raw.content === 'string' ? raw.content : '';
  let contentType = String(raw.contentType || 'text').toLowerCase();

  if (content.startsWith('{')) {
    try {
      const parsed = JSON.parse(content) as Record<string, unknown>;
      if (parsed && typeof parsed === 'object') {
        contentType = String(
          parsed.type || parsed.messageType || parsed.msgType || contentType,
        ).toLowerCase();
        const extracted = parsed.text ?? parsed.content ?? parsed.prompt ?? parsed.description;
        content = typeof extracted === 'string' ? extracted : '';
      }
    } catch {
      // 普通文本（恰好以 { 开头）原样保留
    }
  }

  const trimmed = content.trim();
  if (trimmed) return trimmed;
  if (contentType === 'image') return '[图片]';
  if (contentType === 'audio') return '[音频消息]';
  return '';
}

/**
 * 保证新产生的本地实时消息时间戳严格单调递增：
 * 避免客户端时钟落后于服务端或同毫秒连发导致排序错乱、旧消息压过最新回复。
 */
export function nextMonotonicTimestamp(
  messages: readonly { at?: number }[],
  now = Date.now(),
  floorAt = 0,
): number {
  let maxAt = Number.isFinite(floorAt) && floorAt > 0 ? floorAt : 0;
  for (const item of messages) {
    if (typeof item.at === 'number' && Number.isFinite(item.at) && item.at > maxAt) {
      maxAt = item.at;
    }
  }
  return maxAt > 0 ? Math.max(now, maxAt + 1) : now;
}

/**
 * 稳定时间升序排序：先按有限时间戳，再按服务端自增 serverId，最后保持原索引顺序。
 */
export function sortMessagesChronologically<T extends { at: number; serverId?: number }>(
  items: readonly T[],
): T[] {
  return items
    .map((item, idx) => ({ item, idx }))
    .sort((a, b) => {
      const aTs = Number.isFinite(a.item.at) ? a.item.at : 0;
      const bTs = Number.isFinite(b.item.at) ? b.item.at : 0;
      if (aTs !== bTs) return aTs - bTs;
      const aId = a.item.serverId;
      const bId = b.item.serverId;
      if (aId !== undefined && bId !== undefined && aId !== bId) return aId - bId;
      return a.idx - b.idx;
    })
    .map((entry) => entry.item);
}

/** 将后端单条历史记录转换为 ChatMessage；无正文且无图、或未知角色返回 null */
export function toChatMessageFromHistory(
  item: ChatHistoryItem,
  sessionId: string,
  index: number,
): ChronologicalMessage | null {
  if (item.chatType !== 1 && item.chatType !== 2) return null;
  const image = parseHistoryImage(item.extra) ?? undefined;
  const text = normalizeHistoryContent(item);
  if (!text && !image) return null;
  const at = parseHistoryTimestamp(item.createdAt, 0);
  const serverId = parseServerId(item.id);
  return {
    id: serverId !== undefined ? `history-${serverId}` : `history-${sessionId}-${at}-${index}`,
    serverId,
    role: item.chatType === 1 ? 'user' : 'assistant',
    text,
    at,
    ...(sessionId ? { sessionId } : {}),
    ...(image ? { image } : {}),
    pending: false,
    hydrated: true,
  };
}

function normalizeComparableText(text: string | undefined): string {
  return (text || '').replace(/\s+/g, ' ').trim();
}

function isCloudMessage(message: ChronologicalMessage): boolean {
  return message.serverId !== undefined || message.id.startsWith('history-');
}

function sanitizeMessage<T extends ChronologicalMessage>(message: T): T {
  const safeAt = parseHistoryTimestamp(message.at, 0);
  const safeServerId = parseServerId(message.serverId);
  if (safeAt === message.at && safeServerId === message.serverId) return message;
  return {
    ...message,
    at: safeAt,
    serverId: safeServerId,
  };
}

/**
 * 合并本地消息（含实时流式/缓存/本机日志）与云端历史消息：
 * - 云端记录优先以 serverId 去重，避免误吞连发同文案；
 * - 本地副本与云端落库记录在短时间窗内 1 对 1 去重并保留较新时间戳、原图与更完整正文；
 * - 正在流式输出的 pending 消息永远保留在末尾，不被旧历史覆盖或压住；
 * - 最终按时间严格升序输出。
 */
export function mergeChatMessages<T extends ChronologicalMessage>(
  existing: readonly T[],
  incoming: readonly T[],
  dedupeWindowMs = 120_000,
): T[] {
  const cloudMap = new Map<string, T>();
  const locals: T[] = [];
  const pendingLocals: T[] = [];

  const register = (raw: T) => {
    const message = sanitizeMessage(raw);
    if (message.pending) {
      pendingLocals.push(message);
      return;
    }
    if (isCloudMessage(message)) {
      const norm = normalizeComparableText(message.text);
      const key =
        message.serverId !== undefined
          ? `server:${message.serverId}`
          : `cloud:${message.role}:${message.at}:${norm}`;
      const prev = cloudMap.get(key);
      if (!prev) {
        cloudMap.set(key, message);
      } else {
        cloudMap.set(key, {
          ...prev,
          ...message,
          text: message.text.length >= prev.text.length ? message.text : prev.text,
          at: Math.max(prev.at, message.at),
          serverId: message.serverId ?? prev.serverId,
          sessionId: message.sessionId ?? prev.sessionId,
          image: message.image ?? prev.image,
          hydrated: prev.hydrated === false ? false : (message.hydrated ?? prev.hydrated),
        });
      }
      return;
    }
    locals.push(message);
  };

  incoming.forEach(register);
  existing.forEach(register);

  const cloudList = [...cloudMap.values()];
  const matchedCloudIndexes = new Set<number>();
  const dedupedLocals: T[] = [];
  const seenLocalKeys = new Set<string>();

  for (const local of locals) {
    const localNorm = normalizeComparableText(local.text);
    const localKey = `${local.role}:${local.at}:${localNorm}:${local.image ? '1' : '0'}`;
    if (seenLocalKeys.has(localKey)) continue;
    seenLocalKeys.add(localKey);

    let bestMatchIdx = -1;
    let bestDelta = Number.POSITIVE_INFINITY;

    if (localNorm) {
      for (let i = 0; i < cloudList.length; i += 1) {
        if (matchedCloudIndexes.has(i)) continue;
        const cloud = cloudList[i];
        if (cloud.role !== local.role) continue;
        const delta = Math.abs(local.at - cloud.at);
        if (delta > dedupeWindowMs) continue;
        const cloudNorm = normalizeComparableText(cloud.text);
        const isExact = cloudNorm === localNorm;
        // 若用户在上次回复尚未播完时就关了页，本地缓存可能只存了前半句，云端是完整回复
        const isCloudPrefixUpgrade =
          local.role === 'assistant' &&
          localNorm.length >= 2 &&
          cloudNorm.length > localNorm.length &&
          cloudNorm.startsWith(localNorm);
        if ((isExact || isCloudPrefixUpgrade) && delta < bestDelta) {
          bestDelta = delta;
          bestMatchIdx = i;
        }
      }
    }

    if (bestMatchIdx >= 0) {
      matchedCloudIndexes.add(bestMatchIdx);
      const cloud = cloudList[bestMatchIdx];
      cloudList[bestMatchIdx] = {
        ...local,
        ...cloud,
        // 保留更精确的毫秒级/较新时间戳，防止云端秒级截断打乱同秒顺序
        at: Math.max(local.at, cloud.at),
        text: cloud.text.length >= local.text.length ? cloud.text : local.text,
        serverId: cloud.serverId,
        sessionId: cloud.sessionId ?? local.sessionId,
        image: local.image ?? cloud.image,
        hydrated: local.hydrated === false ? false : (cloud.hydrated ?? local.hydrated),
      };
    } else {
      // 同一时间窗内若已有相同文本的本地日志副本（如键值缓存 + sessionLog 兜底），不重复保留
      const nearDupIdx = dedupedLocals.findIndex(
        (prev) =>
          prev.role === local.role &&
          normalizeComparableText(prev.text) === localNorm &&
          Math.abs(prev.at - local.at) <= 5_000,
      );
      if (nearDupIdx >= 0) {
        const prev = dedupedLocals[nearDupIdx];
        dedupedLocals[nearDupIdx] = {
          ...prev,
          ...local,
          at: Math.max(prev.at, local.at),
          text: local.text.length >= prev.text.length ? local.text : prev.text,
          sessionId: local.sessionId ?? prev.sessionId,
          image: local.image ?? prev.image,
          hydrated: prev.hydrated === false || local.hydrated === false ? false : true,
        };
      } else {
        dedupedLocals.push(local);
      }
    }
  }

  const settled = sortMessagesChronologically([...cloudList, ...dedupedLocals]);
  if (!pendingLocals.length) return settled;

  // 正在进行的流式消息按去重 id 保留在末尾，且时间不落后于已定型历史
  const seenPending = new Set<string>();
  const tail: T[] = [];
  let floorAt = settled.length ? settled[settled.length - 1].at : 0;
  for (const p of pendingLocals) {
    if (seenPending.has(p.id)) continue;
    seenPending.add(p.id);
    const adjustedAt = floorAt > 0 && p.at <= floorAt ? floorAt + 1 : p.at;
    floorAt = adjustedAt;
    tail.push(adjustedAt === p.at ? p : { ...p, at: adjustedAt });
  }
  return [...settled, ...tail];
}

/**
 * 在已有时间线条目中查找与候选消息对应的近邻副本（用于避免本地日志、键值缓存与云端历史重复渲染，
 * 并允许完整正文替换中途截断的半句）。
 */
export function findMatchingTimelineEntry(
  entries: readonly SessionLogEntry[],
  candidate: Pick<SessionLogEntry, 'role' | 'text' | 'at'>,
  dedupeWindowMs = 120_000,
): number {
  const norm = normalizeComparableText(candidate.text);
  if (!norm) return -1;
  let bestIdx = -1;
  let bestDelta = Number.POSITIVE_INFINITY;
  for (let i = 0; i < entries.length; i += 1) {
    const entry = entries[i];
    if (entry.role !== candidate.role) continue;
    const delta = Math.abs(entry.at - candidate.at);
    if (delta > dedupeWindowMs) continue;
    const entryNorm = normalizeComparableText(entry.text);
    const isMatch =
      entryNorm === norm ||
      (candidate.role === 'assistant' &&
        norm.length >= 2 &&
        entryNorm.length >= 2 &&
        (entryNorm.startsWith(norm) || norm.startsWith(entryNorm)));
    if (isMatch && delta < bestDelta) {
      bestDelta = delta;
      bestIdx = i;
    }
  }
  return bestIdx;
}

/**
 * 合并 RINE 时间线的会话条目与 store 消息：
 * 确保最新一条已完成（含刚收到未及落盘、或从缓存/云端恢复）的 AI 回复一定出现在时间线末尾，
 * 同时避免与本机日志/服务端历史重复显示。
 */
export function mergeTimelineEntries(
  logEntries: readonly SessionLogEntry[],
  storeMessages: readonly ChronologicalMessage[],
  opts: {
    sessionId?: string;
    minStoreAt?: number;
    dedupeWindowMs?: number;
  } = {},
): SessionLogEntry[] {
  const dedupeWindowMs = opts.dedupeWindowMs ?? 120_000;
  const base: SessionLogEntry[] = [];
  const seenBase = new Set<string>();

  for (const e of logEntries) {
    const norm = normalizeComparableText(e.text);
    if (!norm && !e.image) continue;
    const key = `${e.role}|${e.at}|${norm}|${e.image ? '1' : '0'}`;
    if (seenBase.has(key)) continue;
    seenBase.add(key);
    base.push(e);
  }

  const matchedBaseIndexes = new Set<number>();
  const extras: SessionLogEntry[] = [];

  for (const m of storeMessages) {
    if (m.pending) continue;
    const norm = normalizeComparableText(m.text);
    if (!norm && !m.image) continue;
    if (opts.sessionId && m.sessionId && m.sessionId !== opts.sessionId) continue;
    if (opts.minStoreAt !== undefined && m.at < opts.minStoreAt) continue;

    let bestMatchIdx = -1;
    let bestDelta = Number.POSITIVE_INFINITY;
    if (norm) {
      for (let i = 0; i < base.length; i += 1) {
        if (matchedBaseIndexes.has(i)) continue;
        const entry = base[i];
        if (entry.role !== m.role) continue;
        const delta = Math.abs(entry.at - m.at);
        if (delta > dedupeWindowMs) continue;
        const entryNorm = normalizeComparableText(entry.text);
        const isMatch =
          entryNorm === norm ||
          (m.role === 'assistant' &&
            norm.length >= 2 &&
            entryNorm.length >= 2 &&
            (entryNorm.startsWith(norm) || norm.startsWith(entryNorm)));
        if (isMatch && delta < bestDelta) {
          bestDelta = delta;
          bestMatchIdx = i;
        }
      }
    }

    if (bestMatchIdx >= 0) {
      matchedBaseIndexes.add(bestMatchIdx);
      const existing = base[bestMatchIdx];
      if (m.text.length > existing.text.length || (m.image && !existing.image)) {
        base[bestMatchIdx] = {
          ...existing,
          text: m.text.length >= existing.text.length ? m.text : existing.text,
          ...(m.image || existing.image ? { image: m.image || existing.image } : {}),
        };
      }
      continue;
    }

    extras.push({
      at: m.at,
      role: m.role,
      text: m.text,
      ...(m.image ? { image: m.image } : {}),
      ...(opts.sessionId || m.sessionId ? { sessionId: opts.sessionId || m.sessionId } : {}),
    });
  }

  return [...base, ...extras]
    .map((item, idx) => ({ item, idx }))
    .sort((a, b) => (a.item.at !== b.item.at ? a.item.at - b.item.at : a.idx - b.idx))
    .map((entry) => entry.item);
}
