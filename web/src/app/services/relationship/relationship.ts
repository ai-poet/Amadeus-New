import { ref } from 'vue';
import { validDay } from '@/app/services/diary/activities';
import { contactProfile } from '@/app/platform/quoteProjection';
import { resolveMeijuIcon, type ResolvedMeijuIcon } from '@/app/services/alpha8/assetMap';
import { localDay, recordActivity, type Kind } from '@/app/stores/companion';

/**
 * 好感/信任数值模块 `relationship`（纯本机、零网络、零模型打分、按 profile 隔离）。
 *
 * 硬约束：
 * - 无付费、无体力、无签到/断签、绝不做惩罚性扣分、衰减或清零；
 * - 所有对外写入口只增不减（单调不降），并受事件白名单、sourceId 幂等、冷却与每日上限保护，防刷；
 * - 仅由现有真实互动行为点驱动，绝不伪造事件；
 * - 存储损坏时安全恢复到固定初始值而不崩溃。
 */

export const INITIAL_AFFINITY = 0;
export const INITIAL_TRUST = 0;
export const MAX_AFFINITY = 1000;
export const MAX_TRUST = 1000;

export const GLOBAL_DAILY_EVENT_CAP = 15;
export const GLOBAL_DAILY_POINTS_CAP = 40;

const STORAGE_PREFIX = 'amadeus.relationship.v1.';
const BACKUP_PREFIX = 'amadeus.relationship.backup.v1.';
const MAX_STORED_DAYS = 14;

export type RelationshipEventType =
  | 'pet'
  | 'poke'
  | 'listen-music'
  | 'minigame'
  | 'promise-done'
  | 'diary'
  | 'small-thing'
  | 'letter'
  | 'focus';

export interface RelationshipEventRule {
  readonly type: RelationshipEventType;
  readonly label: string;
  readonly affinity: number;
  readonly trust: number;
  readonly cooldownMs: number;
  readonly dailyCap: number;
}

export const RELATIONSHIP_EVENT_RULES: Readonly<Record<RelationshipEventType, RelationshipEventRule>> = Object.freeze({
  pet: { type: 'pet', label: '摸摸头', affinity: 2, trust: 1, cooldownMs: 5 * 60_000, dailyCap: 6 },
  poke: { type: 'poke', label: '轻戳互动', affinity: 1, trust: 0, cooldownMs: 5 * 60_000, dailyCap: 4 },
  'listen-music': { type: 'listen-music', label: '一起听歌', affinity: 3, trust: 2, cooldownMs: 10 * 60_000, dailyCap: 4 },
  minigame: { type: 'minigame', label: '离线小游戏', affinity: 3, trust: 2, cooldownMs: 3 * 60_000, dailyCap: 5 },
  'promise-done': { type: 'promise-done', label: '完成承诺', affinity: 2, trust: 5, cooldownMs: 60_000, dailyCap: 5 },
  diary: { type: 'diary', label: '记下轻日记', affinity: 2, trust: 2, cooldownMs: 0, dailyCap: 1 },
  'small-thing': { type: 'small-thing', label: '每日小事', affinity: 2, trust: 2, cooldownMs: 60_000, dailyCap: 4 },
  letter: { type: 'letter', label: '写信留言', affinity: 2, trust: 3, cooldownMs: 10 * 60_000, dailyCap: 3 },
  focus: { type: 'focus', label: '专注陪伴', affinity: 2, trust: 4, cooldownMs: 10 * 60_000, dailyCap: 4 },
});

export interface RelationshipLevelDef {
  readonly level: number;
  readonly title: string;
  readonly minPoints: number;
}

export const RELATIONSHIP_LEVELS: readonly RelationshipLevelDef[] = Object.freeze([
  { level: 1, title: '初识', minPoints: 0 },
  { level: 2, title: '熟悉', minPoints: 20 },
  { level: 3, title: '信赖', minPoints: 60 },
  { level: 4, title: '默契', minPoints: 140 },
  { level: 5, title: '心照不宣', minPoints: 280 },
  { level: 6, title: '长伴同行', minPoints: 500 },
  { level: 7, title: '命运石之门', minPoints: 850 },
]);

