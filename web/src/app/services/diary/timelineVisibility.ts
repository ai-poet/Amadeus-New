import { ref } from 'vue';
import { contactProfile } from '@/app/platform/quoteProjection';

const HIDDEN_STORAGE_PREFIX = 'amadeus.memorybook.hidden.v1.';
export const timelineRevision = ref(0);
const MAX_HIDDEN_IDS = 10000;

function resolveProfile(profile?: string): string {
  const p = (profile ?? contactProfile() ?? '').trim();
  return p || 'local';
}

function hiddenKey(profile?: string): string {
  return `${HIDDEN_STORAGE_PREFIX}${resolveProfile(profile)}`;
}

export function loadHiddenTimelineIds(profile?: string): Set<string> {
  try {
    const raw: unknown = JSON.parse(localStorage.getItem(hiddenKey(profile)) ?? '[]');
    if (Array.isArray(raw) && raw.every(id => typeof id === 'string' && !!id.trim() && id.length <= 256))
      return new Set(raw);
  } catch { /* 隐藏记录损坏时不重新展示被移除的内容。 */ }
  return new Set(['*']);
}

// 让小卡与舞台使用回忆册同一份隐藏记录，不能把下一条记录补作“首次”。
export function currentHiddenTimelineIds(profile?: string) {
  void timelineRevision.value;
  return loadHiddenTimelineIds(profile);
}

export function hideTimelineItems(ids: string[], profile?: string): boolean {
  const hidden = loadHiddenTimelineIds(profile);
  if (hidden.has('*')) return false;
  for (const id of ids) {
    if (!id || id.length > 256) return false;
    hidden.add(id);
  }
  if (hidden.size > MAX_HIDDEN_IDS) return false;
  try {
    localStorage.setItem(hiddenKey(profile), JSON.stringify([...hidden]));
    timelineRevision.value++;
    return true;
  } catch { return false; }
}

export function hideTimelineItem(id: string, profile?: string) {
  return hideTimelineItems([id], profile);
}

export function clearHiddenTimelineIds(profile?: string): void {
  try {
    localStorage.removeItem(hiddenKey(profile));
    timelineRevision.value++;
  } catch { /* 保留原隐藏记录 */ }
}
