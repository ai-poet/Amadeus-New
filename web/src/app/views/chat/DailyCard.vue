<script setup lang="ts">
import { currentHiddenTimelineIds, hideTimelineItem } from '@/app/services/diary/memoryBook';
import { computed, onMounted, onUnmounted, ref } from 'vue';
import { localDay, useCompanionStore, type Activity } from '@/app/stores/companion';
import { archiveState, getMemory, notesModified } from '@/app/services/memory/localMemory';
import { mayShare } from '@/app/services/memory/modelContext';
import { contactProfile, subjectGeneration } from '@/app/platform/quoteProjection';
import { toast } from '@/app/platform/feedback';
import { sanitizeSummary } from '@/app/services/diary/memoryCallback';
import { getPrefs, onPrefsChange } from '@/app/platform/prefs';
import { evaluateTodayAnniversaries } from '@/app/services/anniversary/anniversary';
import { useCompanionStorage } from '@/app/services/companion/useCompanionStorage';
import { resolveTodayLifeState } from '@/app/services/companion/lifeRhythm';
import { getSmallThingsBundle, smallThingsRevision } from '@/app/services/companion/smallThings';
import { ensureRecentDiary, describeDiarySourceActivity } from '@/app/services/diary/dailyDiary';
import MemoryCallbackCard from '@/app/components/diary/MemoryCallbackCard.vue';
import { getRelationshipSummary, relationshipRevision } from '@/app/services/relationship/relationship';

