<script setup lang="ts">
import { Camera, CameraOff, Mic, MicOff, PhoneOff, PictureInPicture2, SwitchCamera, X } from 'lucide-vue-next';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { quote, clearQuotes, takeAnswer, answerSequence, consumeOutgoingCall, accountGeneration } from '@/app/platform/quoteProjection';
import { useRoute, useRouter } from 'vue-router';
import { pointInside } from '@/app/platform/inputFocus';
import { getPrefs, onPrefsChange } from '@/app/platform/prefs';
import {
  getPipStatus,
  nsgoCall,
  onPipModeChanged,
  setCallPipState,
  syncStageState,
} from '@/app/platform/nsgo';
import { usePlatformCapabilities } from '@/app/platform/platformCapabilities';
import { createStageSyncBridge } from '@/app/platform/nsgoDesktopBridge';
import { useAmDeviceStore } from '@/app/stores/device';
import { AmStatusBar } from '@/app/components/am';
import ChatMarkdown from '@/app/components/chat/ChatMarkdown.vue';
import SingingOverlay from '@/app/components/stage/SingingOverlay.vue';
import StageCanvas from '@/app/components/stage/StageCanvas.vue';
import { useStageScene } from '@/app/composables/useStageScene';
import { useTypewriter } from '@/app/composables/useTypewriter';
import { onBackButton } from '@/app/platform/navigation';
import { backOrChat } from '@/app/router/backButton';
import { VideoCall } from '@/app/services/media/videoCall';
import { farewell, onFarewellSilence } from '@/app/services/call/farewell';
import { callAfterglow } from '@/app/services/call/callExperience';
import { wsManager } from '@/app/services/websocket';
import { isSingingEmotion, prefersReducedMotion, type StageEngine } from '@/app/stage';
import { stageBus } from '@/app/stage/bus';
import { useAmChatStore } from '@/app/stores/chat';
import { clampSelfcamPosition, type SelfcamPosition } from './selfcamPosition';
import { createStageVoicePresenceController } from './stageVoicePresence';

/**
 * 全屏实时通话屏。仅凭本次接听或主动拨号动作开麦。
 *
 * 曾经这一屏兼做「陪伴/沉浸模式」（route query mode=stay：藏起全部控制、
 * 只看她不开麦）。那套形态已整个移除 —— 入口藏在舞台屏一枚全屏图标后面，
 * 进去只有一张不能交互的立绘，与舞台屏本身重复。现在这里只有通话一种形态，
 * 控制区常驻，退出走挂断钮或系统返回。
 */
const router = useRouter();
const route = useRoute();
const generation = accountGeneration.value;
const chat = useAmChatStore();
const device = useAmDeviceStore();
const callStartedAt = ref<number | null>(null);
let leaving = false;
const answeredCall = ref(false);
const singing = computed(() => isSingingEmotion(chat.emotion));
const reducedMotion = prefersReducedMotion();

const videoOn = ref(false);
const videoStarting = ref(false);
const switchingCamera = ref(false);
const mirrorPreview = ref(true);
let cameraSession = 0;
const videoError = ref('');
const cameraLabel = computed(() => videoOn.value ? '关摄像头' : '开摄像头');
const previewEl = ref<HTMLVideoElement | null>(null);
const videoCall = new VideoCall({
  send: (message) => {
    // 不让摄像头消息进入 WS 的断线重发队列。
    if (wsManager.currentState === 'connected') wsManager.send(message);
  },
  onFirstFrame: () => {
    chat.greetOnCameraOpen();
  },
  onError: (message) => {
    stopCamera();
    videoError.value = message;
  },
});

const callEl = ref<HTMLElement | null>(null);
const hudEl = ref<HTMLElement | null>(null);
const actionsEl = ref<HTMLElement | null>(null);
const selfcamEl = ref<HTMLElement | null>(null);
const selfcamPosition = ref<SelfcamPosition | null>(null);
const drag = ref<{ id: number; offsetX: number; offsetY: number } | null>(null);
let moved = false;
let resizeObserver: ResizeObserver | undefined;

