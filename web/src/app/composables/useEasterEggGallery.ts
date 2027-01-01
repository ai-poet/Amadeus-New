import { computed, readonly, ref } from 'vue';
import {
  getEasterEggGallerySnapshot,
  getEasterEggGalleryStore,
  onEasterEggGalleryChange,
  replayEasterEgg,
  type EasterEggId,
  type EasterEggAudioGuard,
  type EasterEggGalleryStore,
} from '@/app/services/easterEgg';
import { useQuizStore } from '@/app/stores/quiz';
import { stopSfx, type PlaySfxOptions } from '@/app/services/audio/sfx';

const galleryOpenRef = ref(false);
const galleryStoreRef = ref<EasterEggGalleryStore>(getEasterEggGalleryStore());

let subscribed = false;
function ensureSubscribed() {
  if (subscribed) return;
  subscribed = true;
  galleryStoreRef.value = getEasterEggGalleryStore();
  onEasterEggGalleryChange((next) => {
    galleryStoreRef.value = { ...next };
  });
}

export function openEasterEggGallery(): void {
  ensureSubscribed();
  galleryStoreRef.value = getEasterEggGalleryStore();
  galleryOpenRef.value = true;
}

export function closeEasterEggGallery(): void {
  stopSfx('egg');
  galleryOpenRef.value = false;
}

export function useEasterEggGallery() {
  ensureSubscribed();
  const quiz = useQuizStore();
  // 本局点亮的条目只在当前主体下投影，不抄进旧设备图鉴或覆盖原来的触发次数。
  const store = computed(() => ({ ...quiz.progress?.unlocks, ...galleryStoreRef.value }));
  const snapshot = computed(() => getEasterEggGallerySnapshot(store.value));
  const unlockedCount = computed(() => snapshot.value.unlockedCount);
  const totalCount = computed(() => snapshot.value.totalCount);
  const entries = computed(() => snapshot.value.entries);

  function replayLine(id: EasterEggId, file: string, guard: EasterEggAudioGuard,
    callbacks: Pick<PlaySfxOptions, 'onEnded' | 'onError'>) {
    return replayEasterEgg(id, file, guard, callbacks, store.value);
  }

  return {
    open: readonly(galleryOpenRef),
    unlockedCount,
    totalCount,
    entries,
    openGallery() {
      quiz.refresh();
      openEasterEggGallery();
    },
    closeGallery: closeEasterEggGallery,
    replayLine,
  };
}
