import { ref } from 'vue';
import { contactProfile } from '@/app/platform/quoteProjection';
import { diffCalendarDays } from '@/app/services/anniversary/anniversary';
import { validActivities, validDay } from '@/app/services/diary/activities';
import { loadHiddenTimelineIds } from './timelineVisibility';
import { getPrefs } from '@/app/platform/prefs';
import { maskSensitive } from '@/app/services/memory/recallSources';
import { describeDiarySourceActivity, isLegacyDiary, loadDeletedDiaryDays, type DailyDiaryEntry } from '@/app/services/diary/dailyDiary';
import type { PromiseItem } from '@/app/services/notebook/promiseBook';
import { localDay, type Activity } from '@/app/stores/companion';
import { isSensitiveClipboardText } from '@/app/views/chat/stageClipboardDrop';

/**
 * 记忆回扣模块 `memoryCallback`（纯本地、零网络、零模型调用、绝不编造记忆）。
 *
 * 规则：
 * - 严格从真实历史日记、陪伴活动或已确认承诺中，挑选发生在 1–3 天前（按本地日历日）的真实条目；
 * - 必须携带 `sourceId` 与可核对的来源类型/日期/摘要，不暴露原始存储键或文件路径；
 * - 无真实合格来源时返回 null，绝不瞎编；
 * - 同来源去重（最近使用队列 + 7 天去重），已读/关闭后永不复活并进入冷却（默认 3 天）；
 * - 按账号/角色 profile 隔离；存储损坏时安全阻断，绝不生成假内容或复活已关闭条目。
 */

export type MemoryCallbackSourceType = 'diary' | 'activity' | 'promise';

export const MEMORY_CALLBACK_MIN_DAYS = 1;
export const MEMORY_CALLBACK_MAX_DAYS = 3;
export const DEFAULT_SOURCE_DEDUP_DAYS = 7;
export const DEFAULT_CALLBACK_COOLDOWN_DAYS = 3;

const STORAGE_PREFIX = 'amadeus.memorycallback.v1.';
const MAX_RECENT_SOURCES = 60;

export const memoryCallbackRevision = ref(0);

export interface MemoryCallbackItem {
  readonly id: string;
  readonly sourceId: string;
  readonly sourceType: MemoryCallbackSourceType;
  readonly sourceDay: string;
  readonly daysAgo: number;
  readonly sourceLabel: string;
  readonly sourceSummary: string;
  readonly text: string;
}

export interface MemoryCallbackRecentEntry {
  sourceId: string;
  day: string;
  at: number;
}

export interface MemoryCallbackStoreState {
  version: 1;
  recentSources: MemoryCallbackRecentEntry[];
  dismissedIds: string[];
  lastAckDay: string;
  lastAckAt: number;
  blocked?: boolean;
}

export interface MemoryCallbackStorageOptions {
  profile?: string;
  storage?: Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> | null;
}

export interface SelectMemoryCallbackInput extends MemoryCallbackStorageOptions {
  diaries?: readonly DailyDiaryEntry[];
  activities?: readonly Activity[];
  promises?: readonly PromiseItem[];
  now?: Date | number;
  localDayOverride?: string;
  /** 已读/关闭后的全局冷却天数（默认 3 天） */
  cooldownDays?: number;
  /** 同一来源去重窗口天数（默认 7 天） */
  sourceDedupDays?: number;
  /** 可选隐藏 ID 集合（兼容回忆册隐藏记录） */
  hiddenIds?: ReadonlySet<string>;
}

function resolveProfile(profile?: string): string {
  const p = (profile ?? contactProfile() ?? '').trim();
  return p;
}

function storageKey(profile?: string): string {
  return `${STORAGE_PREFIX}${resolveProfile(profile)}`;
}

function getStore(opts?: MemoryCallbackStorageOptions): Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> | null {
  if (!resolveProfile(opts?.profile)) return null;
  if (opts?.storage !== undefined) return opts.storage;
  try {
    return globalThis.localStorage ?? null;
  } catch {
    return null;
  }
}

