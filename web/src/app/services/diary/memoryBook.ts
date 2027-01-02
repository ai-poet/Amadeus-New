import { describeSmallThing } from '@/app/services/companion/smallThings';
import { validActivities } from './activities';
import { DAY_MILESTONES, FIRST_ACTIVITY_META } from '../anniversary/anniversary';
import { localDay, type Activity } from '@/app/stores/companion';
import {
  DIARY_MOOD_LABEL,
  resolveDiaryRememberedItems,
  visibleDiary,
  type DailyDiaryEntry,
  type DiaryTag,
} from './dailyDiary';

/**
 * A3 回忆册时间线（纯只读聚合：陪伴档案活动 + 本机轻日记 + 可推导里程碑）。
 *
 * 红线：
 * - 不写第二套账、不复制聊天原文/敏感内容；
 * - 无签到/连续天数/断签清零机制；
 * - 删除某条后从来源移除或记入隐藏集合，绝不复活。
 */

export type TimelineKind = 'diary' | 'activity' | 'milestone';

export interface TimelineItem {
  id: string;
  day: string;
  at: number;
  kind: TimelineKind;
  title: string;
  detail?: string;
  removable: boolean;
  sourceId?: string;
  /** 日记 2.0 结构化标签（事件 / 人物 / 概念） */
  tags?: DiaryTag[];
  /** 日记 2.0「她今天记住了什么」真实来源摘要（仅人类可读标题） */
  remembered?: string[];
}

export interface TimelineDayGroup {
  day: string;
  items: TimelineItem[];
}

export interface BuildTimelineInput {
  activities: readonly Activity[];
  diaries: readonly DailyDiaryEntry[];
  now?: Date | number;
  limit?: number;
  hiddenIds?: ReadonlySet<string> | readonly string[];
}

export {
  clearHiddenTimelineIds, currentHiddenTimelineIds, hideTimelineItem, hideTimelineItems, loadHiddenTimelineIds,
  timelineRevision,
} from './timelineVisibility';

function describeActivity(a: Activity): { title: string; detail?: string } {
  const val = Number.isFinite(a.result) && a.result > 0 ? a.result : 1;
  const mins = Math.floor(val / 60);
  switch (a.kind) {
    case 'focus':
      return {
        title: mins >= 1 ? `一起专注了 ${mins} 分钟` : '完成了一次短专注',
        detail: '安静并肩推进手头的事',
      };
    case 'music':
      return {
        title: mins >= 1 ? `一起听歌 ${mins} 分钟` : '一起听了一会儿歌',
        detail: '伴着歌单待了一会儿',
      };
    case 'pet':
      return {
        title: val > 1 ? `摸摸头 ×${val}` : '摸了摸她的头',
      };
    case 'outfit':
      return {
        title: '换了一套新装扮',
      };
    case 'egg':
      if (a.id.startsWith('quiz-correct-')) return { title: '猜对了一道题' };
      if (a.id.startsWith('minigame-')) return { title: '玩完了一局离线小游戏' };
      if (a.id.startsWith('smallthing-')) return { title: describeSmallThing(a.id, a.day) };
      return {
        title: '一起触发了彩蛋',
        detail: '记下一次有趣的默契瞬间',
      };
    case 'answered':
      return {
        title: '接听了一次来电',
      };
    case 'missed':
      return {
        title: '有一通未接来电',
        detail: '未接通',
      };
    case 'video':
      return {
        title: mins >= 1 ? `一起看了 ${mins} 分钟` : '一起看了一会儿',
      };
  }
}

function parseDayStart(day: string): number {
  const m = day.match(/^(\d{4})-(\d{2})-(\d{2})$/);
  if (!m) return 0;
  return new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]), 0, 0, 0, 0).getTime();
}

function addDaysToDayKey(day: string, offsetDays: number): string {
  const m = day.match(/^(\d{4})-(\d{2})-(\d{2})$/);
  if (!m) return day;
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]) + offsetDays);
  return localDay(d);
}

const FIRST_MILESTONES = [
  ...FIRST_ACTIVITY_META,
  { kind: 'egg', id: 'first-egg', title: '第一次触发彩蛋', line: '第一次彩蛋记录',
    matches: (a: Activity) => !/^(quiz-correct-|minigame-|smallthing-)/.test(a.id) },
];

/**
 * 纯函数：把现有陪伴档案活动 + 本地轻日记 + 真实可推导里程碑整理为按时间倒序的时间线条目。
 * 绝不因错过某天而清零，也不复制聊天原文。
 */
