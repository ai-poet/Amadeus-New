<script setup lang="ts">
import { ChevronLeft, ImageIcon, X } from 'lucide-vue-next';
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
import { attachFieldFocusRepair, focusTextField, resolveClickTarget } from '@/app/platform/inputFocus';
import { clockOf, dayOf } from '@/app/platform/format';
import { unwrapPaged } from '@/app/platform/http';
import { prepareChatImage } from '@/app/platform/image';
import {
  isImagePickedFile,
  onDroppedFiles,
  readDroppedFile,
} from '@/app/platform/nsgoDesktopBridge';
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

// RINE 和舞台共用同一条连接，时间线只展示当前会话。
const router = useRouter();
const auth = useAmAuthStore();
const chat = useAmChatStore();
const device = useAmDeviceStore();
const previewSrc = ref('');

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
  // 两端时间戳可能不同，拼接会重复展示同一条消息；只在服务端无内容时读本机。
  const server = await loadServerEntries(agentId, sessionId);
  return server.length ? server : readSessionEntries(sessionId);
}

function busyForSwitch(): boolean {
  if (!busy.value) return false;
  toast('她正在回复，稍后再切换');
  return true;
}

// 只有「新建」会省略参数；离线日志的空串不能被当作新建请求。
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
    // 等历史接口时也可能收到主动回复，断开前再确认一次。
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

/** 去重键：本地库落库与 store 是同一来源，时间戳一致 */
const keyOf = (e: SessionLogEntry) => `${e.at}|${e.role}|${e.text}`;
const seen = new Set<string>();

// 异步读盘可能晚于切换或清空，旧请求不能把上一段对话贴回新时间线。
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
  // 从档案或舞台返回时，服务端载入的历史可能在本机一条都没有（仅限当次运行显式打开，不含截断缓存）。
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
      // 刷新后内存里的历史也丢了。本机两份日志都为空时才向服务端回填。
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
    // prepend 后把滚动位置钉回原地，别让视口跳到最顶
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

// 挂载前先从本地缓存水合，冷启动直进 RINE 首帧即可恢复会话号与最新消息
watch(
  () => device.activeAgentId || chat.agentId,
  (id) => {
    if (!id) return;
    chat.hydrate(id);
  },
  { immediate: true },
);

// 进页已有会话、读盘恢复或首次 hello 都走这里；手动切换由握手成功后的历史接管。
watch([() => device.activeAgentId, () => chat.sessionId], ([, sessionId]) => {
  if (sessionId && !switching.value) void loadInitial();
}, { immediate: true });

function nearBottom(): boolean {
  const el = scroller.value;
  if (!el) return true;
  return el.scrollHeight - el.scrollTop - el.clientHeight < 80;
}

/**
 * 实时续接：store 里新完成的消息（发出的 / 她说完的 / 云端补回的）追加上屏。
 * 正在流式的那条不进 entries，单独渲染成「输入中」气泡。
 *
 * 依赖里的 pending 是必需的：打断她说话时，消息数、文本长度、awaitingReply
 * 一个都不变，只有 pending 从 true 翻成 false —— 少了它这次 watch 根本不触发，
 * 流式气泡消失了而那条消息又没进时间线，刚吐出来的字就凭空没了。
 */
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
    // 握手前 store 已替换消息，等确认成功再整批上屏，失败则保留原时间线。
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
    // 只有本就贴底的人才跟随滚动；翻旧账时新消息不打扰
    if (follow && !loadingEarlier.value) await scrollToBottom();
  },
);

/** 她正在说的那句（流式）：不落 entries，实时气泡单独渲染 */
const typing = computed(() => {
  const last = chat.messages[chat.messages.length - 1];
  return last?.role === 'assistant' && last.pending && last.text ? last : null;
});

/** 逐字上屏：服务端按句下发，直接绑就是整句往外蹦，气泡会一跳一跳地长 */
const typingText = useTypewriter(() => typing.value?.text ?? '');

/** 新消息落表、流式逐字增长或等待态出现时，若用户本就贴底则持续跟随贴底 */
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

/** 跨天分隔：与前一条日期不同就插一行 */
function newDay(i: number): boolean {
  if (i === 0) return true;
  return dayOf(entries.value[i].at) !== dayOf(entries.value[i - 1].at);
}

