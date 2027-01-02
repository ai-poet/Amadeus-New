<script setup lang="ts">
import DailyCard from './DailyCard.vue';
import { recordActivity, useCompanionStore } from '@/app/stores/companion';
import { contactEvent, contactStatus, greetingText, pauseContacts } from '@/app/platform/contacts';
import { clockOf } from '@/app/platform/format';
import { answerQuote, requestOutgoingCall, clearQuotes, quote, quoteEnabled, subjectGeneration } from '@/app/platform/quoteProjection';
import {
  Armchair,
  BookMarked,
  Camera,
  Check,
  ChevronDown,
  CircleStop,
  ClipboardPaste,
  Cpu,
  Eye,
  EyeOff,
  Gamepad2,
  Gift,
  ImageIcon,
  LampDesk,
  Loader2,
  Mail,
  MessageSquare,
  Mic,
  MicOff,
  Monitor,
  Pause,
  Phone,
  Play,
  ScanEye,
  Search,
  SendHorizontal,
  Shirt,
  SkipForward,
  Sparkles,
  Square,
  X,
} from 'lucide-vue-next';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { AmBackdrop, AmDialog, AmNavDrawer, AmStatusBar, AmStatusDot } from '@/app/components/am';
import MemorySourcesCard from '@/app/components/chat/MemorySourcesCard.vue';
import { latestAttachedRecall } from '@/app/services/memory/recallSources';
import ChatMarkdown from '@/app/components/chat/ChatMarkdown.vue';
import ImageLightbox from '@/app/components/chat/ImageLightbox.vue';
import PromiseProposalBar from '@/app/components/notebook/PromiseProposalBar.vue';
import InnerOsBubble from '@/app/components/stage/InnerOsBubble.vue';
import SingingOverlay from '@/app/components/stage/SingingOverlay.vue';
import StageCanvas from '@/app/components/stage/StageCanvas.vue';
import StageReceiptBadge, { type StageReceiptDisplay } from '@/app/components/stage/StageReceiptBadge.vue';
import VoiceCapsule from '@/app/components/stage/VoiceCapsule.vue';
import Alpha8DeskProps from '@/app/components/alpha8/Alpha8DeskProps.vue';
import Alpha8StateBadge from '@/app/components/alpha8/Alpha8StateBadge.vue';
import {
  resolveGestureStateAsset,
  resolveScreenShareAsset,
} from '@/app/services/alpha8/assetMap';
import {
  getTodayOnceAnniversaryPrompt,
  markAnniversarySeen,
} from '@/app/services/anniversary/anniversary';
import { askWhatAreYouDoingOnce } from '@/app/services/desk/deskCompanion';
import { contactProfile } from '@/app/platform/quoteProjection';
import {
  detectCompletion,
  detectPromiseCandidates,
  usePromiseBook,
  type CompletionProposal,
  type PromiseCandidate,
} from '@/app/services/notebook/promiseBook';
import {
  buildCallReasonCard,
  callAfterglow,
  dismissMissedCall,
  missedCalls,
  QUICK_REJECT_REASONS,
  recordMissedCall,
  recordQuickReject,
  saveCallSummaryToMemories,
  syncMissedCalls,
  type QuickRejectKey,
} from '@/app/services/call/callExperience';
import { innerOsBus, type InnerOsScene } from '@/app/services/chat/innerOs';
import type { TouchAggregationSummary } from './touchAggregator';
import { useChatImage } from '@/app/composables/useChatImage';
import { useEasterEggGallery } from '@/app/composables/useEasterEggGallery';
import {
  STAGE_SPRITE_BBOX,
  useHandTracking,
  type HandGesture,
} from '@/app/composables/useHandTracking';
import { useStageScene } from '@/app/composables/useStageScene';
import { useTypewriter } from '@/app/composables/useTypewriter';
import { PET_TOUCH_PRIVACY_NOTE } from '@/app/platform/nsgoSystem';
import {
  computeStageTopInset,
  createGazeController,
  DEFAULT_STAGE_TOP_INSET_PX,
  isSingingEmotion,
  prefersReducedMotion,
  TOP_SAFE_CLEARANCE_PX,
  type SkinId,
  type StageEngine,
} from '@/app/stage';
import { StageOwner } from '@/app/stage/stageOwner';
import { stageBus } from '@/app/stage/bus';
import { confirmFeedback, tapFeedback, toast } from '@/app/platform/feedback';
import { attachFieldFocusRepair, shouldRepairFieldFocus, focusTextField, resolveClickTarget } from '@/app/platform/inputFocus';
import { prepareChatImage } from '@/app/platform/image';
import { MEDIA_UNAVAILABLE, mediaEntryDisabled, mediaInputsAvailable } from '@/app/platform/media';
import { onBackButton } from '@/app/platform/navigation';
import {
  captureSystemScreen,
  fetchSystemScreenStatus,
  getMobileScreenStatus,
  onNsgoEvent,
  readScreenAwareContextOnce,
  showDesktopPetBubble,
  triggerMobileLookOnce,
  type SystemScreenStatus,
} from '@/app/platform/nsgo';
import { usePlatformCapabilities } from '@/app/platform/platformCapabilities';
import {
  clearStageReminderNotice,
  clearStageCallNotice,
  stageCallNotice,
  createStageSyncBridge,
  desktopPetGestureReceipt,
  dialogFocusSeq,
  isImagePickedFile,
  onDroppedFiles,
  readDroppedFile,
  stageReminderNotice,
} from '@/app/platform/nsgoDesktopBridge';
import { activeBackendState } from '@/app/platform/nsgoProviders';
import { gesturesEnabled, capsuleEnabled, getPrefs, onPrefsChange, setPrefs } from '@/app/platform/prefs';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmChatStore } from '@/app/stores/chat';
import { useAmDeviceStore } from '@/app/stores/device';
import {
  FOCUS_PRESETS,
  formatFocusDurationText,
  onFocusTransition,
  useAmFocusStore,
} from '@/app/stores/focus';
import { useListenAlongStore } from '@/app/stores/listenAlong';
import { useAmSkinStore } from '@/app/stores/skin';
import { createStageListenAlongVisualHandler } from '@/app/services/companion/listenAlong';
import {
  bootStageSession,
  buildLoginRedirectTarget,
  closeGuestLogin,
  createGuestGreetingRunner,
  guestLoginOpen,
  openGuestLogin,
  shouldOpenGuestLoginOnKey,
} from './stageGuest';
import { createStageFocusVisualHandler } from './stageFocus';
import { createStageHandTouchHandler } from './stageHandTouch';
import { bootLogoVisible, createStageClipTriggersController } from './stageClipTriggers';
import { createStageIdleAmbientController } from './stageIdleAmbient';
import { createStageVoicePresenceController } from './stageVoicePresence';
import { createStageWakeUpController } from './stageWakeUp';
import {
  createStageTapTouchController,
  getNextScenePlace,
  stageScenePlaceLabel,
} from './stageTapTouch';
import {
  createReceiptRuntime,
  executeStageReceiptAction,
  resolveReceipt,
  type ResolvedReceipt,
} from './receipts';
import {
  createScreenWatchSession,
  createStageScreenPlayVisualHandler,
  formatScreenWatchCountdown,
  getStageScreenPlayGate,
  runStageLookOnce,
  SCREEN_PLAY_ENABLE_TOAST,
  SCREEN_PLAY_PRIVACY_NOTE,
  SCREEN_WATCH_DURATION_MS,
  SCREEN_WATCH_MAX_FRAMES,
  type ScreenWatchState,
  type StageLookPhase,
} from './stageScreenPlay';
import {
  clearLookContext,
  getLookContext,
  recordLookContext,
} from './screenLookContext';
import {
  extractDroppedStagePayload,
  isSensitiveClipboardText,
} from './stageClipboardDrop';

const route = useRoute();
const router = useRouter();
const auth = useAmAuthStore();
const chat = useAmChatStore();
const device = useAmDeviceStore();
const focus = useAmFocusStore();
const listenAlong = useListenAlongStore();
const skin = useAmSkinStore();
const eggGallery = useEasterEggGallery();

const isGuest = computed(() => !auth.isLoggedIn);
const caps = usePlatformCapabilities();
const mobileLookBusy = ref(false);
const mobileLookEnabled = ref(false);
const voiceInputSupported = computed(() => activeBackendState.supportsVoiceInput !== false);

// 舞台屏只保留「立绘 + 底部输入」单屏；完整 RINE 聊天在历史页与桌宠小组件的
// 对话态里（用户 12-27 拍板：不再在宽屏上开右栏双栏）。

const scene = useStageScene();
const stageSync = createStageSyncBridge(70);
watch(
  [
    () => skin.effectiveSkin,
    () => chat.emotion,
    () => chat.speaking,
    () => chat.recording,
    () => focus.isFocusing,
    () => chat.connection,
    () => chat.lastAssistant?.text ?? '',
    () => activeBackendState.profileName,
    () => scene.value.place,
    () => scene.value.time,
  ],
  ([effSkin, emotion, speaking, recording, isFocusing, connection, sub, backendName, scenePlace, sceneTime]) => {
    stageSync.pushImmediate({
      skin: effSkin,
      expression: emotion || 'neutral',
      speaking,
      recording,
      focus: isFocusing,
      connection,
      subtitle: sub,
      backendName,
      scenePlace,
      sceneTime: effSkin === 'christmas' ? 'night' : sceneTime,
    });
  },
  { immediate: true },
);
watch(
  () => chat.level,
  (lvl) => {
    stageSync.pushMouthLevel(chat.speaking ? lvl : 0, chat.speaking);
  },
);

const SKIN_OPTIONS: ReadonlyArray<{ id: SkinId; label: string }> = [
  { id: 'default', label: '默认' },
  { id: 'christmas', label: '圣诞' },
];
const skinPickerOpen = ref(false);
const skinSaving = ref<SkinId | null>(null);
const skinTriggerEl = ref<HTMLButtonElement | null>(null);
const skinPanelEl = ref<HTMLElement | null>(null);
const skinPanelTop = ref<number | null>(null);
let offSkinBack: (() => void) | null = null;
let skinRestoreFocus: HTMLElement | null = null;

function openSkinPicker() {
  if (isGuest.value) {
    promptLogin();
    return;
  }
  const rect = skinTriggerEl.value?.getBoundingClientRect();
  // 按钮贴在屏幕右边中段：弹层开在按钮左侧、与按钮垂直居中对齐（限幅在视口内）
  if (rect) {
    const panelH = 168;
    const top = Math.min(Math.max(12, Math.round(rect.top + rect.height / 2 - panelH / 2)), Math.max(12, window.innerHeight - panelH - 12));
    skinPanelTop.value = top;
  } else {
    skinPanelTop.value = null;
  }
  skinPickerOpen.value = true;
}

function closeSkinPicker() {
  if (skinSaving.value) return;
  skinPickerOpen.value = false;
}

function onSkinPickerKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    e.preventDefault();
    closeSkinPicker();
  }
}

watch(skinPickerOpen, async (open) => {
  if (open) {
    skinRestoreFocus = document.activeElement as HTMLElement | null;
    offSkinBack = onBackButton(() => {
      closeSkinPicker();
      return true;
    });
    await nextTick();
    skinPanelEl.value?.focus();
  } else {
    offSkinBack?.();
    offSkinBack = null;
    skinRestoreFocus?.focus?.();
    skinRestoreFocus = null;
  }
});

let previousSkin: SkinId | null = null;
function finishSkinSelection(ok: boolean, message = '衣装未变') {
  const target = skinSaving.value;
  if (!target) return;
  skinSaving.value = null;
  if (ok) {
    recordActivity('outfit');
    void tapFeedback();
    skinPickerOpen.value = false;
    showStageReceipt(resolveReceipt('R12', { skin: target }));
  } else {
    showStageReceipt(resolveReceipt('R12', { skin: skin.effectiveSkin, textOverride: '衣装未变' }));
    toast(message, 'error');
  }
  previousSkin = null;
}

function onStageLoadError() {
  if (!skinSaving.value) return;
  const original = previousSkin;
  const requested = skinSaving.value;
  finishSkinSelection(false);
  // 素材失败保留旧画布，后端已保存选择时同步恢复旧装。
  if (original && skin.effectiveSkin === requested && requested !== original) {
    skin.effectiveSkin = original;
    void skin.select(original).catch(() => toast('衣装偏好未能恢复，请稍后重试', 'error'));
  }
}

async function selectSkin(id: SkinId) {
  if (skinSaving.value) return;
  if (skin.effectiveSkin === id && skin.selection === id) {
    skinPickerOpen.value = false;
    return;
  }
  previousSkin = skin.effectiveSkin;
  skinSaving.value = id;
  try {
    idleAmbient.recordInteraction({ interrupt: true });
    ++actionSeq;
    (stageBus.engine ?? stageEngine)?.stopClip();
    gazeController.reset();
    const selected = await skin.select(id);
    if (skinSaving.value !== id) return;
    if (selected !== id) finishSkinSelection(false);
    else if (stageEngine?.currentSkin === id) finishSkinSelection(true);
    // 其余情况等待 onEngineReady 确认目标角色和背景均已提交。
  } catch (err) {
    finishSkinSelection(false, err instanceof Error ? err.message : '衣装未变');
  }
}

const draft = ref('');
const previewSrc = ref('');
const rootEl = ref<HTMLElement | null>(null);
const hudEl = ref<HTMLElement | null>(null);
const fieldEl = ref<HTMLTextAreaElement | null>(null);
const guestGateEl = ref<HTMLButtonElement | null>(null);
/** 舞台顶部安全高度（实测 HUD 底边 + 余量；首帧未量取前兜底 64px） */
const stageTopInset = ref<number>(DEFAULT_STAGE_TOP_INSET_PX);
let topInsetRo: ResizeObserver | null = null;

function measureStageTopInset(): number {
  const root = rootEl.value;
  if (!root) return DEFAULT_STAGE_TOP_INSET_PX;
  const rootRect = root.getBoundingClientRect();
  const hud = hudEl.value;
  if (!hud) {
    return computeStageTopInset({
      rootHeight: rootRect.height,
      rootTop: rootRect.top,
      hudHidden: true,
      clearancePx: TOP_SAFE_CLEARANCE_PX,
      fallbackPx: DEFAULT_STAGE_TOP_INSET_PX,
    });
  }
  const style =
    typeof window !== 'undefined' && typeof window.getComputedStyle === 'function'
      ? window.getComputedStyle(hud)
      : null;
  const hudHidden = Boolean(
    style && (style.display === 'none' || style.visibility === 'hidden' || style.opacity === '0'),
  );
  const hudRect = hud.getBoundingClientRect();
  return computeStageTopInset({
    rootHeight: rootRect.height,
    rootTop: rootRect.top,
    hudBottom: hudRect.bottom,
    hudHeight: hudRect.height,
    hudHidden,
    clearancePx: TOP_SAFE_CLEARANCE_PX,
    fallbackPx: DEFAULT_STAGE_TOP_INSET_PX,
  });
}

function syncStageTopInset() {
  const next = measureStageTopInset();
  if (next !== stageTopInset.value) {
    stageTopInset.value = next;
  }
  stageEngine?.setTopInset(next);
}

function continueDaily(kind: string) {
  if (kind === 'focus') focusPanelOpen.value = true;
  else if (kind === 'quiz') void router.push({ name: 'quiz' });
  else if (kind === 'music') {
    if (!draft.value.trim()) draft.value = '一起听首歌吧';
    void focusStageInput();
  }
}

async function focusStageInput() {
  await nextTick();
  if (isGuest.value) {
    guestGateEl.value?.focus();
    return;
  }
  fieldEl.value?.focus();
}

watch(dialogFocusSeq, (seq) => {
  if (seq > 0) {
    idleAmbient.recordInteraction({ interrupt: true });
    void focusStageInput();
    clipTriggers.triggerTurnSide({ queueIfNotReady: true });
  }
});

let reminderHideTimer: ReturnType<typeof setTimeout> | null = null;
watch(
  stageReminderNotice,
  (notice) => {
    if (reminderHideTimer !== null) {
      clearTimeout(reminderHideTimer);
      reminderHideTimer = null;
    }
    if (notice) {
      reminderHideTimer = setTimeout(() => {
        reminderHideTimer = null;
        clearStageReminderNotice();
      }, 20_000);
    }
  },
  { immediate: true },
);

// 2-1 他主动来电卡片：60 秒没人理自动收起（与来电屏的自动挂断一致，免得卡片一直挂着）。
watch(() => contactStatus.value.unread?.actionId, id => {
  if (id && !document.hidden) contactEvent('shown', contactStatus.value.unread);
}, { immediate: true, flush: 'post' });
let callHideTimer: ReturnType<typeof setTimeout> | null = null;
watch(
  stageCallNotice,
  (notice) => {
    if (callHideTimer !== null) {
      clearTimeout(callHideTimer);
      callHideTimer = null;
    }
    if (notice) {
      const current = quote.value;
      if (current?.kind !== 'call') return;
      contactEvent('shown', current);
      callHideTimer = setTimeout(() => {
        callHideTimer = null;
        if (stageCallNotice.value !== notice || quote.value !== current) return;
        recordMissedCall({ occurrenceId: current.occurrenceId, source: 'amadeus' },
          id => recordActivity('missed', 'call-' + id));
        clearStageCallNotice();
        clearQuotes();
      }, Math.max(0, notice.at + 60_000 - Date.now()));
    }
  },
  { immediate: true },
);
onBeforeUnmount(() => {
  if (callHideTimer !== null) clearTimeout(callHideTimer);
});

watch(subjectGeneration, () => {
  syncMissedCalls();
}, { immediate: true });

const stageCallReason = computed(() => {
  const notice = stageCallNotice.value;
  if (!notice) return null;
  return buildCallReasonCard({
    source: 'amadeus',
    text: notice.text,
    explicitReason: notice.reason,
    redacted: !quoteEnabled.value || quote.value?.kind !== 'call' || quote.value.redacted || notice.text === '有一通来电',
  });
});

function quickRejectStageCall(key?: QuickRejectKey) {
  const current = quote.value;
  if (!stageCallNotice.value || current?.kind !== 'call' || current.expiresAt <= Date.now()) return;
  const rec = key ? recordQuickReject(key) : undefined;
  recordActivity('missed', 'call-' + current.occurrenceId);
  // 宿主对 declined 已有七天冷却，暂停此类是独立的长期偏好。
  contactEvent('declined', current);
  clearQuotes();
  clearStageCallNotice();
  callAfterglow.start({
    endedAt: Date.now(),
    source: 'amadeus',
    outcome: 'declined',
    occurrenceId: current.occurrenceId,
    reply: rec?.reply,
    isInActiveCall: () => chat.realtimeCall || chat.recording,
  });
  if (key === 'typing') void focusStageInput();
}

const afterglow = callAfterglow.state;
const canShowCallCard = computed(() => !isGuest.value && !stageCallNotice.value &&
  !stageReminderNotice.value && !chat.realtimeCall && !chat.recording && !chat.voiceInterrupted);
const latestMissedCall = computed(() =>
  canShowCallCard.value && !afterglow.value.active ? missedCalls.value[0] ?? null : null,
);
watch(() => chat.recording || chat.realtimeCall || chat.voiceInterrupted || Boolean(stageCallNotice.value),
  active => { if (active) callAfterglow.dismiss(); }, { immediate: true });

let callbackPending = false;
async function callbackFromCard(missedOccurrenceId?: string) {
  if (callbackPending || !canShowCallCard.value || chat.capturePending || chat.speaking || chat.awaitingReply) return;
  if (missedOccurrenceId && latestMissedCall.value?.occurrenceId !== missedOccurrenceId) return;
  if (mediaDisabled.value) {
    toast('当前无法发起实时通话，请在聊天框打字或检查麦克风与实时语音模型');
    return;
  }
  if (!missedOccurrenceId && !callAfterglow.resume().resumed) return;
  callbackPending = true;
  const owner = subjectGeneration.value;
  const cancelOutgoing = requestOutgoingCall();
  try {
    const failure = await router.push({ name: 'voice' });
    if (owner !== subjectGeneration.value) return;
    if (failure || router.currentRoute.value.name !== 'voice') throw Error();
    if (missedOccurrenceId) dismissMissedCall(missedOccurrenceId);
  } catch {
    if (owner !== subjectGeneration.value) return;
    cancelOutgoing();
    toast('未能进入通话页，请稍后重试', 'error');
  } finally {
    callbackPending = false;
  }
}

function resumeAfterglowChat() {
  if (callAfterglow.resume().resumed) void focusStageInput();
}

const savingSummary = ref(false);
async function saveAfterglowSummary() {
  const summary = afterglow.value.summary;
  if (!summary || summary.saved || savingSummary.value || !canShowCallCard.value) return;
  savingSummary.value = true;
  try {
    // 来电接听与拒接时已结算过活动。保存小结不再重复计数。
    const res = saveCallSummaryToMemories(summary, {
      recordActivity: summary.outcome === 'ended' && summary.source === 'incoming' ? recordActivity : undefined,
    });
    const saved = res.ok && await res.persisted;
    if (afterglow.value.summary !== summary) return;
    if (saved) callAfterglow.markSummarySaved();
    toast(saved ? '小结已保存到本机' : '本机小结未保存，请重试', saved ? 'success' : 'error');
  } finally {
    savingSummary.value = false;
  }
}

/** 接听她的来电：收起卡片并进通话屏（与来电屏「接通」同一落点）。 */
function answerStageCall() {
  const current = quote.value;
  const id = current?.occurrenceId;
  if (!answerQuote(quote.value)) return;
  if (id) recordActivity('answered', 'call-' + id);
  contactEvent('accepted', current);
  clearStageCallNotice();
  void router.push({ name: 'voice', query: { from: 'call' } });
}

const singing = computed(() => isSingingEmotion(chat.emotion));
const reducedMotion = prefersReducedMotion();

/** 立绘引擎实例：StageCanvas ready 时拿到，用于重置闲置姿态计时、clip 同步与视线切换 */
let stageEngine: StageEngine | null = null;
let offEngineClip: (() => void) | null = null;

// 视线切换（不拆层）：仅在当前皮肤 manifest 配置了 gaze 时生效；无配置时完全静默
const gazeController = createGazeController({
  onChange: (dir) => {
    const eng = stageBus.engine ?? stageEngine;
    if (eng?.hasGaze()) {
      void eng.setGaze(dir);
    }
  },
  onAmbientClear: () => {
    const eng = stageBus.engine ?? stageEngine;
    if (eng?.hasGaze()) {
      void eng.setGaze(null);
    }
  },
});

function onStagePointerMove(e: PointerEvent) {
  idleAmbient.onPointerMove();
  const eng = stageBus.engine ?? stageEngine;
  if (!eng?.hasGaze()) return;
  const el = rootEl.value;
  if (!el) return;
  const rect = el.getBoundingClientRect();
  if (rect.width <= 0) return;
  const normX = (e.clientX - rect.left) / rect.width;
  const normY = rect.height > 0 ? (e.clientY - rect.top) / rect.height : undefined;
  gazeController.onPointerMove(normX, normY);
}

function onStagePointerLeave() {
  const eng = stageBus.engine ?? stageEngine;
  if (!eng?.hasGaze()) return;
  gazeController.onPointerLeave();
}

function onEngineReady(eng: StageEngine) {
  stageEngine = eng;
  if (skinSaving.value && eng.currentSkin === skin.effectiveSkin) {
    finishSkinSelection(eng.currentSkin === skinSaving.value);
  }
  syncStageTopInset();
  offEngineClip?.();
  offEngineClip = eng.onClipChange((clipId, reason) => {
    if (reason === 'start' && clipId) {
      if (!stageOwner.publish(clipId)) stageSync.pushImmediate({ clip: clipId });
    } else if (clipId === null) {
      if (!stageOwner.publish(null)) stageSync.pushImmediate({ clip: 'none' });
      // 推迟一拍微任务，让 onComplete 先结算自身 clip 状态，再让闲时调度接管强情绪自动回归计时
      queueMicrotask(() => idleAmbient.sync());
    }
  });
  stageOwner.bind(eng);
  const gazeCfg = eng.getGazeConfig();
  gazeController.setAllowedVertical(Boolean(gazeCfg?.up), Boolean(gazeCfg?.down));
  gazeController.reset();
  clipTriggers.onEngineReady();
  focusVisualHandler.syncIdleState({
    focusing: focus.isFocusing,
    busy: document.hidden || chat.realtimeCall || chat.speaking || chat.recording || chat.awaitingReply,
  });
  voicePresence.onEngineReady();
  idleAmbient.sync();
}

