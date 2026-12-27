<script setup lang="ts">
import { tapFeedback } from '@/app/platform/feedback';

/**
 * 设计稿里 ON 有 border 而 OFF 没有，直接照抄会让旋钮跳 1px。
 * 这里给 OFF 补了 transparent 边，配合全局 border-box 消掉抖动。
 */
const model = defineModel<boolean>({ default: false });
defineProps<{ disabled?: boolean; label?: string }>();
/**
 * 禁用态（或受限态）：开关本身 disabled 不响应点击，外层包裹层拦下 click
 * 并发出 disabledClick，调用方据此弹 toast 说明原因（如桌宠受限原因）。
 */
const emit = defineEmits<{ disabledClick: [] }>();

function onDisabledClick() {
  emit('disabledClick');
}

function toggle() {
  model.value = !model.value;
  // 兑现设置页「按键触觉」的承诺——此前只有弹窗确认键接了。
  // 开关状态常有网络往返，指尖上的即时反馈能挡住「没点上吧」的连点
  void tapFeedback();
}
</script>

<template>
  <span
    class="sw-wrap"
    :class="{ 'sw-wrap--disabled': disabled, 'sw-wrap--on': model }"
    :title="disabled ? label : undefined"
    @click="onDisabledClick"
  >
    <button
      type="button"
      class="sw"
      :class="{ 'sw--on': model, 'sw--disabled': disabled }"
      role="switch"
      :aria-checked="model"
      :aria-label="label"
      :disabled="disabled"
      @click.stop="toggle"
    >
      <span class="sw__knob" />
    </button>
  </span>
</template>

<style scoped>
.sw-wrap {
  position: relative;
  display: inline-flex;
  flex: 0 0 auto;
  line-height: 0;
}
.sw-wrap--disabled {
  cursor: not-allowed;
  /* 禁用态的点击兜底：原生 disabled 按钮不派发 click（WebKit 亦然），
     由包裹层接住 click 并发出 disabledClick 说明原因；不影响按钮上的
     role=switch / aria-checked。 */
  pointer-events: auto;
}
.sw {
  width: 40px;
  height: var(--h-switch);
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  padding: 0 2px;
  border-radius: var(--r-switch);
  border: 1px solid rgba(255, 255, 255, 0.08);
  background: var(--line);
  cursor: pointer;
  transition:
    background-color var(--t-med) var(--ease-out),
    border-color var(--t-med) var(--ease-out);
}
@media (hover: hover) {
  .sw:not(.sw--disabled):hover {
    border-color: var(--gold-dim);
  }
}
.sw--on {
  background: rgba(255, 215, 0, 0.24);
  border-color: var(--gold);
}
.sw--disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

.sw__knob {
  width: 16px;
  height: 16px;
  border-radius: 50%;
  background: var(--text-2);
  transform: translateX(0);
  transition:
    transform var(--t-med) var(--ease-out),
    background-color var(--t-fast) ease-out,
    width var(--t-fast) ease-out,
    border-radius var(--t-fast) ease-out;
}

.sw--on .sw__knob {
  background: var(--gold);
  transform: translateX(18px);
}

/* 按下时旋钮略微拉长，像真的被压住 —— 开关的切换有网络往返，
   没有即时反馈时用户会怀疑没点上而连点。 */
.sw:not(.sw--disabled):active .sw__knob {
  width: 20px;
  border-radius: 8px;
}
.sw--on:not(.sw--disabled):active .sw__knob {
  transform: translateX(14px);
}
</style>
