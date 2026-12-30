<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch } from 'vue';
import {
  completeWindowTransition,
  skipWindowTransition,
  windowTransitionState,
} from '@/app/composables/useWindowTransition';

/**
 * 主窗口全屏转场覆盖层（批次 D：scene_switch / focus_enter 等）。
 *
 * - 仅在存在激活转场时渲染，位于舞台之上、抽屉/系统弹窗之下
 * - pointer-events: none 不阻塞点击和路由；播放期间支持 Esc 或任意点击跳过
 * - Chrome/Edge/Firefox 播 VP9+alpha WebM；Safari 走 200ms 轻量淡入兜底
 * - 自动播放被拦截或解码失败时由 store 内的 durationMs 定时器兜底清理
 */
const state = windowTransitionState;
const videoEl = ref<HTMLVideoElement | null>(null);

let listenersAttached = false;
let pointerArmed = false;
let pointerArmTimer: ReturnType<typeof setTimeout> | null = null;

function onWindowKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    skipWindowTransition();
  }
}

function onWindowPointerdown() {
  if (!pointerArmed) return;
  skipWindowTransition();
}

function attachSkipListeners() {
  if (listenersAttached || typeof window === 'undefined') return;
  listenersAttached = true;
  pointerArmed = false;
  window.addEventListener('keydown', onWindowKeydown);
  window.addEventListener('pointerdown', onWindowPointerdown, true);
  // 延后一个宏任务再开放 pointerdown 跳过，避免触发本次转场的同一次点击立刻把自己跳掉
  pointerArmTimer = setTimeout(() => {
    pointerArmTimer = null;
    pointerArmed = true;
  }, 0);
}

function detachSkipListeners() {
  if (pointerArmTimer !== null) {
    clearTimeout(pointerArmTimer);
    pointerArmTimer = null;
  }
  pointerArmed = false;
  if (!listenersAttached || typeof window === 'undefined') return;
  listenersAttached = false;
  window.removeEventListener('keydown', onWindowKeydown);
  window.removeEventListener('pointerdown', onWindowPointerdown, true);
}

function onVideoEnded() {
  completeWindowTransition(state.playSeq);
}

function onVideoError() {
  // 解码或拉取失败时不抛异常，交由 store 的 durationMs 定时器完成 onSwap 与清理
}

watch(
  () => state.activeEntry !== null,
  (active) => {
    if (active) attachSkipListeners();
    else detachSkipListeners();
  },
  { immediate: true },
);

watch(
  () => state.playSeq,
  async () => {
    if (!state.activeEntry || state.mode !== 'video') return;
    await nextTick();
    const el = videoEl.value;
    if (!el) return;
    try {
      const p = el.play();
      if (p && typeof p.catch === 'function') {
        p.catch(() => {
          // 自动播放受限时静默忽略，由 durationMs 定时器兜底清理
        });
      }
    } catch {
      // ignore
    }
  },
);

onBeforeUnmount(() => {
  detachSkipListeners();
});
</script>

<template>
  <div
    v-if="state.activeEntry"
    class="wtrans"
    :class="[
      state.activeId ? `wtrans--${state.activeId}` : '',
      state.mode === 'fade' ? 'wtrans--fade' : '',
    ]"
    data-testid="window-transition-overlay"
    :data-transition-id="state.activeId ?? ''"
    :data-transition-mode="state.mode ?? ''"
    aria-hidden="true"
  >
    <video
      v-if="state.mode === 'video' && state.activeEntry.kind === 'video' && state.srcUrl"
      ref="videoEl"
      :key="state.playSeq"
      class="wtrans__video"
      :src="state.srcUrl"
      muted
      playsinline
      autoplay
      preload="auto"
      @ended="onVideoEnded"
      @error="onVideoError"
    />
    <div
      v-else-if="state.mode === 'fade'"
      :key="`fade-${state.playSeq}`"
      class="wtrans__fade"
      :style="{ animationDuration: `${state.durationMs}ms` }"
    />
  </div>
</template>

<style scoped>
.wtrans {
  position: fixed;
  inset: 0;
  z-index: var(--z-transition, 8500);
  pointer-events: none;
  user-select: none;
  overflow: hidden;
}

.wtrans__video {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
  pointer-events: none;
}

.wtrans__fade {
  position: absolute;
  inset: 0;
  background: radial-gradient(circle at 50% 45%, rgba(255, 240, 200, 0.34), rgba(14, 14, 22, 0.62));
  animation: wtrans-fade 200ms ease-in-out forwards;
  pointer-events: none;
}

.wtrans--focus_enter .wtrans__fade {
  background: radial-gradient(circle at 50% 45%, rgba(255, 198, 120, 0.16), rgba(18, 20, 34, 0.72));
}

.wtrans--day_night .wtrans__fade {
  background: radial-gradient(circle at 50% 42%, rgba(255, 206, 128, 0.36), rgba(24, 30, 68, 0.68));
}

.wtrans--skin_switch .wtrans__fade {
  background: linear-gradient(
    180deg,
    rgba(255, 224, 130, 0.16) 0%,
    rgba(255, 215, 0, 0.44) 50%,
    rgba(20, 16, 26, 0.66) 100%
  );
}

.wtrans--focus_exit .wtrans__fade {
  background: radial-gradient(
    circle at 50% 48%,
    rgba(255, 215, 140, 0) 36%,
    rgba(255, 198, 110, 0.32) 78%,
    rgba(24, 18, 14, 0.56) 100%
  );
}

@keyframes wtrans-fade {
  0% { opacity: 0; }
  50% { opacity: 1; }
  100% { opacity: 0; }
}
</style>
