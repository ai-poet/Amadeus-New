<script setup lang="ts">
import { ChevronLeft, ImageIcon, PanelRightClose, Volume2, VolumeX, X } from 'lucide-vue-next';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import { agentApi } from '@/app/api';
import faceImg from '@/app/assets/ui/avatar-kurisu.webp';
import ringImg from '@/app/assets/ui/avatar-ring.webp';
import { AmDialog, AmNavDrawer, AmStatusDot } from '@/app/components/am';
import ImageLightbox from '@/app/components/chat/ImageLightbox.vue';
import RineBubble from '@/app/components/chat/RineBubble.vue';
import SessionSheet from '@/app/components/chat/SessionSheet.vue';
import { useChatImage } from '@/app/composables/useChatImage';
import { useTypewriter } from '@/app/composables/useTypewriter';
import { toast } from '@/app/platform/feedback';
import { attachFieldFocusRepair, focusTextField } from '@/app/platform/inputFocus';
import { clockOf, dayOf } from '@/app/platform/format';
import { unwrapPaged } from '@/app/platform/http';
import { prepareChatImage } from '@/app/platform/image';
import {
  dialogFocusSeq,
  isImagePickedFile,
  onDroppedFiles,
  readDroppedFile,
} from '@/app/platform/nsgoDesktopBridge';
import { activeBackendState } from '@/app/platform/nsgoProviders';
import { backOrChat } from '@/app/router/backButton';
import { clearChatRecords } from '@/app/services/chat/clearRecords';
import { findMatchingTimelineEntry, mergeTimelineEntries } from '@/app/services/chat/chatHistory';
import {
  restoreSessionImages,
  toHistoryMessages,
  toSessionEntries,
  toSessionMessages,
} from '@/app/services/chat/historyMapping';
import { isLegacySession, migrateLegacyChat } from '@/app/services/chat/legacyChatMigration';
import { loadHistory as loadLocalHistory } from '@/app/services/chat/localHistory';
import { mergeSessionRows, type SessionRow } from '@/app/services/chat/sessionList';
import {
  listLocalSessions,
  markAssistantReplaced,
  onCrossWindowSessionMessage,
  readSessionEntries,
  type SessionLogEntry,
} from '@/app/services/memory/sessionLog';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmChatStore } from '@/app/stores/chat';
import { useAmDeviceStore } from '@/app/stores/device';

const props = withDefaults(
  defineProps<{
    embedded?: boolean;
    /** 桌宠透明小组件的对话态：窄窗、无返回按钮、输入框自聚焦。 */
    compact?: boolean;
  }>(),
  { embedded: false, compact: false },
);

const emit = defineEmits<{
  collapse: [];
}>();

const router = useRouter();
const auth = useAmAuthStore();
const chat = useAmChatStore();
const device = useAmDeviceStore();
const previewSrc = ref('');

// In embedded desktop dual-pane mode, allow voice replies by default (when provider supports TTS)
// so Kurisu speaks and lip-syncs beside the chat pane; user can mute with one click.
const muteVoiceReply = ref(!props.embedded);
const effectiveSuppressTts = computed(() => {
  if (!props.embedded) return true;
  if (!activeBackendState.supportsTts) return true;
  return muteVoiceReply.value;
});

// ---------------------------------------------------------------- 会话切换

const sheetOpen = ref(false);
const sheetLoading = ref(false);
const sheetError = ref('');
const switching = ref(false);
const rows = ref<SessionRow[]>([]);

async function prepareHistory() {
  const agentId = device.activeAgentId || await device.ensureAgent();
  if (auth.isLoggedIn && auth.userId) await migrateLegacyChat(auth.userId, agentId);
  return agentId;
}

async function openSheet() {
  sheetOpen.value = true;
  if (sheetLoading.value) return;
  sheetLoading.value = true;
  sheetError.value = '';
  try {
    const agentId = await prepareHistory();
    const local = await listLocalSessions(60);
    const server = await agentApi.sessions(agentId, 1, 50).then(unwrapPaged).catch((error) => {
      if (!local.length) throw error;
      return [];
    });
    rows.value = mergeSessionRows(server, local, chat.sessionId);
  } catch (error) {
    sheetError.value = error instanceof Error && error.message ? error.message : '读取会话列表失败';
  } finally {
    sheetLoading.value = false;
  }
}

