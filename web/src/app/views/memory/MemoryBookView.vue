<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import {
  AmBadge,
  AmButton,
  AmCard,
  AmDialog,
  AmEmpty,
  AmNavDrawer,
  AmPageHeader,
  AmStatusBar,
} from '@/app/components/am';
import AnniversaryCard from '@/app/components/anniversary/AnniversaryCard.vue';
import SmallThingsCard from '@/app/components/companion/SmallThingsCard.vue';
import DailyGazetteCard from '@/app/components/diary/DailyGazetteCard.vue';
import DiaryCard from '@/app/components/diary/DiaryCard.vue';
import MemoryCallbackCard from '@/app/components/diary/MemoryCallbackCard.vue';
import LetterBox from '@/app/components/letters/LetterBox.vue';
import RelationshipCard from '@/app/components/relationship/RelationshipCard.vue';
import { ALPHA8_CARD_ASSETS } from '@/app/services/alpha8/assetMap';
import { getPrefs, onPrefsChange, setPrefs } from '@/app/platform/prefs';
import { useCompanionStore } from '@/app/stores/companion';
import { contactProfile, subjectGeneration } from '@/app/platform/quoteProjection';
import { toast } from '@/app/platform/feedback';
import { useCompanionStorage } from '@/app/services/companion/useCompanionStorage';
import { resolveTodayLifeState } from '@/app/services/companion/lifeRhythm';
import { useLocalClock } from '@/app/services/diary/useLocalClock';
import {
  DIARY_TAG_TYPE_LABEL,
  diaryRevision,
  clearAllDiaries,
  deleteDiary,
  listDiaries,
} from '@/app/services/diary/dailyDiary';
import {
  buildTimeline,
  groupTimelineByDay,
  hideTimelineItem, hideTimelineItems, timelineRevision,
  loadHiddenTimelineIds,
  type TimelineItem,
} from '@/app/services/diary/memoryBook';

/**
 * A3 回忆册 + C3 我们的小日报汇总页（/memory-book）：
 * - 按天翻阅轻日记、陪伴档案活动与真实可推导里程碑；
 * - 支持删单条、清空（均需确认）；不复制聊天原文、无打卡/断签压力。
 */
const router = useRouter();
const companion = useCompanionStore();
useCompanionStorage();

const diaryEnabled = ref(getPrefs().diary);
const gazetteEnabled = ref(getPrefs().dailyGazette);
const smallThingsEnabled = ref(getPrefs().smallThings);
const relationshipEnabled = ref(getPrefs().relationship);
const brokenProps = ref(new Set<string>());
const version = ref(0);
const clock = useLocalClock(() => companion.state);
const selectedDay = ref<string>('all');
const pendingRemove = ref<TimelineItem | null>(null);
const confirmClearOpen = ref(false);

const todayLife = computed(() =>
  resolveTodayLifeState({
    now: clock.value,
    assetAvailable: path => !brokenProps.value.has(path),
  }),
);

let offPrefs: (() => void) | null = null;
onMounted(() => {
  void companion.refresh();
  offPrefs = onPrefsChange((p) => {
    diaryEnabled.value = p.diary;
    gazetteEnabled.value = p.dailyGazette;
    smallThingsEnabled.value = p.smallThings;
    relationshipEnabled.value = p.relationship;
    version.value += 1;
  });
});
onBeforeUnmount(() => {
  offPrefs?.();
  offPrefs = null;
});

const timeline = computed(() => {
  void version.value;
  void subjectGeneration.value;
  void diaryRevision.value;
  void timelineRevision.value;
  if (!contactProfile() || companion.state.closed) return [];
  const diaries = diaryEnabled.value ? listDiaries() : [];
  const hiddenIds = loadHiddenTimelineIds();
  return buildTimeline({
    now: clock.value,
    activities: companion.state.activities ?? [],
    diaries,
    hiddenIds,
  });
});

const dayGroups = computed(() => groupTimelineByDay(timeline.value));
const dayOptions = computed(() => dayGroups.value.map((g) => g.day));
const visibleGroups = computed(() =>
  selectedDay.value === 'all'
    ? dayGroups.value
    : dayGroups.value.filter((g) => g.day === selectedDay.value),
);

