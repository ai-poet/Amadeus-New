<script setup lang="ts">
import { contactEvent } from '@/app/platform/contacts';
import { useAmChatStore } from '@/app/stores/chat';
import { computed, watch, onMounted, onUnmounted, ref } from 'vue';
import { recordActivity } from '@/app/stores/companion';
import { answerQuote, hasAnswer, quote, quoteEnabled, clearQuotes, subjectGeneration } from '@/app/platform/quoteProjection';
import { useRoute, useRouter } from 'vue-router';
import { AmLogo, AmStatusBar } from '@/app/components/am';
import { confirmFeedback, startRingFeedback, stopRingFeedback } from '@/app/platform/feedback';
import { callSoundForSource } from '@/app/platform/fullScreenCall';
import { playAlarmRingtone, playCallTone, stopSfx } from '@/app/services/audio/sfx';
import {
  buildCallReasonCard,
  normalizeCallSource,
  callAfterglow,
  QUICK_REJECT_REASONS,
  recordMissedCall,
  recordQuickReject,
  type QuickRejectKey,
} from '@/app/services/call/callExperience';

/**
 * 全屏来电。老版 Amadeus 的灵魂，但触发者从定时器换成了 LLM。
 *
 * 路由只提供来源。原话和一次性接听动作都绑定到本机当前来电。
 */
const chat = useAmChatStore();
const router = useRouter();
const route = useRoute();

type CallPhase = 'ringing' | 'connecting' | 'dismissed';

const props = withDefaults(
  defineProps<{
    source?: string;
  }>(),
  { source: '' },
);

function fromQuery(key: string): string {
  const v = route.query[key];
  return typeof v === 'string' ? v : '';
}

const generation = subjectGeneration.value;
const ringingQuote = quote.value?.kind === 'call' ? quote.value : null;
const message = computed(() => ringingQuote && quote.value === ringingQuote &&
  quoteEnabled.value && !ringingQuote.redacted ? ringingQuote.text : '有一通来电');
// 定时闹钟、日程提醒与主动来电只使用固定来源标签，路由参数不作为正文。
const sourceMeta = computed(() => normalizeCallSource(props.source || fromQuery('source')));
const source = computed(() => sourceMeta.value.source);

/** 来电理由卡：D15 原话外显关闭或原文为通用兜底时绝不泄露脱敏正文 */
const isRedactedCall = computed(() => !quoteEnabled.value || message.value === '有一通来电');
const reasonCard = computed(() =>
  buildCallReasonCard({
    source: source.value,
    text: message.value,
    redacted: isRedactedCall.value,
  }),
);
const rejectReply = ref('');

const callPhase = ref<CallPhase>('ringing');
const ringing = computed(() => callPhase.value === 'ringing');
const isSettling = computed(() => callPhase.value !== 'ringing');

const statusText = computed(() => {
  if (callPhase.value === 'connecting') return '正在接通…';
  if (callPhase.value === 'dismissed') return '已挂断';
  return '来电中…';
});

const promptText = computed(() => {
  if (callPhase.value === 'connecting') return 'Connecting…';
  if (callPhase.value === 'dismissed') return 'Disconnected.';
  return 'Connect to Kurisu?';
});

/** 无人理会的兜底：真手机也不会永远响，60 秒自动挂断省下电池与铃声 */
const AUTO_DISMISS_MS = 60_000;
const AUTO_DISMISS_SECONDS = Math.ceil(AUTO_DISMISS_MS / 1000);
const remainingSeconds = ref(AUTO_DISMISS_SECONDS);
const remainingRatio = computed(() =>
  Math.max(0, Math.min(1, remainingSeconds.value / AUTO_DISMISS_SECONDS)),
);

let autoDismissTimer: ReturnType<typeof setTimeout> | null = null;
let countdownTimer: ReturnType<typeof setInterval> | null = null;
let settleTimer: ReturnType<typeof setTimeout> | null = null;

