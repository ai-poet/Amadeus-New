<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { AmBadge, AmButton, AmCard, AmDialog } from '@/app/components/am';
import { getPrefs, onPrefsChange, setPrefs } from '@/app/platform/prefs';
import { localDay, useCompanionStore } from '@/app/stores/companion';
import { subjectGeneration } from '@/app/platform/quoteProjection';
import { toast } from '@/app/platform/feedback';
import { useLocalClock } from '@/app/services/diary/useLocalClock';
import { hideTimelineItem, loadHiddenTimelineIds, timelineRevision } from '@/app/services/diary/memoryBook';
import { buildDailyGazette } from '@/app/services/diary/dailyGazette';

/**
 * C3「我们的小日报」纯文字卡：
 * - 只读陪伴档案当日活动，绝不产生第二套存储、绝不复制聊天原文；
 * - 无金币/好感/等级/房间美术，只展示 2–4 行「今天一起做了什么」文字摘要；
 * - 可关闭/隐藏，可移除当天卡片，保留来源活动，无活动时展示安静空态。
 */
const props = withDefaults(
  defineProps<{
    day?: string;
  }>(),
  { day: undefined },
);

const companion = useCompanionStore();
const enabled = ref(getPrefs().dailyGazette);
const confirmClearDay = ref(false);
const clock = useLocalClock(() => companion.state);
const targetDay = computed(() => props.day || localDay(clock.value));
const cardId = computed(() => 'gazette:' + targetDay.value);
watch([subjectGeneration, targetDay, enabled], () => { confirmClearDay.value = false; }, { flush: 'sync' });
const hidden = computed(() => {
  void subjectGeneration.value;
  void timelineRevision.value;
  return loadHiddenTimelineIds();
});
const removed = computed(() => hidden.value.has('*') || hidden.value.has(cardId.value));
const gazette = computed(() => !removed.value && buildDailyGazette({
  day: targetDay.value,
  // 指定日期时按整天回看，实时卡片只展示此刻之前已发生的活动。
  now: props.day ? +new Date(props.day + 'T23:59:59.999') : +clock.value,
  activities: (companion.state.activities ?? []).filter(a => !hidden.value.has('activity:' + a.id)),
}));

let offPrefs: (() => void) | null = null;
onMounted(() => {
  offPrefs = onPrefsChange((p) => {
    enabled.value = p.dailyGazette;
  });
});
onBeforeUnmount(() => {
  offPrefs?.();
  offPrefs = null;
});

function hideGazette() {
  setPrefs({ dailyGazette: false });
  enabled.value = false;
}

function deleteTodayRecords() {
  confirmClearDay.value = false;
  if (!hideTimelineItem(cardId.value)) toast('没有保存删除操作，请检查本机存储。', 'error');
}
</script>

<template>
  <AmCard v-if="enabled && !companion.state.closed && !removed" class="gazette" data-testid="daily-gazette-card">
    <div class="gazette__head">
      <div>
        <h2 class="gazette__title">我们的小日报</h2>
        <span class="gazette__day num">{{ targetDay }}</span>
      </div>
      <div class="gazette__head-right">
        <AmBadge tone="neutral">纯文字 · 本机</AmBadge>
        <AmButton size="sm" variant="text" data-testid="gazette-hide-btn" @click="hideGazette">
          隐藏
        </AmButton>
      </div>
    </div>

    <p v-if="!gazette" class="gazette__empty" data-testid="gazette-empty">
      今天还没一起做小事，忙完随时来坐坐。
    </p>

    <template v-else>
      <p class="gazette__headline" data-testid="gazette-headline">{{ gazette.headline }}</p>
      <p v-if="gazette.lifeLine" class="gazette__life" data-testid="gazette-life-line">{{ gazette.lifeLine }}</p>
      <ul class="gazette__list" data-testid="gazette-bullets">
        <li v-for="(line, idx) in gazette.bullets" :key="idx">{{ line }}</li>
      </ul>
      <div class="gazette__foot">
        <span class="gazette__hint">直接读取陪伴档案当日记录，不另建账本、不存聊天原文。</span>
        <AmButton
          size="sm"
          variant="danger"
          data-testid="gazette-delete-btn"
          @click="confirmClearDay = true"
        >
          移除当日日报
        </AmButton>
      </div>
    </template>

    <AmDialog
      :open="confirmClearDay"
      title="移除当日日报"
      :message="`确定移除 ${targetDay} 的日报吗？陪伴档案里的活动会保留。`"
      confirm-text="删除"
      danger
      @confirm="deleteTodayRecords"
      @cancel="confirmClearDay = false"
    />
  </AmCard>
</template>

<style scoped>
.gazette__head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 10px;
}
.gazette__title {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-hi);
}
.gazette__day {
  display: inline-block;
  margin-top: 2px;
  font-size: 11px;
  color: var(--text-3);
}
.gazette__head-right {
  display: flex;
  align-items: center;
  gap: 6px;
}
.gazette__empty {
  margin: 0;
  font-size: 12.5px;
  color: var(--text-2);
  line-height: 1.6;
}
.gazette__headline {
  margin: 0 0 8px;
  font-size: 13.5px;
  font-weight: 600;
  color: var(--gold);
}
.gazette__life {
  margin: 0 0 8px;
  font-size: 12px;
  line-height: 1.5;
  color: var(--text-2);
}
.gazette__list {
  margin: 0;
  padding-left: 18px;
  display: flex;
  flex-direction: column;
  gap: 5px;
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--text);
}
.gazette__foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-top: 10px;
}
.gazette__hint {
  font-size: 11px;
  color: var(--text-3);
}
</style>
