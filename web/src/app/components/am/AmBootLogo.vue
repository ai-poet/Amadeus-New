<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue';
import sheet from '@/app/assets/brand/boot-logo.webp';
import manifest from '@/app/assets/brand/manifest.json';

/**
 * 开机 logo 动画。原版那 39 帧逐帧动画的复刻。
 *
 * 开场动画有三个常见代价，这里逐个设计掉：
 *   拖慢启动 —— 只在冷启动播一次（同一次进程内不重播），且不阻塞任何加载
 *   看多了烦 —— 全屏可点跳过，总时长 1.56 秒，本来也不长
 *   晕动症   —— prefers-reduced-motion 下直接跳过，不播
 *
 * 播放方式是网格贴图 + CSS steps：横向 steps 走列，纵向 steps 走行，
 * 两条动画的时长成倍数关系，就能按行优先扫完 42 个格子。
 */

const emit = defineEmits<{ done: [] }>();

const boot = manifest.assets.bootLogo;
const totalMs = boot.frames * boot.frameDuration;

/** 一行走完的时间 —— 纵向每前进一行，横向正好扫完一轮 */
const rowMs = boot.cols * boot.frameDuration;

const visible = ref(true);
let timer: ReturnType<typeof setTimeout> | null = null;

function finish() {
  if (!visible.value) return;
  visible.value = false;
  if (timer) clearTimeout(timer);
  timer = null;
  emit('done');
}

onMounted(() => {
  const reduced =
    typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches;
  if (reduced) {
    finish();
    return;
  }
  // 贴图有 42 格而动画只有 39 帧，多出的 3 格是空白 ——
  // 按帧数计时而不是等动画自然结束，避免末尾闪三格黑
  timer = setTimeout(finish, totalMs);
});

onUnmounted(() => {
  if (timer) clearTimeout(timer);
});
</script>

<template>
  <!-- 整屏可点跳过。开场动画必须能被跳过，否则第二次看就是负担 -->
  <div v-if="visible" class="boot" role="presentation" @click="finish">
    <div
      class="boot__film"
      :style="{
        backgroundImage: `url(${sheet})`,
        width: `${boot.frameWidth}px`,
        height: `${boot.frameHeight}px`,
        backgroundSize: `${boot.width}px ${boot.height}px`,
        animationDuration: `${rowMs}ms, ${totalMs}ms`,
        animationTimingFunction: `steps(${boot.cols}), steps(${boot.rows})`,
      }"
    />
  </div>
</template>

<style scoped>
.boot {
  position: fixed;
  inset: 0;
  z-index: var(--z-boot);
  display: grid;
  place-items: center;
  background: var(--bg);
}

.boot__film {
  /* 逻辑尺寸由 style 给出，这里只做等比缩放到屏幕的六成宽 */
  max-width: 62vw;
  background-repeat: no-repeat;
  animation-name: film-x, film-y;
  animation-iteration-count: infinite, 1;
  animation-fill-mode: none, forwards;
}

/* 横向扫一行，纵向逐行下移 —— 合起来就是行优先遍历整张贴图 */
@keyframes film-x {
  to { background-position-x: -100%; }
}
@keyframes film-y {
  to { background-position-y: -100%; }
}

/* 系统要求减少动效时这个组件根本不会渲染，这里是双保险 */
@media (prefers-reduced-motion: reduce) {
  .boot__film { animation: none; }
}
</style>