function clearTimers() {
  if (autoDismissTimer !== null) {
    clearTimeout(autoDismissTimer);
    autoDismissTimer = null;
  }
  if (countdownTimer !== null) {
    clearInterval(countdownTimer);
    countdownTimer = null;
  }
  if (settleTimer !== null) {
    clearTimeout(settleTimer);
    settleTimer = null;
  }
}

function onKeydown(e: KeyboardEvent) {
  if (callPhase.value !== 'ringing') return;
  if (e.repeat || e.defaultPrevented || e.isComposing || e.keyCode === 229) return;
  if (e.ctrlKey || e.metaKey || e.altKey) return;
  const target = e.target instanceof HTMLElement ? e.target : null;
  if (
    target &&
    (target.isContentEditable ||
      target.tagName === 'INPUT' ||
      target.tagName === 'TEXTAREA' ||
      target.tagName === 'SELECT')
  ) {
    return;
  }
  if (e.key === 'Escape') {
    e.preventDefault();
    dismiss();
    return;
  }
  if (e.key === 'Enter') {
    // 若焦点已落在具体按钮或链接上（如键盘 Tab 到挂断键），交由原生激活避免误接听
    if (target?.closest('button, a, [role="button"]')) return;
    e.preventDefault();
    accept();
  }
}

watch(quote, current => {
  if (current === ringingQuote) return;
  // 新来电由 AppShell 重建，旧页不能在延迟交接时覆盖新路由。
  if (current?.kind === 'call' || (ringing.value && hasAnswer())) {
    clearTimers();
    callPhase.value = 'dismissed';
    void stopRingFeedback();
    stopSfx();
    return;
  }
  if (!ringing.value) return;
  if (!current && ringingQuote && generation === subjectGeneration.value && Date.now() >= ringingQuote.expiresAt) {
    noteMissed();
  }
  dismiss(true);
});
onMounted(() => {
  if (chat.realtimeCall || chat.recording || chat.capturePending || !ringingQuote || ringingQuote.expiresAt <= Date.now()) return dismiss(true);
  void chat.interruptVoice();
  void startRingFeedback();
  // 声音是这一屏的另一半：闹钟来电放用户选定的 S;G 原声铃声，
  // 其余（LLM 主动呼叫 / 2-1 source='amadeus'）放老版的拨号音 tone.ogg
  if (callSoundForSource(source.value) === 'alarm') playAlarmRingtone();
  else playCallTone();

  const deadline = Math.min(ringingQuote.expiresAt, Date.now() + AUTO_DISMISS_MS);
  remainingSeconds.value = Math.ceil((deadline - Date.now()) / 1000);
  countdownTimer = setInterval(() => {
    const leftMs = Math.max(0, deadline - Date.now());
    remainingSeconds.value = Math.ceil(leftMs / 1000);
  }, 500);
  autoDismissTimer = setTimeout(() => {
    if (ringing.value && quote.value === ringingQuote) noteMissed();
    dismiss(true);
  }, deadline - Date.now());

  if (typeof window !== 'undefined') {
    window.addEventListener('keydown', onKeydown);
  }
});

onUnmounted(() => {
  if (ringingQuote && quote.value === ringingQuote) clearQuotes();
  clearTimers();
  if (typeof window !== 'undefined') {
    window.removeEventListener('keydown', onKeydown);
  }
  void stopRingFeedback();
  stopSfx();
});

function accept() {
  if (callPhase.value !== 'ringing') return;
  if (ringingQuote && quote.value === ringingQuote && ringingQuote.expiresAt <= Date.now()) noteMissed();
  if (!answerQuote(ringingQuote)) { dismiss(true); return; }
  contactEvent('accepted', ringingQuote);
  if (ringingQuote) recordActivity('answered', 'call-' + ringingQuote.occurrenceId);
  callPhase.value = 'connecting';
  clearTimers();
  void stopRingFeedback();
  stopSfx();
  void confirmFeedback();
  // 接听 = 进通话屏并自动开麦——「接电话」的语义就该落在通话，不是舞台
  settleTimer = setTimeout(() => {
    if (generation !== subjectGeneration.value || !hasAnswer()) {
      void router.replace({ name: 'chat' });
      return;
    }
    void router.replace({ name: 'voice', query: { from: 'call' } });
  }, 180);
}

