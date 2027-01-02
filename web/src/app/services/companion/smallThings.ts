import { ref } from 'vue';
import { getPrefs } from '@/app/platform/prefs';
import { contactProfile } from '@/app/platform/quoteProjection';
import { resolveMeijuIcon, type MeijuIconId, type ResolvedMeijuIcon } from '@/app/services/alpha8/assetMap';
import { diffCalendarDays, getActiveFestival } from '@/app/services/anniversary/anniversary';
import { validActivities, validDay } from '@/app/services/diary/activities';
import { currentHiddenTimelineIds } from '@/app/services/diary/timelineVisibility';
import { awardRelationshipEvent } from '@/app/services/relationship/relationship';
import { currentCompanionState, localDay, recordActivity } from '@/app/stores/companion';

/**
 * 重复耐玩底座 `smallThings`（纯本机、零网络、零打卡/断签/惩罚）。
 *
 * 设计要点：
 * - 每日三件小事：由三条互不相交的平衡池（8 / 9 / 10 项，共 27 项）按本地日期确定性抽取 3 件，
 *   各池按本地日轮换，跳过数日也不改变当天的推荐；
 *   同时持久化最近使用队列并施加 7 天去重冷却；
 * - 每周小事件：按本地 ISO 周编号确定性选 1 件轻量周事件；
 * - 节日限定：直接复用 `anniversary.getActiveFestival`，绝不另造节日表；
 * - 完成小事必须通过现有 `recordActivity('egg', 'smallthing-...')` 写入唯一陪伴档案账本，
 *   并同步触发 `awardRelationshipEvent({ type: 'small-thing', ... })`；幂等防重；
 * - 不完成零扣分、零衰减、零假完成；支持 `prefs.smallThings` 关闭与按 profile 隔离。
 */

export type SmallThingCategory = 'music' | 'game' | 'story' | 'idle' | 'note';
export type SmallThingRoute = 'music' | 'quiz' | 'memory-book' | 'notebook' | 'chat';

export interface SmallThingTemplate {
  readonly id: string;
  readonly title: string;
  readonly subtitle: string;
  readonly iconId: MeijuIconId;
  readonly category: SmallThingCategory;
  readonly actionRoute?: SmallThingRoute;
  readonly actionLabel?: string;
}

export interface DailySmallThingItem extends SmallThingTemplate {
  readonly day: string;
  readonly completed: boolean;
  readonly removed: boolean;
  readonly icon: ResolvedMeijuIcon;
}

export interface WeeklySmallEvent {
  readonly id: string;
  readonly weekKey: string;
  readonly title: string;
  readonly description: string;
  readonly iconId: MeijuIconId;
  readonly icon: ResolvedMeijuIcon;
  readonly actionRoute?: SmallThingRoute;
  readonly actionLabel?: string;
  readonly completed: boolean;
  readonly removed: boolean;
}

export interface FestivalSmallEvent {
  readonly id: string;
  readonly festivalId: string;
  readonly day: string;
  readonly name: string;
  readonly title: string;
  readonly description: string;
  readonly iconId: MeijuIconId;
  readonly icon: ResolvedMeijuIcon;
  readonly completed: boolean;
  readonly removed: boolean;
}

export interface SmallThingsBundle {
  readonly enabled: boolean;
  readonly day: string;
  readonly weekKey: string;
  readonly daily: DailySmallThingItem[];
  readonly weekly: WeeklySmallEvent | null;
  readonly festival: FestivalSmallEvent | null;
  readonly recovered: boolean;
}

export interface SmallThingRecentRecord {
  id: string;
  day: string;
}

export interface SmallThingsPersistedState {
  version: 1;
  recentQueue: SmallThingRecentRecord[];
}

export interface SmallThingsStorageOptions {
  profile?: string;
  storage?: Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> | null;
}

export const DAILY_SMALL_THING_COUNT = 3;
export const SMALL_THING_DEDUP_DAYS = 7;

