import { computed, getCurrentScope, onScopeDispose, ref, watch } from 'vue';
import { createReminder, deleteReminder, isNsgoHost, listReminders } from '@/app/platform/nsgo';
import { localInputToRFC3339 } from '@/app/platform/nsgoReminders';
import { contactProfile, subjectGeneration } from '@/app/platform/quoteProjection';
import { awardRelationshipEvent } from '@/app/services/relationship/relationship';
import { isSensitiveClipboardText } from '@/app/views/chat/stageClipboardDrop';
import { randomId } from '@/app/platform/uuid';

/**
 * A2「她记得你答应的事」——承诺/待办小本本（纯本地、按账号/角色 profile 隔离）。
 *
 * 原则：
 * - 只从用户明确说出的「时间 + 事项」里提议候选，绝不自动入本，绝不默认偷读屏幕；
 * - 到期只轻问一次（askedAt 非空后不再重复催促），不做断签/内疚文案；
 * - 若宿主支持本地提醒则优先复用 nsgoReminders 建/删普通提醒（避免重复响铃），
 *   不支持或失败时如实标注仅本机保存，绝不伪造成功。
 */

export type PromiseKind = 'userPromise' | 'herTask';
export type PromiseConfirmation = 'confirmed' | 'proposed';
export type PromiseSource = 'chat' | 'manual';
export type PromiseDueState = 'upcoming' | 'due' | 'asked' | 'done' | 'overdue';
export type PromiseReminderStatus = 'synced' | 'local-only' | 'failed';

export interface PromiseItem {
  id: string;
  kind: PromiseKind;
  text: string;
  dueAt?: number | null;
  done: boolean;
  createdAt: number;
  doneAt?: number | null;
  askedAt?: number | null;
  confirmation: PromiseConfirmation;
  source: PromiseSource;
  reminderId?: string;
  reminderShared?: boolean;
  reminderStatus?: PromiseReminderStatus;
  reminderNote?: string;
}

export interface PromiseCandidate {
  ok: boolean;
  text: string;
  dueAt?: number | null;
  confidence: 'high' | 'medium' | 'low';
  label: string;
  kind: PromiseKind;
}

export interface CompletionProposal {
  item: PromiseItem;
  confidence: 'high' | 'medium';
  reason: string;
}

export interface PromiseReminderAdapter {
  isSupported: () => boolean;
  list?: () => Promise<Array<{ id: string; body: string; at: string; nextAt?: string; enabled: boolean }>>;
  create: (input: { title?: string; body: string; at: string; repeat: 'once'; client_request_id?: string }) => Promise<{ id: string; enabled?: boolean }>;
  remove: (id: string) => Promise<void>;
}

export interface PromiseStorageOptions {
  profile?: string;
  now?: () => number;
  maxItems?: number;
}

export const MAX_PROMISES = 200;
/** 到期窗口：到点后 2 小时内为 due，超过 2 小时仍未处理且未轻问过为 overdue */
export const PROMISE_DUE_WINDOW_MS = 2 * 60 * 60 * 1000;
const STORAGE_PREFIX = 'amadeus.notebook.promises.v1.';

export const notebookRevision = ref(0);
const promptBody = '小本本有一件事到时间了，方便时打开看看吧。';
const promptTitle = '她的小本本';
const storageError = '小本本没有保存，请检查本机存储空间后重试。';
let customReminderAdapter: PromiseReminderAdapter | null = null;

export function setPromiseReminderAdapterForTests(adapter: PromiseReminderAdapter | null): void {
  customReminderAdapter = adapter;
}

function reminderRequestId(item: PromiseItem) {
  return 'notebook-' + item.id + '-' + item.dueAt;
}

function defaultReminderAdapter(item?: PromiseItem): PromiseReminderAdapter {
  if (customReminderAdapter) return customReminderAdapter;
  // 保留本次操作的本机能力，换号后仍可撤销刚创建的旧主体提醒。
  const bound = !!contactProfile();
  return {
    isSupported: () => isNsgoHost() && bound &&
      ['127.0.0.1', 'localhost', '[::1]'].includes(location.hostname),
    list: () => listReminders(),
    create: (input) => createReminder(input),
    remove: async id => {
      const reminder = (await listReminders()).find(r => r.id === id);
      if (!reminder) return;
      if (item && reminder.lastClientReqId && reminder.lastClientReqId !== reminderRequestId(item))
        throw new Error('无法核对提醒归属。');
      if (reminder.title !== promptTitle || reminder.body !== promptBody || reminder.repeat !== 'once')
        throw new Error('提醒已在其他地方修改，请先核对系统提醒。');
      await deleteReminder(id);
    },
  };
}

function resolveProfile(profile?: string): string {
  const p = (profile ?? contactProfile() ?? '').trim();
  return p || 'local';
}

function storageKey(profile?: string): string {
  return `${STORAGE_PREFIX}${resolveProfile(profile)}`;
}

function pad2(n: number): string {
  return String(n).padStart(2, '0');
}