// 显示偏好同样跟 bus：舞台设置页拨的开关要在这一屏生效
const display = ref({ ...stageBus.display });
let offDisplay: (() => void) | null = null;
let offPrefs: (() => void) | null = null;
const booting = ref(auth.isLoggedIn);
const bootError = ref('');
const guestSubtitle = ref('');

// D1 修复：E2/E3/E5 的订阅式字幕 ref 必须在 fullSubtitle / useTypewriter 之前声明，
// 否则 useTypewriter 的 immediate watch 首次求值会命中 TDZ，导致 fullSubtitle 永久 undefined。
const petTouchSubtitle = ref('');
const petTouchFading = ref(false);
const focusSubtitle = ref('');
const focusSubtitleFading = ref(false);
const screenPlaySubtitle = ref('');
const screenPlayFading = ref(false);
const listenAlongSubtitle = ref('');
const listenAlongFading = ref(false);
watch(subjectGeneration, () => {
  guestSubtitle.value = petTouchSubtitle.value = focusSubtitle.value = screenPlaySubtitle.value = listenAlongSubtitle.value = '';
}, { flush: 'sync' });

function promptLogin() {
  openGuestLogin();
}

function confirmGuestLogin() {
  closeGuestLogin();
  void router.push(buildLoginRedirectTarget(route.fullPath));
}

function onGuestGateKeydown(e: KeyboardEvent) {
  if (e.ctrlKey || e.metaKey || e.altKey) return;
  if (!shouldOpenGuestLoginOnKey(e.key)) return;
  e.preventDefault();
  promptLogin();
}

const stateLabel = computed(() => {
  switch (chat.connection) {
    case 'connected': return '在线';
    case 'connecting': return '连接中';
    case 'handshaking': return '握手中';
    case 'reconnecting': return '重连中';
    case 'failed': return '已断开';
    default: return '离线';
  }
});

const stateTone = computed(() => {
  if (chat.isConnected) return 'teal';
  if (isGuest.value || chat.connection === 'closed' || chat.connection === 'failed') return 'off';
  return 'gold';
});

/**
 * 会话状态。连接态回答「通没通」，这里回答「她此刻在干什么」——
 * 用户真正关心的是后者。没有进行中的动作时留空，不占位。
 */
const activityLabel = computed(() => {
  if (!chat.isConnected) return '';
  if (chat.recording) return '在听';
  if (chat.speaking) return '在说';
  // 消息已发出、回复还没来：没有这个态，等待期 HUD 一片空白
  if (chat.awaitingReply) return '在想';
  return '';
});

/**
 * 设备标识。裸 MAC 又长又没意义，优先用别名；
 * 没别名时只留后两段，够区分多台设备，也保住终端感。
 */
const deviceLabel = computed(() => {
  const alias = device.activeDevice?.alias?.trim();
  if (alias) return alias;
  const mac = device.activeMac;
  if (!mac) return '';
  const parts = mac.split(':');
  return parts.length > 2 ? `··${parts.slice(-2).join(':')}` : mac;
});

/** 字幕条显示她最近一句话；设置页可整体关掉（老版的 show_subtitles 开关） */
const showSubtitles = ref(getPrefs().showSubtitles);
const innerOsEnabled = ref(getPrefs().innerOs);
const memorySourcesEnabled = ref(getPrefs().memorySources);
const cameraGesturesEnabled = ref(gesturesEnabled());
const voiceCapsuleEnabled = ref(capsuleEnabled());
const promiseBook = usePromiseBook();
const stagePromiseProposal = ref<PromiseCandidate | null>(null);
const stageCompletionProposal = ref<CompletionProposal | null>(null);
const deskAskBusy = ref(false);

async function confirmStagePromise(cand: PromiseCandidate) {
  if (stagePromiseProposal.value !== cand || !contactProfile()) return;
  stagePromiseProposal.value = null;
  const owner = subjectGeneration.value;
  try {
    const saved = await promiseBook.confirmProposal(cand);
    if (owner === subjectGeneration.value) toast(saved.reminderNote || '已记进她的小本本（仅本机）',
      saved.reminderStatus === 'failed' ? 'info' : 'success');
  } catch (error) {
    if (owner === subjectGeneration.value) toast((error as Error).message, 'error');
  }
}