async function loadServerEntries(agentId: string, sessionId: string): Promise<SessionLogEntry[]> {
  const history = await agentApi.history(agentId, sessionId).catch(() => []);
  return toSessionEntries(toHistoryMessages(history ?? []), sessionId).sort((a, b) => a.at - b.at);
}

async function loadMessages(sessionId: string): Promise<SessionLogEntry[]> {
  if (isLegacySession(sessionId)) return readSessionEntries(sessionId, PAGE);
  const agentId = await device.ensureAgent();
  const server = await loadServerEntries(agentId, sessionId);
  return server.length ? server : readSessionEntries(sessionId);
}

function busyForSwitch(): boolean {
  if (!busy.value) return false;
  toast('她正在回复，稍后再切换');
  return true;
}

async function switchSession(sessionId?: string) {
  if (sessionId === '' || switching.value || busyForSwitch()) return;
  switching.value = true;
  try {
    if (sessionId === undefined) {
      await chat.newSession();
      resetEntries([], true);
      sheetOpen.value = false;
      toast('已新建会话', 'success');
      return;
    }

    const list = await loadMessages(sessionId);
    if (!list.length) {
      toast('这个会话没有留下内容');
      return;
    }
    if (busyForSwitch()) return;
    await chat.openSession(sessionId, toSessionMessages(list));
    resetEntries(list, !isLegacySession(sessionId) || list.length < PAGE);
    sheetOpen.value = false;
    stickToBottom.value = true;
    await scrollToBottom();
    const title = rows.value.find((s) => s.sessionId === sessionId)?.title;
    toast(`已切换到「${title || '未命名会话'}」`, 'success');
  } catch (error) {
    const fallback = sessionId ? '切换会话失败，请重试' : '新建会话失败，请重试';
    toast(error instanceof Error && error.message ? error.message : fallback, 'error');
  } finally {
    switching.value = false;
  }
}

// ---------------------------------------------------------------- 时间线

const PAGE = 120;

const entries = ref<SessionLogEntry[]>([]);
const loadingTimeline = ref(true);
const noEarlier = ref(false);
const loadingEarlier = ref(false);
const scroller = ref<HTMLElement | null>(null);
const stickToBottom = ref(true);
let scrollRaf1 = 0;
let scrollRaf2 = 0;
let scrollSeq = 0;
let unmounted = false;

const keyOf = (e: SessionLogEntry) => `${e.at}|${e.role}|${e.text}`;
const seen = new Set<string>();
let timelineVersion = 0;

function cancelScheduledScroll() {
  if (typeof cancelAnimationFrame === 'undefined') return;
  if (scrollRaf1) {
    cancelAnimationFrame(scrollRaf1);
    scrollRaf1 = 0;
  }
  if (scrollRaf2) {
    cancelAnimationFrame(scrollRaf2);
    scrollRaf2 = 0;
  }
}

function applyScrollToBottom() {
  const el = scroller.value;
  if (el) el.scrollTop = el.scrollHeight;
}

async function scrollToBottom() {
  const seq = ++scrollSeq;
  cancelScheduledScroll();
  await nextTick();
  if (unmounted || seq !== scrollSeq) return;
  applyScrollToBottom();
  if (typeof requestAnimationFrame === 'function') {
    scrollRaf1 = requestAnimationFrame(() => {
      scrollRaf1 = 0;
      if (unmounted || seq !== scrollSeq) return;
      applyScrollToBottom();
      scrollRaf2 = requestAnimationFrame(() => {
        scrollRaf2 = 0;
        if (unmounted || seq !== scrollSeq) return;
        applyScrollToBottom();
      });
    });
  }
}

function onScroll() {
  if (loadingTimeline.value || loadingEarlier.value) return;
  stickToBottom.value = nearBottom();
}

function resetEntries(list: SessionLogEntry[], noMore: boolean) {
  timelineVersion += 1;
  loadingTimeline.value = false;
  entries.value = list;
  seen.clear();
  for (const e of list) seen.add(keyOf(e));
  noEarlier.value = noMore;
}