function emptyState(): MemoryCallbackStoreState {
  return {
    version: 1,
    recentSources: [],
    dismissedIds: [],
    lastAckDay: '',
    lastAckAt: 0,
  };
}

function blockedState(): MemoryCallbackStoreState {
  return {
    ...emptyState(),
    blocked: true,
  };
}

function validSourceId(id: unknown): id is string {
  return typeof id === 'string' && (id.startsWith('diary:')
    ? validDay(id.slice('diary:'.length))
    : /^(activity|promise):[A-Za-z0-9_-]{1,128}$/.test(id));
}

/** 读取回扣持久化状态；若存储损坏则返回 blocked 态，绝不生成假内容或复活已关闭记录 */
export function loadMemoryCallbackState(opts?: MemoryCallbackStorageOptions): MemoryCallbackStoreState {
  const store = getStore(opts);
  if (!store) return blockedState();
  try {
    const raw = store.getItem(storageKey(opts?.profile));
    if (raw === null) return emptyState();
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return blockedState();
    const o = parsed as Record<string, unknown>;
    if (o.blocked || o.version !== 1 || !Array.isArray(o.recentSources) || !Array.isArray(o.dismissedIds)) {
      return blockedState();
    }
    const recentSources: MemoryCallbackRecentEntry[] = [];
    for (const item of o.recentSources) {
      if (!item || typeof item !== 'object') return blockedState();
      const r = item as Record<string, unknown>;
      if (
        !validSourceId(r.sourceId) ||
        typeof r.day !== 'string' ||
        !validDay(r.day) ||
        typeof r.at !== 'number' ||
        !Number.isSafeInteger(r.at) || r.at <= 0
      ) {
        return blockedState();
      }
      recentSources.push({ sourceId: r.sourceId.trim(), day: r.day, at: r.at });
    }
    const dismissedIds: string[] = [];
    for (const id of o.dismissedIds) {
      if (!validSourceId(id)) return blockedState();
      dismissedIds.push(id.trim());
    }
    const lastAckDay = typeof o.lastAckDay === 'string' && (o.lastAckDay === '' || validDay(o.lastAckDay))
      ? o.lastAckDay
      : null;
    if (lastAckDay === null) return blockedState();
    const lastAckAt = o.lastAckAt;
    if (typeof lastAckAt !== 'number' || !Number.isSafeInteger(lastAckAt) || lastAckAt < 0 ||
        Boolean(lastAckDay) !== Boolean(lastAckAt) || Boolean(lastAckDay) !== Boolean(dismissedIds.length)) {
      return blockedState();
    }
    return {
      version: 1,
      recentSources: recentSources.slice(-MAX_RECENT_SOURCES),
      dismissedIds: Array.from(new Set(dismissedIds)),
      lastAckDay,
      lastAckAt,
    };
  } catch {
    return blockedState();
  }
}

function saveState(state: MemoryCallbackStoreState, opts?: MemoryCallbackStorageOptions): boolean {
  if (state.blocked) return false;
  const store = getStore(opts);
  if (!store) return false;
  try {
    store.setItem(storageKey(opts?.profile), JSON.stringify(state));
    memoryCallbackRevision.value += 1;
    return true;
  } catch {
    return false;
  }
}

function daysAgoLabel(daysAgo: number): string {
  if (daysAgo === 1) return '昨天';
  if (daysAgo === 2) return '前天';
  return `${daysAgo} 天前`;
}

export function sanitizeSummary(raw: unknown, ids: readonly string[] = []): string {
  if (typeof raw !== 'string' || isSensitiveClipboardText(raw) || maskSensitive(raw).masked) return '';
  const text = raw.normalize('NFKC').replace(/[\p{Cf}\p{Cc}]/gu, '');
  if (/amadeus\.[\w.-]+\.v\d|(?:activity|promise|diary):[\w-]+|[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}|[\\/]/i.test(text) ||
      ids.some(id => id.length >= 4 ? text.includes(id) : text.match(/[\w-]+/g)?.includes(id))) return '';
  return raw.replace(/[\r\n\t]+/g, ' ').replace(/\s+/g, ' ').trim().slice(0, 48);
}

