<script setup lang="ts">
import { ChevronLeft, ImageIcon, X } from 'lucide-vue-next';
import { ref } from 'vue';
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
import { attachFieldFocusRepair, shouldRepairFieldFocus, focusTextField, resolveClickTarget } from '@/app/platform/inputFocus';
import { backOrChat } from '@/app/router/backButton';
import { isLegacySession } from '@/app/services/chat/legacyChatMigration';

// RINE 和舞台共用同一条连接，时间线只展示当前会话。
const router = useRouter();
const rootEl = ref<HTMLElement | null>(null);
let offFocusRepair: (() => void) | null = null;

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
  toastOnChatError: true,
  onMountedHook: () => {
    // P1-1：鼠标点输入框不聚焦（WebKitGTK/GTK IME 吞掉默认聚焦）——捕获阶段显式聚焦。
    offFocusRepair = attachFieldFocusRepair(rootEl.value);
  },
  onBeforeUnmountHook: () => {
    offFocusRepair?.();
    offFocusRepair = null;
  },
});

/** P1-1：显式聚焦输入框（只认左键）。 */
function onFieldPointer(e: Event) {
  if (!shouldRepairFieldFocus(e)) return;
  focusTextField(e.currentTarget);
}

/**
 * 输入条按下：点在输入框边框/圆角或条带内边距（事件目标是容器）时也聚焦
 * 输入框——历史页底部输入框此前鼠标点不进去只能 Tab（复测项）。
 * 按钮/图片预览/访客栅栏不处理。
 */
function onInputStripPointerDown(e: PointerEvent) {
  if (!shouldRepairFieldFocus(e)) return;
  const target = e.target as HTMLElement | null;
  if (target && target.closest && target.closest('button, input, textarea')) return;
  const hit = resolveClickTarget(target, e.clientX, e.clientY);
  const field = hit && hit.tagName === 'INPUT' ? hit : rootEl.value?.querySelector<HTMLInputElement>('.rine__field');
  if (field) focusTextField(field);
}
</script>

<template>
  <div ref="rootEl" class="rine">
    <!-- RINE 联络条：这一屏假装自己是一台命运石之门里的手机 -->
    <header class="rine__bar">
      <button class="rine__back" aria-label="返回" @click="backOrChat(router)">
        <ChevronLeft :size="26" aria-hidden="true" />
      </button>
      <!-- 立绘头像垫底、刻度环叠上：像一枚 Amadeus 终端里的联系人 -->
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
      <span class="rine__brand">RINE</span>
      <!-- 页内检索撤了（入口鸡肋、用得着的人极少）；她自己仍能通过
           search_sessions 工具搜本机原文，服务层没动 -->
      <button class="rine__act" aria-label="切换会话" @click="openSheet">会话</button>
      <button class="rine__act" @click="router.push({ name: 'session-archive' })">档案</button>
      <button class="rine__act rine__act--danger" :disabled="loadingTimeline" @click="confirmClear = true">清空</button>
    </header>

    <!-- 时间线。粘贴图片时整片区域都接住，不必先点输入框 -->
    <div ref="scroller" class="rine__scroll" @scroll.passive="onScroll" @paste="onPaste">
      <!-- 读库期间给骨架气泡而不是纯黑等待：进页第一眼就该像个聊天界面；已有缓存条目时不闪骨架 -->
      <template v-if="loadingTimeline && !entries.length">
        <div v-for="i in 3" :key="i" class="rine__ghost" :class="{ 'rine__ghost--right': i === 2 }" />
      </template>
      <template v-else-if="!loadingTimeline">
        <button v-if="!noEarlier" class="rine__earlier" :disabled="loadingEarlier" @click="loadEarlier">
          {{ loadingEarlier ? '读取中…' : '加载更早' }}
        </button>
        <p v-else-if="!entries.length" class="rine__empty">
          还没有对话。在下面说一句，故事从这里开始。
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
      <!-- 发出到首句之间的等待指示：空气泡里只闪光标（老版 webview 的
           4×20 方块光标同款语义），首句一到由上面的流式气泡无缝接棒 -->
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
      @confirm="confirmPromiseProposal"
      @dismiss="dismissPromiseProposal"
      @complete="confirmCompletionProposal"
      @dismiss-completion="dismissCompletionProposal"
    />

    <!-- 输入条：与舞台屏同一条会话续聊 -->
    <div v-if="pendingImage" class="rine__pending">
      <img :src="pendingImage" alt="待发送图片" />
      <button type="button" aria-label="移除图片" @click="pendingImage = ''">
        <X :size="15" aria-hidden="true" />
      </button>
    </div>
    <div class="rine__input" @pointerdown="onInputStripPointerDown">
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
        v-model="draft"
        class="rine__field"
        aria-label="消息内容"
        maxlength="4000"
        :placeholder="chat.isConnected ? '写点什么…' : '正在接通…'"
        :disabled="!chat.isConnected"
        @pointerdown="onFieldPointer"
        @click="onFieldPointer"
        @keydown.enter="send"
        @paste="onPaste"
      />
      <!-- 有内容时优先给送信（发送会自动打断当前播报/等待）；无内容且她占着这一轮时给「停止」 -->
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

    <AmNavDrawer />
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

    <!-- 清空是不可逆的破坏性操作：必须过一道危险确认，默认焦点在取消上 -->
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
  min-width: 0;
  overflow: hidden;
  display: flex;
  flex-direction: column;
  background: var(--bg);
}

