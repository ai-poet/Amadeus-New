import { getPrefs } from '@/app/platform/prefs';
import { contactProfile } from '@/app/platform/quoteProjection';
import { validDay, validActivities } from '@/app/services/diary/activities';
import type { TimelineItem } from '@/app/services/diary/memoryBook';
import { localDay, type Activity, type Kind } from '@/app/stores/companion';

/**
 * B4「纪念日与共同回忆」（轻仪式、不打卡、只读现有陪伴档案、不写第二套账）。
 *
 * 规则：
 * - 全部纪念日严格从现有 `activities` 推导（认识第 N 天、第一次来电/听歌/专注/猜题或彩蛋/换装），
 *   无活动数据时绝不编造；
 * - 认识天数按首条真实记录本地日与今日本地日之差计算，中间错过任何天数都绝不清零，无连续天数/签到；
 * - 同一本地日见面仅提示一次（仅记录 seenDay 轻量标记），跨天或跨时区进入新本地日才重新判定；
 * - 按用户真实活动作息分布（或作息窗口偏好）温和调整问候，无数据则走本地时段默认问候；
 * - 节日仅用现有圣诞皮肤提示或文字彩蛋，绝不新画皮肤；并向 J 组节日装饰提供有效活动期判定。
 */

export type AnniversaryCategory = 'days-known' | 'first-milestone' | 'milestone-anniversary' | 'festival';

export interface AnniversaryMoment {
  readonly id: string;
  readonly category: AnniversaryCategory;
  readonly day: string;
  readonly title: string;
  readonly line: string;
  readonly emotion: 'happy' | 'blush' | 'surprised' | 'normal';
  /** 仅节日彩蛋为 true，驱动 J 组节日问候卡有效期判断 */
  readonly isFestival: boolean;
  /** 节日彩蛋若适用现有圣诞皮肤则给出温和提示，不自动强切衣装 */
  readonly skinHint?: 'christmas';
  readonly sourceActivityId?: string;
}

export interface FestivalEventInfo {
  readonly id: string;
  readonly name: string;
  readonly title: string;
  readonly line: string;
  readonly skinHint?: 'christmas';
}

export interface AnniversaryQueryOptions {
  activities: readonly Activity[];
  hiddenIds?: ReadonlySet<string>;
  now?: Date | number;
  /** 可显式传入本地日字符串 YYYY-MM-DD（便于时区/跨天假钟测试） */
  localDayOverride?: string;
  /** 可显式传入本地小时 0..23 */
  localHourOverride?: number;
  /** 可显式覆写提醒开关（默认读 prefs.anniversaryReminders） */
  enabled?: boolean;
  profile?: string;
  storage?: Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> | null;
}

const SEEN_STORAGE_PREFIX = 'amadeus.anniversary.seen.v1.';
export const DAY_MILESTONES = [7, 30, 100, 200, 365, 500, 730, 1000] as const;

export const FIRST_ACTIVITY_META: ReadonlyArray<{
  kind: Kind;
  matches?: (activity: Activity) => boolean;
  id: string;
  title: string;
  annivTitle: string;
  line: string;
  annivLine: string;
  emotion: AnniversaryMoment['emotion'];
}> = [
  {
    kind: 'answered',
    id: 'first-call',
    title: '第一次接听来电',
    annivTitle: '第一次接听来电纪念日',
    line: '今天是我们第一次接通电话的日子，想留个纪念。',
    annivLine: '翻看档案发现，那一天我们第一次接通了电话呢。',
    emotion: 'happy',
  },
  {
    kind: 'missed',
    id: 'first-missed',
    title: '第一次未接来电',
    annivTitle: '第一次未接来电纪念日',
    line: '今天留下一通未接来电，见面聊也很好。',
    annivLine: '这一页记着一通未接来电，很高兴今天能见到你。',
    emotion: 'normal',
  },
  {
    kind: 'music',
    matches: a => a.id.startsWith('playlist-complete-'),
    id: 'first-playlist',
    title: '第一次一起听完歌单',
    annivTitle: '第一次一起听完歌单纪念日',
    line: '最后一首也听完了，这是我们第一次一起听完整张歌单。',
    annivLine: '还记得那次一起听到歌单最后一首吗？',
    emotion: 'happy',
  },
  {
    kind: 'music',
    id: 'first-music',
    title: '第一次一起听歌',
    annivTitle: '第一次一起听歌纪念日',
    line: '今天第一次一起听歌，留个纪念吧。',
    annivLine: '那一天我们第一次一起听歌，今天要不要也放一首？',
    emotion: 'blush',
  },
  {
    kind: 'egg',
    matches: a => /^(quiz-correct-|minigame-twenty-q-solved-).+/.test(a.id),
    id: 'first-guess',
    title: '第一次猜对题',
    annivTitle: '第一次默契猜题纪念日',
    line: '今天第一次猜对题了，推理得很漂亮。',
    annivLine: '那天我们第一次猜对了题。',
    emotion: 'surprised',
  },
  {
    kind: 'focus',
    id: 'first-focus',
    title: '第一次一起专注',
    annivTitle: '第一次一起专注纪念日',
    line: '今天第一次安静并肩完成了一段专注陪伴，节奏很稳。',
    annivLine: '那一天我们第一次一起专注，中间隔几天也没关系，随时继续就好。',
    emotion: 'happy',
  },
  {
    kind: 'outfit',
    id: 'first-outfit',
    title: '第一次换装留念',
    annivTitle: '第一次换装纪念日',
    line: '今天第一次试着换了装扮，留一张小小纪念卡吧。',
    annivLine: '那一天第一次一起换装，想换随时挑。',
    emotion: 'blush',
  },
];

