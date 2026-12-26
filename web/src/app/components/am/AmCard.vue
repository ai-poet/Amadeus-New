<script setup lang="ts">
withDefaults(
  defineProps<{
    /** emphasis=金框高亮待办 · dimmed=失效降透明 · hint=虚线提示框 */
    variant?: 'base' | 'emphasis' | 'dimmed' | 'hint';
    /** 左侧色条，用于通知卡与日记卡 */
    accent?: 'gold' | 'amber' | null;
  }>(),
  { variant: 'base', accent: null },
);
</script>

<template>
  <div class="card" :class="[`card--${variant}`, { 'card--has-accent': accent }]">
    <span v-if="accent" class="card__bar" :class="`card__bar--${accent}`" aria-hidden="true" />
    <div class="card__body"><slot /></div>
  </div>
</template>

<style scoped>
.card {
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: var(--surface-card);
  overflow: hidden;
}
.card__body { padding: 14px; }
.card--has-accent { display: flex; }
.card--has-accent .card__body { flex: 1; min-width: 0; }
.card__bar { width: 3px; flex: 0 0 auto; }
.card__bar--gold { background: var(--gold); }
.card__bar--amber { background: var(--amber); }
/**
 * emphasis / hint 用 AI 生成的面板切图（amadeus_ui 管线）：
 * 做旧金属边框 + 铆钉角 / 虚线暗金框。border-image 九宫格拉伸，
 * 中段是干净暗底。原 CSS 描边保留为图片加载失败的兜底。
 */
.card--emphasis {
  /* 兜底描边保持 1px：border-image 生效时厚度由 / 16px 决定，与 border-width 无关；
     图挂了退回的是普通金细框，而不是一圈 6px 粗金边 */
  border-color: var(--gold);
  /* slice 64 保住金属框的双线细节与铆钉角，width 16px 让做旧质感可辨 */
  border-image: url('@/app/assets/ui/card-emphasis.webp') 64 fill / 16px stretch;
  box-shadow: var(--glow-card);
}
.card--dimmed { opacity: 0.45; }
.card--hint {
  /* 同上：兜底是 1px 虚线暗金框，切图厚度由 / 11px 决定 */
  border-style: dashed;
  border-color: var(--line-gold);
  border-image: url('@/app/assets/ui/card-hint.webp') 42 fill / 11px stretch;
  background: none;
}
.card--hint .card__body { padding: 13px; font-size: 12px; line-height: 1.8; color: var(--text-2); text-wrap: pretty; }
</style>
