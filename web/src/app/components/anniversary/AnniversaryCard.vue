<script setup lang="ts">
import { currentHiddenTimelineIds } from '@/app/services/diary/memoryBook';
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { AmBadge, AmButton, AmCard } from '@/app/components/am';
import Alpha8Card from '@/app/components/alpha8/Alpha8Card.vue';
import { getPrefs, onPrefsChange, setPrefs } from '@/app/platform/prefs';
import { subjectGeneration } from '@/app/platform/quoteProjection';
import { useLocalClock } from '@/app/services/diary/useLocalClock';
import {
  buildRoutineGreeting,
  evaluateTodayAnniversaries,
  type AnniversaryMoment,
} from '@/app/services/anniversary/anniversary';
import { useCompanionStore, type Activity } from '@/app/stores/companion';

/**
 * B4「纪念日与共同回忆」轻仪式卡片：
 * - 只读现有陪伴档案推导今日纪念，无打卡/无断签清零；
 * - 共同纪念使用 Alpha8 G 组纪念卡面；
 * - 节日问候默认收起，仅在活动有效且用户主动点开时叠加 Alpha8 J 组冬铃角花与纪念印，
 *   关闭/过期/关闭开关立即撤饰且不切衣装。
 */
const props = withDefaults(
  defineProps<{
    now?: Date;
    activities?: readonly Activity[];
  }>(),
  { now: undefined, activities: undefined },
);

const companion = useCompanionStore();
const clock = useLocalClock();
const enabled = ref(getPrefs().anniversaryReminders);
const festivalCardOpen = ref(false);

let offPrefs: (() => void) | null = null;
onMounted(() => {
  offPrefs = onPrefsChange((p) => {
    enabled.value = p.anniversaryReminders;
    if (!enabled.value) festivalCardOpen.value = false;
  });
});
onBeforeUnmount(() => {
  offPrefs?.();
  offPrefs = null;
});

watch(subjectGeneration, () => {
  festivalCardOpen.value = false;
});

const sourceActivities = computed(() => props.activities ?? companion.state.activities ?? []);
const available = computed(() => enabled.value && !companion.state.paused && !companion.state.closed &&
  (props.activities !== undefined || companion.state.revision > 0));
const currentNow = computed(() => props.now ?? clock.value);

const moments = computed<AnniversaryMoment[]>(() => {
  if (!available.value) return [];
  return evaluateTodayAnniversaries({
    hiddenIds: currentHiddenTimelineIds(),
    activities: sourceActivities.value,
    now: currentNow.value,
    enabled: enabled.value,
  });
});

const routine = computed(() =>
  buildRoutineGreeting({
    activities: sourceActivities.value,
    now: currentNow.value,
  }),
);

const regularMoments = computed(() => moments.value.filter((m) => !m.isFestival));
const festivalMoment = computed(() => moments.value.find((m) => m.isFestival) ?? null);

watch(festivalMoment, (val) => {
  if (!val) festivalCardOpen.value = false;
});

function toggleReminders(next: boolean) {
  setPrefs({ anniversaryReminders: next });
  enabled.value = next;
  if (!next) festivalCardOpen.value = false;
}
</script>

<template>
  <AmCard class="anniv" data-testid="anniversary-card">
    <div class="anniv__head">
      <div>
        <h2 class="anniv__title">纪念日与共同回忆</h2>
        <p v-if="available && sourceActivities.length" class="anniv__greeting">{{ routine.greeting }}</p>
      </div>
      <div class="anniv__acts">
        <AmBadge tone="gold">轻仪式 · 不打卡</AmBadge>
        <AmButton
          v-if="enabled"
          size="sm"
          variant="text"
          data-testid="anniversary-disable-btn"
          @click="toggleReminders(false)"
        >
          关闭提醒
        </AmButton>
        <AmButton
          v-else
          size="sm"
          variant="outline"
          data-testid="anniversary-enable-btn"
          @click="toggleReminders(true)"
        >
          开启提醒
        </AmButton>
      </div>
    </div>

    <p v-if="!enabled" class="anniv__hint" data-testid="anniversary-disabled">
      纪念日轻提醒已关闭。你的本机陪伴档案仍然保留，不会因为没打开而清零。
    </p>

    <p v-else-if="!available" class="anniv__hint">陪伴档案当前不可用。</p>
    <template v-else>
      <div v-if="regularMoments.length" class="anniv__list">
        <Alpha8Card
          v-for="m in regularMoments"
          :key="m.id"
          scene="memory"
          status="commemorative"
          compact
          :authorized="true"
          :summary-expanded="true"
          :title="m.title"
          :summary="m.line"
          :privacy-tag="`${m.day} · 仅由本机档案推导`"
        />
      </div>
      <p v-else class="anniv__hint">
        今天是平常轻松的一天。认识第 7/30/100/365 天或首次共同记录命中时，会在这里留一张小卡。
      </p>

      <div v-if="festivalMoment" class="anniv__festival">
        <div class="anniv__festival-bar">
          <span>{{ festivalMoment.title }}</span>
          <AmButton
            size="sm"
            variant="outline"
            data-testid="festival-greeting-toggle"
            @click="festivalCardOpen = !festivalCardOpen"
          >
            {{ festivalCardOpen ? '收起节日问候卡' : '打开节日问候卡' }}
          </AmButton>
        </div>

        <Alpha8Card
          v-if="festivalCardOpen"
          scene="festival"
          status="commemorative"
          compact
          :event-active="true"
          :festival-decor-enabled="enabled"
          :festival-greeting-open="festivalCardOpen"
          :title="festivalMoment.title"
          :summary="festivalMoment.line"
          :privacy-tag="festivalMoment.skinHint === 'christmas' ? '可用现有圣诞皮肤，不自动切装' : '仅存本机 · 文字彩蛋'"
        />
      </div>
    </template>
  </AmCard>
</template>

<style scoped>
.anniv :deep(.btn) { min-height: 44px; }
.anniv__head {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 10px;
}
.anniv__title {
  margin: 0;
  font-size: 15.5px;
  font-weight: 600;
  color: var(--text-hi);
}
.anniv__greeting {
  margin: 4px 0 0;
  font-size: 12.5px;
  color: var(--text-2);
}
.anniv__acts {
  display: flex;
  align-items: center;
  gap: 6px;
}
.anniv__hint {
  margin: 0;
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--text-2);
}
.anniv__list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.anniv__festival {
  margin-top: 12px;
  padding-top: 10px;
  border-top: 1px solid var(--line);
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.anniv__festival-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: 13px;
  color: var(--gold);
}
</style>
