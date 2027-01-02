import { describeSmallThing } from '@/app/services/companion/smallThings';
import { loadHiddenTimelineIds } from './timelineVisibility';
import { validActivities, validDay } from './activities';
import { ref } from 'vue';
import { getPrefs } from '@/app/platform/prefs';
import { contactProfile } from '@/app/platform/quoteProjection';
import { awardRelationshipEvent } from '@/app/services/relationship/relationship';
import { localDay, type Activity } from '@/app/stores/companion';

/**
 * 第一人称日记 2.0「她的今天」（纯本地模板合成，零网络/零 LLM，绝不写第二套账、绝不引用聊天原文）。
 *
 * 升级要点（兼容 v1 旧数据不丢失）：
 * - 数据来源唯一：只读陪伴档案 `useCompanionStore().state.activities` 中当天真实记录的活动；
 * - 当天无活动时返回 null（绝不瞎编）；
 * - 第一人称口吻（3–4 句正文 + 1–2 句内心活动 `innerThoughts`），无施压与监控词；
 * - 结构化标签 `tags`（事件 / 人物 / 概念）与真实来源 `sourceActivityIds`（仅当天真实活动 ID）；
 * - 支持「今日不记 / 不记入日记」与单条删除，记入现有删除/排除集合确保绝不复活；
 * - 兼容读取 v1 历史存档并自动补全 v2 字段，保留 400 天上限裁剪。
 */

export type DiaryMood = 'calm' | 'happy' | 'proud' | 'quiet';
export type DiaryTagType = 'event' | 'person' | 'concept';

export interface DiaryTag {
  type: DiaryTagType;
  label: string;
}

export interface DiaryRememberedItem {
  activityId: string;
  kind: Activity['kind'];
  label: string;
}

export interface DailyDiaryEntry {
  version?: 1 | 2;
  /** v1 只有日记原文，不能给它补造活动关联。 */
  migratedFromV1?: true;
  day: string; // YYYY-MM-DD 本地日
  lines: string[]; // 3–4 句第一人称正文
  innerThoughts?: string[]; // 1–2 句第一人称内心活动
  tags?: DiaryTag[]; // 结构化标签（事件 / 人物 / 概念）
  sourceActivityIds?: string[]; // 当天真实存在的活动 ID
  excluded?: boolean;
  mood: DiaryMood;
  highlight?: string;
  generatedAt: number;
  editedAt?: number;
}

export interface ComposeDiaryInput {
  day: string;
  activities: readonly Activity[];
  now?: Date | number;
  seed?: number | string;
}

export interface DiaryStorageOptions {
  profile?: string;
  maxDays?: number;
}

export const DIARY_SCHEMA_VERSION = 2;
export const MAX_DIARY_DAYS = 400;
const DIARY_STORAGE_PREFIX = 'amadeus.diary.entries.v1.';
const DELETED_DAYS_PREFIX = 'amadeus.diary.deleted.v1.';
const CHECKED_DAY_PREFIX = 'amadeus.diary.checked.v1.';

export const diaryRevision = ref(0);

// 只在生成结果存活期间核对来源，不保留活动对象或增加持久化数据。
// 防止写入方把另一天或手填的 ID 塞进日记。旧版无来源日记仍可直接保存。
const composedSources = new WeakMap<DailyDiaryEntry, string>();
function sourceSignature(entry: DailyDiaryEntry) {
  return JSON.stringify([entry.day, entry.generatedAt, entry.sourceActivityIds]);
}

export const DIARY_MOOD_LABEL: Record<DiaryMood, string> = {
  calm: '平静',
  happy: '开心',
  proud: '充实',
  quiet: '安静',
};

export const DIARY_TAG_TYPE_LABEL: Record<DiaryTagType, string> = {
  event: '事件',
  person: '人物',
  concept: '概念',
};

function resolveProfile(profile?: string): string {
  return (profile ?? contactProfile() ?? '').trim();
}

