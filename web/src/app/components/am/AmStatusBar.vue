<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue';
import { getPlatformCapabilities } from '@/app/platform/platformCapabilities';

/**
 * 设计稿里每屏都有的系统状态栏。
 * iOS / Android 真机自带系统状态栏，macOS / Windows / Linux 桌面端本身不是手机，
 * 都不再渲染虚假的 `5G · 86%` 状态栏，仅在普通浏览器窄屏预览时保留。
 */
const hiddenInNativeHost = getPlatformCapabilities().nativeStatusBar;
const now = ref(new Date());
const t = hiddenInNativeHost ? null : setInterval(() => { now.value = new Date(); }, 30_000);
onUnmounted(() => { if (t) clearInterval(t); });

const clock = computed(() =>
  `${String(now.value.getHours()).padStart(2, '0')}:${String(now.value.getMinutes()).padStart(2, '0')}`,
);
</script>

<template>
  <div v-if="!hiddenInNativeHost" class="sb">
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
