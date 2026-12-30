<script setup lang="ts">
import { ChevronRight } from 'lucide-vue-next';

defineProps<{ title: string; desc?: string; value?: string; chevron?: boolean; bare?: boolean; stack?: boolean }>();
// click 透传到根元素，才能通过 $attrs.onClick 识别不带箭头的可点行。
</script>

<template>
  <component
    :is="!$slots.default && ($attrs.onClick || chevron) ? 'button' : 'div'"
    class="row"
    :class="{ 'row--bare': bare, 'row--clickable': $attrs.onClick || chevron, 'row--stack': stack }"
  >
    <span class="row__main">
      <span class="row__title">{{ title }}</span>
      <span v-if="desc" class="row__desc">{{ desc }}</span>
    </span>
    <span class="row__tail">
      <slot />
      <span v-if="value" class="row__value">{{ value }}</span>
      <!-- 用矢量图标而不是 › 字符：字符会随系统字体变形，粗细也对不齐 -->
      <ChevronRight v-if="chevron" class="row__chev" :size="15" aria-hidden="true" />
    </span>
  </component>
</template>

<style scoped>
.row {
  width: 100%;
  max-width: 100%;
  box-sizing: border-box;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 14px;
  padding: 14px 16px;
  text-align: left;
  border-bottom: 1px solid var(--line);
}
.row:last-child { border-bottom: none; }

/* 插槽可能包含开关按钮，此时由 div 扩大点击范围，键盘操作仍由开关负责。 */
.row--clickable { cursor: pointer; }
@media (hover: hover) {
  .row--clickable:hover {
    background: rgba(255, 215, 0, 0.045);
  }
}
.row--clickable:active {
  background: rgba(255, 255, 255, 0.06);
}
@media (prefers-reduced-motion: no-preference) {
  .row--clickable { transition: background-color var(--t-fast) ease-out; }
}
.row--bare { padding: 12px 0; }
.row__main { display: flex; flex-direction: column; gap: 4px; flex: 1 1 0; min-width: 0; overflow-wrap: anywhere; }
.row__title { font-size: 13.5px; font-weight: 500; line-height: 1.4; color: var(--text); }
.row__desc { font-size: 12px; line-height: 1.5; color: var(--text-2); text-wrap: pretty; }
.row__tail { display: flex; align-items: center; gap: 10px; flex: 0 0 auto; max-width: 100%; min-width: 0; }
.row__value { font-family: var(--font-mono); font-variant-numeric: tabular-nums; font-size: 11.5px; color: var(--text-2); min-width: 0; overflow-wrap: anywhere; }
/* 尺寸由 :size 决定，这里只管颜色；stroke 跟随 currentColor */
.row__chev { color: var(--text-3); stroke-width: 1.5; flex: 0 0 auto; }

/* 含分段控件等较宽操作区的行：中窄屏保底标题列宽度自动换行，手机窄屏（<=560px）上下堆叠铺满，防挤压成 0px 或横向溢出 */
.row--stack {
  flex-wrap: wrap;
  row-gap: 10px;
}
.row--stack .row__main {
  flex: 1 1 160px;
  min-width: min(160px, 100%);
}
@media (max-width: 560px) {
  .row--stack {
    flex-direction: column;
    align-items: stretch;
    gap: 10px;
  }
  .row--stack .row__main {
    flex: none;
    width: 100%;
    min-width: 0;
  }
  .row--stack .row__tail {
    width: 100%;
    flex: none;
    justify-content: flex-start;
  }
}
</style>
