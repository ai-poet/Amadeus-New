import { ALPHA8_DESK_PROPS, ALPHA8_MEIJU_ICONS } from '@/app/services/alpha8/assetMap';
import { getActiveFestival, type FestivalEventInfo } from '@/app/services/anniversary/anniversary';
import { validDay } from '@/app/services/diary/activities';
import { localDay } from '@/app/stores/companion';

/**
 * 现实生活感模块 `lifeRhythm`（纯本地、零网络、零定位、零外部天气）。
 *
 * 原则：
 * - 仅根据本机时间、本地日期/时区、工作日/周末、季节与现有 `anniversary.getActiveFestival` 节日判断产出「今天的生活状态」；
 * - 绝不伪造个人记忆/共同活动/聊天原文；
 * - 按日期 + 时段确定性选题，同一时段内刷新稳定，跨时段或跨天自然切换；
 * - 道具/图标复用现有 Alpha8 书桌道具与 Meiju 扩展图标，缺图时安全回退为纯文字。
 */

export type Daypart = 'morning' | 'afternoon' | 'evening' | 'late-night';
export type Season = 'spring' | 'summer' | 'autumn' | 'winter';

/** 明确导出的本地小时边界（左闭右开，与 anniversary.ts 作息口径一致） */
export const DAYPART_BOUNDARIES = Object.freeze({
  morning: Object.freeze({ startHour: 5, endHour: 11 }),
  afternoon: Object.freeze({ startHour: 11, endHour: 18 }),
  evening: Object.freeze({ startHour: 18, endHour: 22 }),
  lateNight: Object.freeze({ startHour: 22, endHour: 5 }),
});

export const DAYPART_LABEL: Readonly<Record<Daypart, string>> = Object.freeze({
  morning: '清晨',
  afternoon: '午后',
  evening: '傍晚',
  'late-night': '深夜',
});

export const DAYPART_SHORT_LABEL: Readonly<Record<Daypart, string>> = Object.freeze({
  morning: '早',
  afternoon: '午',
  evening: '晚',
  'late-night': '深夜',
});

export const SEASON_LABEL: Readonly<Record<Season, string>> = Object.freeze({
  spring: '春季',
  summer: '夏季',
  autumn: '秋季',
  winter: '冬季',
});

export interface LifeActivityTemplate {
  readonly id: string;
  readonly label: string;
  readonly description: string;
  readonly propPath: string;
  readonly propAlt: string;
  readonly fallbackText: string;
}

export interface TodayLifeActivity {
  readonly id: string;
  readonly label: string;
  readonly description: string;
  readonly propPath: string | null;
  readonly propAlt: string;
  readonly fallbackText: string;
  readonly textOnly: boolean;
}

export interface TodayLifeState {
  readonly day: string;
  readonly hour: number;
  readonly daypart: Daypart;
  readonly daypartLabel: string;
  readonly isWeekend: boolean;
  readonly season: Season;
  readonly seasonLabel: string;
  readonly festival: FestivalEventInfo | null;
  readonly greeting: string;
  readonly activity: TodayLifeActivity;
  /** 适合小日报/紧凑状态栏展示的一行纯文字生活状态 */
  readonly summaryLine: string;
}

export interface ResolveLifeStateOptions {
  now?: Date | number;
  /** IANA 时区名称（如 Asia/Tokyo、America/New_York），不传则按运行环境本地时区 */
  timeZone?: string;
  /** 显式覆盖本地日 YYYY-MM-DD（用于固定时间/跨天测试） */
  localDayOverride?: string;
  /** 显式覆盖本地小时 0..23 */
  localHourOverride?: number;
  /** 额外扰动种子（默认按日期 + 时段确定性选择） */
  seed?: string | number;
  /** 资源可用性检查；返回 false 时安全回退为纯文字 */
  assetAvailable?: (path: string) => boolean;
}

