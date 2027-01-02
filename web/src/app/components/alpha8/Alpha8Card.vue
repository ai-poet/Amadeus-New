<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import {
  resolveAlpha8Card,
  resolveFestivalDecor,
  type Alpha8CardScene,
  type Alpha8CardStatus,
} from '@/app/services/alpha8/assetMap';

/**
 * Alpha8 G 组「书桌手札」通用卡面组件（720×960，3:4 比例）+ 可选 J 组节日纸饰叠层。
 *
 * 隐私与安全硬规则：
 * - locked / unknown 状态下，绝不向 DOM、ARIA 或隐藏层渲染真实标题、摘要、正文或缩略图；
 *   仅在标题区展示公开解锁条件（缺失则空白）；
 * - 记忆场景默认收起私人摘要；
 * - 缺图或图片加载失败自动回退为纯文字卡片，保留全部合法可读内容；
 * - J 组冬铃角花与纪念印仅在活动有效 + 开关开启 + 用户主动打开节日问候卡时显示，
 *   pointer-events: none，不切换衣装、关闭/过期立即撤饰。
 */
const props = withDefaults(
  defineProps<{
    scene: Alpha8CardScene;
    status: Alpha8CardStatus;
    publicUnlockCondition?: string;
    title?: string;
    summary?: string;
    body?: string;
    thumbnail?: string;
    privacyTag?: string;
    authorized?: boolean;
    summaryExpanded?: boolean;
    eventActive?: boolean;
    /** J 组节日纸饰控制：仅活动有效、开关开启且用户主动查看节日问候卡时叠加 */
    festivalDecorEnabled?: boolean;
    festivalGreetingOpen?: boolean;
    festivalLayoutConflict?: boolean;
    compact?: boolean;
  }>(),
  {
    publicUnlockCondition: '',
    title: '',
    summary: '',
    body: '',
    thumbnail: '',
    privacyTag: '',
    authorized: false,
    summaryExpanded: false,
    eventActive: true,
    festivalDecorEnabled: false,
    festivalGreetingOpen: false,
    festivalLayoutConflict: false,
    compact: false,
  },
);

const bgFailed = ref(false);
const decorFailed = ref(false);

const card = computed(() =>
  resolveAlpha8Card({
    scene: props.scene,
    status: props.status,
    publicUnlockCondition: props.publicUnlockCondition,
    title: props.title,
    summary: props.summary,
    body: props.body,
    thumbnail: props.thumbnail,
    privacyTag: props.privacyTag,
    authorized: props.authorized,
    summaryExpanded: props.summaryExpanded,
    eventActive: props.eventActive,
  }),
);

const decor = computed(() =>
  resolveFestivalDecor({
    eventActive: props.scene === 'festival' && props.eventActive,
    enabled: props.festivalDecorEnabled,
    greetingCardOpen: props.festivalGreetingOpen,
    layoutConflict: props.festivalLayoutConflict || decorFailed.value,
  }),
);

watch(
  () => card.value.assetPath,
  () => {
    bgFailed.value = false;
  },
);

watch(
  () => [props.eventActive, props.festivalDecorEnabled, props.festivalGreetingOpen],
  () => {
    decorFailed.value = false;
  },
);
</script>

<template>
  <article
    class="a8-card"
    :class="[
      `a8-card--${card.effectiveStatus}`,
      { 'a8-card--compact': compact, 'a8-card--fallback': !card.assetPath || bgFailed },
    ]"
    data-testid="alpha8-card"
    :data-card-status="card.effectiveStatus"
    :data-card-scene="scene"
  >
    <img
      v-if="card.assetPath && !bgFailed"
      :src="card.assetPath"
      class="a8-card__bg"
      alt=""
      aria-hidden="true"
      data-testid="alpha8-card-bg"
      @error="bgFailed = true"
    />

    <!-- J 组节日纸饰：纸面之上、正文之下，pointer-events: none -->
    <template v-if="decor.visible && decor.cornerPath && decor.stampPath">
      <img
        :src="decor.cornerPath"
        class="a8-card__decor a8-card__decor--corner"
        alt=""
        aria-hidden="true"
        data-testid="alpha8-festival-corner"
        @error="decorFailed = true"
      />
      <img
        :src="decor.stampPath"
        class="a8-card__decor a8-card__decor--stamp"
        alt=""
        aria-hidden="true"
        data-testid="alpha8-festival-stamp"
        @error="decorFailed = true"
      />
    </template>

    <div class="a8-card__content">
      <h3 v-if="card.title" class="a8-card__title" data-testid="alpha8-card-title">
        {{ card.title }}
      </h3>

      <template v-if="card.effectiveStatus !== 'locked'">
        <img
          v-if="card.thumbnail"
          :src="card.thumbnail"
          class="a8-card__thumb"
          alt=""
          data-testid="alpha8-card-thumb"
        />
        <p v-if="card.summary" class="a8-card__summary" data-testid="alpha8-card-summary">
          {{ card.summary }}
        </p>
        <p v-if="card.body" class="a8-card__body" data-testid="alpha8-card-body">
          {{ card.body }}
        </p>
        <p v-if="card.hasCollapsedSummary" class="a8-card__collapsed" data-testid="alpha8-card-collapsed">
          私人摘要已收起
        </p>
        <span v-if="card.privacyTag" class="a8-card__privacy" data-testid="alpha8-card-privacy">
          {{ card.privacyTag }}
        </span>
        <slot />
      </template>
    </div>
  </article>