function noteMissed() {
  if (!ringingQuote || generation !== subjectGeneration.value) return;
  recordMissedCall({ occurrenceId: ringingQuote.occurrenceId, source: source.value },
    id => recordActivity('missed', 'call-' + id));
}

function dismiss(immediate = false, quickReason?: QuickRejectKey) {
  if (callPhase.value !== 'ringing') return;
  const activeQuote = ringingQuote && quote.value === ringingQuote ? ringingQuote : null;
  if (activeQuote && !immediate && activeQuote.expiresAt <= Date.now()) noteMissed();
  if (activeQuote && !immediate && activeQuote.expiresAt > Date.now()) {
    contactEvent('declined', activeQuote);
    recordActivity('missed', 'call-' + activeQuote.occurrenceId);
    if (quickReason) {
      const rec = recordQuickReject(quickReason);
      rejectReply.value = rec.reply;
    }
    callAfterglow.start({
      endedAt: Date.now(),
      source: source.value,
      outcome: 'declined',
      occurrenceId: activeQuote.occurrenceId,
      reply: rejectReply.value,
      isInActiveCall: () => chat.realtimeCall || chat.recording,
    });
  }
  if (activeQuote) clearQuotes();
  callPhase.value = 'dismissed';
  clearTimers();
  void stopRingFeedback();
  stopSfx();
  // 来电是被系统拉起来的，历史里没有上一页可退，back() 会卡在原地
  if (immediate) {
    void router.replace({ name: 'chat' });
    return;
  }
  settleTimer = setTimeout(() => {
    void router.replace({ name: 'chat' });
  }, 140);
}

function quickReject(reason: QuickRejectKey) {
  dismiss(false, reason);
}
</script>

