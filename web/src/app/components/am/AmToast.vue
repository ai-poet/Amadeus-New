<script setup lang="ts">
import { AlertCircle, CheckCircle2, Info, X } from 'lucide-vue-next';
import { onUnmounted, ref } from 'vue';
import { onToast, type ToastPayload } from '@/app/platform/feedback';

/**
 * 全局 Toast。
 *
 * 挂在 App.vue 上，通过 platform/feedback 的事件总线接收 ——
 * 这样 http.ts、ota.ts 这些非组件代码也能提示用户，
 * 不用把 router 或组件实例传来传去。
 *
 * 最多同时显示 3 条：更多的话会盖住半个屏幕，
 * 而且连续报错时用户只关心最新那条。
 */

const MAX = 3;
const items = ref<ToastPayload[]>([]);
const timers = new Map<number, ReturnType<typeof setTimeout>>();

function dismiss(id: number) {
  items.value = items.value.filter((t) => t.id !== id);
  const timer = timers.get(id);
  if (timer) {
    clearTimeout(timer);
    timers.delete(id);
  }
}

const off = onToast((t) => {
  items.value = [...items.value, t].slice(-MAX);
  if (t.duration > 0) {
    timers.set(
      t.id,
      setTimeout(() => dismiss(t.id), t.duration),
    );
  }
});

onUnmounted(() => {
  off();
  timers.forEach((t) => clearTimeout(t));
  timers.clear();
});

const icons = { info: Info, success: CheckCircle2, error: AlertCircle };
</script>

<template>
  <div class="toasts" role="status" aria-live="polite">
    <!-- aria-live 让读屏用户也能听到提示。
         注释写在根元素内部：放在 <div> 之前会让组件变成 fragment 根，属性透传失效 -->
    <TransitionGroup name="toast">
      <div v-for="t in items" :key="t.id" class="toast" :class="`toast--${t.kind}`">
        <component :is="icons[t.kind]" class="toast__icon" aria-hidden="true" />
        <span class="toast__text">{{ t.text }}</span>
        <button class="toast__close" type="button" aria-label="关闭通知" @click="dismiss(t.id)">
          <X :size="14" aria-hidden="true" />
        </button>
      </div>
    </TransitionGroup>
  </div>
</template>

<style scoped>
.toasts {
  position: fixed;
  left: 0;
  right: 0;
  /* 压在状态栏之下、内容之上 */
  top: calc(env(safe-area-inset-top, 0px) + 12px);
  z-index: var(--z-toast);
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  /* 容器本身不吃点击，只有卡片吃 */
  pointer-events: none;
  padding: 0 16px;
}

.toast {
  pointer-events: auto;
  display: flex;
  align-items: center;
  gap: 10px;
  max-width: 480px;
  width: 100%;
  padding: 10px 12px;
  border-radius: var(--r-card);
  background: rgba(20, 20, 20, 0.96);
  border: 1px solid var(--line);
  color: var(--text);
  font-size: 14px;
  line-height: 1.4;
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.45);
}

/* 成功/错误只借语义色的色相：边框压暗，图标才是全亮的信号位 */
.toast--success {
  border-color: rgba(3, 213, 183, 0.45);
}

.toast--error {
  border-color: rgba(220, 20, 60, 0.55);
}

.toast__icon {
  width: 18px;
  height: 18px;
  flex: 0 0 auto;
}

.toast--success .toast__icon {
  color: var(--teal);
}

.toast--error .toast__icon {
  color: var(--crimson);
}

.toast--info .toast__icon {
  color: var(--gold);
}

.toast__text {
  flex: 1 1 auto;
  /* 长文案换行而不是溢出 */
  word-break: break-word;
}

.toast__close {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  background: none;
  border: 0;
  color: inherit;
  opacity: 0.55;
  /* 图标只有 14px，padding 撑出 ≥44px 触达区，负 margin 抵消占位不动排版 */
  padding: 15px;
  margin: -15px;
  cursor: pointer;
}

.toast__close:focus-visible {
  opacity: 1;
}
@media (hover: hover) {
  .toast__close:hover {
    opacity: 1;
  }
}

.toast-enter-active {
  transition:
    opacity var(--t-med) var(--ease-out),
    transform var(--t-med) var(--ease-out);
}
.toast-leave-active {
  transition:
    opacity var(--t-fast) ease-out,
    transform var(--t-fast) ease-out;
}

.toast-enter-from {
  opacity: 0;
  transform: translateY(-8px) scale(0.97);
}
.toast-leave-to {
  opacity: 0;
  transform: translateY(-6px) scale(0.98);
}

/* 尊重系统的减少动效设置 */
@media (prefers-reduced-motion: reduce) {
  .toast-enter-active,
  .toast-leave-active {
    transition: opacity var(--t-fast) ease-out;
    transform: none;
  }
}
</style>