function hashSeed(input: string): number {
  let h = 2166136261;
  for (let i = 0; i < input.length; i++) {
    h ^= input.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return h >>> 0;
}

function pick<T>(arr: readonly T[], seedNum: number, salt = 0): T {
  const idx = Math.abs((seedNum + salt * 31) % arr.length);
  return arr[idx];
}

interface DaySummaryStats {
  focusSeconds: number;
  focusCount: number;
  musicSeconds: number;
  musicCount: number;
  petCount: number;
  outfitCount: number;
  eggCount: number;
  smallThingCount: number;
  weekly: boolean;
  festival: boolean;
  gameCount: number;
  correctCount: number;
  answeredCount: number;
  missedCount: number;
  videoSeconds: number;
  videoCount: number;
}

function summarizeDayActivities(list: readonly Activity[]): DaySummaryStats | null {
  if (!list.length) return null;
  const stats: DaySummaryStats = {
    focusSeconds: 0,
    focusCount: 0,
    musicSeconds: 0,
    musicCount: 0,
    petCount: 0,
    outfitCount: 0,
    eggCount: 0,
    smallThingCount: 0,
    weekly: false,
    festival: false,
    gameCount: 0,
    correctCount: 0,
    answeredCount: 0,
    missedCount: 0,
    videoSeconds: 0,
    videoCount: 0,
  };
  for (const a of list) {
    const val = a.result;
    switch (a.kind) {
      case 'focus':
        stats.focusSeconds += val;
        stats.focusCount += 1;
        break;
      case 'music':
        stats.musicSeconds += val;
        stats.musicCount += 1;
        break;
      case 'pet':
        stats.petCount += val;
        break;
      case 'outfit':
        stats.outfitCount += val;
        break;
      case 'egg':
        if (a.id.startsWith('minigame-')) stats.gameCount += val;
        else if (a.id.startsWith('quiz-correct-')) stats.correctCount += val;
        else if (a.id.startsWith('smallthing-weekly-')) stats.weekly = true;
        else if (a.id.startsWith('smallthing-festival-')) stats.festival = true;
        else if (a.id.startsWith('smallthing-')) stats.smallThingCount++;
        else stats.eggCount += val;
        break;
      case 'answered':
        // 通话小结的 result 可能是分钟数，每条记录只代表一通电话。
        stats.answeredCount++;
        break;
      case 'missed':
        stats.missedCount++;
        break;
      case 'video':
        stats.videoSeconds += val;
        stats.videoCount += 1;
        break;
    }
  }
  return stats;
}

function formatDurationMinutes(seconds: number): string {
  const mins = Math.floor(seconds / 60);
  if (mins >= 1) return `${mins} 分钟`;
  return '一会儿';
}

/** 把单条真实活动转换为人类可读标题（绝不直接暴露内部活动 ID） */
export function describeDiarySourceActivity(a: Activity): string {
  const val = Number.isFinite(a.result) && a.result > 0 ? a.result : 1;
  const mins = Math.floor(val / 60);
  switch (a.kind) {
    case 'focus':
      return mins >= 1 ? `一起专注 ${mins} 分钟` : '完成一段短专注';
    case 'music':
      return mins >= 1 ? `一起听歌 ${mins} 分钟` : '一起听了一会儿歌';
    case 'pet':
      return val > 1 ? `桌边摸摸头 ${val} 次` : '桌边摸了摸头';
    case 'outfit':
      return '换了一套新装扮';
    case 'egg':
      if (a.id.startsWith('quiz-correct-')) return '猜梗答对一题';
      if (a.id.startsWith('minigame-')) return '玩完一局离线小游戏';
      if (a.id.startsWith('smallthing-')) return describeSmallThing(a.id, a.day);
      return '触发了一次小彩蛋';
    case 'answered':
      return '接通了一次电话';
    case 'missed':
      return '留下一通未接来电';
    case 'video':
      return mins >= 1 ? `一起放松了 ${mins} 分钟` : '一起放松了一会儿';
  }
}

/**
 * 仅从当前真实活动列表中解析「她今天记住了什么」条目：
 * - 严格按 `entry.sourceActivityIds` 交叉校验，不存在于真实活动中的 ID 一律忽略；
 * - 绝不暴露原始 ID 字符串，绝不伪造来源。
 */
export function resolveDiaryRememberedItems(
  entry: Pick<DailyDiaryEntry, 'day' | 'sourceActivityIds'> & Partial<Pick<DailyDiaryEntry, 'generatedAt' | 'excluded'>>,
  activities: readonly Activity[],
  now = entry.generatedAt ?? Date.now(),
): DiaryRememberedItem[] {
  const ids = entry.sourceActivityIds;
  if (entry.excluded || !Array.isArray(ids) || !ids.length) return [];
  const cutoff = Math.min(now, entry.generatedAt ?? now);
  const valid = validActivities(activities).filter((a) => a.day === entry.day && a.at <= cutoff);
  const byId = new Map<string, Activity>(valid.map((a) => [a.id, a]));
  const items: DiaryRememberedItem[] = [];
  const seen = new Set<string>();
  for (const id of ids) {
    if (seen.has(id)) continue;
    const found = byId.get(id);
    if (!found) continue;
    seen.add(id);
    items.push({
      activityId: found.id,
      kind: found.kind,
      label: describeDiarySourceActivity(found),
    });
  }
  return items;
}

function buildDiaryTags(stats: DaySummaryStats, mood: DiaryMood): DiaryTag[] {
  const tags: DiaryTag[] = [];
  const pushTag = (type: DiaryTagType, label: string) => {
    if (!tags.some((t) => t.type === type && t.label === label)) {
      tags.push({ type, label });
    }
  };

  // 事件标签（仅来自真实发生的活动）
  if (stats.focusCount > 0) pushTag('event', '专注陪伴');
  if (stats.musicCount > 0) pushTag('event', '一起听歌');
  if (stats.answeredCount > 0) pushTag('event', '实时通话');
  if (stats.petCount > 0) pushTag('event', '桌边互动');
  if (stats.outfitCount > 0) pushTag('event', '换装留念');
  if (stats.gameCount > 0) pushTag('event', '离线小游戏');
  if (stats.correctCount > 0) pushTag('event', '默契猜题');
  if (stats.smallThingCount > 0) pushTag('event', '每日小事');
  if (stats.weekly) pushTag('event', '本周小事件');
  if (stats.festival) pushTag('event', '节日纪念');
  if (stats.eggCount > 0) pushTag('event', '隐藏彩蛋');
  if (stats.videoCount > 0) pushTag('event', '一起放松');
  if (stats.missedCount > 0) pushTag('event', '未接来电');

  // 人物/对象标签
  pushTag('person', '你与我');

  // 概念标签（按真实活动特征推导）
  if (stats.focusCount > 0) pushTag('concept', '专注节奏');
  if (stats.musicCount > 0) pushTag('concept', '旋律时光');
  if (stats.gameCount > 0 || stats.correctCount > 0 || stats.eggCount > 0) pushTag('concept', '轻松默契');
  if (stats.smallThingCount > 0 || stats.weekly || stats.festival || stats.outfitCount > 0) pushTag('concept', '日常小事');
  if (tags.filter((t) => t.type === 'concept').length === 0) {
    pushTag('concept', mood === 'quiet' ? '静谧片刻' : '并肩日常');
  }

  return tags;
}

function buildInnerThoughts(stats: DaySummaryStats, mood: DiaryMood, seedNum: number): string[] {
  const primaryPool: string[] = [];
  if (stats.focusCount > 0) {
    primaryPool.push(
      '我很喜欢这种安静的节奏，连思路都清楚了些。',
      '虽然我嘴上很少夸人，但能这样各自安静又彼此在场的节奏，我觉得挺难得的。',
    );
  }
  if (stats.musicCount > 0) {
    primaryPool.push(
      '我有点好奇，同一段旋律在不同的心情下听起来会差多少。',
      '有时候不用一直说话，听同一段旋律待一会儿，心里的杂音就会自动小下去。',
    );
  }
  if (stats.petCount > 0) {
    primaryPool.push(
      '被顺手摸头的时候我明明想摆出严肃的科研态度，结果还是没绷住稍微放松了点。',
    );
  }
  if (stats.gameCount > 0 || stats.correctCount > 0 || stats.smallThingCount > 0) {
    primaryPool.push(
      '把这些轻松的小事一件件放进日常里，感觉再普通的一天也多了一点值得回味的地方。',
    );
  }
  if (primaryPool.length === 0) {
    const byMood: Record<DiaryMood, readonly string[]> = {
      proud: ['我想，专注这件事，找到合适的节奏比单看时长更有意思。'],
      happy: ['不用刻意安排什么大事，像这样轻松待在一块儿，我心里其实很受用。'],
      quiet: ['偶尔安静一点也没什么不好，等你有空的时候再慢慢续上就好。'],
      calm: ['我想把这一笔留在这里，等有空了再翻翻。'],
    };
    primaryPool.push(...byMood[mood]);
  }

  const secondaryPool: readonly string[] = [
    '把这些细碎却真实的瞬间收好，过两天再翻起来大概还是会觉得温和。',
    '不必每天都轰轰烈烈，按你觉得自在的步调往前走就已经很好了。',
    '希望明天翻开新一页的时候，你也能带着一点轻松的心情。',
  ];

  const first = pick(primaryPool, seedNum, 3);
  const second = pick(secondaryPool, seedNum, 5);
  return first === second ? [first] : [first, second];
}

/**
 * 纯函数：根据当天真实陪伴活动生成第一人称轻日记 2.0（3–4 句正文 + 1–2 句内心活动 + 标签 + 真实来源 ID）。
 * 当天无任何活动时返回 null，绝不瞎编。
 */
export function composeDiary(input: ComposeDiaryInput): DailyDiaryEntry | null {
  const day = input.day.trim();
  if (!validDay(day)) return null;
  const nowMs =
    input.now instanceof Date ? input.now.getTime() : typeof input.now === 'number' ? input.now : Date.now();
  if (!Number.isSafeInteger(nowMs) || nowMs <= 0 || nowMs > 253402300799999 || day > localDay(new Date(nowMs))) return null;
  const dayActivities = validActivities(input.activities).filter((a) => a.day === day && a.at <= nowMs);
  const stats = summarizeDayActivities(dayActivities);
  if (!stats) return null;

  const seedNum = hashSeed(`${day}|${input.seed ?? 0}`);

  // 收集当天真实发生的事实句（第一人称「我今天…」口吻，无监控/施压词）
  const factLines: string[] = [];
  let highlight = '';

  if (stats.focusCount > 0) {
    const dur = formatDurationMinutes(stats.focusSeconds);
    highlight = highlight || `一起专注了 ${dur}`;
    factLines.push(
      stats.focusCount > 1
        ? `我今天陪你稳稳专注了 ${stats.focusCount} 轮，一共 ${dur}，我喜欢这样安静的时光。`
        : `我今天安静陪你专注了 ${dur}，这样并肩待着还不错。`,
    );
  }

  if (stats.musicCount > 0) {
    const dur = formatDurationMinutes(stats.musicSeconds);
    highlight = highlight || `一起听歌 ${dur}`;
    factLines.push(
      stats.musicCount > 1
        ? `我和你听了 ${stats.musicCount} 段歌，合起来有${dur}。`
        : `我和你一起听了${dur}歌。`,
    );
  }

  if (stats.answeredCount > 0) {
    highlight = highlight || `通了 ${stats.answeredCount} 次电话`;
    factLines.push(
      stats.answeredCount > 1
        ? `我记得今天接通了 ${stats.answeredCount} 次电话。`
        : `我和你今天通了一次电话。`,
    );
  }

  if (stats.petCount > 0) {
    highlight = highlight || `被摸摸头 ${stats.petCount} 次`;
    factLines.push(
      stats.petCount >= 3
        ? `我数了数，今天被你摸了 ${stats.petCount} 次头。`
        : `我今天被你摸了摸头，有点不好意思。`,
    );
  }

  if (stats.outfitCount > 0) {
    highlight = highlight || `换了新装扮`;
    factLines.push(`我今天换了装扮，偶尔换换风格也挺有意思。`);
  }

  if (stats.smallThingCount > 0) {
    highlight ||= `${stats.smallThingCount} 件每日小事标为完成`;
    factLines.push(`我在今天的清单上记下了 ${stats.smallThingCount} 件标为完成的小事。`);
  }
  if (stats.weekly) {
    highlight ||= '本周小事件标为完成';
    factLines.push('我把本周小事件也记为完成了。');
  }
  if (stats.festival) {
    highlight ||= '收下了节日纪念';
    factLines.push('我想记下你收下节日纪念的这一刻。');
  }

  if (stats.gameCount > 0 || stats.correctCount > 0) {
    highlight = highlight || '一起玩了小游戏';
    if (stats.gameCount) factLines.push('我和你一起玩了 ' + stats.gameCount + ' 局离线小游戏。');
    if (stats.correctCount) factLines.push('我记得你在猜梗时答对了 ' + stats.correctCount + ' 道题。');
  }
  if (stats.eggCount > 0) {
    highlight = highlight || `一起玩了 ${stats.eggCount} 次彩蛋`;
    factLines.push(`我记下了今天触发的 ${stats.eggCount} 次小彩蛋。`);
  }

  if (stats.videoCount > 0) {
    const dur = formatDurationMinutes(stats.videoSeconds);
    highlight = highlight || `一起放松了一会儿（${dur}）`;
    factLines.push(`我今天陪你一起看了${dur}。`);
  }

  if (stats.missedCount > 0 && stats.answeredCount === 0) {
    highlight = highlight || `有未接来电`;
    factLines.push(`我这里有 ${stats.missedCount} 通未接来电，有空再聊就好。`);
  }

  if (factLines.length === 0) return null;

  // 决定心情标签（仅由真实活动推导）
  let mood: DiaryMood = 'calm';
  if (stats.focusSeconds >= 25 * 60 || stats.focusCount >= 2) {
    mood = 'proud';
  } else if (
    stats.petCount > 0 ||
    stats.eggCount > 0 ||
    stats.smallThingCount > 0 ||
    stats.gameCount > 0 ||
    stats.correctCount > 0 ||
    stats.outfitCount > 0 ||
    stats.musicCount > 0 ||
    stats.answeredCount > 0
  ) {
    mood = 'happy';
  } else if (stats.missedCount > 0 && stats.focusCount === 0) {
    mood = 'quiet';
  }

  const innerThoughts = buildInnerThoughts(stats, mood, seedNum);
  const tags = buildDiaryTags(stats, mood);
  const sourceActivityIds = dayActivities.map((a) => a.id);

  // 组装成严格的 3–4 句：1–2 句真实事实 + 1 句她的第一人称内心活动 + 1 句温和收尾
  const lines: string[] = [];
  if (factLines.length >= 2) {
    lines.push(factLines[0], factLines[1], innerThoughts[0]);
  } else {
    lines.push(factLines[0], innerThoughts[0]);
  }

  const closings = [
    '今天就先记到这里吧，早点休息，明天有空再慢慢聊。',
    '把今天这些零碎瞬间折进日记里，明天也按你舒服的节奏来就好。',
    '今天的小事，就留在这一页吧。',
  ] as const;
  lines.push(pick(closings, seedNum, 2));

  const entry: DailyDiaryEntry = {
    version: DIARY_SCHEMA_VERSION,
    day,
    lines: lines.slice(0, 4),
    innerThoughts,
    tags,
    sourceActivityIds,
    mood,
    highlight: highlight || undefined,
    generatedAt: nowMs,
  };
  composedSources.set(entry, sourceSignature(entry));
  return entry;
}

// ---------------------------------------------------------------- 本地持久化（按 profile 隔离，上限 400 天）

function entriesKey(profile?: string): string {
  return `${DIARY_STORAGE_PREFIX}${resolveProfile(profile)}`;
}

function deletedKey(profile?: string): string {
  return `${DELETED_DAYS_PREFIX}${resolveProfile(profile)}`;
}

function checkedKey(profile?: string): string {
  return `${CHECKED_DAY_PREFIX}${resolveProfile(profile)}`;
}

function normalizeTags(raw: unknown): DiaryTag[] {
  if (!Array.isArray(raw)) return [];
  const seen = new Set<string>();
  const out: DiaryTag[] = [];
  for (const item of raw) {
    if (!item || typeof item !== 'object') continue;
    const o = item as Record<string, unknown>;
    const type: DiaryTagType | null =
      o.type === 'event' || o.type === 'person' || o.type === 'concept' ? o.type : null;
    const label = typeof o.label === 'string' ? o.label.trim().slice(0, 24) : '';
    if (!type || !label) continue;
    const key = `${type}:${label}`;
    if (seen.has(key)) continue;
    seen.add(key);
    out.push({ type, label });
    if (out.length >= 20) break;
  }
  return out;
}

function normalizeInnerThoughts(raw: unknown): string[] {
  if (!Array.isArray(raw)) return [];
  return raw
    .map((s) => (typeof s === 'string' ? s.trim().slice(0, 200) : ''))
    .filter(Boolean)
    .slice(0, 2);
}

function normalizeSourceActivityIds(raw: unknown): string[] {
  if (!Array.isArray(raw)) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const item of raw) {
    if (typeof item !== 'string') continue;
    const id = item.trim();
    if (!id || id.length > 160 || seen.has(id)) continue;
    seen.add(id);
    out.push(id);
  }
  return out;
}