async function confirmStageCompletion(prop: CompletionProposal) {
  if (stageCompletionProposal.value !== prop || !contactProfile()) return;
  stageCompletionProposal.value = null;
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

function closeVoiceCapsule() {
  voiceCapsuleEnabled.value = false;
  setPrefs({ voiceCapsule: false });
}

async function askDeskWhatImDoing() {
  closeStageContextMenu();
  if (deskAskBusy.value) return;
  deskAskBusy.value = true;
  try {
    const generation = subjectGeneration.value;
    const res = await askWhatAreYouDoingOnce({ readScreen: readScreenAwareContextOnce });
    if (alive && generation === subjectGeneration.value && !document.hidden)
      toast(res.reply, res.status === 'ok' ? 'info' : 'error', 4200);
  } finally {
    deskAskBusy.value = false;
  }
}
const innerOsText = computed(() =>
  innerOsEnabled.value && !chat.realtimeCall && !focus.isFocusing && !chat.recording &&
    !chat.muted && !chat.speaking && !stageCallNotice.value
    ? (innerOsBus.current.value?.text ?? '')
    : '',
);

watch(() => chat.muted || chat.recording || chat.speaking || chat.realtimeCall ||
  focus.isFocusing || Boolean(stageCallNotice.value), blocked => {
  if (blocked) innerOsBus.dismiss();
});

function tryTriggerInnerOs(scene: InnerOsScene) {
  innerOsBus.trigger(scene, {
    enabled: innerOsEnabled.value,
    muted: chat.muted || Boolean(stageCallNotice.value),
    speaking: chat.speaking,
    recording: chat.recording,
    inCall: chat.realtimeCall,
    focusing: focus.isFocusing,
    reducedMotion,
  });
}

/**
 * 立即按当前角色从本地持久化缓存恢复消息，必要时后台补拉云端历史：
 * 关闭应用/刷新页面/切出再回舞台屏时，首帧就能直接显示最新一条 AI 回复，
 * 不必等待异步接口或 WebSocket 握手。访客模式不读本地/云端聊天记录。
 */
function hydrateAndSyncHistory(agentId?: string) {
  if (isGuest.value) return;
  const id = (agentId ?? device.activeAgentId ?? chat.agentId).trim();
  if (id) {
    chat.hydrate(id);
    if (!chat.hasVisibleAssistant || chat.historySyncedAgentId !== id) {
      void chat.syncCloudHistory(id);
    }
  } else if (!chat.hasVisibleAssistant) {
    void chat.hydrateLocalSessionLog();
  }
}

watch(
  [isGuest, () => device.activeAgentId || chat.agentId],
  ([guest, id]) => {
    if (guest || !id) return;
    hydrateAndSyncHistory(id);
  },
  { immediate: true },
);

watch(showSubtitles, (visible) => {
  if (!visible) return;
  hydrateAndSyncHistory();
});

const fullSubtitle = computed(() => {
  if (!showSubtitles.value) return '';
  if (petTouchSubtitle.value && !chat.awaitingReply && !chat.speaking) {
    return petTouchSubtitle.value;
  }
  if (screenPlaySubtitle.value && !chat.awaitingReply && !chat.speaking) {
    return screenPlaySubtitle.value;
  }
  if (focusSubtitle.value && !chat.awaitingReply && !chat.speaking) {
    return focusSubtitle.value;
  }
  if (listenAlongSubtitle.value && !chat.awaitingReply && !chat.speaking) {
    return listenAlongSubtitle.value;
  }
  return isGuest.value ? guestSubtitle.value : (chat.lastAssistant?.text || '');
});

/** 已连接或已有缓存字幕时不再闪现「正在接通…」占位文案 */
const showBooting = computed(() => booting.value && !chat.isConnected && !fullSubtitle.value);

/**
 * 逐字上屏。服务端按句下发，直接绑就是整句往外蹦 ——
 * 长句会把字幕条猛地撑开，读起来像卡了一下。
 * 已完成/从缓存或历史恢复的回复直接全量上屏，避免关闭重开或切回页面时闪空重打。
 */
const subtitle = useTypewriter(() => fullSubtitle.value, {
  enabled: () => !reducedMotion,
  instant: () => !isGuest.value && Boolean(chat.lastAssistant && !chat.lastAssistant.pending),
});

/**
 * 等回复期间字幕位只闪一个光标（对齐老版 webview 的 loading 光标）。
 * 不这么做的话，字幕条会一直挂着她**上一句**回复 ——
 * 你刚说完话，屏上还是上一轮的答案，看起来像她答非所问。
 */
const waitingCaret = computed(() => showSubtitles.value && chat.awaitingReply);

/**
 * 她占着这一轮：等回复或正在说。
 * 对齐 webview 的发送↔停止互斥 —— 这期间输入区给的是「停止」而不是发送。
 */
const busy = computed(() => chat.awaitingReply || chat.speaking);
const canStageRetone = computed(
  () =>
    !isGuest.value &&
    !busy.value &&
    !chat.capturePending && !chat.recording && !chat.realtimeCall && !chat.lastAssistant?.pending &&
    quote.value?.kind !== 'call' &&
    !petTouchSubtitle.value &&
    !screenPlaySubtitle.value &&
    !focusSubtitle.value &&
    !listenAlongSubtitle.value &&
    Boolean(chat.lastAssistant?.text?.trim()),
);
const stageRecall = computed(() => {
  const last = chat.lastAssistant;
  const recall = latestAttachedRecall.value;
  if (!memorySourcesEnabled.value || !canStageRetone.value || !last || last.hydrated ||
      (last.sessionId && last.sessionId !== chat.sessionId) ||
      recall?.messageKey !== `${last.at}|assistant`) return null;
  return recall;
});
const stageRetoneTag = computed(() => {
  const active = chat.activeRetone;
  const last = chat.lastAssistant;
  if (!active || !last || active.key !== `${last.at}|assistant`) return '';
  return `${active.prefix} · ${active.label}`;
});

function onStageRetone() {
  const last = chat.lastAssistant;
  if (!last || !last.text.trim()) return;
  const res = chat.retoneMessage({
    key: `${last.at}|assistant`,
    role: 'assistant',
    text: last.text,
    isLatestAssistant: true,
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
  tryTriggerInnerOs('retone');
}
const mediaDisabled = computed(() => mediaEntryDisabled(chat.isConnected) || !voiceInputSupported.value);

function mediaTitle(label: string): string {
  if (!voiceInputSupported.value) {
    return `${label}：当前为纯文本模型，可直接打字或在连接设置中切换实时语音模型`;
  }
  return mediaInputsAvailable() ? label : `${label}：${MEDIA_UNAVAILABLE}`;
}

const { fileInput, processing, selectImage, openImagePicker, onPaste } = useChatImage(async (dataUrl) => {
  // 选图、压缩期间连接状态可能改变，不能把未发送的图片当作成功。
  if (!chat.isConnected) throw new Error('连接已断开，请重新连接后发图');
  idleAmbient.recordInteraction({ interrupt: true });
  if (chat.speaking || chat.awaitingReply) chat.abort();
  chat.sendImage(dataUrl, '');
  // 舞台单屏没有对话气泡区：发图后切到 RINE 历史页看回复进度
  await router.push({ name: 'history' });
});

function onStagePaste(event: ClipboardEvent) {
  if (isGuest.value) {
    event.preventDefault();
    promptLogin();
    return;
  }
  onPaste(event);
}

const guestRunner = createGuestGreetingRunner({
  isGuest: () => isGuest.value,
  onText: (text) => { guestSubtitle.value = text; },
  onEmotion: (emotion) => { chat.emotion = emotion; },
});

// E2 摄像头摸立绘：主窗舞台立绘热区、指尖光点与反馈台词
const handTracking = useHandTracking();
const petTouchRipple = ref<{ id: number; x: number; y: number; gesture: HandGesture } | null>(null);
let rippleSeq = 0;
let rippleTimer: ReturnType<typeof setTimeout> | null = null;

const handTouchHandler = createStageHandTouchHandler({
  receiptOwnsVisuals: true,
  getEngine: () => stageBus.engine ?? stageEngine,
  getEmotion: () => chat.emotion,
  setEmotion: (emotion) => chat.setEmotion(emotion),
  isSpeaking: () => chat.speaking,
  isRecording: () => chat.recording,
  isMuted: () => chat.muted || chat.realtimeCall || !!stageCallNotice.value,
  onTriplePokeUnlock: (title) => {
    if (!isGuest.value) recordActivity('egg');
    toast(`解锁 S;G 彩蛋：${title}`, 'success', 3200);
  },
  onSubtitle: (text, fading) => {
    petTouchSubtitle.value = text;
    petTouchFading.value = fading;
  },
  onRipple: ({ x, y, gesture }) => {
    if (gesture === 'pet' && !isGuest.value) recordActivity('pet');
    petTouchRipple.value = { id: ++rippleSeq, x, y, gesture };
    if (rippleTimer !== null) clearTimeout(rippleTimer);
    rippleTimer = setTimeout(() => {
      rippleTimer = null;
      petTouchRipple.value = null;
    }, 620);
  },
});

// 批次 A/B 场景片段触发器：enter / wave_hello（冷启动退场或首次进舞台）、turn_side（热键/主窗唤起）；
// 深夜 yawn_tired 交由 stageIdleAmbient 统一调度，避免两个独立定时器抢引擎
const clipTriggers = createStageClipTriggersController({
  getEngine: () => stageBus.engine ?? stageEngine,
  isLoggedIn: () => auth.isLoggedIn,
  isConnected: () => chat.isConnected,
  getEmotion: () => chat.emotion,
  isSpeaking: () => chat.speaking,
  isRecording: () => chat.recording,
  isAwaitingReply: () => chat.awaitingReply,
  isFocusing: () => focus.isFocusing,
  enableYawnTimer: false,
});

// Phase 4 对话/通话体态控制器（listen_tilt 倾听 + thinking_loop 400ms 防抖思考）
const voicePresence = createStageVoicePresenceController({
  getEngine: () => stageBus.engine ?? stageEngine,
  isRecording: () => chat.recording,
  isMuted: () => chat.muted,
  isSpeaking: () => chat.speaking,
  isAwaitingReply: () => chat.awaitingReply,
  isFocusing: () => focus.isFocusing,
  getEmotion: () => chat.emotion,
});

// watch() 在注册时就会读取这些值，必须先于闲时调度器初始化。
const screenLookPhase = ref<StageLookPhase>('idle');
const lookPanelOpen = ref(false);
const screenWatchState = ref<ScreenWatchState>({
  active: false,
  capturing: false,
  startedAt: null,
  endsAt: null,
  remainingSeconds: Math.ceil(SCREEN_WATCH_DURATION_MS / 1000),
  durationSeconds: Math.ceil(SCREEN_WATCH_DURATION_MS / 1000),
  framesSent: 0,
  framesSkipped: 0,
  maxFrames: SCREEN_WATCH_MAX_FRAMES,
  lastDiff: null,
});

// Phase 1 闲时行为调度器（三层节律：微视线漫游 + 姿态轮换协同 + 闲时 AI 片段）
const stageOwner = new StageOwner(() => skin.effectiveSkin, () => idleAmbient.sync());
let offStageOwner: (() => void) | undefined;
const idleAmbient = createStageIdleAmbientController({
  policy: stageOwner.policy,
  onHistory: stageOwner.save,
  ownsStage: stageOwner.owns,
  getSkin: () => skin.effectiveSkin,
  getSceneFeatures: () => ({ keyboard: scene.value.place === 'desk' }),
  isLowEnd: () => ((navigator as Navigator & { deviceMemory?: number }).deviceMemory ?? 8) <= 4,
  getEngine: () => stageBus.engine ?? stageEngine,
  getGazeController: () => gazeController,
  isEnabled: () => display.value.idleAmbient !== false,
  isFocusing: () => focus.isFocusing || focus.phase === 'focus' || focus.isBreak,
  isRealtimeCall: () => chat.realtimeCall || route.name === 'voice',
  hasCallNotice: () => Boolean(stageCallNotice.value),
  isScreenWatching: () => screenLookPhase.value !== 'idle' || screenWatchState.value.active,
  isSpeaking: () => chat.speaking,
  isRecording: () => chat.recording,
  isAwaitingReply: () => chat.awaitingReply,
  getEmotion: () => chat.emotion,
  isLoner: () => chat.loner,
  hasTransientSubtitle: () =>
    Boolean(petTouchSubtitle.value || focusSubtitle.value || screenPlaySubtitle.value || listenAlongSubtitle.value),
  isOverlayOpen: () => guestLoginOpen.value || skinPickerOpen.value || eggGallery.open.value || lookPanelOpen.value,
  getPlace: () => scene.value.place,
  onEmotionRelax: () => {
    const expr = skin.effectiveSkin === 'christmas' ? 'xmas_normal' : 'normal';
    stageSync.pushImmediate({ expression: expr });
    tryTriggerInnerOs('idle');
  },
});

const sceneToggleLabel = computed(() => stageScenePlaceLabel(scene.value.place));
const sceneToggleTitle = computed(() => {
  const next = getNextScenePlace(scene.value.place);
  return `当前：${stageScenePlaceLabel(scene.value.place)}，点击切换到${stageScenePlaceLabel(next)}`;
});

// Alpha8 P0-A 单槽舞台回执状态（同屏只占一槽，右下安全区、不拦截点击、不跟指尖）
const stageReceipt = ref<StageReceiptDisplay | null>(null);
const stageReceiptRuntime = createReceiptRuntime();
let stageReceiptSeq = 0;
let stageReceiptTimer: ReturnType<typeof setTimeout> | null = null;

function clearStageReceipt() {
  if (stageReceiptTimer !== null) {
    clearTimeout(stageReceiptTimer);
    stageReceiptTimer = null;
  }
  stageReceipt.value = null;
}

function showStageReceipt(
  resolved: ResolvedReceipt | null | undefined,
  opts?: { placement?: 'bottom-right' | 'bottom-left'; durationMs?: number },
) {
  if (!resolved || !resolved.ok || !resolved.text) return;
  if (stageReceiptTimer !== null) {
    clearTimeout(stageReceiptTimer);
    stageReceiptTimer = null;
  }
  stageReceipt.value = {
    id: resolved.id,
    text: resolved.text,
    iconPath: resolved.iconPath,
    placement: opts?.placement ?? 'bottom-right',
    seq: ++stageReceiptSeq,
  };
  const durationMs = Math.max(900, opts?.durationMs ?? 2400);
  stageReceiptTimer = setTimeout(() => {
    stageReceiptTimer = null;
    stageReceipt.value = null;
  }, durationMs);
}

type ManualReceipt = 'R01' | 'R02' | 'R03' | 'R04';
let actionSeq = 0;

function showManualReceipt(r: ResolvedReceipt) {
  showStageReceipt(r, { placement: r.id === 'R03' ? 'bottom-left' : 'bottom-right' });
}

function emitTouchReceipt(gesture: 'pet' | 'poke') {
  showManualReceipt(resolveReceipt(gesture === 'pet' ? 'R01' : 'R02', {
    skin: skin.effectiveSkin, speaking: chat.speaking, inCall: chat.realtimeCall,
  }));
}

function runManualReceipt(id: ManualReceipt) {
  if (document.hidden || stageCallNotice.value || chat.recording || chat.capturePending || skinSaving.value) return false;
  const engine = stageBus.engine ?? stageEngine;
  const activeSkin = skin.effectiveSkin;
  const seq = ++actionSeq;
  const canAct = () => seq === actionSeq && !document.hidden && !chat.speaking && !chat.realtimeCall &&
    !chat.recording && !stageCallNotice.value && !singing.value && !focus.isFocusing &&
    engine === (stageBus.engine ?? stageEngine) && skin.effectiveSkin === activeSkin;
  const res = executeStageReceiptAction(id, {
    skin: activeSkin,
    reducedMotion: prefersReducedMotion(),
    speaking: chat.speaking || singing.value || focus.isFocusing,
    inCall: chat.realtimeCall,
    engine,
    runtime: stageReceiptRuntime,
    isCurrent: canAct,
    onReceipt: showManualReceipt,
  });
  return res.executed && !res.resolved?.textOnly;
}

let pendingScene: typeof scene.value | null = null;
function toggleStageScenePlace() {
  if (!stageEngine || skinSaving.value) return;
  const nextPlace = getNextScenePlace(scene.value.place);
  idleAmbient.recordInteraction({ interrupt: true });
  clipTriggers.recordActivity();
  void tapFeedback();
  pendingScene ??= scene.value;
  stageBus.setScene(nextPlace, scene.value.time);
}

function onSceneResult(ok: boolean) {
  const original = pendingScene;
  pendingScene = null;
  if (!original) return;
  const changed = ok && original.place !== scene.value.place;
  if (!ok) stageBus.setScene(original.place, original.time, original.mode);
  showStageReceipt(resolveReceipt('R09', {
    skin: skin.effectiveSkin,
    textOverride: changed ? '场景已切换' : '场景未变',
  }));
}

// 圣诞皮肤 CSS 飘雪：轻量纯视觉氛围补偿（无 AI clips 时）
const CHRISTMAS_SNOWFLAKES = Array.from({ length: 18 }, (_, i) => ({
  id: i,
  left: `${((i * 19 + 7) % 94) + 3}%`,
  size: `${3 + (i % 3) * 1.5}px`,
  duration: `${8 + (i % 5) * 2.2}s`,
  delay: `${-((i * 1.7) % 10)}s`,
  drift: `${(i % 2 === 0 ? 1 : -1) * (10 + (i % 4) * 6)}px`,
  opacity: 0.28 + (i % 4) * 0.14,
}));

// 主窗立绘右键极简互动菜单（摸摸头 / 戳一下，复用 stageHandTouch 链路）
const stageContextMenu = ref<{ x: number; y: number } | null>(null);

function closeStageContextMenu() {
  if (menuEl.value?.contains(document.activeElement)) menuReturnFocus?.focus();
  menuReturnFocus = null;
  stageContextMenu.value = null;
}

function canOpenDesktopContextMenu(): boolean {
  // 移动端/触屏环境不弹桌面右键菜单，避免 Android 长按 400-500ms 触发 contextmenu
  // 截杀 600ms 长按独处手势（C10）。
  return caps.value.petRightClickMenu;
}

function openStageContextMenu(e: MouseEvent) {
  if (!canOpenDesktopContextMenu()) return;
  cancelLonerPress();
  menuReturnFocus = document.activeElement as HTMLElement | null;
  stageContextMenu.value = { x: e.clientX, y: e.clientY };
}

const menuEl = ref<HTMLElement | null>(null);
let menuReturnFocus: HTMLElement | null = null;

function openKeyboardMenu(event: KeyboardEvent) {
  if (event.target !== event.currentTarget || !canOpenDesktopContextMenu()) return;
  if (event.key !== 'ContextMenu' && !(event.shiftKey && event.key === 'F10')) return;
  event.preventDefault();
  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect();
  openStageContextMenu(new MouseEvent('contextmenu', {
    clientX: rect.left + rect.width / 2, clientY: rect.top + rect.height / 2,
  }));
}

function onStageContextMenuKeydown(e: KeyboardEvent) {
  if (!stageContextMenu.value || !menuEl.value) return;
  if (e.key === 'Escape' || e.key === 'Tab') {
    if (e.key === 'Escape') e.preventDefault();
    closeStageContextMenu();
    return;
  }
  const buttons = [...menuEl.value.querySelectorAll('button')];
  const index = buttons.indexOf(document.activeElement as HTMLButtonElement);
  const target = { ArrowDown: index + 1, ArrowUp: index - 1, Home: 0, End: buttons.length - 1 }[e.key];
  if (typeof target !== 'number' || !buttons.length) return;
  e.preventDefault();
  buttons[(target + buttons.length) % buttons.length].focus();
}

function onStageContextMenuOutside(e: Event) {
  if (!stageContextMenu.value) return;
  const target = e.target as HTMLElement | null;
  if (target?.closest?.('.stage-ctx')) return;
  closeStageContextMenu();
}

watch(stageContextMenu, (menu) => {
  if (typeof window === 'undefined') return;
  if (menu) {
    void nextTick(() => {
      const el = menuEl.value;
      if (!el || stageContextMenu.value !== menu) return;
      menu.x = Math.max(8, Math.min(menu.x, window.innerWidth - el.offsetWidth - 8));
      menu.y = Math.max(8, Math.min(menu.y, window.innerHeight - el.offsetHeight - 8));
      el.querySelector('button')?.focus();
    });
    window.addEventListener('keydown', onStageContextMenuKeydown);
    window.addEventListener('pointerdown', onStageContextMenuOutside, true);
  } else {
    window.removeEventListener('keydown', onStageContextMenuKeydown);
    window.removeEventListener('pointerdown', onStageContextMenuOutside, true);
  }
});

function triggerStageMenuGesture(gesture: 'pet' | 'poke') {
  const pos = stageContextMenu.value;
  closeStageContextMenu();
  if (chat.speaking || chat.realtimeCall) {
    emitTouchReceipt(gesture);
    return;
  }
  const rect = rootEl.value?.getBoundingClientRect();
  const normX =
    pos && rect && rect.width > 0
      ? Math.max(0.15, Math.min(0.85, (pos.x - rect.left) / rect.width))
      : 0.5;
  const normY =
    pos && rect && rect.height > 0
      ? Math.max(0.2, Math.min(0.8, (pos.y - rect.top) / rect.height))
      : (gesture === 'pet' ? 0.36 : 0.5);
  stageTapTouch.triggerHit({
    gesture, zone: gesture === 'pet' ? 'head' : 'cheek', x: normX, y: normY, pointerType: 'menu',
  });
}

function greetStage(id: 'R03' | 'R04') {
  if (!chat.speaking && !chat.realtimeCall) {
    idleAmbient.recordInteraction({ interrupt: true });
    clipTriggers.recordActivity();
  }
  if (runManualReceipt(id)) void tapFeedback();
}

function triggerStageReceiptMenuAction(id: 'R03' | 'R04') {
  closeStageContextMenu();
  greetStage(id);
}

// 桌宠的动态已由 stage.playCue 同步。缺片段时仅补本装静态，不重复发起互动。
watch(desktopPetGestureReceipt, (ev) => {
  if (!ev || document.hidden) return;
  const id = ({ pet: 'R01', poke: 'R02', wave: 'R03', heart: 'R04' } as const)[ev.gesture as 'pet' | 'poke' | 'wave' | 'heart'];
  if (!id) return;
  const eng = stageBus.engine ?? stageEngine;
  const r = resolveReceipt(id, {
    skin: skin.effectiveSkin, reducedMotion: prefersReducedMotion(), lowPower: eng?.isLowPower,
    speaking: chat.speaking || chat.recording || focus.isFocusing, inCall: chat.realtimeCall,
    clipAvailable: key => !!eng?.hasClip(key),
    expressionAvailable: key => !!eng?.hasStaticFrame(key),
  });
  showManualReceipt(r);
  if (!r.clip && r.expression && eng?.currentSkin === skin.effectiveSkin) {
    void eng.showStaticFrame(r.expression, r.pose);
  }
});

// P1 试点：页面隐藏/主窗最小化 ≥5 分钟后恢复可见时播一次「她醒来」片段（wake_up）；
// 短时唤起（未触发 wake_up）则触发 turn_side 回头片段
const wakeUpController = createStageWakeUpController({
  getEngine: () => stageBus.engine ?? stageEngine,
  getEmotion: () => chat.emotion,
  isSpeaking: () => chat.speaking,
  isRecording: () => chat.recording,
  onShortReactivate: (elapsedMs) => {
    clipTriggers.onShortWindowReactivate(elapsedMs);
  },
});

const showHandCursor = computed(
  () =>
    caps.value.cameraHandTracking &&
    handTracking.enabled.value &&
    handTracking.surface.value === 'stage' &&
    handTracking.status.value === 'active' &&
    handTracking.cursor.value.visible,
);

// E2 手部追踪指尖位置可作为 gaze 指针源（鼠标最近移动时鼠标优先，无 gaze 配置时静默）
watch(
  () => ({
    active: showHandCursor.value,
    x: handTracking.cursor.value.x,
    y: handTracking.cursor.value.y,
  }),
  ({ active, x, y }) => {
    const eng = stageBus.engine ?? stageEngine;
    if (!eng?.hasGaze()) return;
    gazeController.onHandCursor(x, active, y);
  },
);

watch(
  [() => auth.isLoggedIn, () => chat.isConnected, () => bootLogoVisible.value],
  () => {
    if (!clipTriggers.tryEntryIntro()) {
      clipTriggers.tryWaveHello();
    }
  },
);

watch(
  [() => focus.isFocusing, () => chat.speaking, () => chat.recording, () => chat.awaitingReply, () => chat.realtimeCall],
  ([focusing, speaking, recording, awaiting]) => {
    focusVisualHandler.syncIdleState({
      focusing,
      busy: document.hidden || speaking || recording || awaiting || chat.realtimeCall,
    });
    if (speaking || recording || chat.realtimeCall) {
      ++actionSeq;
      const eng = stageBus.engine ?? stageEngine;
      const clip = eng?.loadingClip ?? eng?.currentClip;
      if (clip && ['wave_hello', 'shy_react', 'pet_react', 'poke_react'].includes(clip)) eng?.stopClip();
    }
    if (speaking || recording || awaiting) {
      clipTriggers.recordActivity();
    }
  },
);

watch(
  [
    () => chat.recording,
    () => chat.muted,
    () => chat.speaking,
    () => chat.awaitingReply,
    () => focus.isFocusing,
    () => chat.emotion,
  ],
  () => {
    voicePresence.sync();
  },
);

watch(
  [() => chat.speaking, () => chat.awaitingReply],
  ([speaking, awaiting], [prevSpeaking, prevAwaiting]) => {
    if (speaking && !prevSpeaking) {
      idleAmbient.nudgeDialogueGaze('speaking');
    } else if (awaiting && !prevAwaiting && !speaking) {
      idleAmbient.nudgeDialogueGaze('thinking');
    } else if (!awaiting && prevAwaiting && !speaking) {
      idleAmbient.nudgeDialogueGaze('reply');
    }
  },
);

watch(
  [
    () => display.value.idleAmbient,
    () => focus.isFocusing,
    () => focus.phase,
    () => chat.realtimeCall,
    () => route.name,
    () => stageCallNotice.value,
    () => screenLookPhase.value,
    () => screenWatchState.value.active,
    () => chat.speaking,
    () => chat.recording,
    () => chat.awaitingReply,
    () => chat.emotion,
    () => chat.loner,
    () => petTouchSubtitle.value,
    () => focusSubtitle.value,
    () => screenPlaySubtitle.value,
    () => guestLoginOpen.value,
    () => skinPickerOpen.value,
    () => eggGallery.open.value,
    () => lookPanelOpen.value,
  ],
  () => {
    stageSync.pushImmediate({
      idleEnabled: display.value.idleAmbient !== false,
      stageBusy: chat.awaitingReply || chat.realtimeCall || screenLookPhase.value !== 'idle' ||
        screenWatchState.value.active || Boolean(stageCallNotice.value) || route.name === 'voice',
    });
    idleAmbient.sync();
  },
  { immediate: true },
);

watch(
  [() => scene.value.place, () => scene.value.time, () => skin.effectiveSkin],
  () => {
    idleAmbient.recordInteraction({ interrupt: true });
  },
);

const handCamIndicatorText = computed(() => {
  switch (handTracking.status.value) {
    case 'active':
      return '摄像头使用中';
    case 'starting':
      return '摄像头开启中';
    case 'denied':
    case 'unavailable':
    case 'error':
      return '摄像头不可用';
    default:
      return '';
  }
});

const handCamIndicatorTitle = computed(() => {
  if (handTracking.reason.value) {
    return `${handTracking.reason.value}（点击前往系统设置）`;
  }
  return `${PET_TOUCH_PRIVACY_NOTE}（点击前往系统设置）`;
});

// Alpha8 D 组（手势状态）与 E 组（看屏分享状态）严格状态映射
const stageGestureConfirmScene = ref<'R13' | 'R14' | null>(null);
const stageGestureAlpha8State = computed(() => {
  if (!caps.value.cameraHandTracking || !handTracking.enabled.value) return null;
  const st = handTracking.status.value;
  if (st === 'denied') {
    return resolveGestureStateAsset({ state: 'locked', permissionGranted: false, sessionActive: false });
  }
  if (st === 'unavailable' || st === 'error') {
    return resolveGestureStateAsset({ state: 'failed', permissionGranted: true, sessionActive: false });
  }
  if (stageGestureConfirmScene.value && st === 'active') {
    return resolveGestureStateAsset({
      state: 'confirmed',
      scene: stageGestureConfirmScene.value,
      permissionGranted: true,
      sessionActive: true,
    });
  }
  if (st === 'active' || st === 'starting') {
    return resolveGestureStateAsset({ state: 'scanning', permissionGranted: true, sessionActive: true });
  }
  return null;
});

const stageScreenAlpha8State = computed(() => {
  if (screenWatchState.value.active || screenLookPhase.value !== 'idle') {
    return resolveScreenShareAsset({ state: 'sharing', streamActive: true });
  }
  return null;
});

// B4 纪念日轻仪式：当天见面仅轻提示一次，不打卡、不清零、可关闭
const companionStore = useCompanionStore();
const anniversaryDismissedDay = ref('');
const stageAnniversaryNotice = computed(() => {
  if (isGuest.value || stageCallNotice.value || chat.realtimeCall) return null;
  const todayPrompt = getTodayOnceAnniversaryPrompt({
    activities: companionStore.state.activities ?? [],
    markSeen: false,
  });
  if (!todayPrompt || anniversaryDismissedDay.value === todayPrompt.day) return null;
  return todayPrompt;
});
function dismissStageAnniversary() {
  const cur = stageAnniversaryNotice.value;
  if (!cur) return;
  anniversaryDismissedDay.value = cur.day;
  markAnniversarySeen(cur.day);
}

// E3 专注陪伴模式：胶囊面板、阶段台词与立绘反馈
const focusDockEl = ref<HTMLElement | null>(null);
const focusPanelOpen = ref(false);
let offFocusTransition: (() => void) | null = null;
let offFocusBack: (() => void) | null = null;

const focusVisualHandler = createStageFocusVisualHandler({
  getEngine: () => stageBus.engine ?? stageEngine,
  isReducedMotion: () => prefersReducedMotion() || chat.realtimeCall || document.hidden,
  getEmotion: () => chat.emotion,
  setEmotion: (emotion) => chat.setEmotion(emotion),
  isSpeaking: () => chat.speaking,
  isRecording: () => chat.recording,
  onSubtitle: (text, fading) => {
    focusSubtitle.value = text;
    focusSubtitleFading.value = fading;
  },
});

const focusStickerSrc = computed(() =>
  focus.isBreak ? '/stickers/focus/focus-coffee.png' : '/stickers/focus/focus-badge.png',
);
const focusTodayLabel = computed(() => formatFocusDurationText(focus.todayFocusSeconds));

function toggleFocusPanel() {
  focusPanelOpen.value = !focusPanelOpen.value;
}

function startFocus() {
  void tapFeedback();
  focus.start();
  focusPanelOpen.value = false;
}

function pauseFocus() {
  void tapFeedback();
  focus.pause();
  toast('专注已暂停，随时可以继续', 'info', 2200);
}

function resumeFocus() {
  void tapFeedback();
  focus.resume();
  toast('继续专注，保持节奏', 'info', 2200);
}

function skipFocusBreak() {
  void tapFeedback();
  focus.skipBreak();
}

function stopFocus() {
  void tapFeedback();
  focus.stop();
  focusPanelOpen.value = false;
}

function selectFocusPreset(focusMinutes: number, breakMinutes: number) {
  void tapFeedback();
  const active = focus.isActive;
  focus.setDurations(focusMinutes, breakMinutes);
  if (active) {
    toast(`已设为 ${focusMinutes}/${breakMinutes} 分钟，将在下一轮生效`, 'info', 2400);
  }
}

function onFocusPanelKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && focusPanelOpen.value) {
    e.preventDefault();
    focusPanelOpen.value = false;
  }
}

function onFocusOutsidePointerDown(e: Event) {
  if (!focusPanelOpen.value) return;
  const target = e.target as Node | null;
  if (target && focusDockEl.value && !focusDockEl.value.contains(target)) {
    focusPanelOpen.value = false;
  }
}

watch(focusPanelOpen, (open) => {
  if (open) {
    offFocusBack = onBackButton(() => {
      focusPanelOpen.value = false;
      return true;
    });
    if (typeof window !== 'undefined') {
      window.addEventListener('keydown', onFocusPanelKeydown);
      window.addEventListener('pointerdown', onFocusOutsidePointerDown, true);
    }
  } else {
    offFocusBack?.();
    offFocusBack = null;
    if (typeof window !== 'undefined') {
      window.removeEventListener('keydown', onFocusPanelKeydown);
      window.removeEventListener('pointerdown', onFocusOutsidePointerDown, true);
    }
  }
});

// B1 陪听舞台端反应控制器：复用现有 clip/表情/视线/字幕条，不写聊天记录、不朗读、不打断说话/通话/录音/专注
const listenAlongVisual = createStageListenAlongVisualHandler({
  getEngine: () => stageBus.engine ?? stageEngine,
  getGazeController: () => gazeController,
  getEmotion: () => chat.emotion,
  setEmotion: (emotion) => chat.setEmotion(emotion),
  isSpeaking: () => chat.speaking,
  isRecording: () => chat.recording,
  isInCall: () => chat.realtimeCall || Boolean(stageCallNotice.value),
  isFocusing: () => focus.isFocusing,
  isMuted: () => chat.muted,
  isHidden: () => typeof document !== 'undefined' && document.hidden,
  onSubtitle: (text, fading) => {
    listenAlongSubtitle.value = text;
    listenAlongFading.value = fading;
  },
});

watch(
  () => listenAlong.beatSeq,
  () => {
    if (!listenAlong.active || listenAlong.paused) return;
    const plan = listenAlong.latestPlan;
    if (plan?.due) {
      listenAlongVisual.applyBeat(plan);
    }
  },
);

watch(
  [
    () => listenAlong.active,
    () => listenAlong.paused,
    () => chat.realtimeCall,
    () => Boolean(stageCallNotice.value),
    () => focus.isFocusing,
    () => chat.muted,
    () => chat.speaking,
    () => chat.recording,
  ],
  ([active, paused, inCall, hasCallNotice, focusing, muted, speaking, recording]) => {
    if (!active || paused) {
      listenAlongVisual.clear();
      return;
    }
    if (inCall || hasCallNotice) {
      listenAlong.pauseSession('incoming-call');
      listenAlongVisual.clear();
      return;
    }
    if (focusing) {
      listenAlong.pauseSession('focus');
      listenAlongVisual.clear();
      return;
    }
    if (muted) {
      listenAlong.pauseSession('muted');
      listenAlongVisual.clear();
      return;
    }
    if (speaking || recording) {
      listenAlongVisual.clear();
    }
  },
);

// E5 看屏陪玩（M4b）：单次「看看我在干嘛」+ 2 分钟陪看会话状态机与舞台反馈
// B1 手动 L1 陪看主入口复用手动单帧（点一次看一帧、不落盘、连点承接最近 1–2 次本机内存摘要），
// 绝不把 B1 入口默认接到 2 分钟连续看屏会话。
const screenStatus = ref<SystemScreenStatus | null>(null);
const screenReplyPending = ref(false);
let screenReplyBaselineId = '';
let screenReplySource: 'once' | 'watch' | null = null;
let screenStatusSeq = 0;
let offScreenCaps: (() => void) | null = null;

/** B1 手动 L1 陪看本机内存上下文的账号/角色隔离标识（访客为空，切号/登出/离页/停止即清） */
const lookContextProfile = computed(() => {
  if (isGuest.value) return '';
  const cp = contactProfile();
  const aid = (device.activeAgentId || chat.agentId || '').trim();
  if (cp) return `${cp}:${aid}`;
  const uid = auth.userId.trim();
  return uid ? `${activeBackendState.mode}:${activeBackendState.profileId}:${uid}:${aid}` : '';
});
const screenLookContextCount = ref(0);

function syncLookContextCount() {
  screenLookContextCount.value = lookContextProfile.value
    ? getLookContext(lookContextProfile.value).length
    : 0;
}

function resetScreenLookContext() {
  clearLookContext();
  screenLookContextCount.value = 0;
}

watch(
  [lookContextProfile, subjectGeneration, () => auth.isLoggedIn],
  () => {
    resetScreenLookContext();
  },
  { flush: 'sync' },
);

const screenPlayVisual = createStageScreenPlayVisualHandler({
  getEngine: () => stageBus.engine ?? stageEngine,
  getEmotion: () => chat.emotion,
  setEmotion: (emotion) => chat.setEmotion(emotion),
  isSpeaking: () => chat.speaking,
  isRecording: () => chat.recording,
  onSubtitle: (text, fading) => {
    screenPlaySubtitle.value = text;
    screenPlayFading.value = fading;
  },
  isNsgo: () => caps.value.inNsgo,
  showPetBubble: showDesktopPetBubble,
});

const screenPlayGate = computed(() =>
  getStageScreenPlayGate(screenStatus.value, { isNsgo: caps.value.inNsgo }),
);

const screenLookButtonDisabled = computed(
  () =>
    screenPlayGate.value.buttonDisabled ||
    screenLookPhase.value === 'capturing' ||
    screenWatchState.value.active,
);

const screenWatchButtonDisabled = computed(
  () =>
    screenPlayGate.value.buttonDisabled ||
    screenLookPhase.value === 'capturing' ||
    screenWatchState.value.active,
);

const screenLookAriaLabel = computed(() => {
  if (screenLookPhase.value === 'capturing') return '正在看你的屏幕';
  if (screenPlayGate.value.kind === 'unsupported') {
    return `看看我在干嘛（不可用：${screenPlayGate.value.reason}）`;
  }
  if (screenPlayGate.value.kind === 'disabled') {
    return `看看我在干嘛（${SCREEN_PLAY_ENABLE_TOAST}）`;
  }
  return '看看我在干嘛';
});

const screenLookTitle = computed(() => {
  if (screenPlayGate.value.kind !== 'ready') return screenPlayGate.value.title;
  if (screenPlayGate.value.permissionDenied) return screenPlayGate.value.title;
  return screenLookContextCount.value > 0
    ? `陪我看这条：再截 1 帧并承接上次看屏上下文，可连点（仅本机内存，切号/离页/停止即清 · ${SCREEN_PLAY_PRIVACY_NOTE}）`
    : `陪我看这条：截当前屏幕 1 帧给红莉栖看，可连点承接上文（${SCREEN_PLAY_PRIVACY_NOTE}）`;
});

const mobileLookTitle = computed(() => {
  if (!mobileLookEnabled.value) return '前往系统能力开启「看看这条」';
  return screenLookContextCount.value > 0
    ? '陪我看这条：再截当前屏幕 1 帧并承接上次上下文（不落盘、自动屏蔽敏感应用）'
    : '陪我看这条：截取当前屏幕 1 帧让红莉栖点评，可连点（不落盘、自动屏蔽敏感应用）';
});

const screenWatchTitle = computed(() => {
  if (screenPlayGate.value.kind === 'unsupported') return screenPlayGate.value.reason;
  if (screenPlayGate.value.kind === 'disabled') return SCREEN_PLAY_ENABLE_TOAST;
  return `开启 2 分钟看屏陪玩（每 8 秒差帧去重，最多 12 帧，随时可停 · ${SCREEN_PLAY_PRIVACY_NOTE}）`;
});

const screenWatchCountdown = computed(() =>
  formatScreenWatchCountdown(screenWatchState.value.remainingSeconds),
);

const screenWatchProgress = computed(() => {
  const total = screenWatchState.value.durationSeconds;
  if (!screenWatchState.value.active || total <= 0) return 0;
  const done = total - screenWatchState.value.remainingSeconds;
  return Math.min(1, Math.max(0, done / total));
});

async function refreshScreenStatus(): Promise<SystemScreenStatus | null> {
  if (!caps.value.desktopScreenCapture) return null;
  const seq = ++screenStatusSeq;
  try {
    const next = await fetchSystemScreenStatus();
    if (seq === screenStatusSeq) {
      screenStatus.value = next;
      if (!next?.enabled) resetScreenLookContext();
    }
    return next;
  } catch {
    return screenStatus.value;
  }
}

function armScreenReplyFeedback(source: 'once' | 'watch' = 'watch') {
  screenReplyBaselineId = chat.lastAssistant?.id ?? '';
  screenReplySource = source;
  screenReplyPending.value = true;
}

const screenWatchSession = createScreenWatchSession({
  capture: () => captureSystemScreen(),
  sendFrame: (dataUrl, prompt) => {
    if (!chat.isConnected) return;
    armScreenReplyFeedback('watch');
    chat.sendImage(dataUrl, prompt);
  },
  sendSummary: (prompt) => {
    if (!chat.isConnected) return;
    armScreenReplyFeedback('watch');
    chat.sendSilentText(prompt);
    chat.setAwaitingReply(true);
  },
  isChatConnected: () => chat.isConnected,
  isChatBusy: () => chat.speaking || chat.awaitingReply,
  onStateChange: (next) => {
    screenWatchState.value = next;
  },
  onComplete: (reason, stats) => {
    screenPlayVisual.onWatchStop(reason, stats);
    resetScreenLookContext();
    if (reason === 'user-stop') {
      toast('已停止看屏陪玩', 'info', 2400);
    } else if (reason === 'timeout' || reason === 'max-frames') {
      toast(
        stats.summarySent
          ? '2 分钟看屏陪玩结束，红莉栖正在总结刚才看到的画面…'
          : '2 分钟看屏陪玩已结束',
        'success',
        3600,
      );
    } else if (reason === 'disconnected') {
      toast('连接已断开，看屏陪玩已自动停止', 'info', 3600);
    } else if (reason === 'error') {
      toast(stats.lastError || '截屏出错，看屏陪玩已自动停止', 'error', 4200);
    }
  },
});

function onScreenUnsupportedClick() {
  if (screenPlayGate.value.kind !== 'unsupported') return;
  toast(screenPlayGate.value.reason, 'info', 4000);
}

/**
 * B1 手动 L1 陪看主入口（复用 E5 单帧按钮）：
 * 用户点一次看一帧、抓完即释放、可连点承接最近 1–2 次本机内存摘要，不接入 2 分钟连续看屏。
 */
async function triggerLookAtScreen() {
  if (screenLookPhase.value === 'capturing' || screenWatchState.value.active) return;
  void tapFeedback();
  screenReplyBaselineId = chat.lastAssistant?.id ?? '';
  const result = await runStageLookOnce({
    isNsgo: caps.value.inNsgo,
    isGuest: isGuest.value,
    status: screenStatus.value,
    refreshStatus: refreshScreenStatus,
    lookContextProfile: lookContextProfile.value,
    promptLogin,
    capture: () => captureSystemScreen(),
    chat,
    navigateToSystem: () => router.push({ name: 'system' }),
    notify: (text, kind, ms) => toast(text, kind, ms),
    onPhaseChange: (phase) => {
      screenLookPhase.value = phase;
    },
    visual: screenPlayVisual,
  });
  if (result.outcome === 'sent') {
    screenReplySource = 'once';
    screenReplyPending.value = true;
  } else if (
    result.outcome === 'cancelled' ||
    result.outcome === 'redirected' ||
    result.outcome === 'unsupported'
  ) {
    resetScreenLookContext();
  }
}

// 指向只打开本机轻量读取入口。没有离线视觉分析器时不启动拍摄、投屏或模型请求。
const lookDialog = ref<HTMLDialogElement>();
const clipboardDropBusy = ref(false);
let alive = true;
let lastPoint = -Infinity;
function openLookPanel() {
  if (isGuest.value || lookPanelOpen.value || !caps.value.desktopScreenCapture) return;
  if (typeof lookDialog.value?.showModal !== 'function') {
    toast('请在系统能力里使用看屏轻量版', 'info');
    return;
  }
  lookDialog.value.showModal();
  lookPanelOpen.value = true;
}
function closeLookPanel() {
  lookDialog.value?.close();
  lookPanelOpen.value = false;
}

function fillSelection(text: string) {
  text = text.trim();
  if (!text) return toast('没有读到文字，可手动粘贴。', 'info');
  if (isSensitiveClipboardText(text)) return toast('可能含敏感信息，请手动核对。', 'info');
  if (draft.value.length + text.length > 4000) return toast('文字太长，请分段粘贴。', 'info');
  draft.value += text;
  void focusStageInput();
}

async function triggerClipboardDrop() {
  if (clipboardDropBusy.value || isGuest.value) return;
  clipboardDropBusy.value = true;
  const generation = subjectGeneration.value;
  const session = chat.sessionId;
  try {
    const text = window.getSelection()?.toString().trim() || await navigator.clipboard.readText();
    if (alive && generation === subjectGeneration.value && session === chat.sessionId && !document.hidden)
      fillSelection(text);
  } catch {
    if (alive && generation === subjectGeneration.value) toast('无法读取剪贴板，请手动粘贴。', 'info');
  } finally {
    clipboardDropBusy.value = false;
  }
}

function onStageDrop(e: DragEvent) {
  if (isGuest.value || !caps.value.isDesktop) return;
  const payload = extractDroppedStagePayload(e.dataTransfer);
  if (payload.kind === 'text' && payload.text) fillSelection(payload.text);
  else if (payload.kind === 'image') toast('请使用输入框旁的图片按钮选择要发送的图片。', 'info');
}

async function startScreenWatchSession() {
  if (screenLookPhase.value === 'capturing' || screenWatchState.value.active) return;
  if (isGuest.value) {
    promptLogin();
    return;
  }
  if (!screenStatus.value && caps.value.desktopScreenCapture) {
    await refreshScreenStatus();
  }
  const gate = screenPlayGate.value;
  if (gate.kind === 'unsupported') {
    toast(gate.reason, 'info', 4000);
    return;
  }
  if (gate.needsEnableRedirect) {
    toast(SCREEN_PLAY_ENABLE_TOAST, 'info', 3600);
    await router.push({ name: 'system' });
    return;
  }
  if (!chat.isConnected) {
    await chat.ensureSession().catch(() => {});
  }
  if (!chat.isConnected) {
    toast('聊天会话尚未连接，请先等待连接后再开启看屏陪玩', 'error', 4000);
    return;
  }
  void tapFeedback();
  screenLookPhase.value = 'idle';
  if (screenWatchSession.start()) {
    screenPlayVisual.onWatchStart();
    toast('已开启 2 分钟看屏陪玩，随时可点停止', 'info', 3200);
  }
}

async function refreshMobileLookStatus() {
  if (!caps.value.mobileScreenCaptureL1) return;
  try {
    const st = await getMobileScreenStatus();
    mobileLookEnabled.value = Boolean(st?.supported && st?.enabled);
    if (!mobileLookEnabled.value) resetScreenLookContext();
  } catch {
    mobileLookEnabled.value = false;
    resetScreenLookContext();
  }
}

async function triggerAndroidStageLookOnce() {
  if (!caps.value.mobileScreenCaptureL1 || mobileLookBusy.value) return;
  if (isGuest.value) {
    promptLogin();
    return;
  }
  void tapFeedback();
  if (!mobileLookEnabled.value) {
    await refreshMobileLookStatus();
    if (!mobileLookEnabled.value) {
      toast('先到 系统能力 → 看看这条 打开单帧看屏开关', 'info', 3600);
      await router.push({ name: 'system' });
      return;
    }
  }
  mobileLookBusy.value = true;
  screenPlayVisual.onLookingStart();
  try {
    const res = await triggerMobileLookOnce({ source: 'stage' });
    if (res.status === 'ok' && res.commentary) {
      if (lookContextProfile.value) {
        recordLookContext(res.commentary, Date.now(), lookContextProfile.value);
        syncLookContextCount();
      }
      screenPlayVisual.onReplyArrived(res.commentary);
    } else if (res.status === 'blocked_sensitive') {
      resetScreenLookContext();
      toast(res.message || '这个页面不方便看哦', 'info', 4000);
    } else if (res.status === 'cancelled') {
      resetScreenLookContext();
      screenPlayVisual.onCancelled();
    } else if (res.status === 'error' || res.status === 'black_screen' || res.status === 'denied' || res.status === 'timeout') {
      const msg = res.message || '截屏失败，请稍后重试';
      toast(msg, 'error', 4200);
      screenPlayVisual.onError(msg);
    }
  } catch (e) {
    const msg = e instanceof Error ? e.message : '截屏失败，请稍后重试';
    toast(msg, 'error', 4200);
    screenPlayVisual.onError(msg);
  } finally {
    mobileLookBusy.value = false;
  }
}

function stopScreenWatchSession() {
  resetScreenLookContext();
  if (!screenWatchState.value.active) return;
  void tapFeedback();
  screenWatchSession.stop('user-stop');
}

function abortStageTurn() {
  if (screenReplyPending.value || screenLookPhase.value !== 'idle' || screenLookContextCount.value > 0) {
    screenReplyPending.value = false;
    screenReplySource = null;
    screenLookPhase.value = 'idle';
    resetScreenLookContext();
  }
  chat.abort();
}

watch(
  [() => chat.lastAssistant?.id, () => chat.lastAssistant?.text, () => chat.awaitingReply],
  ([assistantId, assistantText, awaiting]) => {
    if (!screenReplyPending.value) return;
    if (assistantId && assistantId !== screenReplyBaselineId && assistantText?.trim()) {
      const source = screenReplySource;
      screenReplyPending.value = false;
      screenReplySource = null;
      screenLookPhase.value = 'idle';
      if (source === 'once' && lookContextProfile.value) {
        recordLookContext(assistantText, Date.now(), lookContextProfile.value);
        syncLookContextCount();
      }
      screenPlayVisual.onReplyArrived(assistantText);
      return;
    }
    if (!awaiting && !chat.speaking && screenLookPhase.value === 'awaiting-reply') {
      screenReplyPending.value = false;
      screenReplySource = null;
      screenLookPhase.value = 'idle';
    }
  },
);

watch(
  () => auth.isLoggedIn,
  (loggedIn) => {
    if (!loggedIn && screenWatchState.value.active) {
      screenWatchSession.stop('user-stop');
    }
  },
);

watch(
  [
    () => focus.phase,
    () => focus.isFocusing,
    () => chat.loner,
    () => activityLabel.value,
    () => handTracking.status.value,
    () => screenWatchState.value.active,
    () => screenLookPhase.value,
    () => caps.value.nativeStatusBar,
  ],
  () => {
    void nextTick(syncStageTopInset);
  },
);

let offHandGesture: (() => void) | null = null;
let offDropped: (() => void) | null = null;
let offFocusRepair: (() => void) | null = null;

function cancelStageInput() {
  ++actionSeq;
  stageTapTouch.cancel();
  closeStageContextMenu();
}
function onStageVisibility() {
  if (document.hidden) {
    cancelStageInput();
    if (listenAlong.active && !listenAlong.paused) {
      listenAlong.pauseSession('lock-screen');
    }
    listenAlongVisual.clear();
  }
  focusVisualHandler.syncIdleState({
    focusing: focus.isFocusing,
    busy: document.hidden || chat.speaking || chat.realtimeCall || chat.recording || chat.awaitingReply,
  });
}

onMounted(async () => {
  window.addEventListener('blur', cancelStageInput);
  document.addEventListener('visibilitychange', onStageVisibility);
  // P1-1：鼠标点输入框不聚焦（WebKitGTK/GTK IME 吞掉默认聚焦）。在根容器上
  // 捕获阶段显式聚焦命中的输入框，见 inputFocus.ts。
  offFocusRepair = attachFieldFocusRepair(rootEl.value);

  syncStageTopInset();
  void nextTick(syncStageTopInset);
  if (typeof ResizeObserver !== 'undefined') {
    topInsetRo = new ResizeObserver(() => syncStageTopInset());
    if (rootEl.value) topInsetRo.observe(rootEl.value);
    if (hudEl.value) topInsetRo.observe(hudEl.value);
    if (focusDockEl.value) topInsetRo.observe(focusDockEl.value);
  }
  if (typeof window !== 'undefined') {
    window.addEventListener('resize', syncStageTopInset);
  }
  if (typeof document !== 'undefined') {
    document.addEventListener('fullscreenchange', syncStageTopInset);
  }

  if (caps.value.desktopFileDrop) {
    offDropped = onDroppedFiles((files) => {
      const firstImg = files.find(isImagePickedFile);
      if (!firstImg) return;
      if (isGuest.value) {
        promptLogin();
        return;
      }
      void (async () => {
        try {
          const f = await readDroppedFile(firstImg);
          const { dataUrl } = await prepareChatImage(f);
          if (!chat.isConnected) {
            toast('连接已断开，请重新连接后发图', 'error');
            return;
          }
          if (chat.speaking || chat.awaitingReply) chat.abort();
          chat.sendImage(dataUrl, '');
          await router.push({ name: 'history' });
        } catch (err) {
          toast(err instanceof Error ? err.message : '读取拖入图片失败', 'error');
        }
      })();
    });
  }

  offDisplay = stageBus.onDisplayChange((p) => {
    display.value = { ...p };
  });
  offPrefs = onPrefsChange((p) => {
    showSubtitles.value = p.showSubtitles;
    innerOsEnabled.value = p.innerOs;
    memorySourcesEnabled.value = p.memorySources;
    cameraGesturesEnabled.value = gesturesEnabled(p);
    voiceCapsuleEnabled.value = capsuleEnabled(p);
    if (!p.innerOs) innerOsBus.dismiss();
    if (!p.listenAlong) listenAlongVisual.clear();
  });

  listenAlong.setContextProvider(() => {
    const engine = stageBus.engine ?? stageEngine;
    return {
      enabled: getPrefs().listenAlong,
      speaking: chat.speaking,
      inCall: chat.realtimeCall || Boolean(stageCallNotice.value),
      recording: chat.recording,
      focusing: focus.isFocusing,
      muted: chat.muted,
      reducedMotion: prefersReducedMotion(),
      hasClip: engine ? (clip) => engine.hasClip(clip) : undefined,
    };
  });

  handTracking.setStageBbox(STAGE_SPRITE_BBOX);
  offHandGesture = handTracking.onStageGesture((sample) => {
    if (sample.gesture === 'pet' || sample.gesture === 'poke') {
      stageTapTouch.triggerHit({
        gesture: sample.gesture, zone: sample.gesture === 'pet' ? 'head' : 'cheek',
        x: sample.x, y: sample.y, pointerType: 'hand',
      });
      return;
    }
    // 摄像头手势 2.0：受 prefs.cameraGestures 开关约束（摄像头总开关由 fun.petTouch.enabled 管控）
    if (
      sample.gesture === 'wave' ||
      sample.gesture === 'heart' ||
      sample.gesture === 'palm_stop' ||
      sample.gesture === 'look_point'
    ) {
      if (!cameraGesturesEnabled.value) return;
      if (chat.realtimeCall || chat.recording || stageCallNotice.value) return;
      if (sample.gesture === 'palm_stop') {
        // 手掌向前=停下：打断当前非必要表演，但绝不打断用户正在说话/通话/录音或回复语音
        if (chat.speaking) return;
        idleAmbient.recordInteraction({ interrupt: true });
        innerOsBus.dismiss();
        chat.clearRetoneState();
        if (chat.loner) chat.stopLoner();
        handTouchHandler.trigger(sample);
        void tapFeedback();
        return;
      }
      if (sample.gesture === 'look_point') {
        if (busy.value || focus.isFocusing) return;
        idleAmbient.recordInteraction({ interrupt: true });
        clipTriggers.recordActivity();
        if (sample.ts - lastPoint >= 3200) {
          lastPoint = sample.ts;
          openLookPanel();
        }
        return;
      }
      if (chat.awaitingReply || focus.isFocusing) return;
      stageGestureConfirmScene.value = sample.gesture === 'wave' ? 'R13' : 'R14';
      greetStage(sample.gesture === 'wave' ? 'R03' : 'R04');
      return;
    }
    if (busy.value || chat.realtimeCall || chat.recording || stageCallNotice.value || focus.isFocusing) return;
    idleAmbient.recordInteraction({ interrupt: true });
    clipTriggers.recordActivity();
    handTouchHandler.trigger(sample);
  });
  wakeUpController.attach();
  clipTriggers.attach();
  offStageOwner = stageOwner.attach();
  idleAmbient.attach();
  voicePresence.sync();

  if (!focus.hydrated) {
    focus.hydrate();
  }
  offFocusTransition = onFocusTransition((ev) => {
    idleAmbient.recordInteraction({ interrupt: true });
    focusVisualHandler.handle(ev);
    if (ev.kind === 'focus-start' || ev.kind === 'break-end') {
      showStageReceipt(
        resolveReceipt('R08', {
          skin: skin.effectiveSkin,
          reducedMotion: prefersReducedMotion(),
          speaking: chat.speaking,
          inCall: chat.realtimeCall,
        }),
      );
    } else if (ev.kind === 'stop') {
      stageReceiptRuntime.endClipSession('focus_write_loop');
      showStageReceipt(
        resolveReceipt('R08', {
          skin: skin.effectiveSkin,
          reducedMotion: prefersReducedMotion(),
          speaking: chat.speaking,
          inCall: chat.realtimeCall,
          textOverride: '专注结束',
        }),
      );
    }
  });

  if (caps.value.desktopScreenCapture) {
    void refreshScreenStatus();
    offScreenCaps = onNsgoEvent('system.capabilities', () => {
      void refreshScreenStatus();
    });
  } else if (caps.value.mobileScreenCaptureL1) {
    void refreshMobileLookStatus();
    offScreenCaps = onNsgoEvent('system.capabilities', () => {
      void refreshMobileLookStatus();
    });
  }

  // 预热 RINE 页 chunk：懒加载页首次进入的黑帧就是这一下的下载时间，
  // 在舞台闲着的时候先取回来，点「记录」时零等待
  void import('@/app/views/chat/HistoryView.vue');

  // 会话生命周期在 chat store（App 级）：已登录时确保有会话且离开不断开；
  // 未登录进入访客模式，不建 WS、不调后端，自动播放本地问候语。
  const result = await bootStageSession({
    isLoggedIn: auth.isLoggedIn,
    ensureSession: () => chat.ensureSession(),
    startGuestGreeting: () => {
      void guestRunner.start();
    },
  });
  bootError.value = result.bootError;
  booting.value = result.booting;
  if (result.bootError && !isGuest.value && !chat.hasVisibleAssistant) {
    void chat.hydrateLocalSessionLog();
  }
  if (dialogFocusSeq.value > 0) {
    void focusStageInput();
    clipTriggers.triggerTurnSide({ queueIfNotReady: true });
  }
});

onBeforeUnmount(() => {
  void chat.cancelRecording();
  if (reminderHideTimer !== null) {
    clearTimeout(reminderHideTimer);
    reminderHideTimer = null;
  }
  skinSaving.value = null;
  window.removeEventListener('blur', cancelStageInput);
  document.removeEventListener('visibilitychange', onStageVisibility);
  cancelStageInput();
  clearStageReceipt();
  stageReceiptRuntime.reset();
  stageTapTouch.dispose();
  guestRunner.stop();
  offHandGesture?.();
  offHandGesture = null;
  handTouchHandler.dispose();
  wakeUpController.dispose();
  clipTriggers.dispose();
  idleAmbient.dispose();
  offStageOwner?.();
  voicePresence.dispose();
  closeStageContextMenu();
  if (typeof window !== 'undefined') {
    window.removeEventListener('keydown', onStageContextMenuKeydown);
    window.removeEventListener('pointerdown', onStageContextMenuOutside, true);
  }
  offFocusTransition?.();
  offFocusTransition = null;
  focusVisualHandler.dispose();
  offScreenCaps?.();
  offScreenCaps = null;
  screenWatchSession.dispose();
  screenPlayVisual.dispose();
  resetScreenLookContext();
  listenAlong.setContextProvider(null);
  listenAlongVisual.dispose();
  offFocusBack?.();
  offFocusBack = null;
  if (typeof window !== 'undefined') {
    window.removeEventListener('keydown', onFocusPanelKeydown);
    window.removeEventListener('pointerdown', onFocusOutsidePointerDown, true);
  }
  focusPanelOpen.value = false;
  alive = false;
  closeLookPanel();
  if (rippleTimer !== null) {
    clearTimeout(rippleTimer);
    rippleTimer = null;
  }
  closeGuestLogin();
  offSkinBack?.();
  offSkinBack = null;
  skinPickerOpen.value = false;
  offDisplay?.();
  offPrefs?.();
  offFocusRepair?.();
  offFocusRepair = null;
  offDropped?.();
  offEngineClip?.();
  offEngineClip = null;
  topInsetRo?.disconnect();
  topInsetRo = null;
  if (typeof window !== 'undefined') {
    window.removeEventListener('resize', syncStageTopInset);
  }
  if (typeof document !== 'undefined') {
    document.removeEventListener('fullscreenchange', syncStageTopInset);
  }
  stageEngine = null;
  gazeController.dispose();
});

function send() {
  if (isGuest.value) {
    promptLogin();
    return;
  }
  const t = draft.value.trim();
  if (!t || !chat.isConnected) return;
  clearStageReminderNotice();
  if (afterglow.value.active) callAfterglow.resume();
  if (chat.speaking || chat.awaitingReply) chat.abort();
  chat.sendText(t);
  // A2 承诺/完成本地提议（不修改 chat.messages、不调模型、不自动入本）
  stagePromiseProposal.value = null;
  stageCompletionProposal.value = null;
  if (contactProfile()) {
    stagePromiseProposal.value = detectPromiseCandidates(t)[0] ?? null;
    if (!stagePromiseProposal.value) {
      stageCompletionProposal.value = detectCompletion(t, promiseBook.items.value)[0] ?? null;
    }
  }
  draft.value = '';
  idleAmbient.recordInteraction({ interrupt: true });
  clipTriggers.recordActivity();
  stageEngine?.resetIdleTimer();
}

// ---------------------------------------------------------------- 多行输入框

/** 多行输入框单行高（与 .stage__field 的 min-height 一致） */
const FIELD_MIN_HEIGHT = 40;
/** 自动增高的封顶：约 4 行，再长就在框内滚动，别把字幕条和立绘挤没 */
const FIELD_MAX_HEIGHT = 120;

/**
 * 自动增高。`field-sizing: content` 只在较新 Chromium 上生效，
 * 老 webview 靠这里量一遍 scrollHeight 再写死高度。
 */
function autoGrowField(el: HTMLTextAreaElement) {
  el.style.height = 'auto';
  // offsetHeight - clientHeight = 上下边框：box-sizing 可能是 content-box（老 webview 默认），
  // 不补上的话 min-height 会把边框再叠在外面，40px 封不住
  const border = el.offsetHeight - el.clientHeight;
  const content = el.scrollHeight + border;
  el.style.height = `${Math.min(Math.max(content, FIELD_MIN_HEIGHT), FIELD_MAX_HEIGHT)}px`;
  el.style.overflowY = content > FIELD_MAX_HEIGHT ? 'auto' : 'hidden';
}

/**
 * 由模板上的 @input 同步触发：输入事件先于 v-model 回写，先量高度不闪；
 * draft 被程序清空（发送后）时由下面的 watch 在 DOM 更新后再收回单行高。
 */
function autoGrow(e: Event) {
  autoGrowField(e.target as HTMLTextAreaElement);
  idleAmbient.recordInteraction({ interrupt: true });
  idleAmbient.nudgeDialogueGaze('typing');
}

/** P1-1：左键点输入框时显式聚焦（WebKitGTK 默认聚焦路径会被 GTK IME 吞掉）。 */
function onFieldPointerDown(e: Event) {
  const mouse = e as MouseEvent;
  if (typeof mouse.button === 'number' && mouse.button !== 0) return;
  idleAmbient.recordInteraction({ interrupt: true });
  if (shouldRepairFieldFocus(e)) focusTextField(e.currentTarget);
}

/**
 * 输入条按下：事件目标不是输入框本身时（点在上沿/圆角/条带内边距，WebKitGTK
 * 会报成容器或图标以外的元素），按指针位置解析最内层输入框并聚焦，免得
 * 「只有里面能点、边框点不中」。右键、点在按钮/访客栅栏上都不处理。
 */
function onInputStripPointerDown(e: PointerEvent) {
  if (!shouldRepairFieldFocus(e)) return;
  const mouse = e;
  const target = e.target as HTMLElement | null;
  if (target && target.closest && target.closest('button, input, textarea')) {
    // 按钮自身会聚焦/处理；textarea 已由 onFieldPointerDown 聚焦
    return;
  }
  const hit = resolveClickTarget(target, mouse.clientX, mouse.clientY);
  if (hit && hit.tagName === 'TEXTAREA') {
    focusTextField(hit);
  } else if (fieldEl.value) {
    focusTextField(fieldEl.value);
  }
}

watch(draft, async () => {
  await nextTick();
  if (fieldEl.value) autoGrowField(fieldEl.value);
});

/**
 * 回车发送、Shift+Enter 换行。输入法组字中的回车是「选字确认」，必须放行给输入法，
 * 否则打拼音按回车选词就把半截草稿发出去了。
 */
/**
 * 红条上的运行期错误（omni 上游错误带 message/param、provider 占位符等）
 * 同时用 toast 再提示一次：舞台红条在字幕/立绘下常被忽略，toast 短暂出现
 * 更容易被看到。同一段错误内容只弹一次，直到错误清掉。
 */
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

function onFieldEnter(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229) return;
  e.preventDefault();
  send();
}

