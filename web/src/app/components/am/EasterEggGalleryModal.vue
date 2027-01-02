<script setup lang="ts">
import { BookMarked, Lock, Volume2, X } from 'lucide-vue-next';
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import { availableReplays, type Replay } from '@/app/services/minigames';
import { subjectGeneration } from '@/app/platform/quoteProjection';
import { AmSwitch } from '@/app/components/am';
import { useEasterEggAudio } from '@/app/composables/useEasterEggAudio';
import type { EasterEggId } from '@/app/services/easterEgg';
import { useEasterEggGallery } from '@/app/composables/useEasterEggGallery';
import { tapFeedback } from '@/app/platform/feedback';
import { onBackButton } from '@/app/platform/navigation';
import { getPrefs, onPrefsChange, setPrefs } from '@/app/platform/prefs';
import { resolveAlpha8Card } from '@/app/services/alpha8/assetMap';

const { open, unlockedCount, totalCount, entries, closeGallery, replayLine } = useEasterEggGallery();

const router = useRouter();
const replays = ref<Replay[]>([]);
watch([open, subjectGeneration], () => { replays.value = open.value ? availableReplays() : []; }, { immediate: true });

function replayGame(id: string) {
  closeGallery();
  void router.push({ name: 'quiz', query: { replay: id } });
}

const { guard, allowed, inCall } = useEasterEggAudio();
const failed = ref(false);
const brokenCards = ref<Record<string, boolean>>({});
function cardArtFor(unlocked: boolean, count: number) {
  const model = resolveAlpha8Card({
    scene: 'gallery',
    status: unlocked ? (count >= 3 ? 'commemorative' : 'normal') : 'locked',
    assetAvailable: (p) => !brokenCards.value[p],
  });
  return model.assetPath;
}
function markCardBroken(path: string) {
  brokenCards.value = { ...brokenCards.value, [path]: true };
}
watch(inCall, active => { if (active && open.value) closeGallery(); }, { flush: 'sync' });
const audioEnabled = ref(getPrefs().easterEggAudio);
const activeFile = ref('');
let offBack: (() => void) | null = null;
const offPrefs = onPrefsChange((p) => {
  audioEnabled.value = p.easterEggAudio;
});

const progressPct = computed(() =>
  totalCount.value > 0 ? Math.round((unlockedCount.value / totalCount.value) * 100) : 0,
);

function toggleAudio(next: boolean) {
  audioEnabled.value = next;
  setPrefs({ easterEggAudio: next });
}

function playUnlockedLine(id: EasterEggId, file: string) {
  void tapFeedback();
  failed.value = false;
  const started = replayLine(id, file, guard.value, {
    onEnded: () => { activeFile.value = ''; },
    onError: () => { failed.value = true; },
  });
  activeFile.value = started ? file : '';
  if (!started) failed.value = true;
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && open.value) {
    e.preventDefault();
    closeGallery();
  }
}

watch(open, (isOpen) => {
  if (isOpen) {
    activeFile.value = '';
    failed.value = false;
    audioEnabled.value = getPrefs().easterEggAudio;
    offBack = onBackButton(() => {
      closeGallery();
      return true;
    });
    if (typeof window !== 'undefined') {
      window.addEventListener('keydown', onKeydown);
    }
  } else {
    activeFile.value = '';
    offBack?.();
    offBack = null;
    if (typeof window !== 'undefined') {
      window.removeEventListener('keydown', onKeydown);
    }
  }
});

onBeforeUnmount(() => {
  if (open.value) closeGallery();
  offBack?.();
  offBack = null;
  offPrefs();
  if (typeof window !== 'undefined') {
    window.removeEventListener('keydown', onKeydown);
  }
});
</script>