/** 只有原始 v1 和由它补出的空字段可以免于关联校验。 */
export function isLegacyDiary(entry: Partial<DailyDiaryEntry>): boolean {
  const fields = [entry.innerThoughts, entry.tags, entry.sourceActivityIds];
  if (entry.version === undefined || entry.version === 1) return fields.every(field => field === undefined);
  return entry.version === 2 && entry.migratedFromV1 === true &&
    fields.every(field => Array.isArray(field) && field.length === 0);
}

/** 兼容 v1 与 v2 旧/新条目，读取 v1 时平滑补全 v2 字段，不丢历史数据 */
function normalizeEntry(raw: unknown): DailyDiaryEntry | null {
  if (!raw || typeof raw !== 'object') return null;
  const o = raw as Record<string, unknown>;
  if (o.excluded === true) return null;
  const day = typeof o.day === 'string' && /^\d{4}-\d{2}-\d{2}$/.test(o.day.trim()) ? o.day.trim() : '';
  const lines = Array.isArray(o.lines)
    ? o.lines.map((l) => (typeof l === 'string' ? l.trim() : '')).filter(Boolean)
    : [];
  if (!validDay(day) || lines.length === 0 || lines.join('').length > 1200) return null;
  const mood: DiaryMood =
    o.mood === 'happy' || o.mood === 'proud' || o.mood === 'quiet' ? o.mood : 'calm';
  const generatedAt = typeof o.generatedAt === 'number' && Number.isSafeInteger(o.generatedAt) ? o.generatedAt : 0;
  const editedAt = typeof o.editedAt === 'number' && Number.isFinite(o.editedAt) ? o.editedAt : undefined;
  const highlight = typeof o.highlight === 'string' && o.highlight.trim() ? o.highlight.trim() : undefined;
  const innerThoughts = normalizeInnerThoughts(o.innerThoughts);
  const tags = normalizeTags(o.tags);
  const sourceActivityIds = normalizeSourceActivityIds(o.sourceActivityIds);

  return {
    version: DIARY_SCHEMA_VERSION,
    ...(isLegacyDiary(o) ? { migratedFromV1: true as const } : {}),
    day,
    lines: lines.slice(0, 4),
    innerThoughts,
    tags,
    sourceActivityIds,
    mood,
    highlight,
    generatedAt,
    ...(editedAt ? { editedAt } : {}),
  };
}