// ---------------------------------------------------------------- 语音手势

/** 「聆听」按钮：只有点这个按钮才会开/关录音。点立绘不再触发聆听。 */
let listenToggling = false;

async function toggleListen() {
  if (isGuest.value) {
    promptLogin();
    return;
  }
  if (!voiceInputSupported.value) {
    toast('当前为纯文本模型，可直接打字或在「连接与模型」中配置语音转写', 'info', 4000);
    return;
  }
  if (listenToggling) {
    // A second tap can cancel even while waiting for microphone permission.
    await chat.cancelRecording();
    return;
  }
  listenToggling = true;
  try {
    idleAmbient.recordInteraction({ interrupt: true });
    clipTriggers.recordActivity();
    stageEngine?.resetIdleTimer();
    if (chat.recording) await chat.stopRecording();
    else await chat.startRecording();
  } finally {
    listenToggling = false;
  }
}

const listenLabel = computed(() => {
  if (isGuest.value) return '点我开始聆听';
  if (!voiceInputSupported.value) return '纯文本模型（点击切换）';
  if (chat.recording) return '正在聆听… 再点结束';
  if (!chat.isConnected) return '连接后点聆听说话';
  if (!mediaInputsAvailable()) return '点聆听说话（需 HTTPS）';
  return '点我开始聆听';
});

const listenTitle = computed(() =>
  chat.recording ? '正在聆听，再次点击结束' : mediaTitle('点我开始聆听'),
);

const listenAriaLabel = computed(() => {
  if (chat.recording) return '正在聆听，再次点击结束说话';
  return mediaTitle('点我开始聆听');
});

function handleTapAggregate(summary: TouchAggregationSummary) {
  if (document.hidden || busy.value || chat.recording || chat.realtimeCall ||
      stageCallNotice.value || focus.isFocusing || singing.value) return;
  idleAmbient.recordInteraction({ interrupt: true });
  clipTriggers.recordActivity();
  handTouchHandler.summarize(summary);
  void confirmFeedback();
  tryTriggerInnerOs(summary.gesture);
}