<template>
  <Teleport to="body">
    <Transition name="egg-modal">
      <div
        v-if="open"
        class="egg-mask"
        role="presentation"
        data-testid="easter-egg-gallery-modal"
        @click.self="closeGallery"
      >
        <div
          class="egg-panel"
          role="dialog"
          aria-modal="true"
          aria-label="Steins;Gate 彩蛋图鉴"
        >
          <header class="egg-head">
            <div class="egg-head__title-wrap">
              <BookMarked :size="16" class="egg-head__icon" aria-hidden="true" />
              <div>
                <h2 class="egg-head__title">S;G 彩蛋图鉴</h2>
                <p class="egg-head__sub num" data-testid="egg-gallery-progress">
                  已解锁 {{ unlockedCount }} / {{ totalCount }}
                </p>
              </div>
            </div>
            <button
              type="button"
              class="egg-head__close"
              aria-label="关闭彩蛋图鉴"
              data-testid="egg-gallery-close"
              @click="closeGallery"
            >
              <X :size="16" aria-hidden="true" />
            </button>
          </header>

          <div class="egg-bar" aria-hidden="true">
            <span class="egg-bar__fill" :style="{ width: `${progressPct}%` }" />
          </div>

          <div class="egg-audio-row">
            <div>
              <div class="egg-audio-row__label">命中时播放本地原声</div>
              <div class="egg-audio-row__desc">{{ !allowed ? '静音、免打扰、通话或原声关闭时暂停试听' : failed ? '原声暂不可用，可以阅读台词' : '点击已解锁的台词试听，不增加次数' }}</div>
            </div>
            <AmSwitch
              :model-value="audioEnabled"
              label="彩蛋原声开关"
              @update:model-value="toggleAudio"
            />
          </div>

          <div class="egg-list">
            <section v-if="replays.length" aria-label="小游戏复玩" class="egg-replays">
              <button v-for="game in replays" :key="game.id" type="button" @click="replayGame(game.id)">
                复玩 · {{ game.title }}
              </button>
            </section>
            <article
              v-for="item in entries"
              :key="item.id"
              class="egg-item"
              :class="{ 'egg-item--unlocked': item.unlocked }"
              :data-testid="`egg-item-${item.id}`"
              :data-unlocked="String(item.unlocked)"
            >
              <img
                v-if="cardArtFor(item.unlocked, item.count)"
                :src="cardArtFor(item.unlocked, item.count)!"
                class="egg-item__card-bg"
                alt=""
                aria-hidden="true"
                @error="markCardBroken(cardArtFor(item.unlocked, item.count)!)"
              />
              <div class="egg-item__head">
                <span class="egg-item__idx num">#{{ String(item.index).padStart(2, '0') }}</span>
                <span class="egg-item__title">{{ item.title }}</span>
                <span v-if="item.unlocked" class="egg-item__count num">×{{ item.count }}</span>
                <Lock v-else :size="13" class="egg-item__lock" aria-hidden="true" />
              </div>
              <p class="egg-item__hint">线索：{{ item.hint }}</p>
              <div v-if="item.unlocked && item.lines.length" class="egg-lines">
                <button
                  v-for="line in item.lines"
                  :key="line.file"
                  type="button"
                  class="egg-line-btn"
                  :class="{ 'egg-line-btn--playing': activeFile === line.file }"
                  :title="`试听原声：${line.text}`"
                  :disabled="!allowed"
                  @click="playUnlockedLine(item.id, line.file)"
                >
                  <Volume2 :size="12" aria-hidden="true" />
                  <span>{{ line.text }}</span>
                </button>
              </div>
            </article>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.egg-mask {
  position: fixed;
  inset: 0;
  z-index: calc(var(--z-dialog, 9000) + 4);
  display: grid;
  place-items: center;
  padding: max(16px, env(safe-area-inset-top)) 14px max(16px, env(safe-area-inset-bottom));
  background: rgba(0, 0, 0, 0.68);
  backdrop-filter: blur(6px);
}
.egg-panel {
  width: min(520px, 100%);
  max-height: min(82dvh, 660px);
  display: flex;
  flex-direction: column;
  border: 1px solid var(--line-gold);
  border-radius: 12px;
  background: rgba(16, 13, 20, 0.97);
  box-shadow: 0 18px 44px rgba(0, 0, 0, 0.72), var(--glow-card);
  overflow: hidden;
}
.egg-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 14px 16px 10px;
}
.egg-head__title-wrap {
  display: flex;
  align-items: center;
  gap: 10px;
}
.egg-head__icon {
  color: var(--gold);
  flex: none;
}
.egg-head__title {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-hi);
}
.egg-head__sub {
  margin: 2px 0 0;
  font-size: 11px;
  color: var(--gold);
}
.egg-head__close {
  display: grid;
  place-items: center;
  width: 44px;
  height: 44px;
  border-radius: 8px;
  color: var(--text-2);
  cursor: pointer;
}
@media (hover: hover) {
  .egg-head__close:hover {
    color: var(--text-hi);
    background: rgba(255, 255, 255, 0.06);
  }
}
.egg-bar {
  height: 2px;
  background: rgba(255, 215, 0, 0.14);
}
.egg-bar__fill {
  display: block;
  height: 100%;
  background: var(--gold);
  transition: width 240ms ease;
}
.egg-audio-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 16px;
  border-bottom: 1px solid var(--line);
}
.egg-audio-row :deep(.sw) { position: relative; }
.egg-audio-row :deep(.sw)::before {
  content: '';
  position: absolute;
  inset: -12px -3px;
}
.egg-audio-row__label {
  font-size: 12.5px;
  color: var(--text);
}
.egg-audio-row__desc {
  margin-top: 2px;
  font-size: 11px;
  color: var(--text-2);
}
.egg-replays { display: flex; flex-wrap: wrap; gap: 6px; }
.egg-replays button { min-height: 44px; padding: 6px 10px; color: var(--text-hi); border: 1px solid var(--line-gold); border-radius: 8px; }
.egg-list {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  padding: 12px 16px 16px;
  display: flex;
  flex-direction: column;
  gap: 9px;
}
.egg-item {
  position: relative;
  overflow: hidden;
  padding: 10px 12px;
  border: 1px solid var(--line);
  border-radius: 9px;
  background: rgba(255, 255, 255, 0.025);
}
.egg-item__card-bg {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: cover;
  opacity: 0.14;
  pointer-events: none;
  user-select: none;
}
.egg-item__head,
.egg-item__hint,
.egg-lines {
  position: relative;
  z-index: 1;
}
.egg-item--unlocked {
  border-color: rgba(255, 215, 0, 0.34);
  background: rgba(255, 215, 0, 0.05);
}
.egg-item__head {
  display: flex;
  align-items: center;
  gap: 8px;
}
.egg-item__idx {
  font-size: 10.5px;
  color: var(--gold-dim);
}
.egg-item__title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-hi);
}
.egg-item:not(.egg-item--unlocked) .egg-item__title {
  color: var(--text-3);
  letter-spacing: 0.12em;
}
.egg-item__count {
  margin-left: auto;
  font-size: 10.5px;
  color: var(--gold);
}
.egg-item__lock {
  margin-left: auto;
  color: var(--text-3);
}
.egg-item__hint {
  margin: 4px 0 0;
  font-size: 11.5px;
  line-height: 1.5;
  color: var(--text-2);
}
.egg-lines {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 8px;
}
.egg-line-btn {
  min-height: 44px;
  min-width: 44px;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  max-width: 100%;
  padding: 5px 9px;
  border: 1px solid rgba(255, 215, 0, 0.28);
  border-radius: var(--r-pill);
  background: rgba(12, 10, 16, 0.78);
  color: var(--text);
  font-size: 11.5px;
  line-height: 1.35;
  text-align: left;
  cursor: pointer;
  transition: border-color var(--t-fast) ease, background-color var(--t-fast) ease, color var(--t-fast) ease;
}
.egg-line-btn:disabled { opacity: 0.7; cursor: default; }
@media (hover: hover) {
  .egg-line-btn:enabled:hover { border-color: var(--gold); color: var(--gold); }
}
.egg-line-btn--playing {
  border-color: var(--gold);
  background: rgba(255, 215, 0, 0.12);
  color: var(--gold);
}
.egg-line-btn svg {
  flex: none;
}
.egg-modal-enter-active,
.egg-modal-leave-active {
  transition: opacity 150ms ease;
}
.egg-modal-enter-from,
.egg-modal-leave-to {
  opacity: 0;
}
</style>
