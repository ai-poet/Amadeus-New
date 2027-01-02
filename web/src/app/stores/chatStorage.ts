import { getStorage, getStorageJson, setStorageJson } from '@/app/platform/storage';
import { parseHistoryTimestamp, parseServerId } from '@/app/services/chat/chatHistory';
import { loadHistory } from '@/app/services/chat/localHistory';
import { useAmAuthStore } from '@/app/stores/auth';

export interface SendOptions {
  suppressTts?: boolean;
  screenLook?: boolean;
}

export interface ChatMessage {
  id: string;
  serverId?: number;
  role: 'user' | 'assistant';
  text: string;
  at: number;
  /** 归属会话（用于区分当前会话与跨会话恢复） */
  sessionId?: string;
  /** 用户附图（dataURL 或 http URL），仅内存展示 */
  image?: string;
  /** 单帧点评只在当前界面显示，禁止进入历史、记忆或下一轮。 */
  screenLook?: boolean;
  /** 流式拼接中 */
  pending?: boolean;
  /** 通话分句可能把敏感内容切开，只在完整回复检查后才允许进入历史。 */
  callDraft?: boolean;
  /** 来自本地缓存或历史恢复（非当前实时流式输出） */
  hydrated?: boolean;
}

export const LAST_SESSION_KEY = 'lastSessionId';
/** 消息列表上限：长会话不设限会让内存和渲染线性膨胀 */
export const MAX_MESSAGES = 300;
/** 持久化到键值缓存的消息条数与单条文本上限：保证冷启动秒开且不撑爆存储 */
export const MAX_PERSISTED_MESSAGES = 100;
export const MAX_PERSISTED_TEXT = 2000;
/** 补拉云端历史时最多拉取的近期会话数 */
export const CLOUD_SYNC_SESSIONS = 5;

const CHAT_STORAGE_PREFIX = 'chat:';
const CHAT_CLEARED_PREFIX = 'chatClearedAt:';

function currentUserScope(): string {
  return String(useAmAuthStore().userId ?? '').trim() || 'anonymous';
}

export const chatStorageKey = (agentId: string): string =>
  `${CHAT_STORAGE_PREFIX}${currentUserScope()}:${agentId}`;

export const chatClearedKey = (agentId: string): string =>
  `${CHAT_CLEARED_PREFIX}${currentUserScope()}:${agentId}`;

export function restoreSessionId(agentId: string): string {
  const last = getStorageJson<{ agentId: string; sessionId: string } | null>(LAST_SESSION_KEY, null);
  return last?.agentId === agentId && typeof last.sessionId === 'string' ? last.sessionId : '';
}

/**
 * 从键值缓存（含旧版 localHistory 回退）同步读取指定角色的已持久化消息。
 */
export function loadPersistedChatMessages(
  agentId: string,
  savedSessionId: string,
  nextId: (prefix: string) => string,
): ChatMessage[] {
  const clearedAt = Number(getStorage(chatClearedKey(agentId)) ?? 0);
  const raw = getStorage(chatStorageKey(agentId));
  let restored: ChatMessage[] = [];
  if (raw) {
    try {
      const parsed = JSON.parse(raw) as unknown;
      const envelopeSessionId =
        parsed && typeof parsed === 'object' && !Array.isArray(parsed) && typeof (parsed as { sessionId?: unknown }).sessionId === 'string'
          ? (parsed as { sessionId: string }).sessionId
          : '';
      const list = Array.isArray(parsed)
        ? parsed
        : parsed && typeof parsed === 'object' && Array.isArray((parsed as { messages?: unknown }).messages)
          ? (parsed as { messages: unknown[] }).messages
          : null;
      if (list) {
        for (const item of list) {
          if (!item || typeof item !== 'object') continue;
          const rec = item as Partial<ChatMessage>;
          if (rec.role !== 'user' && rec.role !== 'assistant') continue;
          const text = typeof rec.text === 'string' ? rec.text : '';
          if (!text.trim()) continue;
          const at = parseHistoryTimestamp(rec.at, 0);
          if (clearedAt > 0 && at <= clearedAt) continue;
          const itemSessionId =
            (typeof rec.sessionId === 'string' && rec.sessionId) || envelopeSessionId;
          restored.push({
            id:
              typeof rec.id === 'string' && rec.id
                ? rec.id
                : nextId(rec.role === 'user' ? 'u' : 'a'),
            serverId: parseServerId(rec.serverId),
            role: rec.role,
            text,
            at,
            ...(itemSessionId ? { sessionId: itemSessionId } : {}),
            // 持久化快照一律按已完成历史恢复，避免上次中途关页卡在 pending 态
            pending: false,
            hydrated: true,
          });
        }
      }
    } catch {
      restored = [];
    }
  }

  // 升级兼容：尚未写过 chat:* 快照时，回退读取同账号/角色的 localHistory 同步恢复最近消息
  if (!restored.length && raw === null) {
    const localTurns = loadHistory(useAmAuthStore().userId, agentId);
    const scoped = savedSessionId
      ? localTurns.filter((t) => t.sessionId === savedSessionId)
      : localTurns;
    const picked = (scoped.length ? scoped : localTurns).slice(-MAX_PERSISTED_MESSAGES);
    for (let i = 0; i < picked.length; i += 1) {
      const turn = picked[i];
      if (!turn.text.trim()) continue;
      if (clearedAt > 0 && turn.at <= clearedAt) continue;
      restored.push({
        id: `local-${turn.role}-${turn.at}-${i}`,
        role: turn.role,
        text: turn.text,
        at: parseHistoryTimestamp(turn.at, 0),
        ...(turn.sessionId ? { sessionId: turn.sessionId } : {}),
        pending: false,
        hydrated: true,
      });
    }
  }

  return restored;
}

/** 将有正文的消息快照写入键值缓存（Preferences / localStorage）。 */
export function persistChatMessages(
  agentId: string,
  sessionId: string,
  messages: ChatMessage[],
): void {
  const snapshot = messages
    .filter((m) => !m.screenLook && !m.callDraft && Boolean(m.text.trim()))
    .slice(-MAX_PERSISTED_MESSAGES)
    .map((m) => ({
      id: m.id,
      ...(m.serverId !== undefined ? { serverId: m.serverId } : {}),
      role: m.role,
      text: m.text.slice(0, MAX_PERSISTED_TEXT),
      at: m.at,
      ...(m.sessionId ? { sessionId: m.sessionId } : {}),
    }));
  void setStorageJson(chatStorageKey(agentId), {
    ...(sessionId ? { sessionId } : {}),
    messages: snapshot,
  });
}