/* ---- 联络条 ---- */
.rine__bar {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  gap: 9px;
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
/* 立绘填满圆形；图自带暗底数字雨，和终端氛围是一套的 */
.rine__face { position: absolute; inset: 0; width: 100%; height: 100%; border-radius: 50%; object-fit: cover; }
.rine__ring { position: absolute; inset: -2px; width: calc(100% + 4px); height: calc(100% + 4px); object-fit: contain; }
.rine__who { min-width: 0; }
.rine__name { font-size: 13px; color: var(--text); overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.rine__line {
  display: flex;
  align-items: center;
  gap: 5px;
  margin-top: 2px;
  font-family: var(--font-mono);
  font-size: 8px;
  letter-spacing: 0.2em;
  color: var(--text-3);
}
.rine__brand {
  margin-left: auto;
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.3em;
  color: var(--gold-dim);
}
.rine__act {
  position: relative;
  flex: none;
  padding: 3px 7px;
  margin: -3px 0;
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: var(--ls-hud);
  color: var(--text-2);
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
}
.rine__act::before { content: ''; position: absolute; inset: -9px -4px; }
/* 破坏性入口用绯红降半档：可辨认但不抢戏 */
.rine__act--danger { border-color: rgba(220, 20, 60, 0.45); color: var(--crimson); }
.rine__act:disabled { opacity: 0.4; }
.rine__act:active { filter: brightness(0.8); }
@media (max-width: 380px) {
  .rine__bar { gap: 6px; }
  .rine__brand { display: none; }
  .rine__who { flex: 1; }
}

.rine__empty { margin: 40px 20px; text-align: center; font-size: 12px; color: var(--text-3); line-height: 1.9; }

/* ---- 时间线 ---- */
.rine__scroll {
  flex: 1;
  min-width: 0;
  min-height: 0;
  overflow-x: hidden;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 12px 14px;
}
/* 骨架气泡：扫光节奏对齐 AmSkeleton（1.3s），左右交替像一段真对话 */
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
/* 检索跳转落点：闪一下金框让人看见落在哪 */
.rine__msg--flash :deep(.rb__bubble) {
  box-shadow: 0 0 0 1px var(--gold), 0 0 14px rgba(255, 215, 0, 0.35);
}

.rine__inner-os {
  flex: none;
  padding: 2px 14px 6px;
  pointer-events: none;
}

/* ---- 输入条 ---- */
.rine__pending {
  position: relative;
  flex: none;
  margin: 8px 16px;
  width: 60px;
  height: 60px;
}
.rine__pending img { width: 100%; height: 100%; object-fit: cover; border-radius: 2px; }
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
}
.rine__attach {
  flex: 0 0 38px;
  display: grid;
  place-items: center;
  border: 1px solid var(--line);
  border-radius: 50%;
  color: var(--gold-dim);
}
.rine__attach:disabled { opacity: 0.4; }
.rine__input {
  flex: 0 0 auto;
  display: flex;
  gap: 8px;
  padding: 9px 12px;
  border-top: 1px solid var(--line);
  background: var(--bg-bar);
  /* 命中兜底：整个输入条整块吃掉指针事件，圆角/边框处由 inputFocus 几何解析聚焦输入框 */
  position: relative;
  z-index: 1;
  cursor: text;
}
.rine__input .rine__attach, .rine__input .rine__send { cursor: pointer; }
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
  font-size: 13px;
  outline: none;
}
.rine__field::placeholder { color: var(--text-3); }
.rine__field:focus { border-color: var(--gold-dim); }
.rine__field:disabled { opacity: 0.55; }
.rine__send {
  flex: 0 0 auto;
  padding: 0 16px;
  border-radius: var(--r-badge);
  background: var(--gold);
  color: var(--bg-bar);
  font-family: var(--font-mono);
  font-size: 11px;
  letter-spacing: 0.18em;
}
.rine__send:disabled { opacity: 0.4; }
.rine__send:active { filter: brightness(0.85); }
/* 停止是打断她，不是破坏性操作：描边绯红、不填充 */
.rine__send--stop {
  background: transparent;
  border: 1px solid var(--crimson);
  color: var(--crimson);
}
</style>
