import { nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue';
import { currentHiddenTimelineIds, timelineRevision } from '@/app/services/diary/memoryBook';
import { getPrefs, onPrefsChange } from '@/app/platform/prefs';
import { contactProfile, subjectGeneration } from '@/app/platform/quoteProjection';
import { useCompanionStore } from '@/app/stores/companion';
import { getTodayOnceAnniversaryPrompt, markAnniversarySeen } from './anniversary';

// 进入舞台、回到前台或主体变化才算见面。档案加载时等待就绪，不订阅活动新增事件。
export function useMeetingAnniversary(blocked: () => boolean) {
  const store = useCompanionStore();
  const notice = shallowRef<ReturnType<typeof getTodayOnceAnniversaryPrompt>>(null);
  const enabled = ref(getPrefs().anniversaryReminders);
  const present = ref(false);
  const visibility = () => { present.value = !document.hidden; };
  const off = onPrefsChange(p => { enabled.value = p.anniversaryReminders; });
  onMounted(() => {
    document.addEventListener('visibilitychange', visibility);
    visibility();
  });
  onBeforeUnmount(() => {
    present.value = false;
    document.removeEventListener('visibilitychange', visibility);
    off();
  });

  let shown = '';
  const ready = () => Boolean(store.state.revision && !store.state.paused && !store.state.closed);
  // 在见面时固定候选。忙碌状态消失只能揭示已有候选，不能因刚玩完一局而弹出新提醒。
  const candidate = shallowRef<ReturnType<typeof getTodayOnceAnniversaryPrompt>>(null);
  watch([subjectGeneration, present, ready], () => {
    const profile = contactProfile();
    candidate.value = profile && present.value && enabled.value && ready()
      ? getTodayOnceAnniversaryPrompt({
          activities: store.state.activities ?? [], profile, hiddenIds: currentHiddenTimelineIds(profile),
        })
      : null;
  });
  watch([enabled, timelineRevision], () => { candidate.value = null; });
  watch([candidate, blocked], async (_, __, cleanup) => {
    notice.value = null;
    const profile = contactProfile();
    if (!profile || !present.value || !enabled.value || !ready() || blocked()) return;
    const prompt = candidate.value;
    if (!prompt || shown === profile + prompt.day) return;
    let current = true;
    cleanup(() => { current = false; });
    notice.value = prompt;
    await nextTick();
    if (current && present.value && !document.hidden && enabled.value && !blocked() &&
        contactProfile() === profile && ready() && notice.value === prompt) {
      shown = profile + prompt.day;
      markAnniversarySeen(prompt.day, { profile });
    }
  });
  return { notice, dismiss: () => { candidate.value = notice.value = null; } };
}