// 全端立绘轻点热区（<250ms、位移 <10px：头部摸摸头 / 脸颊肩部戳一下）与 600ms 长按独处互斥，
// 并接入 1.5s 静默汇总 + 20s 分区冷却防止连点刷屏。
const stageTapTouch = createStageTapTouchController({
  getRect: () => rootEl.value?.getBoundingClientRect(),
  isTapEnabled: () => display.value.tapTouch !== false,
  // 移动端立绘需要连续轻点两次才触发摸摸头/戳一下，防误触；桌面保持单击。
  requireMultiTap: () => caps.value.isMobile,
  enableTouchAggregation: true,
  onHotzoneAggregate: handleTapAggregate,
  onSuppressedPoke: () => handTouchHandler.countPoke(),
  onSuppressedTap: (ev) => {
    // 冷却内只更新单槽回执文字与图标，绝不重播片段或排队
    emitTouchReceipt(ev.gesture);
  },
  isBlocked: () =>
    Boolean(
      stageContextMenu.value ||
      Boolean(stageCallNotice.value) || chat.recording || chat.capturePending || chat.realtimeCall ||
      busy.value || singing.value || focus.isFocusing ||
      skinPickerOpen.value ||
      eggGallery.open.value ||
      guestLoginOpen.value ||
      focusPanelOpen.value ||
      lookPanelOpen.value,
    ),
  onHotzoneHit: (hit) => {
    idleAmbient.recordInteraction({ interrupt: true });
    clipTriggers.recordActivity();
    if (!runManualReceipt(hit.gesture === 'pet' ? 'R01' : 'R02')) return;
    const res = handTouchHandler.trigger({ gesture: hit.gesture, x: hit.x, y: hit.y });
    if (res) {
      if (res.clipId === 'angry_react' || res.clipId === 'arms_crossed') {
        void confirmFeedback();
      } else {
        void tapFeedback();
      }
      tryTriggerInnerOs(hit.gesture);
    }
  },
  onLongPress: () => {
    if (isGuest.value) promptLogin();
    else chat.toggleLoner();
  },
});

watch([subjectGeneration, () => chat.sessionId], () => {
  closeLookPanel();
  stagePromiseProposal.value = null;
  stageCompletionProposal.value = null;
  draft.value = '';
}, { flush: 'sync' });
watch(subjectGeneration, () => {
  ++actionSeq;
  stageTapTouch.reset();
  handTouchHandler.dispose();
  clearStageReceipt();
  stageReceiptRuntime.reset();
});
watch(() => display.value.tapTouch, enabled => {
  if (!enabled) stageTapTouch.reset();
});

function startLonerPress(e: PointerEvent) {
  if (e.button !== 0) return;
  idleAmbient.recordInteraction({ interrupt: true });
  stageTapTouch.onPointerDown(e);
}

function moveLonerPress(e: PointerEvent) {
  stageTapTouch.onPointerMove(e);
}

function cancelLonerPress(e?: PointerEvent) {
  if (e && e.type === 'pointerup') {
    stageTapTouch.onPointerUp(e);
    return;
  }
  stageTapTouch.cancel(e);
}
</script>

