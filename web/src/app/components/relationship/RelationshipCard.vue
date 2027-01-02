<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import { AmBadge, AmButton, AmCard } from '@/app/components/am';
import { getPrefs, onPrefsChange, setPrefs } from '@/app/platform/prefs';
import { subjectGeneration } from '@/app/platform/quoteProjection';
import {
  getRelationshipSummary,
  relationshipRevision,
} from '@/app/services/relationship/relationship';

/**
 * 好感与信任展示卡片：
 * - 展示当前等级、进度条、好感（heart-bond）与信任（trust-shield）数值；
 * - 缺图或加载失败时自动回退为纯文字标签；
 * - 可在卡片或设置中隐藏展示（仅影响展示，不清空或影响底层正常互动记录）；
 * - 纯本机、无打卡、无付费、不扣分、不衰减。
 */
const props = withDefaults(
  defineProps<{
    profile?: string;
    compact?: boolean;
  }>(),
  { profile: undefined, compact: false },
);

const enabled = ref(getPrefs().relationship);
const heartBroken = ref(false);
const trustBroken = ref(false);

let offPrefs: (() => void) | null = null;
onMounted(() => {
  offPrefs = onPrefsChange((p) => {
    enabled.value = p.relationship;
  });
});
onBeforeUnmount(() => {
  offPrefs?.();
  offPrefs = null;
});

const summary = computed(() => {
  void subjectGeneration.value;
  void relationshipRevision.value;
  return getRelationshipSummary({
    profile: props.profile,
    iconAvailable: (path) => {
      if (path.includes('heart-bond')) return !heartBroken.value;
      if (path.includes('trust-shield')) return !trustBroken.value;
      return true;
    },
  });
});

const progressPercent = computed(() => Math.floor(summary.value.progressRatio * 100));

function hideDisplay() {
  setPrefs({ relationship: false });
  enabled.value = false;
}
</script>

<template>
  <AmCard v-if="enabled" class="rel" :class="{ 'rel--compact': compact }" data-testid="relationship-card">
    <div class="rel__head">
      <div>
        <h2 class="rel__title">相处羁绊</h2>
        <span class="rel__sub">日常互动会增加好感与信任。休息几天，数值也会保留。</span>
      </div>
      <div class="rel__head-right">
        <AmBadge tone="gold" data-testid="relationship-level-badge">
          Lv.{{ summary.level }} · {{ summary.title }}
        </AmBadge>
        <AmButton size="sm" variant="text" aria-label="隐藏好感与信任" data-testid="relationship-hide-btn" @click="hideDisplay">
          隐藏
        </AmButton>
      </div>
    </div>

    <div class="rel__metrics">
      <div class="rel__metric" data-testid="relationship-affinity">
        <img
          v-if="summary.heartIcon.path"
          :src="summary.heartIcon.path"
          alt=""
          width="26"
          height="26"
          class="rel__icon"
          data-testid="relationship-heart-icon"
          @error="heartBroken = true"
        />
        <span v-else aria-hidden="true" class="rel__icon-fallback" data-testid="relationship-heart-fallback">
          {{ summary.heartIcon.fallbackText }}
        </span>
        <div>
          <div class="rel__metric-label">好感</div>
          <div class="rel__metric-val num">{{ summary.affinity }}</div>
        </div>
      </div>

      <div class="rel__metric" data-testid="relationship-trust">
        <img
          v-if="summary.trustIcon.path"
          :src="summary.trustIcon.path"
          alt=""
          width="26"
          height="26"
          class="rel__icon"
          data-testid="relationship-trust-icon"
          @error="trustBroken = true"
        />
        <span v-else aria-hidden="true" class="rel__icon-fallback" data-testid="relationship-trust-fallback">
          {{ summary.trustIcon.fallbackText }}
        </span>
        <div>
          <div class="rel__metric-label">信任</div>
          <div class="rel__metric-val num">{{ summary.trust }}</div>
        </div>
      </div>
    </div>

    <div class="rel__progress">
      <div class="rel__bar" role="progressbar" aria-label="当前羁绊等级进度" :aria-valuenow="progressPercent" aria-valuemin="0" aria-valuemax="100">
        <div class="rel__bar-fill" :style="{ width: `${progressPercent}%` }" />
      </div>
      <div class="rel__progress-text num" data-testid="relationship-progress-text">
        <template v-if="summary.isMaxLevel">已达最高羁绊等级</template>
        <template v-else>距下一级还差 {{ summary.pointsNeededForNext }} 点（{{ progressPercent }}%）</template>
      </div>
    </div>
  </AmCard>
</template>

<style scoped>
.rel__head {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 10px;
}
.rel__title {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-hi);
}
.rel__sub {
  display: block;
  margin-top: 2px;
  font-size: 11px;
  color: var(--text-3);
}
.rel__head-right {
  display: flex;
  align-items: center;
  gap: 6px;
}
.rel__metrics {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(114px, 100%), 1fr));
  gap: 10px;
  margin-bottom: 10px;
}
.rel__metric {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: rgba(255, 255, 255, 0.02);
}
.rel__icon {
  width: 26px;
  height: 26px;
  object-fit: contain;
  flex: 0 0 auto;
}
.rel__icon-fallback {
  font-size: 11px;
  padding: 2px 6px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-badge);
  color: var(--gold);
}
.rel__metric-label {
  font-size: 11px;
  color: var(--text-2);
}
.rel__metric-val {
  font-size: 16px;
  font-weight: 600;
  color: var(--gold);
}
.rel__progress {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.rel__bar {
  height: 6px;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.08);
  overflow: hidden;
}
.rel__bar-fill {
  height: 100%;
  border-radius: 999px;
  background: var(--gold);
}
@media (prefers-reduced-motion: no-preference) {
  .rel__bar-fill { transition: width 220ms ease; }
}
.rel__progress-text {
  font-size: 11px;
  color: var(--text-3);
}
</style>