const STORAGE_PREFIX = 'amadeus.smallthings.v1.';
const EPOCH_DAY = '2020-01-01';
const MAX_RECENT_QUEUE = 60;

export const smallThingsRevision = ref(0);

// 轨道 A（8 项：听歌 / 窗边 / 放松，每 8 天循环，严格 > 7 天无重复）
const LANE_A: readonly SmallThingTemplate[] = Object.freeze([
  {
    id: 'st-music-favorite',
    title: '听一首喜欢的歌',
    subtitle: '打开歌单放一首合胃口的旋律，歇一会儿。',
    iconId: 'listen-music',
    category: 'music',
    actionRoute: 'music',
    actionLabel: '去歌单',
  },
  {
    id: 'st-window-breeze',
    title: '窗边发会儿呆',
    subtitle: '离开屏幕看看窗外，放空一两分钟就好。',
    iconId: 'window-idle',
    category: 'idle',
    actionRoute: 'chat',
    actionLabel: '回舞台',
  },
  {
    id: 'st-music-calm',
    title: '选一段轻缓背景曲',
    subtitle: '挑首不吵的纯音乐，陪自己稳稳做事。',
    iconId: 'listen-music',
    category: 'music',
    actionRoute: 'music',
    actionLabel: '去歌单',
  },
  {
    id: 'st-window-stretch',
    title: '起身伸个懒腰',
    subtitle: '活动一下肩颈，顺便喝半杯温水。',
    iconId: 'window-idle',
    category: 'idle',
  },
  {
    id: 'st-music-revisit',
    title: '重温歌单里的一首老歌',
    subtitle: '挑一首很久没点开的曲子重新听一遍。',
    iconId: 'listen-music',
    category: 'music',
    actionRoute: 'music',
    actionLabel: '去歌单',
  },
  {
    id: 'st-window-quiet',
    title: '闭眼安静听一分钟',
    subtitle: '不看消息也不催自己，让思绪慢慢降速。',
    iconId: 'window-idle',
    category: 'idle',
  },
  {
    id: 'st-music-along',
    title: '开启一次陪听小憩',
    subtitle: '在歌单页点「陪我听」，让她安静跟着节拍。',
    iconId: 'listen-music',
    category: 'music',
    actionRoute: 'music',
    actionLabel: '去歌单',
  },
  {
    id: 'st-window-tea',
    title: '泡杯热饮缓口气',
    subtitle: '给自己倒杯茶或温水，手头的事不急于这一刻。',
    iconId: 'window-idle',
    category: 'idle',
  },
]);

// 轨道 B（9 项：棋盘游戏 / 推理 / 故事，每 9 天循环，严格 > 7 天无重复）
const LANE_B: readonly SmallThingTemplate[] = Object.freeze([
  {
    id: 'st-game-ttt',
    title: '下一局轻松井字棋',
    subtitle: '三分钟热身小局，输赢都当作休息。',
    iconId: 'board-game',
    category: 'game',
    actionRoute: 'quiz',
    actionLabel: '去小游戏',
  },
  {
    id: 'st-story-adventure',
    title: '体验一段 1v1 轻冒险',
    subtitle: '选一个离线小剧本，看看会走到哪个结局。',
    iconId: 'story-book',
    category: 'story',
    actionRoute: 'quiz',
    actionLabel: '去小游戏',
  },
  {
    id: 'st-game-gomoku',
    title: '来一盘五子棋对弈',
    subtitle: '不计时也不排位，随手落几步棋换换脑子。',
    iconId: 'board-game',
    category: 'game',
    actionRoute: 'quiz',
    actionLabel: '去小游戏',
  },
  {
    id: 'st-game-twentyq',
    title: '挑战一题二十问',
    subtitle: '靠逻辑一步步缩小范围，猜出隐藏线索。',
    iconId: 'board-game',
    category: 'game',
    actionRoute: 'quiz',
    actionLabel: '去小游戏',
  },
  {
    id: 'st-story-read10',
    title: '翻看十分钟喜欢的书页',
    subtitle: '读几页闲书或一篇短文，不追求进度。',
    iconId: 'story-book',
    category: 'story',
  },
  {
    id: 'st-game-rps',
    title: '来一把轻松猜拳',
    subtitle: '快速决一胜负，顺便看看她的反应。',
    iconId: 'board-game',
    category: 'game',
    actionRoute: 'quiz',
    actionLabel: '去小游戏',
  },
  {
    id: 'st-game-quiz3',
    title: '答三道轻松猜梗题',
    subtitle: '离线就能玩的三题小测，答错也没关系。',
    iconId: 'board-game',
    category: 'game',
    actionRoute: 'quiz',
    actionLabel: '去猜题',
  },
  {
    id: 'st-story-topic',
    title: '挑个有意思的小话题读一读',
    subtitle: '满足一点好奇心，不用记成任务。',
    iconId: 'story-book',
    category: 'story',
  },
  {
    id: 'st-story-excerpt',
    title: '收藏一句顺眼的好句子',
    subtitle: '遇到喜欢的段落就顺手记在心里。',
    iconId: 'story-book',
    category: 'story',
  },
]);