interface Candidate {
  priority: number;
  sourceId: string;
  sourceType: MemoryCallbackSourceType;
  sourceDay: string;
  daysAgo: number;
  at: number;
  sourceLabel: string;
  sourceSummary: string;
  text: string;
}

/**
 * 纯逻辑挑选一条发生在 1–3 天前的「她想起了…」记忆回扣。
 * - 没有任何真实合格来源时返回 null；
 * - 冷却中、已关闭、或已去重的来源均不返回。
 */
export function selectMemoryCallback(input: SelectMemoryCallbackInput): MemoryCallbackItem | null {
  const prefs = getPrefs();
  if (!prefs.memoryCallback) return null;
  const state = loadMemoryCallbackState(input);
  if (state.blocked) return null;

  const nowDate =
    input.now instanceof Date
      ? input.now
      : typeof input.now === 'number' && Number.isFinite(input.now)
        ? new Date(input.now)
        : new Date();
  const nowMs = nowDate.getTime();
  const today = input.localDayOverride?.trim() || localDay(nowDate);
  if (!validDay(today) || !Number.isFinite(nowMs) || nowMs <= 0) return null;

  const cooldownDays = Math.max(0, input.cooldownDays ?? DEFAULT_CALLBACK_COOLDOWN_DAYS);
  const sourceDedupDays = Math.max(1, input.sourceDedupDays ?? DEFAULT_SOURCE_DEDUP_DAYS);

  // 已读/关闭冷却期内不再重复打扰
  if (cooldownDays > 0 && state.lastAckDay) {
    const sinceAck = diffCalendarDays(state.lastAckDay, today);
    if (sinceAck !== null && sinceAck < cooldownDays) {
      return null;
    }
  }

  const dismissed = new Set(state.dismissedIds);
  const hidden = loadHiddenTimelineIds(input.profile);
  for (const id of input.hiddenIds ?? []) hidden.add(id);
  const excluded = loadDeletedDiaryDays(input);
  if (hidden.has('*') || excluded.has('blocked')) return null;
  // 同日活动不能成为已移除日记的替身。尚未保存的 excluded 标记同样生效。
  for (const d of input.diaries ?? []) if (d?.excluded) excluded.add(d.day);
  const blockedDay = (day: string) => excluded.has(day) || hidden.has('diary:' + day);

  const isSourceCooling = (sourceId: string): boolean => {
    if (dismissed.has(sourceId)) return true;
    for (const rec of state.recentSources) {
      if (rec.sourceId !== sourceId) continue;
      const gap = diffCalendarDays(rec.day, today);
      // 同一天重复渲染允许继续显示；回拨时或之前的去重窗口内不重放
      if (gap !== null && gap !== 0 && gap <= sourceDedupDays) {
        return true;
      }
    }
    return false;
  };

  const candidates: Candidate[] = [];
  const validActs = validActivities(input.activities ?? []).filter(a => a.at <= nowMs);
  const activityById = new Map(validActs.map(a => [a.id, a]));

  // 1. 真实承诺（1–3 天前记下或完成，且非敏感内容）
  for (const p of input.promises ?? []) {
    if (!p || typeof p.id !== 'string' || !p.id.trim() || p.id !== p.id.trim() || p.id.length > 128 ||
        (p.source !== 'manual' && p.source !== 'chat') || (p.kind !== 'herTask' && p.kind !== 'userPromise') ||
        p.confirmation !== 'confirmed' || typeof p.done !== 'boolean' || (!p.done && p.doneAt != null) ||
        !Number.isSafeInteger(p.createdAt) || p.createdAt <= 0 || p.createdAt > nowMs) continue;
    const refTs = p.done ? p.doneAt : p.createdAt;
    if (refTs == null || !Number.isSafeInteger(refTs) || refTs < p.createdAt || refTs > nowMs) continue;
    const sourceDay = localDay(new Date(refTs));
    const daysAgo = diffCalendarDays(sourceDay, today);
    if (daysAgo === null || daysAgo < MEMORY_CALLBACK_MIN_DAYS || daysAgo > MEMORY_CALLBACK_MAX_DAYS) continue;
    const sourceId = `promise:${p.id}`;
    if (!validSourceId(sourceId) || hidden.has(sourceId) || isSourceCooling(sourceId)) continue;
    const title = sanitizeSummary(p.text, [p.id]);
    if (!title) continue;
    // 聊天确认的待办只提示时间和类型，不将聊天原句带到别的界面。
    const date = new Date(refTs);
    const time = [date.getHours(), date.getMinutes()].map(n => String(n).padStart(2, '0')).join(':');
    const summary = p.source === 'manual' ? title : `${time} 的${p.kind === 'herTask' ? '待办' : '承诺'}`;
    const when = daysAgoLabel(daysAgo);
    const text = p.done
      ? `她想起了${when}在小本本里标为完成的「${summary}」。`
      : `她想起了${when}记在小本本里的「${summary}」，不用着急，有空慢慢处理就好。`;
    candidates.push({
      priority: 3,
      sourceId,
      sourceType: 'promise',
      sourceDay,
      daysAgo,
      at: refTs,
      sourceLabel: p.kind === 'herTask' ? '小本本待办' : '小本本承诺',
      sourceSummary: p.done ? `已完成：${summary}` : `待办：${summary}`,
      text,
    });
  }

  // 2. 真实历史轻日记（1–3 天前）
  for (const d of input.diaries ?? []) {
    if (!prefs.diary || !d || !validDay(d.day) || blockedDay(d.day) || d.excluded || !Array.isArray(d.lines) || !d.lines.length ||
        !d.lines.every(l => typeof l === 'string' && l.trim()) ||
        !Number.isSafeInteger(d.generatedAt) || d.generatedAt <= 0 || d.generatedAt > nowMs) continue;
    const refTs = d.editedAt ?? d.generatedAt;
    if (!Number.isSafeInteger(refTs) || refTs < d.generatedAt || refTs > nowMs) continue;
    const daysAgo = diffCalendarDays(d.day, today);
    if (daysAgo === null || daysAgo < MEMORY_CALLBACK_MIN_DAYS || daysAgo > MEMORY_CALLBACK_MAX_DAYS) continue;
    const sourceId = `diary:${d.day}`;
    if (hidden?.has(sourceId) || isSourceCooling(sourceId)) continue;
    // 有关联活动时核对同日来源，隐藏、撤销或跨日的记录不能借日记再次出现。
    const linked = d.sourceActivityIds ?? [];
    if (d.version !== undefined && d.version !== 1 && d.version !== 2) continue;
    if (!linked.length && !isLegacyDiary(d)) continue;
    if (!Array.isArray(linked) || linked.some(id => {
      if (typeof id !== 'string') return true;
      const a = activityById.get(id);
      return hidden?.has('activity:' + id) || isSourceCooling('activity:' + id) ||
        (!a || a.day !== d.day || a.at > d.generatedAt);
    })) continue;
    const summary = sanitizeSummary(d.lines[0], linked);
    if (!summary) continue;
    const when = daysAgoLabel(daysAgo);
    candidates.push({
      priority: 2,
      sourceId,
      sourceType: 'diary',
      sourceDay: d.day,
      daysAgo,
      at: refTs,
      sourceLabel: '她的轻日记',
      sourceSummary: summary,
      text: `她想起了${when}的日记，里面写着「${summary}」`,
    });
  }

  // 3. 真实历史陪伴活动（1–3 天前，排除未接来电和视频，避免冗余提示）
  for (const a of validActs) {
    if (blockedDay(a.day) || a.kind === 'missed' || a.kind === 'video') continue;
    const daysAgo = diffCalendarDays(a.day, today);
    if (daysAgo === null || daysAgo < MEMORY_CALLBACK_MIN_DAYS || daysAgo > MEMORY_CALLBACK_MAX_DAYS) continue;
    const sourceId = `activity:${a.id}`;
    if (hidden?.has(sourceId) || isSourceCooling(sourceId) || isSourceCooling('diary:' + a.day)) continue;
    const summary = describeDiarySourceActivity(a);
    const when = daysAgoLabel(daysAgo);
    candidates.push({
      priority: 1,
      sourceId,
      sourceType: 'activity',
      sourceDay: a.day,
      daysAgo,
      at: a.at,
      sourceLabel: '陪伴记录',
      sourceSummary: summary,
      text: `她想起了${when}的一条陪伴记录，「${summary}」。`,
    });
  }

  if (candidates.length === 0) return null;

  // 优先承诺 > 日记 > 活动，其次按时间由近及远，最后按 sourceId 稳定排序
  candidates.sort((a, b) => {
    if (b.priority !== a.priority) return b.priority - a.priority;
    if (a.daysAgo !== b.daysAgo) return a.daysAgo - b.daysAgo;
    if (b.at !== a.at) return b.at - a.at;
    return a.sourceId.localeCompare(b.sourceId);
  });

  const shown = state.recentSources.find(r => r.day === today);
  const picked = shown ? candidates.find(c => c.sourceId === shown.sourceId) : candidates[0];
  if (!picked) return null;
  return {
    id: `cb:${picked.sourceId}:${today}`,
    sourceId: picked.sourceId,
    sourceType: picked.sourceType,
    sourceDay: picked.sourceDay,
    daysAgo: picked.daysAgo,
    sourceLabel: picked.sourceLabel,
    sourceSummary: picked.sourceSummary,
    text: picked.text,
  };
}

