<script setup lang="ts">
import { BookMarked, Check, Headphones, Pause, Volume2 } from 'lucide-vue-next';
import { computed, onBeforeUnmount, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import { AmButton, AmPageHeader, AmStatusBar } from '@/app/components/am';
import { useEasterEggAudio } from '@/app/composables/useEasterEggAudio';
import { useEasterEggGallery } from '@/app/composables/useEasterEggGallery';
import { backOrChat } from '@/app/router/backButton';
import { playSfxAudio, stopSfx } from '@/app/services/audio/sfx';
import { shouldPlayEasterEggAudio } from '@/app/services/easterEgg';
import { quizQuestion, type QuizAction } from '@/app/services/quiz';
import { useQuizStore } from '@/app/stores/quiz';

const router = useRouter();
const quiz = useQuizStore();
const gallery = useEasterEggGallery();
const { allowed, guard } = useEasterEggAudio();
const busy = ref(false);
const textOnly = ref(false);
const playing = ref(false);
const failed = ref(false);
const game = computed(() => quiz.progress);
const question = computed(() => game.value && quizQuestion(game.value, allowed.value && !textOnly.value));
const rewards = computed(() => gallery.entries.value.filter(entry => game.value?.earned.includes(entry.id)));
let timeout: ReturnType<typeof setTimeout> | undefined;

function silence() {
  clearTimeout(timeout);
  stopSfx('egg');
  playing.value = false;
}

function useText() {
  textOnly.value = true;
  silence();
}

function listen() {
  const file = question.value?.audio;
  if (!file || !shouldPlayEasterEggAudio(guard.value)) return useText();
  silence();
  playing.value = true;
  // 媒体加载可能一直挂起。随时可以主动切回文字，也为无回执的 WebView 兜底。
  timeout = setTimeout(useText, 10000);
  try {
    playSfxAudio(file, {
      egg: true, volume: 0.72, onError: useText,
      onEnded: () => { clearTimeout(timeout); playing.value = false; },
    });
  } catch { useText(); }
}

async function act(action: QuizAction) {
  if (busy.value) return;
  busy.value = true;
  failed.value = false;
  silence();
  try { await quiz.submit(action); }
  catch { failed.value = true; }
  finally { busy.value = false; }
}

function sync(event: StorageEvent) {
  if (event.key === quiz.key || event.key === null) quiz.refresh();
}
quiz.refresh();
window.addEventListener('storage', sync);
watch([() => game.value?.gameId, () => game.value?.cursor, () => game.value?.paused], () => {
  silence();
  textOnly.value = false;
});
onBeforeUnmount(() => {
  window.removeEventListener('storage', sync);
  silence();
  if (gallery.open.value) gallery.closeGallery();
});
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <div class="quiz">
        <AmPageHeader title="猜梗小游戏" eyebrow="离线可用">
          <template #action>
            <button type="button" class="page__back" @click="backOrChat(router)">返回舞台</button>
          </template>
        </AmPageHeader>

        <section aria-live="polite" aria-atomic="true">
          <template v-if="!game">
            <Headphones class="signal" :size="36" aria-hidden="true" />
            <h2>还记得实验室的暗号吗？</h2>
            <p>每局三题，每题选一个答案。答错会给线索，重试不扣分。</p>
            <p>原声要点一下才会播放，也可以全程看文字。</p>
            <AmButton variant="primary" block :disabled="busy" @click="act({ type: 'start' })">开始游戏</AmButton>
          </template>

          <template v-else-if="game.cursor === 3">
            <h2>本局得分 {{ game.answers.length }} / 3</h2>
            <p>答对 {{ game.cursor }} 题 · 已完成 {{ game.completed }} 局</p>
            <p v-if="rewards.length" class="reward">新解锁「{{ rewards.map(entry => entry.title).join('」「') }}」</p>
            <p v-else>本局没有新彩蛋，去图鉴看看剩下的线索吧。</p>
            <AmButton variant="primary" block :disabled="busy" @click="act({ type: 'start' })">下一局</AmButton>
          </template>

          <template v-else-if="game.paused">
            <h2>已暂停</h2>
            <p>答对了 {{ game.cursor }} 题，继续时从第 {{ game.cursor + 1 }} 题开始。</p>
            <AmButton variant="primary" block :disabled="busy" @click="act({ type: 'resume' })">继续游戏</AmButton>
          </template>

          <template v-else-if="question">
            <div class="turn">
              <span>第 {{ game.cursor + 1 }} / 3 题 · {{ question.audio ? '听原声' : '猜梗' }}</span>
              <button type="button" :disabled="busy" @click="act({ type: 'pause' })">
                <Pause :size="16" aria-hidden="true" />暂停
              </button>
            </div>
            <div class="track" aria-hidden="true">
              <i v-for="i in 3" :key="i" :class="{ complete: i <= game.cursor, current: i === game.cursor + 1 }" />
            </div>
            <h2>{{ question.prompt }}</h2>
            <div v-if="question.audio" class="audio">
              <AmButton size="md" @click="playing ? silence() : listen()">
                <Volume2 :size="16" aria-hidden="true" />{{ playing ? '停止播放' : '播放原声' }}
              </AmButton>
              <button type="button" @click="useText">改看文字</button>
            </div>
            <div :key="question.id" class="choices">
              <button
                v-for="(choice, index) in question.choices" :key="choice" type="button"
                :disabled="busy" @click="act({ type: 'answer', id: question.id, choice: index })"
              >
                <span aria-hidden="true">{{ 'ABC'[index] }}</span>{{ choice }}
              </button>
            </div>
            <p v-if="game.hint" class="reward">再试一次。{{ question.hint }}</p>
            <p v-else class="score"><Check :size="16" aria-hidden="true" />已答对 {{ game.cursor }} 题</p>
          </template>
        </section>

        <p v-if="failed" role="alert">这一步没能保存，请再试一次。</p>
        <footer>
          <span>{{ quiz.persistent ? '进度仅保存在本机' : '仅本次可用，未保存到本机' }}</span>
          <button v-if="!game || game.paused || game.cursor === 3" type="button" @click="gallery.openGallery">
            <BookMarked :size="16" aria-hidden="true" />彩蛋图鉴
          </button>
        </footer>
      </div>
    </div>
  </div>
</template>

<style scoped>
.quiz { width: min(100%, 520px); margin: 0 auto; color: var(--text); }
section {
  padding: clamp(16px, 4vw, 28px);
  border: 1px solid var(--line-gold);
  border-radius: 16px;
  background: var(--bg-bar);
}
h2 { margin: 16px 0; font-size: clamp(18px, 4vw, 22px); line-height: 1.5; color: var(--text-hi); }
p { margin: 10px 0; font-size: 14px; line-height: 1.75; color: var(--text-2); }
section > :deep(.btn) { margin-top: 16px; }
button, .quiz :deep(.btn) { min-height: 44px; min-width: 44px; }
button { display: inline-flex; align-items: center; justify-content: center; gap: 6px; color: var(--gold); cursor: pointer; }
button:focus-visible { outline: 2px solid var(--gold); outline-offset: 3px; }
button:disabled { cursor: default; }
.turn, .audio, .score, footer { display: flex; gap: 12px; align-items: center; }
.turn, footer { justify-content: space-between; font-size: 13px; }
.track { display: flex; gap: 6px; }
.track i { flex: 1; height: 3px; border-radius: 2px; background: var(--line); }
.track .complete { background: var(--gold); }
.track .current { background: var(--gold-dim); }
.audio { flex-wrap: wrap; margin-bottom: 16px; font-size: 14px; }
.choices { display: grid; gap: 10px; }
.choices button {
  justify-content: flex-start;
  min-height: 54px;
  padding: 10px 14px;
  gap: 16px;
  text-align: left;
  font-size: 16px;
  border-radius: 10px;
  border: 1px solid var(--line);
  color: var(--text-hi);
  background: var(--bg);
}
.choices span { font: 600 14px var(--font-mono); color: var(--gold); }
@media (hover: hover) {
  .choices button:enabled:hover { border-color: var(--gold-dim); }
}
.choices button:enabled:active { border-color: var(--gold); }
.signal, .reward, .turn { color: var(--gold); }
.score, .reward { margin: 18px 0 0; }
footer { min-height: 44px; margin-top: 12px; color: var(--text-2); }
footer button { flex: none; }
</style>