<template>
  <div class="call" :class="`call--${callPhase}`">
    <!-- AI 生成的暖金辉光图（amadeus_ui 管线）：有机的光斑与颗粒，
         CSS 径向渐变画不出这种「从旧台灯渗出来」的质感 -->
    <img class="call__glow" src="@/app/assets/ui/call-glow.webp" alt="" aria-hidden="true" />
    <div class="call__atmosphere" aria-hidden="true" />
    <AmStatusBar />

    <div class="call__frame">
      <div class="call__body">
        <p class="call__eyebrow call__stage call__stage--1">
          <span class="call__signal-dot" aria-hidden="true" />
          <span>AMADEUS SYSTEM · INCOMING</span>
        </p>

        <!-- 原版这一屏的主体就是这枚字标；暖金柔光环只衬托在背后，不遮挡轮廓 -->
        <div class="call__emblem call__stage call__stage--1">
          <span class="call__halo-core" aria-hidden="true" />
          <span
            class="call__halo call__halo--inner"
            :class="{ 'call__halo--ringing': ringing }"
            aria-hidden="true"
          />
          <span
            class="call__halo call__halo--outer"
            :class="{ 'call__halo--ringing': ringing }"
            aria-hidden="true"
          />
          <div
            class="call__mark"
            :class="{
              'call__mark--ringing': ringing,
              'call__mark--connecting': callPhase === 'connecting',
            }"
          >
            <AmLogo variant="wordmark" :size="192" />
          </div>
        </div>

        <div class="call__identity call__stage call__stage--2">
          <p class="call__prompt">{{ promptText }}</p>
          <h1 class="call__name">牧濑红莉栖</h1>
          <p class="call__sub">Amadeus System · 实时通话</p>
          <p class="call__status" role="status" aria-live="polite">
            <span class="call__status-dot" aria-hidden="true" />
            <span>{{ statusText }}</span>
          </p>
        </div>

        <section class="call__card call__stage call__stage--3" aria-label="来电信息">
          <div class="call__card-head">
            <span class="call__source">{{ sourceMeta.label }}</span>
            <span class="call__source-tag">{{ sourceMeta.tag }}</span>
          </div>
          <p class="call__reason" data-testid="call-reason-text">来电理由：{{ reasonCard.reason }}</p>
          <p v-if="message !== reasonCard.reason" class="call__msg">「{{ message }}」</p>
          <p v-if="rejectReply" class="call__reply" role="status" data-testid="call-reject-reply">
            {{ rejectReply }}
          </p>
        </section>
      </div>

      <!--
        原版那两枚辉光胶囊键。素材自带常态/按下两张，按下时换图 ——
        CSS 模拟不出那圈橙色外溢的辉光。贴图里已烘焙 CANCEL / CONNECT 英文，
        所以按钮内容只留无障碍标签（aria-label），不再叠一层中文（DEF-05）。
      -->
      <div class="call__footer call__stage call__stage--4">
        <div class="call__actions">
          <button
            type="button"
            class="call__pill call__pill--connect"
            :class="{
              'call__pill--active': callPhase === 'connecting',
              'call__pill--muted': callPhase === 'dismissed',
            }"
            :disabled="isSettling"
            aria-label="接通通话"
            @click="accept"
          >
            <span class="sr-only">接通</span>
          </button>
          <button
            type="button"
            class="call__pill call__pill--cancel"
            :class="{
              'call__pill--active': callPhase === 'dismissed',
              'call__pill--muted': callPhase === 'connecting',
            }"
            :disabled="isSettling"
            aria-label="稍后，挂断来电"
            @click="dismiss()"
          >
            <span class="sr-only">稍后</span>
          </button>
        </div>

        <div v-if="ringing" class="call__quick-reject" role="group" aria-label="快捷拒接理由" data-testid="call-quick-reject">
          <button
            v-for="item in QUICK_REJECT_REASONS"
            :key="item.key"
            type="button"
            class="call__quick-btn"
            :disabled="isSettling"
            :data-testid="`call-reject-${item.key}`"
            @click="quickReject(item.key)"
          >
            {{ item.label }}
          </button>
        </div>

        <div class="call__meta">
          <div class="call__progress-track" aria-hidden="true">
            <div
              class="call__progress-fill"
              :class="{ 'call__progress-fill--running': ringing }"
              :style="{ '--progress': String(remainingRatio) }"
            />
          </div>
          <p class="call__countdown num">
            {{ ringing ? `${remainingSeconds}s 后自动挂断` : statusText }}
          </p>
          <p class="call__kbd-hint" aria-hidden="true">Enter 接听 · Esc 挂断</p>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.call {
  position: relative;
  height: 100%;
  display: flex;
  flex-direction: column;
  background:
    linear-gradient(150deg, rgba(35, 30, 0, 0.42) 0%, rgba(12, 11, 6, 0.24) 38%, rgba(0, 0, 0, 0.96) 100%),
    var(--bg);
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
  pointer-events: none;
  /* 图本身左上偏心；再叠一层原 CSS 渐变作图片加载失败的兜底 */
  background:
    radial-gradient(120% 70% at 8% 0%, rgba(148, 122, 24, 0.36), transparent 62%),
    radial-gradient(90% 50% at 50% 6%, rgba(255, 215, 0, 0.14), transparent 70%);
  animation: call-glow-breathe 5.4s ease-in-out infinite;
}

/* 细微 CRT 扫描线与四角暗角，收束视觉焦点至字标与胶囊键 */
.call__atmosphere {
  position: absolute;
  inset: 0;
  pointer-events: none;
  background:
    repeating-linear-gradient(
      180deg,
      rgba(255, 215, 0, 0.025) 0px,
      rgba(255, 215, 0, 0.025) 1px,
      transparent 1px,
      transparent 4px
    ),
    radial-gradient(ellipse at 50% 42%, transparent 42%, rgba(0, 0, 0, 0.72) 100%);
}

