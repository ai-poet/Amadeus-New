import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch, type Ref } from 'vue';
import { agentApi } from '@/app/api';
import { useChatImage } from '@/app/composables/useChatImage';
import { useTypewriter } from '@/app/composables/useTypewriter';
import { errorMessage } from '@/app/platform/error';
import { toast } from '@/app/platform/feedback';
import { dayOf } from '@/app/platform/format';
import { unwrapPaged } from '@/app/platform/http';
import { prepareChatImage } from '@/app/platform/image';
import {
  isImagePickedFile,
  onDroppedFiles,
  readDroppedFile,
} from '@/app/platform/nsgoDesktopBridge';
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
import { innerOsBus } from '@/app/services/chat/innerOs';
import { mergeSessionRows, type SessionRow } from '@/app/services/chat/sessionList';
import {
  detectCompletion,
  detectPromiseCandidates,
  usePromiseBook,
  type CompletionProposal,
  type PromiseCandidate,
} from '@/app/services/notebook/promiseBook';
import { getPrefs, onPrefsChange } from '@/app/platform/prefs';
import { contactProfile, quote, subjectGeneration } from '@/app/platform/quoteProjection';
import { clearRecallSources, latestAttachedRecall } from '@/app/services/memory/recallSources';
import { useAmFocusStore } from '@/app/stores/focus';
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

export interface UseRineChatOptions {
  /** 是否在挂载时自动拉起/确保会话连接（默认 true） */
  ensureSessionOnMount?: boolean;
  /** 是否监听原生拖拽图片进窗口（默认 true） */
  listenFileDrop?: boolean;
  /** 是否监听 chat.error 弹出错误 toast（HistoryView 开启） */
  toastOnChatError?: boolean;
  /** 挂载完成后的附加钩子（例如聚焦修复） */
  onMountedHook?: () => void | Promise<void>;
  /** 卸载前的附加清理钩子 */
  onBeforeUnmountHook?: () => void;
}

const PAGE = 120;

/**
 * RINE 聊天时间线共享状态机（由 HistoryView 与 RineChatPanel 共同复用）。
 *
 * 负责会话列表与切换、本地/云端时间线水合与分页加载、跨窗口实时同步、
 * 贴底滚动防抖、图片拖拽/粘贴、发送/打断/重新生成及清空记录。
 */