function positionSelfcam(position = moved ? selfcamPosition.value : null) {
  const root = callEl.value;
  const hud = hudEl.value;
  const actions = actionsEl.value;
  const cam = selfcamEl.value;
  if (!root || !hud || !actions || !cam) return;
  selfcamPosition.value = clampSelfcamPosition(position, cam.getBoundingClientRect(), {
    width: root.clientWidth,
    height: root.clientHeight,
    hudBottom: hud.offsetTop + hud.offsetHeight,
    actionsTop: actions.offsetTop,
  });
}

function startDrag(event: PointerEvent) {
  if (drag.value || event.button !== 0 || (event.target as Element).closest('button')) return;
  const cam = selfcamEl.value;
  if (!cam) return;
  const rect = cam.getBoundingClientRect();
  cam.setPointerCapture(event.pointerId);
  drag.value = { id: event.pointerId, offsetX: event.clientX - rect.left, offsetY: event.clientY - rect.top };
}

function moveDrag(event: PointerEvent) {
  if (drag.value?.id !== event.pointerId || !callEl.value) return;
  const root = callEl.value.getBoundingClientRect();
  moved = true;
  positionSelfcam({
    x: event.clientX - root.left - drag.value.offsetX,
    y: event.clientY - root.top - drag.value.offsetY,
  });
}

function endDrag(event?: PointerEvent) {
  if (!drag.value || (event && drag.value.id !== event.pointerId)) return;
  const { id } = drag.value;
  drag.value = null;
  if (selfcamEl.value?.hasPointerCapture(id)) selfcamEl.value.releasePointerCapture(id);
}

function stopCamera() {
  cameraSession++;
  endDrag();
  resizeObserver?.disconnect();
  resizeObserver = undefined;
  videoCall.stop();
  if (previewEl.value) previewEl.value.srcObject = null;
  switchingCamera.value = false;
  videoStarting.value = false;
  videoOn.value = false;
  videoError.value = '';
}

function updatePreview() {
  mirrorPreview.value = videoCall.currentFacingMode === 'user';
  if (previewEl.value) previewEl.value.srcObject = videoCall.stream;
}

async function switchCamera() {
  if (!videoOn.value || switchingCamera.value) return;
  const session = cameraSession;
  switchingCamera.value = true;
  videoError.value = '';
  try {
    await videoCall.switchCamera();
    if (session === cameraSession) updatePreview();
  } catch (error) {
    if (session === cameraSession) {
      videoError.value = error instanceof Error ? error.message : '切换摄像头失败，请重试。';
    }
  } finally {
    if (session === cameraSession) switchingCamera.value = false;
  }
}

async function toggleCamera() {
  if (videoStarting.value) return;
  if (videoOn.value) return stopCamera();
  videoError.value = '';
  if (!chat.isConnected) {
    videoError.value = '实时通话未连接，暂时无法开启摄像头。';
    return;
  }
  const session = cameraSession;
  videoStarting.value = true;
  try {
    await videoCall.start();
    if (session !== cameraSession || !videoCall.active) return;
    videoOn.value = true;
    await nextTick();
    if (session !== cameraSession) return;
    updatePreview();
    positionSelfcam();
    resizeObserver = new ResizeObserver(() => positionSelfcam());
    for (const el of [callEl.value, hudEl.value, actionsEl.value, selfcamEl.value]) {
      if (el) resizeObserver.observe(el);
    }
  } catch (error) {
    if (session !== cameraSession) return;
    stopCamera();
    videoError.value = error instanceof Error ? error.message : '摄像头启动失败，请重试。';
  } finally {
    if (session === cameraSession) videoStarting.value = false;
  }
}

watch(() => chat.isConnected, (connected) => {
  if (!connected && (videoOn.value || videoStarting.value)) {
    stopCamera();
    videoError.value = '连接已断开，重连后请重新开启摄像头。';
  }
}, { flush: 'sync' });

/** 字幕条显示她最近一句话（与舞台屏 StageView 同一条字幕条：贴底通栏 + 顶部金线 + 金描边），
 *  设置页的 showSubtitles 开关同样生效 */
const showSubtitles = ref(getPrefs().showSubtitles);

watch(
  () => device.activeAgentId || chat.agentId,
  (id) => {
    if (!id) return;
    chat.hydrate(id);
    if (!chat.hasVisibleAssistant || chat.historySyncedAgentId !== id) {
      void chat.syncCloudHistory(id);
    }
  },
  { immediate: true },
);

