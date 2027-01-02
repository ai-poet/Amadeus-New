<script setup lang="ts">
import { ref, watch } from 'vue';
import type { ReceiptId } from '@/app/views/chat/receipts';

/**
 * 舞台单槽交互回执徽章（Alpha8 P0-A）：
 * - 同屏只占一槽，新回执直接替换旧回执，不堆叠不排队；
 * - 默认放右下安全区（不跟指尖、远离发梢与圣诞帽、不拦截触控）；
 * - R01–R05 显示 24px 透明 WebP 图标 + 短句；缺图标或加载失败时撤图不占位；
 * - R06–R12 无默认图标，仅显示文字；reduced-motion 下不播位移动画。
 */
export interface StageReceiptDisplay {
  id: ReceiptId;
  text: string;
  iconPath: string | null;
  placement?: 'bottom-right' | 'bottom-left';
  seq?: number;
}

const props = defineProps<{
  receipt: StageReceiptDisplay | null;
}>();

const imgFailed = ref(false);

watch(
  () => props.receipt?.iconPath,
  () => {
    imgFailed.value = false;
  },
);
</script>

<template>
  <aside
    v-if="receipt && receipt.text"
    :key="receipt.id"
    class="stage-receipt"
    :class="{
      'stage-receipt--left': receipt.placement === 'bottom-left',
      'stage-receipt--text-only': !receipt.iconPath || imgFailed,
    }"
    role="status"
    aria-live="polite"
    data-testid="stage-receipt-badge"
    :data-receipt-id="receipt.id"
  >
    <img
      v-if="receipt.iconPath && !imgFailed"
      :key="receipt.iconPath"
      :src="receipt.iconPath"
      class="stage-receipt__icon"
      width="24"
      height="24"
      alt=""
      aria-hidden="true"
      data-testid="stage-receipt-icon"
      @error="imgFailed = true"
    />
    <span class="stage-receipt__text" data-testid="stage-receipt-text">{{ receipt.text }}</span>
  </aside>
</template>

<style scoped>
.stage-receipt {
  position: absolute;
  right: calc(14px + env(safe-area-inset-right, 0px));
  bottom: calc(142px + env(safe-area-inset-bottom, 0px));
  z-index: 6;
  pointer-events: none;
  user-select: none;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: min(220px, 64vw);
  padding: 5px 11px 5px 8px;
  border-radius: 999px;
  border: 1px solid rgba(255, 215, 0, 0.42);
  background: rgba(16, 13, 24, 0.88);
  color: var(--text, #f6f0e2);
  font-size: 12px;
  font-weight: 500;
  line-height: 1.3;
  letter-spacing: 0.02em;
  box-shadow: 0 6px 18px rgba(0, 0, 0, 0.42);
  animation: stage-receipt-in 150ms ease-out both;
}

.stage-receipt--left {
  right: auto;
  left: calc(14px + env(safe-area-inset-left, 0px));
}

.stage-receipt--text-only {
  padding-left: 11px;
}

.stage-receipt__icon {
  flex: none;
  width: 24px;
  height: 24px;
  display: block;
  object-fit: contain;
}

.stage-receipt__text {
  overflow-wrap: anywhere;
}

@keyframes stage-receipt-in {
  from {
    opacity: 0;
    transform: translateY(4px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
  }
}

@media (prefers-reduced-motion: reduce) {
  .stage-receipt {
    animation: none;
  }
}
</style>