function append(list: SessionLogEntry[]) {
  for (const e of list) {
    if (e.role === 'user' && e.text !== '[语音输入]') {
      const idx = entries.value.findIndex(
        (old) => old.at === e.at && old.role === 'user' && old.text === '[语音输入]',
      );
      if (idx !== -1) {
        seen.delete(keyOf(entries.value[idx]));
        entries.value.splice(idx, 1);
      }
    }
    const k = keyOf(e);
    if (seen.has(k)) continue;
    const nearIdx = findMatchingTimelineEntry(entries.value, e);
    if (nearIdx !== -1) {
      const prev = entries.value[nearIdx];
      if (e.text.length > prev.text.length || (e.image && !prev.image)) {
        seen.delete(keyOf(prev));
        const merged: SessionLogEntry = {
          ...prev,
          text: e.text.length >= prev.text.length ? e.text : prev.text,
          ...(e.image || prev.image ? { image: e.image || prev.image } : {}),
        };
        entries.value[nearIdx] = merged;
        seen.add(keyOf(merged));
      }
      continue;
    }
    seen.add(k);
    entries.value.push(e);
  }
}

function currentSessionStoreEntries(sessionId: string): SessionLogEntry[] {
  return mergeTimelineEntries([], chat.messages, { sessionId });
}

async function loadInitial() {
  const sessionId = chat.sessionId;
  const initialVersion = timelineVersion;
  const seeded = currentSessionStoreEntries(sessionId);
  if (seeded.length && !entries.value.length) {
    append(seeded);
    entries.value.sort((a, b) => a.at - b.at);
    stickToBottom.value = true;
    void scrollToBottom();
  }
  const agentId = await prepareHistory().catch(() => '');
  if (unmounted || initialVersion !== timelineVersion || sessionId !== chat.sessionId || switching.value) return;
  const legacy = isLegacySession(sessionId);
  if (!legacy && chat.messages.some((m) => m.id.startsWith('h-') && !m.hydrated)) {
    resetEntries(toSessionEntries(chat.messages, sessionId), true);
  } else {
    const version = ++timelineVersion;
    loadingTimeline.value = true;
    try {
      const list = await readSessionEntries(sessionId, PAGE);
      if (unmounted || version !== timelineVersion || sessionId !== chat.sessionId) return;
      noEarlier.value = list.length < PAGE;
      const local = list.length
        ? list
        : loadLocalHistory(auth.userId, chat.chatAgentId).filter((m) => (m.sessionId ?? '') === sessionId);
      const source = !legacy && !local.length && agentId && sessionId
        ? await loadServerEntries(agentId, sessionId)
        : local;
      if (unmounted || version !== timelineVersion || sessionId !== chat.sessionId) return;
      const earliestAt = source.length && !noEarlier.value ? source[0].at : undefined;
      const merged = mergeTimelineEntries(
        restoreSessionImages(source, chat.messages),
        chat.messages,
        {
          sessionId,
          minStoreAt: earliestAt !== undefined ? earliestAt - 120_000 : undefined,
        },
      );
      entries.value = merged;
      seen.clear();
      for (const e of merged) seen.add(keyOf(e));
    } finally {
      if (version === timelineVersion) loadingTimeline.value = false;
    }
  }
  if (unmounted) return;
  stickToBottom.value = true;
  await scrollToBottom();

  const resolvedAgentId = (agentId || device.activeAgentId || chat.agentId).trim();
  if (resolvedAgentId && !legacy && (!entries.value.length || chat.historySyncedAgentId !== resolvedAgentId)) {
    void chat.syncCloudHistory(resolvedAgentId);
  }
}

async function loadEarlier() {
  if (loadingEarlier.value || noEarlier.value) return;
  loadingEarlier.value = true;
  try {
    const oldest = entries.value[0]?.at;
    const version = timelineVersion;
    const sessionId = chat.sessionId;
    const older = await readSessionEntries(sessionId, PAGE, oldest);
    if (version !== timelineVersion || sessionId !== chat.sessionId) return;
    if (older.length < PAGE) noEarlier.value = true;
    if (!older.length) return;
    const el = scroller.value;
    const beforeH = el?.scrollHeight ?? 0;
    const fresh = restoreSessionImages(older, chat.messages, oldest).filter((e) => !seen.has(keyOf(e)));
    fresh.forEach((e) => seen.add(keyOf(e)));
    entries.value = [...fresh, ...entries.value];
    await nextTick();
    if (el) el.scrollTop += el.scrollHeight - beforeH;
  } finally {
    loadingEarlier.value = false;
  }
}

watch(
  () => device.activeAgentId || chat.agentId,
  (id) => {
    if (!id) return;
    chat.hydrate(id);
  },
  { immediate: true },
);

watch([() => device.activeAgentId, () => chat.sessionId], ([, sessionId]) => {
  if (sessionId && !switching.value) void loadInitial();
}, { immediate: true });

