<script setup lang="ts">
import { currentHiddenTimelineIds } from '@/app/services/diary/memoryBook';
import { computed, onMounted, onUnmounted, ref } from 'vue';
import { localDay, useCompanionStore } from '@/app/stores/companion';
import { archiveState, getMemory, notesModified } from '@/app/services/memory/localMemory';
import { mayShare } from '@/app/services/memory/modelContext';
import { contactProfile, subjectGeneration } from '@/app/platform/quoteProjection';
import { getPrefs, onPrefsChange } from '@/app/platform/prefs';
import { evaluateTodayAnniversaries } from '@/app/services/anniversary/anniversary';
import { ensureRecentDiary } from '@/app/services/diary/dailyDiary';

const emit = defineEmits<{ start: [kind: string]; openMemoryBook: [] }>();
const store = useCompanionStore();
const open = ref(false);
const now = ref(new Date());
const choices = [
  ['focus', '专注一会儿'],
  ['music', '听首歌'],
  ['quiz', '答三道题'],
];
const selected = computed(() => choices.find(([v]) => v === store.state.checkpoint));
const last = computed(() => store.state.activities?.find((a) => a.id === store.state.days.lastActivityRef));
const summary = computed(() => {
  const yesterday = new Date(now.value);
  yesterday.setDate(yesterday.getDate() - 1);
  if (
    mayShare('archive') &&
    archiveState.value === 'primary' &&
    notesModified.value &&
    localDay(new Date(notesModified.value)) === localDay(yesterday)
  ) {
    const note = getMemory('notes').trim().split('\n').pop()?.replace(/^-\s*/, '').slice(0, 40);
    if (note) return '昨天你提到「' + note + '」，今天要不要继续？';
  }
  const a = last.value;
  if (a?.kind === 'video') return '还想继续一起看吗？';
  if (a?.kind === 'focus' || a?.kind === 'music') {
    const minutes = Math.floor(a.result / 60);
    return (
      '上次' +
      (a.kind === 'focus' ? '专注' : '听歌') +
      '了' +
      (minutes ? minutes + ' 分钟' : '不到一分钟') +
      '，今天要不要继续？'
    );
  }
  return selected.value ? '上次选了「' + selected.value[1] + '」，今天要不要继续？' : '今天想一起做哪件小事？';
});
const phase = computed(() =>
  now.value.getHours() < 12 ? '晨间小事' : now.value.getHours() < 18 ? '午间调整' : '晚间回顾',
);
const reminders = ref(getPrefs().anniversaryReminders);
onUnmounted(onPrefsChange(p => { reminders.value = p.anniversaryReminders; }));
const todayAnniversary = computed(() => {
  if (!store.state.revision || store.state.closed || store.state.paused) return null;
  if (!reminders.value) return null;
  const list = evaluateTodayAnniversaries({
    hiddenIds: currentHiddenTimelineIds(),
    activities: store.state.activities ?? [],
    now: now.value,
    enabled: true,
  });
  return list.find((m) => !m.isFestival) ?? null;
});
const labels = {
  focus: '专注',
  music: '听歌',
  video: '一起看',
  pet: '摸头',
  outfit: '换装',
  egg: '彩蛋',
  answered: '已接来电',
  missed: '未接来电',
};
let timer: ReturnType<typeof setInterval>;
let refreshId = 0;
async function refresh() {
  const request = ++refreshId;
  const generation = subjectGeneration.value;
  now.value = new Date();
  await store.refresh();
  if (request !== refreshId || generation !== subjectGeneration.value || !contactProfile() || store.error) return;
  if (store.state.revision > 0 && !store.state.closed && !store.state.paused && store.state.activities?.length) {
    ensureRecentDiary({ activities: store.state.activities, now: now.value });
  }
}
onMounted(() => {
  refresh();
  window.addEventListener('focus', refresh);
  timer = setInterval(refresh, 60000);
});
onUnmounted(() => {
  refreshId++;
  window.removeEventListener('focus', refresh);
  clearInterval(timer);
});
</script>
<template>
  <aside class="daily" data-testid="daily-card" @pointerdown.stop @click.stop>
    <button
      type="button"
      :aria-expanded="open"
      @click="
        open = !open;
        refresh();
      "
    >
      {{
        store.state.closed
          ? '恢复每日接续'
          : store.state.paused
            ? '接续已暂停'
            : store.awaitingConsent
              ? '保留这次进度？'
              : phase
      }}
    </button>
    <section v-if="open">
      <small>{{ store.persistent ? '仅存本机' : '仅本次 · 关闭窗口后不保留' }}</small>
      <p v-if="store.error" role="status">{{ store.error }}</p>
      <template v-if="!store.state.revision || store.state.closed || store.state.paused">
        <p>{{ store.awaitingConsent ? '要保留这次活动，以后接着做吗？' : '开启后只记录进度和次数，随时可以暂停。' }}</p>
        <button @click="store.control('resume')">{{ store.state.revision ? '恢复' : '开启接续' }}</button>
      </template>
      <template v-else>
        <p>{{ summary }}</p>
        <p v-if="todayAnniversary" class="daily__anniv" data-testid="daily-anniversary-hint">
          ◆ {{ todayAnniversary.title }}：{{ todayAnniversary.line }}
        </p>
        <button
          v-for="[key, label] in choices"
          :key="key"
          :aria-pressed="store.state.checkpoint === key"
          @click="store.control('choose', key)"
        >
          {{ label }}
        </button>
        <button
          v-if="selected"
          @click="
            emit('start', selected[0]);
            open = false;
          "
        >
          继续{{ selected[1] }}
        </button>
        <details v-if="last">
          <summary>回顾与删除</summary>
          <div v-for="a in store.state.activities" :key="a.id">
            {{ a.day }} · {{ labels[a.kind] }}
            <button @click="store.control('delete', a.id)">删除</button>
          </div>
        </details>
        <button @click="store.control('pause')">暂停</button>
      </template>
      <button
        v-if="!store.state.closed"
        @click="
          store.control('close');
          open = false;
        "
      >
        关闭接续
      </button>
      <button
        type="button"
        @click="
          emit('openMemoryBook');
          open = false;
        "
      >
        回忆册与日记
      </button>
      <button @click="open = false">收起</button>
    </section>
  </aside>
</template>
<style scoped>
.daily {
  position: absolute;
  z-index: 5;
  top: calc(50% + 82px);
  right: 10px;
  color: var(--text-1);
  font-size: 13px;
}
.daily button,
.daily section {
  color: inherit;
  background: rgba(15, 14, 18, 0.96);
  border: 1px solid var(--gold-dim);
  border-radius: 10px;
}
.daily button {
  padding: 6px 10px;
  min-height: 38px;
  cursor: pointer;
}
.daily section {
  position: absolute;
  right: 0;
  bottom: 100%;
  width: min(310px, 88vw);
  max-height: 49dvh;
  overflow: auto;
  padding: 14px;
  line-height: 1.6;
}
.daily section button {
  margin: 3px;
}
.daily small,
.daily button[aria-pressed='true'] {
  color: var(--gold);
}
.daily summary {
  cursor: pointer;
  padding: 8px 0;
}
.daily__anniv {
  margin: 6px 0;
  padding: 6px 8px;
  border-radius: 8px;
  border: 1px solid rgba(255, 215, 0, 0.35);
  background: rgba(255, 215, 0, 0.08);
  color: var(--gold);
  font-size: 12px;
}
</style>
