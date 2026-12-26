/**
 * 本机聊天历史（按 用户 + 角色 分桶）。
 *
 * 为什么要这一份，而不是只靠 `memory/sessionLog`：
 *  - sessionLog 是**全局连续时间线**（按月 JSONL，供 search_sessions 检索），
 *    没有「某个角色的最近 200 条」这个视图；
 *  - 喂模型需要的是**有序、可截断、按预算挑选**的少量消息，
 *    而且要跨会话——服务端每次 hello 只给新 session，不记得上一次对话。
 *
 * 所以这里用键值存储存一份轻量镜像：`am:chat:history:v1:{userId}:{agentId}`，
 * 最多 200 条，只存 role / text / at / sessionId。图片 dataURL 不落盘
 * （一条 12MP 图就能把配额撑爆，而且它对文本上下文没有价值）。
 *
 * 展示用全量（时间线），喂模型只用预算内的最近若干条 —— 见 buildHistoryContext。
 */
import { getStorageJson, setStorageJson } from '@/app/platform/storage';

export interface LocalTurn {
  role: 'user' | 'assistant';
  text: string;
  /** 毫秒时间戳 */
  at: number;
  /** 产生这条消息的服务端会话；跨角色/重连后用来判断「是不是当前这轮」 */
  sessionId?: string;
}

export const HISTORY_LIMIT = 200;
/** 单条落盘正文上限：与 sessionLog 的 MAX_TEXT 同口径 */
export const MAX_TURN_CHARS = 2000;

const KEY_PREFIX = 'am:chat:history:v1';

export function historyKey(userId: string, agentId: string): string {
  // 分隔符用 ':'，两个 id 任一为空时落到 'default' 桶，避免写出 `::` 这种看不出含义的键
  return `${KEY_PREFIX}:${userId || 'anonymous'}:${agentId || 'default'}`;
}

function isTurn(v: unknown): v is LocalTurn {
  if (!v || typeof v !== 'object') return false;
  const t = v as Record<string, unknown>;
  return (t.role === 'user' || t.role === 'assistant')
    && typeof t.text === 'string'
    && typeof t.at === 'number'
    && Number.isFinite(t.at);
}

/** 读盘内容不可信（旧版本、手工改过、写到一半），一律走清洗 */
export function sanitizeTurns(raw: unknown): LocalTurn[] {
  if (!Array.isArray(raw)) return [];
  const out: LocalTurn[] = [];
  for (const item of raw) {
    if (!isTurn(item)) continue;
    const text = item.text.trim();
    if (!text) continue;
    out.push({
      role: item.role,
      text: text.slice(0, MAX_TURN_CHARS),
      at: item.at,
      ...(typeof item.sessionId === 'string' && item.sessionId ? { sessionId: item.sessionId } : {}),
    });
  }
  return out.sort((a, b) => a.at - b.at).slice(-HISTORY_LIMIT);
}

export function loadHistory(userId: string, agentId: string): LocalTurn[] {
  return sanitizeTurns(getStorageJson<unknown>(historyKey(userId, agentId), []));
}

/**
 * 追加一条并落盘，返回更新后的列表。
 *
 * 同一条消息可能被写两次（上屏时一次、服务端 STT 回显再对账一次），
 * 用 `at + role + text` 去重；attention 顺序保持一致，重复不改变时间线。
 */
export function appendHistory(userId: string, agentId: string, turn: LocalTurn): LocalTurn[] {
  const text = turn.text.trim();
  if (!text) return loadHistory(userId, agentId);
  const next = loadHistory(userId, agentId);
  const at = Number.isFinite(turn.at) ? turn.at : Date.now();
  const dup = next.some((t) => t.at === at && t.role === turn.role && t.text === text.slice(0, MAX_TURN_CHARS));
  if (!dup) {
    next.push({
      role: turn.role,
      text: text.slice(0, MAX_TURN_CHARS),
      at,
      ...(turn.sessionId ? { sessionId: turn.sessionId } : {}),
    });
  }
  const trimmed = next.slice(-HISTORY_LIMIT);
  setStorageJson(historyKey(userId, agentId), trimmed);
  return trimmed;
}

/** 切回历史会话后重新生成，最新的本机回答可能属于另一个会话。 */
export function dropLastAssistant(userId: string, agentId: string, sessionId?: string): LocalTurn[] {
  const list = loadHistory(userId, agentId);
  for (let i = list.length - 1; i >= 0; i--) {
    if (sessionId !== undefined && (list[i].sessionId ?? '') !== sessionId) continue;
    if (list[i].role === 'assistant') {
      list.splice(i, 1);
      break;
    }
  }
  setStorageJson(historyKey(userId, agentId), list);
  return list;
}

export function clearHistory(userId: string, agentId: string): void {
  setStorageJson(historyKey(userId, agentId), []);
}

// ---------------------------------------------------------------- token 预算

/**
 * 上下文窗口按 128k 记（服务端 `context_max_tokens` 的默认档）。
 * 前端拿不到服务端配置，也不该为了一个数字多跑一次请求 —— 取保守值。
 */
export const CONTEXT_WINDOW_TOKENS = 128 * 1024;
/** 历史最多占窗口的一半，剩下留给 system prompt、本轮消息与工具定义 */
export const HISTORY_BUDGET_RATIO = 0.5;
export const DEFAULT_HISTORY_BUDGET = Math.min(
  Math.floor(CONTEXT_WINDOW_TOKENS * HISTORY_BUDGET_RATIO),
  65_536,
);
/** 网络层硬顶：单次请求的历史正文不超过 2 MB */
export const MAX_HISTORY_BYTES = 2 * 1024 * 1024;
/** 单条消息最多占预算的一半，防止一句超长粘贴把其它所有历史挤掉 */
export const MAX_TURN_BUDGET_RATIO = 0.5;

