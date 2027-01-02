import type { Activity } from '@/app/stores/companion';

const kinds = new Set(['focus', 'music', 'pet', 'outfit', 'egg', 'answered', 'missed', 'video']);

export function validDay(day: string) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(day)) return false;
  const date = new Date(day + 'T00:00:00Z');
  return Number.isFinite(+date) && date.toISOString().slice(0, 10) === day;
}

// 保留事件结算时的本地日期，旅行换时区后也不重分组。
export function validActivities(activities: readonly Activity[]) {
  const seen = new Set<string>();
  return activities.filter(a => {
    if (!a || !a.id || seen.has(a.id) || !kinds.has(a.kind) || !validDay(a.day) ||
        !Number.isSafeInteger(a.result) || a.result <= 0 || !Number.isFinite(a.at) || a.at <= 0) return false;
    seen.add(a.id);
    return true;
  });
}