.call__frame {
  position: relative;
  z-index: 1;
  flex: 1;
  min-height: 0;
  width: 100%;
  max-width: 440px;
  overflow-y: auto;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  padding: max(12px, env(safe-area-inset-top)) 24px max(22px, env(safe-area-inset-bottom));
}

.call__body {
  flex: 1 0 auto;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  text-align: center;
}

/* 分层入场：初始隐藏态只在 keyframe from 中声明，配合 fill-mode: both，不写死基础 opacity: 0 */
.call__stage {
  animation: call-stage-in 0.32s var(--ease-out) both;
}
.call__stage--1 { animation-delay: 0ms; }
.call__stage--2 { animation-delay: 90ms; }
.call__stage--3 { animation-delay: 180ms; }
.call__stage--4 { animation-delay: 260ms; }

@keyframes call-stage-in {
  from {
    opacity: 0;
    transform: translateY(12px);
    filter: blur(4px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
    filter: blur(0);
  }
}

.call__eyebrow {
  margin: 0;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.24em;
  text-transform: uppercase;
  color: var(--gold-dim);
}

.call__signal-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  flex-shrink: 0;
  background: var(--gold);
  box-shadow: var(--glow-dot);
  animation: dot-pulse 1.8s ease-in-out infinite;
}

.call--connecting .call__signal-dot {
  background: var(--teal);
  box-shadow: var(--glow-dot-teal);
  animation: none;
}

.call--dismissed .call__signal-dot {
  background: var(--text-3);
  box-shadow: none;
  animation: none;
}

.call__emblem {
  position: relative;
  margin-top: 18px;
  display: grid;
  place-items: center;
  width: min(244px, 74vw);
  min-height: 148px;
}

.call__halo-core {
  position: absolute;
  width: 210px;
  height: 140px;
  border-radius: 50%;
  pointer-events: none;
  background: radial-gradient(circle, rgba(255, 215, 0, 0.2) 0%, rgba(212, 175, 55, 0.08) 48%, transparent 74%);
  filter: blur(8px);
  transition: opacity var(--t-med) var(--ease-out), transform var(--t-med) var(--ease-out);
}

.call--connecting .call__halo-core {
  opacity: 1;
  transform: scale(1.08);
  background: radial-gradient(circle, rgba(255, 228, 85, 0.28) 0%, rgba(3, 213, 183, 0.1) 54%, transparent 76%);
}

.call--dismissed .call__halo-core {
  opacity: 0.25;
}

.call__halo {
  position: absolute;
  width: 172px;
  height: 172px;
  border-radius: 50%;
  border: 1px solid rgba(255, 215, 0, 0.26);
  pointer-events: none;
  opacity: 0;
}

.call__halo--inner.call__halo--ringing {
  animation: call-halo-wave 2.8s cubic-bezier(0.22, 0.61, 0.36, 1) infinite;
}

.call__halo--outer.call__halo--ringing {
  animation: call-halo-wave 2.8s cubic-bezier(0.22, 0.61, 0.36, 1) 1.4s infinite;
}

.call__mark {
  position: relative;
  z-index: 1;
  transition: filter var(--t-med) var(--ease-out), opacity var(--t-med) var(--ease-out), transform var(--t-med) var(--ease-out);
}

.call__mark :deep(.wordmark) {
  width: min(192px, 56vw);
  max-width: 192px;
  height: auto;
}

/* 入场轻微开机闪烁，随后自然衔接呼吸律动 */
.call__mark--ringing {
  animation:
    mark-flicker 0.52s var(--ease-out) 1 both,
    mark-breathe 2.6s ease-in-out 0.52s infinite;
}

.call__mark--connecting {
  filter: drop-shadow(0 0 24px rgba(255, 215, 0, 0.48));
  transform: scale(1.015);
}