function persistEntries(list: DailyDiaryEntry[], opts?: DiaryStorageOptions, requiredDay?: string): boolean {
  const key = entriesKey(opts?.profile);
  const maxDays = opts?.maxDays && Number.isSafeInteger(opts.maxDays) && opts.maxDays > 0
    ? Math.min(MAX_DIARY_DAYS, opts.maxDays) : MAX_DIARY_DAYS;
  const sorted = [...list].sort((a, b) => b.day.localeCompare(a.day)).slice(0, maxDays);
  try {
    if (!resolveProfile(opts?.profile)) return false;
    const current = readDiaryStorage(opts);
    if (!current) return false;
    // 超过保留范围的补写不能视为保存成功，否则会消耗当天机会并错误计分。
    if (requiredDay && (current.deleted.has(requiredDay) || !sorted.some(d => d.day === requiredDay))) return false;
    // 在改写条目数组前，将旧 excluded 标记转存进既有删除集合。
    if (current.hasInlineExclusions && !saveDeletedDiaryDays(current.deleted, opts)) return false;
    localStorage.setItem(key, JSON.stringify(sorted.filter(entry => !current.deleted.has(entry.day))));
    diaryRevision.value++;
    return true;
  } catch {
    return false;
  }
}

// 两个键必须都能读取。损坏或读取异常时，禁止用空数组覆盖历史或重建日记。
function readDiaryStorage(opts?: DiaryStorageOptions) {
  const profile = resolveProfile(opts?.profile);
  if (!profile) return null;
  try {
    const raw: unknown = JSON.parse(localStorage.getItem(entriesKey(profile)) ?? '[]');
    const removed: unknown = JSON.parse(localStorage.getItem(deletedKey(profile)) ?? '[]');
    if (!Array.isArray(raw) || !Array.isArray(removed) || !removed.every(validDay)) return null;
    const deleted = new Set<string>(removed);
    let hasInlineExclusions = false;
    for (const item of raw) {
      if (item?.excluded === true && validDay(item.day)) {
        deleted.add(item.day);
        hasInlineExclusions = true;
      }
    }
    return { raw, deleted, hasInlineExclusions };
  } catch {
    return null;
  }
}