export interface RelationshipDailyStats {
  totalEvents: number;
  totalPoints: number;
  byType: Partial<Record<RelationshipEventType, number>>;
}

export interface RelationshipState {
  version: 1;
  affinity: number;
  trust: number;
  totalEvents: number;
  processedSourceIds: string[];
  lastEventAtByType: Partial<Record<RelationshipEventType, number>>;
  dailyStatsByDay: Record<string, RelationshipDailyStats>;
  updatedAt: number;
}

export interface RelationshipStorageOptions {
  profile?: string;
  storage?: Pick<Storage, 'getItem' | 'setItem'> | null;
}

export interface RelationshipEventInput extends RelationshipStorageOptions {
  type: RelationshipEventType;
  /** 真实来源事件唯一 ID（用于幂等防刷，不能为空） */
  sourceId: string;
  at?: number;
}

export type RelationshipRejectReason = 'invalid-input' | 'duplicate' | 'cooldown' | 'daily-cap' | 'storage' | 'maxed';

export interface RelationshipEventResult {
  accepted: boolean;
  reason?: RelationshipRejectReason;
  affinityDelta: number;
  trustDelta: number;
  state: RelationshipState;
}

export interface RelationshipLevelProgress {
  readonly level: number;
  readonly title: string;
  readonly totalPoints: number;
  readonly currentLevelMin: number;
  readonly nextLevelMin: number | null;
  readonly pointsIntoLevel: number;
  readonly pointsNeededForNext: number;
  readonly progressRatio: number;
  readonly isMaxLevel: boolean;
}

export interface RelationshipSummary extends RelationshipLevelProgress {
  readonly affinity: number;
  readonly trust: number;
  readonly maxAffinity: number;
  readonly maxTrust: number;
  readonly totalEvents: number;
  readonly recovered: boolean;
  readonly heartIcon: ResolvedMeijuIcon;
  readonly trustIcon: ResolvedMeijuIcon;
}

export const relationshipRevision = ref(0);

function resolveProfile(profile?: string): string {
  return (profile ?? contactProfile() ?? '').trim();
}

function storageKey(profile?: string): string {
  return `${STORAGE_PREFIX}${resolveProfile(profile)}`;
}

function getStore(opts?: RelationshipStorageOptions): Pick<Storage, 'getItem' | 'setItem'> | null {
  if (!resolveProfile(opts?.profile)) return null;
  if (opts?.storage !== undefined) return opts.storage;
  try {
    return globalThis.localStorage ?? null;
  } catch {
    return null;
  }
}

export function createInitialRelationshipState(): RelationshipState {
  return {
    version: 1,
    affinity: INITIAL_AFFINITY,
    trust: INITIAL_TRUST,
    totalEvents: 0,
    processedSourceIds: [],
    lastEventAtByType: {},
    dailyStatsByDay: {},
    updatedAt: 0,
  };
}

function clampMetric(value: unknown, min: number, max: number): number | null {
  if (typeof value !== 'number' || !Number.isFinite(value)) return null;
  return Number.isSafeInteger(value) && value >= min && value <= max ? value : null;
}

function isValidEventType(value: unknown): value is RelationshipEventType {
  return typeof value === 'string' && Object.prototype.hasOwnProperty.call(RELATIONSHIP_EVENT_RULES, value);
}