function kindLabel(kind: TimelineItem['kind']): string {
  switch (kind) {
    case 'diary':
      return '轻日记';
    case 'milestone':
      return '里程碑';
    default:
      return '陪伴记录';
  }
}

function kindTone(kind: TimelineItem['kind']): 'gold' | 'success' | 'neutral' {
  if (kind === 'diary') return 'gold';
  if (kind === 'milestone') return 'success';
  return 'neutral';
}

watch(subjectGeneration, () => {
  pendingRemove.value = null;
  confirmClearOpen.value = false;
  selectedDay.value = 'all';
}, { flush: 'sync' });
watch(dayOptions, days => {
  if (!days.includes(selectedDay.value)) selectedDay.value = 'all';
});

function confirmRemoveSingle() {
  const item = pendingRemove.value;
  pendingRemove.value = null;
  if (!item) return;
  const ok = item.kind === 'diary' && item.sourceId ? deleteDiary(item.sourceId) : hideTimelineItem(item.id);
  if (!ok) toast('没有完整移除，请检查本机存储。', 'error');
}

function confirmClearAll() {
  confirmClearOpen.value = false;
  const ids = timeline.value.filter(i => i.kind !== 'diary').map(i => i.id);
  if (!hideTimelineItems(ids) || !clearAllDiaries()) toast('未能完整清空，请检查本机存储。', 'error');
  selectedDay.value = 'all';
}

function jumpTo(target: 'letters' | 'diary' | 'timeline') {
  const section = document.getElementById('mb-' + target);
  section?.focus({ preventScroll: true });
  section?.scrollIntoView({ block: 'start' });
}

function reopenDiary() {
  setPrefs({ diary: true });
}

function reopenGazette() {
  setPrefs({ dailyGazette: true });
}

function reopenSmallThings() {
  setPrefs({ smallThings: true });
}

