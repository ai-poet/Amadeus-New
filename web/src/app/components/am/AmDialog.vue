<script setup lang="ts">
import { nextTick, onUnmounted, ref, watch } from 'vue';
import { onBackButton } from '@/app/platform/navigation';
import { tapFeedback } from '@/app/platform/feedback';

/**
 * 确认弹窗。
 *
 * 用它而不是 window.confirm：系统弹窗在深色主题下很突兀，
 * 文案没法排版，也不认 Android 返回键的接管规则。
 *
 * 三件容易漏但很要紧的事：
 *   - 打开时把焦点移进来，关闭时还回去，否则键盘用户会迷失在背景里
 *   - Esc 与 Android 返回键都要能取消
 *   - 危险操作的默认焦点放在「取消」上，避免连按回车误删
 */

const props = withDefaults(
  defineProps<{
    open: boolean;
    title: string;
    message?: string;
    confirmText?: string;
    cancelText?: string;
    /** 危险操作用红色确认键，且默认焦点在取消上 */
    danger?: boolean;
    /** 确认按钮转圈，期间不可重复点击 */
    loading?: boolean;
  }>(),
  {
    message: '',
    confirmText: '确定',
    cancelText: '取消',
    danger: false,
    loading: false,
  },
);

const emit = defineEmits<{ confirm: []; cancel: [] }>();

const panel = ref<HTMLElement | null>(null);
const confirmBtn = ref<HTMLButtonElement | null>(null);
const cancelBtn = ref<HTMLButtonElement | null>(null);
let restoreFocus: HTMLElement | null = null;
let offBack: (() => void) | null = null;

function cancel() {
  if (props.loading) return;
  emit('cancel');
}

function confirm() {
  if (props.loading) return;
  void tapFeedback();
  emit('confirm');
}

/** 焦点困在弹窗内，Tab 不该跑到背景里去 */
function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    e.preventDefault();
    cancel();
    return;
  }
  if (e.key !== 'Tab' || !panel.value) return;
  const focusable = panel.value.querySelectorAll<HTMLElement>(
    'button:not([disabled]), [href], input, select, textarea, [tabindex]:not([tabindex="-1"])',
  );
  if (!focusable.length) return;
  const first = focusable[0];
  const last = focusable[focusable.length - 1];
  if (e.shiftKey && document.activeElement === first) {
    e.preventDefault();
    last.focus();
  } else if (!e.shiftKey && document.activeElement === last) {
    e.preventDefault();
    first.focus();
  }
}

watch(
  () => props.open,
  async (open) => {
    if (open) {
      restoreFocus = document.activeElement as HTMLElement | null;
      offBack = onBackButton(() => {
        cancel();
        return true;
      });
      await nextTick();
      // 危险操作默认落在取消上，减少误确认
      (props.danger ? cancelBtn.value : confirmBtn.value)?.focus();
    } else {
      offBack?.();
      offBack = null;
      restoreFocus?.focus?.();
      restoreFocus = null;
    }
  },
  // immediate 是必须的：以 open=true 直接挂载时（比如路由带参进来就要确认），
  // 不加的话焦点不会移进弹窗、返回键也不会被接管 —— 按一下就退出整个页面
  { immediate: true },
);

onUnmounted(() => {
  offBack?.();
});
</script>

<template>
  <Teleport to="body">
    <Transition name="dialog">
      <div
        v-if="open"
        class="dlg"
        role="presentation"
        @click.self="cancel"
        @keydown="onKeydown"
      >
        <div
          ref="panel"
          class="dlg__panel"
          role="alertdialog"
          aria-modal="true"
          :aria-label="title"
        >
          <h2 class="dlg__title">{{ title }}</h2>
          <p v-if="message" class="dlg__msg">{{ message }}</p>
          <slot />
          <div class="dlg__actions">
            <button ref="cancelBtn" class="dlg__btn" type="button" @click="cancel">
              {{ cancelText }}
            </button>
            <button
              ref="confirmBtn"
              class="dlg__btn dlg__btn--primary"
              :class="{ 'dlg__btn--danger': danger }"
              type="button"
              :disabled="loading"
              :aria-busy="loading"
              @click="confirm"
            >
              {{ loading ? '处理中…' : confirmText }}
            </button>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.dlg {
  position: fixed;
  inset: 0;
  z-index: var(--z-dialog);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: rgba(0, 0, 0, 0.62);
  backdrop-filter: blur(2px);
}