function normalizeState(raw: unknown): { state: RelationshipState; recovered: boolean } {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
    return { state: createInitialRelationshipState(), recovered: true };
  }
  const o = raw as Record<string, unknown>;
  const affinity = clampMetric(o.affinity, INITIAL_AFFINITY, MAX_AFFINITY);
  const trust = clampMetric(o.trust, INITIAL_TRUST, MAX_TRUST);
  if (o.version !== 1) return { state: createInitialRelationshipState(), recovered: true };

  const totalEvents =
    typeof o.totalEvents === 'number' && Number.isSafeInteger(o.totalEvents) && o.totalEvents >= 0
      ? o.totalEvents
      : 0;

  const processedSourceIds = Array.isArray(o.processedSourceIds)
    ? Array.from(
        new Set(
          o.processedSourceIds
            .filter((id): id is string => typeof id === 'string' && id.trim().length > 0 && id.length <= 160)
            .map((id) => id.trim()),
        ),
      )
    : [];

  const lastEventAtByType: Partial<Record<RelationshipEventType, number>> = {};
  if (o.lastEventAtByType && typeof o.lastEventAtByType === 'object' && !Array.isArray(o.lastEventAtByType)) {
    for (const [k, v] of Object.entries(o.lastEventAtByType as Record<string, unknown>)) {
      if (isValidEventType(k) && typeof v === 'number' && Number.isSafeInteger(v) && v > 0 && v <= 253402300799999) {
        lastEventAtByType[k] = v;
      }
    }
  }

  const dailyStatsByDay: Record<string, RelationshipDailyStats> = {};
  if (o.dailyStatsByDay && typeof o.dailyStatsByDay === 'object' && !Array.isArray(o.dailyStatsByDay)) {
    const entries = Object.entries(o.dailyStatsByDay as Record<string, unknown>)
      .filter(([day]) => validDay(day))
      .sort(([a], [b]) => b.localeCompare(a))
      .slice(0, MAX_STORED_DAYS);
    for (const [day, val] of entries) {
      if (!val || typeof val !== 'object' || Array.isArray(val)) continue;
      const dObj = val as Record<string, unknown>;
      const byType: Partial<Record<RelationshipEventType, number>> = {};
      if (dObj.byType && typeof dObj.byType === 'object' && !Array.isArray(dObj.byType)) {
        for (const [tk, tv] of Object.entries(dObj.byType as Record<string, unknown>)) {
          if (isValidEventType(tk) && typeof tv === 'number' && Number.isSafeInteger(tv) && tv >= 0) {
            byType[tk] = tv;
          }
        }
      }
      dailyStatsByDay[day] = {
        totalEvents:
          typeof dObj.totalEvents === 'number' && Number.isSafeInteger(dObj.totalEvents) && dObj.totalEvents >= 0
            ? dObj.totalEvents
            : 0,
        totalPoints:
          typeof dObj.totalPoints === 'number' && Number.isSafeInteger(dObj.totalPoints) && dObj.totalPoints >= 0
            ? dObj.totalPoints
            : 0,
        byType,
      };
    }
  }

  const updatedAt = typeof o.updatedAt === 'number' && Number.isSafeInteger(o.updatedAt) && o.updatedAt >= 0 ? o.updatedAt : 0;

  // 冷却、幂等或上限字段局部损坏也要尝试恢复，不能静默丢掉防重信息。
  const days = Object.values(dailyStatsByDay);
  const points = (affinity ?? 0) + (trust ?? 0);
  const recentEvents = days.reduce((sum, day) => sum + day.totalEvents, 0);
  const recentPoints = days.reduce((sum, day) => sum + day.totalPoints, 0);
  const malformed = !Array.isArray(o.processedSourceIds) || processedSourceIds.length !== totalEvents ||
    totalEvents !== o.totalEvents || processedSourceIds.length !== o.processedSourceIds.length ||
    totalEvents > points || recentEvents > totalEvents || recentPoints > points ||
    // 只有保留窗口已满，才可能有更早的计分未包含在逐日统计里。
    (days.length < MAX_STORED_DAYS && (recentEvents !== totalEvents || recentPoints !== points)) ||
    updatedAt !== o.updatedAt || updatedAt !== Math.max(0, ...Object.values(lastEventAtByType)) ||
    !o.lastEventAtByType || typeof o.lastEventAtByType !== 'object' || Array.isArray(o.lastEventAtByType) ||
    !o.dailyStatsByDay || typeof o.dailyStatsByDay !== 'object' || Array.isArray(o.dailyStatsByDay) ||
    Object.keys(lastEventAtByType).length !== Object.keys(o.lastEventAtByType).length ||
    Object.keys(dailyStatsByDay).length !== Object.keys(o.dailyStatsByDay).length ||
    (totalEvents > 0 && (!Object.keys(lastEventAtByType).length || !Object.keys(dailyStatsByDay).length)) ||
    days.some(day =>
      day.totalEvents < 1 || day.totalEvents > GLOBAL_DAILY_EVENT_CAP ||
      day.totalPoints < day.totalEvents || day.totalPoints > GLOBAL_DAILY_POINTS_CAP ||
      day.totalEvents !== Object.values(day.byType).reduce((sum, n) => sum + n, 0) ||
      Object.entries(day.byType).some(([type, count]) =>
        !isValidEventType(type) || !lastEventAtByType[type] || count < 1 || count > RELATIONSHIP_EVENT_RULES[type].dailyCap));
  return {
    state: {
      version: 1,
      affinity: affinity ?? INITIAL_AFFINITY,
      trust: trust ?? INITIAL_TRUST,
      totalEvents,
      processedSourceIds,
      lastEventAtByType,
      dailyStatsByDay,
      updatedAt,
    },
    recovered: affinity === null || trust === null || malformed,
  };
}