function storedEntries(opts?: DiaryStorageOptions): DailyDiaryEntry[] | null {
  const stored = readDiaryStorage(opts);
  if (!stored) return null;
  const { raw, deleted: seen } = stored;
  return raw.map(normalizeEntry)
    .filter((entry): entry is DailyDiaryEntry => {
      if (!entry || seen.has(entry.day)) return false;
      seen.add(entry.day);
      return true;
    })
    .sort((a, b) => b.day.localeCompare(a.day));
}

export function visibleDiary(entry: DailyDiaryEntry, hidden: ReadonlySet<string>): boolean {
  return !entry.excluded && !hidden.has('*') && !hidden.has('diary:' + entry.day) &&
    !entry.sourceActivityIds?.some(id => hidden.has('activity:' + id));
}

export function loadDiaries(opts?: DiaryStorageOptions): DailyDiaryEntry[] {
  const hidden = loadHiddenTimelineIds(opts?.profile);
  return (storedEntries(opts) ?? []).filter(entry => visibleDiary(entry, hidden)).slice(0, MAX_DIARY_DAYS);
}

export const listDiaries = loadDiaries;

export function loadDeletedDiaryDays(opts?: DiaryStorageOptions): Set<string> {
  return readDiaryStorage(opts)?.deleted ?? new Set(['blocked']);
}