const fullSubtitle = computed(() => (generation === accountGeneration.value && showSubtitles.value ? (chat.lastAssistant?.text ?? '') : ''));
/** 逐字上屏，理由同舞台屏字幕条：服务端按句下发，整句蹦出会一跳一跳；已完成历史直接全量显示 */
const say = useTypewriter(() => fullSubtitle.value, {
  enabled: () => !reducedMotion,
  instant: () => Boolean(chat.lastAssistant && !chat.lastAssistant.pending),
});
/** 等回复期间只闪光标（对齐舞台屏 waitingCaret），不留上一轮旧答案 */
const waitingCaret = computed(() => showSubtitles.value && chat.awaitingReply);

const bars = ref<number[]>(Array.from({ length: 15 }, () => 0.2));
let raf = 0;

const scene = useStageScene();
const caps = usePlatformCapabilities();
const display = ref({ ...stageBus.display });
const inPip = ref(false);
const pipSupported = ref(caps.value.mobilePip);
let offDisplay: (() => void) | null = null;
let offPrefs: (() => void) | null = null;
let offPip: (() => void) | null = null;

// D7 + Phase 4: 通话屏引擎就绪、clip 同步桌宠与倾听/思考体态控制器
let stageEngine: StageEngine | null = null;
let offEngineClip: (() => void) | null = null;
const stageSync = createStageSyncBridge(70);

const voicePresence = createStageVoicePresenceController({
  getEngine: () => stageBus.engine ?? stageEngine,
  isRecording: () => chat.recording,
  isMuted: () => chat.muted,
  isSpeaking: () => chat.speaking,
  isAwaitingReply: () => chat.awaitingReply,
  getEmotion: () => chat.emotion,
});

function onEngineReady(eng: StageEngine) {
  stageEngine = eng;
  offEngineClip?.();
  offEngineClip = eng.onClipChange((clipId, reason) => {
    if (reason === 'start' && clipId) {
      stageSync.pushImmediate({ clip: clipId });
    } else if (clipId === null) {
      stageSync.pushImmediate({ clip: 'none' });
    }
  });
  voicePresence.onEngineReady();
}

watch(
  [() => chat.recording, () => chat.muted, () => chat.speaking, () => chat.awaitingReply, () => chat.emotion],
  () => {
    voicePresence.sync();
  },
);

/** 波形跟随真实电平，而不是空转动画 */
function tick() {
  const l = chat.level;
  bars.value = bars.value.map((v, i) => {
    const target = l * (0.45 + 0.55 * Math.abs(Math.sin(i * 1.7 + performance.now() / 180)));
    return v + (target - v) * 0.35;
  });
  raf = requestAnimationFrame(tick);
}

function setCallKeepAwake(on: boolean) {
  if (caps.value.inNsgo) void nsgoCall('keepAwake', { on }).catch(() => {});
  if (caps.value.inNsgo) syncStageState({ inCall: on });
  if (caps.value.mobilePip) {
    // 挂断仅结束通话态（inCall: false），绝不覆盖用户的 callPip 偏好开关（C6）。
    void setCallPipState(
      on ? { inCall: true, enabled: getPrefs().callPip } : { inCall: false },
    ).catch(() => {});
  }
}

function enterCallPip() {
  if (!caps.value.mobilePip || !pipSupported.value) return;
  // 手动点击进画中画只传 enter: true，不篡改自动画中画偏好。
  void setCallPipState({ inCall: true, enter: true }).catch(() => {});
}

onMounted(() => {
  onFarewellSilence.value = endQuietCall;
  setCallKeepAwake(true);
  if (caps.value.mobilePip) {
    void getPipStatus()
      .then((st) => {
        pipSupported.value = Boolean(st?.supported);
        inPip.value = Boolean(st?.active);
      })
      .catch(() => {});
    offPip = onPipModeChanged((active) => {
      inPip.value = active;
    });
  }
  raf = requestAnimationFrame(tick);
  offDisplay = stageBus.onDisplayChange((p) => { display.value = { ...p }; });
  offPrefs = onPrefsChange((p) => {
    showSubtitles.value = p.showSubtitles;
    if (caps.value.mobilePip) {
      void setCallPipState({ inCall: true, enabled: p.callPip }).catch(() => {});
    }
  });
  if (route.query.from === undefined && consumeOutgoingCall()) void chat.startRealtimeCall();
  else if (!enterAnsweredCall()) void chat.ensureSession().catch(() => {});
  // Native answer and navigation can arrive in either order.
  watch([answerSequence, () => route.query.from], enterAnsweredCall);
});