function nearBottom(): boolean {
  const el = scroller.value;
  if (!el) return true;
  return el.scrollHeight - el.scrollTop - el.clientHeight < 80;
}

watch(
  () => {
    const last = chat.messages[chat.messages.length - 1];
    return [
      chat.messages.length,
      last?.id,
      last?.text.length ?? 0,
      last?.pending ? 1 : 0,
      chat.awaitingReply ? 1 : 0,
    ].join('|');
  },
  async () => {
    if (switching.value) return;
    const follow = stickToBottom.value || nearBottom();
    const earliestAt = entries.value.length && !noEarlier.value ? entries.value[0].at : undefined;
    const tailAt = entries.value[entries.value.length - 1]?.at ?? 0;
    const minAt = earliestAt !== undefined ? Math.min(earliestAt, tailAt) - 120_000 : tailAt - 120_000;
    for (const m of chat.messages) {
      if (m.pending || (!m.text && !m.image)) continue;
      if (chat.sessionId && m.sessionId && m.sessionId !== chat.sessionId) continue;
      if (tailAt > 0 && m.at < minAt) continue;
      append([{ at: m.at, role: m.role, text: m.text, image: m.image, sessionId: chat.sessionId }]);
    }
    entries.value.sort((a, b) => a.at - b.at);
    if (follow && !loadingEarlier.value) await scrollToBottom();
  },
);

const typing = computed(() => {
  const last = chat.messages[chat.messages.length - 1];
  return last?.role === 'assistant' && last.pending && last.text ? last : null;
});

const typingText = useTypewriter(() => typing.value?.text ?? '');

watch(
  () => {
    const tail = entries.value[entries.value.length - 1];
    return [
      entries.value.length,
      tail?.at ?? 0,
      tail?.text.length ?? 0,
      typingText.value.length,
      chat.awaitingReply ? 1 : 0,
    ].join('|');
  },
  () => {
    if (loadingEarlier.value || !stickToBottom.value) return;
    void scrollToBottom();
  },
);

function newDay(i: number): boolean {
  if (i === 0) return true;
  return dayOf(entries.value[i].at) !== dayOf(entries.value[i - 1].at);
}

// ---------------------------------------------------------------- 发送与拖拽发图

const draft = ref('');
const pendingImage = ref('');
const inputEl = ref<HTMLInputElement | null>(null);
const { fileInput, processing, selectImage, openImagePicker, onPaste } = useChatImage((dataUrl) => {
  pendingImage.value = dataUrl;
});

function setPendingImage(dataUrl: string) {
  pendingImage.value = dataUrl;
}
function focusInput() {
  focusTextField(inputEl.value);
}
defineExpose({ setPendingImage, focusInput });

/** P1-1：显式聚焦（WebKitGTK 默认 mousedown 聚焦可能不生效）。 */
function onInputPointer(e: Event) {
  const mouse = e as MouseEvent;
  if (typeof mouse.button === 'number' && mouse.button !== 0) return;
  focusTextField(e.currentTarget);
}

let offFocusRepair: (() => void) | null = null;

watch(dialogFocusSeq, (seq) => {
  if (!props.embedded && seq > 0) {
    void nextTick(() => focusInput());
  }
});

let offDrop: (() => void) | null = null;
let offCrossWindow: (() => void) | null = null;

onMounted(async () => {
  // 跨窗口同步（主窗口 ↔ 桌宠透明小窗，DEEP-05）：另一扇同源小窗发出/收到消息时
  // 立刻合入当前时间线，不需要刷新主窗口。
  offCrossWindow = onCrossWindowSessionMessage((entry) => {
    if (unmounted || switching.value) return;
    if (entry.sessionId && chat.sessionId && entry.sessionId !== chat.sessionId) return;
    const follow = stickToBottom.value || nearBottom();
    const prevLen = entries.value.length;
    append([entry]);
    if (entries.value.length !== prevLen) {
      entries.value.sort((a, b) => a.at - b.at);
      if (follow) void scrollToBottom();
    }
  });

  // Standalone HistoryView handles dropped images directly; in embedded mode StageView forwards drops here.
  if (!props.embedded) {
    offDrop = onDroppedFiles((files) => {
      const firstImg = files.find(isImagePickedFile);
      if (!firstImg) return;
      void (async () => {
        try {
          const f = await readDroppedFile(firstImg);
          const { dataUrl } = await prepareChatImage(f);
          if (!unmounted) pendingImage.value = dataUrl;
        } catch (err) {
          toast(err instanceof Error ? err.message : '读取拖入图片失败', 'error');
        }
      })();
    });
  }

  if (entries.value.length || typing.value || chat.awaitingReply) {
    stickToBottom.value = true;
    void scrollToBottom();
  }
  if (!props.embedded) {
    await chat.ensureSession().catch(() => {});
  }
  if (!unmounted && !chat.sessionId && !switching.value) void loadInitial();
  if (props.compact && !unmounted) {
    // 对话态展开后直接把焦点交给输入框；输入框暂时禁用（连接中）时也能先聚焦外层。
    offFocusRepair = attachFieldFocusRepair(scroller.value?.parentElement as HTMLElement | null);
    await nextTick();
    focusInput();
  }
});