// 读异常时不能用初始值覆盖尚未读到的进度。单个副本损坏时用同档案的最近成功快照恢复。
export function loadRelationshipState(opts?: RelationshipStorageOptions): {
  state: RelationshipState;
  recovered: boolean;
  unavailable?: boolean;
} {
  const store = getStore(opts);
  if (!store) return { state: createInitialRelationshipState(), recovered: false, unavailable: true };
  function decode(raw: string) {
    try { return normalizeState(JSON.parse(raw)); }
    catch { return { state: createInitialRelationshipState(), recovered: true }; }
  }
  try {
    const raw = store.getItem(storageKey(opts?.profile));
    const primary = raw === null ? null : decode(raw);
    if (primary && !primary.recovered) return primary;
    const copy = store.getItem(BACKUP_PREFIX + resolveProfile(opts?.profile));
    if (copy !== null) {
      const backup = decode(copy);
      if (!backup.recovered) return { state: backup.state, recovered: true };
    }
    // 两份均无可用快照时，不能把损坏的分值和部分幂等键拼成新存档。
    return { state: createInitialRelationshipState(), recovered: raw !== null || copy !== null };
  } catch {
    return { state: createInitialRelationshipState(), recovered: true, unavailable: true };
  }
}

function persistRelationshipState(state: RelationshipState, opts: RelationshipStorageOptions): boolean {
  const store = getStore(opts);
  if (!store) return false;
  const serialized = JSON.stringify(state);
  try {
    store.setItem(storageKey(opts.profile), serialized);
  } catch {
    return false;
  }
  try { store.setItem(BACKUP_PREFIX + resolveProfile(opts.profile), serialized); }
  catch { /* 主记录已写入，空间不足时仍可继续使用。 */ }
  relationshipRevision.value++;
  return true;
}

/** 纯函数：按好感 + 信任总点数计算当前等级与下一级进度 */
export function computeRelationshipLevel(affinity: number, trust: number): RelationshipLevelProgress {
  const safeAffinity = Math.min(MAX_AFFINITY, Math.max(INITIAL_AFFINITY, Number.isFinite(affinity) ? Math.floor(affinity) : 0));
  const safeTrust = Math.min(MAX_TRUST, Math.max(INITIAL_TRUST, Number.isFinite(trust) ? Math.floor(trust) : 0));
  const totalPoints = safeAffinity + safeTrust;

  let currentIdx = 0;
  for (let i = 0; i < RELATIONSHIP_LEVELS.length; i++) {
    if (totalPoints >= RELATIONSHIP_LEVELS[i].minPoints) {
      currentIdx = i;
    }
  }
  const current = RELATIONSHIP_LEVELS[currentIdx];
  const next = RELATIONSHIP_LEVELS[currentIdx + 1] ?? null;

  if (!next) {
    return {
      level: current.level,
      title: current.title,
      totalPoints,
      currentLevelMin: current.minPoints,
      nextLevelMin: null,
      pointsIntoLevel: totalPoints - current.minPoints,
      pointsNeededForNext: 0,
      progressRatio: 1,
      isMaxLevel: true,
    };
  }

  const span = Math.max(1, next.minPoints - current.minPoints);
  const into = Math.max(0, totalPoints - current.minPoints);
  return {
    level: current.level,
    title: current.title,
    totalPoints,
    currentLevelMin: current.minPoints,
    nextLevelMin: next.minPoints,
    pointsIntoLevel: into,
    pointsNeededForNext: Math.max(0, next.minPoints - totalPoints),
    progressRatio: Math.min(1, into / span),
    isMaxLevel: false,
  };
}

