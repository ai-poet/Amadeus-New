<script setup lang="ts">
import { ref } from 'vue';
import type { Emotion } from '@/app/services/websocket/types';
import type { ScenePlace, SceneTime, StageEngine } from '@/app/stage';
import { useStageEngine } from '@/app/composables/useStageEngine';

/**
 * 立绘挂载点。背景走普通 <img> 而不是 PixiJS 纹理 ——
 * 它是全屏静态图，没必要占显存。
 *
 * 引擎的整条生命周期（建 canvas / 建销毁引擎 / ResizeObserver / stageBus 接入 /
 * props → setter 的 watch）都在 useStageEngine 里，这里只做 props 接线。
 */
const props = withDefaults(
  defineProps<{
    /** TTS 音量包络，0~1。驱动口型 */
    level?: number;
    emotion?: Emotion;
    /** 同值情绪重发序号（如 sing 重申）：递增时重新 applyEmotion */
    emotionSeq?: number;
    place?: ScenePlace;
    time?: SceneTime;
    autoBlink?: boolean;
    breathing?: boolean;
    /** 关掉后口型不再跟 TTS 包络，保持闭嘴 */
    lipSync?: boolean;
    /**
     * 顶部安全区：顶部 HUD 高度与余量，人物包围盒顶边不得高于此线。
     * 默认 0，保持预览框与无 HUD 场景既有观感。
     */
    topInset?: number;
    /**
     * 脸部保护线：底部 UI（字幕/输入区）的高度。
     *
     * 人物底边贴屏幕底、UI 直接盖在躯干上，这个值只用来保证脸不被盖住 ——
     * **不再是**「脚底站在余量之上」。沉浸模式传 0。
     */
    bottomInset?: number;
    /** 是否允许在场景/昼夜/换肤切换时触发全局全屏转场（默认 false，仅主舞台 StageView 开启） */
    enableWindowTransitions?: boolean;
  }>(),
  {
    level: 0,
    emotion: 'neutral',
    emotionSeq: 0,
    place: 'lounge',
    time: 'night',
    autoBlink: true,
    breathing: true,
    lipSync: true,
    topInset: 0,
    bottomInset: 0,
    enableWindowTransitions: false,
  },
);

const emit = defineEmits<{ ready: [StageEngine]; error: [string]; sceneResult: [boolean] }>();

const stageEl = ref<HTMLDivElement | null>(null);
const bgEl = ref<HTMLImageElement | null>(null);
const bgLoopEl = ref<HTMLVideoElement | null>(null);

const {
  engine,
  status,
  errorText,
  bgLoopSrc,
  bgLoopVisible,
  onBgLoopError,
  onBgLoopPlay,
} = useStageEngine({
  stageEl,
  bgEl,
  bgLoopEl,
  props,
  allowSkinTransition: false,
  onSceneResult: (ok) => emit('sceneResult', ok),
  onReady: (eng) => emit('ready', eng),
  onError: (msg) => emit('error', msg),
});

defineExpose({ engine });
</script>

<template>
  <div ref="stageEl" class="stagec">
    <img ref="bgEl" class="stagec__bg" alt="" />
    <video
      v-if="bgLoopSrc"
      v-show="bgLoopVisible"
      ref="bgLoopEl"
      class="stagec__bgloop"
      :src="bgLoopSrc"
      autoplay
      loop
      muted
      playsinline
      preload="auto"
      aria-hidden="true"
      @play="onBgLoopPlay"
      @error="onBgLoopError"
    />
    <p v-if="status === 'error'" class="stagec__err">{{ errorText }}</p>
    <p v-else-if="status === 'loading'" class="stagec__loading">立绘加载中…</p>
  </div>
</template>

<style scoped>
.stagec {
  position: absolute;
  inset: 0;
  overflow: hidden;
}

.stagec__bg {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: cover;
  /* 新 Lab 风背景按 100% 亮度定稿（2026-12-30），0.5 会暗一档；抬到 0.88 保留一点压暗，舞台上下还有 .stage__veil 渐变护字幕 */
  opacity: 0.88;
}

.stagec__bgloop {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: cover;
  opacity: 0.88;
  pointer-events: none;
  z-index: 0;
}

.stagec__canvas {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
}

.stagec__err,
.stagec__loading {
  position: absolute;
  left: 20px;
  right: 20px;
  top: 42%;
  margin: 0;
  text-align: center;
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.12em;
  line-height: 1.8;
  color: var(--text-3);
}
.stagec__err { color: var(--crimson); }
</style>
