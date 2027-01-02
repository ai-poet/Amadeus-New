<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { resolveDeskProps } from '@/app/services/alpha8/assetMap';

/**
 * Alpha8 I 组书桌道具静物叠层（book / cup / lamp / keyboard）：
 * - 严格只在书桌场景（place === 'desk'）且提示/状态有效（如专注/夜间/工作提示）时按锚点显示；
 * - 非书桌、切景中或存在冲突（通话/弹窗遮挡）立即清空隐藏，不把上一景道具带入休息区；
 * - 全层 pointer-events: none；绝不切换衣装、绝不做角色动画、绝不暗示持物/打字等动作。
 */
const props = withDefaults(
  defineProps<{
    place: 'desk' | 'lounge';
    time: 'noon' | 'night';
    transitioning?: boolean;
    focusActive?: boolean;
    workHintActive?: boolean;
    hasConflict?: boolean;
  }>(),
  {
    transitioning: false,
    focusActive: false,
    workHintActive: false,
    hasConflict: false,
  },
);

const failedIds = ref<Record<string, boolean>>({});

const items = computed(() =>
  resolveDeskProps({
    place: props.place,
    time: props.time,
    transitioning: props.transitioning,
    focusActive: props.focusActive,
    workHintActive: props.workHintActive,
    hasConflict: props.hasConflict,
    assetAvailable: (p) => !failedIds.value[p],
  }),
);

watch(
  () => [props.place, props.time],
  () => {
    failedIds.value = {};
  },
);

function onImgError(path: string) {
  failedIds.value = { ...failedIds.value, [path]: true };
}
</script>

<template>
  <div
    v-if="items.length"
    class="a8-desk-props"
    aria-hidden="true"
    data-testid="alpha8-desk-props"
  >
    <img
      v-for="item in items"
      :key="item.id"
      :src="item.path"
      class="a8-desk-props__item"
      :data-prop-id="item.id"
      :style="{
        left: `${item.slotPercent.left}%`,
        bottom: `${item.slotPercent.bottom}%`,
        width: `${item.slotPercent.sizePx}px`,
        transform: `translate(${-item.anchorUV[0] * 100}%, ${(1 - item.anchorUV[1]) * 100}%)`,
      }"
      alt=""
      @error="onImgError(item.path)"
    />
  </div>
</template>

<style scoped>
.a8-desk-props {
  position: absolute;
  inset: 0;
  z-index: 1;
  pointer-events: none;
  user-select: none;
  overflow: hidden;
}
.a8-desk-props__item {
  position: absolute;
  height: auto;
  display: block;
  object-fit: contain;
  pointer-events: none;
  opacity: 0.92;
}
</style>
