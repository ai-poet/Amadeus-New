<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import {
  GAME_SCORE_SAFE_ZONE,
  resolveGameControlAsset,
  type GameUiPhase,
} from '@/app/services/alpha8/assetMap';

/**
 * Alpha8 F 组通用玩法控件条（开始 / 暂停 / 继续 / 重试 / 计分底 / 结算章）：
 * - 暂停与继续互斥，均配明确中文文案防误会为快进；
 * - 计分底数字严格约束在安全区 (36, 82, 120, 44)（相对 192×192 整画布百分比）；
 * - 结算章仅作中性结算装饰，不预设输赢；
 * - 任一图片缺失或加载失败立即回退为清晰纯文字控件/计分栏。
 */
const props = withDefaults(
  defineProps<{
    phase: GameUiPhase;
    scoreText?: string;
    startLabel?: string;
    pauseLabel?: string;
    resumeLabel?: string;
    retryLabel?: string;
    disabled?: boolean;
    showStart?: boolean;
    showPauseResume?: boolean;
    showRetry?: boolean;
  }>(),
  {
    scoreText: '',
    startLabel: '开始',
    pauseLabel: '暂停',
    resumeLabel: '继续',
    retryLabel: '重试',
    disabled: false,
    showStart: false,
    showPauseResume: false,
    showRetry: false,
  },
);

const emit = defineEmits<{
  start: [];
  pause: [];
  resume: [];
  retry: [];
}>();

const broken = ref<Record<string, boolean>>({});

function markBroken(id: string) {
  broken.value = { ...broken.value, [id]: true };
}

watch(
  () => props.phase,
  () => {
    // 阶段切换不影响已确认坏图状态，仅在重挂时重置
  },
);

const isAvailable = (id: string) => () => !broken.value[id];

const startCtrl = computed(() =>
  resolveGameControlAsset('start', props.phase, { iconAvailable: isAvailable('start') }),
);
const pauseCtrl = computed(() =>
  resolveGameControlAsset('pause', props.phase, { iconAvailable: isAvailable('pause') }),
);
const resumeCtrl = computed(() =>
  resolveGameControlAsset('resume', props.phase, { iconAvailable: isAvailable('resume') }),
);
const retryCtrl = computed(() =>
  resolveGameControlAsset('retry', props.phase, { canRetry: true, iconAvailable: isAvailable('retry') }),
);
const scoreCtrl = computed(() =>
  resolveGameControlAsset('score', props.phase, {
    scoreValid: Boolean(props.scoreText.trim()),
    iconAvailable: isAvailable('score'),
  }),
);
const resultCtrl = computed(() =>
  resolveGameControlAsset('result', props.phase, { iconAvailable: isAvailable('result') }),
);

const scoreZoneStyle = {
  left: GAME_SCORE_SAFE_ZONE.leftPct,
  top: GAME_SCORE_SAFE_ZONE.topPct,
  width: GAME_SCORE_SAFE_ZONE.widthPct,
  height: GAME_SCORE_SAFE_ZONE.heightPct,
};
</script>