.call--dismissed .call__mark {
  opacity: 0.55;
  transform: scale(0.98);
}

.call__identity {
  margin-top: 12px;
  display: flex;
  flex-direction: column;
  align-items: center;
}

.call__prompt {
  margin: 0;
  font-family: var(--font-mono);
  font-size: 13px;
  letter-spacing: 0.08em;
  color: var(--gold-hi);
  text-shadow: 0 0 14px rgba(255, 215, 0, 0.24);
}

.call__name {
  margin: 6px 0 0;
  font-size: 22px;
  font-weight: 500;
  line-height: 1.25;
  color: var(--text-hi);
}

.call__sub {
  margin: 4px 0 0;
  font-size: 11px;
  letter-spacing: 0.06em;
  color: var(--text-2);
}

.call__status {
  margin: 10px 0 0;
  display: inline-flex;
  align-items: center;
  gap: 7px;
  padding: 4px 12px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-chip);
  background: rgba(21, 19, 16, 0.78);
  font-family: var(--font-mono);
  font-size: 11px;
  letter-spacing: 0.1em;
  color: var(--gold);
  transition: color var(--t-fast) ease-out, border-color var(--t-fast) ease-out;
}

.call--connecting .call__status {
  color: var(--teal);
  border-color: rgba(3, 213, 183, 0.45);
}

.call--dismissed .call__status {
  color: var(--text-2);
  border-color: var(--line);
}

.call__status-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  flex-shrink: 0;
  background: currentColor;
  animation: dot-pulse 1.4s ease-in-out infinite;
}

.call--dismissed .call__status-dot {
  animation: none;
}

.call__card {
  margin-top: 18px;
  padding: 14px 16px;
  width: 100%;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-card);
  background:
    linear-gradient(180deg, rgba(255, 215, 0, 0.045) 0%, rgba(20, 19, 16, 0.84) 36%, rgba(16, 15, 13, 0.88) 100%);
  box-shadow: var(--glow-card);
  text-align: left;
}

.call__card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}

.call__source {
  font-size: 11px;
  font-weight: 500;
  color: var(--amber);
  min-width: 0;
}

.call__source-tag {
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.16em;
  color: var(--text-3);
  flex-shrink: 0;
}

.call__msg {
  margin: 8px 0 0;
  max-height: min(22dvh, 136px);
  overflow-y: auto;
  overscroll-behavior: contain;
  font-size: 13px;
  line-height: 1.72;
  color: var(--text);
  text-wrap: pretty;
}

.call__reason {
  margin: 6px 0 0;
  font-size: 11.5px;
  line-height: 1.5;
  color: var(--gold-dim);
}

.call__reply {
  margin: 6px 0 0;
  padding-top: 6px;
  border-top: 1px dashed rgba(255, 215, 0, 0.2);
  font-size: 12px;
  color: var(--gold-hi);
}

.call__quick-reject {
  margin: 10px auto 0;
  max-width: 420px;
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 6px;
}

.call__quick-btn {
  min-height: 44px;
  min-width: 44px;
  padding: 4px 10px;
  border: 1px solid rgba(255, 215, 0, 0.28);
  border-radius: var(--r-pill);
  background: rgba(20, 18, 26, 0.72);
  color: var(--text-2);
  font-size: 11px;
  cursor: pointer;
}
.call__quick-btn:hover {
  border-color: var(--gold);
  color: var(--gold);
}
.call__quick-btn:disabled {
  opacity: 0.45;
  cursor: default;
}

.call__footer {
  flex: none;
  width: 100%;
  margin-top: 18px;
}

/**
 * 动作区限宽居中：垂直堆叠 CONNECT 在上、CANCEL 在下（贴合 Amadeus 来电布局），
 * 桌面宽屏不再把 440×100 的贴图按钮拉宽，也不允许贴图与文字叠两层（DEF-05）。
 */
