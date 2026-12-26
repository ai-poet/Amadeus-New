<script setup lang="ts">
import { tapFeedback } from '@/app/platform/feedback';

/**
 * 设计稿里 ON 有 border 而 OFF 没有，直接照抄会让旋钮跳 1px。
 * 这里给 OFF 补了 transparent 边，配合全局 border-box 消掉抖动。
 */
const model = defineModel<boolean>({ default: false });
defineProps<{ disabled?: boolean; label?: string }>();

function toggle() {
  model.value = !model.value;
  // 兑现设置页「按键触觉」的承诺——此前只有弹窗确认键接了。
  // 开关状态常有网络往返，指尖上的即时反馈能挡住「没点上吧」的连点
  void tapFeedback();
}
</script>

<template>
  <button
    type="button"
    class="sw"
    :class="{ 'sw--on': model, 'sw--disabled': disabled }"
    role="switch"
    :aria-checked="model"
    :aria-label="label"
    :disabled="disabled"
    @click="toggle"
  >
    <span class="sw__knob" />
  </button>
</template>

<style scoped>
.sw {
  width: 40px;
  height: var(--h-switch);
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: flex-start;
  padding: 0 2px;
  border-radius: var(--r-switch);
  border: 1px solid transparent;
  background: var(--line);
  transition: background var(--t-fast) ease, border-color var(--t-fast) ease;
}
.sw--on {
  justify-content: flex-end;
  background: rgba(255, 215, 0, 0.26);
  border-color: var(--gold);
}
.sw--disabled { opacity: 0.4; }

.sw__knob {
  width: 16px;
  height: 16px;
  border-radius: 50%;
  background: var(--text-3);
  /* width 与 border-radius 也要进过渡，否则下面的按压态是瞬间跳变 */
  transition:
    background var(--t-fast) ease,
    width var(--t-fast) ease,
    border-radius var(--t-fast) ease;
}

/* 按下时旋钮略微拉长，像真的被压住 —— 开关的切换有网络往返，
   没有即时反馈时用户会怀疑没点上而连点。
   规则写在 .sw__knob 之后，否则同优先级下会被它覆盖 */
.sw:not(.sw--disabled):active .sw__knob {
  width: 20px;
  border-radius: 8px;
}
.sw--on .sw__knob { background: var(--gold); }
</style>
