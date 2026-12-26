<script setup lang="ts">
import { computed } from 'vue';
import { tapFeedback } from '@/app/platform/feedback';

/**
 * 胶囊描边 + 外辉光，复刻老版 Amadeus 启动页的 CONNECT / CANCEL。
 * 主 CTA 例外，用实心金渐变配近黑字——设计稿里 8 处渐变完全一致。
 *
 * 设计稿零交互态，pressed / disabled / loading 是这里补的。
 */
type Variant = 'primary' | 'outline' | 'dim' | 'danger' | 'ghost' | 'text' | 'chip';
type Size = 'lg' | 'md' | 'sm';

const props = withDefaults(
  defineProps<{
    variant?: Variant;
    size?: Size;
    disabled?: boolean;
    loading?: boolean;
    block?: boolean;
    type?: 'button' | 'submit';
  }>(),
  { variant: 'outline', size: 'lg', type: 'button' },
);

const emit = defineEmits<{ click: [MouseEvent] }>();

const inert = computed(() => props.disabled || props.loading);

function onClick(e: MouseEvent) {
  // 兑现设置页「按键触觉」的承诺——此前只有弹窗确认键接了。
  // 在组件内做而不是逐调用点接：primary / danger 都是有后果的操作键，
  // 漏接任何一处都等于承诺打折。inert 时原生 disabled 已拦掉 click，这里只是兜底
  if (!inert.value && (props.variant === 'primary' || props.variant === 'danger')) {
    void tapFeedback();
  }
  emit('click', e);
}
</script>

<template>
  <button
    :type="type"
    class="btn"
    :class="[`btn--${variant}`, `btn--${size}`, { 'btn--block': block, 'btn--inert': inert }]"
    :disabled="inert"
    :aria-busy="loading || undefined"
    @click="onClick"
  >
    <span v-if="loading" class="btn__spinner" aria-hidden="true" />
    <slot />
  </button>
</template>

<style scoped>
.btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 7px;
  border-radius: var(--r-pill);
  border: 1px solid transparent;
  font-family: var(--font-mono);
  font-weight: 700;
  line-height: 1;
  letter-spacing: var(--ls-btn);
  text-transform: uppercase;
  white-space: nowrap;
  cursor: pointer;
  transition:
    transform var(--t-fast) ease-out,
    filter var(--t-fast) ease-out,
    background-color var(--t-fast) ease-out,
    border-color var(--t-fast) ease-out,
    box-shadow var(--t-fast) ease-out,
    opacity var(--t-fast) ease-out;
}

.btn--block {
  display: flex;
  width: 100%;
}

/* ── 尺寸 ── */
.btn--lg { height: var(--h-btn); padding: 0 20px; font-size: 12px; }
.btn--md { height: var(--h-input); padding: 0 16px; font-size: 12px; }
.btn--sm {
  height: 32px;
  padding: 0 14px;
  font-size: 11px;
  letter-spacing: 0.1em;
  border-radius: var(--r-chip);
}

/* ── 变体 ── */
/* 整张贴图按 border-box 铺满，由按钮圆角裁切。略放大以裁掉素材自带的透明边和描边。 */
.btn--primary {
  --btn-texture: url('@/app/assets/ui/btn-normal.webp');
  background:
    var(--btn-texture) center / 103% 116% no-repeat border-box,
    var(--btn-base, var(--grad-cta)) border-box;
  color: var(--bg-bar);
  box-shadow: var(--glow-btn);
}
.btn--primary:not(.btn--inert):active {
  --btn-texture: url('@/app/assets/ui/btn-pressed.webp');
  box-shadow: none;
}
.btn--primary:disabled {
  --btn-texture: url('@/app/assets/ui/btn-disabled.webp');
  --btn-base: var(--line-gold);
  color: var(--text);
  opacity: 0.8;
  box-shadow: none;
}

.btn--outline {
  background: rgba(255, 215, 0, 0.04);
  border-color: var(--gold);
  color: var(--gold);
  text-shadow: 0 0 9px rgba(255, 215, 0, 0.55);
  box-shadow: var(--glow-btn-outline);
}

.btn--dim {
  background: rgba(212, 175, 55, 0.05);
  border-color: var(--gold-dim);
  color: var(--gold-dim);
}

.btn--danger {
  background: rgba(220, 20, 60, 0.05);
  border-color: var(--crimson);
  color: var(--crimson);
}

.btn--ghost {
  background: rgba(255, 255, 255, 0.02);
  border-color: var(--line);
  color: var(--text-2);
}

.btn--text {
  background: none;
  border-color: transparent;
  color: var(--text-3);
  font-size: 10px;
  letter-spacing: 0.18em;
  box-shadow: none;
}

.btn--chip {
  height: 28px;
  padding: 0 14px;
  border-radius: var(--r-chip);
  border-color: var(--gold);
  color: var(--gold);
  font-size: 10px;
  letter-spacing: 0.14em;
  background: none;
  box-shadow: 0 0 12px rgba(255, 215, 0, 0.16);
}

/* ── 交互态（hover 仅限支持悬停的指针；按压统一 0.96 触感回弹）── */
@media (hover: hover) {
  .btn--primary:not(.btn--inert):hover {
    filter: brightness(1.06);
    box-shadow: 0 0 26px rgba(255, 215, 0, 0.36);
  }
  .btn--outline:not(.btn--inert):hover,
  .btn--chip:not(.btn--inert):hover {
    background: rgba(255, 215, 0, 0.11);
  }
  .btn--dim:not(.btn--inert):hover {
    background: rgba(212, 175, 55, 0.12);
    border-color: var(--gold);
    color: var(--gold);
  }
  .btn--danger:not(.btn--inert):hover {
    background: rgba(220, 20, 60, 0.14);
  }
  .btn--ghost:not(.btn--inert):hover {
    background: rgba(255, 255, 255, 0.06);
    border-color: var(--gold-dim);
    color: var(--text);
  }
  .btn--text:not(.btn--inert):hover {
    color: var(--gold);
  }
}

.btn:not(.btn--inert):active {
  transform: scale(0.96);
}
/* primary 的按下贴图已变暗，不再叠加亮度滤镜。 */
.btn:not(.btn--inert, .btn--primary):active {
  filter: brightness(0.88);
}

.btn--inert {
  opacity: 0.45;
  filter: saturate(0.6);
  cursor: not-allowed;
}

.btn__spinner {
  width: 12px;
  height: 12px;
  border: 1.5px solid currentColor;
  border-top-color: transparent;
  border-radius: 50%;
  animation: btn-spin 0.7s linear infinite;
}

@keyframes btn-spin {
  to { transform: rotate(360deg); }
}
</style>