/** 记录某条回扣已被展示（写入最近使用队列，跨天去重） */
export function markMemoryCallbackShown(
  sourceId: string,
  opts?: MemoryCallbackStorageOptions & { now?: Date | number; localDayOverride?: string },
): boolean {
  const id = typeof sourceId === 'string' ? sourceId.trim() : '';
  if (!validSourceId(id)) return false;
  const state = loadMemoryCallbackState(opts);
  if (state.blocked) return false;

  const nowDate =
    opts?.now instanceof Date
      ? opts.now
      : typeof opts?.now === 'number' && Number.isFinite(opts.now)
        ? new Date(opts.now)
        : new Date();
  const today = opts?.localDayOverride?.trim() || localDay(nowDate);
  if (!validDay(today) || !Number.isFinite(+nowDate) || +nowDate <= 0) return false;

  if (state.dismissedIds.includes(id) || state.recentSources.some(r => r.day === today && r.sourceId !== id)) return false;
  if (state.recentSources.some((r) => r.sourceId === id && r.day === today)) {
    return true;
  }
  const next: MemoryCallbackStoreState = {
    ...state,
    recentSources: [
      ...state.recentSources.filter((r) => !(r.sourceId === id && r.day === today)),
      { sourceId: id, day: today, at: nowDate.getTime() },
    ].slice(-MAX_RECENT_SOURCES),
  };
  return saveState(next, opts);
}