function enterAnsweredCall() {
  if (route.name !== 'voice' || route.query.from !== 'call' || generation !== accountGeneration.value) return false;
  const current = takeAnswer();
  if (!current) return false;
  answeredCall.value = true;
  void chat.startRealtimeCall(current);
  return true;
}

watch(accountGeneration, stopCamera, { flush: 'sync' });
watch(() => chat.voiceInterrupted, interrupted => {
  if (interrupted) stopCamera();
}, { flush: 'sync' });

const offBack = onBackButton(() => {
  hangup();
  return true;
});

onBeforeUnmount(() => {
  leaving = true;
  if (onFarewellSilence.value === endQuietCall) onFarewellSilence.value = null;
  farewell.cancel();
  if (generation === accountGeneration.value && quote.value?.kind === 'subtitle') clearQuotes();
  setCallKeepAwake(false);
  offBack();
  stopCamera();
  cancelAnimationFrame(raf);
  offDisplay?.();
  offPrefs?.();
  offPip?.();
  offPip = null;
  offEngineClip?.();
  offEngineClip = null;
  voicePresence.dispose();
  // 离屏统一收麦（含仍在握手/授权途中的开麦请求），别把「在听」带回舞台屏
  if (chat.realtimeCall || chat.recording) {
    void chat.stopRealtimeCall({ abort: true });
    showCallSummary();
  }
});

const connectionText = computed(() => {
  switch (chat.connection) {
    case 'connected': return '已连接';
    case 'connecting': return '连接中';
    case 'handshaking': return '握手中';
    case 'reconnecting': return '重连中';
    case 'failed': return '已断开';
    default: return '未连接';
  }
});

const statusText = computed(() => {
  if (!chat.isConnected) {
    if (chat.connection === 'connecting' || chat.connection === 'handshaking') return '正在接通…';
    if (chat.connection === 'reconnecting') return '网络重连中…';
    if (chat.connection === 'failed') return '连接已断开';
    return '未连接';
  }
  if (chat.speaking) return '她正在说';
  if (chat.awaitingReply) return '她在想怎么回你';
  if (chat.voiceInterrupted && !chat.recording) return '点按恢复语音';
  if (chat.muted) return '已静音';
  if (farewell.seconds.value) return `还想聊就说话，静默 ${farewell.seconds.value} 秒后挂断`;
  if (chat.recording) return '正在听你说';
  return chat.realtimeCall ? '点按恢复语音' : '点「开麦」开始说话';
});

/**
 * P1-2：通话屏「挂断」等底部按钮在 WebKitGTK 下偶发点不中。
 * 底栏是 absolute 浮在字幕块之上、且 recipient 设了 pointer-events:none，
 * 某些 WebKit 版本对这类「父层穿透 + 子层恢复」的命中判定会把点击落到
 * 下层字幕/立绘上。捕获阶段兜底：点在按钮矩形内但 target 不是按钮时，
 * 直接触发该按钮（只认左键，避免重复触发）。
 */
function onCallCaptureClick(e: MouseEvent) {
  if (e.button !== 0) return;
  const target = e.target as Element | null;
  if (target?.closest?.('button')) return;
  const actions = actionsEl.value;
  if (!actions) return;
  const buttons = actions.querySelectorAll<HTMLButtonElement>('button');
  for (const btn of buttons) {
    if (btn.disabled) continue;
    if (!pointInside(btn, e.clientX, e.clientY)) continue;
    e.preventDefault();
    e.stopPropagation();
    btn.click();
    return;
  }
}

/** 麦克风一键三态：未录 → 开麦；录音中 → 静音/恢复切换 */
async function onMicButton() {
  chat.unlockAudio();
  if (!chat.recording) {
    await chat.startRealtimeCall();
    return;
  }
  chat.setMuted(!chat.muted);
}