// 轨道 C（10 项：手帐 / 回忆 / 小本本 / 默契，每 10 天循环，严格 > 7 天无重复）
const LANE_C: readonly SmallThingTemplate[] = Object.freeze([
  {
    id: 'st-diary-flip',
    title: '翻看一页以前的回忆册',
    subtitle: '随便翻翻之前留下的小记录，不用补写。',
    iconId: 'memory-map',
    category: 'note',
    actionRoute: 'memory-book',
    actionLabel: '看回忆册',
  },
  {
    id: 'st-notebook-jot',
    title: '在小本本记下一件小事',
    subtitle: '把脑子里惦记的一件待办写下来腾出心思。',
    iconId: 'diary',
    category: 'note',
    actionRoute: 'notebook',
    actionLabel: '打开小本本',
  },
  {
    id: 'st-letter-note',
    title: '写一句晚点再看的便签',
    subtitle: '放进留言盒，等合适的时候再慢慢翻看。',
    iconId: 'diary',
    category: 'note',
    actionRoute: 'memory-book',
    actionLabel: '去留言盒',
  },
  {
    id: 'st-bond-pat',
    title: '回舞台摸摸她的头',
    subtitle: '顺手打个招呼，不需要聊很长。',
    iconId: 'heart-bond',
    category: 'idle',
    actionRoute: 'chat',
    actionLabel: '回舞台',
  },
  {
    id: 'st-trust-done',
    title: '勾掉一件已办妥的小事',
    subtitle: '确认一件收尾的小目标，给自己一点肯定。',
    iconId: 'trust-shield',
    category: 'note',
    actionRoute: 'notebook',
    actionLabel: '打开小本本',
  },
  {
    id: 'st-memory-trace',
    title: '回想一件最近顺心的瞬间',
    subtitle: '哪怕是很小的一点进展，也值得算数。',
    iconId: 'memory-map',
    category: 'note',
    actionRoute: 'memory-book',
    actionLabel: '看回忆册',
  },
  {
    id: 'st-diary-read',
    title: '读一读她写的轻日记',
    subtitle: '看看她今天在手帐里记下了什么。',
    iconId: 'diary',
    category: 'note',
    actionRoute: 'memory-book',
    actionLabel: '看日记',
  },
  {
    id: 'st-bond-focus',
    title: '一起安静专注一刻钟',
    subtitle: '短短一段专注陪伴就够，累了随时停。',
    iconId: 'heart-bond',
    category: 'note',
    actionRoute: 'chat',
    actionLabel: '回舞台',
  },
  {
    id: 'st-trust-tidy',
    title: '收拾一下桌边小角落',
    subtitle: '把常用的东西归位，换个清爽视野。',
    iconId: 'trust-shield',
    category: 'idle',
  },
  {
    id: 'st-memory-plan',
    title: '给自己留一点明天的余白',
    subtitle: '少排一件不紧急的事，让节奏更从容。',
    iconId: 'memory-map',
    category: 'note',
  },
]);

