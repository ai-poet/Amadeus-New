import type { Activity } from '@/app/stores/companion';

const kinds = new Set(['focus', 'music', 'pet', 'outfit', 'egg', 'answered', 'missed', 'video']);

export function validDay(day: string) {
  if (typeof day !== 'string' || !/^\d{4}-\d{2}-\d{2}$/.test(day)) return false;
  const date = new Date(day + 'T00:00:00Z');
  return Number.isFinite(+date) && date.toISOString().slice(0, 10) === day;
}

// 保留事件结算时的本地日期，旅行换时区后也不重分组。
export function validActivities(activities: readonly Activity[]) {
  const seen = new Set<string>();
  return activities.filter(a => {
    if (!a || typeof a.id !== 'string' || !/^[A-Za-z0-9_-]{1,128}$/.test(a.id) ||
        seen.has(a.id) || !kinds.has(a.kind) || !validDay(a.day) ||
        !Number.isSafeInteger(a.result) || a.result <= 0 || !Number.isSafeInteger(a.at) || a.at <= 0 || a.at > 253402300799999) return false;
    seen.add(a.id);
    return true;
  });
}