/** 按本地小时（0..23）计算时段：早 [5,11) / 午 [11,18) / 晚 [18,22) / 深夜 [22,5) */
export function getDaypart(hour: number): Daypart {
  const normalized = Number.isFinite(hour) ? ((Math.floor(hour) % 24) + 24) % 24 : 12;
  if (normalized >= DAYPART_BOUNDARIES.morning.startHour && normalized < DAYPART_BOUNDARIES.morning.endHour) {
    return 'morning';
  }
  if (normalized >= DAYPART_BOUNDARIES.afternoon.startHour && normalized < DAYPART_BOUNDARIES.afternoon.endHour) {
    return 'afternoon';
  }
  if (normalized >= DAYPART_BOUNDARIES.evening.startHour && normalized < DAYPART_BOUNDARIES.evening.endHour) {
    return 'evening';
  }
  return 'late-night';
}

/** 按公历月份（1..12）计算季节：3–5 春、6–8 夏、9–11 秋、12/1/2 冬 */
export function getSeason(month: number): Season {
  const m = Number.isFinite(month) ? Math.floor(month) : 1;
  if (m >= 3 && m <= 5) return 'spring';
  if (m >= 6 && m <= 8) return 'summer';
  if (m >= 9 && m <= 11) return 'autumn';
  return 'winter';
}

/** 按日历本地日判断是否为周六/周日（UTC 计算避免时区与夏令时漂移） */
export function isWeekendDay(day: string): boolean {
  if (!validDay(day)) return false;
  const [y, m, d] = day.split('-').map(Number);
  const weekday = new Date(Date.UTC(y, m - 1, d)).getUTCDay();
  return weekday === 0 || weekday === 6;
}

