import { parseServerTime } from '@/app/platform/format';
import type { SessionLogEntry } from '../memory/sessionLog';

export interface HistoryMessage {
  id: string;
  role: 'user' | 'assistant';
  text: string;
  at: number;
  image?: string;
}

export function parseHistoryImage(extra: string | null | undefined): string | null {
  if (!extra) return null;
  let data: { imageUrl?: unknown; thumbnailUrl?: unknown } | null;
  try {
    data = JSON.parse(extra);
  } catch {
    // 旧会话的扩展字段未必是 JSON，仍需保留正文。
    return null;
  }
  for (const url of [data?.imageUrl, data?.thumbnailUrl]) {
    if (typeof url !== 'string' || !/^https?:\/\//i.test(url)) continue;
    try {
      if (new URL(url).hostname) return url;
    } catch {
      // 原图地址损坏时仍有机会展示缩略图。
      continue;
    }
  }
  return null;
}

export function toHistoryMessages(items: Array<{
  createdAt?: string | null;
  chatType?: number;
  content?: string | null;
  extra?: string | null;
}>): HistoryMessage[] {
  return items.map((item, i) => {
    // 云端无时区日期串按 UTC 解析为本地 epoch（DEEP-01），与本机 Date.now() 对齐，避免重载后重复显示。
    const parsed = parseServerTime(item.createdAt);
    const at = parsed ? parsed.getTime() : Date.parse(item.createdAt?.replace(' ', 'T') ?? '');
    const image = parseHistoryImage(item.extra);
    return {
      id: `msg-${i}`,
      role: item.chatType === 1 ? 'user' : 'assistant',
      text: item.content ?? '',
      at: Number.isFinite(at) ? at : 0,
      ...(image && { image }),
    };
  });
}

/** 舞台发图后马上进时间线时，异步落库可能还没完成。用同一毫秒的内存原图替换日志摘要。 */
export function restoreSessionImages(
  entries: SessionLogEntry[],
  messages: SessionLogEntry[],
  beforeAt = Infinity,
): SessionLogEntry[] {
  const oldest = entries[0]?.at ?? 0;
  const images = new Map(messages
    .filter((m) => m.image && m.role === 'user' && m.at >= oldest && m.at < beforeAt)
    .map((m) => [m.at, m]));
  const result = entries.map((entry) => {
    const image = images.get(entry.at);
    if (!image || entry.role !== 'user') return entry;
    images.delete(entry.at);
    return { ...entry, text: image.text, image: image.image };
  });
  return [...result, ...images.values()].sort((a, b) => a.at - b.at);
}

/** 两种历史来源共用一套在场消息标识，避免把日志里的旧会话号混进 store。 */
export function toSessionMessages(entries: SessionLogEntry[]): HistoryMessage[] {
  return entries.map(({ role, text, at, image }, i) => ({
    id: `h-${i}`, role, text, at, ...(image && { image }),
  }));
}

/** 流式回答另有输入气泡，完成前不能同时出现在时间线上。 */
export function toSessionEntries(
  messages: (HistoryMessage & { pending?: boolean })[],
  sessionId: string,
): SessionLogEntry[] {
  return messages.filter((m) => !m.pending).map(({ role, text, at, image }) => ({
    sessionId, role, text, at, ...(image && { image }),
  }));
}
