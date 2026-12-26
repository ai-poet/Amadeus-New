<script setup lang="ts">
import { ref } from 'vue';
import SingingOverlay from '@/app/components/stage/SingingOverlay.vue';
import StageCanvas from '@/app/components/stage/StageCanvas.vue';
import { EMOTIONS, type Emotion } from '@/app/services/websocket/types';
import { closedEyesEnabled, isSingingEmotion, MOTION_ACTIONS, type MotionAction, type ScenePlace, type SceneTime, type StageEngine } from '@/app/stage';

/**
 * 立绘实验室（dev 构建限定）。
 *
 * 用来在没有真实 TTS 音频的情况下验证引擎：手动推口型电平、逐个试 21 种 emotion
 * 与 22 个 motion、切昼夜场景。也是排查素材缺件的地方。
 */
const emotion = ref<Emotion>('neutral');
const place = ref<ScenePlace>('lounge');
const time = ref<SceneTime>('night');
const level = ref(0);
const autoBlink = ref(true);
const breathing = ref(true);
const log = ref<string[]>([]);
const ready = ref(false);

let engine: StageEngine | null = null;
let speakTimer: ReturnType<typeof setInterval> | null = null;

function onReady(e: StageEngine) {
  engine = e;
  ready.value = true;
  push('引擎就绪');
}

function push(s: string) {
  log.value.unshift(`${new Date().toLocaleTimeString('zh-CN', { hour12: false })} ${s}`);
  log.value = log.value.slice(0, 8);
}

async function motion(a: MotionAction) {
  const r = await engine?.playMotion(a);
  if (r) push(r);
}

/** 模拟一段说话：随机包络推口型，验证三态切换与滞回 */
function toggleSpeak() {
  if (speakTimer) {
    clearInterval(speakTimer);
    speakTimer = null;
    level.value = 0;
    push('停止模拟说话');
    return;
  }
  push('开始模拟说话（随机音量包络驱动口型）');
  speakTimer = setInterval(() => {
    level.value = Math.random() ** 1.6;
  }, 90);
}
</script>

<template>
  <div class="lab">
    <div class="lab__phone">
      <StageCanvas
        :level="level"
        :emotion="emotion"
        :place="place"
        :time="time"
        :auto-blink="closedEyesEnabled && autoBlink"
        :breathing="breathing"
        @ready="onReady"
        @error="push(`错误: ${$event}`)"
      />
      <SingingOverlay :active="isSingingEmotion(emotion)" :level="level" />
      <div class="lab__meter"><i :style="{ transform: `scaleX(${level})` }" /></div>
    </div>

    <div class="lab__panel">
      <p class="lab__title">立绘实验室<span :class="ready ? 'lab__ok' : 'lab__wait'">{{ ready ? 'READY' : 'LOADING' }}</span></p>

      <p class="lab__label">场景</p>
      <div class="lab__row">
        <button v-for="p in (['desk','lounge'] as const)" :key="p" :class="{ on: place === p }" @click="place = p">{{ p }}</button>
      </div>
      <div class="lab__row">
        <button v-for="t in (['noon','night'] as const)" :key="t" :class="{ on: time === t }" @click="time = t">{{ t }}</button>
      </div>

      <p class="lab__label">口型与循环</p>
      <div class="lab__row">
        <button :class="{ on: !!speakTimer }" @click="toggleSpeak">模拟说话</button>
        <button
          :class="{ on: closedEyesEnabled && autoBlink }"
          :disabled="!closedEyesEnabled"
          :title="closedEyesEnabled ? '自动眨眼' : '闭眼素材重做中，眨眼暂时停用'"
          @click="closedEyesEnabled && (autoBlink = !autoBlink)"
        >
          {{ closedEyesEnabled ? '自动眨眼' : '自动眨眼（停用）' }}
        </button>
        <button :class="{ on: breathing }" @click="breathing = !breathing">呼吸</button>
      </div>
      <input v-model.number="level" class="lab__slider" type="range" min="0" max="1" step="0.01" />

      <p class="lab__label">llm.emotion（21 种，服务端下发）</p>
      <div class="lab__row lab__row--wrap">
        <button v-for="e in EMOTIONS" :key="e" :class="{ on: emotion === e }" @click="emotion = e">{{ e }}</button>
      </div>

      <p class="lab__label">self.stage.play_motion（22 个动作）</p>
      <div class="lab__row lab__row--wrap">
        <button v-for="a in MOTION_ACTIONS" :key="a" @click="motion(a)">{{ a }}</button>
      </div>

      <p class="lab__label">日志</p>
      <pre class="lab__log">{{ log.join('\n') }}</pre>
    </div>
  </div>
</template>

<style scoped>
.lab { height: 100%; display: flex; gap: 18px; padding: 18px; background: #0b0b0b; overflow: auto; }

.lab__phone {
  position: relative;
  width: 360px;
  height: 800px;
  flex: 0 0 auto;
  border: 1px solid var(--line);
  border-radius: 6px;
  overflow: hidden;
  background: var(--bg);
}

.lab__meter { position: absolute; left: 0; right: 0; bottom: 0; height: 3px; background: var(--line); }
.lab__meter i { display: block; height: 100%; background: var(--gold); transform-origin: left; transition: transform 0.06s linear; }

.lab__panel { flex: 1; min-width: 260px; max-width: 460px; }
.lab__title {
  margin: 0 0 14px;
  display: flex; align-items: center; justify-content: space-between;
  font-family: var(--font-mono); font-size: 12px; letter-spacing: 0.2em; color: var(--gold);
}
.lab__ok { color: var(--teal); font-size: 9px; }
.lab__wait { color: var(--text-3); font-size: 9px; }

.lab__label {
  margin: 16px 0 7px;
  font-family: var(--font-mono); font-size: 9px; letter-spacing: 0.24em;
  text-transform: uppercase; color: var(--gold-dim);
}

.lab__row { display: flex; gap: 6px; margin-bottom: 6px; }
.lab__row--wrap { flex-wrap: wrap; }
.lab__row button {
  padding: 5px 9px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  font-family: var(--font-mono); font-size: 10px; color: var(--text-2);
}
.lab__row button.on { border-color: var(--gold); color: var(--gold); background: rgba(255, 215, 0, 0.1); }
.lab__row button:disabled { opacity: 0.45; cursor: not-allowed; }

.lab__slider { width: 100%; accent-color: var(--gold); }

.lab__log {
  margin: 0;
  padding: 10px;
  min-height: 90px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: var(--surface);
  font-family: var(--font-mono); font-size: 10px; line-height: 1.8; color: var(--text-2);
  white-space: pre-wrap;
}
</style>