function resolveProfile(profile?: string): string {
  const p = (profile ?? contactProfile() ?? '').trim();
  return p || 'local';
}

function seenStorageKey(profile?: string): string {
  return `${SEEN_STORAGE_PREFIX}${resolveProfile(profile)}`;
}

function getStore(
  opts?: Pick<AnniversaryQueryOptions, 'storage'>,
): Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> | null {
  if (opts && 'storage' in opts) return opts.storage ?? null;
  try {
    return globalThis.localStorage ?? null;
  } catch {
    return null;
  }
}

function parseYmd(day: string): { year: number; month: number; date: number } | null {
  if (!validDay(day)) return null;
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day.trim());
  if (!m) return null;
  const year = Number(m[1]);
  const month = Number(m[2]);
  const date = Number(m[3]);
  if (month < 1 || month > 12 || date < 1 || date > 31) return null;
  return { year, month, date };
}

/** 按日历本地日计算差值（UTC 整日，不受夏令时 23/25 小时偏移影响） */
export function diffCalendarDays(fromDay: string, toDay: string): number | null {
  const a = parseYmd(fromDay);
  const b = parseYmd(toDay);
  if (!a || !b) return null;
  const utcA = Date.UTC(a.year, a.month - 1, a.date);
  const utcB = Date.UTC(b.year, b.month - 1, b.date);
  return Math.round((utcB - utcA) / 86_400_000);
}

/**
 * 节日轻彩蛋有效期判断（仅文字彩蛋或现有圣诞皮肤提示，绝不新画皮肤）：
 * - 元旦（01-01 ~ 01-03）
 * - 圣诞（12-24 ~ 12-26）
 */
export function getActiveFestival(day: string): FestivalEventInfo | null {
  const parsed = parseYmd(day);
  if (!parsed) return null;
  const { month, date } = parsed;
  if (month === 1 && date >= 1 && date <= 3) {
    return {
      id: `festival-new-year-${parsed.year}`,
      name: '元旦轻问候',
      title: `${parsed.year} 新年伊始`,
      line: '新的一年慢慢开始就好，不用给自己列太苛刻的计划，我照常在这边陪你。',
    };
  }
  if (month === 12 && date >= 24 && date <= 26) {
    return {
      id: `festival-christmas-${parsed.year}`,
      name: '冬日圣诞彩蛋',
      title: '冬日里的圣诞问候',
      line: '外面大概很冷吧？随时可以换上现成的圣诞装扮，喝杯热饮歇一会儿。',
      skinHint: 'christmas',
    };
  }
  return null;
}

/**
 * 按现有活动时间分布推导用户作息习惯并生成温和问候（绝不编造隐私）：
 * - 统计真实活动所在的本地小时，识别早起型 / 夜间型 / 均衡型；
 * - 无活动数据时只按当前本地小时给出标准温和问候。
 */
