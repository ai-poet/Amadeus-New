<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { AmLogo, AmStatusBar } from '@/app/components/am';
import { startRingFeedback, stopRingFeedback } from '@/app/platform/feedback';
import { callSoundForSource } from '@/app/platform/fullScreenCall';
import { playAlarmRingtone, playCallTone, stopSfx } from '@/app/services/audio/sfx';

/**
 * 全屏来电。老版 Amadeus 的灵魂，但触发者从定时器换成了 LLM。
 *
 * 真机上由原生侧的 FullScreenIntent 拉起，参数经
 * IncomingCallActivity → MainActivity → AmadeusCall 插件 → 路由 query 传到这里。
 * 接听即进入实时通话；来电文案由服务端在闹钟触发时生成，不是固定台词。
 */
const router = useRouter();
const route = useRoute();

const props = withDefaults(
  defineProps<{
    /** 闹钟触发时服务端下发的那句话 */
    message?: string;
    source?: string;
  }>(),
  { message: '', source: '' },
);

function fromQuery(key: string): string {
  const v = route.query[key];
  return typeof v === 'string' ? v : '';
}

// 优先用真实来电参数；两边都空时才退到示例文案，
// 免得 /dev/screens 走查页显示成一片空白
const message = computed(
  () =>
    props.message ||
    fromQuery('message') ||
    '起来了。昨天你说今天要把那份报告交出去——现在离截止还有九小时。',
);
const source = computed(() => props.source || fromQuery('source') || '闹钟');

const ringing = ref(true);

/** 无人理会的兜底：真手机也不会永远响，60 秒自动挂断省下电池与铃声 */
const AUTO_DISMISS_MS = 60_000;
let autoDismissTimer: ReturnType<typeof setTimeout> | null = null;

onMounted(() => {
  void startRingFeedback();
  // 声音是这一屏的另一半：闹钟来电放用户选定的 S;G 原声铃声，
  // 其余（LLM 主动呼叫 / 2-1 source='amadeus'）放老版的拨号音 tone.ogg
  if (callSoundForSource(source.value) === 'alarm') playAlarmRingtone();
  else playCallTone();
  autoDismissTimer = setTimeout(() => dismiss(), AUTO_DISMISS_MS);
});

onUnmounted(() => {
  if (autoDismissTimer) clearTimeout(autoDismissTimer);
  void stopRingFeedback();
  stopSfx();
});

function accept() {
  ringing.value = false;
  void stopRingFeedback();
  stopSfx();
  // 接听 = 进通话屏并自动开麦——「接电话」的语义就该落在通话，不是舞台
  void router.replace({ name: 'voice', query: { from: 'call' } });
}

function dismiss() {
  ringing.value = false;
  void stopRingFeedback();
  stopSfx();
  // 来电是被系统拉起来的，历史里没有上一页可退，back() 会卡在原地
  void router.replace({ name: 'chat' });
}
</script>

<template>
  <div class="call">
    <!-- AI 生成的暖金辉光图（amadeus_ui 管线）：有机的光斑与颗粒，
         CSS 径向渐变画不出这种「从旧台灯渗出来」的质感 -->
    <img class="call__glow" src="@/app/assets/ui/call-glow.webp" alt="" aria-hidden="true" />
    <AmStatusBar />

    <div class="call__body">
      <p class="call__eyebrow">Incoming</p>

      <!-- 原版这一屏的主体就是这枚字标。抽象光环圆好看但不是 Amadeus -->
      <div class="call__mark" :class="{ 'call__mark--ringing': ringing }">
        <AmLogo variant="wordmark" :size="196" />
      </div>

      <p class="call__name">牧濑红莉栖</p>
      <p class="call__sub">Amadeus System · 实时通话</p>

      <div class="call__card">
        <p class="call__source">{{ source }}</p>
        <p class="call__msg">「{{ message }}」</p>
      </div>
    </div>

    <!--
      原版那两枚辉光胶囊键。素材自带常态/按下两张，按下时换图 ——
      CSS 模拟不出那圈橙色外溢的辉光。贴图里已烘焙 CANCEL / CONNECT 英文，
      所以按钮内容只留无障碍标签（aria-label），不再叠一层中文（DEF-05）。
    -->
    <div class="call__actions">
      <button type="button" class="call__pill call__pill--cancel" aria-label="稍后，挂断来电" @click="dismiss">
        <span class="sr-only">稍后</span>
      </button>
      <button type="button" class="call__pill call__pill--connect" aria-label="接通通话" @click="accept">
        <span class="sr-only">接通</span>
      </button>
    </div>
  </div>