/* 面板底是 AI 生成的切图（顶部金线 + 四角括号），border-image 九宫格；
   纯色底保留为图片加载失败的兜底。圆角随切图收敛到小圆角体系 */
.dlg__panel {
  width: 100%;
  max-width: 380px;
  max-height: calc(100dvh - 48px);
  overflow-y: auto;
  overscroll-behavior: contain;
  padding: 22px;
  border-radius: var(--r-card);
  background: #141312;
  border: 6px solid transparent;
  border-image: url('@/app/assets/ui/dialog-panel.webp') 58 fill / 15px stretch;
  box-shadow: 0 24px 56px rgba(0, 0, 0, 0.7);
}

.dlg__title {
  margin: 0 0 8px;
  font-size: 16px;
  font-weight: 600;
  line-height: 1.3;
  color: var(--text-hi);
  text-wrap: balance;
}

.dlg__msg {
  margin: 0 0 18px;
  font-size: 13.5px;
  line-height: 1.6;
  color: var(--text-2);
  text-wrap: pretty;
}

.dlg__actions {
  display: flex;
  gap: 10px;
}

.dlg__btn {
  flex: 1;
  min-height: 40px;
  padding: 9px 14px;
  border-radius: var(--r-card);
  border: 1px solid var(--line);
  background: rgba(255, 255, 255, 0.02);
  color: var(--text);
  font-size: 13.5px;
  font-weight: 500;
  cursor: pointer;
  transition:
    background-color var(--t-fast) ease-out,
    border-color var(--t-fast) ease-out,
    transform var(--t-fast) ease-out;
}

@media (hover: hover) {
  .dlg__btn:not(:disabled):hover {
    background: rgba(255, 255, 255, 0.06);
    border-color: var(--gold-dim);
  }
  .dlg__btn--primary:not(:disabled):hover {
    background: rgba(255, 215, 0, 0.12);
    border-color: var(--gold);
  }
  .dlg__btn--danger:not(:disabled):hover {
    background: rgba(220, 20, 60, 0.14);
    border-color: var(--crimson);
  }
}

.dlg__btn:not(:disabled):active {
  transform: scale(0.96);
  background: rgba(255, 255, 255, 0.08);
}

.dlg__btn--primary {
  border-color: var(--gold);
  background: rgba(255, 215, 0, 0.06);
  color: var(--gold);
}

/* 危险确认走绯红语义色：边框压暗一档，避免和确认文字抢注意力 */
.dlg__btn--danger {
  border-color: rgba(220, 20, 60, 0.6);
  background: rgba(220, 20, 60, 0.08);
  color: var(--crimson);
}

.dlg__btn:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}

.dialog-enter-active {
  transition: opacity var(--t-med) var(--ease-out);
}
.dialog-leave-active {
  transition: opacity var(--t-fast) ease-out;
}
.dialog-enter-active .dlg__panel {
  transition: transform var(--t-med) var(--ease-out), opacity var(--t-med) var(--ease-out);
}
.dialog-leave-active .dlg__panel {
  transition: transform var(--t-fast) ease-out, opacity var(--t-fast) ease-out;
}

.dialog-enter-from,
.dialog-leave-to {
  opacity: 0;
}
.dialog-enter-from .dlg__panel {
  opacity: 0;
  transform: scale(0.98) translateY(6px);
}
.dialog-leave-to .dlg__panel {
  opacity: 0;
  transform: scale(0.99);
}

@media (prefers-reduced-motion: reduce) {
  .dialog-enter-active .dlg__panel,
  .dialog-leave-active .dlg__panel {
    transition: opacity var(--t-fast) ease-out;
    transform: none;
  }
}
</style>