.call__actions {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 14px;
  width: 100%;
  max-width: 420px;
  margin: 0 auto;
  padding: 0 12px;
  box-sizing: border-box;
}

/**
 * 原版的辉光胶囊键。背景图是 440×100 的贴图，
 * 贴图本身带 4.4:1 比例与烘焙的英文，按原比例定尺、不随容器拉伸。
 */
.call__pill {
  flex: 0 0 auto;
  width: min(100%, 228px);
  max-width: 228px;
  min-width: 0;
  aspect-ratio: 440 / 100;
  height: auto;
  max-height: 52px;
  border-radius: 999px;
  display: flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  background-size: 100% 100%;
  background-repeat: no-repeat;
  transition: transform 0.15s ease-out, filter 0.15s ease-out, opacity 0.15s ease-out;
}

.call__pill:disabled {
  cursor: default;
}

.call__pill:not(:disabled):active {
  transform: scale(0.96);
}

.call__pill:focus-visible {
  outline: 2px solid var(--gold);
  outline-offset: 4px;
}

.call__pill--muted {
  opacity: 0.38;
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
  filter: drop-shadow(0 0 14px rgba(255, 196, 18, 0.24));
}

.call__pill--connect:not(:disabled):active,
.call__pill--connect.call__pill--active {
  background-image: url('@/app/assets/brand/connect-active.webp');
  filter: drop-shadow(0 0 20px rgba(255, 215, 0, 0.45));
}

.call__pill--cancel {
  color: var(--gold-dim);
  background-image: url('@/app/assets/brand/cancel.webp');
  filter: drop-shadow(0 0 10px rgba(212, 175, 55, 0.16));
}

.call__pill--cancel:not(:disabled):active,
.call__pill--cancel.call__pill--active {
  background-image: url('@/app/assets/brand/cancel-active.webp');
  filter: drop-shadow(0 0 18px rgba(220, 20, 60, 0.38));
}

@media (hover: hover) {
  .call__pill--connect:not(:disabled):hover {
    filter: brightness(1.08) drop-shadow(0 0 18px rgba(255, 215, 0, 0.38));
  }
  .call__pill--cancel:not(:disabled):hover {
    filter: brightness(1.06) drop-shadow(0 0 14px rgba(255, 185, 0, 0.28));
  }
}

.call__meta {
  margin-top: 16px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
}

.call__progress-track {
  width: min(200px, 64%);
  height: 2px;
  border-radius: 999px;
  overflow: hidden;
  background: rgba(255, 215, 0, 0.14);
}

.call__progress-fill {
  width: 100%;
  height: 100%;
  border-radius: 999px;
  transform-origin: left center;
  transform: scaleX(var(--progress, 1));
  background: linear-gradient(90deg, var(--gold-lo) 0%, var(--gold) 100%);
}

.call__progress-fill--running {
  animation: call-countdown-drain 60s linear forwards;
}

.call__countdown {
  margin: 0;
  font-size: 11px;
  letter-spacing: 0.12em;
  color: var(--text-3);
}

.call__kbd-hint {
  display: none;
  margin: 0;
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.12em;
  color: var(--text-3);
  opacity: 0.85;
}

@media (hover: hover) and (pointer: fine) {
  .call__kbd-hint {
    display: block;
  }
}

@keyframes call-glow-breathe {
  0%, 100% { opacity: 0.86; }
  50% { opacity: 1; }
}

@keyframes mark-flicker {
  0% { opacity: 0; transform: scale(0.97); }
  24% { opacity: 0.88; transform: scale(1); }
  38% { opacity: 0.42; }
  58% { opacity: 0.96; }
  74% { opacity: 0.72; }
  100% { opacity: 1; transform: scale(1); }
}

@keyframes mark-breathe {
  0%, 100% { opacity: 0.88; transform: scale(0.988); }
  50% { opacity: 1; transform: scale(1); }
}