function hashSeed(input: string): number {
  let h = 2166136261;
  for (let i = 0; i < input.length; i++) {
    h ^= input.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return h >>> 0;
}

function pickBySeed<T>(list: readonly T[], seed: number, salt = 0): T {
  const idx = Math.abs((seed + salt * 37) % list.length);
  return list[idx];
}

function resolveClockParts(opts: ResolveLifeStateOptions): {
  day: string;
  month: number;
  hour: number;
} {
  const clock =
    opts.now instanceof Date
      ? opts.now
      : typeof opts.now === 'number' && Number.isFinite(opts.now)
        ? new Date(opts.now)
        : new Date();

  const nowDate = Number.isFinite(+clock) ? clock : new Date();
  let day = '';
  let month = nowDate.getMonth() + 1;
  let hour = nowDate.getHours();

  if (opts.timeZone && opts.timeZone.trim()) {
    try {
      const parts = new Intl.DateTimeFormat('en-CA', {
        timeZone: opts.timeZone.trim(),
        year: 'numeric',
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        hourCycle: 'h23',
      }).formatToParts(nowDate);
      const get = (type: string) => parts.find((p) => p.type === type)?.value ?? '';
      const y = get('year');
      const m = get('month');
      const d = get('day');
      const h = get('hour');
      const candidateDay = `${y}-${m}-${d}`;
      if (validDay(candidateDay)) {
        day = candidateDay;
        month = Number(m);
      }
      const parsedHour = Number(h);
      if (Number.isInteger(parsedHour) && parsedHour >= 0 && parsedHour <= 23) {
        hour = parsedHour;
      }
    } catch {
      // 非法时区名称时安全回退本地时钟
    }
  }

  if (!day) {
    day = localDay(nowDate);
    month = nowDate.getMonth() + 1;
  }

  if (opts.localDayOverride && validDay(opts.localDayOverride.trim())) {
    day = opts.localDayOverride.trim();
    month = Number(day.slice(5, 7));
  }

  if (
    typeof opts.localHourOverride === 'number' &&
    Number.isFinite(opts.localHourOverride) &&
    opts.localHourOverride >= 0 &&
    opts.localHourOverride <= 23
  ) {
    hour = Math.floor(opts.localHourOverride);
  }

  return { day, month, hour };
}

const GREETINGS_BY_DAYPART: Readonly<Record<Daypart, { weekday: readonly string[]; weekend: readonly string[] }>> =
  Object.freeze({
    morning: {
      weekday: [
        '早安。今天先从哪个问题入手？我可以陪你理一理。',
        '早上好。先喝口水再看数据，效率也很重要嘛。',
        '早安，清晨脑子最清醒，先挑一件顺手的小事开头吧。',
      ],
      weekend: [
        '早安，周末的早晨可以慢慢醒，不用急着赶时间。',
        '早上好。周末想多赖一会儿也没关系。',
        '周末早安。想去窗边坐一会儿吗？',
      ],
    },
    afternoon: {
      weekday: [
        '午后好，忙完一小段记得抬头歇歇眼睛、喝口水。',
        '下午好，思路卡住的话先离桌透口气，我在这边等你。',
        '午后好。问题太复杂的话，我们可以先拆成几步。',
      ],
      weekend: [
        '周末午后好，难得步调慢下来，随手翻点喜欢的吧。',
        '下午好，休息日不必排满日程，发会儿呆也算正当休息。',
        '午后好呀，泡杯喜欢的饮品，轻轻松松待一会儿吧。',
      ],
    },
    evening: {
      weekday: [
        '晚上好，今天辛苦了，把白天的紧绷慢慢放下来吧。',
        '傍晚好，该收尾的事先告一段落，给自己留点放松时间。',
        '晚上好，夜色落下来了，接下来做点不费神的事就好。',
      ],
      weekend: [
        '周末晚上好，今天过得还顺心吗？慢慢享受夜晚吧。',
        '傍晚好，休息日的夜里最适合听点轻旋律放松一下。',
        '晚上好，明天不急的话，今晚就安心歇一歇吧。',
      ],
    },
    'late-night': {
      weekday: [
        '夜深了，手头不急的话就收个尾早点休息吧。',
        '深夜挺安静的，别勉强自己硬撑，困了就去睡。',
        '夜深了。就算是实验，也要给大脑留点休息时间。',
      ],
      weekend: [
        '周末夜深了，放空一会儿就好，别熬得太晚哦。',
        '深夜安静下来了，想歇着的时候随时关灯休息。',
        '夜深了。早点休息，给明天留点精神吧。',
      ],
    },
  });

const SEASON_HINTS: Readonly<Record<Season, string>> = Object.freeze({
  spring: '春天适合散散步',
  summer: '夏日记得防暑补水',
  autumn: '秋天适合读书',
  winter: '冬日注意添衣保暖',
});

export const LIFE_ACTIVITIES_BY_DAYPART: Readonly<Record<Daypart, readonly LifeActivityTemplate[]>> = Object.freeze({
  morning: [
    {
      id: 'morning-window',
      label: '窗边透透气',
      description: '正靠在窗边看晨光慢慢亮起来，顺便清醒一下思绪。',
      propPath: ALPHA8_MEIJU_ICONS['window-idle'].path,
      propAlt: ALPHA8_MEIJU_ICONS['window-idle'].label,
      fallbackText: '窗边发呆',
    },
    {
      id: 'morning-cup',
      label: '泡一杯热饮',
      description: '我在泡一杯热饮，等它凉一点再喝。',
      propPath: ALPHA8_DESK_PROPS.cup.path,
      propAlt: ALPHA8_DESK_PROPS.cup.name,
      fallbackText: '书桌热饮',
    },
    {
      id: 'morning-diary',
      label: '整理桌边手账',
      description: '正把今天想留意的几件小事顺手理清。',
      propPath: ALPHA8_MEIJU_ICONS.diary.path,
      propAlt: ALPHA8_MEIJU_ICONS.diary.label,
      fallbackText: '整理手账',
    },
  ],
  afternoon: [
    {
      id: 'afternoon-read',
      label: '安静翻看书页',
      description: '正翻着桌上的闲书，顺便随手划几行有意思的句子。',
      propPath: ALPHA8_MEIJU_ICONS['story-book'].path,
      propAlt: ALPHA8_MEIJU_ICONS['story-book'].label,
      fallbackText: '翻看故事书',
    },
    {
      id: 'afternoon-music',
      label: '戴耳机听轻旋律',
      description: '正挑着舒缓的旋律慢慢听，给午后留一点空白。',
      propPath: ALPHA8_MEIJU_ICONS['listen-music'].path,
      propAlt: ALPHA8_MEIJU_ICONS['listen-music'].label,
      fallbackText: '听音乐',
    },
    {
      id: 'afternoon-keyboard',
      label: '整理资料笔记',
      description: '正守在书桌前慢慢敲着笔记，有事随时叫我就行。',
      propPath: ALPHA8_DESK_PROPS.keyboard.path,
      propAlt: ALPHA8_DESK_PROPS.keyboard.name,
      fallbackText: '整理笔记',
    },
  ],
  evening: [
    {
      id: 'evening-music',
      label: '听着旋律放轻松',
      description: '正戴着耳机听些柔和的曲子，把白天的思绪慢慢放空。',
      propPath: ALPHA8_MEIJU_ICONS['listen-music'].path,
      propAlt: ALPHA8_MEIJU_ICONS['listen-music'].label,
      fallbackText: '听音乐',
    },
    {
      id: 'evening-book',
      label: '翻翻星图手账',
      description: '正靠在桌边整理白天的零碎灵感，节奏很慢。',
      propPath: ALPHA8_DESK_PROPS.book.path,
      propAlt: ALPHA8_DESK_PROPS.book.name,
      fallbackText: '星图手账',
    },
    {
      id: 'evening-window',
      label: '看窗外暮色',
      description: '正望着窗边暗下来的天色发了会儿呆，气氛挺安静。',
      propPath: ALPHA8_MEIJU_ICONS['window-idle'].path,
      propAlt: ALPHA8_MEIJU_ICONS['window-idle'].label,
      fallbackText: '窗边发呆',
    },
  ],
  'late-night': [
    {
      id: 'night-lamp',
      label: '点着台灯静坐',
      description: '只留了一盏暖黄小台灯，安静守在桌边不打扰你。',
      propPath: ALPHA8_DESK_PROPS.lamp.path,
      propAlt: ALPHA8_DESK_PROPS.lamp.name,
      fallbackText: '夜间台灯',
    },
    {
      id: 'night-story',
      label: '翻两页睡前读物',
      description: '正漫不经心地翻着轻松读物，困了随时收起来休息。',
      propPath: ALPHA8_MEIJU_ICONS['story-book'].path,
      propAlt: ALPHA8_MEIJU_ICONS['story-book'].label,
      fallbackText: '睡前阅读',
    },
    {
      id: 'night-diary',
      label: '合上今天的手账',
      description: '我打算合上手账，歇一会儿。',
      propPath: ALPHA8_MEIJU_ICONS.diary.path,
      propAlt: ALPHA8_MEIJU_ICONS.diary.label,
      fallbackText: '合上手账',
    },
  ],
});

/**
 * 纯函数：计算「今天的生活状态」（确定性、无网络、无副作用）。
 */
export function resolveTodayLifeState(opts: ResolveLifeStateOptions = {}): TodayLifeState {
  const { day, month, hour } = resolveClockParts(opts);
  const daypart = getDaypart(hour);
  const season = getSeason(month);
  const isWeekend = isWeekendDay(day);
  // 复用现有 anniversary.getActiveFestival，绝不重复造第二套节日判断
  const festival = getActiveFestival(day);

  const seed = hashSeed(`${day}|${daypart}|${isWeekend ? 'we' : 'wd'}|${season}|${festival?.id ?? ''}|${opts.seed ?? ''}`);

  const greetingPool = isWeekend
    ? GREETINGS_BY_DAYPART[daypart].weekend
    : GREETINGS_BY_DAYPART[daypart].weekday;
  const baseGreeting = pickBySeed(greetingPool, seed, 1);
  const greeting = festival ? `${festival.title} · ${baseGreeting}` : baseGreeting;

  const activityTpl = pickBySeed(LIFE_ACTIVITIES_BY_DAYPART[daypart], seed, 2);
  const propAvailable = !opts.assetAvailable || opts.assetAvailable(activityTpl.propPath);
  const activity: TodayLifeActivity = {
    id: activityTpl.id,
    label: activityTpl.label,
    description: activityTpl.description,
    propPath: propAvailable ? activityTpl.propPath : null,
    propAlt: activityTpl.propAlt,
    fallbackText: activityTpl.fallbackText,
    textOnly: !propAvailable,
  };

  const dayKind = isWeekend ? '周末' : '工作日';
  const festTag = festival ? ` · ${festival.name}` : '';
  const summaryLine = `${SEASON_LABEL[season]} · ${dayKind}${DAYPART_LABEL[daypart]}${festTag} · ${SEASON_HINTS[season]}，她正在${activity.label}`;

  return {
    day,
    hour,
    daypart,
    daypartLabel: DAYPART_LABEL[daypart],
    isWeekend,
    season,
    seasonLabel: SEASON_LABEL[season],
    festival,
    greeting,
    activity,
    summaryLine,
  };
}
