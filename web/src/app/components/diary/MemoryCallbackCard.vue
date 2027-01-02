<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue';
import { AmBadge, AmButton, AmCard } from '@/app/components/am';
import { toast } from '@/app/platform/feedback';
import { getPrefs, onPrefsChange } from '@/app/platform/prefs';
import { contactProfile, subjectGeneration } from '@/app/platform/quoteProjection';
import { resolveMeijuIcon } from '@/app/services/alpha8/assetMap';
import { diaryRevision, listDiaries, type DailyDiaryEntry } from '@/app/services/diary/dailyDiary';
import { currentHiddenTimelineIds } from '@/app/services/diary/memoryBook';
import {
  dismissMemoryCallback,
  markMemoryCallbackShown,
  memoryCallbackRevision,
  selectMemoryCallback,
  type MemoryCallbackItem,
} from '@/app/services/diary/memoryCallback';
import { useLocalClock } from '@/app/services/diary/useLocalClock';
import { loadPromises, notebookRevision, type PromiseItem } from '@/app/services/notebook/promiseBook';
import { useCompanionStore, type Activity } from '@/app/stores/companion';

/**
 * 记忆回扣卡片「她想起了…」：
 * - 严格从真实历史日记 / 陪伴活动 / 已确认承诺挑选 1–3 天前的记录；
 * - 展示可核对来源类型、日期与摘要（不暴露内部存储键）；
 * - 无真实来源时不渲染；支持一键已读/关闭并持久化去重与冷却。
 */
const props = withDefaults(
  defineProps<{
    now?: Date;
    compact?: boolean;
    profile?: string;
    activities?: readonly Activity[];
    diaries?: readonly DailyDiaryEntry[];
    promises?: readonly PromiseItem[];
  }>(),
  { now: undefined, profile: undefined, activities: undefined, diaries: undefined, promises: undefined },
);

const companion = useCompanionStore();
const clock = useLocalClock(() => companion.state);
const iconBroken = ref(false);
const diaryEnabled = ref(getPrefs().diary);
const enabled = ref(getPrefs().memoryCallback);
onUnmounted(onPrefsChange(p => {
  diaryEnabled.value = p.diary;
  enabled.value = p.memoryCallback;
}));

const mapIcon = computed(() =>
  resolveMeijuIcon('memory-map', { iconAvailable: () => !iconBroken.value }),
);

const available = computed(() => {
  void subjectGeneration.value;
  if (!enabled.value || (props.profile && contactProfile() && props.profile !== contactProfile())) return false;
  if (props.activities !== undefined || props.diaries !== undefined || props.promises !== undefined) {
    return true;
  }
  return !!contactProfile() && !companion.error && !companion.state.closed &&
    !companion.state.paused && companion.state.revision > 0;
});

const candidate = computed<MemoryCallbackItem | null>(() => {
  void subjectGeneration.value;
  void diaryRevision.value;
  void notebookRevision.value;
  void memoryCallbackRevision.value;
  if (!available.value) return null;
  const nowDate = props.now ?? clock.value;
  const activities = props.activities ?? (props.profile && props.profile !== contactProfile()
    ? [] : companion.state.activities ?? []);
  const diaries = diaryEnabled.value ? props.diaries ?? listDiaries({ profile: props.profile }) : [];
  const promises = props.promises ?? loadPromises({ profile: props.profile });
  return selectMemoryCallback({
    activities,
    diaries,
    promises,
    now: nowDate,
    profile: props.profile,
    hiddenIds: currentHiddenTimelineIds(props.profile),
  });
});

// 无法保留去重状态时不显示，避免每次打开都重复打扰。
const callback = ref<MemoryCallbackItem | null>(null);
watch(candidate, item => {
  callback.value = item && markMemoryCallbackShown(item.sourceId, {
    now: props.now ?? clock.value,
    profile: props.profile,
  }) ? item : null;
}, { immediate: true });

function dismiss() {
  if (!callback.value) return;
  if (!dismissMemoryCallback(callback.value.sourceId, {
    now: props.now ?? new Date(),
    profile: props.profile,
  })) toast('未能保存已读状态，请检查本机存储后重试。', 'error');
}
</script>

<template>
  <div v-if="callback && compact" class="mcb mcb--compact" data-testid="daily-memory-callback">
    <p class="mcb__text">{{ callback.text }}</p>
    <div class="mcb__acts">
      <small>来源 · {{ callback.sourceLabel }}（{{ callback.sourceDay }}）</small>
      <AmButton size="sm" variant="text" data-testid="daily-callback-dismiss" @click="dismiss">知道了</AmButton>
    </div>
  </div>
  <AmCard v-else-if="callback" class="mcb" data-testid="memory-callback-card">
    <div class="mcb__head">
      <div class="mcb__title-wrap">
        <img
          v-if="mapIcon.path"
          :src="mapIcon.path"
          :alt="mapIcon.label"
          width="24"
          height="24"
          class="mcb__icon"
          data-testid="memory-callback-icon"
          @error="iconBroken = true"
        />
        <span v-else class="mcb__icon-fallback" data-testid="memory-callback-icon-fallback">
          {{ mapIcon.fallbackText }}
        </span>
        <h2 class="mcb__title">她想起了…</h2>
      </div>
      <div class="mcb__acts">
        <AmBadge tone="gold" data-testid="memory-callback-source-badge">
          {{ callback.sourceLabel }} · {{ callback.sourceDay }}
        </AmBadge>
        <AmButton
          size="sm"
          variant="text"
          data-testid="memory-callback-dismiss-btn"
          @click="dismiss"
        >
          知道了
        </AmButton>
      </div>
    </div>

    <p class="mcb__text" data-testid="memory-callback-text">{{ callback.text }}</p>
    <p class="mcb__source" data-testid="memory-callback-source">
      来源核对：{{ callback.sourceLabel }}（{{ callback.sourceDay }}）· {{ callback.sourceSummary }}
    </p>
  </AmCard>
</template>

<style scoped>
.mcb { overflow-wrap: anywhere; }
.mcb--compact {
  margin: 6px 0;
  padding: 7px 9px;
  border-radius: 8px;
  border: 1px solid var(--line-gold);
  color: var(--gold);
}
.mcb--compact .mcb__acts { justify-content: space-between; }
.mcb__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 8px;
}
.mcb__title-wrap {
  display: flex;
  align-items: center;
  gap: 8px;
}
.mcb__icon {
  width: 24px;
  height: 24px;
  object-fit: contain;
  flex: 0 0 auto;
}
.mcb__icon-fallback {
  font-size: 11px;
  padding: 2px 6px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-badge);
  color: var(--gold);
}
.mcb__title {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-hi);
}
.mcb__acts {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
.mcb__text, .mcb__source { overflow-wrap: anywhere; }
.mcb__text {
  margin: 0 0 6px;
  font-size: 13px;
  line-height: 1.65;
  color: var(--text);
}
.mcb__source {
  margin: 0;
  font-size: 11.5px;
  line-height: 1.5;
  color: var(--text-2);
}
</style>