function reopenRelationship() {
  setPrefs({ relationship: true });
}
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div :key="subjectGeneration" class="page__body">
      <AmPageHeader title="回忆册与日记" eyebrow="本机陪伴记录">
        <template #action>
          <button class="page__back" @click="router.back()">返回</button>
        </template>
      </AmPageHeader>

      <p v-if="!contactProfile()" role="status">请先选择账号和角色，再查看回忆册。</p>
      <AmCard v-else-if="companion.state.closed" variant="hint">
        <div class="mb-off">
          <span role="status">{{ companion.error || '陪伴档案已关闭。恢复接续后会继续记录活动和进度。' }}</span>
          <AmButton size="sm" variant="outline" @click="companion.control('resume')">恢复接续</AmButton>
        </div>
      </AmCard>
      <template v-else>
        <AmCard class="mb-life" data-testid="memory-book-life-state">
          <div class="mb-life__row">
            <img
              v-if="todayLife.activity.propPath"
              :src="todayLife.activity.propPath"
              :alt="todayLife.activity.propAlt"
              width="32"
              height="32"
              class="mb-life__icon"
              @error="brokenProps.add(todayLife.activity.propPath)"
            />
            <span v-else class="mb-life__fallback">{{ todayLife.activity.fallbackText }}</span>
            <div class="mb-life__body">
              <div class="mb-life__meta">
                <span>{{ todayLife.seasonLabel }}</span>
                <span>·</span>
                <span>{{ todayLife.isWeekend ? '周末' : '工作日' }}{{ todayLife.daypartLabel }}</span>
                <span v-if="todayLife.festival">· {{ todayLife.festival.name }}</span>
                <span>· 她正在{{ todayLife.activity.label }}</span>
              </div>
              <p class="mb-life__greeting">{{ todayLife.greeting }} {{ todayLife.activity.description }}</p>
            </div>
          </div>
        </AmCard>

        <div class="mb-top am-grid-2">
          <RelationshipCard />
          <AmCard v-if="!relationshipEnabled" variant="hint" data-testid="memory-book-relationship-off">
            <div class="mb-off">
              <span>好感与信任数值展示当前已隐藏（不影响日常互动）。</span>
              <AmButton size="sm" variant="outline" @click="reopenRelationship">重新显示</AmButton>
            </div>
          </AmCard>

          <MemoryCallbackCard />

          <SmallThingsCard @jump="jumpTo" @completed="version += 1" />
          <AmCard v-if="!smallThingsEnabled" variant="hint" data-testid="memory-book-smallthings-off">
            <div class="mb-off">
              <span>「今日三件小事」当前已隐藏。</span>
              <AmButton size="sm" variant="outline" @click="reopenSmallThings">重新显示</AmButton>
            </div>
          </AmCard>

          <DiaryCard id="mb-diary" tabindex="-1" @changed="version += 1" />
          <AmCard v-if="!diaryEnabled" id="mb-diary" tabindex="-1" variant="hint" data-testid="memory-book-diary-off">
            <div class="mb-off">
              <span>「她的今天」轻日记当前已关闭，不会生成新日记。</span>
              <AmButton size="sm" variant="outline" @click="reopenDiary">重新开启</AmButton>
            </div>
          </AmCard>

          <DailyGazetteCard />
          <AmCard v-if="!gazetteEnabled" variant="hint" data-testid="memory-book-gazette-off">
            <div class="mb-off">
              <span>「我们的小日报」文字卡当前已隐藏。</span>
              <AmButton size="sm" variant="outline" @click="reopenGazette">重新显示</AmButton>
            </div>
          </AmCard>

          <AnniversaryCard />
        </div>
      </template>
      <LetterBox v-if="contactProfile()" id="mb-letters" tabindex="-1" />

      <AmCard id="mb-timeline" tabindex="-1" class="mb-timeline" data-testid="memory-book-timeline">
        <div class="mb-bar">
          <div>
            <h2 class="mb-title">回忆时间线</h2>
            <p class="mb-sub">从本机陪伴档案和轻日记整理，不复制聊天原文。</p>
          </div>
          <AmButton
            v-if="timeline.length"
            size="sm"
            variant="danger"
            data-testid="memory-book-clear-btn"
            @click="confirmClearOpen = true"
          >
            清空
          </AmButton>
        </div>

        <div v-if="dayOptions.length > 1" class="mb-days" role="group" aria-label="按天翻看">
          <button
            type="button"
            class="mb-day-pill" :aria-pressed="selectedDay === 'all'"
            :class="{ 'mb-day-pill--active': selectedDay === 'all' }"
            @click="selectedDay = 'all'"
          >
            全部（{{ dayOptions.length }} 天）
          </button>
          <button
            v-for="day in dayOptions"
            :key="day"
            type="button"
            class="mb-day-pill num" :aria-pressed="selectedDay === day"
            :class="{ 'mb-day-pill--active': selectedDay === day }"
            @click="selectedDay = day"
          >
            {{ day }}
          </button>
        </div>

        <AmEmpty
          v-if="!visibleGroups.length"
          title="回忆册还空着"
          hint="一起专注、听歌、通话或摸摸头后，那些真实发生的瞬间会按天留在这里。"
        />

        <div v-else class="mb-groups">
          <section v-for="group in visibleGroups" :key="group.day" class="mb-group">
            <h3 class="mb-group__day num">◆ {{ group.day }}</h3>
            <ul class="mb-items">
              <li
                v-for="item in group.items"
                :key="item.id"
                class="mb-item"
                :class="{ 'mb-item--milestone': item.kind === 'milestone' }"
                :style="item.kind === 'milestone' ? { '--mb-card-bg': `url(${ALPHA8_CARD_ASSETS.commemorative})` } : undefined"
              >
                <div class="mb-item__main">
                  <div class="mb-item__head">
                    <AmBadge :tone="kindTone(item.kind)">{{ kindLabel(item.kind) }}</AmBadge>
                    <span class="mb-item__title">{{ item.title }}</span>
                  </div>
                  <p v-if="item.detail" class="mb-item__detail">{{ item.detail }}</p>
                  <div v-if="item.tags?.length" class="mb-item__tags">
                    <span
                      v-for="tag in item.tags"
                      :key="`${tag.type}:${tag.label}`"
                      class="mb-item__tag"
                      :title="DIARY_TAG_TYPE_LABEL[tag.type]"
                    >
                      #{{ tag.label }}
                    </span>
                  </div>
                  <p v-if="item.remembered?.length" class="mb-item__remembered">
                    {{ item.day === todayLife.day ? '她今天记住了什么' : '她那天记住了什么' }} · {{ item.remembered.join(' · ') }}
                  </p>
                </div>
                <AmButton
                  v-if="item.removable"
                  size="sm"
                  variant="ghost"
                  :aria-label="'删除 ' + group.day + ' ' + item.title"
                  data-testid="memory-book-remove-item"
                  @click="pendingRemove = item"
                >
                  删除
                </AmButton>
              </li>
            </ul>
          </section>
        </div>
      </AmCard>
    </div>

    <AmDialog
      :open="Boolean(pendingRemove)"
      title="删除这条回忆"
      :message="pendingRemove ? `确定删掉「${pendingRemove.title}」吗？日记会从本机删除。移除活动会隐藏相关日记和回扣，陪伴档案仍保留。` : ''"
      confirm-text="删除"
      danger
      @confirm="confirmRemoveSingle"
      @cancel="pendingRemove = null"
    />

    <AmDialog
      :open="confirmClearOpen"
      title="清空回忆册"
      message="将删除本机保存的全部轻日记并移除当前时间线条目。陪伴档案、对话记录与长期记忆会保留。"
      confirm-text="清空"
      danger
      @confirm="confirmClearAll"
      @cancel="confirmClearOpen = false"
    />

    <AmNavDrawer />
  </div>