function toLocalDateTimeInput(ts: number): string {
  const d = new Date(ts);
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}T${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

// ---------------------------------------------------------------- 中文时间与承诺识别

const CN_DIGIT: Record<string, number> = {
  零: 0,
  〇: 0,
  一: 1,
  二: 2,
  两: 2,
  三: 3,
  四: 4,
  五: 5,
  六: 6,
  七: 7,
  八: 8,
  九: 9,
  十: 10,
};

function parseCnNumber(raw: string): number | null {
  const s = raw.trim();
  if (!s) return null;
  if (/^\d+$/.test(s)) return Number(s);
  if (s.length === 1 && s in CN_DIGIT) return CN_DIGIT[s];
  if (s.startsWith('十')) {
    const rest = s.slice(1);
    if (!rest) return 10;
    const d = CN_DIGIT[rest];
    return d !== undefined ? 10 + d : null;
  }
  const idx = s.indexOf('十');
  if (idx > 0) {
    const tens = CN_DIGIT[s.slice(0, idx)];
    const onesStr = s.slice(idx + 1);
    const ones = onesStr ? CN_DIGIT[onesStr] : 0;
    if (tens !== undefined && ones !== undefined) return tens * 10 + ones;
  }
  return null;
}

const WEEKDAY_MAP: Record<string, number> = {
  一: 1,
  '1': 1,
  二: 2,
  '2': 2,
  三: 3,
  '3': 3,
  四: 4,
  '4': 4,
  五: 5,
  '5': 5,
  六: 6,
  '6': 6,
  日: 7,
  天: 7,
  '7': 7,
};

interface ParsedDue {
  dueAt: number;
  matchedText: string;
  hasClock: boolean;
}

/**
 * 解析中文相对日期/钟点表达式（纯函数，依赖注入的 nowDate）。
 * 无法解析时返回 null。
 */
export function parseChineseDueAt(clause: string, nowDate: Date): ParsedDue | null {
  const text = clause.trim();
  if (text.length > 160 || !Number.isFinite(nowDate.getTime())) return null;
  if (!text) return null;

  // 1. X 小时后 / X 分钟后
  const relMatch = text.match(/(\d+|[一二两三四五六七八九十]{1,3})\s*(?:个)?(小时|钟头|分钟)(?:以)?后/);
  if (relMatch) {
    const val = parseCnNumber(relMatch[1]);
    if (val !== null && val > 0 && val <= 720) {
      const unitMs = relMatch[2] === '分钟' ? 60_000 : 3_600_000;
      const target = new Date(nowDate.getTime() + val * unitMs);
      target.setSeconds(0, 0);
      return { dueAt: target.getTime(), matchedText: relMatch[0], hasClock: true };
    }
  }

  let dayAnchorFound = false;
  let targetYear = nowDate.getFullYear();
  let targetMonth = nowDate.getMonth();
  let targetDay = nowDate.getDate();
  let defaultPeriod: 'morning' | 'noon' | 'afternoon' | 'evening' | '' = '';
  const matchedParts: string[] = [];

  // 2. 日期锚点
  const monthDayMatch = text.match(/(\d{1,2})\s*月\s*(\d{1,2})\s*[日号]/);
  const nextWeekMatch = text.match(/下(?:周|星期|礼拜)([一二三四五六日天1-7])/);
  const thisWeekMatch = text.match(/(?:这|本)?(?:周|星期|礼拜)([一二三四五六日天1-7])/);
  const relDayMatch = text.match(
    /(大后天|后天|明天早上|明早|明天上午|明天中午|明天下午|明天晚上|明晚|明天|今天早上|今早|今天上午|今天中午|今天下午|今天晚上|今晚|今儿晚上|今天)/,
  );

  if (monthDayMatch) {
    const mo = Number(monthDayMatch[1]);
    const dy = Number(monthDayMatch[2]);
    if (mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31) {
      const cand = new Date(targetYear, mo - 1, dy);
      if (cand.getMonth() === mo - 1 && cand.getDate() === dy) {
        const todayStart = new Date(targetYear, targetMonth, targetDay).getTime();
        if (cand.getTime() < todayStart) {
          targetYear += 1;
        }
        targetMonth = mo - 1;
        targetDay = dy;
        dayAnchorFound = true;
        matchedParts.push(monthDayMatch[0]);
      }
    }
    if (!dayAnchorFound) return null;
  } else if (nextWeekMatch) {
    const wd = WEEKDAY_MAP[nextWeekMatch[1]];
    if (wd) {
      // ISO 周一为一周起点：本周一 + 7 + (目标周几 - 1)
      const currentMonOffset = (nowDate.getDay() + 6) % 7;
      const monday = new Date(targetYear, targetMonth, targetDay - currentMonOffset);
      const target = new Date(monday.getFullYear(), monday.getMonth(), monday.getDate() + 7 + (wd - 1));
      targetYear = target.getFullYear();
      targetMonth = target.getMonth();
      targetDay = target.getDate();
      dayAnchorFound = true;
      matchedParts.push(nextWeekMatch[0]);
    }
  } else if (thisWeekMatch) {
    const wd = WEEKDAY_MAP[thisWeekMatch[1]];
    if (wd) {
      const currentWd = ((nowDate.getDay() + 6) % 7) + 1; // 1..7
      let diff = wd - currentWd;
      if (diff < 0) diff += 7;
      const target = new Date(targetYear, targetMonth, targetDay + diff);
      targetYear = target.getFullYear();
      targetMonth = target.getMonth();
      targetDay = target.getDate();
      dayAnchorFound = true;
      matchedParts.push(thisWeekMatch[0]);
    }
  } else if (relDayMatch) {
    const tok = relDayMatch[1];
    let offset = 0;
    if (tok.startsWith('大后天')) offset = 3;
    else if (tok.startsWith('后天')) offset = 2;
    else if (tok.startsWith('明')) offset = 1;
    else offset = 0;

    if (tok.includes('早') || tok.includes('上午')) defaultPeriod = 'morning';
    else if (tok.includes('中午')) defaultPeriod = 'noon';
    else if (tok.includes('下午')) defaultPeriod = 'afternoon';
    else if (tok.includes('晚')) defaultPeriod = 'evening';

    const target = new Date(targetYear, targetMonth, targetDay + offset);
    targetYear = target.getFullYear();
    targetMonth = target.getMonth();
    targetDay = target.getDate();
    dayAnchorFound = true;
    matchedParts.push(tok);
  }

  // 3. 时段修饰词
  const periodMatch = text.match(/(凌晨|早上|清晨|上午|中午|下午|傍晚|晚上|夜里)/);
  let period: 'dawn' | 'morning' | 'noon' | 'afternoon' | 'evening' | '' = defaultPeriod;
  if (periodMatch) {
    const p = periodMatch[1];
    if (p === '凌晨') period = 'dawn';
    else if (p === '早上' || p === '清晨' || p === '上午') period = 'morning';
    else if (p === '中午') period = 'noon';
    else if (p === '下午') period = 'afternoon';
    else period = 'evening';
    if (!matchedParts.some((m) => m.includes(p))) matchedParts.push(p);
  }

  // 4. 钟点（支持 "9点" / "9点半" / "9点15分" / "九点半" / "09:30"）
  let hour: number | null = null;
  let minute = 0;
  let hasClock = false;

  const colonMatch = text.match(/\b(\d{1,2}):(\d{2})\b/);
  const cnClockMatch = text.match(
    /(\d{1,2}|[零〇一二两三四五六七八九十]{1,3})\s*[点时](?:(半)|(\d{1,2}|[零〇一二两三四五六七八九十]{1,3})\s*分?)?/,
  );

  if (colonMatch) {
    const h = Number(colonMatch[1]);
    const m = Number(colonMatch[2]);
    if (h >= 0 && h <= 23 && m >= 0 && m <= 59) {
      hour = h;
      minute = m;
      hasClock = true;
      matchedParts.push(colonMatch[0]);
    }
  } else if (cnClockMatch) {
    const h = parseCnNumber(cnClockMatch[1]);
    if (h !== null && h >= 0 && h < 24) {
      hour = h;
      if (cnClockMatch[2] === '半') {
        minute = 30;
      } else if (cnClockMatch[3]) {
        const m = parseCnNumber(cnClockMatch[3]);
        if (m === null || m < 0 || m > 59) return null;
        minute = m;
      }
      hasClock = true;
      matchedParts.push(cnClockMatch[0]);
    }
  }

  if (!hasClock && (colonMatch || cnClockMatch || !dayAnchorFound)) {
    return null;
  }

  // 根据时段修正 12 小时制
  if (hour !== null) {
    if ((period === 'afternoon' || period === 'evening') && hour >= 1 && hour <= 11) {
      hour += 12;
    } else if (period === 'noon' && hour >= 1 && hour <= 5) {
      hour += 12;
    }
  } else {
    // 未显式写几点时按时段给温和默认点
    switch (period) {
      case 'dawn':
        hour = 6;
        break;
      case 'noon':
        hour = 12;
        break;
      case 'afternoon':
        hour = 15;
        break;
      case 'evening':
        hour = 20;
        break;
      default:
        hour = 9;
        break;
    }
  }

  const resolved = new Date(targetYear, targetMonth, targetDay, hour, minute, 0, 0);
  // 若说「今晚」但当前已过 20:00 且未指定钟点，则推到当天稍晚（+1 小时，封顶 23:30）
  if (resolved.getDate() !== targetDay || resolved.getHours() !== hour || resolved.getMinutes() !== minute) return null;
  if (!hasClock && dayAnchorFound && resolved.getTime() <= nowDate.getTime()) {
    const sameDay =
      resolved.getFullYear() === nowDate.getFullYear() &&
      resolved.getMonth() === nowDate.getMonth() &&
      resolved.getDate() === nowDate.getDate();
    if (sameDay) {
      const later = new Date(nowDate.getTime() + 60 * 60 * 1000);
      later.setMinutes(0, 0, 0);
      const cap = new Date(targetYear, targetMonth, targetDay, 23, 30, 0, 0);
      resolved.setTime(Math.min(later.getTime(), cap.getTime()));
    }
  }
  // 仅说了钟点未说日期，且钟点已过 -> 视为明天同一钟点
  if (!dayAnchorFound && hasClock && resolved.getTime() <= nowDate.getTime()) {
    resolved.setDate(resolved.getDate() + 1);
  }

  return {
    dueAt: resolved.getTime(),
    matchedText: matchedParts.join(''),
    hasClock,
  };
}

// 动作/事项关键词（过滤普通闲聊）
const ACTION_RE =
  /(交|发|寄|传|提交|面试|开会|报告|作业|论文|截止|deadline|ddl|还|取|约|看医生|复查|体检|买|订|改完|写完|完成|整理|打给|回复|汇报|答辩|考试|复习|出发|赶高铁|赶飞机|值班|提醒我|叫我|记得|答应|拿快递|拿外卖|送|签|报销|续费)/i;

// 明确托付给“她要做的”措辞
const HER_TASK_RE = /(你记得|提醒我|叫我|喊我|帮我记|帮我盯|帮我留|你明天|你今晚|你到点)/;

// 纯日常寒暄/吃饭睡觉（不记成待办地狱）
const TRIVIAL_ROUTINE_RE =
  /^(?:我|你|咱|大家)?(?:今天|今晚|明天|早点|晚点|一会儿|待会儿|准备|要去|想去|好想|刚|已经)?(?:去)?(?:吃饭|吃午饭|吃晚饭|吃早饭|睡觉|睡大觉|午睡|躺着|起床|洗澡|刷牙|喝水|摸鱼|发呆|打哈欠|歇着|吃饭睡觉|聊聊天|随便聊聊)(?:了|啦|吧|呀|哦|呢|吗)?$/;

const EXPLICIT_PROMISE_NO_TIME_RE = /(?:我答应|答应你|别忘了|帮我记一下|记得提醒我)/;

// 只提议固定事项名，不把整句、姓名、联系方式或其他聊天片段复制进本子。
const taskLabels = ['面试', '开会', '答辩', '考试', '交作业', '交报告', '提交论文', '复习', '体检',
  '复查', '看医生', '拿快递', '报销', '值班', '赶飞机', '赶高铁', '出发', '起床', '发邮件', '续费'];
function cleanCandidateText(clause: string): string {
  if (/把图发|发图/.test(clause)) return '发图';
  if (/报告/.test(clause)) return /交/.test(clause) ? '交报告' : '整理报告';
  return taskLabels.find(label => clause.includes(label)) ?? '';
}

export function formatPromiseDue(dueAt?: number | null, now = Date.now()): string {
  if (!dueAt || !Number.isFinite(dueAt)) return '未设时间';
  const d = new Date(dueAt);
  const nowDate = new Date(now);
  const todayStart = new Date(nowDate.getFullYear(), nowDate.getMonth(), nowDate.getDate()).getTime();
  const targetStart = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const dayDiff = Math.round((targetStart - todayStart) / 86_400_000);
  const hhmm = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
  if (dayDiff === 0) return `今天 ${hhmm}`;
  if (dayDiff === 1) return `明天 ${hhmm}`;
  if (dayDiff === 2) return `后天 ${hhmm}`;
  if (dayDiff === -1) return `昨天 ${hhmm}`;
  return `${d.getMonth() + 1}月${d.getDate()}日 ${hhmm}`;
}

/**
 * 纯函数：从用户聊天语句中提取承诺/待办候选。
 * 只提议、绝不自动入本；普通闲聊/吃饭睡觉一律返回空数组。
 */
export function detectPromiseCandidates(
  text: string,
  now: Date | number = new Date(),
): PromiseCandidate[] {
  const raw = text.trim();
  if (!raw || raw.length < 3 || raw.length > 4000 || isSensitiveClipboardText(raw) || /[?？]/.test(raw)) return [];

  const nowDate = now instanceof Date ? now : new Date(now);
  const clauses = raw
    .split(/[。！？；\n]+/)
    .map((s) => s.trim())
    .filter((s) => s.length >= 3);

  const results: PromiseCandidate[] = [];
  const seen = new Set<string>();

  for (const clause of clauses) {
    if (clause.length > 120 || TRIVIAL_ROUTINE_RE.test(clause) ||
        /不想|不用|不要|别提醒|取消|不去|不交|不发|不再|没打算|假如|如果|可能|也许|怎么办|要不要|吗$|完成了|交了|搞定了/.test(clause)) continue;

    // 单独提到吃饭/睡觉且不含任何具体追踪事项词，跳过
    const onlyRoutine =
      /(吃饭|睡觉|午睡|洗澡|刷牙|喝水|摸鱼|发呆|晚安|早安)/.test(clause) &&
      !ACTION_RE.test(clause);
    if (onlyRoutine) continue;

    const hasAction = ACTION_RE.test(clause);
    if (!hasAction) continue;

    const parsed = parseChineseDueAt(clause, nowDate);
    const kind: PromiseKind = HER_TASK_RE.test(clause) ? 'herTask' : 'userPromise';
    const cleaned = cleanCandidateText(clause);
    if (!cleaned || (parsed && parsed.dueAt <= nowDate.getTime())) continue;

    if (parsed) {
      const dedupKey = `${kind}|${cleaned}|${parsed.dueAt}`;
      if (seen.has(dedupKey)) continue;
      seen.add(dedupKey);
      results.push({
        ok: true,
        text: cleaned,
        dueAt: parsed.dueAt,
        confidence: parsed.hasClock ? 'high' : 'medium',
        label: `${formatPromiseDue(parsed.dueAt, nowDate.getTime())} · ${cleaned}`,
        kind,
      });
    } else if (EXPLICIT_PROMISE_NO_TIME_RE.test(clause)) {
      const dedupKey = `${kind}|${cleaned}|none`;
      if (seen.has(dedupKey)) continue;
      seen.add(dedupKey);
      results.push({
        ok: true,
        text: cleaned,
        dueAt: null,
        confidence: 'low',
        label: cleaned,
        kind,
      });
    }
  }

  return results;
}

// ---------------------------------------------------------------- 到期状态与完成识别

/**
 * 计算单条承诺的当前状态。
 * 到期轻问过一次（askedAt 非空）后进入 asked，不再反复回到 due 催促。
 */
export function dueState(item: PromiseItem, now: number = Date.now()): PromiseDueState {
  if (item.done) return 'done';
  if (item.confirmation !== 'confirmed') return 'upcoming';
  if (!item.dueAt || !Number.isFinite(item.dueAt)) return 'upcoming';
  if (item.askedAt != null) return 'asked';
  if (now < item.dueAt) return 'upcoming';
  if (now - item.dueAt <= PROMISE_DUE_WINDOW_MS) return 'due';
  return 'overdue';
}

const COMPLETION_RE =
  /(搞定了|搞定啦|完成了|完成啦|做完了|做完啦|已经交了|交完了|交掉了|交了|发给你了|发过去了|已经发了|面完了|面试结束了|结束了|办好了|解决了|弄好了|写完了|改完了|还掉了|取到了|拿到了)/;

function extractCoreKeywords(text: string): string[] {
  const cleaned = text
    .replace(
      /(明天|今天|今晚|后天|大后天|下周[一二三四五六日天]|周[一二三四五六日天]|上午|下午|晚上|早上|中午|\d+点半?|\d+:\d+|把|给|去|的|了|我|你|要|记得|提醒|答应)/g,
      ' ',
    )
    .trim();
  const tokens: string[] = [];
  for (const part of cleaned.split(/[\s，,。！？、]+/)) {
    const p = part.trim();
    if (p.length >= 2) {
      tokens.push(p);
      // 拆 2 字滑窗以匹配「交报告」↔「报告交了」
      if (p.length > 2) {
        for (let i = 0; i <= p.length - 2; i++) {
          tokens.push(p.slice(i, i + 2));
        }
      }
    }
  }
  return Array.from(new Set(tokens));
}

/**
 * 纯函数：识别用户说「搞定了/交了/完成了」时可自动勾选的未完成承诺。
 * 已勾选（done=true）的条目不会重复提议。
 */
export function detectCompletion(
  text: string,
  items: readonly PromiseItem[],
): CompletionProposal[] {
  const raw = text.trim();
  if (!raw || raw.length > 256 || /没|不|还差|[?？]|吗|如果/.test(raw) || !COMPLETION_RE.test(raw)) return [];

  const undone = items.filter((item) => !item.done && item.confirmation === 'confirmed' && !isSensitiveClipboardText(item.text));
  if (undone.length === 0) return [];

  // 1. 优先找正文关键词命中的未完成条目
  const matched: CompletionProposal[] = [];
  for (const item of undone) {
    const keywords = extractCoreKeywords(item.text);
    const hit = keywords.find((kw) => raw.includes(kw));
    if (hit) {
      matched.push({
        item,
        confidence: 'high',
        reason: `你提到了「${hit}」，要顺手勾掉这条吗？`,
      });
    }
  }
  if (matched.length > 0) return matched.length === 1 ? matched : [];

  // 2. 泛化完成语（如“搞定了！”）且仅有少量待办时，提议最紧迫的 1 条
  if (undone.length === 1 && /^(?:我)?(?:搞定|完成|做完|弄好|办好|交)(?:了|啦)[！!。]*$/.test(raw)) {
    return [
      {
        item: undone[0],
        confidence: 'medium',
        reason: `是指「${undone[0].text}」已经搞定了吗？`,
      },
    ];
  }
  return [];
}

function validTime(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value > 0 && value < 253402300800000;
}

function normalizeItem(raw: unknown): PromiseItem | null {
  if (!raw || typeof raw !== 'object') return null;
  const o = raw as Record<string, unknown>;
  const id = typeof o.id === 'string' && o.id.trim() ? o.id.trim() : '';
  const text = typeof o.text === 'string' && o.text.trim() ? o.text.trim() : '';
  if (!id || id.length > 128 || !text || text.length > 120 || !validTime(o.createdAt) || typeof o.done !== "boolean") return null;
  // 未知来源可能是损坏的聊天条目，不能按手写承诺把正文带到回扣卡。
  if (o.kind !== 'herTask' && o.kind !== 'userPromise') return null;
  if (o.source !== 'chat' && o.source !== 'manual') return null;
  const kind = o.kind;
  if (o.confirmation !== 'confirmed' && o.confirmation !== 'proposed') return null;
  const confirmation = o.confirmation;
  const source = o.source;
  const dueAt = validTime(o.dueAt) ? o.dueAt : null;
  const createdAt = typeof o.createdAt === 'number' && Number.isFinite(o.createdAt) ? o.createdAt : Date.now();
  const done = Boolean(o.done);
  const doneAt = typeof o.doneAt === 'number' && Number.isFinite(o.doneAt) ? o.doneAt : null;
  const askedAt = typeof o.askedAt === 'number' && Number.isFinite(o.askedAt) ? o.askedAt : null;
  const reminderId = typeof o.reminderId === 'string' && o.reminderId.trim() ? o.reminderId.trim() : undefined;
  const reminderStatus: PromiseReminderStatus | undefined =
    o.reminderStatus === 'synced' || o.reminderStatus === 'local-only' || o.reminderStatus === 'failed'
      ? o.reminderStatus
      : undefined;
  const reminderNote = typeof o.reminderNote === 'string' ? o.reminderNote : undefined;

  return {
    id,
    kind,
    text,
    dueAt,
    done,
    createdAt,
    doneAt,
    askedAt,
    confirmation,
    source,
    ...(reminderId ? { reminderId, reminderShared: o.reminderShared === true } : {}),
    ...(reminderStatus ? { reminderStatus } : {}),
    ...(reminderNote ? { reminderNote } : {}),
  };
}

function trimPromises(items: PromiseItem[], maxItems = MAX_PROMISES): PromiseItem[] {
  if (items.length <= maxItems) return items;
  // 优先保留未完成项，再按创建时间保留最新项
  const undone = items.filter((i) => !i.done).sort((a, b) => b.createdAt - a.createdAt);
  const done = items.filter((i) => i.done).sort((a, b) => (b.doneAt ?? b.createdAt) - (a.doneAt ?? a.createdAt));
  return [...undone, ...done].slice(0, maxItems);
}

export function loadPromises(opts?: PromiseStorageOptions): PromiseItem[] {
  try {
    const parsed: unknown = JSON.parse(localStorage.getItem(storageKey(opts?.profile)) || '[]');
    if (!Array.isArray(parsed)) return [];
    const seen = new Set<string>();
    const cleaned: PromiseItem[] = [];
    for (const raw of parsed) {
      const item = normalizeItem(raw);
      if (item && !seen.has(item.id)) {
        seen.add(item.id);
        cleaned.push(item);
      }
    }
    return trimPromises(cleaned, MAX_PROMISES);
  } catch { return []; }
}

export function savePromises(items: PromiseItem[], opts?: PromiseStorageOptions): boolean {
  const trimmed = trimPromises(items, Math.max(1, Math.min(MAX_PROMISES, opts?.maxItems ?? MAX_PROMISES)));
  try {
    localStorage.setItem(storageKey(opts?.profile), JSON.stringify(trimmed));
    notebookRevision.value++;
    return true;
  } catch { return false; }
}

export interface AddPromiseInput {
  kind: PromiseKind;
  text: string;
  dueAt?: number | null;
  source?: PromiseSource;
  confirmation?: PromiseConfirmation;
  reminderId?: string;
  reminderShared?: boolean;
  reminderStatus?: PromiseReminderStatus;
  reminderNote?: string;
}

export function addPromise(input: AddPromiseInput, opts?: PromiseStorageOptions): PromiseItem {
  const now = (opts?.now ?? Date.now)();
  const text = input.text.trim();
  if (!text || text.length > 120) throw new Error('请输入 1 到 120 个字符。');
  if (input.dueAt != null && !validTime(input.dueAt)) throw new Error('请核对到期时间。');
  const list = loadPromises(opts);
  if (list.length >= Math.min(MAX_PROMISES, opts?.maxItems ?? MAX_PROMISES)) throw new Error('小本本已满，请先删除不需要的记录。');
  const item: PromiseItem = {
    id: randomId(),
    kind: input.kind,
    text,
    dueAt: input.dueAt ?? null,
    done: false,
    createdAt: now,
    doneAt: null,
    askedAt: null,
    confirmation: input.confirmation ?? 'confirmed',
    source: input.source ?? 'manual',
    ...(input.reminderId ? { reminderId: input.reminderId } : {}),
    ...(input.reminderStatus ? { reminderStatus: input.reminderStatus } : {}),
    ...(input.reminderNote ? { reminderNote: input.reminderNote } : {}),
  };
  if (!savePromises([item, ...list], opts)) throw new Error(storageError);
  return item;
}

export function updatePromise(
  id: string,
  patch: Partial<Pick<PromiseItem, 'kind' | 'text' | 'dueAt' | 'reminderId' | 'reminderShared' | 'reminderStatus' | 'reminderNote'>>,
  opts?: PromiseStorageOptions,
): PromiseItem | null {
  const list = loadPromises(opts);
  const idx = list.findIndex((item) => item.id === id);
  if (idx < 0) return null;
  const current = list[idx];
  const nextText = patch.text !== undefined ? patch.text.trim() : current.text;
  if (!nextText || nextText.length > 120 || (patch.dueAt != null && !validTime(patch.dueAt))) return null;
  const updated: PromiseItem = {
    ...current,
    ...patch,
    text: nextText,
    // 若用户修改了到期时间，则允许新的时间点再轻问一次
    askedAt: patch.dueAt !== undefined && patch.dueAt !== current.dueAt ? null : current.askedAt,
  };
  const next = list.slice();
  next[idx] = updated;
  if (!savePromises(next, opts)) return null;
  return updated;
}

export function toggleDone(id: string, opts?: PromiseStorageOptions): PromiseItem | null {
  const now = (opts?.now ?? Date.now)();
  const list = loadPromises(opts);
  const idx = list.findIndex((item) => item.id === id);
  if (idx < 0) return null;
  const current = list[idx];
  const done = !current.done;
  const updated: PromiseItem = {
    ...current,
    done,
    doneAt: done ? now : null,
  };
  const next = list.slice();
  next[idx] = updated;
  if (!savePromises(next, opts)) return null;
  if (done && current.confirmation === 'confirmed' && current.doneAt == null && validTime(now) && now >= current.createdAt) {
    void awardRelationshipEvent({
      type: 'promise-done', sourceId: `promise-done:${current.id}`, at: now, profile: opts?.profile,
    });
  }
  return updated;
}

export function removePromise(id: string, opts?: PromiseStorageOptions): PromiseItem | null {
  const list = loadPromises(opts);
  const target = list.find((item) => item.id === id) ?? null;
  if (!target) return null;
  if (!savePromises(list.filter(item => item.id !== id), opts)) return null;
  return target;
}

/**
 * 标记某条承诺已在到期时轻问过一次。
 * 幂等保护：askedAt 已有值或已完成时绝不覆盖，保证到期只问一次、不连环催。
 */
export function markAsked(id: string, now?: number, opts?: PromiseStorageOptions): PromiseItem | null {
  const ts = now ?? (opts?.now ?? Date.now)();
  const list = loadPromises(opts);
  const idx = list.findIndex((item) => item.id === id);
  if (idx < 0) return null;
  const current = list[idx];
  if (!validTime(ts) || current.confirmation !== 'confirmed' || current.done || current.askedAt != null || !current.dueAt || current.dueAt > ts) return current;
  const updated: PromiseItem = { ...current, askedAt: ts };
  const next = list.slice();
  next[idx] = updated;
  if (!savePromises(next, opts)) return null;
  return updated;
}

export function confirmProposal(
  candidate: PromiseCandidate,
  opts?: PromiseStorageOptions,
): PromiseItem {
  return addPromise(
    {
      kind: candidate.kind,
      text: candidate.text,
      dueAt: candidate.dueAt ?? null,
      source: 'chat',
      confirmation: 'confirmed',
    },
    opts,
  );
}

// ---------------------------------------------------------------- 与现有本地提醒接线

/**
 * 为带未来时间的承诺尝试创建一条普通系统提醒（复用 nsgoReminders）。
 * - 已有相近时间（±5 分钟）且同内容的提醒时不重复创建；
 * - 能力不可用或创建失败时仅存本地并如实标注，绝不伪造成功。
 */
const pendingReminders = new Map<string, Promise<PromiseItem>>();
export function syncPromiseReminder(
  item: PromiseItem,
  opts?: PromiseStorageOptions & { adapter?: PromiseReminderAdapter },
): Promise<PromiseItem> {
  const key = JSON.stringify([resolveProfile(opts?.profile), item.id, item.dueAt]);
  const pending = pendingReminders.get(key);
  if (pending) return pending;
  const task = syncReminderOnce(item, opts).finally(() => pendingReminders.delete(key));
  pendingReminders.set(key, task);
  return task;
}

async function syncReminderOnce(
  item: PromiseItem,
  opts?: PromiseStorageOptions & { adapter?: PromiseReminderAdapter },
): Promise<PromiseItem> {
  const profile = resolveProfile(opts?.profile);
  const scope = { ...opts, profile };
  const now = (opts?.now ?? Date.now)();
  const adapter = opts?.adapter ?? defaultReminderAdapter(item);
  const current = () => loadPromises(scope).find(i => i.id === item.id && i.text === item.text &&
    i.dueAt === item.dueAt && !i.done && !i.reminderId);
  const save = (status: PromiseReminderStatus, note: string, id?: string, shared = false) => {
    if (!current()) throw new Error('待办已变更，请重新核对。');
    const result = updatePromise(item.id, { reminderId: id, reminderShared: shared,
      reminderStatus: status, reminderNote: note }, scope);
    if (!result) throw new Error(storageError);
    return result;
  };
  if (!item.dueAt || item.dueAt <= now || item.done || item.reminderId || item.confirmation !== 'confirmed') return item;
  if (!adapter.isSupported()) return save('local-only', '当前环境不支持系统提醒，仅在小本本内显示。');
  let createdId = '';
  try {
    const reminders = await adapter.list?.() ?? [];
    if (!current() || (!opts?.profile && profile !== resolveProfile())) throw new Error('待办已变更');
    const dup = reminders.find(r => r.enabled && r.id?.trim() &&
      (r.body.trim() === item.text || r.body === promptBody) &&
      Math.abs(Date.parse(r.nextAt || r.at) - item.dueAt!) <= 5 * 60_000);
    if (dup) {
      // 已有提醒不归本条拥有，绝不随这条待办删除。
      if (dup.body === promptBody) return save('local-only', '附近已有小本本提醒，本条仅在应用内展示。');
      return save('synced', '已有相同提醒，不会重复设置。原提醒请在系统提醒中管理。', dup.id, true);
    }
    const at = localInputToRFC3339(toLocalDateTimeInput(item.dueAt), new Date(now));
    if (Date.parse(at) !== Math.floor(item.dueAt / 60000) * 60000) throw new Error('到期时间存在歧义');
    const result = await adapter.create({ title: promptTitle, body: promptBody, at, repeat: 'once',
      client_request_id: reminderRequestId(item) });
    createdId = result?.id?.trim();
    if (!createdId) throw new Error('未收到提醒编号');
    if (result.enabled === false || !opts?.profile && profile !== resolveProfile())
      throw new Error('提醒未启用或账号已切换');
    return save('synced', '已设置一次本机提醒。', createdId);
  } catch {
    if (createdId && !await clearPromiseReminder(createdId, adapter))
      throw new Error('未能核对新提醒，请检查系统提醒。');
    return save('failed', '系统提醒同步未成功，请核对系统提醒。小本本仅在应用内展示。');
  }
}

export async function clearPromiseReminder(
  reminderId: string | undefined,
  adapter?: PromiseReminderAdapter,
): Promise<boolean> {
  if (!reminderId) return false;
  const resolved = adapter ?? defaultReminderAdapter();
  if (!resolved.isSupported()) return false;
  try {
    await resolved.remove(reminderId);
    return true;
  } catch {
    return false;
  }
}

// ---------------------------------------------------------------- 响应式 Composable

const reactiveItems = ref<PromiseItem[]>([]);
let storeProfile = '';
function reload() {
  storeProfile = resolveProfile();
  reactiveItems.value = loadPromises({ profile: storeProfile });
}

// 多窗口支持 Web Locks 时共享同一写锁，旧 WebView 至少串行化本窗口的写操作。
let queue: Promise<unknown> = Promise.resolve();
function serialize<T>(fn: () => Promise<T>): Promise<T> {
  const generation = subjectGeneration.value;
  const run = async () => {
    if (generation !== subjectGeneration.value) throw new Error('账号已切换。');
    try { return await fn(); } finally { reload(); }
  };
  const next = queue.then(() => typeof globalThis.navigator?.locks?.request === "function"
    ? navigator.locks.request('amadeus.notebook', run) : run());
  queue = next.catch(() => {});
  return next;
}

async function unlink(item: PromiseItem, profile: string) {
  if (item.reminderShared) return;
  const adapter = defaultReminderAdapter(item);
  let reminderId = item.reminderId;
  // 创建回执丢失时只凭本条的幂等键找回，不按通用文案删除别人的提醒。
  if (!reminderId && item.reminderStatus === 'failed' && !customReminderAdapter && item.dueAt && item.dueAt > Date.now()) {
    if (!adapter.isSupported()) throw new Error('需要在原生客户端核对系统提醒。');
    reminderId = (await listReminders()).find(r => r.lastClientReqId === reminderRequestId(item))?.id;
  }
  if (!reminderId) return;
  if (!await clearPromiseReminder(reminderId, adapter))
    throw new Error('系统提醒未能取消，本条仍保留。请稍后重试。');
  if (!updatePromise(item.id, { reminderId: undefined, reminderStatus: 'local-only',
    reminderNote: '系统提醒已取消。' }, { profile })) throw new Error(storageError);
}

export function usePromiseBook() {
  if (resolveProfile() !== storeProfile) reload();
  if (getCurrentScope()) {
    watch(subjectGeneration, reload);
    const onStorage = (e: StorageEvent) => {
      if (!e.key || e.key === storageKey()) reload();
    };
    if (typeof window !== 'undefined') {
      window.addEventListener('storage', onStorage);
      onScopeDispose(() => window.removeEventListener('storage', onStorage));
    }
  }
  function add(input: AddPromiseInput, syncReminder = true) {
    return serialize(async () => {
      if (loadPromises().some(i => !i.done && i.text === input.text.trim() &&
          i.kind === input.kind && (i.dueAt ?? null) === (input.dueAt ?? null)))
        throw new Error('小本本里已经有这件事了。');
      const created = addPromise(input);
      return syncReminder ? syncPromiseReminder(created) : created;
    });
  }
  function confirm(candidate: PromiseCandidate, syncReminder = true) {
    return add({ kind: candidate.kind, text: candidate.text, dueAt: candidate.dueAt, source: 'chat' }, syncReminder);
  }
  function change(id: string, op: 'delete' | 'toggle' | 'complete' | 'edit',
    patch?: Partial<Pick<PromiseItem, 'kind' | 'text' | 'dueAt'>>) {
    const expected = reactiveItems.value.find(i => i.id === id);
    return serialize(async () => {
      const profile = resolveProfile();
      const item = loadPromises().find(i => i.id === id);
      if (!item || !expected || item.done !== expected.done || item.text !== expected.text || item.dueAt !== expected.dueAt)
        throw new Error('待办已变更，请重新核对。');
      if (op === 'complete' && item.done) return item;
      if (patch?.text !== undefined && (!patch.text.trim() || patch.text.trim().length > 120) ||
        patch?.dueAt != null && !validTime(patch.dueAt)) throw new Error('请核对内容和到期时间。');
      if (op === 'edit' && patch && (patch.dueAt === undefined || patch.dueAt === item.dueAt) && !item.reminderShared) {
        const result = updatePromise(id, patch);
        if (!result) throw new Error(storageError);
        return result;
      }
      await unlink(item, profile);
      if (profile !== resolveProfile()) throw new Error('账号已切换。');
      if (op === 'delete') {
        if (!removePromise(id)) throw new Error(storageError);
        return item;
      }
      const result = op === 'edit' ? updatePromise(id, { ...patch, reminderId: undefined,
        reminderShared: undefined, reminderStatus: undefined, reminderNote: undefined }) : toggleDone(id);
      if (!result) throw new Error(storageError);
      return result.done ? result : syncPromiseReminder(result);
    });
  }
  const update = (id: string, patch: Partial<Pick<PromiseItem, 'kind' | 'text' | 'dueAt'>>) => change(id, 'edit', patch);
  const toggle = (id: string) => change(id, 'toggle');
  const complete = (id: string) => change(id, 'complete');
  const remove = async (id: string) => !!await change(id, 'delete');
  const askOnce = (id: string, now = Date.now()) => serialize(async () => {
    const item = loadPromises().find(i => i.id === id);
    if (!item || item.confirmation !== 'confirmed' || item.askedAt != null || item.done || !item.dueAt || item.dueAt > now) return null;
    const result = markAsked(id, now);
    if (!result) throw new Error(storageError);
    return result;
  });

  const userPromises = computed(() => reactiveItems.value.filter((i) => i.kind === 'userPromise'));
  const herTasks = computed(() => reactiveItems.value.filter((i) => i.kind === 'herTask'));
  const pendingCount = computed(() => reactiveItems.value.filter((i) => !i.done).length);
  const dueItems = computed(() =>
    reactiveItems.value.filter((i) => {
      const st = dueState(i);
      return st === 'due' || st === 'overdue';
    }),
  );

  return {
    items: reactiveItems,
    userPromises,
    herTasks,
    pendingCount,
    dueItems,
    reload,
    add,
    confirmProposal: confirm,
    update,
    toggleDone: toggle,
    complete,
    remove,
    markAsked: askOnce,
  };
}
