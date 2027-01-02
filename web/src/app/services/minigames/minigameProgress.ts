import { ADVENTURE_SCRIPTS } from './miniAdventure';
import { TWENTY_Q_PUZZLES } from './twentyQuestions';
import { contactProfile, subjectGeneration } from '@/app/platform/quoteProjection';
import { recordRelationshipActivity } from '@/app/services/relationship/relationship';
import { type Kind } from '@/app/stores/companion';

/**
 * B2 小游戏第二弹本机复玩记录与陪伴档案结算桥接：
 * - 按账号/角色 profile 隔离保存于 localStorage，仅记录完成局数与已通关题目/剧本（供复玩与图鉴卡展示）；
 * - 结算通过现有陪伴档案 `recordActivity('egg', ...)` 写入（遵守 Kind 白名单，不新增破坏契约的 kind）；
 * - 完成一局仅在陪伴档案确认入账后联动关系，输赢不影响。
 */

export type MinigameType = 'twenty-q' | 'adventure' | 'ttt' | 'gomoku' | 'rps';

export interface MinigameStats {
  completedRounds: number;
  byGame: Record<MinigameType, number>;
  solvedTwentyQIds: string[];
  completedAdventureIds: string[];
  lastPlayedAt: number | null;
}

const STORAGE_PREFIX = 'amadeus.minigames.v1.';

function emptyStats(): MinigameStats {
  return {
    completedRounds: 0,
    byGame: { 'twenty-q': 0, adventure: 0, ttt: 0, gomoku: 0, rps: 0 },
    solvedTwentyQIds: [],
    completedAdventureIds: [],
    lastPlayedAt: null,
  };
}

function resolveKey(profile?: string): string {
  const p = (profile ?? contactProfile() ?? '').trim();
  return p ? STORAGE_PREFIX + p : '';
}

function browserStorage() {
  try { return globalThis.localStorage; } catch { return null; }
}

// 未绑定或存储被禁用时仅保留本次会话，切换主体立即失效。
let temporary: { generation: number; key: string; stats: MinigameStats } | undefined;

export function loadMinigameStats(opts: {
  profile?: string;
  storage?: Pick<Storage, 'getItem'> | null;
} = {}): MinigameStats {
  const store = opts.storage === undefined ? browserStorage() : opts.storage;
  const key = resolveKey(opts.profile);
  if (temporary?.generation === subjectGeneration.value && temporary.key === key) return temporary.stats;
  if (!store || !key) return emptyStats();
  try {
    const raw = store.getItem(key);
    if (!raw) return emptyStats();
    const parsed = JSON.parse(raw) as Partial<MinigameStats>;
    return {
      completedRounds: Number.isSafeInteger(parsed.completedRounds) && (parsed.completedRounds ?? 0) >= 0
        ? parsed.completedRounds!
        : 0,
      byGame: {
        'twenty-q': Number.isSafeInteger(parsed.byGame?.['twenty-q']) ? parsed.byGame!['twenty-q'] : 0,
        adventure: Number.isSafeInteger(parsed.byGame?.adventure) ? parsed.byGame!.adventure : 0,
        ttt: Number.isSafeInteger(parsed.byGame?.ttt) ? parsed.byGame!.ttt : 0,
        gomoku: Number.isSafeInteger(parsed.byGame?.gomoku) ? parsed.byGame!.gomoku : 0,
        rps: Number.isSafeInteger(parsed.byGame?.rps) ? parsed.byGame!.rps : 0,
      },
      solvedTwentyQIds: Array.isArray(parsed.solvedTwentyQIds)
        ? parsed.solvedTwentyQIds.filter((v): v is string => typeof v === 'string')
        : [],
      completedAdventureIds: Array.isArray(parsed.completedAdventureIds)
        ? parsed.completedAdventureIds.filter((v): v is string => typeof v === 'string')
        : [],
      lastPlayedAt: typeof parsed.lastPlayedAt === 'number' && Number.isFinite(parsed.lastPlayedAt)
        ? parsed.lastPlayedAt
        : null,
    };
  } catch {
    return emptyStats();
  }
}