<template>
  <div
    ref="rootEl"
    class="stage"
    @paste="onStagePaste"
    @dragover.prevent
    @drop.prevent="onStageDrop"
    @pointermove="onStagePointerMove"
    @pointerleave="onStagePointerLeave"
  >
    <!-- 立绘层：PixiJS 分层 rig。level 是 TTS 音量包络，emotion 由服务端 llm 消息下发 -->
    <div class="stage__scene">
      <!-- 层序即绘制序：网格是场景背景，必须垫在立绘**下面**——
           曾经排在画布之后，加上组件自带的黑底，把她整个盖成黑墙 -->
      <AmBackdrop variant="grid" />
      <!-- 人物底边贴屏底，topInset 为顶部 HUD 留安全区，bottomInset 只保护脸部：
           字幕条和输入区约 114px，左侧抽屉不占底部空间 -->
      <StageCanvas
        :level="chat.speaking ? chat.level : 0"
        :emotion="chat.emotion"
        :emotion-seq="chat.emotionSeq"
        :place="scene.place"
        :time="scene.time"
        :auto-blink="display.autoBlink"
        :breathing="display.breathing"
        :lip-sync="display.lipSync"
        :top-inset="stageTopInset"
        :bottom-inset="114"
        :enable-window-transitions="true"
        @ready="onEngineReady"
        @error="onStageLoadError"
        @scene-result="onSceneResult"
      />
      <!-- Alpha8 I 组书桌道具静物叠层：仅书桌且有效状态无冲突时显示，pointer-events: none -->
      <Alpha8DeskProps
        :place="scene.place"
        :time="skin.effectiveSkin === 'christmas' ? 'night' : scene.time"
        :transitioning="Boolean(pendingScene)"
        :focus-active="focus.isFocusing"
        :work-hint-active="lookPanelOpen"
        :has-conflict="Boolean(chat.realtimeCall || stageCallNotice || focusPanelOpen || skinPickerOpen)"
      />
      <SingingOverlay :active="singing" :level="chat.speaking ? chat.level : 0" :reduced-motion="reducedMotion" />
      <div class="stage__veil" aria-hidden="true" />
      <div
        v-if="skin.effectiveSkin === 'christmas' && !reducedMotion"
        class="stage__snow"
        aria-hidden="true"
        data-testid="stage-christmas-snow"
      >
        <i
          v-for="flake in CHRISTMAS_SNOWFLAKES"
          :key="flake.id"
          class="stage__snowflake"
          :style="{
            left: flake.left,
            width: flake.size,
            height: flake.size,
            animationDuration: flake.duration,
            animationDelay: flake.delay,
            '--snow-drift': flake.drift,
            '--snow-opacity': flake.opacity,
          }"
        />
      </div>
    </div>

    <!-- E2 摄像头摸立绘：舞台上层的柔光指尖光点与轻微拖尾（完全透传指针） -->
    <div
      v-if="showHandCursor || petTouchRipple"
      class="stage__hand-layer"
      aria-hidden="true"
      data-testid="stage-hand-layer"
    >
      <div v-if="showHandCursor" class="stage__hand-cursor">
        <span
          v-for="(pt, idx) in handTracking.trail.value"
          :key="pt.id"
          class="stage__hand-trail"
          :style="{
            left: `${pt.x * 100}%`,
            top: `${pt.y * 100}%`,
            '--trail-scale': `${Math.max(0.35, 0.85 - idx * 0.16)}`,
            '--trail-opacity': `${Math.max(0.06, 0.34 - idx * 0.08)}`,
          }"
        />
        <span
          class="stage__hand-dot"
          :class="{
            'stage__hand-dot--inside': handTracking.cursor.value.inside,
            'stage__hand-dot--pinching': handTracking.cursor.value.pinching,
          }"
          :style="{
            left: `${handTracking.cursor.value.x * 100}%`,
            top: `${handTracking.cursor.value.y * 100}%`,
          }"
          data-testid="stage-hand-dot"
        />
      </div>
      <span
        v-if="petTouchRipple"
        :key="petTouchRipple.id"
        class="stage__hand-ripple"
        :class="`stage__hand-ripple--${petTouchRipple.gesture}`"
        :style="{
          left: `${petTouchRipple.x * 100}%`,
          top: `${petTouchRipple.y * 100}%`,
        }"
      />
    </div>

    <AmStatusBar />

    <!-- 顶部 HUD -->
    <div ref="hudEl" class="stage__hud">
      <span class="stage__hud-left">
        <span class="stage__connection"><AmStatusDot :tone="stateTone" />{{ stateLabel }}</span>
        <span v-if="activityLabel" class="stage__activity">{{ activityLabel }}</span>
        <span v-if="chat.loner" class="stage__loner">独处中</span>
        <button
          v-if="caps.cameraHandTracking && handTracking.enabled.value && handCamIndicatorText"
          type="button"
          class="stage__cam-pill"
          :class="{
            'stage__cam-pill--active': handTracking.status.value === 'active',
            'stage__cam-pill--warn': handTracking.status.value === 'denied' || handTracking.status.value === 'unavailable' || handTracking.status.value === 'error',
          }"
          :title="handCamIndicatorTitle"
          data-testid="stage-cam-indicator"
          @click="router.push({ name: 'system' })"
        >
          <span class="stage__cam-dot" aria-hidden="true" />
          <Camera :size="11" aria-hidden="true" />
          <span>{{ handCamIndicatorText }}</span>
        </button>
        <Alpha8StateBadge
          v-if="stageGestureAlpha8State"
          :state="stageGestureAlpha8State"
          :icon-size="16"
        />
        <button
          v-if="caps.localProviders"
          type="button"
          class="stage__provider-pill"
          title="切换模型与连接方案"
          @click="router.push({ name: 'providers' })"
        >
          <Cpu :size="11" aria-hidden="true" />
          <span>{{ activeBackendState.profileName }}</span>
        </button>
        <span v-else-if="deviceLabel" class="stage__mac">{{ deviceLabel }}</span>
      </span>
      <span class="stage__hud-right">
        <button
          type="button"
          class="stage__history-trigger"
          title="文本消息（RINE）"
          aria-label="文本消息"
          @click="isGuest ? promptLogin() : router.push({ name: 'history' })"
        >
          <span class="stage__history-pill">
            <MessageSquare :size="14" aria-hidden="true" />
            文本消息
          </span>
        </button>
        <span
          class="stage__hud-call"
          :class="{ 'stage__hud-call--guest': isGuest }"
          :tabindex="mediaDisabled ? 0 : undefined"
          :aria-describedby="mediaDisabled ? 'stage-call-tip' : undefined"
          @click="isGuest && promptLogin()"
          @keydown.enter.prevent="isGuest && promptLogin()"
          @keydown.space.prevent="isGuest && promptLogin()"
        >
          <button
            class="stage__call-trigger"
            :title="mediaTitle('实时通话')"
            :aria-label="mediaTitle('实时通话')"
            :aria-describedby="mediaDisabled ? 'stage-call-tip' : undefined"
            :disabled="mediaDisabled"
            @click.capture="requestOutgoingCall()"
            @click="router.push({ name: 'voice' })"
          >
            <span class="stage__call-pill">
              <Phone :size="15" aria-hidden="true" />
              实时通话
            </span>
          </button>
          <span v-if="mediaDisabled" id="stage-call-tip" class="stage__call-tip" role="tooltip">
            {{ !voiceInputSupported ? '纯文本模型不支持实时通话' : (mediaInputsAvailable() ? '连接后可用' : '需要 HTTPS 或 localhost') }}
          </span>
        </span>
      </span>
    </div>

    <!-- E3 专注陪伴胶囊 + E5 看屏陪玩操作区 + 低调场景快切钮：位于顶部 HUD 下方，不挡立绘与输入框 -->
    <div ref="focusDockEl" class="stage__focus-dock" data-testid="stage-focus-dock">
      <div class="stage__dock-row">
        <div class="stage__dock-left">
          <button
            type="button"
            class="stage__scene-pill"
            :title="sceneToggleTitle"
            :aria-label="sceneToggleTitle"
            :data-place="scene.place"
            data-testid="stage-scene-toggle"
            @click="toggleStageScenePlace"
          >
            <component :is="scene.place === 'desk' ? LampDesk : Armchair" :size="12" aria-hidden="true" />
            <span>{{ sceneToggleLabel }}</span>
          </button>

          <!-- 触屏使用独立按钮，避免长按互动菜单截断 600ms 独处。 -->
          <span v-if="!caps.petRightClickMenu" class="stage__greet-actions">
            <button type="button" class="stage__scene-pill" @click="greetStage('R03')">招招手</button>
            <button type="button" class="stage__scene-pill" @click="greetStage('R04')">比个心</button>
          </span>

          <button
            type="button"
            class="stage__scene-pill"
            :class="{ 'stage__scene-pill--active': lookPanelOpen }"
            v-if="caps.desktopScreenCapture && !isGuest"
            title="看这个（仅在本机读取前台应用状态）"
            aria-label="看这个"
            :aria-expanded="lookPanelOpen"
            data-testid="stage-look-this-btn"
            @click="openLookPanel()"
          >
            <ScanEye :size="12" aria-hidden="true" />
            <span>看这个</span>
          </button>

        </div>

        <div class="stage__dock-right">
        <!-- M2 L1 移动端「看看这条」按需单帧入口（仅 Android 原生宿主展示，不影响桌面 E5 胶囊） -->
        <button
          v-if="caps.mobileScreenCaptureL1"
          type="button"
          class="stage__scene-pill"
          :class="{ 'stage__scene-pill--active': mobileLookBusy }"
          :title="mobileLookTitle"
          aria-label="看看这条"
          data-testid="stage-mobile-look-btn"
          :disabled="mobileLookBusy"
          @click="triggerAndroidStageLookOnce"
        >
          <Monitor :size="12" aria-hidden="true" />
          <span>{{ mobileLookBusy ? '看屏中…' : '看看这条' }}</span>
        </button>

        <!-- E5 看屏陪玩胶囊（仅桌面端展示，移动端不渲染灰钮）：「看看我在干嘛」+「陪我看一会儿」 -->
        <div
          v-if="caps.desktopScreenCapture"
          class="stage__screen-pill"
          :class="{
            'stage__screen-pill--ready': screenPlayGate.kind === 'ready' && !screenWatchState.active,
            'stage__screen-pill--off': screenPlayGate.kind === 'disabled',
            'stage__screen-pill--unsupported': screenPlayGate.kind === 'unsupported',
            'stage__screen-pill--active': screenLookPhase !== 'idle' || screenWatchState.active,
          }"
          data-testid="stage-screen-pill"
          :data-gate="screenPlayGate.kind"
        >
          <span
            class="stage__screen-wrap"
            :class="{ 'stage__screen-wrap--disabled': screenPlayGate.kind === 'unsupported' }"
            :title="screenLookTitle"
            @click="onScreenUnsupportedClick"
          >
            <button
              type="button"
              class="stage__screen-main"
              :disabled="screenLookButtonDisabled"
              :title="screenLookTitle"
              :aria-label="screenLookAriaLabel"
              :aria-busy="screenLookPhase === 'capturing' || undefined"
              data-testid="screen-look-btn"
              @click.stop="triggerLookAtScreen"
            >
              <Loader2
                v-if="screenLookPhase === 'capturing'"
                :size="13"
                class="stage__screen-spin"
                aria-hidden="true"
              />
              <EyeOff
                v-else-if="screenPlayGate.kind === 'unsupported' || screenPlayGate.kind === 'disabled'"
                :size="13"
                aria-hidden="true"
              />
              <Eye v-else :size="13" aria-hidden="true" />
              <span class="stage__screen-label">
                {{ screenLookPhase === 'capturing' ? '正在看你的屏幕…' : '看看我在干嘛' }}
              </span>
            </button>
          </span>
          <span
            v-if="!screenWatchState.active"
            class="stage__screen-wrap stage__screen-wrap--sub"
            :class="{ 'stage__screen-wrap--disabled': screenPlayGate.kind === 'unsupported' }"
            :title="screenWatchTitle"
            @click="onScreenUnsupportedClick"
          >
            <button
              type="button"
              class="stage__screen-watch-btn"
              :disabled="screenWatchButtonDisabled"
              :title="screenWatchTitle"
              aria-label="陪我看一会儿（2 分钟看屏陪玩）"
              data-testid="screen-watch-btn"
              @click.stop="startScreenWatchSession"
            >
              <span class="stage__screen-watch-full">陪我看一会儿</span>
              <span class="stage__screen-watch-short" aria-hidden="true">陪看</span>
            </button>
          </span>
        </div>

        <div
          class="stage__focus-pill"
          :class="{
            'stage__focus-pill--idle': focus.phase === 'idle',
            'stage__focus-pill--focus': focus.phase === 'focus' && !focus.paused,
            'stage__focus-pill--paused': focus.paused,
            'stage__focus-pill--break': focus.phase === 'break' && !focus.paused,
          }"
          data-testid="stage-focus-pill"
          :data-phase="focus.status"
        >
        <div v-if="focus.phase === 'idle'" class="stage__focus-row">
          <button
            type="button"
            class="stage__focus-main"
            :title="`开始 ${focus.focusMinutes} 分钟专注陪伴（自动开启不打扰）`"
            aria-label="开始专注"
            data-testid="focus-start-btn"
            @click="startFocus"
          >
            <img
              src="/stickers/focus/focus-badge.png"
              alt=""
              class="stage__focus-sticker"
              aria-hidden="true"
            />
            <span class="stage__focus-status">专注</span>
            <span class="stage__focus-time num" data-testid="focus-timer">{{ focus.formattedRemaining }}</span>
          </button>
          <button
            type="button"
            class="stage__focus-btn stage__focus-btn--chevron"
            :class="{ 'stage__focus-btn--open': focusPanelOpen }"
            title="查看今日专注统计与时长预设"
            aria-label="展开专注面板"
            :aria-expanded="focusPanelOpen"
            data-testid="focus-panel-toggle"
            @click="toggleFocusPanel"
          >
            <ChevronDown :size="13" aria-hidden="true" />
          </button>
        </div>

        <div v-else class="stage__focus-row">
          <button
            type="button"
            class="stage__focus-main"
            :title="focus.isFocusing ? '专注免打扰中：暂不冒泡与来电（点击查看统计）' : '点击查看专注统计与设置'"
            :aria-expanded="focusPanelOpen"
            data-testid="focus-panel-toggle"
            @click="toggleFocusPanel"
          >
            <span class="stage__focus-dot" aria-hidden="true" />
            <img
              :src="focusStickerSrc"
              alt=""
              class="stage__focus-sticker"
              aria-hidden="true"
            />
            <span class="stage__focus-status" data-testid="focus-status-label">{{ focus.statusLabel }}</span>
            <span class="stage__focus-time num" data-testid="focus-timer">{{ focus.formattedRemaining }}</span>
          </button>

          <div class="stage__focus-acts">
            <button
              v-if="!focus.paused"
              type="button"
              class="stage__focus-btn"
              title="暂停计时"
              aria-label="暂停专注"
              data-testid="focus-pause-btn"
              @click="pauseFocus"
            >
              <Pause :size="12" aria-hidden="true" />
              <span class="stage__focus-btn-label">暂停</span>
            </button>
            <button
              v-else
              type="button"
              class="stage__focus-btn stage__focus-btn--accent"
              title="继续计时"
              aria-label="继续专注"
              data-testid="focus-resume-btn"
              @click="resumeFocus"
            >
              <Play :size="12" aria-hidden="true" />
              <span class="stage__focus-btn-label">继续</span>
            </button>
            <button
              v-if="focus.isBreak"
              type="button"
              class="stage__focus-btn stage__focus-btn--accent"
              title="跳过休息，立即开始下一轮专注"
              aria-label="跳过休息"
              data-testid="focus-skip-btn"
              @click="skipFocusBreak"
            >
              <SkipForward :size="12" aria-hidden="true" />
              <span class="stage__focus-btn-label">跳过</span>
            </button>
            <button
              type="button"
              class="stage__focus-btn stage__focus-btn--stop"
              title="结束专注并结算今日时长"
              aria-label="结束专注"
              data-testid="focus-stop-btn"
              @click="stopFocus"
            >
              <Square :size="10" aria-hidden="true" />
              <span class="stage__focus-btn-label">结束</span>
            </button>
          </div>

          <span
            class="stage__focus-bar"
            :style="{ transform: `scaleX(${focus.progress})` }"
            aria-hidden="true"
          />
        </div>
      </div>
        </div>
      </div>

      <!-- E5 看屏状态浮层条（仅桌面端）：单次看屏中 / 2 分钟陪看倒计时与停止按钮 -->
      <Transition name="focus-pop">
        <div
          v-if="caps.desktopScreenCapture && (screenWatchState.active || screenLookPhase !== 'idle')"
          class="stage__screen-banner"
          :class="{
            'stage__screen-banner--watch': screenWatchState.active,
            'stage__screen-banner--loading': !screenWatchState.active && screenLookPhase !== 'idle',
          }"
          role="status"
          aria-live="polite"
          :title="SCREEN_PLAY_PRIVACY_NOTE"
          data-testid="stage-screen-banner"
        >
          <span class="stage__screen-banner-dot" aria-hidden="true" />
          <Alpha8StateBadge
            v-if="stageScreenAlpha8State"
            :state="stageScreenAlpha8State"
            :icon-size="16"
          />
          <Search :size="12" class="stage__screen-banner-icon" aria-hidden="true" />
          <span
            v-if="screenWatchState.active"
            class="stage__screen-banner-text"
            data-testid="screen-watch-label"
          >
            正在看你的屏幕…
          </span>
          <span
            v-if="screenWatchState.active"
            class="stage__screen-banner-time num"
            data-testid="screen-watch-timer"
          >
            {{ screenWatchCountdown }}
          </span>
          <span
            v-if="screenWatchState.active && screenWatchState.framesSent > 0"
            class="stage__screen-banner-frames num"
            data-testid="screen-watch-frames"
          >
            {{ screenWatchState.framesSent }}/{{ screenWatchState.maxFrames }}
          </span>
          <button
            v-if="screenWatchState.active"
            type="button"
            class="stage__screen-stop-btn"
            title="立即停止看屏陪玩"
            aria-label="停止看屏"
            data-testid="screen-watch-stop-btn"
            @click="stopScreenWatchSession"
          >
            <Square :size="9" aria-hidden="true" />
            <span>停止</span>
          </button>
          <span
            v-if="screenWatchState.active"
            class="stage__screen-banner-bar"
            :style="{ transform: `scaleX(${screenWatchProgress})` }"
            aria-hidden="true"
          />
          <span
            v-else
            class="stage__screen-banner-text"
            data-testid="screen-look-status"
          >
            {{
              screenLookPhase === 'capturing'
                ? '正在看你的屏幕…'
                : '已看到你的屏幕，红莉栖正在思考…'
            }}
          </span>
        </div>
      </Transition>

      <Transition name="focus-pop">
        <div
          v-if="focusPanelOpen"
          class="stage__focus-panel"
          role="dialog"
          aria-label="专注陪伴面板"
          data-testid="stage-focus-panel"
        >
          <div class="stage__focus-banner">
            <img
              src="/stickers/focus/lofi-window.png"
              alt=""
              class="stage__focus-banner-img"
              aria-hidden="true"
            />
            <div class="stage__focus-banner-scrim" aria-hidden="true" />
            <div class="stage__focus-banner-head">
              <span class="stage__focus-banner-badge">
                {{ focus.isBreak ? '休息时光' : (focus.isFocusing ? '免打扰专注中' : '专注陪伴') }}
              </span>
              <button
                type="button"
                class="stage__focus-close"
                aria-label="关闭专注面板"
                data-testid="focus-panel-close"
                @click="focusPanelOpen = false"
              >
                <X :size="13" aria-hidden="true" />
              </button>
            </div>
          </div>

          <div class="stage__focus-body">
            <div class="stage__focus-stats" data-testid="focus-stats">
              <div class="stage__focus-stat">
                <span class="stage__focus-stat-label">今日专注</span>
                <strong class="stage__focus-stat-val num">{{ focusTodayLabel }}</strong>
              </div>
              <div class="stage__focus-stat">
                <span class="stage__focus-stat-label">完成轮次</span>
                <strong class="stage__focus-stat-val num">{{ focus.sessions }} 轮</strong>
              </div>
            </div>

            <div class="stage__focus-presets" role="group" aria-label="专注与休息时长预设">
              <button
                v-for="preset in FOCUS_PRESETS"
                :key="preset.id"
                type="button"
                class="stage__focus-preset num"
                :class="{
                  'stage__focus-preset--active':
                    focus.focusMinutes === preset.focusMinutes &&
                    focus.breakMinutes === preset.breakMinutes,
                }"
                @click="selectFocusPreset(preset.focusMinutes, preset.breakMinutes)"
              >
                {{ preset.label }} 分
              </button>
            </div>

            <p class="stage__focus-hint">
              {{
                focus.isFocusing
                  ? '不打扰已开启：她会安静陪你，暂不冒泡也不主动来电。放点 Lo-Fi 更配哦。'
                  : focus.isBreak
                    ? '休息时间可以自由聊两句，结束休息后会自动进入下一轮专注。'
                    : `${focus.focusMinutes} 分钟专注 + ${focus.breakMinutes} 分钟休息。专注中自动开启不打扰，放点 Lo-Fi 更配哦。`
              }}
            </p>

            <div class="stage__focus-panel-acts">
              <button
                v-if="focus.phase === 'idle'"
                type="button"
                class="stage__focus-cta"
                @click="startFocus"
              >
                开始 {{ focus.focusMinutes }} 分钟专注
              </button>
              <button
                v-if="focus.phase !== 'idle'"
                type="button"
                class="stage__focus-cta"
                @click="focus.paused ? resumeFocus() : pauseFocus()"
              >
                {{ focus.paused ? '继续计时' : '暂停计时' }}
              </button>
              <button
                v-if="focus.isBreak"
                type="button"
                class="stage__focus-sec"
                @click="skipFocusBreak"
              >
                跳过休息
              </button>
              <button
                v-if="focus.phase !== 'idle'"
                type="button"
                class="stage__focus-sec stage__focus-sec--danger"
                @click="stopFocus"
              >
                结束
              </button>
            </div>
          </div>
        </div>
      </Transition>
    </div>

    <DailyCard v-if="!isGuest && !stageCallNotice && !chat.realtimeCall && !focusPanelOpen"
      @start="continueDaily"
      @open-memory-book="router.push({ name: 'memory-book' })" />
    <!-- 右侧边换装入口与 S;G 彩蛋图鉴入口：贴屏幕右边中段，不遮挡立绘与输入框 -->
    <button
      ref="skinTriggerEl"
      type="button"
      class="stage__skin-trigger"
      title="换装"
      aria-label="换装"
      aria-haspopup="dialog"
      :aria-expanded="skinPickerOpen"
      @click="isGuest ? promptLogin() : openSkinPicker()"
    >
      <span
        class="stage__skin-btn"
        :class="{ 'stage__skin-btn--active': skinPickerOpen }"
      >
        <Shirt :size="15" aria-hidden="true" />
      </span>
    </button>

    <button
      type="button"
      class="stage__egg-trigger"
      :title="`S;G 彩蛋图鉴（已解锁 ${eggGallery.unlockedCount.value}/${eggGallery.totalCount.value}）`"
      :aria-label="`S;G 彩蛋图鉴，已解锁 ${eggGallery.unlockedCount.value}/${eggGallery.totalCount.value}`"
      aria-haspopup="dialog"
      :aria-expanded="eggGallery.open.value"
      data-testid="stage-egg-trigger"
      @click="eggGallery.openGallery()"
    >
      <span
        class="stage__skin-btn stage__egg-btn"
        :class="{ 'stage__skin-btn--active': eggGallery.open.value }"
      >
        <BookMarked :size="14" aria-hidden="true" />
        <span class="stage__egg-count num">{{ eggGallery.unlockedCount.value }}</span>
      </span>
    </button>

    <button
      type="button"
      class="stage__egg-trigger stage__quiz-trigger"
      title="离线小游戏 · 猜梗"
      aria-label="小游戏 · 猜梗"
      data-testid="stage-quiz-trigger"
      @click="isGuest ? promptLogin() : router.push({ name: 'quiz' })"
    >
      <span class="stage__skin-btn"><Gamepad2 :size="15" aria-hidden="true" />猜梗</span>
    </button>

    <button
      type="button"
      class="stage__egg-trigger stage__letter-trigger"
      title="她的信 / 留言条与共同回忆"
      aria-label="留言条"
      data-testid="stage-letter-trigger"
      @click="isGuest ? promptLogin() : router.push({ name: 'memory-book' })"
    >
      <span class="stage__skin-btn"><Mail :size="14" aria-hidden="true" />留言</span>
    </button>

    <div
      class="stage__spacer"
      :tabindex="caps.petRightClickMenu ? 0 : undefined"
      role="group"
      aria-label="立绘互动"
      :aria-haspopup="caps.petRightClickMenu ? 'menu' : undefined"
      :aria-expanded="caps.petRightClickMenu ? !!stageContextMenu : undefined"
      @keydown="openKeyboardMenu"
      @pointerdown="startLonerPress"
      @pointermove="moveLonerPress"
      @pointerup="cancelLonerPress"
      @pointercancel="cancelLonerPress"
      @pointerleave="cancelLonerPress"
      @lostpointercapture="cancelLonerPress"
      @contextmenu.prevent="openStageContextMenu"
    >
      <!-- 「聆听」按钮：点击开始/结束聆听，是唯一触发录音的入口；点立绘不听 -->
      <button
        type="button"
        class="stage__listen-trigger"
        :title="listenTitle"
        :aria-label="listenAriaLabel"
        :aria-pressed="chat.recording"
        :aria-disabled="(!isGuest && !chat.recording && mediaDisabled) || undefined"
        @pointerdown.stop
        @pointerup.stop
        @pointercancel.stop
        @click.stop="toggleListen"
      >
        <span
          class="stage__listen-pill"
          :class="{
            'stage__listen-pill--recording': chat.recording,
            'stage__listen-pill--muted': !isGuest && !chat.recording && mediaDisabled,
          }"
          :style="chat.recording ? { '--listen-level': Math.min(1, chat.level) } : undefined"
        >
          <span v-if="chat.recording" class="stage__listen-dot" aria-hidden="true" />
          <component :is="!voiceInputSupported ? MicOff : (chat.recording ? Square : Mic)" :size="chat.recording ? 12 : 14" aria-hidden="true" />
          <span>{{ listenLabel }}</span>
        </span>
      </button>
    </div>

    <p v-if="bootError" class="stage__boot-error">{{ bootError }}</p>
    <!-- 加载态的主体是拨号音（chat.ensureSession 里播），文字只是无声环境的兜底；已连接或已有字幕时不闪空 -->
    <p v-else-if="showBooting" class="stage__booting">正在接通…</p>

    <!-- 运行期错误条：连接异常、麦克风被占用、服务端 server:error 都从这里上屏 -->
    <div v-if="!isGuest && chat.error" class="stage__error">
      <span class="stage__error-text">{{ chat.error }}</span>
      <button v-if="chat.connection === 'failed'" class="stage__error-retry" @click="chat.reconnect()">
        重新连接
      </button>
    </div>

    <!-- 内心 OS 角落小气泡（不朗读、不拦截点击、不进记录、可关闭） -->
    <div v-if="innerOsText" class="stage__inner-os">
      <InnerOsBubble :text="innerOsText" />
    </div>

    <!-- Alpha8 P0-A 单槽交互回执（右下安全区、24px 图标+短句、pointer-events: none、不跟指尖） -->
    <StageReceiptBadge :receipt="stageReceipt" />

    <!-- B4 当日首次纪念轻仪式提示条（可关闭、不打卡、不抢主布局） -->
    <div
      v-if="stageAnniversaryNotice"
      class="stage__reminder stage__anniversary"
      role="status"
      aria-live="polite"
      data-testid="stage-anniversary-banner"
    >
      <div class="stage__reminder-head">
        <span class="stage__who">◆ {{ stageAnniversaryNotice.moment.title }}</span>
        <div class="stage__reminder-acts">
          <button
            type="button"
            class="stage__reminder-link"
            @click="dismissStageAnniversary(); router.push({ name: 'memory-book' })"
          >
            回忆册留念
          </button>
          <button
            type="button"
            class="stage__reminder-close"
            aria-label="收起纪念日提示"
            @click="dismissStageAnniversary()"
          >
            <X :size="13" aria-hidden="true" />
          </button>
        </div>
      </div>
      <p class="stage__reminder-text">{{ stageAnniversaryNotice.moment.line }}</p>
    </div>

    <div v-if="contactStatus.unread && canShowCallCard && !afterglow.active && !latestMissedCall && greetingText()" class="stage__reminder" role="status">
      <p class="stage__reminder-text">{{ greetingText() }}</p>
      <div class="stage__reminder-acts">
        <button class="stage__reminder-link" @click="contactEvent('accepted', contactStatus.unread); focusStageInput()">聊两句</button>
        <button class="stage__reminder-link" @click="pauseContacts('greeting')">暂停此类</button>
        <button class="stage__reminder-link" @click="pauseContacts('all')">全部关闭</button>
        <button class="stage__reminder-link" @click="pauseContacts('today')">今天安静</button>
      </div>
    </div>
    <!-- 2-1 她主动来电：点系统通知 amadeus:callme 或应用在前台时直接推到舞台的来电卡片 -->
    <div v-if="stageCallNotice" class="stage__reminder stage__call" role="status" aria-live="polite" data-testid="stage-call-card">
      <div class="stage__reminder-head">
        <span class="stage__who">{{ stageCallNotice.title || device.agentName || '牧濑红莉栖' }} · 来电</span>
        <div class="stage__reminder-acts">
          <button
            type="button"
            class="stage__reminder-link stage__call-answer"
            @click="answerStageCall()"
          >
            接听
          </button>
          <button
            type="button"
            class="stage__reminder-close"
            aria-label="拒接并暂停七天"
            @click="quickRejectStageCall()"
          >
            <X :size="13" aria-hidden="true" />
          </button>
        </div>
      </div>
      <p v-if="stageCallReason" class="stage__call-reason" data-testid="stage-call-reason">
        来电理由：{{ stageCallReason.reason }}
      </p>
      <p v-if="stageCallNotice.text !== stageCallReason?.reason" class="stage__reminder-text">{{ stageCallNotice.text }}</p>
      <div class="stage__reminder-acts stage__call-quick-reject">
        <button
          v-for="item in QUICK_REJECT_REASONS"
          :key="item.key"
          type="button"
          class="stage__reminder-link"
          :data-testid="`stage-call-reject-${item.key}`"
          @click="quickRejectStageCall(item.key)"
        >
          {{ item.label }}
        </button>
      </div>
      <div class="stage__reminder-acts">
        <button class="stage__reminder-link" @click="pauseContacts('call')">暂停此类</button>
        <button class="stage__reminder-link" @click="pauseContacts('today')">今天安静</button>
        <button class="stage__reminder-link" @click="pauseContacts('all')">全部关闭</button>
      </div>
    </div>

    <!-- 未接来电本地卡（按账号隔离、只记一次、回拨走合法主动呼叫入口） -->
    <div v-if="latestMissedCall" class="stage__reminder stage__missed-call" role="status" data-testid="stage-missed-call-card">
      <div class="stage__reminder-head">
        <span class="stage__who">未接来电 · {{ latestMissedCall.label }} · {{ clockOf(latestMissedCall.at) }}</span>
        <div class="stage__reminder-acts">
          <button
            type="button"
            class="stage__reminder-link stage__call-answer"
            data-testid="stage-missed-callback"
            @click="callbackFromCard(latestMissedCall.occurrenceId)"
          >
            回拨
          </button>
          <button
            type="button"
            class="stage__reminder-link"
            data-testid="stage-missed-dismiss"
            @click="dismissMissedCall(latestMissedCall.occurrenceId)"
          >
            忽略
          </button>
        </div>
      </div>
    </div>

    <!-- 挂断后 15s 余韵与通话一行小结条（绝不中断进行中通话，可续聊/回拨/存回忆册） -->
    <div
      v-if="afterglow.active && canShowCallCard"
      class="stage__reminder stage__afterglow"
      role="status"
      aria-live="polite"
      data-testid="stage-afterglow-bar"
    >
      <div class="stage__reminder-head">
        <span class="stage__who">{{ afterglow.prompt }} · {{ afterglow.remainingSeconds }}s</span>
        <div class="stage__reminder-acts">
          <button
            type="button"
            class="stage__reminder-link stage__call-answer"
            data-testid="stage-afterglow-continue"
            @click="resumeAfterglowChat()"
          >
            继续聊
          </button>
          <button
            type="button"
            class="stage__reminder-link"
            data-testid="stage-afterglow-callback"
            @click="callbackFromCard()"
          >
            回拨
          </button>
          <button
            v-if="afterglow.summary"
            type="button"
            class="stage__reminder-link"
            :disabled="afterglow.summary.saved || savingSummary"
            data-testid="stage-afterglow-save"
            @click="saveAfterglowSummary()"
          >
            {{ afterglow.summary.saved ? '已存本机' : '存到本机回忆册' }}
          </button>
          <button
            type="button"
            class="stage__reminder-close"
            aria-label="收起通话余韵"
            @click="callAfterglow.dismiss()"
          >
            <X :size="13" aria-hidden="true" />
          </button>
        </div>
      </div>
      <p v-if="afterglow.summary" class="stage__reminder-text" data-testid="stage-afterglow-summary">
        {{ afterglow.summary.text }}
      </p>
    </div>

    <!-- 点提醒通知唤起后的舞台提醒气泡（双栏/单栏均可见，保留 /reminders 兜底入口） -->
    <div v-if="stageReminderNotice && !stageCallNotice" class="stage__reminder" role="status" aria-live="polite">
      <div class="stage__reminder-head">
        <span class="stage__who">{{ stageReminderNotice.title || device.agentName || '牧濑红莉栖' }} · 提醒</span>
        <div class="stage__reminder-acts">
          <button
            type="button"
            class="stage__reminder-link"
            @click="clearStageReminderNotice(); router.push({ name: 'reminders' })"
          >
            全部提醒
          </button>
          <button
            type="button"
            class="stage__reminder-close"
            aria-label="关闭提醒提示"
            @click="clearStageReminderNotice()"
          >
            <X :size="13" aria-hidden="true" />
          </button>
        </div>
      </div>
      <p class="stage__reminder-text">{{ stageReminderNotice.text }}</p>
    </div>

    <!-- 字幕条：她最近一句话 / 等回复光标 -->
    <div
      v-if="subtitle || waitingCaret"
      class="stage__subtitle"
      :class="{
        'stage__subtitle--fading':
          !chat.awaitingReply &&
          !chat.speaking &&
          ((petTouchFading && Boolean(petTouchSubtitle)) ||
            (!petTouchSubtitle && screenPlayFading && Boolean(screenPlaySubtitle)) ||
            (!petTouchSubtitle && !screenPlaySubtitle && focusSubtitleFading && Boolean(focusSubtitle)) ||
            (!petTouchSubtitle && !screenPlaySubtitle && !focusSubtitle && listenAlongFading && Boolean(listenAlongSubtitle))),
      }"
    >
      <div class="stage__who">
        <span>{{ device.agentName }}</span>
        <span v-if="stageRetoneTag" class="stage__retone-tag" data-testid="stage-retone-tag">{{ stageRetoneTag }}</span>
        <button
          v-if="canStageRetone"
          type="button"
          class="stage__retone-btn"
          aria-label="换个语气"
          data-testid="stage-retone-btn"
          @click="onStageRetone"
        >
          换个语气
        </button>
      </div>
      <!-- 等回复时只闪光标，不留上一轮的旧答案在屏上 -->
      <p v-if="waitingCaret" class="stage__say"><i class="stage__caret" aria-hidden="true" /></p>
      <ChatMarkdown v-else class="stage__say" :text="subtitle" @preview="previewSrc = $event" />
      <MemorySourcesCard
        v-if="stageRecall"
        :key="stageRecall.messageKey"
        class="stage__recall"
        :sources="stageRecall.sources"
        @open-memory="router.push({ name: 'memory' })"
      />
    </div>

    <PromiseProposalBar
      v-if="!isGuest"
      class="stage__proposal"
      :candidate="stagePromiseProposal"
      :completion="stageCompletionProposal"
      @confirm="confirmStagePromise"
      @dismiss="stagePromiseProposal = null"
      @complete="confirmStageCompletion"
      @dismiss-completion="stageCompletionProposal = null"
    />

    <!-- 输入区：舞台单屏常显。整条（含输入框边框/圆角）按下都聚焦输入框：
         WebKitGTK 把圆角/上沿的命中报成容器本身，几何解析后聚焦内部 textarea -->
    <div class="stage__input" :class="{ 'stage__input--guest': isGuest }" @pointerdown="onInputStripPointerDown">
      <textarea
        ref="fieldEl"
        aria-label="消息内容"
        v-model="draft"
        class="stage__field"
        rows="1"
        maxlength="4000"
        :placeholder="isGuest ? '登录后开始对话…' : '说点什么…'"
        :disabled="!chat.isConnected"
        @pointerdown="onFieldPointerDown"
        @click="onFieldPointerDown"
        @input="autoGrow"
        @keydown.enter.exact="onFieldEnter"
      />
      <input
        ref="fileInput"
        type="file"
        accept="image/png,image/jpeg,image/webp,image/gif"
        hidden
        aria-label="选择图片"
        @change="selectImage"
      />
      <button
        v-if="caps.isDesktop && !isGuest"
        type="button"
        class="stage__icon"
        title="将选中文字或剪贴板文字放入输入框，核对后再发送"
        :aria-label="clipboardDropBusy ? '正在读取剪贴板' : '粘贴到输入框'"
        :disabled="!chat.isConnected || clipboardDropBusy"
        data-testid="stage-clipboard-drop-btn"
        @click="triggerClipboardDrop"
      >
        <ClipboardPaste :size="16" aria-hidden="true" />
      </button>
      <button
        type="button"
        class="stage__icon"
        title="发图"
        :aria-label="processing ? '图片处理中' : '发图'"
        :disabled="!chat.isConnected || processing"
        @click="isGuest ? promptLogin() : openImagePicker()"
      >
        <ImageIcon :size="17" aria-hidden="true" />
      </button>
      <!-- 有文字时优先给发送键（发新消息会自动打断当前播报/等待） -->
      <button
        v-if="draft.trim()"
        class="stage__icon stage__icon--send"
        title="发送"
        aria-label="发送"
        :disabled="!chat.isConnected"
        @click="send"
      >
        <SendHorizontal :size="17" aria-hidden="true" />
      </button>
      <!-- 无文字且她占着这一轮时给「停止」，让位给打断 -->
      <button
        v-else-if="busy"
        class="stage__icon stage__icon--stop"
        title="停止"
        aria-label="停止"
        @click="abortStageTurn()"
      >
        <CircleStop :size="17" aria-hidden="true" />
      </button>
      <!-- 无文字且空闲时保留禁用发送钮，避免输入首字时宽度跳动；语音统一走「聆听」按钮 -->
      <button
        v-else
        class="stage__icon stage__icon--send"
        title="发送"
        aria-label="发送"
        disabled
      >
        <SendHorizontal :size="17" aria-hidden="true" />
      </button>
      <!-- 访客交互栅栏：点输入框/发图/发送或键盘输入时弹出登录弹窗 -->
      <button
        v-if="isGuest"
        ref="guestGateEl"
        type="button"
        class="stage__input-gate"
        aria-label="登录后开始对话"
        @click="promptLogin()"
        @keydown="onGuestGateKeydown"
      />
    </div>

    <!-- 电平条：录音时是麦克风，播放时是 TTS 包络（M2 拿它驱动口型） -->
    <div class="stage__level" :style="{ transform: `scaleX(${chat.level})` }" />

    <VoiceCapsule
      v-if="caps.isDesktop && !isGuest && voiceCapsuleEnabled && !draft && !chat.realtimeCall && !stageCallNotice && !stagePromiseProposal && !stageCompletionProposal"
      :speaking="chat.speaking"
      :recording="chat.recording"
      :focusing="focus.isFocusing"
      :status-label="chat.isConnected ? '在线待命' : '未连接'"
      @open-chat="focusStageInput"
      @close="closeVoiceCapsule"
    />
    <AmNavDrawer />
    <Teleport to="body">
      <dialog ref="lookDialog" class="look-pop__panel" aria-label="看这个"
        data-testid="stage-multimodal-panel" @close="lookPanelOpen = false">
        <h2>看这个</h2>
        <p>只在本机读取一次前台应用名、全屏状态和空闲时间。不会截图、拍照或发送给模型。</p>
        <button class="look-pop__sec" autofocus @click="closeLookPanel">取消</button>
        <button class="look-pop__cta" data-testid="multimodal-confirm-btn" :disabled="deskAskBusy"
          @click="closeLookPanel(); askDeskWhatImDoing()">读取一次</button>
        <button class="look-pop__sec" data-testid="multimodal-confirm-step2-btn"
          @click="closeLookPanel(); router.push({ name: 'system' })">查看权限设置</button>
      </dialog>
    </Teleport>
    <ImageLightbox :open="!!previewSrc" :src="previewSrc" @close="previewSrc = ''" />
    <AmDialog
      :open="guestLoginOpen"
      title="登录后开始对话"
      message="登录账号后即可发送消息、语音交流并保存对话记录。"
      confirm-text="去登录"
      cancel-text="取消"
      @confirm="confirmGuestLogin"
      @cancel="closeGuestLogin"
    />
    <Teleport to="body">
      <div
        v-if="caps.petRightClickMenu && stageContextMenu"
        ref="menuEl"
        class="stage-ctx"
        role="menu"
        aria-label="互动菜单"
        data-testid="stage-context-menu"
        :style="{ left: `${stageContextMenu.x}px`, top: `${stageContextMenu.y}px` }"
      >
        <button
          type="button"
          class="stage-ctx__item"
          role="menuitem"
          tabindex="-1"
          data-testid="stage-menu-pet"
          @click="triggerStageMenuGesture('pet')"
        >
          摸摸头
        </button>
        <button
          type="button"
          class="stage-ctx__item"
          role="menuitem"
          tabindex="-1"
          data-testid="stage-menu-poke"
          @click="triggerStageMenuGesture('poke')"
        >
          戳一下
        </button>
        <button
          type="button"
          class="stage-ctx__item"
          role="menuitem"
          tabindex="-1"
          data-testid="stage-menu-wave"
          @click="triggerStageReceiptMenuAction('R03')"
        >
          招招手
        </button>
        <button
          type="button"
          class="stage-ctx__item"
          role="menuitem"
          tabindex="-1"
          data-testid="stage-menu-heart"
          @click="triggerStageReceiptMenuAction('R04')"
        >
          比个心
        </button>
        <button
          v-if="caps.desktopScreenCapture"
          type="button"
          class="stage-ctx__item"
          role="menuitem"
          tabindex="-1"
          data-testid="stage-menu-desk-check"
          @click="askDeskWhatImDoing"
        >
          问我在干嘛
        </button>
      </div>
    </Teleport>
    <Teleport to="body">
      <Transition name="skin-pop">
        <div
          v-if="skinPickerOpen"
          class="skin-pop"
          role="presentation"
          @click.self="closeSkinPicker"
          @keydown="onSkinPickerKeydown"
        >
          <div
            ref="skinPanelEl"
            class="skin-pop__panel"
            :style="skinPanelTop !== null ? { top: `${skinPanelTop}px` } : undefined"
            role="dialog"
            aria-modal="true"
            aria-label="换装"
            tabindex="-1"
          >
            <div class="skin-pop__head">
              <span class="skin-pop__title">换装</span>
              <button
                type="button"
                class="skin-pop__close"
                aria-label="关闭换装"
                :disabled="!!skinSaving"
                @click="closeSkinPicker"
              >
                <X :size="14" aria-hidden="true" />
              </button>
            </div>
            <div class="skin-pop__list" role="radiogroup" aria-label="服装选项">
              <button
                v-for="opt in SKIN_OPTIONS"
                :key="opt.id"
                type="button"
                class="skin-pop__item"
                :class="{ 'skin-pop__item--active': skin.effectiveSkin === opt.id }"
                role="radio"
                :aria-checked="skin.effectiveSkin === opt.id"
                :disabled="!!skinSaving"
                @click="selectSkin(opt.id)"
              >
                <span class="skin-pop__dot" :class="`skin-pop__dot--${opt.id}`" aria-hidden="true">
                  <component :is="opt.id === 'christmas' ? Gift : Sparkles" :size="13" />
                </span>
                <span class="skin-pop__label">{{ opt.label }}</span>
                <span v-if="skinSaving === opt.id" class="skin-pop__status">切换中…</span>
                <Check
                  v-else-if="skin.effectiveSkin === opt.id"
                  class="skin-pop__check"
                  :size="14"
                  aria-hidden="true"
                />
              </button>
            </div>
          </div>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>