watch(
  () => chat.realtimeCall && chat.recording,
  recording => {
    if (!recording) return;
    callAfterglow.dismiss();
    if (callStartedAt.value === null) callStartedAt.value = Date.now();
  },
  { immediate: true, flush: 'sync' },
);

function showCallSummary() {
  if (generation !== accountGeneration.value || callStartedAt.value === null || quote.value?.kind === 'call') return;
  callAfterglow.start({
    startedAt: callStartedAt.value,
    endedAt: Date.now(),
    source: answeredCall.value ? 'amadeus' : 'incoming',
    outcome: 'ended',
    isInActiveCall: () => chat.recording || chat.realtimeCall,
  });
  callStartedAt.value = null;
}

const liveCall = computed(() => generation === accountGeneration.value && chat.realtimeCall &&
  chat.recording && chat.isConnected && !chat.voiceInterrupted && !chat.muted && !singing.value &&
  quote.value?.kind !== 'call' && !chat.error);
const quiet = computed(() => liveCall.value && !chat.speaking && !chat.awaitingReply &&
  !chat.capturePending && !chat.messages.at(-1)?.pending);

watch([liveCall, quiet, farewell.ready], ([live, idle, ready]) => {
  if (!live || (!idle && farewell.seconds.value)) farewell.cancel();
  else if (ready && idle) farewell.listen();
}, { flush: 'sync' });

function endQuietCall() {
  if (!leaving && quiet.value && route.name === 'voice' && !document.hidden) hangup();
}

function hangup() {
  if (leaving) return;
  leaving = true;
  farewell.cancel();
  stopCamera();
  void chat.stopRealtimeCall({ abort: true });
  showCallSummary();
  backOrChat(router);
}
</script>

