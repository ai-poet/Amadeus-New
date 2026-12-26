<script setup lang="ts">
/** 设计稿里出现 40+ 次的最高频组件。语义色不是配色：青绿只表在线/成功，绯红只表危险。 */
withDefaults(
  defineProps<{ tone?: 'neutral' | 'success' | 'gold' | 'solid' | 'amber' | 'danger' | 'disabled' }>(),
  { tone: 'neutral' },
);
</script>

<template>
  <span class="badge" :class="`badge--${tone}`"><slot /></span>
</template>

<style scoped>
.badge {
  display: inline-flex;
  align-items: center;
  padding: 2px 6px;
  border-radius: var(--r-badge);
  border: 1px solid var(--line);
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.12em;
  text-transform: uppercase;
  color: var(--text-2);
  white-space: nowrap;
}
.badge--success { color: var(--teal); border-color: rgba(3, 213, 183, 0.4); }
.badge--gold { color: var(--gold); border-color: rgba(255, 215, 0, 0.45); }
.badge--solid { color: var(--bg-bar); background: var(--gold); border-color: var(--gold); padding: 3px 8px; }
.badge--amber { color: var(--amber); border-color: rgba(255, 196, 18, 0.4); }
.badge--danger { color: var(--crimson); border-color: rgba(220, 20, 60, 0.45); }
.badge--disabled { color: var(--text-3); border-color: var(--line); }
</style>