export const SMALL_THING_POOL: readonly SmallThingTemplate[] = Object.freeze([
  ...LANE_A,
  ...LANE_B,
  ...LANE_C,
]);

interface WeeklyEventTemplate {
  readonly id: string;
  readonly title: string;
  readonly description: string;
  readonly iconId: MeijuIconId;
  readonly actionRoute?: SmallThingRoute;
  readonly actionLabel?: string;
}

export const WEEKLY_SMALL_EVENTS: readonly WeeklyEventTemplate[] = Object.freeze([
  {
    id: 'wk-music-salon',
    title: '本周轻听小聚',
    description: '挑个空闲傍晚，完整听完一两首喜欢的曲子，让这一周有个安静的缓冲带。',
    iconId: 'listen-music',
    actionRoute: 'music',
    actionLabel: '打开歌单',
  },
  {
    id: 'wk-board-duel',
    title: '本周棋盘热身',
    description: '在井字棋、五子棋或猜拳里随手挑一局玩玩，纯离线不计胜负压力。',
    iconId: 'board-game',
    actionRoute: 'quiz',
    actionLabel: '去玩一局',
  },
  {
    id: 'wk-memory-stroll',
    title: '本周回忆散步',
    description: '翻看回忆册里最近几天留下的手帐与记录，看看自己稳稳走过的小脚步。',
    iconId: 'memory-map',
    actionRoute: 'memory-book',
    actionLabel: '翻回忆册',
  },
  {
    id: 'wk-story-corner',
    title: '本周故事角',
    description: '花十来分钟读一篇轻故事或走完一段 1v1 冒险，给脑袋换换空气。',
    iconId: 'story-book',
    actionRoute: 'quiz',
    actionLabel: '去小冒险',
  },
  {
    id: 'wk-window-pause',
    title: '本周窗边放空日',
    description: '挑一个不想赶进度的下午，泡杯饮品在窗边歇十分钟，什么也不急着做。',
    iconId: 'window-idle',
  },
  {
    id: 'wk-diary-tidy',
    title: '本周手帐整理',
    description: '看看小本本里哪些承诺已经搞定，把不需要的删掉，轻装进入下一周。',
    iconId: 'diary',
    actionRoute: 'notebook',
    actionLabel: '看小本本',
  },
  {
    id: 'wk-trust-check',
    title: '本周安心收尾',
    description: '给下周留一张短短的留言条，记下最想提醒自己照顾好的一件小事。',
    iconId: 'trust-shield',
    actionRoute: 'memory-book',
    actionLabel: '去留言盒',
  },
  {
    id: 'wk-bond-greeting',
    title: '本周暖心小互动',
    description: '回舞台摸摸她的头，或者一起专注一小段，保持轻松自在的陪伴感。',
    iconId: 'heart-bond',
    actionRoute: 'chat',
    actionLabel: '回舞台',
  },
]);

function resolveProfile(profile?: string): string {
  return (profile ?? contactProfile() ?? '').trim();
}

function getStore(opts?: SmallThingsStorageOptions) {
  if (!resolveProfile(opts?.profile)) return null;
  if (opts?.storage !== undefined) return opts.storage;
  try { return globalThis.localStorage ?? null; }
  catch { return null; }
}