export function buildTimeline(input: BuildTimelineInput): TimelineItem[] {
  const hidden =
    input.hiddenIds instanceof Set
      ? input.hiddenIds
      : new Set<string>(Array.isArray(input.hiddenIds) ? input.hiddenIds : []);
  const nowMs =
    input.now instanceof Date ? input.now.getTime() : typeof input.now === 'number' ? input.now : Date.now();
  const today = localDay(new Date(nowMs));

  if (hidden.has('*')) return [];
  const items: TimelineItem[] = [];

  const sortedActivities = validActivities(input.activities)
    .filter(a => a.at <= nowMs && a.day <= today).sort((a, b) => a.at - b.at);

  // 1. 轻日记条目（带日记 2.0 结构化标签与真实来源摘要）
  for (const d of input.diaries) {
    const id = `diary:${d.day}`;
    if (!visibleDiary(d, hidden) || d.day > today || d.generatedAt > nowMs) continue;
    const remembered = resolveDiaryRememberedItems(d, sortedActivities).map((r) => r.label);
    items.push({
      id,
      day: d.day,
      at: d.editedAt ?? d.generatedAt,
      kind: 'diary',
      title: `她的日记 · ${DIARY_MOOD_LABEL[d.mood] ?? '平静'}`,
      detail: d.lines.join(' '),
      removable: true,
      sourceId: d.day,
      ...(d.tags?.length ? { tags: d.tags } : {}),
      ...(remembered.length ? { remembered } : {}),
    });
  }

  // 2. 陪伴档案活动条目（只读现有活动，绝不二写）
  for (const a of sortedActivities) {
    const id = `activity:${a.id}`;
    if (hidden.has(id)) continue;
    const desc = describeActivity(a);
    items.push({
      id,
      day: a.day,
      at: a.at,
      kind: 'activity',
      title: desc.title,
      detail: desc.detail,
      removable: true,
      sourceId: a.id,
    });
  }

  // 3. 仅由真实活动推导出的轻里程碑（无断签清零、无打卡压力）
  for (const def of FIRST_MILESTONES) {
    const id = 'milestone:' + def.id;
    const first = sortedActivities.find(a => a.kind === def.kind && (!def.matches || def.matches(a)));
    if (!first || hidden.has('activity:' + first.id) || hidden.has(id)) continue;
    items.push({
      id, day: first.day, at: first.at + 1, kind: 'milestone',
      title: def.title, detail: def.line, removable: true, sourceId: first.id,
    });
  }

  if (sortedActivities.length > 0 && !hidden.has('activity:' + sortedActivities[0].id)) {
    const earliestDay = sortedActivities[0].day;
    const earliestStart = parseDayStart(earliestDay);
    const todayStart = parseDayStart(today);
    if (earliestStart > 0 && todayStart >= earliestStart) {
      // 按日历天数差计算认识第 N 天（认识当天为第 1 天），中间缺席也不清零
      const spanDays = Math.round((Date.parse(today) - Date.parse(earliestDay)) / 86_400_000) + 1;
      const firstYear = Number(earliestDay.slice(0, 4));
      const lastYear = Number(today.slice(0, 4));
      for (let year = firstYear + 1; year <= lastYear; year++) {
        const day = year + earliestDay.slice(4);
        const id = 'milestone:year-' + year;
        if (hidden.has(id) || day > today || localDay(new Date(parseDayStart(day))) !== day) continue;
        items.push({ id, day, at: parseDayStart(day), kind: 'milestone', removable: true,
          title: '认识满 ' + (year - firstYear) + ' 周年', detail: '第一条记录在 ' + earliestDay });
      }
      for (const n of DAY_MILESTONES) {
        if (spanDays < n) continue;
        const milestoneId = `milestone:day-${n}`;
        if (hidden.has(milestoneId)) continue;
        const milestoneDay = addDaysToDayKey(earliestDay, n - 1);
        items.push({
          id: milestoneId,
          day: milestoneDay,
          at: parseDayStart(milestoneDay) + 12 * 3_600_000,
          kind: 'milestone',
          title: `从首条记录算起第 ${n} 天`,
          detail: '不管中间有没有每天打开，这段一起走过的日子都算数',
          removable: true,
        });
      }
    }
  }

  items.sort((a, b) => {
    const dayCmp = b.day.localeCompare(a.day);
    if (dayCmp !== 0) return dayCmp;
    return b.at - a.at;
  });

  if (typeof input.limit === 'number' && input.limit > 0) {
    return items.slice(0, input.limit);
  }
  return items;
}

/** 将时间线条目按本地日期分组（倒序） */
export function groupTimelineByDay(items: readonly TimelineItem[]): TimelineDayGroup[] {
  const map = new Map<string, TimelineItem[]>();
  for (const item of items) {
    const bucket = map.get(item.day);
    if (bucket) bucket.push(item);
    else map.set(item.day, [item]);
  }
  return Array.from(map.entries())
    .sort(([a], [b]) => b.localeCompare(a))
    .map(([day, list]) => ({ day, items: list }));
}
