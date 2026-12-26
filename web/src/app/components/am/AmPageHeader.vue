<script setup lang="ts">
defineProps<{ title: string; eyebrow?: string }>();
</script>

<template>
  <header class="head">
    <div class="head__main">
      <p v-if="eyebrow" class="head__eyebrow">{{ eyebrow }}</p>
      <h1 class="head__title">{{ title }}</h1>
    </div>
    <div class="head__action"><slot name="action" /></div>
  </header>
</template>

<style scoped>
.head {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: 16px;
  margin-bottom: 24px;
}
.head__main { min-width: 0; }
.head__eyebrow {
  margin: 0 0 6px;
  font-family: var(--font-mono);
  font-size: 10.5px;
  font-weight: 500;
  line-height: 1.3;
  letter-spacing: var(--ls-section);
  text-transform: uppercase;
  color: var(--gold-dim);
}
.head__title {
  margin: 0;
  font-size: 22px;
  font-weight: 600;
  line-height: 1.25;
  letter-spacing: -0.01em;
  color: var(--text-hi);
  text-wrap: balance;
}
.head__action {
  flex: 0 0 auto;
  font-family: var(--font-mono);
  font-size: 11px;
  letter-spacing: var(--ls-hud);
  color: var(--gold);
}
</style>
