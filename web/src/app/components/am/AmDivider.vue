<script setup lang="ts">
defineProps<{ text?: string }>();
</script>

<template>
  <div v-if="text" class="wrap"><i class="line" /><span class="txt">{{ text }}</span><i class="line" /></div>
  <i v-else class="line" />
</template>

<style scoped>
.line { display: block; height: 1px; background: var(--line); flex: 1; }
.wrap { display: flex; align-items: center; gap: 12px; }
.txt {
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.2em;
  color: var(--text-3);
}
</style>
