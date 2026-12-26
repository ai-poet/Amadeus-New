<script setup lang="ts">
import { useId } from 'vue';

const model = defineModel<string>({ default: '' });
withDefaults(
  defineProps<{
    label?: string;
    placeholder?: string;
    type?: 'text' | 'password' | 'email' | 'tel' | 'number';
    prefix?: string;
    autocomplete?: string;
    inputmode?: 'text' | 'numeric' | 'email' | 'tel';
    error?: string;
    disabled?: boolean;
  }>(),
  { type: 'text' },
);

/** 同一页可能有多个输入框，错误文案的 id 必须各自唯一才能被正确关联 */
const errorId = `am-input-err-${useId()}`;
</script>

<template>
  <label class="field" :class="{ 'field--error': error, 'field--disabled': disabled }">
    <span v-if="label" class="field__label">{{ label }}</span>
    <span class="field__box">
      <span v-if="prefix" class="field__prefix">{{ prefix }}</span>
      <i v-if="prefix" class="field__sep" aria-hidden="true" />
      <input
        v-model="model"
        class="field__input"
        :type="type"
        :placeholder="placeholder"
        :autocomplete="autocomplete"
        :inputmode="inputmode"
        :disabled="disabled"
        :aria-invalid="error ? 'true' : undefined"
        :aria-describedby="error ? errorId : undefined"
        :aria-errormessage="error ? errorId : undefined"
      />
      <slot name="suffix" />
    </span>
    <!-- 只靠红色边框表达错误，色觉障碍用户与读屏用户都收不到；
         aria-invalid 与 aria-errormessage 把这层信息补齐 -->
    <span v-if="error" :id="errorId" class="field__error" role="alert">{{ error }}</span>
  </label>
</template>

<style scoped>
.field { display: block; }
.field__label {
  display: block;
  margin-bottom: 6px;
  font-family: var(--font-mono);
  font-size: 10.5px;
  font-weight: 500;
  line-height: 1.3;
  letter-spacing: 0.08em;
  text-transform: uppercase;
  color: var(--text-2);
}
.field__box {
  display: flex;
  align-items: center;
  gap: 10px;
  height: var(--h-input);
  padding: 0 13px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: var(--surface);
  transition:
    border-color var(--t-fast) ease-out,
    box-shadow var(--t-fast) ease-out,
    background-color var(--t-fast) ease-out;
}
@media (hover: hover) {
  .field:not(.field--disabled) .field__box:hover {
    border-color: var(--line-gold);
  }
}
.field__box:focus-within {
  border-color: var(--gold);
  box-shadow: 0 0 0 3px rgba(255, 215, 0, 0.14);
}
.field--error .field__box { border-color: var(--crimson); }
.field--error .field__box:focus-within {
  border-color: var(--crimson);
  box-shadow: 0 0 0 3px rgba(220, 20, 60, 0.18);
}
.field--disabled { opacity: 0.5; }
.field__prefix { font-family: var(--font-mono); font-size: 12px; color: var(--text-2); }
.field__sep { width: 1px; height: 16px; background: var(--line); flex: 0 0 auto; }
.field__input {
  flex: 1;
  min-width: 0;
  border: none;
  outline: none;
  background: none;
  font-family: inherit;
  font-size: 13.5px;
  line-height: 1.4;
  color: var(--text);
}
/* 触摸端保持 16px 避免 iOS Safari 聚焦自动放大整页 */
@media (hover: none) and (pointer: coarse) {
  .field__input {
    font-size: 16px;
  }
}
.field__input::placeholder { color: var(--text-3); font-size: 12.5px; }
.field__input[type='password'] {
  font-family: var(--font-mono);
  letter-spacing: 0.2em;
}
.field__error {
  display: block;
  margin-top: 6px;
  font-size: 12px;
  line-height: 1.45;
  color: var(--crimson);
}
</style>