export function buildRoutineGreeting(params: {
  activities: readonly Activity[];
  now?: Date | number;
  localHourOverride?: number;
}): { routine: 'early-bird' | 'night-owl' | 'balanced' | 'default'; greeting: string } {
  const nowDate =
    params.now instanceof Date
      ? params.now
      : typeof params.now === 'number'
        ? new Date(params.now)
        : new Date();
  const hour =
    typeof params.localHourOverride === 'number' && params.localHourOverride >= 0 && params.localHourOverride <= 23
      ? params.localHourOverride
      : nowDate.getHours();

  const valid = validActivities(params.activities).filter(a => a.at <= nowDate.getTime());
  let routine: 'early-bird' | 'night-owl' | 'balanced' | 'default' = 'default';
  if (valid.length >= 3) {
    let early = 0;
    let late = 0;
    for (const a of valid) {
      const h = new Date(a.at).getHours();
      if (h >= 5 && h < 10) early += 1;
      if (h >= 22 || h < 3) late += 1;
    }
    if (early / valid.length >= 0.45) routine = 'early-bird';
    else if (late / valid.length >= 0.45) routine = 'night-owl';
    else routine = 'balanced';
  }

  if (hour >= 5 && hour < 11) {
    if (routine === 'early-bird') return { routine, greeting: '早安，今天也起得很稳呢，先喝口水再忙吧。' };
    return { routine, greeting: '早上好，新的一天按自己的节奏来就好。' };
  }
  if (hour >= 11 && hour < 18) {
    return { routine, greeting: '午后好，忙完一小段记得抬头歇一下眼睛。' };
  }
  if (hour >= 18 && hour < 22) {
    return { routine, greeting: '晚上好，辛苦一天了，慢慢把节奏放下来吧。' };
  }
  if (routine === 'night-owl') {
    return { routine, greeting: '夜里安静，记得留点余地早点收尾休息哦。' };
  }
  return { routine, greeting: '夜深了，手头不急的话就早些休息吧。' };
}

/**
 * 纯函数：只读现有陪伴档案，计算今日（本地日）命中的全部纪念日与节日彩蛋。
 * - 无真实活动时：不编造任何「认识第 N 天」或「第一次某某」，只返回当日节日（如有）；
 * - 开关关闭时返回空数组。
 */
export function evaluateTodayAnniversaries(opts: AnniversaryQueryOptions): AnniversaryMoment[] {
  const enabled = opts.enabled ?? getPrefs().anniversaryReminders;
  if (!enabled) return [];

  const nowDate =
    opts.now instanceof Date
      ? opts.now
      : typeof opts.now === 'number'
        ? new Date(opts.now)
        : new Date();
  const nowMs = nowDate.getTime();
  const today = opts.localDayOverride?.trim() || localDay(nowDate);
  const parsedToday = parseYmd(today);
  if (!parsedToday) return [];

  const sorted = validActivities(opts.activities)
    .filter(a => a.at <= nowMs && a.day <= today)
    .sort((a, b) => a.at - b.at);

  const hidden = opts.hiddenIds;
  if (!sorted.length || hidden?.has('*')) return [];
  const hits: AnniversaryMoment[] = [];

  if (sorted.length > 0) {
    const earliestDay = sorted[0].day;
    const diff = diffCalendarDays(earliestDay, today);
    if (diff !== null && diff >= 0) {
      const spanDays = diff + 1; // 首日为第 1 天，中断几天绝不清零
      const isNamedDay = (DAY_MILESTONES as readonly number[]).includes(spanDays);
      const earliestParsed = parseYmd(earliestDay)!;
      const years = parsedToday.year - earliestParsed.year;
      const isYearAnniv =
        years >= 1 &&
        parsedToday.month === earliestParsed.month &&
        parsedToday.date === earliestParsed.date;

      const firstHidden = hidden?.has('activity:' + sorted[0].id);
      if (isYearAnniv && !firstHidden && !hidden?.has('milestone:year-' + parsedToday.year)) {
        hits.push({
          id: `anniv:year-${years}:${today}`,
          category: 'days-known',
          day: today,
          title: `认识满 ${years} 周年`,
          line: `从 ${earliestDay} 算起已经整整 ${years} 年啦。无论中间忙不忙，很高兴一直都在。`,
          emotion: 'happy',
          isFestival: false,
        });
      } else if (isNamedDay && !firstHidden && !hidden?.has('milestone:day-' + spanDays)) {
        hits.push({
          id: `anniv:day-${spanDays}:${today}`,
          category: 'days-known',
          day: today,
          title: `认识第 ${spanDays} 天`,
          line: `从第一条记录算起今天是第 ${spanDays} 天。不需要打卡也不怕间断，日子本身就算数。`,
          emotion: 'happy',
          isFestival: false,
        });
      }
    }

    // 首次活动当日或满整年纪念
    for (const def of FIRST_ACTIVITY_META) {
      const first = sorted.find((a) => a.kind === def.kind && (!def.matches || def.matches(a)));
      if (!first || hidden?.has('activity:' + first.id) || hidden?.has('milestone:' + def.id)) continue;
      if (first.day === today) {
        hits.push({
          id: `anniv:${def.id}:${today}`,
          category: 'first-milestone',
          day: today,
          title: def.title,
          line: def.line,
          emotion: def.emotion,
          isFestival: false,
          sourceActivityId: first.id,
        });
      } else {
        const fp = parseYmd(first.day);
        if (
          fp &&
          parsedToday.year > fp.year &&
          parsedToday.month === fp.month &&
          parsedToday.date === fp.date
        ) {
          hits.push({
            id: `anniv:${def.id}-yearly:${today}`,
            category: 'milestone-anniversary',
            day: today,
            title: def.annivTitle,
            line: first.day + ' · ' + def.annivLine,
            emotion: def.emotion,
            isFestival: false,
            sourceActivityId: first.id,
          });
        }
      }
    }
  }

  // 节日轻彩蛋（不伪造个人历史，只做公历节日轻问候）
  const festival = getActiveFestival(today);
  if (festival) {
    hits.push({
      id: `anniv:${festival.id}:${today}`,
      category: 'festival',
      day: today,
      title: festival.title,
      line: festival.line,
      emotion: 'happy',
      isFestival: true,
      ...(festival.skinHint ? { skinHint: festival.skinHint } : {}),
    });
  }

  return hits;
}