<template>
  <!-- 控制区常驻：能把它全藏起来的是原来的沉浸模式，那套形态已移除。
       通话中挂断钮必须始终在手边，不该被一次误触收走 -->
  <div ref="callEl" class="tg" :class="{ 'tg--pip': inPip }" @click.capture="onCallCaptureClick">
    <div class="tg__scene">
      <StageCanvas
        :level="chat.speaking ? chat.level : 0"
        :emotion="chat.emotion"
        :emotion-seq="chat.emotionSeq"
        :place="scene.place"
        :time="scene.time"
        :auto-blink="display.autoBlink"
        :breathing="display.breathing"
        :lip-sync="display.lipSync"
        :bottom-inset="72"
        @ready="onEngineReady"
      /><!-- 72：通话屏底部只有一条渐变，脸部保护线留这么多就够 -->
      <SingingOverlay :active="singing" :level="chat.speaking ? chat.level : 0" :reduced-motion="reducedMotion" />
      <div class="tg__veil" aria-hidden="true" />
    </div>

    <AmStatusBar />
    <div ref="hudEl" class="tg__hud">
      <div class="tg__hud-row">
        <span class="tg__hud-l">实时通话 · Opus 16K</span>
        <span class="tg__hud-r num">{{ connectionText }}</span>
        <button
          v-if="pipSupported && !inPip"
          type="button"
          class="tg__vision"
          data-testid="call-pip-btn"
          title="画中画小窗"
          aria-label="进入画中画小窗"
          @click="enterCallPip"
        >
          <PictureInPicture2 :size="13" aria-hidden="true" /> 小窗
        </button>
        <button
          type="button"
          class="tg__vision"
          title="拍照"
          aria-label="拍照"
          @click="router.replace({ name: 'vision' })"
        >
          <Camera :size="13" aria-hidden="true" /> 拍照
        </button>
      </div>
    </div>

    <div
      v-if="videoOn"
      ref="selfcamEl"
      class="tg__selfcam"
      :class="{ 'tg__selfcam--dragging': drag }"
      :style="selfcamPosition && { left: selfcamPosition.x + 'px', top: selfcamPosition.y + 'px' }"
      @pointerdown="startDrag"
      @pointermove="moveDrag"
      @pointerup="endDrag"
      @pointercancel="endDrag"
      @lostpointercapture="endDrag"
    >
      <video
        ref="previewEl"
        class="tg__selfcam-video"
        :class="{ 'tg__selfcam-video--mirror': mirrorPreview }"
        autoplay playsinline muted
        aria-label="我的摄像头预览"
      />
      <span class="tg__selfcam-tag">我</span>
      <button
        type="button"
        class="tg__selfcam-switch"
        title="切换前后摄像头"
        aria-label="切换前后摄像头"
        :disabled="switchingCamera"
        @click="switchCamera"
      >
        <SwitchCamera :size="16" aria-hidden="true" />
      </button>
      <button
        type="button"
        class="tg__selfcam-close"
        title="关闭摄像头预览"
        aria-label="关闭摄像头预览"
        @click="stopCamera"
      >
        <X :size="16" aria-hidden="true" />
      </button>
    </div>

    <div class="tg__spacer" />

    <div v-if="chat.error" class="tg__error" role="alert">
      <span class="tg__error-text">{{ chat.error }}</span>
      <button
        v-if="chat.connection === 'failed'"
        type="button"
        class="tg__error-retry"
        @click="chat.reconnect()"
      >
        重新连接
      </button>
    </div>

    <div class="tg__wave" aria-hidden="true">
      <i v-for="(b, i) in bars" :key="i" :style="{ height: `${Math.max(8, b * 100)}%` }" />
    </div>
    <p class="tg__status">
      {{ statusText }}
      <button v-if="farewell.seconds.value" type="button" class="tg__keep" @click="farewell.cancel">继续通话</button>
    </p>
    <p v-if="videoError" class="tg__video-error" role="alert">{{ videoError }}</p>

    <div ref="actionsEl" class="tg__actions">
      <button
        class="tg__btn"
        :class="{ 'tg__btn--on': chat.recording && !chat.muted }"
        @click="onMicButton"
      >
        <component :is="chat.recording && !chat.muted ? Mic : MicOff" :size="15" />
        {{ !chat.recording ? (chat.voiceInterrupted ? '点按恢复语音' : '开麦') : chat.muted ? '取消静音' : '静音' }}
      </button>
      <button
        type="button"
        class="tg__btn"
        :class="videoOn ? 'tg__btn--on' : 'tg__btn--dim'"
        :title="cameraLabel"
        :aria-label="cameraLabel"
        :aria-pressed="videoOn"
        :disabled="videoStarting"
        @click="toggleCamera"
      >
        <component :is="videoOn ? CameraOff : Camera" :size="15" aria-hidden="true" />
        {{ cameraLabel }}
      </button>
      <button class="tg__btn tg__btn--danger" @click="hangup">
        <PhoneOff :size="15" /> 挂断
      </button>
    </div>

    <!-- 她最后一句：与舞台屏（StageView）同一条字幕条——贴底通栏 + 顶部金线 + 金描边，
         带角色名（stage__who）。等回复时只闪光标，不留上一轮的旧答案 -->
    <div v-if="waitingCaret || say" class="stage__subtitle tg__say">
      <div class="stage__who">{{ device.agentName }}</div>
      <p v-if="waitingCaret" class="stage__say"><i class="stage__caret" aria-hidden="true" /></p>
      <ChatMarkdown v-else class="stage__say" :text="say" />
    </div>

  </div>
</template>

<style scoped>
.tg { position: relative; height: 100%; display: flex; flex-direction: column; background: var(--bg); overflow: hidden; }
/* 场景层压在底部 UI 之下：.tg__scene 若 z-index auto，它的 absolute 定位不建立层叠上下文，
   内部 canvas 的内联 z-index:1 会跟后面的 .tg__say / .tg__wave / .tg__status（z-index auto）同层比较，
   结果立绘盖住字幕条、波形与状态（实时通话底部被立绘压住）。与 StageView 的 .stage__scene 一致：
   z-index:0 + 不吃指针。 */
.tg__scene { position: absolute; inset: 0; z-index: 0; pointer-events: none; }
/* 遮罩沿老沉浸屏方向：上透下黑，立绘脸部不压暗、字幕区可读 */
.tg__veil {
  position: absolute; inset: 0; pointer-events: none;
  background: linear-gradient(180deg, transparent 45%, rgba(0, 0, 0, 0.92) 100%);
}

