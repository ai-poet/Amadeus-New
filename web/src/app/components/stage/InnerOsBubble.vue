<script setup lang="ts">
/**
 * 内心 OS 小气泡（A7-part2）：
 * - 非模态、不拦截指针点击（pointer-events: none）；
 * - 纯展示，不朗读、不写入聊天记录；
 * - reduced-motion 下保留文字显隐，不堆叠位移动画。
 */
withDefaults(
  defineProps<{
    text: string;
    compact?: boolean;
  }>(),
  { compact: false },
);
</script>

<template>
  <aside
    v-if="text"
    class="inner-os"
    :class="{ 'inner-os--compact': compact }"
    role="note"
    aria-label="她的心里话"
    data-testid="inner-os-bubble"
  >
    <span class="inner-os__dots" aria-hidden="true">
      <i class="inner-os__dot inner-os__dot--sm" />
      <i class="inner-os__dot inner-os__dot--md" />
    </span>
    <span class="inner-os__body">
      <span class="inner-os__tag">内心 OS</span>
      <span class="inner-os__text">{{ text }}</span>
    </span>
  </aside>
</template>

<style scoped>
.inner-os {
  pointer-events: none;
  user-select: none;
  display: inline-flex;
  align-items: flex-end;
  gap: 6px;
  max-width: min(240px, 68vw);
  animation: inner-os-in 180ms ease-out both, inner-os-out 300ms 3.9s ease-in forwards;
}

.inner-os__dots {
  display: inline-flex;
  align-items: flex-end;
  gap: 3px;
  flex: none;
  padding-bottom: 3px;
}

.inner-os__dot {
  display: block;
  border-radius: 50%;
  background: rgba(255, 215, 0, 0.55);
  border: 1px solid rgba(255, 215, 0, 0.3);
}
.inner-os__dot--sm { width: 4px; height: 4px; }
.inner-os__dot--md { width: 6px; height: 6px; }

.inner-os__body {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  padding: 5px 10px;
  border-radius: 12px 12px 12px 4px;
  border: 1px dashed rgba(255, 215, 0, 0.38);
  background: rgba(16, 14, 22, 0.86);
  color: var(--text-2, #d8d0c0);
  font-size: 11.5px;
  line-height: 1.45;
  box-shadow: 0 4px 14px rgba(0, 0, 0, 0.38);
}

.inner-os__tag {
  flex: none;
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.1em;
  color: var(--gold-dim, #b89840);
}

.inner-os__text {
  font-style: italic;
  color: var(--text, #f0e8d6);
  word-break: break-word;
}

.inner-os--compact .inner-os__body {
  padding: 4px 8px;
  font-size: 11px;
}

@keyframes inner-os-out {
  to { opacity: 0; }
}

@keyframes inner-os-in {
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
  .inner-os {
    animation: none;
  }
}
</style>