export function getLastSeenAnniversaryDay(opts?: Pick<AnniversaryQueryOptions, 'profile' | 'storage'>): string {
  const store = getStore(opts);
  if (!store) return '';
  try {
    return (store.getItem(seenStorageKey(opts?.profile)) ?? '').trim();
  } catch {
    return '';
  }
}

export function markAnniversarySeen(
  day: string,
  opts?: Pick<AnniversaryQueryOptions, 'profile' | 'storage'>,
): boolean {
  const store = getStore(opts);
  if (!store || !parseYmd(day)) return false;
  try {
    store.setItem(seenStorageKey(opts?.profile), day);
    return true;
  } catch {
    return false;
  }
}

/**
 * 当天见面提示查询：
 * - 关闭提醒 → 返回 null；
 * - 今天无命中纪念日 → 返回 null；
 * - 今天已提示过（lastSeenDay === today）→ 返回 null（同天绝不重复）；
 * - 首次命中 → 返回首条重点纪念日并可选立即记为今日已看。
 */
export function getTodayOnceAnniversaryPrompt(
  opts: AnniversaryQueryOptions & { markSeen?: boolean },
): { moment: AnniversaryMoment; greeting: string; day: string } | null {
  const enabled = opts.enabled ?? getPrefs().anniversaryReminders;
  if (!enabled) return null;

  const nowDate =
    opts.now instanceof Date
      ? opts.now
      : typeof opts.now === 'number'
        ? new Date(opts.now)
        : new Date();
  const today = opts.localDayOverride?.trim() || localDay(nowDate);
  if (!parseYmd(today)) return null;

  const lastSeen = getLastSeenAnniversaryDay(opts);
  if (lastSeen === today) return null;

  const hits = evaluateTodayAnniversaries({ ...opts, localDayOverride: today, enabled: true })
    .filter(moment => !moment.isFestival);
  if (hits.length === 0) return null;

  if (opts.markSeen) {
    markAnniversarySeen(today, opts);
  }
  const { greeting } = buildRoutineGreeting({
    activities: opts.activities,
    now: nowDate,
    localHourOverride: opts.localHourOverride,
  });
  return { moment: hits[0], greeting, day: today };
}

/** 将纪念日命中转换为与 A3 回忆册完全兼容的只读 TimelineItem（绝不写第二套账） */
export function toAnniversaryTimelineCard(moment: AnniversaryMoment, nowMs: number = Date.now()): TimelineItem {
  return {
    id: moment.id,
    day: moment.day,
    at: nowMs,
    kind: 'milestone',
    title: moment.title,
    detail: moment.line,
    removable: true,
    ...(moment.sourceActivityId ? { sourceId: moment.sourceActivityId } : {}),
  };
}
