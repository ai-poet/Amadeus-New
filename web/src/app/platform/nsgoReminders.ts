import type { ReminderRepeat } from './nsgo';

const WEEKDAY_NAMES = ['一', '二', '三', '四', '五', '六', '日'];

function pad2(n: number): string {
  return String(n).padStart(2, '0');
}

/**
 * Converts a local `<input type="datetime-local">` value ("YYYY-MM-DDTHH:mm")
 * into an RFC3339 timestamp preserving the local timezone offset.
 */
export function localInputToRFC3339(value: string, now = new Date()): string {
  const trimmed = value.trim();
  const m = trimmed.match(/^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?$/);
  if (!m) {
    throw new Error('请选择有效的日期与时间');
  }
  const year = Number(m[1]);
  const month = Number(m[2]);
  const day = Number(m[3]);
  const hour = Number(m[4]);
  const minute = Number(m[5]);
  const second = m[6] ? Number(m[6]) : 0;

  const date = new Date(year, month - 1, day, hour, minute, second, 0);
  if (
    Number.isNaN(date.getTime()) ||
    date.getFullYear() !== year ||
    date.getMonth() !== month - 1 ||
    date.getDate() !== day ||
    date.getHours() !== hour ||
    date.getMinutes() !== minute
  ) {
    throw new Error('日期或时间不合法');
  }
  if (date.getTime() <= now.getTime()) {
    throw new Error('提醒时间必须在当前时间之后');
  }

  const offsetMin = -date.getTimezoneOffset();
  const sign = offsetMin >= 0 ? '+' : '-';
  const abs = Math.abs(offsetMin);
  const offH = pad2(Math.floor(abs / 60));
  const offM = pad2(abs % 60);

  return `${year}-${pad2(month)}-${pad2(day)}T${pad2(hour)}:${pad2(minute)}:${pad2(second)}${sign}${offH}:${offM}`;
}

export function defaultLocalDateTimeInput(now = new Date(), offsetMinutes = 10): string {
  const target = new Date(now.getTime() + offsetMinutes * 60_000);
  return `${target.getFullYear()}-${pad2(target.getMonth() + 1)}-${pad2(target.getDate())}T${pad2(target.getHours())}:${pad2(target.getMinutes())}`;
}

export function repeatLabel(repeat: ReminderRepeat, weekday?: number): string {
  switch (repeat) {
    case 'daily':
      return '每天';
    case 'weekly': {
      const idx = weekday && weekday >= 1 && weekday <= 7 ? weekday - 1 : -1;
      return idx >= 0 ? `每周${WEEKDAY_NAMES[idx]}` : '每周';
    }
    default:
      return '仅一次';
  }
}

export function formatNextAt(iso?: string): string {
  if (!iso) return '已停用';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}
