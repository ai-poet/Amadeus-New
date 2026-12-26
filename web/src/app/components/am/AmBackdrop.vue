<script setup lang="ts">
import backdrop from '@/app/assets/brand/backdrop.webp';

/**
 * 全局背景层。
 *
 * 用原版 Amadeus 那张 bg1（网格 + 二进制流 + 划痕颗粒，左上带冷蓝调），
 * 而不是 CSS 画的纯色网格 —— 手绘网格没有颗粒与做旧，界面会显得很「平」。
 *
 * 这一层永远在最底、永远不吃点击。舞台屏立绘要压在它上面，
 * 所以 z-index 留 0，由使用方决定上层堆叠。
 */

withDefaults(
  defineProps<{
    /**
     * image —— 铺原版底图，给没有自己背景的屏用
     * grid  —— 只出网格叠加层，给舞台屏这种已有场景背景、
     *          只需要在最上面罩一层机械感的场合用
     */
    variant?: 'image' | 'grid';
    /** 叠一层遮罩压暗，让上层文字有对比度。0 表示不叠 */
    dim?: number;
    /** image 变体下额外再叠一层 CSS 网格。原图自带网格，一般不需要 */
    grid?: boolean;
  }>(),
  { variant: 'image', dim: 0.4, grid: false },
);
</script>

<template>
  <div class="bd" :class="{ 'bd--image': variant === 'image' }" aria-hidden="true">
    <template v-if="variant === 'image'">
      <img class="bd__img" :src="backdrop" alt="" decoding="async" />
      <div v-if="grid" class="bd__grid" />
      <div v-if="dim > 0" class="bd__dim" :style="{ opacity: dim }" />
    </template>
    <div v-else class="bd__grid" />
  </div>
</template>

<style scoped>
.bd {
  position: absolute;
  inset: 0;
  overflow: hidden;
  /* 纯装饰，绝不能挡住上层交互 */
  pointer-events: none;
  /* 注意：容器不铺底色。grid 变体是叠加层——曾因这里的
     background: var(--bg) 把舞台立绘整个盖成黑墙（画布在它下层） */
}

/* 只有 image 变体需要垫黑：img cover 不满时不露白（不用 :has，旧 WebView 不认） */
.bd--image {
  background: var(--bg);
}

.bd__img {
  width: 100%;
  height: 100%;
  /* cover 而不是 100% 100%：拉伸会把网格拉成菱形，一眼假 */
  object-fit: cover;
  /* 原图重心偏上（二进制流在上半部），顶部对齐更像原版 */
  object-position: center top;
}

.bd__grid {
  position: absolute;
  inset: 0;
  opacity: 0.04;
  background-image:
    linear-gradient(var(--gold) 1px, transparent 1px),
    linear-gradient(90deg, var(--gold) 1px, transparent 1px);
  background-size: 24px 24px;
}

.bd__dim {
  position: absolute;
  inset: 0;
  background: var(--bg);
}
</style>