export function useRineChat(options: UseRineChatOptions = {}) {
  const {
    ensureSessionOnMount = true,
    listenFileDrop = true,
    toastOnChatError = false,
  } = options;

  const auth = useAmAuthStore();
  const chat = useAmChatStore();
  const device = useAmDeviceStore();
  const focus = useAmFocusStore();

  const innerOsEnabled = ref(getPrefs().innerOs);
  const memorySourcesEnabled = ref(getPrefs().memorySources);
  const offPrefs = onPrefsChange((p) => {
    innerOsEnabled.value = p.innerOs;
    memorySourcesEnabled.value = p.memorySources;
    if (!p.memorySources) clearRecallSources();
    if (!p.innerOs) innerOsBus.dismiss();
  });

  const allowThought = computed(() => innerOsEnabled.value && !chat.muted && !chat.speaking &&
    !chat.recording && !chat.realtimeCall && !focus.isFocusing && quote.value?.kind !== 'call');
  watch(allowThought, allowed => { if (!allowed) innerOsBus.dismiss(); });
  const innerOsText = computed(() => allowThought.value ? innerOsBus.current.value?.text ?? '' : '');

  function retoneKeyOf(entry: Pick<SessionLogEntry, 'at' | 'role'>): string {
    return `${entry.at}|${entry.role}`;
  }

  function retoneTagFor(entry: Pick<SessionLogEntry, 'at' | 'role'>): string {
    const active = chat.activeRetone;
    if (!active || active.key !== retoneKeyOf(entry)) return '';
    return `${active.prefix} · ${active.label}`;
  }

  function recallSourcesFor(entry: SessionLogEntry, isLastEntry: boolean) {
    if (!memorySourcesEnabled.value || !isLastEntry || entry.role !== 'assistant') return [];
    const attached = latestAttachedRecall.value;
    if (!attached || !attached.sources.length) return [];
    const key = `${entry.at}|assistant`;
    const last = chat.lastAssistant;
    return attached.messageKey === key && last?.at === entry.at && last.text === entry.text &&
      !last.hydrated && (!entry.sessionId || entry.sessionId === (last.sessionId || chat.sessionId))
      ? attached.sources : [];
  }

  function onRetone(entry: SessionLogEntry, isLatestAssistant: boolean) {
    const res = chat.retoneMessage({
      key: retoneKeyOf(entry),
      role: entry.role,
      text: entry.text,
      isLatestAssistant,
    });
    if (!res.ok) {
      toast(res.reason || '当前无法换语气重说');
      return;
    }
    toast(
      res.fallbackVisual
        ? `已换「${res.label}」语气重演（本地，不耗模型）`
        : `已换「${res.label}」语气重说（本地，不耗模型）`,
    );
    innerOsBus.trigger('retone', {
      enabled: allowThought.value,
      muted: chat.muted,
      speaking: chat.speaking,
      recording: chat.recording,
      inCall: chat.realtimeCall,
      focusing: focus.isFocusing,
    });
  }

  const previewSrc = ref('');
  const draft = ref('');
  const pendingImage = ref('');
  const promiseBook = usePromiseBook();
  const promiseProposal = ref<PromiseCandidate | null>(null);
  const completionProposal = ref<CompletionProposal | null>(null);

  async function confirmPromiseProposal(cand: PromiseCandidate) {
    if (promiseProposal.value !== cand || !contactProfile()) return;
    promiseProposal.value = null;
    const owner = subjectGeneration.value;
    try {
      const saved = await promiseBook.confirmProposal(cand);
      if (owner === subjectGeneration.value) toast(saved.reminderNote || '已记进她的小本本（仅本机）',
        saved.reminderStatus === 'failed' ? 'info' : 'success');
    } catch (error) {
      if (owner === subjectGeneration.value) toast((error as Error).message, 'error');
    }
  }

  async function confirmCompletionProposal(prop: CompletionProposal) {
    if (completionProposal.value !== prop || !contactProfile()) return;
    completionProposal.value = null;
    const owner = subjectGeneration.value;
    try {
      const item = promiseBook.items.value.find(i => i.id === prop.item.id);
      if (!item || item.text !== prop.item.text || item.dueAt !== prop.item.dueAt) throw new Error('待办已变更，请重新核对。');
      await promiseBook.complete(item.id);
      if (owner === subjectGeneration.value) toast('已勾选完成，辛苦了', 'success');
    } catch (error) {
      if (owner === subjectGeneration.value) toast((error as Error).message, 'error');
    }
  }

  function dismissPromiseProposal() {
    promiseProposal.value = null;
  }

  function dismissCompletionProposal() {
    completionProposal.value = null;
  }
  watch([subjectGeneration, () => chat.sessionId], () => {
    dismissPromiseProposal();
    dismissCompletionProposal();
  }, { flush: 'sync' });
  watch(() => chat.sessionId, (_, previous) => {
    if (previous) {
      draft.value = '';
      pendingImage.value = '';
    }
  }, { flush: 'sync' });
  watch(() => chat.recoveredDraft, text => {
    if (!text) return;
    draft.value = [text, draft.value].filter(Boolean).join('\n');
    chat.recoveredDraft = '';
  }, { immediate: true });
  const { fileInput, processing, selectImage, openImagePicker, onPaste } = useChatImage((dataUrl) => {
    pendingImage.value = dataUrl;
  });

  // ---------------------------------------------------------------- 会话切换

  const sheetOpen = ref(false);
  const sheetLoading = ref(false);
  const sheetError = ref('');
  const switching = ref(false);
  const rows = ref<SessionRow[]>([]);

  async function prepareHistory() {
    const agentId = device.activeAgentId || (await device.ensureAgent());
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
      sheetError.value = errorMessage(error, '读取会话列表失败');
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

  // ---------------------------------------------------------------- 时间线与滚动

  const entries = ref<SessionLogEntry[]>([]);
  const loadingTimeline = ref(true);
  const noEarlier = ref(false);
  const loadingEarlier = ref(false);
  const scroller: Ref<HTMLElement | null> = ref(null);
  const stickToBottom = ref(true);
  let scrollRaf1 = 0;
  let scrollRaf2 = 0;
  let scrollSeq = 0;
  let unmounted = false;

  /** 去重键：本地库落库与 store 是同一来源，时间戳一致 */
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

  function nearBottom(): boolean {
    const el = scroller.value;
    if (!el) return true;
    return el.scrollHeight - el.scrollTop - el.clientHeight < 80;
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

  // 单帧点评是临时舞台字幕，不能混入历史页、时间线或重生成入口。
  const historyMessages = computed(() => chat.messages.filter(m => !m.screenLook));

  function currentSessionStoreEntries(sessionId: string): SessionLogEntry[] {
    return mergeTimelineEntries([], historyMessages.value, { sessionId });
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
    if (!legacy && historyMessages.value.some((m) => m.id.startsWith('h-') && !m.hydrated)) {
      resetEntries(toSessionEntries(historyMessages.value, sessionId), true);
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
          restoreSessionImages(source, historyMessages.value),
          historyMessages.value,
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
      const fresh = restoreSessionImages(older, historyMessages.value, oldest).filter((e) => !seen.has(keyOf(e)));
      fresh.forEach((e) => seen.add(keyOf(e)));
      entries.value = [...fresh, ...entries.value];
      await nextTick();
      if (el) el.scrollTop += el.scrollHeight - beforeH;
    } finally {
      loadingEarlier.value = false;
    }
  }

  const typing = computed(() => {
    const last = historyMessages.value[historyMessages.value.length - 1];
    return last?.role === 'assistant' && last.pending && last.text ? last : null;
  });

  const typingText = useTypewriter(() => typing.value?.text ?? '');

  /** 纯文字轮首句后不再等待也不会进入 speaking，流式气泡仍可打断。 */
  const busy = computed(() => chat.awaitingReply || chat.speaking || !!typing.value);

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
      toast(errorMessage(error, fallback), 'error');
    } finally {
      switching.value = false;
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

  watch(
    [() => device.activeAgentId, () => chat.sessionId],
    ([, sessionId]) => {
      if (sessionId && !switching.value) void loadInitial();
    },
    { immediate: true },
  );

  watch(
    () => {
      const last = historyMessages.value[historyMessages.value.length - 1];
      return [
        historyMessages.value.length,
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
      for (const m of historyMessages.value) {
        if (m.pending || (!m.text && !m.image)) continue;
        if (chat.sessionId && m.sessionId && m.sessionId !== chat.sessionId) continue;
        if (tailAt > 0 && m.at < minAt) continue;
        append([{ at: m.at, role: m.role, text: m.text, image: m.image, sessionId: chat.sessionId }]);
      }
      entries.value.sort((a, b) => a.at - b.at);
      if (follow && !loadingEarlier.value) await scrollToBottom();
    },
  );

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

  if (toastOnChatError) {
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
  }

  function newDay(i: number): boolean {
    if (i === 0) return true;
    return dayOf(entries.value[i].at) !== dayOf(entries.value[i - 1].at);
  }

  function send() {
    const t = draft.value.trim();
    const queueText = chat.connection === 'reconnecting' && !!chat.sessionId && !pendingImage.value;
    if ((!t && !pendingImage.value) || (!chat.isConnected && !queueText) || processing.value) return;
    if (busy.value) chat.abort();
    try {
      stickToBottom.value = true;
      if (pendingImage.value) chat.sendImage(pendingImage.value, t, { suppressTts: true });
      else chat.sendText(t, { suppressTts: true });
      // A2 仅根据本次发送的文字提议，换会话或发图也不能留下旧提议。
      dismissPromiseProposal();
      dismissCompletionProposal();
      if (t && contactProfile()) {
        promiseProposal.value = detectPromiseCandidates(t)[0] ?? null;
        if (!promiseProposal.value) {
          completionProposal.value = detectCompletion(t, promiseBook.items.value)[0] ?? null;
        }
      }
      pendingImage.value = '';
      draft.value = '';
    } catch (error) {
      toast(errorMessage(error, '发送失败'), 'error');
    }
  }

  async function onRegenerate() {
    const previous = chat.messages[chat.messages.length - 1];
    if (!chat.regenerateLast({ suppressTts: true })) {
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
      toast(errorMessage(error, '清空失败，请重试'), 'error');
    } finally {
      clearing.value = false;
    }
  }

  // ---------------------------------------------------------------- 生命周期与跨窗同步

  let offDrop: (() => void) | null = null;
  let offCrossWindow: (() => void) | null = null;

  onMounted(async () => {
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

    if (listenFileDrop) {
      offDrop = onDroppedFiles((files) => {
        const firstImg = files.find(isImagePickedFile);
        if (!firstImg) return;
        void (async () => {
          try {
            const f = await readDroppedFile(firstImg);
            const { dataUrl } = await prepareChatImage(f);
            if (!unmounted) pendingImage.value = dataUrl;
          } catch (err) {
            toast(errorMessage(err, '读取拖入图片失败'), 'error');
          }
        })();
      });
    }

    if (entries.value.length || typing.value || chat.awaitingReply) {
      stickToBottom.value = true;
      void scrollToBottom();
    }
    if (ensureSessionOnMount) {
      await chat.ensureSession().catch(() => {});
    }
    if (!unmounted && !chat.sessionId && !switching.value) void loadInitial();
    if (!unmounted) await options.onMountedHook?.();
  });

  onBeforeUnmount(() => {
    unmounted = true;
    scrollSeq += 1;
    cancelScheduledScroll();
    offPrefs();
    offDrop?.();
    offCrossWindow?.();
    offCrossWindow = null;
    options.onBeforeUnmountHook?.();
  });

  return {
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
  };
}