@keyframes call-halo-wave {
  0% {
    opacity: 0.34;
    transform: scale(0.76);
  }
  70% {
    opacity: 0.1;
  }
  100% {
    opacity: 0;
    transform: scale(1.42);
  }
}

@keyframes dot-pulse {
  0%, 100% { opacity: 0.55; }
  50% { opacity: 1; }
}

@keyframes call-countdown-drain {
  from { transform: scaleX(1); }
  to { transform: scaleX(0); }
}

/* 矮屏（如 360×640 或横屏移动端）紧凑排布，保证按钮始终在一屏内 */
@media (max-height: 660px) {
  .call__frame {
    padding-top: max(8px, env(safe-area-inset-top));
    padding-bottom: max(14px, env(safe-area-inset-bottom));
  }
  .call__emblem {
    margin-top: 10px;
    min-height: 112px;
  }
  .call__mark :deep(.wordmark) {
    width: min(148px, 46vw);
  }
  .call__identity {
    margin-top: 8px;
  }
  .call__card {
    margin-top: 12px;
    padding: 11px 14px;
  }
  .call__msg {
    max-height: min(18dvh, 92px);
  }
  .call__footer {
    margin-top: 12px;
  }
  .call__actions {
    gap: 10px;
  }
  .call__meta {
    margin-top: 10px;
  }
}

@media (max-height: 500px) {
  /* Very short viewports (landscape phones 915x412 etc.): compact everything,
     never shrink/overlap the card with the actions, and allow vertical scroll
     as a last-resort fallback. */
  .call {
    overflow-y: auto;
    overflow-x: hidden;
  }
  .call__frame {
    flex: 0 0 auto;
    min-height: 100%;
    padding-top: max(6px, env(safe-area-inset-top));
    padding-bottom: max(8px, env(safe-area-inset-bottom));
    justify-content: flex-start;
  }
  .call__body {
    flex: 0 0 auto;
    justify-content: flex-start;
  }
  .call__eyebrow {
    font-size: 9px;
  }
  .call__emblem {
    margin-top: 2px;
    min-height: 78px;
    width: min(150px, 36vw);
  }
  .call__mark :deep(.wordmark) {
    width: min(132px, 30vw);
  }
  .call__halo-core {
    width: 140px;
    height: 92px;
  }
  .call__halo {
    width: 112px;
    height: 112px;
  }
  .call__identity {
    margin-top: 4px;
  }
  .call__prompt {
    font-size: 11px;
  }
  .call__name {
    margin-top: 2px;
    font-size: 18px;
  }
  .call__sub {
    margin-top: 2px;
    font-size: 10px;
  }
  .call__status {
    margin-top: 4px;
    padding: 2px 9px;
    font-size: 10px;
  }
  .call__card {
    margin-top: 6px;
    padding: 8px 12px;
  }
  .call__msg {
    margin-top: 4px;
    max-height: 44px;
    font-size: 12px;
    line-height: 1.45;
  }
  .call__footer {
    margin-top: 6px;
  }
  .call__actions {
    flex-direction: row;
    gap: 10px;
    padding: 0 6px;
  }
  .call__pill {
    flex: 0 1 164px;
    max-width: 164px;
    max-height: 44px;
  }
  .call__meta {
    margin-top: 4px;
    gap: 2px;
  }
  .call__kbd-hint {
    display: none;
  }
}

@media (min-width: 768px) {
  .call__frame {
    justify-content: center;
    gap: 24px;
  }
  .call__body {
    flex: 0 1 auto;
  }
  .call__footer {
    margin-top: 4px;
  }
}

@media (prefers-reduced-motion: reduce) {
  .call__glow,
  .call__stage,
  .call__signal-dot,
  .call__status-dot,
  .call__halo,
  .call__mark,
  .call__mark--ringing,
  .call__progress-fill--running {
    animation: none;
  }
  .call__halo {
    opacity: 0;
  }
  .call__progress-fill--running {
    transform: scaleX(var(--progress, 1));
  }
}
</style>