// 独立存储仅保留最近推荐过的模板。完成与否始终由 companion 的活动快照决定。
export function loadSmallThingsState(opts?: SmallThingsStorageOptions): {
  state: SmallThingsPersistedState;
  recovered: boolean;
} {
  const empty: SmallThingsPersistedState = { version: 1, recentQueue: [] };
  try {
    const raw = getStore(opts)?.getItem(STORAGE_PREFIX + resolveProfile(opts?.profile));
    if (raw == null) return { state: empty, recovered: false };
    const data = JSON.parse(raw);
    if (data?.version === 1 && Array.isArray(data.recentQueue)) {
      const recentQueue: SmallThingRecentRecord[] = [];
      for (const item of data.recentQueue.slice(-MAX_RECENT_QUEUE)) {
        if (validDay(item?.day) && SMALL_THING_POOL.some(t => t.id === item.id)) {
          recentQueue.push({ id: item.id, day: item.day });
        }
      }
      return { state: { version: 1, recentQueue }, recovered: false };
    }
  } catch { /* 损坏时按本地日期重新推荐 */ }
  return { state: empty, recovered: true };
}

export function markSmallThingsShown(day: string, opts?: SmallThingsStorageOptions) {
  const store = getStore(opts);
  if (!store || !validDay(day) || !getPrefs().smallThings) return;
  const { recentQueue } = loadSmallThingsState(opts).state;
  const todays = pickDailySmallThings(day, { recentQueue });
  if (todays.every(t => recentQueue.some(r => r.day === day && r.id === t.id))) return;
  const next = [
    ...recentQueue.filter(r => r.day !== day),
    ...todays.map(t => ({ day, id: t.id })),
  ].slice(-MAX_RECENT_QUEUE);
  try {
    store.setItem(STORAGE_PREFIX + resolveProfile(opts?.profile), JSON.stringify({ version: 1, recentQueue: next }));
    smallThingsRevision.value++;
  } catch { /* 日期轮换本身也能保证七天内不重复。 */ }
}

function posMod(n: number, mod: number): number {
  return ((n % mod) + mod) % mod;
}

/** 计算本地日对应的 ISO 周标识（如 2027-W01），纯 UTC 日历运算避免夏令时偏差 */
export function getIsoWeekKey(day: string): string {
  if (!validDay(day)) return '';
  const [y, m, d] = day.split('-').map(Number);
  const dt = new Date(Date.UTC(y, m - 1, d));
  const dayNum = dt.getUTCDay() || 7; // 周一=1 .. 周日=7
  dt.setUTCDate(dt.getUTCDate() + 4 - dayNum);
  const isoYear = dt.getUTCFullYear();
  const yearStart = new Date(Date.UTC(isoYear, 0, 1));
  const weekNo = Math.ceil(((dt.getTime() - yearStart.getTime()) / 86_400_000 + 1) / 7);
  return `${isoYear}-W${String(weekNo).padStart(2, '0')}`;
}

function resolveDay(opts?: { now?: Date | number; localDayOverride?: string }): string {
  if (opts?.localDayOverride && validDay(opts.localDayOverride.trim())) {
    return opts.localDayOverride.trim();
  }
  const nowDate =
    opts?.now instanceof Date
      ? opts.now
      : typeof opts?.now === 'number' && Number.isFinite(opts.now)
        ? new Date(opts.now)
        : new Date();
  return localDay(nowDate);
}

/**
 * 纯函数：按本地日期确定性从三条平衡池抽取 3 件每日小事，并尊重最近使用队列的 7 天去重冷却。
 */
export function pickDailySmallThings(
  day: string,
  opts: { recentQueue?: readonly SmallThingRecentRecord[]; dedupDays?: number } = {},
): SmallThingTemplate[] {
  if (!validDay(day)) return [];
  const dayIndex = diffCalendarDays(EPOCH_DAY, day) ?? 0;
  const dedupDays = Math.max(1, opts.dedupDays ?? SMALL_THING_DEDUP_DAYS);

  // 收集在过去 [1, dedupDays] 天内已用过的小事 ID（忽略同一天，保证当天多次调用幂等稳定）
  const coolingIds = new Set<string>();
  for (const rec of opts.recentQueue ?? []) {
    const gap = diffCalendarDays(rec.day, day);
    if (gap !== null && gap >= 1 && gap <= dedupDays) {
      coolingIds.add(rec.id);
    }
  }

  const pickFromLane = (lane: readonly SmallThingTemplate[], offsetSeed: number): SmallThingTemplate => {
    const baseIdx = posMod(dayIndex + offsetSeed, lane.length);
    for (let step = 0; step < lane.length; step++) {
      const candidate = lane[(baseIdx + step) % lane.length];
      if (!coolingIds.has(candidate.id)) return candidate;
    }
    return lane[baseIdx];
  };

  return [
    pickFromLane(LANE_A, 0),
    pickFromLane(LANE_B, 3),
    pickFromLane(LANE_C, 5),
  ];
}

