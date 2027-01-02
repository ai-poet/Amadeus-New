<script setup lang="ts">
import { ChevronLeft, ImageIcon, X } from 'lucide-vue-next';
import { nextTick, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import faceImg from '@/app/assets/ui/avatar-kurisu.webp';
import ringImg from '@/app/assets/ui/avatar-ring.webp';
import { AmDialog, AmNavDrawer, AmStatusDot } from '@/app/components/am';
import ImageLightbox from '@/app/components/chat/ImageLightbox.vue';
import MemorySourcesCard from '@/app/components/chat/MemorySourcesCard.vue';
import RineBubble from '@/app/components/chat/RineBubble.vue';
import SessionSheet from '@/app/components/chat/SessionSheet.vue';
import PromiseProposalBar from '@/app/components/notebook/PromiseProposalBar.vue';
import InnerOsBubble from '@/app/components/stage/InnerOsBubble.vue';
import { useRineChat } from '@/app/composables/useRineChat';
import { clockOf, dayOf } from '@/app/platform/format';
import { attachFieldFocusRepair, shouldRepairFieldFocus, focusTextField } from '@/app/platform/inputFocus';
import { dialogFocusSeq } from '@/app/platform/nsgoDesktopBridge';
import { backOrChat } from '@/app/router/backButton';
import { isLegacySession } from '@/app/services/chat/legacyChatMigration';

const props = withDefaults(
  defineProps<{
    /** 桌宠透明小组件的对话态：窄窗、无返回按钮、输入框自聚焦。 */
    compact?: boolean;
  }>(),
  { compact: false },
);

const router = useRouter();
const inputEl = ref<HTMLInputElement | null>(null);
let offFocusRepair: (() => void) | null = null;

function focusInput() {
  focusTextField(inputEl.value);
}

const {
  auth,
  chat,
  device,
  previewSrc,
  draft,
  pendingImage,
  fileInput,
  processing,
  selectImage,
  openImagePicker,
  onPaste,
  sheetOpen,
  sheetLoading,
  sheetError,
  switching,
  rows,
  openSheet,
  switchSession,
  entries,
  loadingTimeline,
  noEarlier,
  loadingEarlier,
  scroller,
  onScroll,
  loadEarlier,
  typing,
  typingText,
  busy,
  newDay,
  send,
  onRegenerate,
  onRetone,
  retoneTagFor,
  recallSourcesFor,
  memorySourcesEnabled,
  innerOsText,
  promiseProposal,
  completionProposal,
  confirmPromiseProposal,
  dismissPromiseProposal,
  confirmCompletionProposal,
  dismissCompletionProposal,
  confirmClear,
  clearing,
  clearAll,
} = useRineChat({
  onMountedHook: async () => {
    if (props.compact) {
      // 对话态展开后直接把焦点交给输入框；输入框暂时禁用（连接中）时也能先聚焦外层。
      offFocusRepair = attachFieldFocusRepair(scroller.value?.parentElement as HTMLElement | null);
      await nextTick();
      focusInput();
    }
  },
  onBeforeUnmountHook: () => {
    offFocusRepair?.();
    offFocusRepair = null;
  },
});

function setPendingImage(dataUrl: string) {
  pendingImage.value = dataUrl;
}
defineExpose({ setPendingImage, focusInput });

/** P1-1：显式聚焦（WebKitGTK 默认 mousedown 聚焦可能不生效）。 */
function onInputPointer(e: Event) {
  if (!shouldRepairFieldFocus(e)) return;
  focusTextField(e.currentTarget);
}

watch(dialogFocusSeq, (seq) => {
  if (seq > 0) {
    void nextTick(() => focusInput());
  }
});
</script>

<template>
  <div class="rine" :class="{ 'rine--compact': compact }">
    <header class="rine__bar">
      <button v-if="!compact" class="rine__back" aria-label="返回" @click="backOrChat(router)">
        <ChevronLeft :size="26" aria-hidden="true" />
      </button>
      <div class="rine__avatar" aria-hidden="true">
        <img class="rine__face" :src="faceImg" alt="" />
        <img class="rine__ring" :src="ringImg" alt="" />
      </div>
      <div class="rine__who">
        <div class="rine__name">{{ device.agentName || '牧濑红莉栖' }}</div>
        <div class="rine__line">
          <AmStatusDot :tone="chat.isConnected ? 'teal' : 'off'" />
          <span>{{ chat.isConnected ? 'ONLINE' : 'OFFLINE' }}</span>
        </div>
      </div>
      <span v-if="!compact" class="rine__brand">RINE</span>
      <button class="rine__act" aria-label="切换会话" @click="openSheet">会话</button>
      <button v-if="!compact" class="rine__act" @click="router.push({ name: 'session-archive' })">档案</button>
      <button v-if="!compact" class="rine__act rine__act--danger" :disabled="loadingTimeline" @click="confirmClear = true">清空</button>
    </header>

    <div ref="scroller" class="rine__scroll" @scroll.passive="onScroll" @paste="onPaste">
      <template v-if="loadingTimeline && !entries.length">
        <div v-for="i in 3" :key="i" class="rine__ghost" :class="{ 'rine__ghost--right': i === 2 }" />
      </template>
      <template v-else-if="!loadingTimeline">
        <button v-if="!noEarlier" class="rine__earlier" :disabled="loadingEarlier" @click="loadEarlier">
          {{ loadingEarlier ? '读取中…' : '加载更早' }}
        </button>
        <p v-else-if="!entries.length" class="rine__empty">
          还没有对话。在下面说一句，或直接拖一张图片进来。
        </p>
      </template>

      <template v-for="(e, i) in entries" :key="`${e.role}-${e.at}-${i}`">
        <div v-if="newDay(i)" class="rine__day">◆ {{ dayOf(e.at) }}</div>
        <RineBubble
          :role="e.role"
          :text="e.text"
          :markdown="e.role === 'assistant' && !isLegacySession(e.sessionId)"
          :regenerable="e.role === 'assistant' && i === entries.length - 1 && !typing && !busy"
          :retonable="e.role === 'assistant' && Boolean(e.text.trim()) && !typing"
          :retone-tag="retoneTagFor(e)"
          @regenerate="onRegenerate"
          @retone="onRetone(e, i === entries.length - 1)"
          :image="e.image"
          @preview="previewSrc = $event"
          :time="clockOf(e.at)"
          :data-at="e.at"
          :user-avatar="auth.user?.avatar"
          :user-name="auth.displayName"
          :agent-avatar="faceImg"
          :agent-name="device.agentName"
          class="rine__msg"
        />
        <MemorySourcesCard
          v-if="!typing && !busy && recallSourcesFor(e, i === entries.length - 1).length"
          :sources="recallSourcesFor(e, i === entries.length - 1)"
          :enabled="memorySourcesEnabled"
          @open-memory="router.push({ name: 'memory' })"
        />
      </template>

      <RineBubble
        v-if="typing"
        role="assistant"
        :text="typingText"
        markdown
        @preview="previewSrc = $event"
        typing
        :agent-avatar="faceImg"
        :agent-name="device.agentName"
        class="rine__msg"
      />
      <RineBubble
        v-else-if="chat.awaitingReply"
        role="assistant"
        text=""
        typing
        :agent-avatar="faceImg"
        :agent-name="device.agentName"
        class="rine__msg"
      />
    </div>

    <div v-if="innerOsText" class="rine__inner-os">
      <InnerOsBubble :text="innerOsText" compact />
    </div>

    <PromiseProposalBar
      :candidate="promiseProposal"
      :completion="completionProposal"
      :compact="compact"
      @confirm="confirmPromiseProposal"
      @dismiss="dismissPromiseProposal"
      @complete="confirmCompletionProposal"
      @dismiss-completion="dismissCompletionProposal"
    />

    <div v-if="pendingImage" class="rine__pending">
      <img :src="pendingImage" alt="待发送图片" />
      <button type="button" aria-label="移除图片" @click="pendingImage = ''">
        <X :size="15" aria-hidden="true" />
      </button>
    </div>
    <div class="rine__input">
      <input
        ref="fileInput"
        type="file"
        accept="image/png,image/jpeg,image/webp,image/gif"
        hidden
        aria-label="选择图片"
        @change="selectImage"
      />
      <button
        type="button"
        class="rine__attach"
        title="发图"
        aria-label="发图"
        :disabled="processing"
        @click="openImagePicker()"
      >
        <ImageIcon :size="18" aria-hidden="true" />
      </button>
      <input
        ref="inputEl"
        v-model="draft"
        class="rine__field"
        aria-label="消息内容"
        maxlength="4000"
        :placeholder="chat.isConnected ? (compact ? '写点什么…' : '写点什么…（支持拖入或粘贴图片）') : '正在接通…'"
        :disabled="!chat.isConnected"
        @pointerdown="onInputPointer"
        @click="onInputPointer"
        @keydown.enter="send"
        @paste="onPaste"
      />
      <button
        v-if="draft.trim() || pendingImage"
        class="rine__send"
        :disabled="!chat.isConnected || processing"
        @click="send"
      >{{ processing ? '处理中…' : '送信' }}</button>
      <button v-else-if="busy" class="rine__send rine__send--stop" @click="chat.abort()">停止</button>
      <button
        v-else
        class="rine__send"
        disabled
      >{{ processing ? '处理中…' : '送信' }}</button>
    </div>

    <AmNavDrawer v-if="!compact" />
    <SessionSheet
      :open="sheetOpen"
      :sessions="rows"
      :active-id="chat.sessionId"
      :loading="sheetLoading"
      :error="sheetError"
      :switching="switching"
      @close="sheetOpen = false"
      @select="switchSession"
      @create="switchSession()"
      @retry="openSheet"
    />
    <ImageLightbox :open="!!previewSrc" :src="previewSrc" @close="previewSrc = ''" />

    <AmDialog
      :open="confirmClear"
      title="清空聊天记录"
      message="将删除本机与云端保存的全部对话记录（时间线与检索都会清空），无法恢复。她的长期记忆不受影响。"
      confirm-text="清空"
      danger
      :loading="clearing"
      @confirm="clearAll"
      @cancel="confirmClear = false"
    />
  </div>
</template>

<style scoped>
.rine {
  height: 100%;
  max-height: 100%;
  min-width: 0;
  min-height: 0;
  overflow: hidden;
  display: flex;
  flex-direction: column;
  background: var(--bg);
  box-sizing: border-box;
}
/* 桌宠小组件对话态：固定顶栏 + 中间独立滚动 + 底部固定输入栏，暗金浮窗质感 */
.rine--compact {
  background: #0a090e;
}
.rine--compact .rine__bar {
  gap: 8px;
  padding: 10px 12px 9px;
  background: linear-gradient(180deg, rgba(28, 23, 17, 0.94) 0%, rgba(12, 11, 16, 0.96) 100%);
  border-bottom: 1px solid rgba(255, 215, 0, 0.22);
}
.rine--compact .rine__avatar {
  width: 28px;
  height: 28px;
  margin-right: 0;
}
.rine--compact .rine__who { flex: 1; }
.rine--compact .rine__name { font-size: 13px; font-weight: 600; }
.rine--compact .rine__act {
  padding: 4px 10px;
  font-size: 10.5px;
  border-color: rgba(255, 215, 0, 0.28);
  border-radius: var(--r-pill);
  background: rgba(255, 215, 0, 0.05);
  color: var(--gold-dim);
}
.rine--compact .rine__scroll {
  padding: 12px 10px 14px;
  gap: 11px;
  scrollbar-width: thin;
  scrollbar-color: rgba(212, 175, 55, 0.34) transparent;
}
.rine--compact .rine__scroll::-webkit-scrollbar {
  width: 5px;
}
.rine--compact .rine__scroll::-webkit-scrollbar-track {
  background: transparent;
}
.rine--compact .rine__scroll::-webkit-scrollbar-thumb {
  background: rgba(212, 175, 55, 0.32);
  border-radius: 999px;
}
.rine--compact .rine__scroll::-webkit-scrollbar-thumb:hover {
  background: rgba(255, 215, 0, 0.55);
}
.rine--compact :deep(.rb) {
  max-width: 90%;
  gap: 7px;
}
.rine--compact :deep(.rb__bubble) {
  padding: 7px 11px;
  font-size: 12.5px;
  line-height: 1.62;
  border-radius: 4px;
}
.rine--compact .rine__input {
  padding: 9px 10px 10px;
  gap: 7px;
  align-items: center;
  background: rgba(14, 12, 18, 0.98);
  border-top: 1px solid rgba(255, 215, 0, 0.2);
}
.rine--compact .rine__attach {
  flex: 0 0 34px;
  height: 34px;
  border-color: rgba(255, 215, 0, 0.26);
  background: rgba(255, 215, 0, 0.04);
}
.rine--compact .rine__field {
  height: 36px;
  padding: 0 13px;
  border-radius: 18px;
  border-color: rgba(255, 215, 0, 0.24);
  background: #141219;
  font-size: 13px;
}
.rine--compact .rine__send {
  height: 36px;
  padding: 0 14px;
  border-radius: 18px;
  background: var(--grad-cta);
  color: #0b090e;
  font-size: 11.5px;
  letter-spacing: 0.1em;
}
.rine--compact .rine__send--stop {
  background: var(--crimson);
  color: #fff;
}

.rine__bar {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px 9px;
  border-bottom: 1px solid var(--gold-dim);
}
.rine__back {
  display: grid;
  place-items: center;
  flex: 0 0 44px;
  height: 44px;
  margin: -7px -6px -7px -10px;
  color: var(--gold);
}
.rine__back:active { opacity: 0.6; }
.rine__avatar {
  position: relative;
  width: 30px;
  height: 30px;
  flex: 0 0 auto;
  border-radius: 50%;
  background: radial-gradient(circle, var(--bg-warm) 0%, var(--bg-bar) 70%);
}
.rine__face { position: absolute; inset: 0; width: 100%; height: 100%; border-radius: 50%; object-fit: cover; }
.rine__ring { position: absolute; inset: -2px; width: calc(100% + 4px); height: calc(100% + 4px); object-fit: contain; }
.rine__who { min-width: 0; }
.rine__name { font-size: 13.5px; font-weight: 500; color: var(--text-hi); overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.rine__line {
  display: flex;
  align-items: center;
  gap: 5px;
  margin-top: 2px;
  font-family: var(--font-mono);
  font-size: 9.5px;
  letter-spacing: 0.16em;
  color: var(--text-2);
}
.rine__brand {
  margin-left: auto;
  font-family: var(--font-mono);
  font-size: 10.5px;
  letter-spacing: 0.26em;
  color: var(--gold-dim);
}
.rine__icon-act {
  display: grid;
  place-items: center;
  width: 30px;
  height: 30px;
  flex: 0 0 auto;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  color: var(--text-2);
  cursor: pointer;
  transition: border-color var(--t-fast) ease-out, color var(--t-fast) ease-out, background-color var(--t-fast) ease-out, transform var(--t-fast) ease-out;
}
@media (hover: hover) {
  .rine__icon-act:hover {
    border-color: var(--gold-dim);
    color: var(--gold);
    background: rgba(255, 215, 0, 0.06);
  }
}
.rine__icon-act:active { transform: scale(0.95); }
.rine__act {
  position: relative;
  flex: none;
  padding: 4px 8px;
  margin: -3px 0;
  font-family: var(--font-mono);
  font-size: 10.5px;
  letter-spacing: var(--ls-hud);
  color: var(--text-2);
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  cursor: pointer;
  transition: border-color var(--t-fast) ease-out, color var(--t-fast) ease-out, background-color var(--t-fast) ease-out, transform var(--t-fast) ease-out;
}
.rine__act::before { content: ''; position: absolute; inset: -9px -4px; }
@media (hover: hover) {
  .rine__act:not(:disabled):hover {
    border-color: var(--gold-dim);
    color: var(--gold);
    background: rgba(255, 215, 0, 0.06);
  }
  .rine__act--danger:not(:disabled):hover {
    border-color: var(--crimson);
    color: var(--crimson);
    background: rgba(220, 20, 60, 0.08);
  }
}
.rine__act--danger { border-color: rgba(220, 20, 60, 0.5); color: var(--crimson); }
.rine__act:disabled { opacity: 0.4; cursor: not-allowed; }
.rine__act:not(:disabled):active { transform: scale(0.95); }
@media (max-width: 380px) {
  .rine__bar { gap: 6px; }
  .rine__brand { display: none; }
  .rine__who { flex: 1; }
}

.rine__empty { margin: 40px 20px; text-align: center; font-size: 13px; color: var(--text-2); line-height: 1.75; text-wrap: pretty; }

.rine__scroll {
  flex: 1 1 0;
  min-width: 0;
  min-height: 0;
  overflow-x: hidden;
  overflow-y: auto;
  overscroll-behavior: contain;
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 14px;
}
.rine__ghost {
  width: 58%;
  height: 40px;
  border-radius: 2px;
  align-self: flex-start;
  background: linear-gradient(100deg, var(--surface-card) 40%, rgba(255, 215, 0, 0.07) 50%, var(--surface-card) 60%);
  background-size: 220% 100%;
  animation: rine-ghost 1.3s linear infinite;
}
.rine__ghost--right { align-self: flex-end; width: 44%; }
@keyframes rine-ghost {
  to { background-position: -120% 0; }
}
@media (prefers-reduced-motion: reduce) {
  .rine__ghost { animation: none; }
}

.rine__earlier {
  align-self: center;
  padding: 5px 14px;
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: var(--ls-hud);
  color: var(--gold-dim);
  border: 1px solid var(--line);
  border-radius: var(--r-pill);
}
.rine__earlier:disabled { opacity: 0.5; }
.rine__day {
  align-self: center;
  margin: 4px 0 0;
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.24em;
  color: var(--gold-dim);
}
.rine__msg { min-width: 0; overflow-wrap: anywhere; }
@media (prefers-reduced-motion: no-preference) {
  .rine__msg { animation: rine-in 120ms ease both; }
}
@keyframes rine-in {
  from { opacity: 0; transform: translateY(3px); }
}

.rine__inner-os {
  flex: none;
  padding: 2px 12px 6px;
  pointer-events: none;
}

.rine__pending {
  position: relative;
  flex: none;
  margin: 8px 16px;
  width: 60px;
  height: 60px;
}
.rine__pending img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  border-radius: var(--r-badge);
  outline: 1px solid rgba(255, 255, 255, 0.1);
  outline-offset: -1px;
}
.rine__pending button {
  position: absolute;
  top: -8px;
  right: -12px;
  width: 26px;
  height: 26px;
  display: grid;
  place-items: center;
  background: var(--bg-bar);
  border: 1px solid var(--gold-dim);
  border-radius: 50%;
  cursor: pointer;
}
.rine__attach {
  flex: 0 0 38px;
  display: grid;
  place-items: center;
  border: 1px solid var(--line);
  border-radius: 50%;
  color: var(--gold-dim);
  cursor: pointer;
  transition: border-color var(--t-fast) ease-out, color var(--t-fast) ease-out, transform var(--t-fast) ease-out;
}
@media (hover: hover) {
  .rine__attach:not(:disabled):hover {
    border-color: var(--gold);
    color: var(--gold);
  }
}
.rine__attach:not(:disabled):active { transform: scale(0.95); }
.rine__attach:disabled { opacity: 0.4; cursor: not-allowed; }
.rine__input {
  flex: 0 0 auto;
  display: flex;
  gap: 8px;
  padding: 10px 12px;
  border-top: 1px solid var(--line);
  background: var(--bg-bar);
}
.rine__field {
  flex: 1;
  min-width: 0;
  height: 38px;
  padding: 0 14px;
  border: 1px solid var(--line);
  border-radius: 19px;
  background: var(--surface);
  color: var(--text);
  font-family: inherit;
  font-size: 13.5px;
  outline: none;
  transition: border-color var(--t-fast) ease-out, box-shadow var(--t-fast) ease-out;
}
@media (hover: none) and (pointer: coarse) {
  .rine__field { font-size: 16px; }
}
.rine__field::placeholder { color: var(--text-3); }
.rine__field:focus {
  border-color: var(--gold);
  box-shadow: 0 0 0 3px rgba(255, 215, 0, 0.14);
}
.rine__field:disabled { opacity: 0.55; }
.rine__send {
  flex: 0 0 auto;
  padding: 0 16px;
  border-radius: var(--r-card);
  background: var(--gold);
  color: var(--bg-bar);
  font-family: var(--font-mono);
  font-size: 11.5px;
  font-weight: 700;
  letter-spacing: 0.14em;
  cursor: pointer;
  transition: filter var(--t-fast) ease-out, transform var(--t-fast) ease-out;
}
@media (hover: hover) {
  .rine__send:not(:disabled):hover { filter: brightness(1.06); }
}
.rine__send:disabled { opacity: 0.4; cursor: not-allowed; }
.rine__send:not(:disabled):active { transform: scale(0.96); filter: brightness(0.88); }
.rine__send--stop {
  background: transparent;
  border: 1px solid var(--crimson);
  color: var(--crimson);
}
</style>
