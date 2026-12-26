<script setup lang="ts">
import wordmark from '@/app/assets/brand/wordmark.webp';

/**
 * Amadeus 标识。
 *
 * 两种形态：
 *   mark     三角形，纯 CSS。给状态栏、列表项这类只需要一个小记号的地方，
 *            任何尺寸都清晰，也不用等图片加载
 *   wordmark 原版那枚金色字标（三角 + madeus，带扫描线做旧），
 *            给登录、来电这类需要品牌存在感的场合
 *
 * 字标是原版工程 drawable-xxxhdpi/amadeus_icon_smaller.png 的转码产物，
 * 由 scripts/build-brand.mjs 生成。
 */

const props = withDefaults(
  defineProps<{
    variant?: 'mark' | 'wordmark';
    /** mark 是高度；wordmark 是宽度 —— 两者的视觉体量基准不同 */
    size?: number;
  }>(),
  { variant: 'mark', size: 22 },
);

/** 原图 438×306，等比换算出高度，避免布局抖动 */
const WORDMARK_RATIO = 306 / 438;
</script>

<template>
  <img
    v-if="props.variant === 'wordmark'"
    class="wordmark"
    :src="wordmark"
    :width="props.size"
    :height="Math.round(props.size * WORDMARK_RATIO)"
    alt="Amadeus"
    decoding="async"
  />
  <span
    v-else
    class="mark"
    :style="{
      borderLeftWidth: `${props.size * 0.58}px`,
      borderRightWidth: `${props.size * 0.58}px`,
      borderBottomWidth: `${props.size}px`,
    }"
    aria-hidden="true"
  />
</template>

<style scoped>
.mark {
  display: inline-block;
  width: 0;
  height: 0;
  border-left-style: solid;
  border-right-style: solid;
  border-bottom-style: solid;
  border-left-color: transparent;
  border-right-color: transparent;
  border-bottom-color: var(--gold);
  filter: drop-shadow(0 0 8px rgba(255, 215, 0, 0.6));
}

.wordmark {
  display: block;
  height: auto;
  /* 原图自带金色，这里只补一层辉光让它从纯黑底上浮起来 */
  filter: drop-shadow(0 0 18px rgba(255, 215, 0, 0.28));
}
</style>