<style scoped>
.stage {
  position: relative;
  width: 100%;
  min-width: 0;
  height: 100%;
  display: flex;
  flex-direction: column;
  background: var(--bg);
  overflow: hidden;
}

.stage__provider-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-pill);
  background: rgba(255, 215, 0, 0.06);
  color: var(--gold);
  font-family: var(--font-sans);
  font-size: 11px;
  letter-spacing: 0.02em;
  text-transform: none;
  cursor: pointer;
  transition: background-color var(--t-fast) ease-out, border-color var(--t-fast) ease-out, transform var(--t-fast) ease-out;
}
@media (hover: hover) {
  .stage__provider-pill:hover {
    background: rgba(255, 215, 0, 0.14);
    border-color: var(--gold);
  }
}
.stage__provider-pill:active { transform: scale(0.96); }

.stage__scene { position: absolute; inset: 0; z-index: 0; pointer-events: none; }

/* E2 摄像头摸立绘：柔光指尖光点、拖尾与命中涟漪（pointer-events:none 绝不挡点击） */
.stage__hand-layer {
  position: absolute;
  inset: 0;
  z-index: 3;
  pointer-events: none;
  overflow: hidden;
}
.stage__hand-cursor {
  position: absolute;
  inset: 0;
  pointer-events: none;
}
.stage__hand-trail {
  position: absolute;
  width: 24px;
  height: 24px;
  border-radius: 50%;
  transform: translate(-50%, -50%) scale(var(--trail-scale, 0.7));
  opacity: var(--trail-opacity, 0.25);
  background: radial-gradient(
    circle,
    rgba(255, 232, 160, 0.75) 0%,
    rgba(255, 200, 72, 0.26) 52%,
    rgba(255, 196, 18, 0) 76%
  );
  will-change: left, top, opacity;
}
.stage__hand-dot {
  position: absolute;
  width: 76px;
  height: 76px;
  border-radius: 50%;
  transform: translate(-50%, -50%);
  /* 美工贴纸 touch-ripple（160×160 @2x，逻辑 80×80）：柔光核心 + 暖色光晕 + 两圈波纹 */
  background: url('/stickers/hand/touch-ripple.png') center / contain no-repeat;
  filter: drop-shadow(0 0 6px rgba(255, 215, 0, 0.32));
  transition: left 0.06s linear, top 0.06s linear, transform 0.16s ease-out, filter 0.16s ease-out;
  will-change: left, top, transform;
}
.stage__hand-dot--inside {
  transform: translate(-50%, -50%) scale(1.16);
  filter: drop-shadow(0 0 12px rgba(255, 215, 0, 0.62));
}
.stage__hand-dot--pinching {
  transform: translate(-50%, -50%) scale(0.84);
  filter: hue-rotate(-28deg) saturate(1.35) drop-shadow(0 0 10px rgba(255, 120, 90, 0.6));
}
.stage__hand-ripple {
  position: absolute;
  width: 52px;
  height: 52px;
  transform: translate(-50%, -50%);
  background: url('/stickers/hand/heart.png') center / contain no-repeat;
  filter: drop-shadow(0 2px 6px rgba(0, 0, 0, 0.35));
  animation: hand-heart-float 0.95s ease-out forwards;
  will-change: transform, opacity;
}
.stage__hand-ripple--poke {
  width: 48px;
  height: 48px;
  background: url('/stickers/hand/anger.png') center / contain no-repeat;
  animation: hand-anger-pop 0.8s cubic-bezier(0.2, 0.9, 0.3, 1.1) forwards;
}
.stage__hand-ripple--stroke {
  width: 46px;
  height: 46px;
  background: url('/stickers/hand/heart.png') center / contain no-repeat;
  opacity: 0.9;
  animation: hand-heart-float 0.95s ease-out forwards;
}
@keyframes hand-heart-float {
  0% {
    transform: translate(-50%, -50%) scale(0.5);
    opacity: 0;
  }
  18% {
    transform: translate(-50%, -62%) scale(1.05);
    opacity: 1;
  }
  100% {
    transform: translate(-50%, -170%) scale(0.9) rotate(-8deg);
    opacity: 0;
  }
}
@keyframes hand-anger-pop {
  0% {
    transform: translate(-50%, -50%) scale(0.4);
    opacity: 0;
  }
  25% {
    transform: translate(-50%, -58%) scale(1.18);
    opacity: 1;
  }
  60% {
    transform: translate(-50%, -58%) scale(1);
    opacity: 1;
  }
  100% {
    transform: translate(-50%, -72%) scale(0.86);
    opacity: 0;
  }
}

.stage__cam-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  border: 1px solid rgba(72, 209, 178, 0.45);
  border-radius: var(--r-pill);
  background: rgba(16, 28, 26, 0.72);
  color: var(--teal);
  font-family: var(--font-sans);
  font-size: 11px;
  letter-spacing: 0.02em;
  text-transform: none;
  cursor: pointer;
}
.stage__cam-pill--warn {
  border-color: rgba(255, 196, 18, 0.5);
  background: rgba(34, 24, 12, 0.78);
  color: var(--amber);
}
.stage__cam-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
}
.stage__cam-pill--active .stage__cam-dot {
  box-shadow: 0 0 6px currentColor;
  animation: cam-dot-breath 2s ease-in-out infinite;
}
@keyframes cam-dot-breath {
  50% { opacity: 0.4; }
}
@media (prefers-reduced-motion: reduce) {
  .stage__hand-dot,
  .stage__hand-ripple,
  .stage__cam-pill--active .stage__cam-dot {
    animation: none;
    transition: none;
  }
}
.stage__subtitle--fading {
  opacity: 0.12;
  transition: opacity 0.42s ease-out;
}

/* 两段式纱：顶部给 HUD、底部给字幕/输入让对比度，**中段完全透明**——
   人物主体不再被半黑纱压暗（旧版 32%-78% 一路 0.14→0.86，她站在纱后面） */
.stage__veil {
  position: absolute;
  inset: 0;
  pointer-events: none;
  background: linear-gradient(
    180deg,
    rgba(0, 0, 0, 0.7) 0%,
    transparent 26%,
    transparent 58%,
    rgba(0, 0, 0, 0.9) 100%
  );
}

.stage__hud {
  position: relative;
  z-index: 2;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 18px 0;
  white-space: nowrap;
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: var(--ls-hud);
  text-transform: uppercase;
  color: var(--text-2);
}

.stage__hud-left, .stage__connection {
  display: flex;
  align-items: center;
  gap: 2px 5px;
}
.stage__hud-left {
  flex-wrap: wrap;
  min-width: 0;
}

/* 独处模式标签：暖金呼吸，提示「她在自己说话」这个非常态 */
.stage__loner {
  color: var(--amber);
  animation: loner-breath 2.4s ease-in-out infinite;
}
@keyframes loner-breath {
  50% { opacity: 0.45; }
}

/* 上滑进入取消区：绯红示警，松手即丢弃 */
.stage__icon--cancel {
  color: var(--crimson) !important;
  border-color: var(--crimson) !important;
}
.stage__hud-right { display: flex; flex: none; align-items: center; gap: 8px; }
/* 文本消息为次级静态胶囊：保留 44px 触达高度，视觉层级弱于实时通话主 CTA */
.stage__history-trigger {
  display: flex;
  align-items: center;
  min-height: 44px;
  border-radius: var(--r-pill);
  cursor: pointer;
  -webkit-tap-highlight-color: transparent;
}
.stage__history-pill {
  display: flex;
  align-items: center;
  gap: 5px;
  min-height: 32px;
  padding: 0 10px;
  border: 1px solid var(--gold-dim);
  border-radius: var(--r-pill);
  background: rgba(10, 10, 10, 0.8);
  color: var(--gold);
  font: 500 12px/1.4 var(--font-sans);
  letter-spacing: normal;
  text-transform: none;
}
.stage__history-trigger:active { filter: brightness(0.8); }

/* 换装小入口与 S;G 彩蛋图鉴入口：贴屏幕右侧边的浮动小方形按钮（44px 触达高度、32px 视觉）；
   顶部 HUD 里有文本消息/实时通话，放右边中段不挤 HUD、也不挡立绘脸 */
.stage__skin-trigger {
  position: absolute;
  top: 50%;
  right: 6px;
  transform: translateY(-58%);
  z-index: 3;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 44px;
  min-height: 44px;
  border-radius: 8px;
  cursor: pointer;
  -webkit-tap-highlight-color: transparent;
}
.stage__egg-trigger {
  position: absolute;
  top: calc(50% + 46px);
  right: 6px;
  transform: translateY(-58%);
  z-index: 3;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 44px;
  min-height: 44px;
  border-radius: 8px;
  cursor: pointer;
  -webkit-tap-highlight-color: transparent;
}
.stage__skin-btn {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border: 1px solid var(--gold-dim);
  border-radius: 8px;
  background: rgba(10, 10, 10, 0.8);
  color: var(--gold);
  transition: border-color var(--t-fast) ease, background var(--t-fast) ease;
}
.stage__quiz-trigger { top: calc(50% - 46px); }
.stage__quiz-trigger .stage__skin-btn {
  flex-direction: column;
  height: 38px;
  gap: 2px;
  font-size: 10px;
  line-height: 1;
}
.stage__letter-trigger { top: calc(50% - 94px); }
.stage__letter-trigger .stage__skin-btn {
  flex-direction: column;
  height: 38px;
  gap: 2px;
  font-size: 10px;
  line-height: 1;
}
.stage__egg-btn {
  border-color: rgba(255, 215, 0, 0.34);
  color: var(--text-2);
}
.stage__egg-count {
  position: absolute;
  right: -3px;
  bottom: -3px;
  min-width: 14px;
  height: 14px;
  padding: 0 3px;
  border-radius: var(--r-pill);
  background: rgba(18, 15, 22, 0.94);
  border: 1px solid rgba(255, 215, 0, 0.45);
  color: var(--gold);
  font-size: 9px;
  line-height: 12px;
  text-align: center;
}
.stage__skin-btn--active {
  border-color: var(--gold);
  background: rgba(255, 215, 0, 0.14);
  color: var(--gold);
}
.stage__skin-trigger:active,
.stage__egg-trigger:active { filter: brightness(0.8); }

/* 胶囊只占 32px，按钮和禁用时接收提示的外层都保留 44px 触达高度。 */
.stage__hud-call { position: relative; }
.stage__call-trigger {
  display: flex;
  align-items: center;
  min-height: 44px;
  border-radius: var(--r-pill);
  cursor: pointer;
}
.stage__call-pill {
  display: flex;
  align-items: center;
  gap: 5px;
  min-height: 32px;
  padding: 0 10px;
  border-radius: var(--r-pill);
  font: 600 12px/1.4 var(--font-sans);
  letter-spacing: normal;
  text-transform: none;
  color: var(--bg-bar);
  background: var(--grad-cta);
  box-shadow: var(--glow-btn);
  animation: call-pulse 2s ease-in-out infinite;
}
@keyframes call-pulse {
  50% { box-shadow: 0 0 0 3px rgba(255, 215, 0, 0.3), 0 0 18px rgba(255, 196, 18, 0.8); }
}
@media (prefers-reduced-motion: reduce) {
  .stage__call-pill { animation: none; }
}
.stage__call-trigger:disabled { pointer-events: none; }
.stage__call-trigger:disabled .stage__call-pill {
  animation: none;
  background: var(--bg-warm);
  color: var(--gold-dim);
  box-shadow: inset 0 0 0 1px var(--gold-lo);
}
.stage__call-tip {
  position: absolute;
  top: 100%;
  right: 0;
  width: max-content;
  max-width: calc(100vw - 36px);
  padding: 6px 10px;
  border-radius: var(--r-card);
  background: var(--surface-card);
  color: var(--text-hi);
  font: 13px/1.5 var(--font-sans);
  letter-spacing: normal;
  white-space: normal;
  text-transform: none;
  text-align: center;
  visibility: hidden;
}
.stage__hud-call:hover .stage__call-tip,
.stage__hud-call:focus-within .stage__call-tip,
.stage__hud-call:active .stage__call-tip { visibility: visible; }
.stage__hud-call--guest { cursor: pointer; }
.stage__hud-call--guest .stage__call-tip { display: none; }

.stage__mac {
  min-width: 0;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  color: var(--text-3);
  letter-spacing: 0.04em;
  text-transform: none;
}

/* E3 专注陪伴胶囊 + E5 看屏陪玩胶囊 + 场景快切钮：位于顶部 HUD 下方，不遮挡立绘脸部与底部输入框 */
.stage__focus-dock {
  position: relative;
  z-index: 3;
  width: 100%;
  box-sizing: border-box;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 6px;
  padding: 4px 18px 0;
  pointer-events: none;
}
.stage__dock-row {
  width: 100%;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  max-width: 100%;
  pointer-events: none;
}
.stage__dock-left {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  pointer-events: none;
}
.stage__dock-right {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: 6px;
  margin-left: auto;
  max-width: 100%;
  pointer-events: none;
}
.stage__scene-pill {
  pointer-events: auto;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-height: 28px;
  padding: 0 10px;
  border: 1px solid rgba(255, 215, 0, 0.24);
  border-radius: var(--r-pill);
  background: rgba(12, 10, 16, 0.72);
  backdrop-filter: blur(8px);
  color: var(--text-2);
  font: 500 11px/1 var(--font-sans);
  cursor: pointer;
  -webkit-tap-highlight-color: transparent;
  transition: border-color var(--t-fast) ease, color var(--t-fast) ease, background-color var(--t-fast) ease;
}
@media (hover: hover) {
  .stage__scene-pill:hover {
    border-color: var(--gold-dim);
    color: var(--gold);
    background: rgba(255, 215, 0, 0.1);
  }
}
.stage__mobile-features-pill {
  min-height: 34px;
  color: var(--gold);
  border-color: var(--gold-dim);
  font-size: 12px;
}
@media (pointer: coarse) {
  .stage__mobile-features-pill { min-height: 44px; }
}
.stage__scene-pill:active {
  filter: brightness(0.86);
}
/* E5 看屏陪玩胶囊：与 E3 专注胶囊统一暗金玻璃质感，窄屏自动收紧次级文案 */
.stage__screen-pill {
  position: relative;
  display: inline-flex;
  align-items: center;
  max-width: 100%;
  min-height: 32px;
  padding: 3px 6px 3px 9px;
  border: 1px solid rgba(255, 215, 0, 0.34);
  border-radius: var(--r-pill);
  background: rgba(14, 12, 18, 0.84);
  backdrop-filter: blur(8px);
  color: var(--text-hi);
  box-shadow: 0 6px 20px rgba(0, 0, 0, 0.42);
  pointer-events: auto;
  transition: border-color var(--t-fast) ease, background-color var(--t-fast) ease, box-shadow var(--t-fast) ease, opacity var(--t-fast) ease;
}
.stage__screen-pill--ready:hover {
  border-color: rgba(255, 215, 0, 0.62);
  box-shadow: 0 0 16px rgba(255, 215, 0, 0.16), 0 6px 20px rgba(0, 0, 0, 0.46);
}
.stage__screen-pill--active {
  border-color: rgba(72, 209, 178, 0.64);
  background: rgba(10, 24, 22, 0.88);
  box-shadow: 0 0 18px rgba(72, 209, 178, 0.2), 0 6px 20px rgba(0, 0, 0, 0.46);
}
.stage__screen-pill--off {
  border-color: rgba(255, 255, 255, 0.18);
  color: var(--text-2);
}
.stage__screen-pill--unsupported {
  border-color: rgba(255, 255, 255, 0.12);
  background: rgba(14, 12, 18, 0.64);
  color: var(--text-3);
  opacity: 0.72;
}
.stage__screen-wrap {
  display: inline-flex;
  align-items: center;
}
.stage__screen-wrap--disabled {
  cursor: not-allowed;
}
.stage__screen-wrap--sub {
  margin-left: 5px;
  padding-left: 6px;
  border-left: 1px solid rgba(255, 255, 255, 0.14);
}
.stage__screen-main {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-height: 24px;
  padding: 0 2px;
  color: inherit;
  font: 500 12px/1.3 var(--font-sans);
  white-space: nowrap;
  cursor: pointer;
}
.stage__screen-pill--ready .stage__screen-main {
  color: var(--gold);
}
.stage__screen-pill--active .stage__screen-main {
  color: var(--teal);
}
.stage__screen-main:disabled,
.stage__screen-watch-btn:disabled {
  pointer-events: none;
  opacity: 0.78;
}
.stage__screen-watch-btn {
  display: inline-flex;
  align-items: center;
  min-height: 24px;
  padding: 0 7px;
  border: 1px solid rgba(72, 209, 178, 0.34);
  border-radius: var(--r-pill);
  background: rgba(72, 209, 178, 0.1);
  color: var(--teal);
  font: 500 11px/1 var(--font-sans);
  white-space: nowrap;
  cursor: pointer;
  transition: background-color var(--t-fast) ease, border-color var(--t-fast) ease;
}
.stage__screen-pill--off .stage__screen-watch-btn,
.stage__screen-pill--unsupported .stage__screen-watch-btn {
  border-color: rgba(255, 255, 255, 0.14);
  background: rgba(255, 255, 255, 0.04);
  color: inherit;
}
.stage__screen-watch-btn:hover:not(:disabled) {
  border-color: rgba(72, 209, 178, 0.68);
  background: rgba(72, 209, 178, 0.18);
}
.stage__screen-watch-short {
  display: none;
}
.stage__screen-spin {
  animation: screen-spin 1s linear infinite;
}
@keyframes screen-spin {
  to { transform: rotate(360deg); }
}

