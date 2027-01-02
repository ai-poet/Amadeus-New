<script setup lang="ts">
import { computed, ref } from 'vue';
import {
  ALPHA8_FRAME_TALL,
  resolvePhoneFrameVariant,
  resolveWidgetBackdrop,
} from '@/app/services/alpha8/assetMap';

/**
 * Alpha8 B / C 组桌面小组件底板预览（2×2 小方、4×2 中横）与可选长屏框策略展示：
 * - 保留现有 phone_frame.png / phone_frame_chat.png 作为默认红框；
 * - widget-small / widget-medium 按原画布等比 contain 渲染，禁九切、不横拉机身；
 * - 锁屏模式自动隐藏私人原话与进度，缺图回退系统底色文字；
 * - 真机安全区/明暗底/系统大字排版需宿主实测，本组件只做配置预览。
 */
const props = withDefaults(
  defineProps<{
    phrase: string;
    progressRatio?: number | null;
    lockScreen?: boolean;
    preferTallFrame?: boolean;
  }>(),
  {
    progressRatio: null,
    lockScreen: false,
    preferTallFrame: false,
  },
);

const showTall = ref(props.preferTallFrame);
const smallBroken = ref(false);
const mediumBroken = ref(false);
const tallBroken = ref(false);

const smallWidget = computed(() =>
  resolveWidgetBackdrop({
    size: 'small',
    phrase: props.phrase,
    lockScreen: props.lockScreen,
    progressRatio: props.progressRatio,
    assetAvailable: () => !smallBroken.value,
  }),
);

const mediumWidget = computed(() =>
  resolveWidgetBackdrop({
    size: 'medium',
    phrase: props.phrase,
    lockScreen: props.lockScreen,
    progressRatio: props.progressRatio,
    assetAvailable: () => !mediumBroken.value,
  }),
);

const frameSelection = computed(() =>
  resolvePhoneFrameVariant({
    viewportWidth: 1080,
    viewportHeight: 2340,
    preferTallEdgeToEdge: showTall.value,
    assetAvailable: () => !tallBroken.value,
  }),
);
</script>

<template>
  <div class="a8-widget-preview" data-testid="alpha8-widget-preview">
    <div class="a8-widget-row">
      <!-- 2x2 小方底板 -->
      <div
        class="a8-w a8-w--small"
        :class="{ 'a8-w--fallback': smallWidget.textOnlyFallback }"
        data-testid="alpha8-widget-small"
      >
        <img
          v-if="smallWidget.assetPath"
          :src="smallWidget.assetPath"
          class="a8-w__bg"
          alt=""
          aria-hidden="true"
          @error="smallBroken = true"
        />
        <span class="a8-w__phrase a8-w__phrase--small">{{ smallWidget.phrase }}</span>
        <span
          v-if="smallWidget.showProgress"
          class="a8-w__progress a8-w__progress--small"
          aria-hidden="true"
        >
          <i :style="{ width: `${Math.round(smallWidget.progressRatio * 100)}%` }" />
        </span>
      </div>

      <!-- 4x2 中横底板 -->
      <div
        class="a8-w a8-w--medium"
        :class="{ 'a8-w--fallback': mediumWidget.textOnlyFallback }"
        data-testid="alpha8-widget-medium"
      >
        <img
          v-if="mediumWidget.assetPath"
          :src="mediumWidget.assetPath"
          class="a8-w__bg"
          alt=""
          aria-hidden="true"
          @error="mediumBroken = true"
        />
        <span class="a8-w__phrase a8-w__phrase--medium">{{ mediumWidget.phrase }}</span>
        <span
          v-if="mediumWidget.showProgress"
          class="a8-w__progress a8-w__progress--medium"
          aria-hidden="true"
        >
          <i :style="{ width: `${Math.round(mediumWidget.progressRatio * 100)}%` }" />
        </span>
      </div>
    </div>

    <button type="button" class="frame-preview-toggle" :aria-pressed="showTall" @click="showTall = !showTall">
      {{ showTall ? '收起长屏预览' : '预览长屏外框' }}
    </button>
    <img v-if="showTall && frameSelection.variant === 'frame-tall' && frameSelection.assetPath"
      :src="frameSelection.assetPath" :width="ALPHA8_FRAME_TALL.width" :height="ALPHA8_FRAME_TALL.height"
      class="frame-preview" alt="长屏红色外框预览" @error="tallBroken = true" />
    <p class="a8-widget-note" data-testid="alpha8-frame-policy">
      <span v-if="showTall && tallBroken">预览图暂不可用。</span>
      默认沿用常规红手机框（phone_frame.png / phone_frame_chat.png）。预览不会更改设备外框。
    </p>
  </div>
</template>

<style scoped>
.frame-preview-toggle { min-height: 44px; color: var(--gold); align-self: flex-start; }
.frame-preview { width: 112px; height: auto; object-fit: contain; }
.a8-widget-preview {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 8px 0 10px;
}
.a8-widget-row {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  align-items: stretch;
}
.a8-w {
  position: relative;
  overflow: hidden;
  border-radius: 14px;
  background: rgba(255, 249, 235, 0.08);
  color: #402637;
}
.a8-w--small {
  width: 112px;
  aspect-ratio: 1 / 1;
}
.a8-w--medium {
  width: 224px;
  aspect-ratio: 2 / 1;
}
.a8-w--fallback {
  border: 1px solid var(--line, rgba(255, 255, 255, 0.18));
  background: rgba(18, 15, 26, 0.9);
  color: var(--text-hi, #f6f0e2);
}
.a8-w__bg {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: contain;
  pointer-events: none;
}
.a8-w__phrase {
  position: absolute;
  z-index: 1;
  font-size: 11px;
  font-weight: 700;
  line-height: 1.25;
  overflow: hidden;
  text-overflow: ellipsis;
}
.a8-w__phrase--small {
  left: 10.15%;
  top: 61.33%;
  width: 79.69%;
  height: 20.31%;
  text-align: center;
  white-space: nowrap;
}
.a8-w__phrase--medium {
  left: 48.63%;
  top: 21.09%;
  width: 45.31%;
  height: 44.92%;
  text-align: left;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
}
.a8-w__progress {
  position: absolute;
  z-index: 1;
  border-radius: 999px;
  background: #f0d6c7;
  overflow: hidden;
}
.a8-w__progress i {
  display: block;
  height: 100%;
  background: #b33144;
}
.a8-w__progress--small {
  left: 13.28%;
  top: 84.38%;
  width: 73.44%;
  height: 4.69%;
}
.a8-w__progress--medium {
  left: 48.63%;
  top: 70.7%;
  width: 45.31%;
  height: 6.25%;
}
.a8-widget-note {
  margin: 0;
  font-size: 11px;
  line-height: 1.5;
  color: var(--text-3, #9e96ad);
}
</style>
