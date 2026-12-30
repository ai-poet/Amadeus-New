import { computed, readonly, ref } from 'vue';
import {
  getEasterEggGallerySnapshot,
  getEasterEggGalleryStore,
  onEasterEggGalleryChange,
  type EasterEggGalleryStore,
} from '@/app/services/easterEgg';
import { playSfx, stopSfx } from '@/app/services/audio/sfx';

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
  stopSfx();
  galleryOpenRef.value = false;
}

export function useEasterEggGallery() {
  ensureSubscribed();
  const snapshot = computed(() => getEasterEggGallerySnapshot(galleryStoreRef.value));
  const unlockedCount = computed(() => snapshot.value.unlockedCount);
  const totalCount = computed(() => snapshot.value.totalCount);
  const entries = computed(() => snapshot.value.entries);

  function replayLine(file: string): void {
    playSfx(file, { volume: 0.78 });
  }

  return {
    open: readonly(galleryOpenRef),
    unlockedCount,
    totalCount,
    entries,
    openGallery: openEasterEggGallery,
    closeGallery: closeEasterEggGallery,
    replayLine,
  };
}