/** 已读/关闭某条回扣：永久不再复活同一来源，并进入冷却期 */
export function dismissMemoryCallback(
  sourceId: string,
  opts?: MemoryCallbackStorageOptions & { now?: Date | number; localDayOverride?: string },
): boolean {
  const id = typeof sourceId === 'string' ? sourceId.trim() : '';
  if (!validSourceId(id)) return false;
  const state = loadMemoryCallbackState(opts);
  if (state.blocked) return false;

  const nowDate =
    opts?.now instanceof Date
      ? opts.now
      : typeof opts?.now === 'number' && Number.isFinite(opts.now)
        ? new Date(opts.now)
        : new Date();
  const today = opts?.localDayOverride?.trim() || localDay(nowDate);
  if (!validDay(today) || !Number.isFinite(+nowDate) || +nowDate <= 0) return false;

  if (state.dismissedIds.includes(id)) return true;
  const next: MemoryCallbackStoreState = {
    ...state,
    dismissedIds: Array.from(new Set([...state.dismissedIds, id])),
    recentSources: [
      ...state.recentSources.filter((r) => r.sourceId !== id),
      { sourceId: id, day: today, at: nowDate.getTime() },
    ].slice(-MAX_RECENT_SOURCES),
    lastAckDay: today,
    lastAckAt: nowDate.getTime(),
  };
  return saveState(next, opts);
}

export const acknowledgeMemoryCallback = dismissMemoryCallback;