onBeforeUnmount(() => {
  unmounted = true;
  scrollSeq += 1;
  cancelScheduledScroll();
  offDrop?.();
  offCrossWindow?.();
  offCrossWindow = null;
  offFocusRepair?.();
  offFocusRepair = null;
});

const busy = computed(() => chat.awaitingReply || chat.speaking || !!typing.value);

function send() {
  const t = draft.value.trim();
  if ((!t && !pendingImage.value) || !chat.isConnected || processing.value) return;
  if (busy.value) chat.abort();
  try {
    stickToBottom.value = true;
    const opts = { suppressTts: effectiveSuppressTts.value };
    if (pendingImage.value) chat.sendImage(pendingImage.value, t, opts);
    else chat.sendText(t, opts);
    pendingImage.value = '';
    draft.value = '';
  } catch (error) {
    toast(error instanceof Error ? error.message : '发送失败', 'error');
  }
}

async function onRegenerate() {
  const previous = chat.messages[chat.messages.length - 1];
  if (!chat.regenerateLast({ suppressTts: effectiveSuppressTts.value })) {
    toast(chat.error || '现在不能重新生成', 'error');
    return;
  }

  entries.value = entries.value.filter((e) => e.role !== 'assistant' || e.at !== previous.at);
  seen.clear();
  for (const e of entries.value) seen.add(keyOf(e));
  markAssistantReplaced(previous.at);
  stickToBottom.value = true;
  await scrollToBottom();
}

// ---------------------------------------------------------------- 清空记录

const confirmClear = ref(false);
const clearing = ref(false);

async function clearAll() {
  if (clearing.value) return;
  clearing.value = true;
  try {
    const agentId = await device.ensureAgent();
    await clearChatRecords(agentId, chat, resetEntries);
    confirmClear.value = false;
  } catch (error) {
    toast(error instanceof Error && error.message ? error.message : '清空失败，请重试', 'error');
  } finally {
    clearing.value = false;
  }
}
</script>

<template>
  <div class="rine" :class="{ 'rine--embedded': embedded, 'rine--compact': compact }">
    <header class="rine__bar">
      <button v-if="!embedded && !compact" class="rine__back" aria-label="返回" @click="backOrChat(router)">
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
      <button
        v-if="embedded && !compact && activeBackendState.supportsTts"
        type="button"
        class="rine__icon-act"
        :title="muteVoiceReply ? '当前静音回复（点击开启语音播报）' : '当前语音播报中（点击切换静音）'"
        :aria-label="muteVoiceReply ? '开启语音播报' : '静音回复'"
        @click="muteVoiceReply = !muteVoiceReply"
      >
        <component :is="muteVoiceReply ? VolumeX : Volume2" :size="14" aria-hidden="true" />
      </button>
      <button class="rine__act" aria-label="切换会话" @click="openSheet">会话</button>
      <button v-if="!embedded && !compact" class="rine__act" @click="router.push({ name: 'session-archive' })">档案</button>
      <button v-if="!compact" class="rine__act rine__act--danger" :disabled="loadingTimeline" @click="confirmClear = true">清空</button>
      <button
        v-if="embedded"
        type="button"
        class="rine__icon-act"
        title="折叠右侧 RINE 面板"
        aria-label="折叠对话面板"
        @click="emit('collapse')"
      >
        <PanelRightClose :size="15" aria-hidden="true" />
      </button>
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
          @regenerate="onRegenerate"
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

    <AmNavDrawer v-if="!embedded && !compact" />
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
.rine--embedded {
  border-left: 1px solid var(--line-gold);
  background: rgba(8, 7, 10, 0.96);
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
