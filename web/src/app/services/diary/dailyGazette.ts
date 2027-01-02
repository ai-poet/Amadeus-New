import { resolveTodayLifeState, type TodayLifeState } from '@/app/services/companion/lifeRhythm';
import { validActivities, validDay } from './activities';
import type { Activity } from '@/app/stores/companion';

/**
 * C3「我们的小日报」纯文字摘要（零第二套存储、零数值养成/金币/好感/房间美术）。
 *
 * 只从现有陪伴档案 `activities` 当日条目即时计算 2–4 行文字摘要，不复制聊天原文或敏感原文。
 */

export interface DailyGazette {
  day: string;
  headline: string;
  bullets: string[]; // 2–4 行纯文字摘要
  activityIds: string[];
  /** 当日现实生活状态一行（纯时间推导，零存储、向后兼容） */
  lifeLine?: string;
  lifeState?: TodayLifeState;
}

function fmtMinutes(seconds: number): string {
  const m = Math.floor(seconds / 60);
  return m >= 1 ? `${m} 分钟` : '不到一分钟';
}

/**
 * 纯函数：把某一天的陪伴档案活动汇总成 2–4 行文字摘要。
 * 当天没有任何活动时返回 null（界面显示安静空态）。
 */
export function buildDailyGazette(params: {
  day: string;
  activities: readonly Activity[];
  now?: number;
}): DailyGazette | null {
  const day = params.day.trim();
  if (!validDay(day)) return null;
  const now = params.now ?? Date.now();
  const list = validActivities(params.activities).filter((a) => a.day === day && a.at <= now);
  if (list.length === 0) return null;

  let focusSec = 0;
  let focusN = 0;
  let musicSec = 0;
  let musicN = 0;
  let petN = 0;
  let outfitN = 0;
  let eggN = 0;
  let smallThingsN = 0;
  let weekly = false;
  let festival = false;
  let games = 0;
  let correct = 0;
  let answeredN = 0;
  let missedN = 0;
  let videoSec = 0;
  let videoN = 0;

  for (const a of list) {
    const val = a.result;
    switch (a.kind) {
      case 'focus':
        focusSec += val;
        focusN += 1;
        break;
      case 'music':
        musicSec += val;
        musicN += 1;
        break;
      case 'pet':
        petN += val;
        break;
      case 'outfit':
        outfitN += val;
        break;
      case 'egg':
        if (a.id.startsWith('minigame-')) games += val;
        else if (a.id.startsWith('quiz-correct-')) correct += val;
        else if (a.id.startsWith('smallthing-weekly-')) weekly = true;
        else if (a.id.startsWith('smallthing-festival-')) festival = true;
        else if (a.id.startsWith('smallthing-')) smallThingsN++;
        else eggN += val;
        break;
      case 'answered':
        answeredN++;
        break;
      case 'missed':
        missedN++;
        break;
      case 'video':
        videoSec += val;
        videoN += 1;
        break;
    }
  }

  const bullets: string[] = [];
  if (focusN > 0) {
    bullets.push(`专注陪伴：完成 ${focusN} 轮，累计 ${fmtMinutes(focusSec)}。`);
  }
  if (musicN > 0) {
    bullets.push(`一起听歌：听了 ${musicN} 段旋律，约 ${fmtMinutes(musicSec)}。`);
  }
  if (answeredN > 0) {
    bullets.push(`实时通话：接通了 ${answeredN} 次来电。`);
  }
  if (petN > 0) {
    bullets.push(`桌边互动：顺手摸了摸头 ${petN} 次。`);
  }
  if (outfitN > 0) {
    bullets.push(`换装小事：今天换过 ${outfitN} 次装扮。`);
  }
  if (games) bullets.push('一起玩了 ' + games + ' 局离线小游戏。');
  if (correct) bullets.push('猜梗答对了 ' + correct + ' 道题。');
  if (smallThingsN > 0) {
    bullets.push(`每日小事中有 ${smallThingsN} 件标为完成。`);
  }
  if (weekly) bullets.push('本周小事件已标为完成。');
  if (festival) bullets.push('收下了节日纪念。');
  if (eggN > 0) {
    bullets.push(`默契彩蛋：一起解锁了 ${eggN} 次隐藏彩蛋。`);
  }
  if (videoN > 0) {
    bullets.push(`一起看：陪看放松了 ${fmtMinutes(videoSec)}。`);
  }
  if (missedN > 0 && answeredN === 0) {
    bullets.push(`未接来电：错过了 ${missedN} 通来电，有空再聊就好。`);
  }

  if (bullets.length === 0) return null;

  // 保证输出为 2–4 行：仅 1 类活动时补一行柔和当日小结，超过 4 行则截断为 4 行
  if (bullets.length === 1) {
    bullets.push(`今天有 ${list.length} 条本机陪伴记录。`);
  }

  const headline =
    focusN > 0
      ? '今天有一段一起专注的时间'
      : musicN > 0 || answeredN > 0
        ? '今天一起度过的时光'
        : '今天的小事';

  const lifeState = resolveTodayLifeState({ localDayOverride: day, now });

  return {
    day,
    headline,
    bullets: bullets.slice(0, 4),
    activityIds: list.map((a) => a.id),
    lifeLine: lifeState.summaryLine,
    lifeState,
  };
}
