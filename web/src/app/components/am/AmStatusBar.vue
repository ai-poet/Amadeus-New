<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue';
import { isMobileHost } from '@/app/platform/native';

/**
 * 设计稿里每屏都有的系统状态栏。真机上系统状态栏本来就在
 * （iOS/Android 真机已自带系统状态栏），
 * 再画一条就是两个时钟并排 —— 所以手机真机壳整个不渲染，
 * 只在桌面/Web 预览里补出设计稿的完整观感。
 */
const native = isMobileHost();
const now = ref(new Date());
const t = native ? null : setInterval(() => { now.value = new Date(); }, 30_000);
onUnmounted(() => { if (t) clearInterval(t); });

const clock = computed(() =>
  `${String(now.value.getHours()).padStart(2, '0')}:${String(now.value.getMinutes()).padStart(2, '0')}`,
);
</script>

<template>
  <div v-if="!native" class="sb">
    <span class="num">{{ clock }}</span>
    <span class="sb__right"><slot>5G · 86%</slot></span>
  </div>
</template>

<style scoped>
.sb {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 12px 18px 0;
  font-family: var(--font-mono);
  font-size: 10px;
  color: var(--text-2);
  font-variant-numeric: tabular-nums;
}
.sb__right { letter-spacing: 0.1em; }
</style>