<template>
  <div class="a8-game-bar" data-testid="alpha8-game-controls" :data-phase="phase">
    <!-- 计分底：安全区 (36, 82, 120, 44) -->
    <div
      v-if="scoreCtrl.visible && scoreText"
      class="a8-score"
      :class="{ 'a8-score--fallback': !scoreCtrl.assetPath }"
      data-testid="alpha8-game-score"
    >
      <img
        v-if="scoreCtrl.assetPath"
        :src="scoreCtrl.assetPath"
        class="a8-score__bg"
        width="96"
        height="96"
        alt=""
        aria-hidden="true"
        @error="markBroken('score')"
      />
      <span
        class="a8-score__value num"
        :style="scoreCtrl.assetPath ? scoreZoneStyle : undefined"
        data-testid="alpha8-game-score-value"
      >
        {{ scoreText }}
      </span>
    </div>

    <!-- 中性结算章（不预判输赢） -->
    <div
      v-if="resultCtrl.visible && resultCtrl.assetPath"
      class="a8-result-seal"
      aria-hidden="true"
      data-testid="alpha8-game-result-seal"
    >
      <img
        :src="resultCtrl.assetPath"
        width="56"
        height="56"
        alt=""
        @error="markBroken('result')"
      />
    </div>

    <div class="a8-game-bar__actions">
      <button
        v-if="showStart && startCtrl.visible"
        type="button"
        class="a8-game-btn"
        :disabled="disabled"
        data-testid="alpha8-game-start-btn"
        @click="emit('start')"
      >
        <img
          v-if="startCtrl.assetPath"
          :src="startCtrl.assetPath"
          width="24"
          height="24"
          alt=""
          aria-hidden="true"
          @error="markBroken('start')"
        />
        <span>{{ startLabel }}</span>
      </button>

      <button
        v-if="showPauseResume && pauseCtrl.visible"
        type="button"
        class="a8-game-btn"
        :disabled="disabled"
        data-testid="alpha8-game-pause-btn"
        @click="emit('pause')"
      >
        <img
          v-if="pauseCtrl.assetPath"
          :src="pauseCtrl.assetPath"
          width="24"
          height="24"
          alt=""
          aria-hidden="true"
          @error="markBroken('pause')"
        />
        <span>{{ pauseLabel }}</span>
      </button>

      <button
        v-if="showPauseResume && resumeCtrl.visible"
        type="button"
        class="a8-game-btn"
        :disabled="disabled"
        data-testid="alpha8-game-resume-btn"
        @click="emit('resume')"
      >
        <img
          v-if="resumeCtrl.assetPath"
          :src="resumeCtrl.assetPath"
          width="24"
          height="24"
          alt=""
          aria-hidden="true"
          @error="markBroken('resume')"
        />
        <span>{{ resumeLabel }}</span>
      </button>

      <button
        v-if="showRetry && retryCtrl.visible"
        type="button"
        class="a8-game-btn"
        :disabled="disabled"
        data-testid="alpha8-game-retry-btn"
        @click="emit('retry')"
      >
        <img
          v-if="retryCtrl.assetPath"
          :src="retryCtrl.assetPath"
          width="24"
          height="24"
          alt=""
          aria-hidden="true"
          @error="markBroken('retry')"
        />
        <span>{{ retryLabel }}</span>
      </button>
    </div>
  </div>
</template>

<style scoped>
.a8-game-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
}
.a8-score {
  position: relative;
  width: 96px;
  height: 96px;
  flex: none;
}
.a8-score--fallback {
  width: auto;
  height: auto;
  padding: 6px 12px;
  border: 1px solid var(--line-gold, rgba(255, 215, 0, 0.35));
  border-radius: 10px;
  background: rgba(18, 15, 26, 0.86);
}
.a8-score__bg {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: contain;
  pointer-events: none;
}
.a8-score:not(.a8-score--fallback) .a8-score__value {
  position: absolute;
  display: flex;
  align-items: center;
  justify-content: center;
  color: #3c2534;
  font-size: 13px;
  font-weight: 700;
  line-height: 1;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.a8-score--fallback .a8-score__value {
  color: var(--gold, #ffd700);
  font-size: 13px;
  font-weight: 600;
}
.a8-result-seal {
  flex: none;
  width: 56px;
  height: 56px;
  pointer-events: none;
}
.a8-result-seal img {
  width: 100%;
  height: 100%;
  object-fit: contain;
}
.a8-game-bar__actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.a8-game-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  min-height: 44px;
  min-width: 44px;
  padding: 6px 12px;
  border: 1px solid var(--line-gold, rgba(255, 215, 0, 0.4));
  border-radius: 10px;
  background: rgba(18, 15, 26, 0.9);
  color: var(--gold, #ffd700);
  font-size: 13px;
  cursor: pointer;
}
.a8-game-btn:disabled {
  opacity: 0.6;
  cursor: default;
}
.a8-game-btn img {
  display: block;
  object-fit: contain;
}
</style>
