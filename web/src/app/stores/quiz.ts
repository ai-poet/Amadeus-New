import sha256 from 'crypto-js/sha256';
import { defineStore } from 'pinia';
import { computed, ref, shallowRef, watch } from 'vue';
import { activeBackendState } from '@/app/platform/nsgoProviders';
import { getEasterEggGalleryStore } from '@/app/services/easterEgg';
import { createQuizSession, type QuizAction, type QuizProgress } from '@/app/services/quiz';
import { recordRelationshipActivity } from '@/app/services/relationship/relationship';
import { recordActivity } from './companion';
import { useAmAuthStore } from './auth';
import { useAmDeviceStore } from './device';

export const useQuizStore = defineStore('offline-quiz', () => {
  const auth = useAmAuthStore();
  const device = useAmDeviceStore();
  const identity = computed(() => {
    const { mode, profileId } = activeBackendState;
    return [mode, profileId, auth.userId, device.activeAgentId, auth.isLoggedIn] as const;
  });
  const key = computed(() => {
    const [mode, profileId, user, agent, loggedIn] = identity.value;
    if (!loggedIn || !user || !agent || (mode === 'local' && !profileId)) return '';
    return 'quiz.v1.' + sha256(JSON.stringify([mode, profileId, user, agent])).toString();
  });
  const progress = shallowRef<QuizProgress | null>(null);
  const persistent = ref(false);
  let session: ReturnType<typeof createQuizSession>;

  function refresh() {
    progress.value = session.read();
    persistent.value = session.persistent;
  }

  // 临时局没有持久化键，仍须在换号、换角色或切换后端时丢弃内存投影。
  watch(identity, (_next, _previous, onCleanup) => {
    let active = true;
    onCleanup(() => { active = false; });
    session = createQuizSession({ key: key.value, gallery: getEasterEggGalleryStore, isActive: () => active,
      onCorrect: round => {
        const actId = 'quiz-correct-' + round.gameId + '-' + round.cursor;
        if (round.cursor === round.itemIds.length) {
          void recordRelationshipActivity('minigame', 'egg', actId);
        } else {
          void recordActivity('egg', actId);
        }
      },
    });
    refresh();
  }, { immediate: true, flush: 'sync' });

  async function submit(action: QuizAction) {
    const owner = session;
    await owner.submit(progress.value, action);
    if (session === owner) refresh();
  }

  return { key, progress, persistent, refresh, submit };
});
