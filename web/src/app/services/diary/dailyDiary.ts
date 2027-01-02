import { validActivities, validDay } from './activities';
import { ref } from 'vue';
import { getPrefs } from '@/app/platform/prefs';
import { contactProfile } from '@/app/platform/quoteProjection';
import { localDay, type Activity } from '@/app/stores/companion';

/**
 * A3「她的今天」——本机轻日记（纯本地模板合成，绝不写第二套账、绝不引用聊天原文、零网络/零 LLM）。
 *
 * 数据来源唯一：只读陪伴档案 `useCompanionStore().state.activities` 中真实记录的活动；
 * 当天无活动时返回 null（绝不瞎编）；文案以第一人称「我今天…」口吻书写，无施压与监控词。
 */

export type DiaryMood = 'calm' | 'happy' | 'proud' | 'quiet';

export interface DailyDiaryEntry {
  day: string; // YYYY-MM-DD 本地日
  lines: string[]; // 3–4 句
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

export const MAX_DIARY_DAYS = 400;
const DIARY_STORAGE_PREFIX = 'amadeus.diary.entries.v1.';
const DELETED_DAYS_PREFIX = 'amadeus.diary.deleted.v1.';
const CHECKED_DAY_PREFIX = 'amadeus.diary.checked.v1.';

export const diaryRevision = ref(0);

export const DIARY_MOOD_LABEL: Record<DiaryMood, string> = {
  calm: '平静',
  happy: '开心',
  proud: '充实',
  quiet: '安静',
};

function resolveProfile(profile?: string): string {
  const p = (profile ?? contactProfile() ?? '').trim();
  return p || 'local';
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
  gameCount: number;
  correctCount: number;
  answeredCount: number;
  missedCount: number;
  videoSeconds: number;
  videoCount: number;
}

function summarizeDay(activities: readonly Activity[], day: string): DaySummaryStats | null {
  const list = activities.filter((a) => a.day === day);
  if (!list.length) return null;
  const stats: DaySummaryStats = {
    focusSeconds: 0,
    focusCount: 0,
    musicSeconds: 0,
    musicCount: 0,
    petCount: 0,
    outfitCount: 0,
    eggCount: 0,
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

/**
 * 纯函数：根据当天真实陪伴活动生成 3–4 句「她视角」轻日记。
 * 当天无任何活动时返回 null，绝不瞎编。
 */
export function composeDiary(input: ComposeDiaryInput): DailyDiaryEntry | null {
  const day = input.day.trim();
  if (!validDay(day)) return null;
  const now = input.now instanceof Date ? +input.now : input.now ?? Date.now();
  const stats = summarizeDay(validActivities(input.activities).filter(a => a.at <= now), day);
  if (!stats) return null;

  const nowMs =
    input.now instanceof Date ? input.now.getTime() : typeof input.now === 'number' ? input.now : Date.now();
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
        ? `今天一起听了 ${stats.musicCount} 段歌（差不多 ${dur}），有旋律在旁边的时候空气都柔和了些。`
        : `今天一起听了一段歌，伴着旋律待了一会儿（约 ${dur}），节奏刚好。`,
    );
  }

  if (stats.answeredCount > 0) {
    highlight = highlight || `通了 ${stats.answeredCount} 次电话`;
    factLines.push(
      stats.answeredCount > 1
        ? `今天接通了 ${stats.answeredCount} 次电话，我想把这一刻记下来。`
        : `今天通了一次电话，我想记住这一刻。`,
    );
  }

  if (stats.petCount > 0) {
    highlight = highlight || `被摸摸头 ${stats.petCount} 次`;
    factLines.push(
      stats.petCount >= 3
        ? `今天你伸手揉了揉我 ${stats.petCount} 次……咳，我才不是多开心，只是勉强允许你多碰两下。`
        : `今天你顺手摸了摸我的头，虽然嘴上有点不好意思，心里其实挺受用的。`,
    );
  }

  if (stats.outfitCount > 0) {
    highlight = highlight || `换了新装扮`;
    factLines.push(`今天还换了一套新装扮，偶尔换换风格站在你桌边，心情也会跟着亮堂一点。`);
  }

  if (stats.gameCount > 0 || stats.correctCount > 0) {
    highlight = highlight || '一起玩了小游戏';
    if (stats.gameCount) factLines.push('今天一起玩了 ' + stats.gameCount + ' 局离线小游戏。');
    if (stats.correctCount) factLines.push('猜梗时答对了 ' + stats.correctCount + ' 道题。');
  }
  if (stats.eggCount > 0) {
    highlight = highlight || `一起玩了 ${stats.eggCount} 次彩蛋`;
    factLines.push(`今天一起触发了 ${stats.eggCount} 次小彩蛋，这种默契还真让人忍不住笑。`);
  }

  if (stats.videoCount > 0) {
    const dur = formatDurationMinutes(stats.videoSeconds);
    highlight = highlight || `一起看了一会儿（${dur}）`;
    factLines.push(`今天还陪你一起看了一会儿内容（约 ${dur}），偶尔放松换换脑子也挺好的。`);
  }

  if (stats.missedCount > 0 && stats.answeredCount === 0) {
    highlight = highlight || `有未接来电`;
    factLines.push(`今天有 ${stats.missedCount} 通电话没接上，有空再聊就好。`);
  }

  if (factLines.length === 0) return null;

  // 决定心情标签（仅由真实活动推导）
  let mood: DiaryMood = 'calm';
  if (stats.focusSeconds >= 25 * 60 || stats.focusCount >= 2) {
    mood = 'proud';
  } else if (stats.petCount > 0 || stats.eggCount > 0 || stats.gameCount > 0 || stats.correctCount > 0 || stats.outfitCount > 0 || stats.musicCount > 0 || stats.answeredCount > 0) {
    mood = 'happy';
  } else if (stats.missedCount > 0 && stats.focusCount === 0) {
    mood = 'quiet';
  }

  // 组装成严格的 3–4 句：最多取前 2 条事实句 + 1 条当天气氛句（若事实句只有 1 条）+ 1 条温和收尾句
  const lines: string[] = [];
  if (factLines.length >= 3) {
    lines.push(factLines[0], factLines[1], factLines[2]);
  } else if (factLines.length === 2) {
    lines.push(factLines[0], factLines[1]);
  } else {
    lines.push(factLines[0]);
    const middlePool: Record<DiaryMood, readonly string[]> = {
      proud: ['虽然只是短短一段并肩的时光，能看到你按自己的步调往前走，我也挺替你高兴的。'],
      happy: ['不用刻意安排什么大事，像这样轻松待在一块儿就已经很好了。'],
      quiet: ['我喜欢偶尔安静一会儿。'],
      calm: ['今天节奏挺平缓的，把小事一件件收尾就够了。'],
    };
    lines.push(pick(middlePool[mood], seedNum, 1));
  }

  const closings = [
    '今天就先记到这里吧，早点休息，明天有空再慢慢聊。',
    '把今天这些零碎瞬间折进日记里，明天也按你舒服的节奏来就好。',
    '今天的小事，就留在这一页吧。',
  ] as const;
  lines.push(pick(closings, seedNum, 2));

  // 确保首句带「我今天…」第一人称归属感
  if (!lines[0].startsWith('我')) {
    lines[0] = `我今天记下了一件小事：${lines[0]}`;
  }

  return {
    day,
    lines: lines.slice(0, 4),
    mood,
    highlight: highlight || undefined,
    generatedAt: nowMs,
  };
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

function normalizeEntry(raw: unknown): DailyDiaryEntry | null {
  if (!raw || typeof raw !== 'object') return null;
  const o = raw as Record<string, unknown>;
  const day = typeof o.day === 'string' && /^\d{4}-\d{2}-\d{2}$/.test(o.day.trim()) ? o.day.trim() : '';
  const lines = Array.isArray(o.lines)
    ? o.lines.map((l) => (typeof l === 'string' ? l.trim() : '')).filter(Boolean)
    : [];
  if (!validDay(day) || lines.length === 0 || lines.join("").length > 1200) return null;
  const mood: DiaryMood =
    o.mood === 'happy' || o.mood === 'proud' || o.mood === 'quiet' ? o.mood : 'calm';
  const generatedAt = typeof o.generatedAt === 'number' && Number.isFinite(o.generatedAt) ? o.generatedAt : Date.now();
  const editedAt = typeof o.editedAt === 'number' && Number.isFinite(o.editedAt) ? o.editedAt : undefined;
  const highlight = typeof o.highlight === 'string' && o.highlight.trim() ? o.highlight.trim() : undefined;
  return { day, lines: lines.slice(0, 4), mood, highlight, generatedAt, ...(editedAt ? { editedAt } : {}) };
}

function persistEntries(list: DailyDiaryEntry[], opts?: DiaryStorageOptions): boolean {
  const key = entriesKey(opts?.profile);
  const maxDays = Math.min(MAX_DIARY_DAYS, opts?.maxDays ?? MAX_DIARY_DAYS);
  const sorted = [...list].sort((a, b) => b.day.localeCompare(a.day)).slice(0, maxDays);
  try {
    localStorage.setItem(key, JSON.stringify(sorted));
    diaryRevision.value++;
    return true;
  } catch { return false; }
}

export function loadDiaries(opts?: DiaryStorageOptions): DailyDiaryEntry[] {
  try {
    const raw: unknown = JSON.parse(localStorage.getItem(entriesKey(opts?.profile)) || '[]');
    if (!Array.isArray(raw)) return [];
    const excluded = loadDeletedDiaryDays(opts);
    if (excluded.has('blocked')) return [];
    return raw.map(normalizeEntry).filter((v): v is DailyDiaryEntry => {
      if (!v || excluded.has(v.day)) return false;
      excluded.add(v.day);
      return true;
    }).sort((a,b) => b.day.localeCompare(a.day)).slice(0, MAX_DIARY_DAYS);
  } catch { return []; }
}

export const listDiaries = loadDiaries;

export function loadDeletedDiaryDays(opts?: DiaryStorageOptions): Set<string> {
  try {
    const raw: unknown = JSON.parse(localStorage.getItem(deletedKey(opts?.profile)) || '[]');
    if (Array.isArray(raw) && raw.every(validDay)) return new Set(raw);
  } catch { /* 读取失败时禁止自动重建 */ }
  return new Set(['blocked']);
}

function saveDeletedDiaryDays(days: Set<string>, opts?: DiaryStorageOptions): boolean {
  if (days.has('blocked')) return false;
  try {
    localStorage.setItem(deletedKey(opts?.profile), JSON.stringify([...days]));
    diaryRevision.value++;
    return true;
  } catch { return false; }
}

export function saveDiary(entry: DailyDiaryEntry, opts?: DiaryStorageOptions): DailyDiaryEntry | null {
  const next = normalizeEntry(entry);
  const deleted = loadDeletedDiaryDays(opts);
  if (!next || deleted.has(entry.day) || deleted.has('blocked')) return null;
  const list = loadDiaries(opts).filter(d => d.day !== next.day);
  return persistEntries([next, ...list], opts) ? next : null;
}

export function editDiary(
  day: string,
  lines: string[],
  opts?: DiaryStorageOptions & { now?: () => number },
): DailyDiaryEntry | null {
  const cleaned = lines.map((l) => l.trim()).filter(Boolean);
  if (!cleaned.length || cleaned.length > 4 || cleaned.join('').length > 1200) return null;
  const list = loadDiaries(opts);
  const existing = list.find((d) => d.day === day);
  if (!existing) return null;
  const updated: DailyDiaryEntry = {
    ...existing,
    lines: cleaned,
    editedAt: (opts?.now ?? Date.now)(),
  };
  if (!persistEntries(
    list.map((d) => (d.day === day ? updated : d)),
    opts,
  )) return null;
  return updated;
}

export function deleteDiary(day: string, opts?: DiaryStorageOptions): boolean {
  const list = loadDiaries(opts);
  if (!list.some(d => d.day === day)) return false;
  const deleted = loadDeletedDiaryDays(opts);
  deleted.add(day);
  return saveDeletedDiaryDays(deleted, opts) && persistEntries(list.filter(d => d.day !== day), opts);
}

export function clearAllDiaries(opts?: DiaryStorageOptions): boolean {
  const deleted = loadDeletedDiaryDays(opts);
  for (const entry of loadDiaries(opts)) deleted.add(entry.day);
  return saveDeletedDiaryDays(deleted, opts) && persistEntries([], opts);
}

/**
 * 在舞台/每日卡片加载或刷新时同步检查是否可生成昨日或今日轻日记：
 * - 遵守 `prefs.diary` 开关：关闭时不生成；
 * - 每天最多自动生成一次（同一本地日内不重复触发），且不复活用户删掉的日期；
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
  try { lastChecked = localStorage.getItem(cKey) || ''; } catch { return null; }
  const existing = loadDiaries(opts);
  const existingDays = new Set(existing.map((d) => d.day));
  const deletedDays = loadDeletedDiaryDays(opts);

  // 当天已生成过一次则不再重复生成
  if (validDay(lastChecked) && lastChecked >= today || deletedDays.has('blocked')) {
    return existing[0] ?? null;
  }

  // 优先补全昨天（若昨天有真实活动且未生成/未删除），否则生成今天（若今天有真实活动且未生成/未删除）
  for (const targetDay of nowDate.getHours() >= 20 ? [yesterday, today] : [yesterday]) {
    if (existingDays.has(targetDay) || deletedDays.has(targetDay)) continue;
    const composed = composeDiary({
      day: targetDay,
      activities: params.activities,
      now: nowDate,
      seed: params.seed,
    });
    if (composed) {
      if (!saveDiary(composed, opts)) return null;
      try {
        if (typeof localStorage !== 'undefined') localStorage.setItem(cKey, today);
      } catch {
        // ignore
      }
      return composed;
    }
  }

  return existing[0] ?? null;
}
