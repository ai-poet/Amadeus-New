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
  gap: 12px;
  margin-bottom: 20px;
}
.head__eyebrow {
  margin: 0 0 6px;
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: var(--ls-section);
  text-transform: uppercase;
  color: var(--gold-dim);
}
.head__title { margin: 0; font-size: 20px; font-weight: 500; color: var(--text); }
.head__action {
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: var(--ls-hud);
  color: var(--gold);
}
</style>