.tg__hud { position: relative; flex: none; padding: 12px 18px 0; }
.tg__hud-row { display: flex; align-items: center; gap: 12px; font-family: var(--font-mono); font-size: 10px; letter-spacing: .18em; }
.tg__hud-l { color: var(--gold); text-transform: uppercase; }
.tg__hud-r { margin-left: auto; color: var(--text-hi); text-shadow: 0 1px 4px var(--bg); }
.tg__vision {
  display: flex; align-items: center; gap: 5px; min-height: 32px; padding: 0 10px;
  border: 1px solid var(--line-gold); border-radius: var(--r-pill);
  background: rgba(0, 0, 0, .65); color: var(--gold-dim); font-size: 11px;
}

.tg__selfcam {
  position: absolute; z-index: 1; touch-action: none; user-select: none; cursor: grab;
  width: clamp(92px, min(28vw, 21vh), 108px); aspect-ratio: 3 / 4; overflow: hidden;
  border: 1px solid var(--gold-dim); border-radius: var(--r-chip); background: var(--surface);
}
.tg__selfcam--dragging { cursor: grabbing; }
.tg__selfcam-video { display: block; width: 100%; height: 100%; object-fit: cover; }
.tg__selfcam-video--mirror { transform: scaleX(-1); }
.tg__selfcam-tag, .tg__selfcam-switch, .tg__selfcam-close {
  position: absolute; background: rgba(0, 0, 0, .7); color: var(--text-hi); border-radius: var(--r-pill);
}
.tg__selfcam-tag { left: 6px; bottom: 6px; padding: 2px 7px; font-size: 11px; }
.tg__selfcam-switch, .tg__selfcam-close {
  top: 6px; display: grid; place-items: center; width: 32px; height: 32px;
}
.tg__selfcam-switch { left: 6px; }
.tg__selfcam-switch:disabled { opacity: .65; cursor: wait; }
.tg__selfcam-close { right: 6px; }
.tg__selfcam-switch::after, .tg__selfcam-close::after { content: ''; position: absolute; inset: -6px; }

.tg__spacer { flex: 1; min-height: 0; }

.tg__error {
  position: relative;
  flex: none;
  display: flex; align-items: center; justify-content: center; gap: 10px;
  margin: 0 20px 12px;
  padding: 8px 12px;
  border: 1px solid rgba(220, 20, 60, 0.4);
  border-radius: var(--r-badge);
  background: rgba(220, 20, 60, 0.08);
}
.tg__error-text { font-size: 11px; line-height: 1.6; color: var(--crimson); }
.tg__error-retry {
  flex: 0 0 auto;
  padding: 3px 10px;
  border: 1px solid var(--crimson);
  border-radius: var(--r-chip);
  font-family: var(--font-mono);
  font-size: 10px;
  color: var(--crimson);
}

/* 她最后一句 = 舞台屏同款字幕条（贴底通栏 + 顶部金线、无圆角、金描边）。
   .tg__say 只作为滚动容器：限高 min(30dvh, 16rem)，长回复在自身框内滚动，
   不把下面波形、状态与三颗按钮挤出屏幕（没有封顶时它们会被一路挤出去） */
.tg__say {
  position: relative;
  z-index: 1;
  flex: none;
  max-height: min(30dvh, 16rem);
  overflow-y: auto;
  overscroll-behavior: contain;
  /* 字幕块贴底通栏，但要给底部三颗按钮让位：操作栏是 absolute 浮在屏幕底（≈46+22=68px），
     字幕块用等高的下边距把整块（含角色名）顶到按钮上面，不重叠。 */
  margin: 0 0 calc(68px + env(safe-area-inset-bottom, 0px));
  padding: 12px 18px 14px;
  background-image: url('@/app/assets/brand/subtitle-frame.webp');
  background-size: 100% 100%;
  background-repeat: no-repeat;
  box-shadow: var(--shadow-subtitle);
}

.tg__say .stage__who {
  margin-bottom: 8px;
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.22em;
  text-transform: uppercase;
  color: var(--gold);
}

