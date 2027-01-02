import { contactProfile } from '@/app/platform/quoteProjection';
import { recordActivity, type Kind } from '@/app/stores/companion';

/**
 * B2 小游戏第二弹本机复玩记录与陪伴档案结算桥接：
 * - 按账号/角色 profile 隔离保存于 localStorage，仅记录完成局数与已通关题目/剧本（供复玩与图鉴卡展示）；
 * - 结算通过现有陪伴档案 `recordActivity('egg', ...)` 写入（遵守 Kind 白名单，不新增破坏契约的 kind）；
 * - 绝不造金币、好感、等级、分数排行、每日签到或断签惩罚。
 */

export type MinigameType = 'twenty-q' | 'adventure' | 'ttt' | 'rps';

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
    byGame: { 'twenty-q': 0, adventure: 0, ttt: 0, rps: 0 },
    solvedTwentyQIds: [],
    completedAdventureIds: [],
    lastPlayedAt: null,
  };
}

function resolveKey(profile?: string): string {
  const p = (profile ?? contactProfile() ?? '').trim();
  return `${STORAGE_PREFIX}${p || 'local'}`;
}

export function loadMinigameStats(opts: {
  profile?: string;
  storage?: Pick<Storage, 'getItem'> | null;
} = {}): MinigameStats {
  const store = opts.storage === undefined ? globalThis.localStorage : opts.storage;
  if (!store) return emptyStats();
  try {
    const raw = store.getItem(resolveKey(opts.profile));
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
  const store = input.storage === undefined ? globalThis.localStorage : input.storage;
  const prev = loadMinigameStats({ profile: input.profile, storage: store });
  const firstClear = prev.byGame[input.game] === 0;

  const solvedTwentyQIds = [...prev.solvedTwentyQIds];
  if (input.game === 'twenty-q' && input.unlockedItemId && !solvedTwentyQIds.includes(input.unlockedItemId)) {
    solvedTwentyQIds.push(input.unlockedItemId);
  }
  const completedAdventureIds = [...prev.completedAdventureIds];
  if (input.game === 'adventure' && input.unlockedItemId && !completedAdventureIds.includes(input.unlockedItemId)) {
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

  try {
    store?.setItem(resolveKey(input.profile), JSON.stringify(next));
  } catch {
    // 存储不可用时仅在内存完成本次结算
  }

  const activityId = `minigame-${input.game}-${input.roundId}`;
  const recorder = input.record ?? recordActivity;
  recorder('egg', activityId, 1, at);

  return { stats: next, firstClear, activityId };
}