</template>

<style scoped>
.call {
  position: relative;
  height: 100%;
  display: flex;
  flex-direction: column;
  background: var(--bg);
  overflow: hidden;
}

/**
 * 原版是从左上角渗出的暖橄榄色，不是顶部居中的金色光晕 ——
 * 偏心的光源看起来像屋里有盏灯，居中的像个 UI 特效。
 */
.call__glow {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: cover;
  /* 图本身左上偏心；再叠一层原 CSS 渐变作图片加载失败的兜底 */
  background:
    radial-gradient(120% 70% at 8% 0%, rgba(148, 122, 24, 0.34), transparent 62%),
    radial-gradient(90% 50% at 50% 4%, rgba(255, 215, 0, 0.12), transparent 70%);
}

.call__body {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  padding: 34px 24px 0;
  text-align: center;
}

.call__eyebrow {
  margin: 0;
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.3em;
  text-transform: uppercase;
  color: var(--gold);
}

.call__mark {
  margin-top: 26px;
  /* 呼吸而不是扩散光环：字标有自己的轮廓，套同心圆会打架 */
  animation: none;
}

.call__mark--ringing {
  animation: mark-breathe 2.4s ease-in-out infinite;
}

@keyframes mark-breathe {
  0%, 100% { opacity: 0.82; transform: scale(0.985); }
  50% { opacity: 1; transform: scale(1); }
}

.call__name { margin: 16px 0 0; font-size: 21px; font-weight: 500; color: var(--text-hi); }
.call__sub { margin: 5px 0 0; font-size: 11px; color: var(--text-2); }

.call__card {
  margin-top: 22px;
  padding: 14px;
  width: 100%;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: rgba(26, 26, 26, 0.72);
  text-align: left;
}
.call__source {
  margin: 0;
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.14em;
  color: var(--amber);
}
.call__msg {
  margin: 6px 0 0;
  font-size: 12px;
  line-height: 1.75;
  color: var(--text);
  text-wrap: pretty;
}

/**
 * 动作区限宽居中：手机上两枚胶囊各占一半；桌面宽屏（1280 宽）不再把
 * 440×100 的贴图按钮拉成 500px 宽，也不允许贴图与文字叠两层（DEF-05）。
 */
.call__actions {
  position: relative;
  display: flex;
  justify-content: center;
  gap: 12px;
  width: 100%;
  max-width: 420px;
  margin: 0 auto;
  padding: 0 34px 34px;
  box-sizing: border-box;
}

/**
 * 原版的辉光胶囊键。背景图是 440×100 的九宫格式贴图，
 * 贴图本身带 2.27:1 比例与烘焙的英文，按原比例定尺、不随容器拉伸。
 */
.call__pill {
  flex: 0 1 198px;
  max-width: 198px;
  min-width: 0;
  aspect-ratio: 440 / 100;
  height: auto;
  max-height: 52px;
  display: flex;
  align-items: center;
  justify-content: center;
  background-size: 100% 100%;
  background-repeat: no-repeat;
  transition: filter 0.1s ease;
}

.call__pill .sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  white-space: nowrap;
  border: 0;
}

.call__pill--connect {
  color: var(--gold);
  background-image: url('@/app/assets/brand/connect.webp');
}
.call__pill--connect:active {
  background-image: url('@/app/assets/brand/connect-active.webp');
}

.call__pill--cancel {
  color: var(--gold-dim);
  background-image: url('@/app/assets/brand/cancel.webp');
}
.call__pill--cancel:active {
  background-image: url('@/app/assets/brand/cancel-active.webp');
}

@media (prefers-reduced-motion: reduce) {
  .call__avatar--ringing::before,
  .call__avatar--ringing::after { animation: none; }
}
</style>