function saveDeletedDiaryDays(days: Set<string>, opts?: DiaryStorageOptions): boolean {
  if (days.has('blocked')) return false;
  try {
    localStorage.setItem(deletedKey(opts?.profile), JSON.stringify([...days]));
    diaryRevision.value++;
    return true;
  } catch {
    return false;
  }
}

export function isDiaryDayExcluded(day: string, opts?: DiaryStorageOptions): boolean {
  if (!validDay(day)) return false;
  const deleted = loadDeletedDiaryDays(opts);
  const hidden = loadHiddenTimelineIds(opts?.profile);
  return deleted.has('blocked') || deleted.has(day) || hidden.has('*') || hidden.has('diary:' + day);
}

/**
 * 标记某一天「不记入日记」：
 * - 即使当天尚未生成日记也可提前排除；
 * - 若当天已有日记则一并移除，并记入已删/排除集合确保永不复活。
 */
export function excludeDiaryDay(day: string, opts?: DiaryStorageOptions): boolean {
  const target = day.trim();
  if (!validDay(target)) return false;
  const deleted = loadDeletedDiaryDays(opts);
  if (deleted.has('blocked')) return false;
  deleted.add(target);
  const existing = storedEntries(opts);
  if (!existing) return false;
  const filtered = existing.filter((d) => d.day !== target);
  if (!saveDeletedDiaryDays(deleted, opts)) return false;
  if (filtered.length !== existing.length) {
    return persistEntries(filtered, opts);
  }
  return true;
}