/**
 * 记录一次真实互动带来的好感/信任累积（单调只增不减）。
 * - 校验白名单事件类型与非空 sourceId；
 * - 同一 sourceId 严格幂等；
 * - 同类事件受冷却时间与当日上限限制，同时受全局每日上限保护；
 * - 绝不因任何失败/取消/间断扣分。
 */
export function recordRelationshipEvent(input: RelationshipEventInput): RelationshipEventResult {
  const { state, unavailable } = loadRelationshipState(input);
  const reject = (reason: RelationshipRejectReason): RelationshipEventResult =>
    ({ accepted: false, reason, affinityDelta: 0, trustDelta: 0, state });
  const sourceId = typeof input.sourceId === 'string' ? input.sourceId.trim() : '';
  const at = input.at === undefined ? Date.now() : input.at;

  if (!isValidEventType(input.type) || !sourceId || sourceId.length > 160 ||
      !Number.isSafeInteger(at) || at <= 0 || at > 253402300799999) {
    return reject('invalid-input');
  }

  if (unavailable) return reject('storage');
  const rule = RELATIONSHIP_EVENT_RULES[input.type];

  // 1. 幂等：同 sourceId 绝不重复加分
  if (state.processedSourceIds.includes(sourceId)) {
    return reject('duplicate');
  }

  // 2. 冷却检查
  const lastAt = state.lastEventAtByType[input.type];
  if (typeof lastAt === 'number' && at - lastAt < rule.cooldownMs) {
    return reject('cooldown');
  }

  // 3. 当日类型上限与全局上限检查
  const day = localDay(new Date(at));
  const retained = Object.keys(state.dailyStatsByDay).sort();
  if (retained.length >= MAX_STORED_DAYS && day < retained[0]) return reject('daily-cap');
  const dayStats = state.dailyStatsByDay[day] ?? { totalEvents: 0, totalPoints: 0, byType: {} };
  const typeCountToday = dayStats.byType[input.type] ?? 0;
  if (
    typeCountToday >= rule.dailyCap ||
    dayStats.totalEvents >= GLOBAL_DAILY_EVENT_CAP ||
    dayStats.totalPoints >= GLOBAL_DAILY_POINTS_CAP
  ) {
    return reject('daily-cap');
  }

  // 4. 计算非负增量（并受全局每日点数余量与单指标上限约束，绝不减少）
  const remainingPointsBudget = Math.max(0, GLOBAL_DAILY_POINTS_CAP - dayStats.totalPoints);
  let affinityDelta = Math.min(MAX_AFFINITY - state.affinity, Math.max(0, rule.affinity));
  let trustDelta = Math.min(MAX_TRUST - state.trust, Math.max(0, rule.trust));
  if (affinityDelta + trustDelta > remainingPointsBudget) {
    const allowedAffinity = Math.min(affinityDelta, remainingPointsBudget);
    const allowedTrust = Math.min(trustDelta, remainingPointsBudget - allowedAffinity);
    affinityDelta = allowedAffinity;
    trustDelta = allowedTrust;
  }

  const nextAffinity = Math.min(MAX_AFFINITY, state.affinity + affinityDelta);
  const nextTrust = Math.min(MAX_TRUST, state.trust + trustDelta);
  const actualAffinityDelta = Math.max(0, nextAffinity - state.affinity);
  const actualTrustDelta = Math.max(0, nextTrust - state.trust);

  // 每次接受至少增长一点，因此全生命周期至多 2000 个幂等键，无需淘汰旧来源。
  if (!actualAffinityDelta && !actualTrustDelta) return reject('maxed');
  const nextDayStats: RelationshipDailyStats = {
    totalEvents: dayStats.totalEvents + 1,
    totalPoints: dayStats.totalPoints + actualAffinityDelta + actualTrustDelta,
    byType: {
      ...dayStats.byType,
      [input.type]: typeCountToday + 1,
    },
  };

  const mergedDays: Record<string, RelationshipDailyStats> = {
    ...state.dailyStatsByDay,
    [day]: nextDayStats,
  };
  const prunedDays: Record<string, RelationshipDailyStats> = {};
  for (const k of Object.keys(mergedDays).sort((a, b) => b.localeCompare(a)).slice(0, MAX_STORED_DAYS)) {
    prunedDays[k] = mergedDays[k];
  }

  const nextState: RelationshipState = {
    version: 1,
    affinity: nextAffinity,
    trust: nextTrust,
    totalEvents: state.totalEvents + 1,
    processedSourceIds: [...state.processedSourceIds, sourceId],
    lastEventAtByType: {
      ...state.lastEventAtByType,
      [input.type]: at,
    },
    dailyStatsByDay: prunedDays,
    updatedAt: Math.max(at, state.updatedAt),
  };

  if (!persistRelationshipState(nextState, input)) return reject('storage');

  return {
    accepted: true,
    affinityDelta: actualAffinityDelta,
    trustDelta: actualTrustDelta,
    state: nextState,
  };
}