</template>

<style scoped>
/* 深色卡片上的小号辅助文字与删除按钮需保持足够对比度。 */
.page__body {
  --text-3: var(--text-2);
  --crimson: #ff6b83;
}
.mb-top {
  margin-bottom: 18px;
}
.mb-life {
  margin-bottom: 14px;
}
.mb-life__row {
  display: flex;
  align-items: flex-start;
  gap: 10px;
}
.mb-life__icon {
  width: 32px;
  height: 32px;
  object-fit: contain;
  flex: 0 0 auto;
}
.mb-life__fallback {
  font-size: 11px;
  padding: 2px 6px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-badge);
  color: var(--gold);
  flex: 0 0 auto;
}
.mb-life__body {
  flex: 1;
  min-width: 0;
}
.mb-life__meta {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
  font-size: 11.5px;
  color: var(--gold);
}
.mb-life__greeting {
  margin: 4px 0 0;
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--text);
}
.mb-item__tags {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
  margin-top: 6px;
}
.mb-item__tag {
  padding: 1px 7px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-badge);
  font-size: 10.5px;
  color: var(--gold-dim);
}
.mb-item__remembered {
  margin: 5px 0 0;
  font-size: 11.5px;
  color: var(--text-3);
}
.mb-off {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  font-size: 12.5px;
  color: var(--text-2);
}
.mb-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
}
.mb-title {
  margin: 0;
  font-size: 15.5px;
  font-weight: 600;
  color: var(--text-hi);
}
.mb-sub {
  margin: 4px 0 0;
  font-size: 12px;
  color: var(--text-2);
}
.mb-days {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 14px;
}
.mb-day-pill {
  padding: 4px 10px;
  border-radius: 999px;
  border: 1px solid var(--line);
  background: transparent;
  color: var(--text-2);
  font-size: 11.5px;
  cursor: pointer;
}
.mb-day-pill--active {
  border-color: var(--gold);
  color: var(--gold);
  background: rgba(255, 215, 0, 0.08);
}
.mb-groups {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.mb-group__day {
  margin: 0 0 8px;
  font-size: 11.5px;
  letter-spacing: 0.14em;
  color: var(--gold-dim);
}
.mb-items {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.mb-item {
  position: relative;
  overflow: hidden;
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 12px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: rgba(255, 255, 255, 0.02);
}
.mb-item--milestone {
  border-color: rgba(255, 215, 0, 0.36);
  background-image: linear-gradient(rgba(16, 13, 22, 0.88), rgba(16, 13, 22, 0.92)), var(--mb-card-bg);
  background-size: cover;
  background-position: center;
}
.mb-item__main {
  overflow-wrap: anywhere;
  flex: 1;
  min-width: 0;
}
.mb-item__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.mb-item__title {
  font-size: 13.5px;
  font-weight: 600;
  color: var(--text-hi);
}
.mb-item__detail {
  margin: 5px 0 0;
  font-size: 12.5px;
  line-height: 1.55;
  color: var(--text-2);
  word-break: break-word;
}
</style>