export interface SettleMinigameInput {
  game: MinigameType;
  roundId: string;
  /** 可选：已猜中的二十问题目 ID 或已完成的剧本 ID */
  unlockedItemId?: string;
  profile?: string;
  now?: () => number;
  storage?: Pick<Storage, 'getItem' | 'setItem'> | null;
  record?: (kind: Kind, id: string, result: number, at: number) => void;
}

/**
 * 结算一局离线小游戏：
 * 1. 更新本机轻量复玩次数（无金币/好感/连签）；
 * 2. 以现有白名单活动 kind='egg' 记入陪伴档案。
 */
export function settleMinigameRound(input: SettleMinigameInput): {
  stats: MinigameStats;
  firstClear: boolean;
  activityId: string;
} {
  const at = (input.now ?? Date.now)();
  const store = input.storage === undefined ? browserStorage() : input.storage;
  const prev = loadMinigameStats({ profile: input.profile, storage: store });
  const solved = input.game === 'twenty-q' && TWENTY_Q_PUZZLES.find(p => p.id === input.unlockedItemId);
  const completed = input.game === 'adventure' && ADVENTURE_SCRIPTS.find(p => p.id === input.unlockedItemId);
  const firstClear = input.game === 'twenty-q'
    ? !!solved && !prev.solvedTwentyQIds.includes(solved.id)
    : input.game === 'adventure' ? !!completed && !prev.completedAdventureIds.includes(completed.id)
    : prev.byGame[input.game] === 0;

  const solvedTwentyQIds = [...prev.solvedTwentyQIds];
  if (solved && input.unlockedItemId && !solvedTwentyQIds.includes(input.unlockedItemId)) {
    solvedTwentyQIds.push(input.unlockedItemId);
  }
  const completedAdventureIds = [...prev.completedAdventureIds];
  if (completed && input.unlockedItemId && !completedAdventureIds.includes(input.unlockedItemId)) {
    completedAdventureIds.push(input.unlockedItemId);
  }

  const next: MinigameStats = {
    completedRounds: prev.completedRounds + 1,
    byGame: {
      ...prev.byGame,
      [input.game]: prev.byGame[input.game] + 1,
    },
    solvedTwentyQIds,
    completedAdventureIds,
    lastPlayedAt: at,
  };

  const key = resolveKey(input.profile);
  temporary = { key, generation: subjectGeneration.value, stats: next };
  try {
    if (key && store) {
      store.setItem(key, JSON.stringify(next));
      temporary = undefined;
    }
  } catch {
    // 存储不可用时保留会话内的复玩记录。
  }

  const activityId = 'minigame-' + input.game + (solved ? '-solved-' : '-') + input.roundId;
  if (input.record) {
    input.record('egg', activityId, 1, at);
  } else if (input.roundId.trim() && Object.prototype.hasOwnProperty.call(prev.byGame, input.game) &&
      (input.game !== 'adventure' || completed) && (!input.profile || input.profile === contactProfile())) {
    void recordRelationshipActivity('minigame', 'egg', activityId, 1, at, {
      profile: input.profile,
      storage: input.storage,
    });
  }

  return { stats: next, firstClear, activityId };
}

export interface Replay {
  mode: 'twenty-q' | 'adventure' | 'board';
  id: string;
  title: string;
}

export function availableReplays(stats = loadMinigameStats()): Replay[] {
  const games: Replay[] = [];
  for (const p of TWENTY_Q_PUZZLES) {
    if (stats.solvedTwentyQIds.includes(p.id)) games.push({ mode: 'twenty-q', id: p.id, title: p.title });
  }
  for (const a of ADVENTURE_SCRIPTS) {
    if (stats.completedAdventureIds.includes(a.id)) games.push({ mode: 'adventure', id: a.id, title: a.title });
  }
  for (const [id, title] of [['ttt', '井字棋'], ['gomoku', '五子棋'], ['rps', '猜拳']] as const) {
    if (stats.byGame[id] > 0) games.push({ mode: 'board', id, title });
  }
  return games;
}