/** 获取当日完整的「每日三件小事 + 每周小事件 + 节日限定」视图数据 */
export function getSmallThingsBundle(
  opts: SmallThingsStorageOptions & {
    now?: Date | number;
    localDayOverride?: string;
    enabled?: boolean;
    iconAvailable?: (path: string) => boolean;
  } = {},
): SmallThingsBundle {
  const day = resolveDay(opts);
  const weekKey = getIsoWeekKey(day);
  const enabled = opts.enabled ?? getPrefs().smallThings;
  const { state, recovered } = loadSmallThingsState(opts);

  if (!enabled) {
    return {
      enabled: false,
      day,
      weekKey,
      daily: [],
      weekly: null,
      festival: null,
      recovered,
    };
  }

  const pickedDaily = pickDailySmallThings(day, { recentQueue: state.recentQueue });
  const profile = resolveProfile(opts.profile);
  const snapshot = profile && profile === contactProfile() ? currentCompanionState() : undefined;
  const done = new Set(snapshot?.smallThingIds);
  for (const activity of validActivities(snapshot?.activities ?? [])) {
    if (activity.kind === 'egg' && activity.result === 1) done.add(activity.id);
  }
  const hidden = currentHiddenTimelineIds(profile);
  const status = (id: string) => ({
    completed: done.has(id),
    // 删掉的活动 ID 仍受宿主幂等保护，不能继续提供无法成功的完成按钮。
    removed: !done.has(id) && hidden.has('activity:' + id),
  });
  const daily: DailySmallThingItem[] = pickedDaily.map((tpl) => ({
    ...tpl,
    day,
    ...status(`smallthing-${day}-${tpl.id}`),
    icon: resolveMeijuIcon(tpl.iconId, { iconAvailable: opts.iconAvailable }),
  }));

  // 以周一为锚点连续轮换，跨 ISO 年也不会连续两周选到同一事件。
  const weekIdx = posMod(Math.floor((diffCalendarDays('2020-01-06', day) ?? 0) / 7), WEEKLY_SMALL_EVENTS.length);
  const weekTpl = WEEKLY_SMALL_EVENTS[weekIdx];
  const weekly: WeeklySmallEvent = {
    ...weekTpl,
    weekKey,
    icon: resolveMeijuIcon(weekTpl.iconId, { iconAvailable: opts.iconAvailable }),
    ...status(`smallthing-weekly-${weekKey}-${weekTpl.id}`),
  };

  // 节日限定直接复用 anniversary.getActiveFestival，绝不另建第二套节日表
  const activeFest = getActiveFestival(day);
  const festival: FestivalSmallEvent | null = activeFest
    ? {
        id: `fest-${activeFest.id}`,
        festivalId: activeFest.id,
        day,
        name: activeFest.name,
        title: activeFest.title,
        description: activeFest.line,
        iconId: activeFest.skinHint === 'christmas' ? 'heart-bond' : 'diary',
        icon: resolveMeijuIcon(activeFest.skinHint === 'christmas' ? 'heart-bond' : 'diary', {
          iconAvailable: opts.iconAvailable,
        }),
        ...status(`smallthing-festival-${activeFest.id}`),
      }
    : null;

  return {
    enabled: true,
    day,
    weekKey,
    daily,
    weekly,
    festival,
    recovered,
  };
}

export type SmallThingTargetScope = 'daily' | 'weekly' | 'festival';