/** 获取用于 UI 展示的关系汇总（含等级、下一级进度与 heart-bond / trust-shield 图标解析） */
export function getRelationshipSummary(
  opts?: RelationshipStorageOptions & { iconAvailable?: (path: string) => boolean },
): RelationshipSummary {
  const { state, recovered } = loadRelationshipState(opts);
  const levelInfo = computeRelationshipLevel(state.affinity, state.trust);
  return {
    ...levelInfo,
    affinity: state.affinity,
    trust: state.trust,
    maxAffinity: MAX_AFFINITY,
    maxTrust: MAX_TRUST,
    totalEvents: state.totalEvents,
    recovered,
    heartIcon: resolveMeijuIcon('heart-bond', { iconAvailable: opts?.iconAvailable }),
    trustIcon: resolveMeijuIcon('trust-shield', { iconAvailable: opts?.iconAvailable }),
  };
}

// 多个窗口共享 localStorage。先固定事件时间和档案，再在同一把锁内读、核对和写回。
export async function awardRelationshipEvent(input: RelationshipEventInput): Promise<RelationshipEventResult> {
  const event = { ...input, profile: resolveProfile(input.profile), at: input.at ?? Date.now() };
  const apply = () => recordRelationshipEvent(event);
  if (input.storage !== undefined) return apply();
  try {
    const locks = globalThis.navigator?.locks;
    if (!locks?.request) return apply();
    return await locks.request(storageKey(event.profile), apply);
  } catch {
    return { accepted: false, reason: 'storage', affinityDelta: 0, trustDelta: 0, state: loadRelationshipState(event).state };
  }
}

// 与陪伴档案共用同一个事件 ID，初次授权前暂存的活动也只在结算成功后计分。
export function recordRelationshipActivity(
  type: 'pet' | 'focus' | 'minigame' | 'listen-music',
  kind: Extract<Kind, 'pet' | 'focus' | 'egg' | 'music'>,
  id: string, result = 1, at = Date.now(), opts: RelationshipStorageOptions = {},
) {
  const profile = resolveProfile(opts.profile);
  if (opts.profile && profile !== contactProfile()) return Promise.resolve(false);
  return recordActivity(kind, id, result, at, () => {
    if (profile && profile === contactProfile()) {
      void awardRelationshipEvent({ ...opts, profile, type, sourceId: id, at });
    }
  });
}