const emit = defineEmits<{ start: [kind: string]; openMemoryBook: [] }>();
const store = useCompanionStore();
useCompanionStorage();
const open = ref(false);
const now = ref(new Date());
const choices = [
  ['focus', '专注一会儿'],
  ['music', '听首歌'],
  ['quiz', '答三道题'],
];
const selected = computed(() => choices.find(([v]) => v === store.state.checkpoint));
const reviewable = computed(() => {
  void subjectGeneration.value;
  const hidden = currentHiddenTimelineIds();
  return hidden.has('*') ? [] : (store.state.activities ?? []).filter(a => !hidden.has('activity:' + a.id));
});
function describeForReview(activity: Activity) {
  return activity.kind === 'video' ? '一起看' : describeDiarySourceActivity(activity);
}
const summary = computed(() => {
  const yesterday = new Date(now.value);
  yesterday.setDate(yesterday.getDate() - 1);
  if (
    mayShare('archive') &&
    archiveState.value === 'primary' &&
    notesModified.value &&
    localDay(new Date(notesModified.value)) === localDay(yesterday)
  ) {
    const note = sanitizeSummary(getMemory('notes').trim().split('\n').pop()?.replace(/^-\s*/, ''));
    if (note) return '昨天更新的本机笔记里有「' + note.slice(0, 40) + '」，今天要不要继续？';
  }
  const a = reviewable.value.find(item => item.id === store.state.days.lastActivityRef);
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
const brokenProps = ref(new Set<string>());
const heartBroken = ref(false);
const trustBroken = ref(false);
const lifeState = computed(() =>
  resolveTodayLifeState({
    now: now.value,
    assetAvailable: path => !brokenProps.value.has(path),
  }),
);
const phase = computed(() => ({
  morning: '晨间小事', afternoon: '午间调整', evening: '晚间回顾', 'late-night': '深夜小记',
})[lifeState.value.daypart]);
const reminders = ref(getPrefs().anniversaryReminders);
const showRelationship = ref(getPrefs().relationship);
const showSmallThings = ref(getPrefs().smallThings);
onUnmounted(
  onPrefsChange((p) => {
    reminders.value = p.anniversaryReminders;
    showRelationship.value = p.relationship;
    showSmallThings.value = p.smallThings;
  }),
);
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
const relationshipSummary = computed(() => {
  void subjectGeneration.value;
  void relationshipRevision.value;
  if (!showRelationship.value || !contactProfile() || !store.state.revision || store.state.closed || store.state.paused) return null;
  return getRelationshipSummary({
    iconAvailable: (path) => {
      if (path.includes('heart-bond')) return !heartBroken.value;
      if (path.includes('trust-shield')) return !trustBroken.value;
      return true;
    },
  });
});
const smallThingsCount = computed(() => {
  void subjectGeneration.value;
  void smallThingsRevision.value;
  if (!showSmallThings.value || !contactProfile() || !store.state.revision || store.state.closed || store.state.paused) return null;
  const bundle = getSmallThingsBundle({ now: now.value, enabled: true });
  return {
    done: bundle.daily.filter((i) => i.completed).length,
    total: bundle.daily.length,
  };
});
async function removeActivity(id: string) {
  const profile = contactProfile();
  const generation = subjectGeneration.value;
  await store.control('delete', id);
  if (profile && generation === subjectGeneration.value && !store.error &&
      !store.state.activities?.some(a => a.id === id) && !hideTimelineItem('activity:' + id, profile)) {
    toast('活动已移除，相关日记未能隐藏，请检查本机存储。', 'error');
  }
}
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
  document.addEventListener('visibilitychange', refresh);
  timer = setInterval(refresh, 60000);
});
onUnmounted(() => {
  refreshId++;
  window.removeEventListener('focus', refresh);
  document.removeEventListener('visibilitychange', refresh);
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
      <small>{{ store.persistent ? '陪伴档案仅存本机' : '活动进度仅本次有效，日记和关系数值保存在本机' }}</small>
      <div class="daily__life" data-testid="daily-life-state">
        <div class="daily__life-head">
          <img
            v-if="lifeState.activity.propPath"
            :src="lifeState.activity.propPath"
            :alt="lifeState.activity.propAlt"
            width="24"
            height="24"
            class="daily__life-icon"
            @error="brokenProps.add(lifeState.activity.propPath)"
          />
          <span v-else class="daily__life-fallback">{{ lifeState.activity.fallbackText }}</span>
          <span class="daily__life-meta">
            {{ lifeState.seasonLabel }} · {{ lifeState.isWeekend ? '周末' : '工作日' }}{{ lifeState.daypartLabel }} · {{ lifeState.activity.label }}
          </span>
        </div>
        <p class="daily__life-greeting">{{ lifeState.greeting }}</p>
      </div>
      <p v-if="store.error" role="status">{{ store.error }}</p>
      <template v-if="!store.state.revision || store.state.closed || store.state.paused">
        <p>{{ store.awaitingConsent ? '要保留这次活动，以后接着做吗？' : '开启后会记录活动、时间和进度，随时可以暂停。' }}</p>
        <button @click="store.control('resume')">{{ store.state.revision ? '恢复' : '开启接续' }}</button>
      </template>
      <template v-else>
        <p>{{ summary }}</p>
        <div v-if="relationshipSummary" class="daily__rel" data-testid="daily-relationship-bar">
          <span class="daily__rel-lv">Lv.{{ relationshipSummary.level }} {{ relationshipSummary.title }}</span>
          <span class="daily__rel-stat">
            <img
              v-if="relationshipSummary.heartIcon.path"
              :src="relationshipSummary.heartIcon.path"
              alt=""
              width="16"
              height="16"
              @error="heartBroken = true"
            />
            <span v-else>{{ relationshipSummary.heartIcon.fallbackText }}</span>
            <span v-if="relationshipSummary.heartIcon.path">好感</span> {{ relationshipSummary.affinity }}
          </span>
          <span class="daily__rel-stat">
            <img
              v-if="relationshipSummary.trustIcon.path"
              :src="relationshipSummary.trustIcon.path"
              alt=""
              width="16"
              height="16"
              @error="trustBroken = true"
            />
            <span v-else>{{ relationshipSummary.trustIcon.fallbackText }}</span>
            <span v-if="relationshipSummary.trustIcon.path">信任</span> {{ relationshipSummary.trust }}
          </span>
          <small>{{ relationshipSummary.isMaxLevel ? '已达最高等级' : '距下一级还差 ' + relationshipSummary.pointsNeededForNext + ' 点' }}</small>
        </div>
        <MemoryCallbackCard :now="now" compact />
        <p v-if="todayAnniversary" class="daily__anniv" data-testid="daily-anniversary-hint">
          ◆ {{ todayAnniversary.title }}：{{ todayAnniversary.line }}
        </p>
        <button v-if="smallThingsCount" class="daily__st-hint" type="button" data-testid="daily-small-things-hint"
          @click="emit('openMemoryBook'); open = false">
          选一件今日小事 · {{ smallThingsCount.done }}/{{ smallThingsCount.total }}
        </button>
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
        <details v-if="reviewable.length">
          <summary>回顾与删除</summary>
          <div v-for="a in reviewable" :key="a.id">
            {{ a.day }} · {{ describeForReview(a) }}
            <button :aria-label="'删除 ' + a.day + ' ' + describeForReview(a)" @click="removeActivity(a.id)">删除</button>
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
  max-height: 49vh;
  max-height: 49dvh;
  overflow-wrap: anywhere;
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
.daily__life {
  margin: 6px 0;
  padding: 7px 9px;
  border-radius: 8px;
  border: 1px solid rgba(255, 215, 0, 0.25);
  background: rgba(255, 255, 255, 0.03);
}
.daily__life-head {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11.5px;
  color: var(--gold);
}
.daily__life-icon {
  width: 22px;
  height: 22px;
  object-fit: contain;
  flex: 0 0 auto;
}
.daily__life-fallback {
  font-size: 10.5px;
  padding: 1px 5px;
  border: 1px solid var(--gold-dim);
  border-radius: 6px;
}
.daily__life-greeting {
  margin: 4px 0 0;
  font-size: 12px;
  line-height: 1.5;
}
.daily__rel {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin: 6px 0;
  font-size: 12px;
}
.daily__rel-lv {
  color: var(--gold);
  font-weight: 600;
}
.daily__rel-stat {
  display: inline-flex;
  align-items: center;
  gap: 3px;
}
.daily__st-hint {
  margin: 4px 0 6px;
  font-size: 11.5px;
  color: var(--text-2);
}
</style>
