<script setup lang="ts">
import { ref, watch } from 'vue';
import type { Alpha8StateDisplay } from '@/app/services/alpha8/assetMap';

/**
 * Alpha8 D / E / H 通用状态贴纸徽章：
 * - 图标与准确中文文字同行展示，提供读屏标签，不靠颜色/图片单独传意；
 * - 图片缺失或加载失败时自动撤图，仅保留清晰文字；
 * - 不可替代系统采集指示、授权弹窗或停止控件。
 */
const props = withDefaults(
  defineProps<{
    state: Alpha8StateDisplay | null;
    iconSize?: number;
  }>(),
  { iconSize: 22 },
);

const imgFailed = ref(false);

watch(
  () => props.state?.assetPath,
  () => {
    imgFailed.value = false;
  },
);
</script>

<template>
  <span
    v-if="state && state.visible && state.text"
    class="a8-state"
    :class="[`a8-state--${state.tone}`, { 'a8-state--text-only': !state.assetPath || imgFailed }]"
    role="status"
    :aria-label="state.ariaLabel || state.text"
    data-testid="alpha8-state-badge"
    :data-asset-id="state.assetId || 'text-only'"
  >
    <img
      v-if="state.assetPath && !imgFailed"
      :src="state.assetPath"
      class="a8-state__icon"
      :width="iconSize"
      :height="iconSize"
      alt=""
      aria-hidden="true"
      data-testid="alpha8-state-icon"
      @error="imgFailed = true"
    />
    <span class="a8-state__text" data-testid="alpha8-state-text">{{ state.text }}</span>
  </span>
</template>

<style scoped>
.a8-state {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 3px 9px 3px 6px;
  border-radius: 999px;
  border: 1px solid var(--line, rgba(255, 255, 255, 0.16));
  background: rgba(18, 15, 26, 0.88);
  color: var(--text-hi, #f6f0e2);
  font-size: 12px;
  line-height: 1.35;
}
.a8-state--text-only {
  padding-left: 9px;
}
.a8-state--gold {
  border-color: rgba(255, 189, 73, 0.55);
  color: #ffde9e;
}
.a8-state--success {
  border-color: rgba(114, 214, 153, 0.5);
  color: #c2f4d5;
}
.a8-state--amber {
  border-color: rgba(255, 189, 73, 0.65);
  color: #ffd58b;
}
.a8-state--danger {
  border-color: rgba(255, 102, 96, 0.6);
  color: #ffb8b5;
}
.a8-state__icon {
  flex: none;
  display: block;
  object-fit: contain;
}
.a8-state__text {
  overflow-wrap: anywhere;
}
</style>