.tg__say .stage__say {
  margin: 0;
  min-height: 24px; /* 光标态与一行字同高，字幕条不会先塌一下再撑开 */
  max-width: 100%;
  font-size: 14px;
  line-height: 1.75;
  color: var(--text-hi);
  text-wrap: pretty;
}
.tg__say .stage__say :deep(:is(h1, h2, h3, h4, h5, h6)) { line-height: 1.4; }
.tg__say .stage__say :deep(:is(ul, ol)) { margin-block: 0.4em; }

/* 等回复的光标：与舞台屏同款 4×17 方块 */
.stage__caret {
  display: inline-block;
  width: 4px;
  height: 17px;
  vertical-align: -2px;
  background: var(--text-hi);
  animation: caret-blink 1.1s steps(1) infinite;
}
@keyframes caret-blink {
  50% { opacity: 0; }
}
@media (prefers-reduced-motion: reduce) {
  .stage__caret { animation: none; }
}

.tg__wave { position: relative; z-index: 1; flex: none; display: flex; align-items: flex-end; justify-content: center; gap: 5px; height: 72px; padding: 0 20px; }
.tg__wave i { width: 4px; border-radius: 2px; background: var(--gold); transition: height .06s linear; }

.tg__status {
  position: relative; z-index: 1; flex: none; margin: 12px 0 0; text-align: center;
  font-family: var(--font-mono); font-size: 10px; letter-spacing: .18em;
  /* 「正在听你说」等状态叠在立绘上，--text-2 浅灰在亮部看不清：提到 --text-hi + 描边阴影 */
  color: var(--text-hi);
  text-shadow: 0 1px 2px rgba(0, 0, 0, 0.85), 0 0 6px rgba(0, 0, 0, 0.6);
}

.tg__keep { min-height: 44px; margin-left: 8px; color: var(--gold-hi); background: #181818; padding: 0 10px; border-radius: 8px; }

.tg__video-error {
  position: relative; margin: 10px 18px 0; padding: 6px 10px; border-radius: var(--r-card);
  background: rgba(0, 0, 0, .8); color: var(--gold-hi); font-size: 12px; line-height: 1.6; text-align: center;
}

/* 操作栏叠在字幕块底部之上：字幕块（.tg__say）是 flex 尾项、贴屏幕底通栏；
   按钮绝对定位浮在它上面（z-index 2 > 字幕 1），不再占用文档流把字幕顶离底部。
   flex: none 保持（不参与压缩）。
   P1-2：底栏整条吃指针（原先 pointer-events:none + 子元素 auto 的穿透组合在
   WebKitGTK 下会让按钮点不中）；字幕块已用等高下边距让出整条底栏，
   不会挡到字幕滚动。 */
.tg__actions {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  z-index: 2;
  flex: none;
  display: flex;
  gap: 10px;
  padding: 0 18px calc(22px + env(safe-area-inset-bottom, 0px));
  pointer-events: auto;
}
.tg__actions > * { pointer-events: auto; }
.tg__btn {
  flex: 1; height: 46px; display: flex; align-items: center; justify-content: center; gap: 6px;
  border-radius: 23px; border: 1px solid var(--line);
  font-family: var(--font-mono); font-size: 11px; letter-spacing: .14em; color: var(--text-2);
}
.tg__btn:active { filter: brightness(0.8); }
.tg__btn:disabled { opacity: .55; cursor: wait; }
.tg__btn--on { border-color: var(--gold); color: var(--gold); }
.tg__btn--dim { border-color: var(--gold-dim); color: var(--gold-dim); }
.tg__btn--danger { border-color: var(--crimson); color: var(--crimson); background: rgba(220, 20, 60, .05); }

/* Android 画中画（PiP）小窗紧凑态：隐藏顶部栏与底部大按钮，聚焦立绘与简短通话状态 */
.tg--pip .tg__hud,
.tg--pip .tg__actions,
.tg--pip .tg__wave,
.tg--pip .tg__error,
.tg--pip .tg__keep,
.tg--pip .tg__video-error {
  display: none;
}
.tg--pip .tg__status {
  margin: 0 0 8px;
  font-size: 9px;
}
.tg--pip .tg__say {
  margin: 0;
  padding: 6px 10px 8px;
  max-height: 40%;
}
.tg--pip .tg__say .stage__say {
  font-size: 11px;
  line-height: 1.45;
}
</style>