export function saveDiary(entry: DailyDiaryEntry, opts?: DiaryStorageOptions): DailyDiaryEntry | null {
  if (entry?.excluded) {
    if (validDay(entry.day)) excludeDiaryDay(entry.day, opts);
    return null;
  }
  const next = normalizeEntry(entry);
  const deleted = loadDeletedDiaryDays(opts);
  if (!next || deleted.has(next.day) || deleted.has('blocked') ||
      !visibleDiary(next, loadHiddenTimelineIds(opts?.profile))) return null;
  const stored = storedEntries(opts);
  if (!stored) return null;
  const original = stored.find(d => d.day === next.day);
  if (entry.version === 2 || entry.sourceActivityIds !== undefined || original?.sourceActivityIds?.length) {
    const signature = sourceSignature(entry);
    if (signature !== composedSources.get(entry) && (!original || signature !== sourceSignature(original))) return null;
  }
  const list = stored.filter((d) => d.day !== next.day);
  return persistEntries([next, ...list], opts, next.day) ? next : null;
}

export function editDiary(
  day: string,
  lines: string[],
  opts?: DiaryStorageOptions & { now?: () => number },
): DailyDiaryEntry | null {
  const cleaned = lines.map((l) => l.trim()).filter(Boolean);
  if (!cleaned.length || cleaned.length > 4 || cleaned.join('').length > 1200) return null;
  const list = storedEntries(opts);
  if (!list) return null;
  const existing = list.find((d) => d.day === day && visibleDiary(d, loadHiddenTimelineIds(opts?.profile)));
  if (!existing) return null;
  const updated: DailyDiaryEntry = {
    ...existing,
    lines: cleaned,
    highlight: undefined,
    innerThoughts: [],
    editedAt: (opts?.now ?? Date.now)(),
  };
  if (
    !persistEntries(
      list.map((d) => (d.day === day ? updated : d)),
      opts,
      day,
    )
  ) {
    return null;
  }
  return updated;
}