let offDrop: (() => void) | null = null;
let offFocusRepair: (() => void) | null = null;
let offCrossWindow: (() => void) | null = null;

onMounted(async () => {
  // 跨窗口同步（桌宠对话小窗 ↔ 主窗口 /history，DEEP-05）：无需刷新即可实时看到新消息。
  offCrossWindow = onCrossWindowSessionMessage((entry) => {
    if (unmounted || switching.value || isLegacySession(chat.sessionId)) return;
    const follow = stickToBottom.value || nearBottom();
    const prevLen = entries.value.length;
    append([entry]);
    if (entries.value.length !== prevLen) {
      entries.value.sort((a, b) => a.at - b.at);
      if (follow) void scrollToBottom();
    }
  });
  // P1-1：鼠标点输入框不聚焦（WebKitGTK/GTK IME 吞掉默认聚焦）——捕获阶段显式聚焦。
  offFocusRepair = attachFieldFocusRepair(rootEl.value);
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
  // 若 loadInitial 在挂载前就完成了（如切回 RINE 或从缓存秒开），此时 scroller 已就绪，补一次贴底
  if (entries.value.length || typing.value || chat.awaitingReply) {
    stickToBottom.value = true;
    void scrollToBottom();
  }
  await chat.ensureSession().catch(() => {});
  // 未能恢复会话时仍可看离线日志；有会话时只由 watcher 取数。
  if (!unmounted && !chat.sessionId && !switching.value) void loadInitial();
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

// ---------------------------------------------------------------- 发送

const draft = ref('');
const pendingImage = ref('');
const rootEl = ref<HTMLElement | null>(null);
const { fileInput, processing, selectImage, openImagePicker, onPaste } = useChatImage((dataUrl) => {
  pendingImage.value = dataUrl;
});

/** P1-1：显式聚焦输入框（只认左键）。 */
function onFieldPointer(e: Event) {
  const mouse = e as MouseEvent;
  if (typeof mouse.button === 'number' && mouse.button !== 0) return;
  focusTextField(e.currentTarget);
}

/**
 * 输入条按下：点在输入框边框/圆角或条带内边距（事件目标是容器）时也聚焦
 * 输入框——历史页底部输入框此前鼠标点不进去只能 Tab（复测项）。
 * 按钮/图片预览/访客栅栏不处理。
 */
function onInputStripPointerDown(e: PointerEvent) {
  if (typeof e.button === 'number' && e.button !== 0) return;
  const target = e.target as HTMLElement | null;
  if (target && target.closest && target.closest('button, input, textarea')) return;
  const hit = resolveClickTarget(target, e.clientX, e.clientY);
  const field = hit && hit.tagName === 'INPUT' ? hit : rootEl.value?.querySelector<HTMLInputElement>('.rine__field');
  if (field) focusTextField(field);
}

/** 运行期错误（omni 上游错误等）在时间线页也弹一次 toast，红条之外有可见反馈。 */
let lastErrorToast = '';
watch(
  () => chat.error,
  (err) => {
    const text = (err ?? '').trim();
    if (!text) {
      lastErrorToast = '';
      return;
    }
    if (text === lastErrorToast) return;
    lastErrorToast = text;
    toast(text, 'error', 6000);
  },
);

/** 纯文字轮首句后不再等待也不会进入 speaking，流式气泡仍可打断。 */
const busy = computed(() => chat.awaitingReply || chat.speaking || !!typing.value);

function send() {
  const t = draft.value.trim();
  if ((!t && !pendingImage.value) || !chat.isConnected || processing.value) return;
  if (busy.value) chat.abort();
  try {
    stickToBottom.value = true;
    if (pendingImage.value) chat.sendImage(pendingImage.value, t, { suppressTts: true });
    else chat.sendText(t, { suppressTts: true });
    pendingImage.value = '';
    draft.value = '';
  } catch (error) {
    toast(error instanceof Error ? error.message : '发送失败', 'error');
  }
}

async function onRegenerate() {
  const previous = chat.messages[chat.messages.length - 1];
  if (!chat.regenerateLast({ suppressTts: true })) {
    toast(chat.error || '现在不能重新生成', 'error');
    return;
  }

  // 续接监听只会追加消息，需同步撤下旧回答；同毫秒的用户气泡要保留。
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
