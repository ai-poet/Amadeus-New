<script setup lang="ts">
import { computed, inject, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import { routerKey } from 'vue-router';
import { AmBadge, AmButton, AmCard } from '@/app/components/am';
import { toast } from '@/app/platform/feedback';
import { getPrefs, onPrefsChange, setPrefs } from '@/app/platform/prefs';
import { contactProfile, subjectGeneration } from '@/app/platform/quoteProjection';
import {
  completeSmallThing,
  getSmallThingsBundle,
  markSmallThingsShown,
  smallThingsRevision,
  type SmallThingRoute,
  type SmallThingTargetScope,
} from '@/app/services/companion/smallThings';
import { useLocalClock } from '@/app/services/diary/useLocalClock';
import { useCompanionStore } from '@/app/stores/companion';

/**
 * 每日三件小事 + 每周小事件 + 节日限定卡片：
 * - 完全选做，不设签到、断签或任何惩罚；
 * - 使用 8 枚 Meiju 扩展图标，缺图/加载失败安全回退为纯文字；
 * - 完成后写入现有陪伴档案（recordActivity）并联动好感/信任数值；
 * - 支持在卡片或设置中一键关闭。
 */
const props = withDefaults(
  defineProps<{
    now?: Date;
    profile?: string;
  }>(),
  { now: undefined, profile: undefined },
);

const emit = defineEmits<{ completed: [activityId: string]; jump: [target: 'letters' | 'diary' | 'timeline'] }>();

const router = inject(routerKey, null);
const companion = useCompanionStore();
const clock = useLocalClock();
const enabled = ref(getPrefs().smallThings);
const brokenIcons = reactive<Record<string, boolean>>({});

let offPrefs: (() => void) | null = null;
onMounted(() => {
  offPrefs = onPrefsChange((p) => {
    enabled.value = p.smallThings;
  });
});
onBeforeUnmount(() => {
  offPrefs?.();
  offPrefs = null;
});

const bundle = computed(() => {
  void subjectGeneration.value;
  void smallThingsRevision.value;
  void companion.state;
  return getSmallThingsBundle({
    now: props.now ?? clock.value,
    profile: props.profile,
    enabled: enabled.value,
    iconAvailable: (path) => !brokenIcons[path],
  });
});

const saving = ref(false);
const canRecord = computed(() => {
  void subjectGeneration.value;
  return !!contactProfile() && (!props.profile || contactProfile() === props.profile) && companion.ready && !!companion.state.revision &&
    !companion.state.closed && !companion.state.paused && !companion.error;
});
watch([() => bundle.value.day, canRecord, enabled, subjectGeneration, () => props.profile], ([day]) => {
  if (canRecord.value && enabled.value) markSmallThingsShown(day, { profile: props.profile });
}, { immediate: true });

const doneCount = computed(() => bundle.value.daily.filter((d) => d.completed).length);

function markBroken(path: string | null) {
  if (path) brokenIcons[path] = true;
}

async function handleComplete(scope: SmallThingTargetScope, id: string) {
  if (!canRecord.value || saving.value) return;
  saving.value = true;
  const generation = subjectGeneration.value;
  const res = await completeSmallThing({
    scope, id, now: props.now ?? new Date(), profile: props.profile, enabled: enabled.value,
    localDayOverride: bundle.value.day,
  });
  saving.value = false;
  if (generation !== subjectGeneration.value) return;
  if (!res.ok) {
    toast('未能记下，请刷新陪伴档案并核对今天的小事。', 'error');
  } else if (res.newlyCompleted && res.activityId) {
    toast('已经记下这件小事啦。', 'success');
    emit('completed', res.activityId);
  }
}

function navigate(routeName: SmallThingRoute | undefined, id: string) {
  if (routeName === 'memory-book') {
    emit('jump', id === 'st-letter-note' || id === 'wk-trust-check' ? 'letters'
      : id === 'st-diary-read' ? 'diary' : 'timeline');
  } else if (routeName === 'quiz' && router) {
    const game = {
      'st-game-ttt': 'ttt', 'st-game-gomoku': 'gomoku', 'st-game-rps': 'rps',
      'st-game-twentyq': 'twenty-q', 'st-story-adventure': 'adventure',
      'wk-story-corner': 'adventure', 'wk-board-duel': 'ttt',
    }[id];
    void router.push({ name: 'quiz', query: { game } });
  } else if (routeName && router) {
    void router.push({ name: routeName });
  }
}

function hideCard() {
  setPrefs({ smallThings: false });
  enabled.value = false;
}
</script>

<template>
  <AmCard v-if="bundle.enabled && !companion.state.closed" class="st" data-testid="small-things-card">
    <div class="st__head">
      <div>
        <h2 class="st__title">今日三件小事</h2>
        <p class="st__sub">挑喜欢的做，做完再记下，随时可以跳过。</p>
      </div>
      <div class="st__acts">
        <AmBadge tone="gold" role="status" aria-live="polite" data-testid="small-things-count">{{ doneCount }}/{{ bundle.daily.length }}</AmBadge>
        <AmButton size="sm" variant="text" aria-label="隐藏今日三件小事" data-testid="small-things-hide-btn" @click="hideCard">
          隐藏
        </AmButton>
      </div>
    </div>

    <div v-if="!canRecord" class="st__extra-head">
      <p class="st__extra-desc" role="status">
        {{ companion.error || (!companion.ready ? '正在读取陪伴档案…' : companion.awaitingConsent
          ? '开启接续也会保存上一次等待确认的活动。' : '开启接续后，可以记下完成的小事。') }}
      </p>
      <AmButton v-if="companion.error" size="sm" @click="companion.refresh()">重新读取</AmButton>
      <AmButton v-else-if="companion.ready" size="sm" data-testid="small-things-resume" @click="companion.control('resume')">
        {{ companion.state.paused ? '恢复接续' : '开启接续' }}
      </AmButton>
    </div>
    <p v-if="!companion.persistent" class="st__extra-desc">本次活动记录和小事进度仅在当前会话保留。</p>
    <ul class="st__list" data-testid="small-things-daily-list">
      <li
        v-for="item in bundle.daily"
        :key="item.id"
        class="st__item"
        :class="{ 'st__item--done': item.completed }"
        :data-testid="`small-thing-${item.id}`"
      >
        <div class="st__icon-box">
          <img
            v-if="item.icon.path"
            :src="item.icon.path"
            :alt="item.icon.label"
            width="28"
            height="28"
            class="st__icon"
            @error="markBroken(item.icon.path)"
          />
          <span v-else class="st__icon-fallback">{{ item.icon.fallbackText }}</span>
        </div>
        <div class="st__body">
          <div class="st__item-title">{{ item.title }}</div>
          <p class="st__item-desc">{{ item.subtitle }}</p>
        </div>
        <div class="st__item-acts">
          <AmButton
            v-if="item.actionRoute && router"
            size="sm"
            variant="ghost"
            @click="navigate(item.actionRoute, item.id)"
          >
            {{ item.actionLabel || '去看看' }}
          </AmButton>
          <AmButton
            size="sm"
            :variant="item.completed ? 'outline' : 'primary'"
            :disabled="item.completed || item.removed || !canRecord || saving"
            :aria-label="(item.removed ? '记录已移除' : item.completed ? '已完成' : '完成了') + ' · ' + item.title"
            :data-testid="`small-thing-complete-${item.id}`"
            @click="handleComplete('daily', item.id)"
          >
            {{ item.removed ? '记录已移除' : item.completed ? '已完成' : '完成了' }}
          </AmButton>
        </div>
      </li>
    </ul>

    <div v-if="bundle.weekly" class="st__extra" data-testid="small-things-weekly">
      <div class="st__extra-head">
        <div class="st__extra-title-wrap">
          <img
            v-if="bundle.weekly.icon.path"
            :src="bundle.weekly.icon.path"
            :alt="bundle.weekly.icon.label"
            width="22"
            height="22"
            class="st__icon-sm"
            @error="markBroken(bundle.weekly.icon.path)"
          />
          <span v-else class="st__icon-fallback">{{ bundle.weekly.icon.fallbackText }}</span>
          <strong>{{ bundle.weekly.title }}</strong>
          <AmBadge tone="neutral">{{ bundle.weekly.weekKey }}</AmBadge>
        </div>
        <AmButton
          size="sm"
          :variant="bundle.weekly.completed ? 'outline' : 'ghost'"
          :disabled="bundle.weekly.completed || bundle.weekly.removed || !canRecord || saving"
          data-testid="small-things-weekly-complete"
          @click="handleComplete('weekly', bundle.weekly.id)"
        >
          {{ bundle.weekly.removed ? '记录已移除' : bundle.weekly.completed ? '本周已完成' : '记下完成' }}
        </AmButton>
      </div>
      <p class="st__extra-desc">{{ bundle.weekly.description }}</p>
      <AmButton v-if="bundle.weekly.actionRoute && router" size="sm" variant="ghost"
        @click="navigate(bundle.weekly.actionRoute, bundle.weekly.id)">
        {{ bundle.weekly.actionLabel }}
      </AmButton>
    </div>

    <div v-if="bundle.festival" class="st__extra st__extra--festival" data-testid="small-things-festival">
      <div class="st__extra-head">
        <div class="st__extra-title-wrap">
          <img
            v-if="bundle.festival.icon.path"
            :src="bundle.festival.icon.path"
            :alt="bundle.festival.icon.label"
            width="22"
            height="22"
            class="st__icon-sm"
            @error="markBroken(bundle.festival.icon.path)"
          />
          <span v-else class="st__icon-fallback">{{ bundle.festival.icon.fallbackText }}</span>
          <strong>{{ bundle.festival.title }}</strong>
          <AmBadge tone="gold">节日限定</AmBadge>
        </div>
        <AmButton
          size="sm"
          :variant="bundle.festival.completed ? 'outline' : 'primary'"
          :disabled="bundle.festival.completed || bundle.festival.removed || !canRecord || saving"
          data-testid="small-things-festival-complete"
          @click="handleComplete('festival', bundle.festival.festivalId)"
        >
          {{ bundle.festival.removed ? '记录已移除' : bundle.festival.completed ? '已留念' : '收下纪念' }}
        </AmButton>
      </div>
      <p class="st__extra-desc">{{ bundle.festival.description }}</p>
    </div>
  </AmCard>
</template>

<style scoped>
.st__head {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 10px;
}
.st__title {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-hi);
}
.st__sub {
  margin: 3px 0 0;
  font-size: 11.5px;
  color: var(--text-3);
}
.st__acts {
  display: flex;
  align-items: center;
  gap: 6px;
}
.st__list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.st__item {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
  padding: 9px 10px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: rgba(255, 255, 255, 0.02);
}
.st__item--done {
  border-color: rgba(255, 215, 0, 0.35);
  background: rgba(255, 215, 0, 0.05);
}
.st__icon-box {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: center;
  min-width: 28px;
}
.st__icon {
  width: 28px;
  height: 28px;
  object-fit: contain;
}
.st__icon-sm {
  width: 22px;
  height: 22px;
  object-fit: contain;
}
.st__icon-fallback {
  font-size: 10.5px;
  padding: 2px 6px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-badge);
  color: var(--gold);
  white-space: nowrap;
}
.st__body {
  flex: 1 1 150px;
  min-width: 0;
}
.st__item-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-hi);
}
.st__item-desc {
  margin: 2px 0 0;
  font-size: 11.5px;
  line-height: 1.5;
  color: var(--text-2);
}
.st__item-acts {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.st__extra {
  margin-top: 10px;
  padding: 10px;
  border-top: 1px solid var(--line);
}
.st__extra--festival {
  border: 1px solid rgba(255, 215, 0, 0.35);
  border-radius: var(--r-card);
  background: rgba(255, 215, 0, 0.06);
}
.st__extra-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.st__extra-title-wrap {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  color: var(--text-hi);
}
.st__extra-desc {
  margin: 6px 0 0;
  font-size: 12px;
  line-height: 1.55;
  color: var(--text-2);
}
</style>