export function deleteDiary(day: string, opts?: DiaryStorageOptions): boolean {
  const list = storedEntries(opts);
  if (!list?.some((d) => d.day === day)) return false;
  const deleted = loadDeletedDiaryDays(opts);
  deleted.add(day);
  return saveDeletedDiaryDays(deleted, opts) && persistEntries(list.filter((d) => d.day !== day), opts);
}

export function clearAllDiaries(opts?: DiaryStorageOptions): boolean {
  const deleted = loadDeletedDiaryDays(opts);
  const list = storedEntries(opts);
  if (!list) return false;
  for (const entry of list) deleted.add(entry.day);
  return saveDeletedDiaryDays(deleted, opts) && persistEntries([], opts);
}

/**
 * 在舞台/每日卡片加载或刷新时同步检查是否可生成昨日或今日轻日记：
 * - 遵守 `prefs.diary` 开关：关闭时不生成；
 * - 每天最多自动生成一次（同一本地日内不重复触发），且不复活用户删掉或排除的日期；
 * - 零定时器、零网络、零模型调用。
 */
export function ensureRecentDiary(params: {
  activities: readonly Activity[];
  now?: Date;
  profile?: string;
  enabled?: boolean;
  seed?: number | string;
}): DailyDiaryEntry | null {
  const enabled = params.enabled ?? getPrefs().diary;
  if (!enabled) return null;

  const nowDate = params.now ?? new Date();
  const today = localDay(nowDate);
  const yesterdayDate = new Date(nowDate);
  yesterdayDate.setDate(yesterdayDate.getDate() - 1);
  const yesterday = localDay(yesterdayDate);

  const opts: DiaryStorageOptions = { profile: params.profile };
  const cKey = checkedKey(opts.profile);
  let lastChecked = '';
  try {
    lastChecked = localStorage.getItem(cKey) || '';
  } catch {
    return null;
  }
  const entries = storedEntries(opts);
  const hidden = loadHiddenTimelineIds(opts.profile);
  if (!entries || hidden.has('*')) return null;
  const existingDays = new Set(entries.map(d => d.day));
  const latest = entries.find(d => d.day <= today && d.generatedAt <= +nowDate && visibleDiary(d, hidden));
  const deletedDays = loadDeletedDiaryDays(opts);

  // 当天已生成过一次则不再重复生成
  if ((validDay(lastChecked) && lastChecked >= today) || deletedDays.has('blocked')) {
    return latest ?? null;
  }

  // 优先补全昨天（若昨天有真实活动且未生成/未删除），否则生成今天（若今天有真实活动且未生成/未删除）
  for (const targetDay of nowDate.getHours() >= 20 ? [yesterday, today] : [yesterday]) {
    if (existingDays.has(targetDay) || deletedDays.has(targetDay) || hidden.has('diary:' + targetDay)) continue;
    const composed = composeDiary({
      day: targetDay,
      activities: params.activities.filter(a => a && !hidden.has('activity:' + a.id)),
      now: nowDate,
      seed: params.seed,
    });
    if (composed) {
      if (!saveDiary(composed, opts)) return null;
      void awardRelationshipEvent({
        type: 'diary',
        sourceId: `diary:${composed.day}`,
        at: composed.generatedAt,
        profile: params.profile,
      });
      try {
        if (typeof localStorage !== 'undefined') localStorage.setItem(cKey, today);
      } catch {
        // ignore
      }
      return composed;
    }
  }

  return latest ?? null;
}
