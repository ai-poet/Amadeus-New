import { onMounted, onUnmounted } from 'vue';
import { contactProfile } from '@/app/platform/quoteProjection';
import { diaryRevision } from '@/app/services/diary/dailyDiary';
import { memoryCallbackRevision } from '@/app/services/diary/memoryCallback';
import { timelineRevision } from '@/app/services/diary/timelineVisibility';
import { relationshipRevision } from '@/app/services/relationship/relationship';
import { smallThingsRevision } from './smallThings';

// 同一档案在另一窗口隐藏、删除或已读时，立即让当前页面重新从本机读取。
export function useCompanionStorage() {
  function sync({ key }: StorageEvent) {
    const profile = contactProfile();
    if (!profile || (key && !key.endsWith('.' + profile))) return;
    if (!key || key.startsWith('amadeus.diary.')) diaryRevision.value++;
    if (!key || key.startsWith('amadeus.memorybook.hidden.')) timelineRevision.value++;
    if (!key || key.startsWith('amadeus.memorycallback.') || key.startsWith('amadeus.notebook.promises.')) {
      memoryCallbackRevision.value++;
    }
    if (!key || key.startsWith('amadeus.relationship.v1.')) relationshipRevision.value++;
    if (!key || key.startsWith('amadeus.smallthings.')) smallThingsRevision.value++;
  }
  onMounted(() => window.addEventListener('storage', sync));
  onUnmounted(() => window.removeEventListener('storage', sync));
}