</template>

<style scoped>
.a8-card {
  position: relative;
  width: 100%;
  aspect-ratio: 3 / 4;
  max-width: 280px;
  border-radius: 14px;
  overflow: hidden;
  color: #382638;
  background: #fff9eb;
}
.a8-card--compact {
  aspect-ratio: auto;
  max-width: none;
  min-height: 120px;
  padding: 14px 16px;
}
.a8-card--fallback {
  border: 1px solid var(--line-gold, rgba(255, 215, 0, 0.35));
  background: rgba(24, 20, 32, 0.94);
  color: var(--text-hi, #f6f0e2);
}
.a8-card__bg {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: contain;
  pointer-events: none;
  user-select: none;
}
.a8-card--compact .a8-card__bg {
  object-fit: cover;
  opacity: 0.22;
}
.a8-card__decor {
  position: absolute;
  pointer-events: none;
  user-select: none;
  z-index: 1;
  object-fit: contain;
}
.a8-card__decor--corner {
  top: 6px;
  left: 6px;
  width: min(72px, 26%);
  height: auto;
}
.a8-card__decor--stamp {
  right: 8px;
  bottom: 8px;
  width: min(68px, 24%);
  height: auto;
}
.a8-card__content {
  position: relative;
  z-index: 2;
  box-sizing: border-box;
  width: 100%;
  height: 100%;
}
.a8-card:not(.a8-card--compact) .a8-card__title {
  position: absolute;
  left: 12.5%;
  top: 25%;
  width: 75%;
  max-height: 15%;
  margin: 0;
  font-size: 14px;
  font-weight: 700;
  line-height: 1.35;
  overflow: hidden;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
}
.a8-card:not(.a8-card--compact) .a8-card__summary {
  position: absolute;
  left: 12.5%;
  top: 45%;
  width: 75%;
  max-height: 25%;
  margin: 0;
  font-size: 12px;
  line-height: 1.45;
  color: #603e46;
  overflow: hidden;
  display: -webkit-box;
  -webkit-line-clamp: 3;
  -webkit-box-orient: vertical;
}
.a8-card:not(.a8-card--compact) .a8-card__privacy {
  position: absolute;
  left: 12.5%;
  top: 75%;
  width: 75%;
  max-height: 7%;
  font-size: 11px;
  font-weight: 600;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.a8-card--compact .a8-card__title {
  margin: 0 0 6px;
  font-size: 14px;
  font-weight: 600;
  color: var(--text-hi, #f6f0e2);
}
.a8-card--compact .a8-card__summary,
.a8-card--compact .a8-card__body {
  margin: 4px 0 0;
  font-size: 12.5px;
  line-height: 1.55;
  color: var(--text-2, #d4cde0);
}
.a8-card--compact .a8-card__privacy {
  display: inline-block;
  margin-top: 6px;
  font-size: 11px;
  color: var(--gold, #ffd700);
}
.a8-card--fallback .a8-card__summary {
  color: var(--text-2, #d4cde0);
}
.a8-card__thumb {
  max-width: 100%;
  max-height: 64px;
  border-radius: 8px;
  object-fit: cover;
}
.a8-card__collapsed {
  margin: 6px 0 0;
  font-size: 11px;
  color: var(--text-3, #9e96ad);
}
</style>
