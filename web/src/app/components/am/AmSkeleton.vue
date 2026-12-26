<script setup lang="ts">
/**
 * 加载骨架。
 *
 * 用它而不是转圈：列表页的骨架能提前把版式撑起来，
 * 数据到位时不会整页跳动 —— 这在慢网下差别很明显。
 */

withDefaults(
  defineProps<{
    /** 重复几行 */
    rows?: number;
    /** 单行高度 */
    height?: number;
    /** 最后一行收窄，看起来更像真实文本 */
    taperLast?: boolean;
  }>(),
  { rows: 3, height: 56, taperLast: true },
);
</script>

<template>
  <div class="sk" aria-hidden="true">
    <!-- 注释写在根元素内部。放在 <div> 之前会让组件变成 fragment 根，
         父组件传下来的 class 与 aria-* 全部透传失效 -->
    <div
      v-for="i in rows"
      :key="i"
      class="sk__row"
      :style="{
        height: `${height}px`,
        width: taperLast && i === rows ? '62%' : '100%',
      }"
    />
  </div>
</template>

<style scoped>
.sk {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 4px 0;
}

.sk__row {
  border-radius: var(--r-card);
  background: linear-gradient(
    90deg,
    rgba(255, 255, 255, 0.04) 25%,
    rgba(255, 255, 255, 0.08) 37%,
    rgba(255, 255, 255, 0.04) 63%
  );
  background-size: 400% 100%;
  animation: sk-shimmer 1.3s ease infinite;
}

@keyframes sk-shimmer {
  0% {
    background-position: 100% 50%;
  }
  100% {
    background-position: 0 50%;
  }
}

/* 系统开了减少动效就停掉扫光，只留底色 */
@media (prefers-reduced-motion: reduce) {
  .sk__row {
    animation: none;
  }
}
</style>
