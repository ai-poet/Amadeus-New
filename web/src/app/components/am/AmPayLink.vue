<script setup lang="ts">
import { onMounted, ref } from 'vue';

defineProps<{
  url: string;
}>();

// 用户可能在长列表底部下单，聚焦新链接使它进入视口，不代替用户点击。
const anchor = ref<HTMLAnchorElement | null>(null);
onMounted(() => anchor.value?.focus());
</script>

<template>
  <div class="pay-link">
    <p class="pay-link__tip">支付完成后，请回到这里确认结果。</p>
    <a ref="anchor" class="pay-link__anchor" :href="url" target="_blank" rel="noopener noreferrer">
      点击前往支付页面
    </a>
  </div>
</template>

<style scoped>
.pay-link {
  display: grid;
  gap: 8px;
  margin: 12px 0 0;
  padding: 12px 14px;
  border: 1px solid var(--line-gold);
  border-radius: 12px;
  background: var(--surface-card);
}

.pay-link__tip {
  margin: 0;
  font-size: 12px;
  color: var(--text-2);
}

.pay-link__anchor {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-height: 44px;
  border-radius: 999px;
  background: var(--grad-cta);
  box-shadow: var(--glow-btn);
  color: var(--bg-bar);
  font-size: 14px;
  font-weight: 700;
  text-decoration: none;
}
</style>