// 小事只证明用户点了完成或收下纪念，不能据此断言听歌、下棋等已经结算。
export function describeSmallThing(id: string, day: string): string {
  if (id.startsWith('smallthing-festival-')) {
    const festival = getActiveFestival(day);
    return festival && id === 'smallthing-festival-' + festival.id
      ? '收下了「' + festival.title + '」纪念' : '收下了节日纪念';
  }
  if (id.startsWith('smallthing-weekly-')) {
    const key = getIsoWeekKey(day);
    const event = WEEKLY_SMALL_EVENTS.find(e => id === 'smallthing-weekly-' + key + '-' + e.id);
    return event ? '标记完成「' + event.title + '」' : '标记完成本周小事件';
  }
  const task = SMALL_THING_POOL.find(t => id === 'smallthing-' + day + '-' + t.id);
  return task ? '标记完成「' + task.title + '」' : '标记完成一件每日小事';
}

export interface CompleteSmallThingInput extends SmallThingsStorageOptions {
  scope: SmallThingTargetScope;
  /** daily: item.id；weekly: weekly.id；festival: festival.festivalId */
  id: string;
  now?: Date | number;
  localDayOverride?: string;
  enabled?: boolean;
}

export interface CompleteSmallThingResult {
  ok: boolean;
  newlyCompleted: boolean;
  activityId?: string;
  reason?: 'disabled' | 'invalid-target' | 'already-completed' | 'unavailable' | 'not-recorded';
}

/** 只接受当前档案当天展示的目标。等唯一活动账本确认写入后再显示完成和加分。 */
export async function completeSmallThing(input: CompleteSmallThingInput): Promise<CompleteSmallThingResult> {
  const reject = (reason: CompleteSmallThingResult['reason']): CompleteSmallThingResult =>
    ({ ok: false, newlyCompleted: false, reason });
  if (input.enabled === false || !getPrefs().smallThings) return reject('disabled');
  const profile = resolveProfile(input.profile);
  const snapshot = currentCompanionState();
  if (!profile || profile !== contactProfile() || !snapshot?.revision || snapshot.paused || snapshot.closed) {
    return reject('unavailable');
  }
  const at = input.now instanceof Date ? +input.now : input.now ?? Date.now();
  const day = localDay(new Date(at));
  if (!validDay(day) || !Number.isSafeInteger(at) || at <= 0 ||
      (input.localDayOverride !== undefined && input.localDayOverride !== day)) return reject('invalid-target');

  const bundle = getSmallThingsBundle({ ...input, now: at, profile });
  let activityId: string;
  if (input.scope === 'daily' && bundle.daily.some(t => t.id === input.id)) {
    activityId = `smallthing-${day}-${input.id}`;
  } else if (input.scope === 'weekly' && bundle.weekly && bundle.weekly.id === input.id) {
    activityId = `smallthing-weekly-${bundle.weekKey}-${input.id}`;
  } else if (input.scope === 'festival' && bundle.festival && bundle.festival.festivalId === input.id) {
    activityId = `smallthing-festival-${input.id}`;
  } else {
    return reject('invalid-target');
  }

  const alreadyCompleted = (): CompleteSmallThingResult =>
    ({ ok: true, newlyCompleted: false, activityId, reason: 'already-completed' });
  if (snapshot.smallThingIds?.includes(activityId) || snapshot.activities?.some(a => a.id === activityId)) {
    return alreadyCompleted();
  }
  if (currentHiddenTimelineIds(profile).has('activity:' + activityId)) return reject('not-recorded');
  const saved = await recordActivity('egg', activityId, 1, at);
  if (profile !== contactProfile()) return reject('unavailable');
  if (!saved) {
    return currentCompanionState()?.activities?.some(a => a.id === activityId)
      ? alreadyCompleted() : reject('not-recorded');
  }
  await awardRelationshipEvent({ type: 'small-thing', sourceId: activityId, at, profile, storage: input.storage });
  return { ok: true, newlyCompleted: true, activityId };
}
