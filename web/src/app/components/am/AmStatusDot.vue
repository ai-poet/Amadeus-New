<script setup lang="ts">
withDefaults(defineProps<{ tone?: 'gold' | 'teal' | 'off' }>(), { tone: 'teal' });
</script>

<template><span class="dot" :class="`dot--${tone}`" /></template>

<style scoped>
.dot { width: 6px; height: 6px; border-radius: 50%; flex: 0 0 auto; display: block; }
.dot--gold { background: var(--gold); box-shadow: var(--glow-dot); }
.dot--teal { background: var(--teal); box-shadow: var(--glow-dot-teal); }
.dot--off { background: var(--text-3); }
</style>