.stage__screen-banner {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  min-height: 30px;
  padding: 4px 10px;
  border: 1px solid rgba(72, 209, 178, 0.56);
  border-radius: var(--r-pill);
  background: rgba(10, 24, 22, 0.9);
  backdrop-filter: blur(8px);
  color: var(--text-hi);
  font: 500 11.5px/1.3 var(--font-sans);
  box-shadow: 0 0 18px rgba(72, 209, 178, 0.18), 0 6px 20px rgba(0, 0, 0, 0.48);
  overflow: hidden;
  pointer-events: auto;
}
.stage__screen-banner--loading {
  border-color: rgba(255, 215, 0, 0.55);
  background: rgba(22, 16, 12, 0.9);
  box-shadow: 0 0 18px rgba(255, 215, 0, 0.16), 0 6px 20px rgba(0, 0, 0, 0.48);
}
.stage__screen-banner-dot {
  width: 6px;
  height: 6px;
  flex: none;
  border-radius: 50%;
  background: var(--teal);
  box-shadow: 0 0 6px currentColor;
  animation: focus-dot-breath 1.6s ease-in-out infinite;
}
.stage__screen-banner--loading .stage__screen-banner-dot {
  background: var(--gold);
}
.stage__screen-banner-icon {
  flex: none;
  color: var(--teal);
}
.stage__screen-banner--loading .stage__screen-banner-icon {
  color: var(--gold);
}
.stage__screen-banner-text {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.stage__screen-banner-time {
  font-family: var(--font-mono);
  font-size: 11.5px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  color: var(--teal);
}
.stage__screen-banner-frames {
  padding: 1px 6px;
  border-radius: var(--r-pill);
  background: rgba(255, 255, 255, 0.08);
  color: var(--text-2);
  font-size: 10.5px;
}
.stage__screen-stop-btn {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  min-height: 22px;
  padding: 0 8px;
  border: 1px solid rgba(220, 20, 60, 0.55);
  border-radius: var(--r-pill);
  background: rgba(220, 20, 60, 0.14);
  color: var(--crimson);
  font: 500 11px/1 var(--font-sans);
  white-space: nowrap;
  cursor: pointer;
  transition: background-color var(--t-fast) ease, border-color var(--t-fast) ease;
}
.stage__screen-stop-btn:hover {
  border-color: var(--crimson);
  background: rgba(220, 20, 60, 0.24);
}
.stage__screen-banner-bar {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: 2px;
  transform-origin: left center;
  background: linear-gradient(90deg, rgba(72, 209, 178, 0.55), var(--teal));
  transition: transform 0.35s linear;
}
.stage__focus-pill {
  position: relative;
  display: inline-flex;
  align-items: center;
  max-width: 100%;
  min-height: 32px;
  padding: 3px 8px 3px 9px;
  border: 1px solid rgba(255, 215, 0, 0.34);
  border-radius: var(--r-pill);
  background: rgba(14, 12, 18, 0.84);
  backdrop-filter: blur(8px);
  color: var(--text-hi);
  box-shadow: 0 6px 20px rgba(0, 0, 0, 0.42);
  overflow: hidden;
  pointer-events: auto;
  transition: border-color var(--t-fast) ease, background-color var(--t-fast) ease, box-shadow var(--t-fast) ease;
}
.stage__focus-row {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.stage__focus-pill--focus {
  border-color: rgba(255, 215, 0, 0.62);
  background: rgba(22, 16, 12, 0.88);
  box-shadow: 0 0 18px rgba(255, 215, 0, 0.18), 0 6px 20px rgba(0, 0, 0, 0.46);
}
.stage__focus-pill--paused {
  border-color: rgba(255, 196, 18, 0.45);
  background: rgba(24, 19, 14, 0.86);
}
.stage__focus-pill--break {
  border-color: rgba(72, 209, 178, 0.64);
  background: rgba(10, 24, 22, 0.88);
  box-shadow: 0 0 18px rgba(72, 209, 178, 0.2), 0 6px 20px rgba(0, 0, 0, 0.46);
}
.stage__focus-main {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
  padding: 2px 2px;
  color: inherit;
  font: 500 12px/1.3 var(--font-sans);
  cursor: pointer;
}
.stage__focus-dot {
  width: 6px;
  height: 6px;
  flex: none;
  border-radius: 50%;
  background: var(--gold);
  box-shadow: 0 0 6px rgba(255, 215, 0, 0.72);
}
.stage__focus-pill--focus .stage__focus-dot {
  animation: focus-dot-breath 2.4s ease-in-out infinite;
}
.stage__focus-pill--paused .stage__focus-dot {
  background: var(--amber);
  box-shadow: none;
  opacity: 0.75;
}
.stage__focus-pill--break .stage__focus-dot {
  background: var(--teal);
  box-shadow: 0 0 6px rgba(72, 209, 178, 0.75);
  animation: focus-dot-breath 2.4s ease-in-out infinite;
}
@keyframes focus-dot-breath {
  50% { opacity: 0.35; }
}
.stage__focus-sticker {
  width: 17px;
  height: 17px;
  flex: none;
  object-fit: contain;
  filter: drop-shadow(0 1px 2px rgba(0, 0, 0, 0.45));
}
.stage__focus-status {
  color: var(--gold);
  font-weight: 600;
  white-space: nowrap;
}
.stage__focus-pill--break .stage__focus-status {
  color: var(--teal);
}
.stage__focus-pill--paused .stage__focus-status {
  color: var(--amber);
}
.stage__focus-time {
  font-family: var(--font-mono);
  font-size: 12px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  letter-spacing: 0.04em;
  color: var(--text-hi);
}
.stage__focus-acts {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-left: 2px;
  padding-left: 6px;
  border-left: 1px solid rgba(255, 255, 255, 0.12);
}
.stage__focus-btn {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  min-height: 24px;
  padding: 0 7px;
  border: 1px solid rgba(255, 255, 255, 0.14);
  border-radius: var(--r-pill);
  background: rgba(255, 255, 255, 0.06);
  color: var(--text);
  font: 500 11px/1 var(--font-sans);
  cursor: pointer;
  transition: background-color var(--t-fast) ease, border-color var(--t-fast) ease, color var(--t-fast) ease;
}
.stage__focus-btn:hover {
  background: rgba(255, 255, 255, 0.12);
  border-color: rgba(255, 215, 0, 0.45);
}
.stage__focus-btn--accent {
  border-color: rgba(255, 215, 0, 0.55);
  background: rgba(255, 215, 0, 0.14);
  color: var(--gold);
}
.stage__focus-pill--break .stage__focus-btn--accent {
  border-color: rgba(72, 209, 178, 0.55);
  background: rgba(72, 209, 178, 0.14);
  color: var(--teal);
}
.stage__focus-btn--stop {
  color: var(--text-2);
}
.stage__focus-btn--stop:hover {
  border-color: rgba(220, 20, 60, 0.55);
  color: var(--crimson);
}
.stage__focus-btn--chevron {
  padding: 0 5px;
  border-color: transparent;
  background: transparent;
  color: var(--text-2);
}
.stage__focus-btn--open svg {
  transform: rotate(180deg);
}
.stage__focus-bar {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: 2px;
  transform-origin: left center;
  background: linear-gradient(90deg, rgba(255, 215, 0, 0.55), var(--gold));
  transition: transform 0.35s linear;
}
.stage__focus-pill--break .stage__focus-bar {
  background: linear-gradient(90deg, rgba(72, 209, 178, 0.55), var(--teal));
}

.stage__focus-panel {
  position: absolute;
  top: calc(100% + 6px);
  right: 18px;
  width: 284px;
  max-width: calc(100vw - 24px);
  border: 1px solid var(--line-gold);
  border-radius: 12px;
  background: rgba(16, 14, 20, 0.96);
  box-shadow: 0 16px 40px rgba(0, 0, 0, 0.68), var(--glow-card);
  backdrop-filter: blur(10px);
  overflow: hidden;
  pointer-events: auto;
}
.stage__focus-banner {
  position: relative;
  height: 78px;
  overflow: hidden;
}
.stage__focus-banner-img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}
.stage__focus-banner-scrim {
  position: absolute;
  inset: 0;
  background: linear-gradient(180deg, rgba(10, 10, 16, 0.25) 0%, rgba(16, 14, 20, 0.92) 100%);
}
.stage__focus-banner-head {
  position: absolute;
  top: 8px;
  left: 10px;
  right: 8px;
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.stage__focus-banner-badge {
  padding: 2px 8px;
  border: 1px solid rgba(255, 215, 0, 0.45);
  border-radius: var(--r-pill);
  background: rgba(12, 10, 16, 0.78);
  color: var(--gold);
  font-size: 11px;
  font-weight: 600;
}
.stage__focus-close {
  display: grid;
  place-items: center;
  width: 24px;
  height: 24px;
  border-radius: 50%;
  background: rgba(12, 10, 16, 0.72);
  color: var(--text-2);
  cursor: pointer;
}
.stage__focus-close:hover {
  color: var(--text-hi);
}
.stage__focus-body {
  padding: 10px 12px 12px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.stage__focus-stats {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 8px;
}
.stage__focus-stat {
  padding: 7px 9px;
  border: 1px solid var(--line);
  border-radius: 8px;
  background: rgba(255, 255, 255, 0.03);
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.stage__focus-stat-label {
  font-size: 10px;
  color: var(--text-3);
}
.stage__focus-stat-val {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-hi);
}
.stage__focus-presets {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: 6px;
}
.stage__focus-preset {
  min-height: 28px;
  padding: 0 6px;
  border: 1px solid var(--line);
  border-radius: 7px;
  background: rgba(255, 255, 255, 0.03);
  color: var(--text-2);
  font-size: 11px;
  cursor: pointer;
  transition: border-color var(--t-fast) ease, background-color var(--t-fast) ease, color var(--t-fast) ease;
}
.stage__focus-preset--active {
  border-color: var(--gold);
  background: rgba(255, 215, 0, 0.12);
  color: var(--gold);
  font-weight: 600;
}
.stage__focus-hint {
  margin: 0;
  font-size: 11.5px;
  line-height: 1.55;
  color: var(--text-2);
}
.stage__focus-panel-acts {
  display: flex;
  align-items: center;
  gap: 6px;
}
.stage__focus-cta {
  flex: 1;
  min-height: 32px;
  padding: 0 10px;
  border-radius: 8px;
  background: var(--grad-cta);
  color: var(--bg-bar);
  font: 600 12px/1 var(--font-sans);
  cursor: pointer;
}
.stage__focus-sec {
  min-height: 32px;
  padding: 0 10px;
  border: 1px solid var(--line);
  border-radius: 8px;
  background: rgba(255, 255, 255, 0.04);
  color: var(--text);
  font: 500 12px/1 var(--font-sans);
  cursor: pointer;
}
.stage__focus-sec--danger {
  border-color: rgba(220, 20, 60, 0.42);
  color: var(--crimson);
}
.focus-pop-enter-active {
  transition: opacity var(--t-med) var(--ease-out), transform var(--t-med) var(--ease-out);
  transform-origin: top right;
}
.focus-pop-leave-active {
  transition: opacity var(--t-fast) ease-out, transform var(--t-fast) ease-out;
  transform-origin: top right;
}
.focus-pop-enter-from,
.focus-pop-leave-to {
  opacity: 0;
  transform: translateY(-4px) scale(0.97);
}
@media (max-width: 480px) {
  .stage__focus-dock {
    padding-inline: 12px;
  }
  .stage__focus-panel {
    right: 12px;
  }
}
@media (max-width: 420px) {
  .stage__focus-pill {
    padding: 3px 6px 3px 8px;
  }
  .stage__focus-row {
    gap: 4px;
  }
  .stage__focus-btn {
    padding: 0 6px;
  }
  .stage__focus-btn-label {
    display: none;
  }
  .stage__screen-pill {
    padding: 3px 5px 3px 8px;
  }
  .stage__screen-watch-full {
    display: none;
  }
  .stage__screen-watch-short {
    display: inline;
  }
  .stage__screen-banner-frames {
    display: none;
  }
}
@media (prefers-reduced-motion: reduce) {
  .stage__focus-pill--focus .stage__focus-dot,
  .stage__focus-pill--break .stage__focus-dot,
  .stage__screen-banner-dot,
  .stage__screen-spin {
    animation: none;
  }
  .focus-pop-enter-active,
  .focus-pop-leave-active {
    transition: opacity var(--t-fast) ease-out;
    transform: none;
  }
}

@media (max-width: 359px) {
  .stage__hud { padding-inline: 12px; }
  .stage__hud-right { gap: 6px; }
  .stage__mac { display: none; }
}
/* 中文标签不套 text-transform，否则 HUD 的 uppercase 会作用在标点上 */
.stage__activity { color: var(--teal); text-transform: none; }
.stage__emotion { color: var(--amber); text-transform: none; }

.stage__spacer { position: relative; z-index: 1; flex: 1; min-height: 0; }

/* 「聆听」按钮：贴在立绘热区底部居中，点是唯一的录音入口 */
.stage__listen-trigger {
  position: absolute;
  left: 50%;
  bottom: 14px;
  transform: translateX(-50%);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-height: 44px;
  max-width: 100%;
  border-radius: var(--r-pill);
  cursor: pointer;
  -webkit-tap-highlight-color: transparent;
}
.stage__listen-trigger:active { filter: brightness(0.85); }
.stage__listen-pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: 32px;
  padding: 0 14px;
  border: 1px solid var(--gold);
  border-radius: var(--r-pill);
  background: rgba(10, 10, 10, 0.8);
  color: var(--gold);
  font: 600 12px/1.4 var(--font-sans);
  white-space: nowrap;
  box-shadow: var(--glow-btn-outline);
  animation: listen-idle 2.8s ease-in-out infinite;
}
@keyframes listen-idle {
  50% { box-shadow: 0 0 0 2px rgba(255, 215, 0, 0.16), 0 0 18px rgba(255, 215, 0, 0.3); }
}
.stage__listen-pill--muted {
  animation: none;
  border-color: var(--gold-lo);
  background: rgba(10, 10, 10, 0.72);
  color: var(--gold-dim);
  box-shadow: none;
}
.stage__listen-pill--recording {
  border-color: var(--gold-hi);
  background: var(--grad-cta);
  color: var(--bg-bar);
  box-shadow:
    0 0 0 calc(2px + var(--listen-level, 0) * 6px) rgba(255, 215, 0, 0.34),
    0 0 22px rgba(255, 196, 18, 0.72);
  animation: listen-active 1.3s ease-in-out infinite;
}
@keyframes listen-active {
  50% {
    box-shadow:
      0 0 0 calc(5px + var(--listen-level, 0) * 6px) rgba(255, 215, 0, 0.45),
      0 0 26px rgba(255, 196, 18, 0.9);
  }
}
.stage__listen-dot {
  width: 7px;
  height: 7px;
  flex: none;
  border-radius: 50%;
  background: var(--crimson);
  box-shadow: 0 0 6px rgba(220, 20, 60, 0.85);
  animation: listen-dot 1s ease-in-out infinite;
}
@keyframes listen-dot {
  50% { opacity: 0.35; transform: scale(0.8); }
}
@media (prefers-reduced-motion: reduce) {
  .stage__listen-pill,
  .stage__listen-pill--recording,
  .stage__listen-dot {
    animation: none;
  }
}

.stage__booting,
.stage__boot-error {
  position: relative;
  margin: 0 20px 12px;
  font-size: 11px;
  line-height: 1.7;
  color: var(--text-3);
  text-align: center;
}
.stage__boot-error { color: var(--crimson); }

.stage__error {
  position: relative;
  display: flex; align-items: center; justify-content: center; gap: 10px;
  margin: 0 20px 10px;
  padding: 8px 12px;
  border: 1px solid rgba(220, 20, 60, 0.4);
  border-radius: var(--r-badge);
  background: rgba(220, 20, 60, 0.08);
}
.stage__error-text { font-size: 11px; line-height: 1.6; color: var(--crimson); }
.stage__error-retry {
  flex: 0 0 auto;
  padding: 3px 10px;
  border: 1px solid var(--crimson);
  border-radius: var(--r-chip);
  font-family: var(--font-mono);
  font-size: 10px;
  color: var(--crimson);
}

.stage__reminder {
  position: relative;
  z-index: 2;
  flex: none;
  margin: 0 16px 10px;
  padding: 10px 14px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-card);
  background: rgba(18, 14, 24, 0.92);
  box-shadow: var(--glow-card);
}
/* F3 call_ring：纯 CSS 400ms 暖金描边扫光 + 弹性入场，不遮挡接听按钮 */
.stage__call, .stage__missed-call, .stage__afterglow {
  max-height: 48dvh;
  overflow-y: auto;
  overscroll-behavior: contain;
}
.stage__call {
  border-color: var(--gold);
  box-shadow: 0 0 20px rgba(255, 200, 60, 0.28), var(--glow-card);
  animation: stage-call-ring-enter 400ms cubic-bezier(0.22, 1, 0.36, 1) both;
}
.stage__call::before {
  content: '';
  position: absolute;
  inset: 0;
  background: linear-gradient(
    110deg,
    transparent 18%,
    rgba(255, 224, 130, 0.32) 48%,
    rgba(255, 215, 0, 0.14) 58%,
    transparent 82%
  );
  transform: translateX(-120%);
  pointer-events: none;
  animation: stage-call-ring-sweep 420ms ease-out 60ms 1 forwards;
}
@keyframes stage-call-ring-enter {
  0% {
    opacity: 0;
    transform: translateY(10px) scale(0.96);
  }
  100% {
    opacity: 1;
    transform: translateY(0) scale(1);
  }
}
@keyframes stage-call-ring-sweep {
  0% {
    transform: translateX(-120%);
  }
  100% {
    transform: translateX(130%);
  }
}
@media (prefers-reduced-motion: reduce) {
  .stage__call,
  .stage__call::before {
    animation: none;
  }
}

/* 圣诞皮肤轻量 CSS 飘雪覆盖层（pointer-events:none，零视频体积） */
.stage__snow {
  position: absolute;
  inset: 0;
  z-index: 2;
  pointer-events: none;
  overflow: hidden;
}
.stage__snowflake {
  position: absolute;
  top: -12px;
  border-radius: 50%;
  background: radial-gradient(circle, rgba(255, 250, 240, 0.95) 0%, rgba(255, 250, 240, 0) 75%);
  opacity: var(--snow-opacity, 0.45);
  animation: stage-snow-fall linear infinite;
  will-change: transform;
}
@keyframes stage-snow-fall {
  0% {
    transform: translate3d(0, -10px, 0);
  }
  100% {
    transform: translate3d(var(--snow-drift, 14px), 105vh, 0);
  }
}
@media (prefers-reduced-motion: reduce) {
  .stage__snow,
  .stage__snowflake {
    display: none;
    animation: none;
  }
}
.stage__reminder-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 4px;
}
.stage__reminder-head .stage__who {
  margin-bottom: 0;
}
.stage__reminder-acts {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
.stage__reminder-link, .stage__reminder-close {
  min-height: 44px;
  min-width: 44px;
}
.stage__reminder-link {
  padding: 2px 7px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-chip);
  font-size: 10px;
  color: var(--gold);
  cursor: pointer;
}
.stage__reminder-close {
  display: grid;
  place-items: center;
  width: 22px;
  height: 22px;
  border-radius: 50%;
  color: var(--text-2);
  cursor: pointer;
}
.stage__reminder-text {
  margin: 0;
  font-size: 13.5px;
  line-height: 1.65;
  color: var(--text-hi);
  word-break: break-word;
}

/**
 * 字幕条用原版那张 subtitle_frame：顶部一道金色发丝线、两端锈蚀纹理。
 * 纯 CSS 只能画出那道线，画不出做旧质感 —— 而正是那点脏东西让它看起来
 * 像实验室里的设备，而不是一个网页浮层。
 *
 * 素材横向拉伸、纵向不拉：中段本来就是纯色，两端的纹理靠 100% 高度保住。
 */
.stage__subtitle {
  position: relative;
  z-index: 1;
  flex: none; /* 字幕条不参与压缩：长句在 .stage__say 内滚动，别把输入区往下挤 */
  min-width: 0;
  padding: 12px 18px 14px;
  background-image: url('@/app/assets/brand/subtitle-frame.webp');
  background-size: 100% 100%;
  background-repeat: no-repeat;
  box-shadow: var(--shadow-subtitle);
}

.stage__who {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.22em;
  text-transform: uppercase;
  color: var(--gold);
}
.stage__recall {
  margin: 6px 0 0;
  max-height: 28vh;
  overflow-y: auto;
  overscroll-behavior: contain;
}
.stage__retone-tag {
  padding: 1px 6px;
  border: 1px solid rgba(255, 215, 0, 0.35);
  border-radius: 999px;
  background: rgba(255, 215, 0, 0.08);
  color: var(--gold-hi);
  letter-spacing: 0.06em;
  text-transform: none;
}
.stage__retone-btn {
  margin-left: auto;
  min-height: 44px;
  padding: 1px 7px;
  border: 1px solid rgba(255, 215, 0, 0.3);
  border-radius: 999px;
  color: var(--gold-dim);
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.06em;
  cursor: pointer;
}
.stage__retone-btn:hover {
  border-color: var(--gold);
  color: var(--gold);
}
.stage__inner-os {
  position: absolute;
  top: calc(74px + env(safe-area-inset-top, 0px));
  left: 14px;
  z-index: 6;
  pointer-events: none;
}
.stage__call-reason {
  margin: 0 0 4px;
  font-size: 11px;
  color: var(--gold-dim);
}
.stage__call-quick-reject {
  margin-bottom: 4px;
}

.stage__say {
  margin: 0;
  min-height: 24px; /* 光标态与一行字同高，字幕条不会先塌一下再撑开 */
  max-width: 100%;
  max-height: min(30dvh, 16rem);
  overflow-y: auto;
  overscroll-behavior: contain;
  font-size: 14px;
  line-height: 1.75;
  color: var(--text-hi);
  text-wrap: pretty;
}
.stage__say :deep(:is(h1, h2, h3, h4, h5, h6)) { line-height: 1.4; }
.stage__say :deep(:is(ul, ol)) { margin-block: 0.4em; }

/* 等回复的光标：老版 webview 那枚 4×20 方块，steps(1) 硬切不渐变 */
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

.stage__proposal {
  position: relative;
  z-index: 1;
  flex: none;
  max-height: 25vh;
  overflow-y: auto;
}

.stage__input {
  position: relative;
  z-index: 1;
  flex: none;
  display: flex;
  /* 输入框变高时图标按钮贴底对齐，单行时与输入框同高照旧 */
  align-items: flex-end;
  gap: 8px;
  padding: 10px 15px;
  /* 输入区整块不透明：不再透出后面的立绘。底色取字幕条底行同色（subtitle-frame.webp
     底行均值 ≈ rgb(18,13,10)），和上方字幕块连成一片 */
  background: #120d0a;
}

/* 多行输入框：单行 40px 圆角胶囊，随内容长高到 4 行封顶，再长在框内滚动 */
.stage__field {
  flex: 1;
  min-width: 0;
  min-height: 40px;
  max-height: 120px;
  padding: 9px 15px;
  border: 1px solid var(--line);
  border-radius: 20px;
  background: var(--surface);
  color: var(--text);
  font-family: inherit;
  font-size: 13px;
  line-height: inherit;
  text-align: left;
  resize: none;
  field-sizing: content; /* 新 Chromium 原生自适应高度；老 webview 由 autoGrow 兜底 */
  overflow-y: hidden;
  outline: none;
}
.stage__field::placeholder { color: var(--text-3); }
.stage__field:focus { border-color: var(--gold-dim); }
.stage__field:disabled { opacity: 0.5; }
/* 点击命中兜底：输入框上沿/圆角被 WebKitGTK 报成容器背景时，root 上的
   inputFocus 几何解析会聚焦它；这里括号/圆角区域也吃指针事件，不穿透到下层 */
.stage__input { cursor: text; }
.stage__input .stage__icon, .stage__input .stage__input-gate { cursor: pointer; }

.stage__icon {
  width: 40px;
  height: 40px;
  flex: 0 0 auto;
  display: grid;
  place-items: center;
  border-radius: 50%;
  border: 1px solid var(--line);
  color: var(--text-2);
}
.stage__icon:disabled { opacity: 0.4; }
.stage__icon--send {
  border-color: var(--gold);
  background: var(--gold);
  color: var(--bg-bar);
}
/* 停止是「打断她」，不是破坏性操作：描边绯红、不填充，比发送钮轻一档 */
.stage__icon--stop { border-color: var(--crimson); color: var(--crimson); }

.stage__input--guest .stage__field:disabled { opacity: 0.85; cursor: pointer; }
.stage__input--guest .stage__icon:disabled { opacity: 0.72; cursor: pointer; }
.stage__input-gate {
  position: absolute;
  inset: 0;
  z-index: 2;
  background: transparent;
  cursor: pointer;
  -webkit-tap-highlight-color: transparent;
}

.stage__level {
  height: 2px;
  background: var(--gold);
  transform-origin: left center;
  transition: transform 0.06s linear;
}

.skin-pop {
  position: fixed;
  inset: 0;
  z-index: var(--z-dialog);
  background: rgba(0, 0, 0, 0.36);
}
.skin-pop__panel {
  position: absolute;
  top: calc(env(safe-area-inset-top, 0px) + 64px);
  right: 58px;
  width: 196px;
  max-width: calc(100vw - 36px);
  padding: 12px;
  border: 1px solid var(--line-gold);
  border-radius: 8px;
  background: rgba(18, 18, 18, 0.96);
  box-shadow: 0 14px 36px rgba(0, 0, 0, 0.65), var(--glow-card);
  backdrop-filter: blur(8px);
  outline: none;
}
@media (max-width: 359px) {
  .skin-pop__panel {
    right: 12px;
  }
}
.skin-pop__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 10px;
}
.skin-pop__title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
}
.skin-pop__close {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  margin: -6px -6px -6px 0;
  border-radius: var(--r-card);
  color: var(--text-2);
  cursor: pointer;
}
.skin-pop__close:hover,
.skin-pop__close:focus-visible {
  color: var(--text-hi);
}
.skin-pop__close:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
.skin-pop__list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.skin-pop__item {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  min-height: 40px;
  padding: 8px 10px;
  border: 1px solid var(--line);
  border-radius: 6px;
  background: var(--surface);
  color: var(--text);
  font-size: 13px;
  text-align: left;
  cursor: pointer;
  transition: border-color var(--t-fast) ease, background var(--t-fast) ease;
}
.skin-pop__item:active:not(:disabled) {
  filter: brightness(0.9);
}
.skin-pop__item--active {
  border-color: var(--gold);
  background: rgba(255, 215, 0, 0.08);
  color: var(--gold);
}
.skin-pop__item:disabled {
  opacity: 0.6;
  cursor: not-allowed;
}
.skin-pop__dot {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  flex: none;
  border-radius: 6px;
}
.skin-pop__dot--default {
  background: rgba(255, 215, 0, 0.12);
  color: var(--gold);
}
.skin-pop__dot--christmas {
  background: rgba(220, 20, 60, 0.16);
  color: var(--crimson);
}
.skin-pop__label {
  flex: 1;
  font-weight: 500;
}
.skin-pop__status {
  font-size: 11px;
  color: var(--text-2);
}
.skin-pop__check {
  flex: none;
  color: var(--gold);
}
.skin-pop-enter-active {
  transition: opacity var(--t-med) var(--ease-out);
}
.skin-pop-leave-active {
  transition: opacity var(--t-fast) ease-out;
}
.skin-pop-enter-active .skin-pop__panel {
  transform-origin: top right;
  transition: transform var(--t-med) var(--ease-out), opacity var(--t-med) var(--ease-out);
}
.skin-pop-leave-active .skin-pop__panel {
  transform-origin: top right;
  transition: transform var(--t-fast) ease-out, opacity var(--t-fast) ease-out;
}
.skin-pop-enter-from,
.skin-pop-leave-to {
  opacity: 0;
}
.skin-pop-enter-from .skin-pop__panel {
  opacity: 0;
  transform: scale(0.96) translateX(6px);
}
.skin-pop-leave-to .skin-pop__panel {
  opacity: 0;
  transform: scale(0.98);
}
@media (prefers-reduced-motion: reduce) {
  .skin-pop-enter-active .skin-pop__panel,
  .skin-pop-leave-active .skin-pop__panel {
    transition: opacity var(--t-fast) ease-out;
    transform: none;
  }
}
</style>

<style>
.stage-ctx {
  position: fixed;
  z-index: calc(var(--z-dialog, 9000) + 2);
  min-width: 136px;
  max-height: calc(100dvh - 16px);
  overflow-y: auto;
  padding: 5px;
  border: 1px solid var(--line-gold);
  border-radius: 10px;
  background: rgba(16, 13, 22, 0.94);
  backdrop-filter: blur(10px);
  box-shadow: 0 10px 28px rgba(0, 0, 0, 0.56), 0 0 0 1px rgba(255, 215, 0, 0.08);
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.stage-ctx__item {
  width: 100%;
  min-height: 36px;
  padding: 0 12px;
  border: none;
  border-radius: 7px;
  background: transparent;
  color: var(--text-hi);
  font: 500 13px/1 var(--font-sans);
  text-align: left;
  cursor: pointer;
  transition: background-color var(--t-fast) ease, color var(--t-fast) ease;
}
.stage-ctx__item:hover,
.stage-ctx__item:focus-visible {
  background: rgba(255, 215, 0, 0.14);
  color: var(--gold);
}
.stage-ctx__item:focus-visible, .stage__spacer:focus-visible {
  outline: 2px solid var(--gold);
  outline-offset: -2px;
}
.stage-ctx__item:active {
  filter: brightness(0.88);
}
.look-pop__panel {
  margin: auto;
  width: min(400px, 94vw);
  padding: 20px;
  border: 1px solid var(--line-gold);
  border-radius: 14px;
  background: var(--bg-bar, #121019);
  color: var(--text);
}
.look-pop__panel::backdrop { background: rgb(0 0 0 / 55%); }
.look-pop__panel button { margin: 8px 4px 0 0; min-height: 44px; }
.look-pop__cta {
  min-height: 36px;
  padding: 0 14px;
  border: 1px solid var(--gold);
  border-radius: 9px;
  background: var(--gold);
  color: var(--bg-bar, #0b090e);
  font-size: 12.5px;
  font-weight: 600;
  cursor: pointer;
}
.look-pop__cta:disabled,
.look-pop__sec:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}
.look-pop__sec {
  min-height: 36px;
  padding: 0 12px;
  border: 1px solid var(--line);
  border-radius: 9px;
  background: transparent;
  color: var(--text-2);
  font-size: 12.5px;
  cursor: pointer;
}
</style>