/** 全角/宽字符：CJK、假名、谚文、全角标点 */
function isWide(code: number): boolean {
  return (
    (code >= 0x1100 && code <= 0x115f)
    || (code >= 0x2e80 && code <= 0x303e)
    || (code >= 0x3041 && code <= 0x33ff)
    || (code >= 0x3400 && code <= 0x4dbf)
    || (code >= 0x4e00 && code <= 0x9fff)
    || (code >= 0xa000 && code <= 0xa4cf)
    || (code >= 0xac00 && code <= 0xd7a3)
    || (code >= 0xf900 && code <= 0xfaff)
    || (code >= 0xfe30 && code <= 0xfe4f)
    || (code >= 0xff00 && code <= 0xff60)
    || (code >= 0xffe0 && code <= 0xffe6)
    || (code >= 0x20000 && code <= 0x3fffd)
  );
}

/**
 * 粗略 token 估算，口径尽量贴近服务端 `internal/util/context_tokens.go`：
 * 中文（宽字符）≈ 0.7 token/字，ASCII ≈ 4 字符/token，向上取整。
 *
 * 只用于「挑多少条历史」的预算判断，不用于计费，误差几个 token 无所谓；
 * 宁可高估，超了也只是少带一条旧消息。
 */
export function estimateTokens(text: string): number {
  if (!text) return 0;
  let wide = 0;
  let narrow = 0;
  for (const ch of text) {
    const code = ch.codePointAt(0) ?? 0;
    if (isWide(code)) wide += 1;
    else narrow += 1;
  }
  return Math.ceil(wide * 0.7 + narrow / 4);
}

/** 保留开头、丢弃尾部；开头通常是问题/结论，尾部多是重复铺陈 */
export function truncateToTokens(text: string, maxTokens: number, marker = '…（超长已截断）'): string {
  if (maxTokens <= 0) return '';
  if (estimateTokens(text) <= maxTokens) return text;
  let out = '';
  let tokens = 0;
  const suffix = estimateTokens(marker);
  const room = Math.max(0, maxTokens - suffix);
  for (const ch of text) {
    const cost = isWide(ch.codePointAt(0) ?? 0) ? 0.7 : 0.25;
    if (tokens + cost > room) break;
    tokens += cost;
    out += ch;
  }
  return out ? `${out}${marker}` : '';
}

function byteLength(text: string): number {
  return new TextEncoder().encode(text).length;
}

export interface HistoryContextOptions {
  /** token 预算，默认 DEFAULT_HISTORY_BUDGET，可用配置覆盖 */
  budgetTokens?: number;
  /** 字节硬顶，默认 2 MB */
  maxBytes?: number;
  /** 不参与上下文的会话（当前 session 服务端已有，重复注入等于翻倍计费） */
  excludeSessionId?: string;
}

export interface HistoryContextResult {
  /** 按时间正序、已按预算裁剪的条目 */
  turns: LocalTurn[];
  /** 直接拼进 system prompt 的正文；没有可用历史时为空串 */
  text: string;
  tokens: number;
  bytes: number;
  /** 因预算/字节上限被丢掉的最旧条数 */
  droppedTurns: number;
  /** 被单条上限截断的条数 */
  truncatedTurns: number;
}

const HEADER = '以下是你们此前聊过的内容（由旧到新，仅作参考，不要复述）：';

/**
 * 从最新往前累加，直到预算或字节数放不下为止 —— 不按「轮数」硬截。
 *
 * 轮数是个粗暴代理：一轮 20 字和一轮 2000 字对模型的负担差两个数量级，
 * 固定 10 轮会在长消息场景直接超窗，在短消息场景又浪费大量可用上下文。
 * 按 token 预算挑，才能既吃满窗口又保证不超。
 */
export function buildHistoryContext(
  turns: LocalTurn[],
  options: HistoryContextOptions = {},
): HistoryContextResult {
  const budget = Math.max(1, Math.floor(options.budgetTokens ?? DEFAULT_HISTORY_BUDGET));
  const maxBytes = Math.max(1, Math.floor(options.maxBytes ?? MAX_HISTORY_BYTES));
  const perTurnCap = Math.max(1, Math.floor(budget * MAX_TURN_BUDGET_RATIO));
  const pool = sanitizeTurns(
    options.excludeSessionId
      ? turns.filter((t) => t.sessionId !== options.excludeSessionId)
      : turns,
  );

  let tokens = estimateTokens(HEADER);
  let bytes = byteLength(`${HEADER}\n`);
  const picked: LocalTurn[] = [];
  let truncatedTurns = 0;

  for (let i = pool.length - 1; i >= 0; i--) {
    const turn = pool[i];
    let text = turn.text;
    if (estimateTokens(text) > perTurnCap) {
      text = truncateToTokens(text, perTurnCap);
      truncatedTurns += 1;
      if (!text) {
        continue;
      }
    }
    const line = `${turn.role === 'user' ? '用户' : '她'}：${text}`;
    const lineTokens = estimateTokens(line) + 1; // 换行
    const lineBytes = byteLength(`${line}\n`);
    if (tokens + lineTokens > budget || bytes + lineBytes > maxBytes) break;
    tokens += lineTokens;
    bytes += lineBytes;
    picked.push({ ...turn, text });
  }

  picked.reverse();
  const text = picked.length ? `${HEADER}\n${picked.map((t) => `${t.role === 'user' ? '用户' : '她'}：${t.text}`).join('\n')}` : '';
  return {
    turns: picked,
    text,
    tokens: picked.length ? tokens : 0,
    bytes: picked.length ? bytes : 0,
    droppedTurns: pool.length - picked.length,
    truncatedTurns,
  };
}
